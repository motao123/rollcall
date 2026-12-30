// Package alert 实现告警评估引擎。
//
// 策略：每 15 秒评估一轮，规则需持续满足 Duration 秒才触发，避免抖动误报。
// 离线规则另有抖动抑制：刚恢复又立刻掉线的节点要满更长的时长才告警，
// 否则一次网络抖动会变成"掉线—恢复—掉线"的通知刷屏。
package alert

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/motao123/rollcall/internal/heartbeat"
	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/notify"
	"github.com/motao123/rollcall/internal/sanitize"
	"github.com/motao123/rollcall/internal/store"
)

const (
	// flapWindow 是抖动窗口：一次恢复之后这么久内再次开始的离线，
	// 要满 flapGrace 才进入告警。
	flapWindow int64 = 900 // 15 分钟
	// flapGrace 是抖动窗口内的最短持续时长。
	flapGrace int64 = 300 // 5 分钟
)

// 窗口必须严格大于宽限，否则"窗口内再掉"与"抖动宽限"两个量失去各自的含义。
// 常量表达式在编译期钉住这条关系：差为负时转 uint64 溢出，编译失败。
const _ = uint64(flapWindow - flapGrace - 1)

type Engine struct {
	st     storeAPI
	evalMu sync.Mutex // 保证 Evaluate 单飞
	mu     sync.Mutex
	since  map[string]int64        // ruleID|nodeID -> 首次越界时间
	active map[string]*model.Alert // 已在告警中的条目
	lastAt map[string]int64        // 上次通知时间，用于重复提醒
	recAt  map[string]int64        // ruleID|nodeID -> 最近一次恢复时间，用于抖动抑制
	states map[string]string       // nodeID -> 上一轮状态，用于活动流上下线事件
	notify func(notify.Message)    // 投递回调（nil 表示不通知）
	// batching/batch 用于把同一轮评估里的离线/恢复合并成一条消息。
	// 机房整体掉线时原来是"每台一条、每 30 秒最多 8 条"，能连刷好几分钟。
	batching bool
	batch    []batchItem
	repeat   int // 重复通知间隔（秒），0=不重复
	// offlineGrace 是离线类规则的全局宽限下限（秒），0=不干预。
	offlineGrace int64
	link         string       // 面板地址，拼进通知
	clk          func() int64 // 取当前 Unix 秒，测试可替换

	// 控制面自检：selfMetrics 返回当前自检指标值（缺少某个键表示暂无数据，
	// 该项不触发也不维持告警）。由启动方在队列/备份装配完成后注入。
	selfMetrics func() map[string]float64
	// 未确认升级：仍在持续且未确认的告警超过 escalateAfter 秒后，
	// 向 escalateChannels（空=规则自己的渠道）追加一次升级提醒；0=关闭。
	escalateAfter    int64
	escalateChannels []string
	escAt            map[string]bool // alertID -> 已发过升级通知

	// 心跳项来源：评估 heartbeat_missed / heartbeat_failed 规则时逐个检查。nil=未接入（不评估）。
	heartbeats func() []heartbeat.Item

	// nodeStatus 是节点上下线事件回调（nil 表示不通知），由事件订阅在启动时注入。
	// 只在活动流真正记下上线/失联事件时调用，参数为节点 ID、名称、新状态与旧状态。
	nodeStatus func(nodeID, name, status, prev string)
}

// SetNodeStatusHook 注入节点上下线回调。回调在引擎锁外执行。
func (e *Engine) SetNodeStatusHook(fn func(nodeID, name, status, prev string)) {
	e.mu.Lock()
	e.nodeStatus = fn
	e.mu.Unlock()
}

// batchItem 是一条待合并的离线/恢复通知。
type batchItem struct {
	alert    *model.Alert
	resolved bool
	ts       int64
	link     string
}

// SetClock 替换时间源。
//
// 抖动抑制、持续时长、重复提醒全都是"距上次事件过了多久"的判定，
// 靠真实时钟就只能靠 sleep 测，既慢又不稳定。注入后这些分支可以在
// 确定的时间点上直接验证。
func (e *Engine) SetClock(fn func() int64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.clk = fn
}

// now 取当前 Unix 秒。调用方不得持 e.mu。
func (e *Engine) now() int64 {
	e.mu.Lock()
	fn := e.clk
	e.mu.Unlock()
	if fn == nil {
		return time.Now().Unix()
	}
	return fn()
}

// New 初始化引擎，并从持久化的未恢复告警恢复状态。
func New(st storeAPI) *Engine {
	e := &Engine{
		st:     st,
		since:  map[string]int64{},
		active: map[string]*model.Alert{},
		lastAt: map[string]int64{},
		recAt:  map[string]int64{},
		states: map[string]string{},
		escAt:  map[string]bool{},
	}
	// 从持久化的未恢复告警恢复引擎状态：
	// 否则重启后首轮评估会把这些告警当成"新告警"再通知一遍。
	// lastAt 设为当前时间，让重复提醒从重启时刻重新计时。
	now := time.Now().Unix()
	for _, a := range st.ActiveAlerts() {
		key := alertKey(a)
		e.active[key] = cloneAlert(a)
		e.since[key] = a.StartedAt
		e.lastAt[key] = now
	}
	return e
}

// cloneAlert 返回告警的内存副本。
//
// e.active 里不能直接保存 store 持有的指针：store 在 ResolveAlert /
// PruneAlerts 时会修改同一个对象，而引擎读取这些字段时并不持有 store 锁，
// 构成数据竞争（Go 的 race 检测只在真跑到的路径上才报，别指望它兜底）。
func cloneAlert(a *model.Alert) *model.Alert {
	if a == nil {
		return nil
	}
	cp := *a
	return &cp
}

// alertKey 返回告警在引擎内的唯一键。
// 节点规则用 ruleID|nodeID；服务规则用 ruleID|serviceID —— 服务 ID 与
// 节点 ID 前缀不同（s_/n_），不会互相碰撞，又能让同一条规则下的
// 多个服务各自独立计时。
func alertKey(a *model.Alert) string {
	if a.ServiceID != "" {
		return a.RuleID + "|" + a.ServiceID
	}
	return a.RuleID + "|" + a.NodeID
}

func ruleKey(ruleID, nodeID, serviceID string) string {
	if serviceID != "" {
		return ruleID + "|" + serviceID
	}
	return ruleID + "|" + nodeID
}

// isServiceMetric 判断规则是否作用于服务探测结果。
func isServiceMetric(metric string) bool {
	switch metric {
	case "service_down", "latency", "loss", "jitter", "cert_days", "domain_days":
		return true
	}
	return false
}

// isSelfMetric 判断规则是否评估控制面自身状态（不依赖任何节点/服务）。
func isSelfMetric(metric string) bool {
	return strings.HasPrefix(metric, "self_")
}

// SetHeartbeats 注入心跳项提供者（心跳/被动监测）。
func (e *Engine) SetHeartbeats(fn func() []heartbeat.Item) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.heartbeats = fn
}

// SetSelfMetrics 注入控制面自检指标提供者。
func (e *Engine) SetSelfMetrics(fn func() map[string]float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.selfMetrics = fn
}

// SetEscalation 设置未确认告警的升级提醒。afterSec 为 0 表示关闭；
// channels 为空表示沿用各规则自己的通知渠道。
func (e *Engine) SetEscalation(afterSec int, channels []string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if afterSec < 0 {
		afterSec = 0
	}
	e.escalateAfter = int64(afterSec)
	e.escalateChannels = append([]string(nil), channels...)
}

// SetNotifier 注入通知投递回调。
func (e *Engine) SetNotifier(fn func(notify.Message)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.notify = fn
}

// SetRepeat 设置重复通知间隔（秒）。
func (e *Engine) SetRepeat(sec int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.repeat = sec
}

// SetOfflineGrace 设置离线类规则的全局宽限下限（秒）。
// 只抬高不缩短：规则自己的 Duration 更长时以规则为准。
// 0 表示不干预（保持每规则 Duration 的现状）。
func (e *Engine) SetOfflineGrace(sec int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if sec < 0 {
		sec = 0
	}
	e.offlineGrace = int64(sec)
}

// SetLink 设置通知里附带的面板地址。
func (e *Engine) SetLink(link string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.link = link
}

// send 组装并投递通知。
// 取回调与 link 时短暂持锁，随即释放再调用 fn —— 投递可能耗时十余秒，
// 绝不能持锁进行，否则评估循环会被阻塞。调用方同样不得持锁。
func (e *Engine) send(a *model.Alert, resolved bool) {
	// 时间戳在加锁前取：e.now() 自己要加锁，持锁调用会自死锁。
	ts := e.now()
	e.mu.Lock()
	fn, link := e.notify, e.link
	if resolved {
		// 已恢复的条目必须无条件清掉，包括通知器为 nil 的情况
		// （engine.Start 早于 web.New 装通知器、或 Outbox=nil 时会被置空）。
		// 放在 nil 判断之后 return 会让 lastAt 永久残留，同一 key 下次越界
		// 时就会拿一个陈旧时间做「重复提醒」判断。
		delete(e.lastAt, alertKey(a))
	}
	e.mu.Unlock()
	if fn == nil {
		return
	}
	// 离线/恢复在评估过程中先攒起来，等这一轮结束再决定是单条还是合并。
	if a.Metric == "offline" {
		e.mu.Lock()
		if e.batching {
			e.batch = append(e.batch, batchItem{alert: a, resolved: resolved, ts: ts, link: link})
			e.mu.Unlock()
			return
		}
		e.mu.Unlock()
	}

	chans := e.ruleChannels(a.RuleID)

	fn(notify.Message{
		Title:      a.RuleName,
		Severity:   a.Severity,
		NodeName:   a.NodeName,
		NodeID:     a.NodeID,
		RuleID:     a.RuleID,
		RuleName:   a.RuleName,
		AlertID:    a.ID,
		Value:      a.Value,
		Resolved:   resolved,
		TS:         ts,
		Link:       link,
		Body:       a.Message,
		ChannelIDs: chans,
	})
}

// RecoverClosed 为因管理操作关闭的告警补发恢复通知，并清理引擎内跟踪状态。
// Evaluate 只处理启用中的规则，规则停用/删除/改向关闭的告警否则会静默消失。
//
// 与 Evaluate 串行：管理路径（删除/停用规则）可能在任意时刻调用，
// 若与一轮评估交错，评估可能在这条告警被关闭之后又把它写回 active，
// 留下永远无法自愈的幽灵条目。
func (e *Engine) RecoverClosed(alerts []*model.Alert, reason string) {
	e.evalMu.Lock()
	defer e.evalMu.Unlock()
	e.recoverClosedLocked(alerts, reason, "")
}

// RecoverRuleClosed 关闭整条规则的告警并清空它的全部引擎状态。
//
// 用于规则被删除或停用：这类规则不会再进入 Evaluate，
// 任何残留条目都失去清理路径。传 ruleID 而不是只传快照，是为了覆盖
// 「取快照」与「规则真正删除」之间新开的告警。
func (e *Engine) RecoverRuleClosed(ruleID string, alerts []*model.Alert, reason string) {
	e.evalMu.Lock()
	defer e.evalMu.Unlock()
	e.recoverClosedLocked(alerts, reason, ruleID)
}

// recoverClosedLocked 要求调用方已持有 evalMu（Evaluate 内部路径直接调用，
// 否则会在已经持锁的情况下二次加锁而自死锁）。
// purgeRuleID 非空时按规则前缀清空全部条目；否则只清快照里那些精确 key
// （规则只是收窄范围时，仍留在范围内的节点必须保留跟踪状态）。
func (e *Engine) recoverClosedLocked(alerts []*model.Alert, reason, purgeRuleID string) {
	var belongs func(string) bool
	if purgeRuleID != "" {
		prefix := purgeRuleID + "|"
		belongs = func(key string) bool { return strings.HasPrefix(key, prefix) }
	} else {
		keys := make(map[string]struct{}, len(alerts))
		for _, a := range alerts {
			if a != nil {
				keys[alertKey(a)] = struct{}{}
			}
		}
		belongs = func(key string) bool {
			_, ok := keys[key]
			return ok
		}
	}
	if len(alerts) > 0 || purgeRuleID != "" {
		e.mu.Lock()
		for k := range e.active {
			if belongs(k) {
				if a := e.active[k]; a != nil {
					delete(e.escAt, a.ID)
				}
				delete(e.active, k)
			}
		}
		for k := range e.since {
			if belongs(k) {
				delete(e.since, k)
			}
		}
		for k := range e.lastAt {
			if belongs(k) {
				delete(e.lastAt, k)
			}
		}
		// 恢复历史一并清掉：管理员手工关闭与规则停用都不是节点真正恢复，
		// 留着一条陈旧恢复时间会让下次掉线误判成"刚恢复又掉"的抖动。
		for k := range e.recAt {
			if belongs(k) {
				delete(e.recAt, k)
			}
		}
		e.mu.Unlock()
	}

	for _, a := range alerts {
		if a == nil {
			continue
		}
		cp := *a
		cp.Message = fmt.Sprintf("%s 的「%s」已恢复（%s）", a.NodeName, a.RuleName, reason)
		e.send(&cp, true)
	}
}

// Start 启动后台评估循环。
func (e *Engine) Start(every time.Duration) {
	go func() {
		t := time.NewTicker(every)
		defer t.Stop()
		for range t.C {
			e.Evaluate()
		}
	}()
}

// requiredDuration 返回这条规则本次需要持续满足的秒数。
//
// ignoreFlap 为真时关闭抖动抑制。它只用于派生 FlapDeferred：判定逻辑始终
// 只写在这一处，派生判定不去复述 TTL、宽限、窗口任何一道闸门，
// 以后加门或改门，派生判定自动跟上，不会留下两份漂移的口径。
func (e *Engine) requiredDuration(rule *model.AlertRule, key string, now int64, ignoreFlap bool) int64 {
	need := int64(rule.Duration)
	if need < 0 {
		need = 0
	}
	// 抖动抑制只压离线的噪声：资源类规则本来就要持续满足才触发，
	// 再叠加一层宽限只会拖慢真实告警。
	if ignoreFlap || rule.Metric != "offline" {
		return need
	}
	e.mu.Lock()
	// 全局离线宽限下限：只抬高不缩短，规则设得更长时以规则为准。
	// 与 flap 状态同锁读取，避免与 SetOfflineGrace 竞争。
	if e.offlineGrace > need {
		need = e.offlineGrace
	}
	rec, ok := e.recAt[key]
	e.mu.Unlock()
	if !ok || now-rec >= flapWindow {
		return need
	}
	if need < flapGrace {
		return flapGrace
	}
	return need
}

// FlapDeferred 报告这一轮是否只因抖动抑制而停在未触发：
// 拿掉恢复历史之后本会触发，带上之后还不触发。
//
// 字面意思就是它的定义，所以实现就是跑两遍同一个判定、比较结果——
// 而不是把"窗口内再掉""抖动宽限"这些条件再写一遍。
func (e *Engine) FlapDeferred(rule *model.AlertRule, nodeID string, first, now int64) bool {
	key := rule.ID + "|" + nodeID
	without := now-first >= e.requiredDuration(rule, key, now, true)
	with := now-first >= e.requiredDuration(rule, key, now, false)
	return without && !with
}

// trackNodeStates 记录节点上下线事件，供公开活动流展示。
func (e *Engine) trackNodeStates(nodes []*model.Node, now int64) {
	type transition struct{ id, name, status, prev string }
	var hooks []transition
	e.mu.Lock()
	seen := make(map[string]struct{}, len(nodes))
	for _, n := range nodes {
		seen[n.ID] = struct{}{}
		_, ts, _ := e.st.Latest(n.ID)
		st := store.NodeState(ts, now)
		prev, ok := e.states[n.ID]
		e.states[n.ID] = st
		if !ok || prev == st {
			continue
		}
		switch {
		case st == model.NodeStateOffline && prev != model.NodeStateNoData:
			e.st.AddEvent(model.Event{
				TS: now, Kind: "node_offline", Level: model.LevelCritical,
				NodeID: n.ID, NodeName: n.Name,
				Text: n.Name + " 已失联",
			})
			hooks = append(hooks, transition{n.ID, n.Name, model.NodeStateOffline, prev})
		case st == model.NodeStateOnline && prev == model.NodeStateOffline:
			e.st.AddEvent(model.Event{
				TS: now, Kind: "node_online", Level: model.LevelInfo,
				NodeID: n.ID, NodeName: n.Name,
				Text: n.Name + " 已恢复在线",
			})
			hooks = append(hooks, transition{n.ID, n.Name, model.NodeStateOnline, prev})
		}
	}
	for id := range e.states {
		if _, ok := seen[id]; !ok {
			delete(e.states, id)
		}
	}
	fn := e.nodeStatus
	e.mu.Unlock()
	if fn != nil {
		for _, h := range hooks {
			fn(h.id, h.name, h.status, h.prev)
		}
	}
}

// flushOfflineBatch 把本轮攒下的离线/恢复通知投递出去。
//
// 单台保持原来的逐条消息（标题=规则名、正文=该节点描述），
// 两台以上合成一条：标题给出数量，正文按"名称、名称、名称（共 N 台）"列出。
// 合并只发生在同一轮评估内——跨轮次的离线仍然各自成条，
// 否则一台缓慢掉线会把另一台几分钟前的告警也吞进同一条消息里。
func (e *Engine) flushOfflineBatch() {
	e.mu.Lock()
	items := e.batch
	e.batch = nil
	e.mu.Unlock()
	if len(items) == 0 {
		return
	}
	if len(items) == 1 {
		it := items[0]
		e.emit(it.alert, it.resolved, it.ts, it.link)
		return
	}

	var down, up []batchItem
	for _, it := range items {
		if it.resolved {
			up = append(up, it)
		} else {
			down = append(down, it)
		}
	}
	e.emitMerged(down, false)
	e.emitMerged(up, true)
}

// emitMerged 投递一组（>=2 台）合并通知。
func (e *Engine) emitMerged(items []batchItem, resolved bool) {
	if len(items) == 0 {
		return
	}
	if len(items) == 1 {
		it := items[0]
		e.emit(it.alert, it.resolved, it.ts, it.link)
		return
	}
	names := make([]string, 0, len(items))
	sev := "info"
	ruleID, ruleName := items[0].alert.RuleID, items[0].alert.RuleName
	sameRule := true
	for _, it := range items {
		names = append(names, it.alert.NodeName)
		if notify.SeverityRank(it.alert.Severity) > notify.SeverityRank(sev) {
			sev = it.alert.Severity
		}
		if it.alert.RuleID != ruleID {
			sameRule = false
		}
	}
	if !sameRule {
		// 不同规则不共用 RuleID：否则静默只按其中一条规则生效，
		// 用户会以为"整类离线都被静默了"。
		ruleID, ruleName = "", ""
	}
	title := fmt.Sprintf("%d 台节点失联", len(items))
	verb := "失联"
	if resolved {
		title = fmt.Sprintf("%d 台节点恢复", len(items))
		verb = "恢复"
	}
	body := fmt.Sprintf("%s %s（同一轮检测）", strings.Join(names, "、"), verb)
	// 合并通知只在"同一条规则"时才沿用该规则的渠道：跨规则的合并
	// （ruleID 已置空）无处可依，只能发给全部渠道 —— 漏报比多发严重。
	chans := e.ruleChannels(ruleID)
	e.emitMessage(notify.Message{
		Title:      title,
		Body:       body,
		Severity:   sev,
		RuleID:     ruleID,
		RuleName:   ruleName,
		Resolved:   resolved,
		TS:         items[0].ts,
		Link:       items[0].link,
		ChannelIDs: chans,
	})
}

// emit 按单条告警的原始形态投递（与合并前的行为一致）。
func (e *Engine) emit(a *model.Alert, resolved bool, ts int64, link string) {
	e.emitMessage(notify.Message{
		Title:      a.RuleName,
		Severity:   a.Severity,
		NodeName:   a.NodeName,
		NodeID:     a.NodeID,
		RuleID:     a.RuleID,
		RuleName:   a.RuleName,
		AlertID:    a.ID,
		Value:      a.Value,
		Resolved:   resolved,
		TS:         ts,
		Link:       link,
		Body:       a.Message,
		ChannelIDs: e.ruleChannels(a.RuleID),
	})
}

// ruleChannels 解析规则当前配置的通知渠道。
//
// 三处投递路径（send / emit / emitMerged）都必须走这里 —— 只在其中一处
// 接线的话，离线类告警会静默丢失渠道选择，而这类告警恰恰最常见。
// 规则已删除时返回空（=全部启用渠道）：恢复通知也不能凭空消失。
func (e *Engine) ruleChannels(ruleID string) []string {
	if ruleID == "" || e.st == nil {
		return nil
	}
	r, ok := e.st.Rule(ruleID)
	if !ok {
		return nil
	}
	return r.Channels
}

func (e *Engine) emitMessage(m notify.Message) {
	e.mu.Lock()
	fn := e.notify
	e.mu.Unlock()
	if fn == nil {
		return
	}
	fn(m)
}

// Evaluate 执行一轮评估。
// closeNodeRule 关闭某节点在某规则下的活跃告警并清空引擎状态，
// 用于计划维护、台账级豁免与规则范围调整三类"不再评估"的收尾。
// 三处必须走同一条路径：漏清 since/active 的话，恢复评估后同一条
// 告警会被判成"已经持续很久"而立即触发。
func (e *Engine) closeNodeRule(rule *model.AlertRule, n *model.Node, key, reason string) {
	e.mu.Lock()
	prev := e.active[key]
	if prev != nil {
		delete(e.escAt, prev.ID)
	}
	delete(e.since, key)
	delete(e.active, key)
	delete(e.lastAt, key)
	delete(e.recAt, key)
	e.mu.Unlock()
	if e.st.ResolveAlert(rule.ID, n.ID) {
		if prev == nil {
			prev = &model.Alert{
				RuleID: rule.ID, RuleName: rule.Name,
				NodeID: n.ID, NodeName: n.Name,
				Severity: rule.Severity,
			}
		}
		e.recoverClosedLocked([]*model.Alert{prev}, reason, "")
	}
}

func (e *Engine) Evaluate() {
	e.evalMu.Lock()
	defer e.evalMu.Unlock()

	// 本轮内的离线/恢复先攒着，结束时统一投递：
	// 单台照旧一条，多台合成一条（机房掉线不再刷屏）。
	e.mu.Lock()
	e.batching = true
	e.batch = nil
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		e.batching = false
		e.mu.Unlock()
		e.flushOfflineBatch()
	}()

	nodes := e.st.Nodes()
	rules := e.st.Rules()
	now := e.now()

	// 计划维护窗口内的节点不做评估：计划内重启会让"节点失联"规则刷一屏告警，
	// 这些告警既无用又会掩盖真正的故障。已在维护中的节点，
	// 其既有活跃告警以"计划维护"为由关闭，避免挂到窗口结束才自愈。
	maintGlobal, maintNodes := e.st.MaintenanceAt(now)

	// 上下线事件独立于规则：即使没有启用离线规则，公开活动流也应能看到
	// 节点掉线/恢复。只在状态真正变化时记录，避免每轮评估刷事件。
	e.trackNodeStates(nodes, now)

	// 本轮实际评估到的 key，用于清理引擎状态：
	// 节点被删除或规则被停用后，它们不再进入下面的循环，
	// 其 since/active/lastAt 条目会永久残留（内存泄漏），
	// 且停用规则名下的活跃告警会永远挂在「进行中」无法自愈。
	seen := make(map[string]struct{}, len(rules)*len(nodes))

	for _, rule := range rules {
		if !rule.Enabled {
			// 停用规则：关闭遗留活跃告警并补发恢复通知，避免静默消失
			e.recoverClosedLocked(e.st.ResolveRuleAlerts(rule.ID), "规则已停用", rule.ID)
			continue
		}
		if isServiceMetric(rule.Metric) {
			// 服务规则在下面按服务维度评估；节点循环只处理节点指标。
			continue
		}
		if isSelfMetric(rule.Metric) {
			// 控制面自检规则不挂在任何节点上，稍后单独评估一轮。
			continue
		}
		if isHeartbeatMetric(rule.Metric) {
			// 心跳规则按心跳项评估（不挂任何节点）。
			e.evaluateHeartbeats(rule, now, seen)
			continue
		}
		for _, n := range nodes {
			key := rule.ID + "|" + n.ID
			// 全局窗口覆盖所有节点；节点级窗口优先用于展示更具体的标题。
			m := maintNodes[n.ID]
			if m == nil {
				m = maintGlobal
			}
			if m != nil {
				e.closeNodeRule(rule, n, key, maintenanceReason(m))
				continue
			}
			// 台账级豁免：与计划维护同一收尾路径。经常计划重启/迁移中的
			// 机器开着豁免，关掉后这里的清理保证恢复评估时不误判"已持续很久"。
			if n.AlertExempt {
				e.closeNodeRule(rule, n, key, "节点告警豁免")
				continue
			}
			if !ruleApplies(rule, n) {
				// 规则改为定向后，原先命中但已不在范围内的节点需要关闭告警，
				// 否则会留下永远无人恢复的「进行中」条目。
				e.closeNodeRule(rule, n, key, "规则范围已调整")
				continue
			}
			seen[key] = struct{}{}
			val, breached := e.check(rule, n, now)

			if !breached {
				e.mu.Lock()
				delete(e.since, key)
				prev, wasActive := e.active[key]
				if prev != nil {
					delete(e.escAt, prev.ID)
				}
				delete(e.active, key)
				if wasActive {
					// 记下恢复时刻，供抖动抑制使用：下一次再掉线时据此判断
					// 是不是"刚恢复又掉"的抖动。未真正告警过的（wasActive 为假）
					// 不算一次恢复，否则会平白抬高下一次的门槛。
					e.recAt[key] = now
				}
				e.mu.Unlock()

				resolved := e.st.ResolveAlert(rule.ID, n.ID)
				if wasActive || resolved {
					a := &model.Alert{
						RuleID: rule.ID, RuleName: rule.Name,
						NodeID: n.ID, NodeName: n.Name,
						Severity: rule.Severity, Value: val,
						Message: fmt.Sprintf("%s 的「%s」已恢复", n.Name, rule.Name),
						Metric:  rule.Metric,
					}
					if prev != nil {
						a.ID = prev.ID
					}
					// 只在实际关闭了一条告警时记录活动，避免每轮评估都刷事件。
					if wasActive {
						e.st.AddEvent(model.Event{
							TS: now, Kind: "alert_resolved", Level: model.LevelInfo,
							NodeID: n.ID, NodeName: n.Name,
							Text: fmt.Sprintf("%s 的「%s」已恢复", n.Name, rule.Name),
						})
					}
					e.send(a, true)
				}
				continue
			}

			// 记录首次越界时间，满足持续时长才告警
			e.mu.Lock()
			first, ok := e.since[key]
			if !ok {
				e.since[key] = now
				first = now
			}
			e.mu.Unlock()

			need := e.requiredDuration(rule, key, now, false)
			if now-first < need {
				continue
			}

			a := &model.Alert{
				ID:        fmt.Sprintf("al_%d_%s_%s", now, rule.ID, n.ID),
				RuleID:    rule.ID,
				RuleName:  rule.Name,
				NodeID:    n.ID,
				NodeName:  n.Name,
				Severity:  rule.Severity,
				Value:     val,
				Message:   e.describeAlert(rule, n, val, now),
				StartedAt: first,
				// 仅供引擎内部判断（离线合并），不出现在 API 里。
				Metric: rule.Metric,
			}
			isNew, exists := e.st.OpenAlert(a)
			if !exists {
				// 节点或规则在评估期间被删除，跳过，避免留下僵尸告警
				continue
			}

			// 通知：新告警立即发，已在告警中的按 repeat 间隔重发。
			// 重启后 Store 里仍有未恢复告警、但内存 active 为空时，
			// 只恢复跟踪状态，不能当成新告警重复通知。
			e.mu.Lock()
			_, tracked := e.active[key]
			last := e.lastAt[key]
			repeat := e.repeat
			if !tracked && !isNew {
				e.active[key] = cloneAlert(a)
				e.lastAt[key] = now
			}
			e.mu.Unlock()

			fire := isNew
			// 已确认的告警不再重复提醒：确认的含义就是「有人在处理，别再刷」。
			if tracked && !fire && repeat > 0 && now-last >= int64(repeat) && a.AckedAt == 0 {
				fire = true
			}
			if fire {
				e.mu.Lock()
				e.active[key] = cloneAlert(a)
				e.lastAt[key] = now
				e.mu.Unlock()
				if isNew {
					e.st.AddEvent(model.Event{
						TS: now, Kind: "alert_opened", Level: rule.Severity,
						NodeID: n.ID, NodeName: n.Name, Text: a.Message,
					})
				}
				e.send(a, false)
			}
		}
	}

	// 服务类规则按服务维度独立评估。
	// 不能把它们挂在节点循环里：节点离线时指标类规则会被跳过，
	// 但服务探测仍然有效，而且证书剩余天数与节点在线状态无关。
	nodeByID := make(map[string]*model.Node, len(nodes))
	for _, n := range nodes {
		nodeByID[n.ID] = n
	}
	services := e.st.Services()
	for _, rule := range rules {
		if !rule.Enabled || !isServiceMetric(rule.Metric) {
			continue
		}
		for _, sv := range services {
			n := nodeByID[sv.NodeID]
			if n == nil {
				continue
			}
			key := ruleKey(rule.ID, n.ID, sv.ID)
			applies := serviceInScope(rule, sv) && ruleApplies(rule, n)
			m := maintNodes[n.ID]
			if m == nil {
				m = maintGlobal
			}
			// 台账级豁免必须同时覆盖服务类规则：用户勾「告警豁免」的语义是
			// 「这台机器上什么都别报」，只豁免指标却继续报探测失败，
			// 与设置项的描述直接矛盾（也正好打脸"把机器摘出告警"的用法）。
			if !sv.Enabled || !applies || m != nil || n.AlertExempt {
				reason := "规则范围已调整"
				switch {
				case !sv.Enabled:
					reason = "服务已停用"
				case m != nil:
					reason = maintenanceReason(m)
				case n.AlertExempt:
					reason = "节点告警豁免"
				}
				e.mu.Lock()
				prev := e.active[key]
				if prev != nil {
					delete(e.escAt, prev.ID)
				}
				delete(e.since, key)
				delete(e.active, key)
				delete(e.lastAt, key)
				delete(e.recAt, key)
				e.mu.Unlock()
				if e.st.ResolveServiceAlert(rule.ID, sv.ID) {
					if prev == nil {
						prev = &model.Alert{
							RuleID: rule.ID, RuleName: rule.Name,
							NodeID: n.ID, NodeName: n.Name,
							ServiceID: sv.ID, ServiceName: sv.Name,
							Severity: rule.Severity,
						}
					}
					e.recoverClosedLocked([]*model.Alert{prev}, reason, "")
				}
				continue
			}
			seen[key] = struct{}{}
			val, breached, known := e.checkService(rule, sv.ID, now)
			if !known && !breached {
				// 从未探测过的服务不产生指标类告警；service_down 会在
				// checkService 里直接把「没有结果」判为故障。
				e.mu.Lock()
				delete(e.since, key)
				prev, wasActive := e.active[key]
				delete(e.active, key)
				e.mu.Unlock()
				if wasActive {
					e.send(&model.Alert{
						ID: prev.ID, RuleID: rule.ID, RuleName: rule.Name,
						NodeID: n.ID, NodeName: n.Name,
						ServiceID: sv.ID, ServiceName: sv.Name,
						Severity: rule.Severity,
						Message:  fmt.Sprintf("%s / %s 的「%s」已恢复", n.Name, sv.Name, rule.Name),
					}, true)
				}
				e.st.ResolveServiceAlert(rule.ID, sv.ID)
				continue
			}

			if !breached {
				e.mu.Lock()
				delete(e.since, key)
				prev, wasActive := e.active[key]
				if prev != nil {
					delete(e.escAt, prev.ID)
				}
				delete(e.active, key)
				if wasActive {
					e.recAt[key] = now
				}
				e.mu.Unlock()
				resolved := e.st.ResolveServiceAlert(rule.ID, sv.ID)
				if wasActive || resolved {
					a := &model.Alert{
						RuleID: rule.ID, RuleName: rule.Name,
						NodeID: n.ID, NodeName: n.Name,
						ServiceID: sv.ID, ServiceName: sv.Name,
						Severity: rule.Severity, Value: val,
						Message: fmt.Sprintf("%s / %s 的「%s」已恢复", n.Name, sv.Name, rule.Name),
					}
					if prev != nil {
						a.ID = prev.ID
					}
					if wasActive {
						e.st.AddEvent(model.Event{
							TS: now, Kind: "alert_resolved", Level: model.LevelInfo,
							NodeID: n.ID, NodeName: n.Name, Text: a.Message,
						})
					}
					e.send(a, true)
				}
				continue
			}

			e.mu.Lock()
			first, ok := e.since[key]
			if !ok {
				e.since[key] = now
				first = now
			}
			e.mu.Unlock()
			need := e.requiredDuration(rule, key, now, false)
			if now-first < need {
				continue
			}

			a := &model.Alert{
				ID:          fmt.Sprintf("al_%d_%s_%s", now, rule.ID, sv.ID),
				RuleID:      rule.ID,
				RuleName:    rule.Name,
				NodeID:      n.ID,
				NodeName:    n.Name,
				ServiceID:   sv.ID,
				ServiceName: sv.Name,
				Severity:    rule.Severity,
				Value:       val,
				Message:     describeService(rule, n.Name, sv.Name, val),
				StartedAt:   first,
			}
			isNew, exists := e.st.OpenAlert(a)
			if !exists {
				continue
			}
			e.mu.Lock()
			_, tracked := e.active[key]
			last := e.lastAt[key]
			repeat := e.repeat
			if !tracked && !isNew {
				e.active[key] = cloneAlert(a)
				e.lastAt[key] = now
			}
			e.mu.Unlock()
			fire := isNew
			// 已确认的告警不再重复提醒：确认的含义就是「有人在处理，别再刷」。
			if tracked && !fire && repeat > 0 && now-last >= int64(repeat) && a.AckedAt == 0 {
				fire = true
			}
			if fire {
				e.mu.Lock()
				e.active[key] = cloneAlert(a)
				e.lastAt[key] = now
				e.mu.Unlock()
				if isNew {
					e.st.AddEvent(model.Event{
						TS: now, Kind: "alert_opened", Level: rule.Severity,
						NodeID: n.ID, NodeName: n.Name, Text: a.Message,
					})
				}
				e.send(a, false)
			}
		}
	}

	// 控制面自检规则单独评估：不挂节点、不受节点维护窗口/告警豁免影响。
	e.evaluateSelfRules(rules, now, seen)

	// 清理本轮未评估到的 key（节点被删或规则被停用/删除）。
	// 否则 since/active/lastAt 会随节点与规则的增删无限增长。
	e.mu.Lock()
	for k := range e.since {
		if _, ok := seen[k]; !ok {
			delete(e.since, k)
		}
	}
	for k := range e.active {
		if _, ok := seen[k]; !ok {
			if a := e.active[k]; a != nil {
				delete(e.escAt, a.ID)
			}
			delete(e.active, k)
			delete(e.lastAt, k)
		}
	}
	for k := range e.lastAt {
		if _, ok := seen[k]; !ok {
			delete(e.lastAt, k)
		}
	}
	for k := range e.recAt {
		if _, ok := seen[k]; !ok {
			delete(e.recAt, k)
		}
	}
	e.mu.Unlock()

	// 未确认升级：本轮评估与清理完成后，对仍在持续、未确认、超过阈值的
	// 告警追加一次升级提醒（同一告警只升级一次；已确认/已恢复的跳过）。
	e.escalateUnacked(now)
}

// ruleApplies 判断规则是否作用于该节点。
// NodeIDs 与 Groups 都为空表示全部节点；否则按节点 ID 或分组做「或」匹配。
func ruleApplies(rule *model.AlertRule, n *model.Node) bool {
	if len(rule.NodeIDs) == 0 && len(rule.Groups) == 0 {
		return true
	}
	for _, id := range rule.NodeIDs {
		if id == n.ID {
			return true
		}
	}
	if n.Group != "" {
		for _, g := range rule.Groups {
			if g == n.Group {
				return true
			}
		}
	}
	return false
}

// serviceInScope 判断服务是否在规则的 ServiceIDs 范围内。
func serviceInScope(rule *model.AlertRule, sv *model.Service) bool {
	if len(rule.ServiceIDs) == 0 {
		return true
	}
	for _, id := range rule.ServiceIDs {
		if id == sv.ID {
			return true
		}
	}
	return false
}

// maintenanceReason 生成维护窗口的恢复原因。
// 带上窗口标题，让恢复通知能说清"因为哪次维护"，而不是一句笼统的"计划维护"。
func maintenanceReason(m *model.Maintenance) string {
	if m == nil || m.Title == "" {
		return "计划维护"
	}
	return "计划维护：" + m.Title
}

// check 返回当前值与是否越界。
func (e *Engine) check(rule *model.AlertRule, n *model.Node, now int64) (float64, bool) {
	nodeID := n.ID
	m, ts, ok := e.st.Latest(nodeID)

	// 离线判定与指标无关
	if rule.Metric == "offline" {
		// 从未上报过的节点：ts 为 0，不能直接算 now-ts（会得到整个 Unix 时间戳）
		if !ok {
			return 0, true
		}
		if now-ts > store.OnlineWindow {
			return float64(now - ts), true
		}
		return 0, false
	}

	// 趋势预测指标（pred_*）：基于历史/周期用量外推，不要求当前越线。
	// 在线检查必须在它之前：节点离线时历史不再更新，不能拿过期趋势继续告警。
	if isTrendMetric(rule.Metric) {
		if !ok || now-ts > store.OnlineWindow {
			return 0, false
		}
		v, valid := e.trendValue(rule.Metric, nodeID, now)
		if !valid {
			return 0, false
		}
		if rule.Op == "lt" {
			return v, v < rule.Threshold
		}
		return v, v > rule.Threshold
	}

	if rule.Metric == "traffic_quota" {
		if n.TrafficQuotaGB <= 0 {
			return 0, false
		}
		// 用量必须走 TrafficUsage().Used：节点可能配置了单边或取大者口径，
		// 这里自己把收发相加会让单边计费的节点提前报「配额超限」。
		used := e.st.TrafficUsage(nodeID)
		gb := float64(used.Used) / (1 << 30)
		pct := gb / n.TrafficQuotaGB * 100
		switch rule.Op {
		case "lt":
			return pct, pct < rule.Threshold
		default:
			return pct, pct > rule.Threshold
		}
	}

	if !ok || now-ts > store.OnlineWindow {
		return 0, false // 已离线时不重复触发指标类告警
	}

	// 容器生命周期 / 主机重启：指标值是「最近 ContainerEventWindow 内的事件数」。
	// 事件由 store 在 Agent 上报时按节点差分产生；窗口外的旧事件不计入，因此
	// 事件过期后计数归零、告警自动恢复。无需阈值：只要窗口内有该类事件即触发，
	// 事件数写入告警 Value 供展示；规则 Duration 仍按引擎既有语义追加持续时间。
	if model.IsContainerEventType(rule.Metric) {
		events := e.containerEventsForMetric(nodeID, rule.Metric, now)
		total := containerEventTotal(events)
		return float64(total), total > 0
	}

	var v float64
	switch rule.Metric {
	case "cpu":
		v = m.CPUPct
	case "mem":
		v = pct(m.MemUsed, m.MemTotal)
	case "disk":
		v = pct(m.DiskUsed, m.DiskTotal)
	case "swap":
		v = pct(m.SwapUsed, m.SwapTotal)
	case "load":
		v = m.Load1
	case "load5":
		v = m.Load5
	case "load15":
		v = m.Load15
	case "tcp_conn":
		v = float64(m.TCPConn)
	case "procs":
		v = float64(m.Procs)
	case "temp":
		// 0 = 节点没有温度传感器：按"无数据"处理，不触发也不维持告警。
		// 不能把 0 当成读数 —— 那会让 gt 规则永远不响、lt 规则永远在响。
		if m.TempC <= 0 {
			return 0, false
		}
		v = m.TempC
	case "steal":
		v = m.StealPct
	case "iowait":
		v = m.IowaitPct
	case "conntrack":
		// 未加载 nf_conntrack 模块的非 Linux/容器节点没有该数据，不参与评估。
		if m.ConntrackMax == 0 {
			return 0, false
		}
		v = pct(m.ConntrackUsed, m.ConntrackMax)
	case "disk_health":
		worst, ok := diskHealthValue(m.Disks)
		if !ok {
			return 0, false
		}
		v = float64(worst)
	case "inode":
		// 部分文件系统不提供 inode 计数（InodeTotal=0），按无数据处理。
		if m.InodeTotal == 0 {
			return 0, false
		}
		v = pct(m.InodeUsed, m.InodeTotal)
	case "raid_degraded":
		// 未使用 mdadm 软 RAID 的节点没有数据，不参与评估。
		if len(m.RAIDs) == 0 {
			return 0, false
		}
		n := 0
		for _, r := range m.RAIDs {
			if r.Degraded || r.State != "active" || (r.Total > 0 && r.Active < r.Total) {
				n++
			}
		}
		v = float64(n)
	case "psi_cpu", "psi_mem", "psi_io":
		// 内核 <4.20 / 未启用 PSI / 容器未挂载 /proc/pressure 时没有数据，不参与评估。
		if m.PSI == nil {
			return 0, false
		}
		switch rule.Metric {
		case "psi_cpu":
			v = m.PSI.CPU.Some10
		case "psi_mem":
			v = m.PSI.Mem.Some10
		default:
			v = m.PSI.IO.Some10
		}
	case "disk_io", "disk_await":
		// 首次采样只有基线、非 Linux 节点或旧 Agent 没有数据，不参与评估。
		if m.DiskIO == nil {
			return 0, false
		}
		if rule.Metric == "disk_io" {
			v = m.DiskIO.UtilPct
		} else {
			v = m.DiskIO.AwaitMs
		}
	case "cpu_core":
		// 首次采样或非 Linux 节点没有单核峰值数据，不参与评估。
		if m.CPUMaxCore == nil {
			return 0, false
		}
		v = *m.CPUMaxCore
	default:
		return 0, false
	}

	switch rule.Op {
	case "lt":
		return v, v < rule.Threshold
	default: // gt
		return v, v > rule.Threshold
	}
}

// checkService 返回服务指标当前值、是否越界、以及是否有可用数据。
// 无数据时只有 service_down 视为故障；延迟/证书类指标静默等待首个探测结果，
// 避免新建服务在第一次探测前就误报。
func (e *Engine) checkService(rule *model.AlertRule, serviceID string, now int64) (float64, bool, bool) {
	ts, latency, ok, certDays, has := e.st.ServiceLastFull(serviceID)
	if rule.Metric == "service_down" {
		if !has {
			return 0, true, true
		}
		return 0, !ok, true
	}
	if !has {
		return 0, false, false
	}
	_ = ts
	_ = now
	var v float64
	switch rule.Metric {
	case "latency":
		if !ok {
			return 0, false, true
		}
		v = float64(latency)
	case "cert_days":
		if certDays < 0 {
			// 非 TLS 服务不参与证书规则。
			return 0, false, false
		}
		v = float64(certDays)
	case "domain_days":
		// 只对 domain 探测生效；其他类型的服务没有域名到期数据，不参与评估。
		sv, ok := e.st.Service(serviceID)
		if !ok || sv.Type != "domain" {
			return 0, false, false
		}
		days, has := e.st.ServiceLastDomainDays(serviceID)
		if !has {
			return 0, false, false
		}
		v = float64(days)
	case "loss", "jitter":
		st := e.st.ServiceStats(serviceID, now-3600)
		if !st.Has {
			return 0, false, false
		}
		if rule.Metric == "loss" {
			v = st.LossPct
		} else {
			v = st.JitterMs
		}
	default:
		return 0, false, false
	}
	switch rule.Op {
	case "lt":
		return v, v < rule.Threshold, true
	default:
		return v, v > rule.Threshold, true
	}
}

// diskHealthValue 把各磁盘健康状态折算成可比较的等级：0 正常、1 警告、2 严重。
// 只上报 unknown（或没有磁盘）时返回 ok=false，不参与告警评估。
func diskHealthValue(disks []model.DiskInfo) (int, bool) {
	worst := 0
	found := false
	for _, d := range disks {
		switch d.Health {
		case "ok":
			found = true
		case "warning":
			found = true
			if worst < 1 {
				worst = 1
			}
		case "critical":
			found = true
			worst = 2
		}
	}
	return worst, found
}

func pct(used, total uint64) float64 {
	if total == 0 {
		return 0
	}
	return float64(used) / float64(total) * 100
}

func describe(rule *model.AlertRule, node string, v float64) string {
	// op 决定措辞：lt 规则（例如"可用率低于 X"）说"超过阈值"是错的
	rel := "超过"
	if rule.Op == "lt" {
		rel = "低于"
	}
	switch rule.Metric {
	case "offline":
		if v <= 0 {
			return fmt.Sprintf("%s 从未上报过数据（Agent 未部署或配置有误）", node)
		}
		return fmt.Sprintf("%s 已失联 %s", node, humanDur(int64(v)))
	case "cpu", "mem", "disk", "swap":
		return fmt.Sprintf("%s %s 使用率 %.1f%%，%s阈值 %.0f%%",
			node, metricName(rule.Metric), v, rel, rule.Threshold)
	case "load", "load5", "load15":
		return fmt.Sprintf("%s %s %.2f，%s阈值 %.2f",
			node, metricName(rule.Metric), v, rel, rule.Threshold)
	case "tcp_conn":
		return fmt.Sprintf("%s TCP 连接数 %.0f，%s阈值 %.0f", node, v, rel, rule.Threshold)
	case "procs":
		return fmt.Sprintf("%s 进程数 %.0f，%s阈值 %.0f", node, v, rel, rule.Threshold)
	case "temp":
		return fmt.Sprintf("%s 温度 %.1f℃，%s阈值 %.0f℃（取 hwmon 传感器的最高值）",
			node, v, rel, rule.Threshold)
	case "steal":
		return fmt.Sprintf("%s CPU steal %.1f%%，%s阈值 %.0f%%（宿主机偷走的时间片）",
			node, v, rel, rule.Threshold)
	case "iowait":
		return fmt.Sprintf("%s CPU iowait %.1f%%，%s阈值 %.0f%%", node, v, rel, rule.Threshold)
	case "conntrack":
		return fmt.Sprintf("%s 连接跟踪表使用率 %.1f%%，%s阈值 %.0f%%", node, v, rel, rule.Threshold)
	case "disk_health":
		state := "正常"
		switch int(v) {
		case 1:
			state = "警告"
		case 2:
			state = "严重"
		}
		return fmt.Sprintf("%s 磁盘健康状态：%s，%s阈值 %d（0=正常，1=警告，2=严重）",
			node, state, rel, int(rule.Threshold))
	case "inode":
		return fmt.Sprintf("%s inode 使用率 %.1f%%，%s阈值 %.0f%%", node, v, rel, rule.Threshold)
	case "raid_degraded":
		return fmt.Sprintf("%s 有 %d 个软 RAID 阵列处于降级/异常状态，%s阈值 %d",
			node, int(v), rel, int(rule.Threshold))
	case "psi_cpu":
		return fmt.Sprintf("%s CPU 压力（PSI）%.1f%%，%s阈值 %.0f%%（近 10 秒至少一个任务等待 CPU 的时间占比）",
			node, v, rel, rule.Threshold)
	case "psi_mem":
		return fmt.Sprintf("%s 内存压力（PSI）%.1f%%，%s阈值 %.0f%%（近 10 秒至少一个任务等待内存的时间占比）",
			node, v, rel, rule.Threshold)
	case "psi_io":
		return fmt.Sprintf("%s I/O 压力（PSI）%.1f%%，%s阈值 %.0f%%（近 10 秒至少一个任务等待 I/O 的时间占比）",
			node, v, rel, rule.Threshold)
	case "disk_io":
		return fmt.Sprintf("%s 磁盘 I/O 利用率 %.1f%%，%s阈值 %.0f%%（所有整盘中的最高值）",
			node, v, rel, rule.Threshold)
	case "disk_await":
		return fmt.Sprintf("%s 磁盘平均等待 %.1fms，%s阈值 %.0fms（本轮有 IO 的磁盘中的最高值）",
			node, v, rel, rule.Threshold)
	case "cpu_core":
		return fmt.Sprintf("%s 单核最高 CPU 使用率 %.1f%%，%s阈值 %.0f%%（所有核心中的最大值）",
			node, v, rel, rule.Threshold)
	case "traffic_quota":
		if rule.Op == "lt" {
			return fmt.Sprintf("%s 本月流量使用率 %.1f%%，低于阈值 %.0f%%", node, v, rule.Threshold)
		}
		return fmt.Sprintf("%s 本月流量使用率 %.1f%%，%s阈值 %.0f%%（配额按节点设置）",
			node, v, rel, rule.Threshold)
	case "pred_disk_days":
		return fmt.Sprintf("%s 按最近趋势预计 %.1f 天后磁盘写满，%s阈值 %.0f 天", node, v, rel, rule.Threshold)
	case "pred_traffic_days":
		return fmt.Sprintf("%s 按当前周期速率预计 %.1f 天后流量配额耗尽，%s阈值 %.0f 天", node, v, rel, rule.Threshold)
	}
	return fmt.Sprintf("%s %s = %.2f", node, rule.Metric, v)
}

// describeService 生成服务类告警文案。服务名与节点名同时出现，
// 因为同一节点上可能配置了多个探测目标。
func describeService(rule *model.AlertRule, node, service string, v float64) string {
	rel := "超过"
	if rule.Op == "lt" {
		rel = "低于"
	}
	switch rule.Metric {
	case "service_down":
		return fmt.Sprintf("%s / %s 探测失败", node, service)
	case "latency":
		return fmt.Sprintf("%s / %s 延迟 %.0fms，%s阈值 %.0fms",
			node, service, v, rel, rule.Threshold)
	case "loss":
		return fmt.Sprintf("%s / %s 丢包率 %.1f%%，%s阈值 %.0f%%",
			node, service, v, rel, rule.Threshold)
	case "jitter":
		return fmt.Sprintf("%s / %s 抖动 %.1fms，%s阈值 %.0fms",
			node, service, v, rel, rule.Threshold)
	case "cert_days":
		return fmt.Sprintf("%s / %s TLS 证书剩余 %.0f 天，%s阈值 %.0f 天",
			node, service, v, rel, rule.Threshold)
	case "domain_days":
		return fmt.Sprintf("%s / %s 域名到期剩余 %.0f 天，%s阈值 %.0f 天",
			node, service, v, rel, rule.Threshold)
	}
	return fmt.Sprintf("%s / %s %s = %.2f", node, service, rule.Metric, v)
}

func metricName(m string) string {
	switch m {
	case "cpu":
		return "CPU"
	case "mem":
		return "内存"
	case "disk":
		return "磁盘"
	case "swap":
		return "Swap"
	case "load":
		return "1 分钟负载"
	case "load5":
		return "5 分钟负载"
	case "load15":
		return "15 分钟负载"
	case "temp":
		return "温度"
	}
	return m
}

// isContainerEventMetric 判断规则是否为容器生命周期/主机重启事件类指标。
func isContainerEventMetric(m string) bool { return model.IsContainerEventType(m) }

// containerEventsForMetric 返回节点在事件有效窗口内、指定类型的事件（升序）。
func (e *Engine) containerEventsForMetric(nodeID, metric string, now int64) []model.ContainerEvent {
	all := e.st.ContainerEvents(nodeID, now-model.ContainerEventWindow)
	var out []model.ContainerEvent
	for _, ev := range all {
		if ev.Type == metric {
			out = append(out, ev)
		}
	}
	return out
}

// describeAlert 生成节点类告警的消息：事件类指标需要从窗口内事件构造摘要，
// 其余指标沿用 describe。
func (e *Engine) describeAlert(rule *model.AlertRule, n *model.Node, v float64, now int64) string {
	if isContainerEventMetric(rule.Metric) {
		return e.describeContainerEvent(rule, n, now)
	}
	return describe(rule, n.Name, v)
}

// eventWindowLabel 是事件窗口的中文可读长度（当前 15 分钟）。
func eventWindowLabel() string {
	return humanDur(model.ContainerEventWindow)
}

// containerEventWeight 是单条事件计入指标值的权重：聚合的「容器消失」事件
// 代表 Count 个容器，其余事件（含可指认的消失）每条计 1。
func containerEventWeight(ev *model.ContainerEvent) int {
	if ev.Count > 1 {
		return ev.Count
	}
	return 1
}

// containerEventTotal 返回事件集合按权重合计的容器/事件数（即告警指标值）。
func containerEventTotal(events []model.ContainerEvent) int {
	total := 0
	for i := range events {
		total += containerEventWeight(&events[i])
	}
	return total
}

// alertContainerName 取事件里的容器显示名：优先名称，其次 ID（都做清洗与截断，
// 容器名来自 Agent 上报，进入通知/面板前必须有界）。空事件返回空串。
func alertContainerName(ev *model.ContainerEvent) string {
	name := ev.Name
	if name == "" {
		name = ev.ContainerID
	}
	if name == "" {
		return ""
	}
	return sanitize.Text(name, 32)
}

// collectAlertNames 从事件中提取去重后的容器显示名，最多保留 maxAlertEventNames
// 个，并返回匿名（无名称/ID）事件数与是否截断。
func collectAlertNames(events []model.ContainerEvent) (names []string, anonymous int, truncated bool) {
	seen := make(map[string]bool, len(events))
	for i := range events {
		name := alertContainerName(&events[i])
		if name == "" {
			anonymous += containerEventWeight(&events[i])
			continue
		}
		if seen[name] {
			continue
		}
		if len(names) >= maxAlertEventNames {
			truncated = true
			continue
		}
		seen[name] = true
		names = append(names, name)
	}
	return names, anonymous, truncated
}

func joinAlertNames(names []string) string {
	return strings.Join(names, "、")
}

// describeContainerEvent 构造容器生命周期/主机重启告警文案。
//
// 文案只用窗口内的同类事件（与指标值同源），带节点名、容器名与累计值，并
// 明确标注事件窗口；容器名最多展示 3 个，其余用「等 / 另有 N 个」概括，避免
// 一次批量消失/重启把通知撑爆。内部用固定句式，英文由 notify.LocalizeMessage
// 按同句式改写。
func (e *Engine) describeContainerEvent(rule *model.AlertRule, n *model.Node, now int64) string {
	events := e.containerEventsForMetric(n.ID, rule.Metric, now)
	total := containerEventTotal(events)
	win := eventWindowLabel()
	node := n.Name
	switch rule.Metric {
	case model.ContainerEventHostReboot:
		if total == 1 {
			if events[0].Uptime > 0 {
				return fmt.Sprintf("%s 发生重启（运行时长重置，当前运行 %s；最近 %s 1 次事件）",
					node, humanDur(int64(events[0].Uptime)), win)
			}
			return fmt.Sprintf("%s 发生重启（运行时长重置；最近 %s 1 次事件）", node, win)
		}
		if total > 1 {
			return fmt.Sprintf("%s 发生重启（运行时长重置；最近 %s %d 次事件）", node, win, total)
		}
		return fmt.Sprintf("%s 发生重启（运行时长重置）", node)

	case model.ContainerEventMissing:
		names, anonymous, truncated := collectAlertNames(events)
		shown := joinAlertNames(names)
		if truncated {
			shown += " 等"
		}
		if total == 1 && anonymous == 0 && len(names) == 1 {
			return fmt.Sprintf("%s：容器 %s 消失（最近 %s 1 次事件）", node, names[0], win)
		}
		if anonymous == 0 {
			return fmt.Sprintf("%s：检测到 %d 个容器消失：%s（最近 %s）", node, total, shown, win)
		}
		if len(names) == 0 {
			return fmt.Sprintf("%s：检测到 %d 个容器消失（未在内存前 12 列表中，最近 %s）", node, total, win)
		}
		return fmt.Sprintf("%s：检测到 %d 个容器消失：%s（另有 %d 个未在列表中，最近 %s）",
			node, total, shown, anonymous, win)

	case model.ContainerEventRestart:
		if total == 1 {
			name := alertContainerName(&events[0])
			if name == "" {
				name = "未知容器"
			}
			if events[0].RestartCount > 0 {
				return fmt.Sprintf("%s：容器 %s 重启（累计重启 %d 次；最近 %s 1 次事件）",
					node, name, events[0].RestartCount, win)
			}
			return fmt.Sprintf("%s：容器 %s 重启（最近 %s 1 次事件）", node, name, win)
		}
		names, _, truncated := collectAlertNames(events)
		shown := joinAlertNames(names)
		if truncated {
			shown += " 等"
		}
		return fmt.Sprintf("%s：检测到 %d 次容器重启：%s（最近 %s）", node, total, shown, win)

	case model.ContainerEventOOM:
		if total == 1 {
			name := alertContainerName(&events[0])
			if name == "" {
				name = "未知容器"
			}
			if events[0].OOMKills > 0 {
				return fmt.Sprintf("%s：容器 %s 发生 OOM（累计 OOM %d 次；最近 %s 1 次事件）",
					node, name, events[0].OOMKills, win)
			}
			return fmt.Sprintf("%s：容器 %s 发生 OOM（最近 %s 1 次事件）", node, name, win)
		}
		names, _, truncated := collectAlertNames(events)
		shown := joinAlertNames(names)
		if truncated {
			shown += " 等"
		}
		return fmt.Sprintf("%s：检测到 %d 次容器 OOM：%s（最近 %s）", node, total, shown, win)
	}
	return fmt.Sprintf("%s %s %d 次事件（最近 %s）", node, rule.Metric, total, win)
}

// maxAlertEventNames 是单条告警消息里最多列出的容器名数量。
const maxAlertEventNames = 3

// DefaultRules 返回一套开箱即用的默认规则。
func DefaultRules() []*model.AlertRule {
	rules := []*model.AlertRule{
		{ID: "r_offline", Name: "节点失联", Metric: "offline", Op: "gt", Threshold: 1, Duration: 180, Severity: "critical", Enabled: true},
		{ID: "r_cpu", Name: "CPU 持续高负载", Metric: "cpu", Op: "gt", Threshold: 90, Duration: 300, Severity: "warn", Enabled: true},
		{ID: "r_mem", Name: "内存使用率过高", Metric: "mem", Op: "gt", Threshold: 90, Duration: 300, Severity: "warn", Enabled: true},
		{ID: "r_disk", Name: "磁盘空间不足", Metric: "disk", Op: "gt", Threshold: 85, Duration: 600, Severity: "critical", Enabled: true},
		{ID: "r_service_down", Name: "服务探测失败", Metric: "service_down", Op: "gt", Threshold: 1, Duration: 120, Severity: "critical", Enabled: true},
		{ID: "r_cert_days", Name: "TLS 证书临近过期", Metric: "cert_days", Op: "lt", Threshold: 14, Duration: 3600, Severity: "warn", Enabled: true},
		{ID: "r_domain_days", Name: "域名临近过期", Metric: "domain_days", Op: "lt", Threshold: 30, Duration: 3600, Severity: "warn", Enabled: true},
		{ID: "r_traffic_quota", Name: "流量配额超限", Metric: "traffic_quota", Op: "gt", Threshold: 100, Duration: 0, Severity: "warn", Enabled: true},
		// 心跳/被动监测：任一心跳项超时未上报即告警。没有心跳项时不产生任何告警。
		{ID: "r_heartbeat", Name: "心跳超时未上报", Metric: "heartbeat_missed", Op: "gt", Threshold: 0, Duration: 0, Severity: "critical", Enabled: true},
		// 心跳任务执行结果：任一心跳项以失败完成即告警（立即；可用规则 Duration 延迟）。
		{ID: "r_hb_failed", Name: "心跳任务失败", Metric: "heartbeat_failed", Op: "gt", Threshold: 0, Duration: 0, Severity: "critical", Enabled: true},
		// 容量趋势预测：只在样本充足且趋势确实增长时触发（默认 warn，仅作提前提示）。
		{ID: "r_pred_disk", Name: "磁盘即将写满（趋势预测）", Metric: "pred_disk_days", Op: "lt", Threshold: 7, Duration: 0, Severity: "warn", Enabled: true},
		{ID: "r_pred_traffic", Name: "流量配额即将耗尽（趋势预测）", Metric: "pred_traffic_days", Op: "lt", Threshold: 3, Duration: 0, Severity: "warn", Enabled: true},
		// 控制面自检：评估的是监控平台自身，不依赖任何节点。
		{ID: "r_self_disk", Name: "控制面数据盘空间不足", Metric: "self_disk_free", Op: "lt", Threshold: 10, Duration: 600, Severity: "critical", Enabled: true},
		{ID: "r_self_save", Name: "控制面状态快照落盘停滞", Metric: "self_save_age", Op: "gt", Threshold: 300, Duration: 0, Severity: "critical", Enabled: true},
		{ID: "r_self_backup", Name: "控制面自动备份失败", Metric: "self_backup_failed", Op: "gt", Threshold: 0, Duration: 0, Severity: "critical", Enabled: true},
		{ID: "r_self_notify", Name: "通知队列失败积压", Metric: "self_notify_failed", Op: "gt", Threshold: 0, Duration: 0, Severity: "warn", Enabled: true},
	}
	return append(rules, ContainerLifecycleRules()...)
}

// ContainerLifecycleRules 返回容器生命周期 / 主机重启的 4 条默认规则。
//
// 单独导出供启动播种按独立标记补齐旧安装（与 DefaultRules 同源）：
// 事件类指标的窗口固定 15 分钟，规则 Duration 默认 0（立即触发），如需
// 「事件计数持续存在才告警」可调大 Duration；事件过期后计数归零自动恢复。
func ContainerLifecycleRules() []*model.AlertRule {
	return []*model.AlertRule{
		{ID: "r_container_missing", Name: "容器消失", Metric: model.ContainerEventMissing, Op: "gt", Threshold: 1, Duration: 0, Severity: "critical", Enabled: true},
		{ID: "r_container_restart", Name: "容器重启", Metric: model.ContainerEventRestart, Op: "gt", Threshold: 1, Duration: 0, Severity: "warn", Enabled: true},
		{ID: "r_container_oom", Name: "容器发生 OOM", Metric: model.ContainerEventOOM, Op: "gt", Threshold: 1, Duration: 0, Severity: "critical", Enabled: true},
		{ID: "r_host_reboot", Name: "主机重启", Metric: model.ContainerEventHostReboot, Op: "gt", Threshold: 1, Duration: 0, Severity: "warn", Enabled: true},
	}
}

// humanDur 把秒数转成「3 分钟」「2 小时」这类可读描述。
func humanDur(sec int64) string {
	switch {
	case sec < 60:
		return fmt.Sprintf("%d 秒", sec)
	case sec < 3600:
		return fmt.Sprintf("%d 分钟", sec/60)
	case sec < 86400:
		return fmt.Sprintf("%d 小时 %d 分钟", sec/3600, (sec%3600)/60)
	default:
		return fmt.Sprintf("%d 天 %d 小时", sec/86400, (sec%86400)/3600)
	}
}
