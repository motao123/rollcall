// Package heartbeat 实现「心跳 / 被动监测」：由外部脚本或设备定期调用一个
// 不可猜测的公开 URL，服务端记录最近一次上报时间；超过「间隔 + 宽限」仍未
// 收到上报即触发告警。
//
// 同时支持任务语义：/start 标记运行开始，/fail 显式失败，
// /<exitcode> 按退出码结束，旧的 /api/ping/<token> 视为一次成功完成；
// 完成上报可按成功/失败关键字过滤内容。条目保存最近一次结果（状态、退出码、
// 耗时、原因）与最多 50 条有界运行日志，供告警与面板展示。
//
// 与既有探测/Agent 的区别：
//   - 覆盖「该发生却没发生」的场景（备份脚本、批处理任务、NAT 后的设备、
//     没有 Agent 的主机），这是只测「在线/可达」的主动探测永远发现不了的；
//   - 服务端不主动连接任何目标，只接受入站的一次 HTTP 请求——不引入新的
//     出站面，也没有 SSRF 风险；
//   - 只保存最近时间戳、最多 200 字备注与最多 50 条有界日志（每条消息/原因
//     有长度上限），不保存完整请求载荷，避免成为存储放大入口。
package heartbeat

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/motao123/rollcall/internal/atomicfile"
)

const (
	// MinIntervalSec / MaxIntervalSec 是心跳间隔的允许范围（1 秒 – 7 天）。
	MinIntervalSec = 1
	MaxIntervalSec = 7 * 86400
	// DefaultIntervalSec / DefaultGraceSec 是默认值：每小时一次、宽限 5 分钟。
	DefaultIntervalSec = 3600
	DefaultGraceSec    = 300
	// MaxGraceSec 是宽限上限（1 天）。
	MaxGraceSec = 86400
	// MaxNameLen / MaxNoteLen / MaxMsgLen 限制文本长度（按字符计）。
	MaxNameLen = 60
	MaxNoteLen = 200
	MaxMsgLen  = 200
	// MaxKeywordLen 是成功/失败关键字的最大长度（按字符计）。
	MaxKeywordLen = 128
	// MaxPings 是每个条目保留的最近运行日志条数上限（有界，防止无限增长）。
	MaxPings = 50
	// MaxReasonLen 是日志/状态中失败原因的最大长度（按字符计）。
	MaxReasonLen = 200

	// StatusSuccess / StatusFailed 是 LastStatus 的取值；StatusRunning 只用于
	// 上报响应，表示本次 /start 已被接受（不会写入 LastStatus）。
	StatusSuccess = "success"
	StatusFailed  = "failed"
	StatusRunning = "running"
	// PingKindStart / PingKindSuccess / PingKindFail 是运行日志的 kind 取值。
	PingKindStart   = "start"
	PingKindSuccess = "success"
	PingKindFail    = "fail"
)

// PingRecord 是一次上报记录（运行日志的一条），仅保存清洗后的摘要。
type PingRecord struct {
	At         int64  `json:"at"`
	Kind       string `json:"kind"` // start / success / fail
	ExitCode   *int   `json:"exitCode,omitempty"`
	DurationMs int64  `json:"durationMs,omitempty"`
	Msg        string `json:"msg,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

// clone 深拷贝指针字段，避免调用方与内部状态共享。
func (p PingRecord) clone() PingRecord {
	cp := p
	if p.ExitCode != nil {
		v := *p.ExitCode
		cp.ExitCode = &v
	}
	return cp
}

// Item 是一个心跳项（被监测的定时任务 / 设备）。
type Item struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Token       string `json:"token"` // 公开上报 URL 的凭据；管理接口可见，公开接口不可枚举
	IntervalSec int    `json:"intervalSec"`
	GraceSec    int    `json:"graceSec"`
	// Schedule 是 v1.77.0 新增的 5 段 Cron 计划（如 "0 3 * * *"）。
	// 非空时按「下一次计划时刻 + 宽限」判定漏报，IntervalSec 仅作兼容保留；
	// 空串表示沿用固定间隔模式。
	Schedule string `json:"schedule,omitempty"`
	Enabled  bool   `json:"enabled"`
	Note     string `json:"note,omitempty"`
	// SuccessKeyword / FailureKeyword 是完成上报（/ping 或 /<exitcode>）的
	// 内容过滤关键字：失败关键字命中即失败，失败关键字优先于成功关键字；
	// 配置了成功关键字但内容未包含时也判失败。/start 与 /fail 不做关键字判断。
	SuccessKeyword string `json:"successKeyword,omitempty"`
	FailureKeyword string `json:"failureKeyword,omitempty"`
	LastAt         int64  `json:"lastAt,omitempty"` // 最近一次收到上报（start/完成/fail）的 Unix 秒
	LastIP         string `json:"lastIp,omitempty"`
	LastMsg        string `json:"lastMsg,omitempty"`
	// StartedAt 是当前运行开始时刻（Unix 秒）；0 表示当前没有进行中的运行。
	StartedAt int64 `json:"startedAt,omitempty"`
	// LastStatus 是最近一次「完成」的结果：success / failed；进行中不改变它，
	// 因此失败后仅 /start 新运行不会让失败告警误恢复。
	LastStatus string `json:"lastStatus,omitempty"`
	// LastExitCode 是最近一次完成上报携带的退出码（0–255）；旧式 ping、/fail
	// 与关键字过滤导致的失败没有退出码时为 nil（JSON 省略）。
	LastExitCode   *int   `json:"lastExitCode,omitempty"`
	LastDurationMs int64  `json:"lastDurationMs,omitempty"`
	LastReason     string `json:"lastReason,omitempty"`
	// FailedAt 是最近一次失败完成时刻（Unix 秒）；成功完成时清零。
	// heartbeat_failed 规则从该时刻起计算 Duration 延迟（而非 LastAt，
	// 因为 /start 也会更新 LastAt）。
	FailedAt int64 `json:"failedAt,omitempty"`
	// Pings 是最近 MaxPings 条上报日志（旧→新）。字段均经过清洗与长度限制。
	Pings     []PingRecord `json:"pings,omitempty"`
	CreatedAt int64        `json:"createdAt"`
	// DeadlineAt 是「超时截止时刻」（Unix 秒），仅管理接口读取列表时按当前时间
	// 计算后填入响应，不落盘（持久化里恒为 0）；JSON 字段名为 deadline。
	DeadlineAt int64 `json:"deadline,omitempty"`
}

// Clone 返回条目的深拷贝（避免调用方通过指针/切片改到 manager 内部状态）。
func (it Item) Clone() Item {
	cp := it
	if it.LastExitCode != nil {
		v := *it.LastExitCode
		cp.LastExitCode = &v
	}
	if len(it.Pings) > 0 {
		cp.Pings = make([]PingRecord, len(it.Pings))
		for i, p := range it.Pings {
			cp.Pings[i] = p.clone()
		}
	} else {
		cp.Pings = nil
	}
	return cp
}

// Result 是一次已接受上报的结果，用于公开端点响应与测试。
type Result struct {
	Item       Item
	Status     string // success / failed / running
	ExitCode   *int
	DurationMs int64
	Reason     string
	At         int64
}

// Timeout 返回固定间隔模式判定超时所需的总时长（秒）：间隔 + 宽限。
func (it Item) Timeout() int64 {
	return int64(it.IntervalSec) + int64(it.GraceSec)
}

// Deadline 返回条目下一次「应当已收到上报」的截止时刻（Unix 秒）。
//
// 基准 lastRef = max(LastAt, CreatedAt)：
//   - 固定间隔：lastRef + 间隔 + 宽限；
//   - Cron 计划：lastRef 之后的下一次计划时刻 + 宽限（见 cron.go）。
//
// Cron 非法或 8 年内没有匹配时刻时返回 ok=false —— 调用方应跳过评估，
// 不能把坏配置当成「永远正常」或「立刻告警」。
func (it Item) Deadline() (int64, bool) {
	lastRef := it.LastAt
	if it.CreatedAt > lastRef {
		lastRef = it.CreatedAt
	}
	if strings.TrimSpace(it.Schedule) == "" {
		return lastRef + it.Timeout(), true
	}
	next, err := NextRun(it.Schedule, time.Unix(lastRef, 0))
	if err != nil || next.IsZero() {
		return 0, false
	}
	return next.Unix() + int64(it.GraceSec), true
}

// Manager 持有心跳项并负责持久化到 <data>/heartbeats.json。
//
// 写入走 atomicfile（临时文件 → fsync → rename）：掉电不会留下半截 JSON
// 导致重启后全部心跳项丢失。
type Manager struct {
	mu    sync.Mutex
	path  string
	items map[string]*Item
	now   func() int64
}

type fileFormat struct {
	Version int     `json:"version"`
	Items   []*Item `json:"items"`
}

// New 加载心跳配置。文件不存在视为空；损坏时把原文件改名备份后从空开始
// （心跳是辅助配置，不能因为一份坏文件让整个面板拒绝启动），并记录日志。
func New(path string) *Manager {
	m := &Manager{path: path, items: map[string]*Item{}, now: func() int64 { return time.Now().Unix() }}
	raw, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.Printf("⚠ 读取心跳配置失败（按空配置启动）: %v", err)
		}
		return m
	}
	var f fileFormat
	if jerr := json.Unmarshal(raw, &f); jerr != nil {
		bak := fmt.Sprintf("%s.corrupt-%d", path, time.Now().Unix())
		_ = os.Rename(path, bak)
		log.Printf("⚠ 心跳配置损坏，已隔离到 %s 并按空配置启动: %v", bak, jerr)
		return m
	}
	for _, it := range f.Items {
		if it == nil || it.ID == "" || it.Token == "" {
			continue
		}
		cp := *it
		// 旧文件缺新字段时为零值（空状态/无关键字/无日志），这里只做防御性
		// 清洗与裁剪，保证手工改坏或超限的文件也不会把内存/落盘撑大。
		normalizeLoaded(&cp)
		m.items[cp.ID] = &cp
	}
	return m
}

// SetClock 替换时间源（测试用）。
func (m *Manager) SetClock(fn func() int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if fn == nil {
		fn = func() int64 { return time.Now().Unix() }
	}
	m.now = fn
}

// Now 返回管理器当前时间（调用方不得持锁）。
func (m *Manager) Now() int64 {
	m.mu.Lock()
	fn := m.now
	m.mu.Unlock()
	return fn()
}

// List 返回全部心跳项（按创建时间倒序）。
func (m *Manager) List() []Item {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Item, 0, len(m.items))
	for _, it := range m.items {
		out = append(out, it.Clone())
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt > out[j].CreatedAt
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// Get 返回单个心跳项副本。
func (m *Manager) Get(id string) (Item, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	it, ok := m.items[id]
	if !ok {
		return Item{}, false
	}
	return it.Clone(), true
}

// Create 新建心跳项。token 用 24 字节随机数（48 位十六进制），不可猜测。
func (m *Manager) Create(name, note, schedule, successKeyword, failureKeyword string, intervalSec, graceSec int) (Item, error) {
	name, err := cleanText(name, MaxNameLen)
	if err != nil {
		return Item{}, fmt.Errorf("名称%v", err)
	}
	if name == "" {
		return Item{}, errors.New("名称不能为空")
	}
	note, err = cleanText(note, MaxNoteLen)
	if err != nil {
		return Item{}, fmt.Errorf("备注%v", err)
	}
	successKeyword, err = cleanKeyword(successKeyword)
	if err != nil {
		return Item{}, fmt.Errorf("成功关键字%v", err)
	}
	failureKeyword, err = cleanKeyword(failureKeyword)
	if err != nil {
		return Item{}, fmt.Errorf("失败关键字%v", err)
	}
	schedule, err = NormalizeSchedule(schedule)
	if err != nil {
		return Item{}, err
	}
	intervalSec, graceSec, err = normTiming(intervalSec, graceSec, true)
	if err != nil {
		return Item{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	tok, terr := randomToken()
	if terr != nil {
		return Item{}, terr
	}
	id := "hb_" + randHex(8)
	for _, dup := m.items[id]; dup; _, dup = m.items[id] {
		id = "hb_" + randHex(8)
	}
	it := &Item{
		ID: id, Name: name, Token: tok, IntervalSec: intervalSec, GraceSec: graceSec,
		Schedule: schedule, Enabled: true, Note: note,
		SuccessKeyword: successKeyword, FailureKeyword: failureKeyword,
		CreatedAt: m.now(),
	}
	m.items[id] = it
	if serr := m.saveLocked(); serr != nil {
		delete(m.items, id)
		return Item{}, fmt.Errorf("保存心跳配置失败: %w", serr)
	}
	return it.Clone(), nil
}

// Update 修改心跳项。指针字段为 nil 表示不变。
func (m *Manager) Update(id string, name, note, schedule, successKeyword, failureKeyword *string, intervalSec, graceSec *int, enabled *bool) (Item, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	it, ok := m.items[id]
	if !ok {
		return Item{}, os.ErrNotExist
	}
	// 先完成全部校验再落字段：任何一项非法都不应留下「一半已改、一半没改」
	// 的内存状态（即使调用方随后丢弃错误继续用旧条目）。
	nName, nNote, nSchedule := it.Name, it.Note, it.Schedule
	nSuccessKW, nFailureKW := it.SuccessKeyword, it.FailureKeyword
	nInterval, nGrace, nEnabled := it.IntervalSec, it.GraceSec, it.Enabled
	if name != nil {
		v, err := cleanText(*name, MaxNameLen)
		if err != nil {
			return Item{}, fmt.Errorf("名称%v", err)
		}
		if v == "" {
			return Item{}, errors.New("名称不能为空")
		}
		nName = v
	}
	if note != nil {
		v, err := cleanText(*note, MaxNoteLen)
		if err != nil {
			return Item{}, fmt.Errorf("备注%v", err)
		}
		nNote = v
	}
	if successKeyword != nil {
		v, err := cleanKeyword(*successKeyword)
		if err != nil {
			return Item{}, fmt.Errorf("成功关键字%v", err)
		}
		nSuccessKW = v
	}
	if failureKeyword != nil {
		v, err := cleanKeyword(*failureKeyword)
		if err != nil {
			return Item{}, fmt.Errorf("失败关键字%v", err)
		}
		nFailureKW = v
	}
	if schedule != nil {
		ns, err := NormalizeSchedule(*schedule)
		if err != nil {
			return Item{}, err
		}
		nSchedule = ns
	}
	if intervalSec != nil || graceSec != nil {
		iv, gv := nInterval, nGrace
		if intervalSec != nil {
			iv = *intervalSec
		}
		if graceSec != nil {
			gv = *graceSec
		}
		nv, ng, err := normTiming(iv, gv, false)
		if err != nil {
			return Item{}, err
		}
		nInterval, nGrace = nv, ng
	}
	if enabled != nil {
		nEnabled = *enabled
	}
	old := it.Clone()
	it.Name, it.Note, it.Schedule = nName, nNote, nSchedule
	it.SuccessKeyword, it.FailureKeyword = nSuccessKW, nFailureKW
	it.IntervalSec, it.GraceSec, it.Enabled = nInterval, nGrace, nEnabled
	if serr := m.saveLocked(); serr != nil {
		*it = old // 落盘失败时回滚内存，避免接口报错但修改已生效
		return Item{}, fmt.Errorf("保存心跳配置失败: %w", serr)
	}
	return it.Clone(), nil
}

// Delete 删除心跳项并返回是否找到。
func (m *Manager) Delete(id string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	it, ok := m.items[id]
	if !ok {
		return false, nil
	}
	delete(m.items, id)
	if err := m.saveLocked(); err != nil {
		m.items[id] = it // 删除未落盘：恢复内存条目，保持与磁盘一致
		return false, fmt.Errorf("保存心跳配置失败: %w", err)
	}
	return true, nil
}

// findEnabledLocked 按 token 找启用中的条目（调用方须持 m.mu）。
// 未知 token 与停用/已删除条目一律返回 nil，调用方统一按 404 处理。
func (m *Manager) findEnabledLocked(token string) *Item {
	if token == "" {
		return nil
	}
	for _, it := range m.items {
		if it.Token == token {
			if !it.Enabled {
				return nil
			}
			return it
		}
	}
	return nil
}

// Ping 记录一次「成功完成」上报（兼容旧脚本的 /api/ping/<token>）。
//
// 等价于不带退出码的 Complete：更新 LastAt/LastIP/LastMsg，结束当前运行并
// 计算耗时，然后按成功/失败关键字判定最终状态（关键字可能把它判为失败）。
// token 必须匹配且条目处于启用状态，否则返回 false。签名保持不变。
func (m *Manager) Ping(token, ip, msg string) (Item, bool) {
	res, ok := m.complete(token, ip, msg, nil, false)
	return res.Item, ok
}

// Start 标记一次任务开始：重置 StartedAt、更新 LastAt/LastIP/LastMsg，并追加
// 一条 kind=start 的日志。Start 不做关键字判断，也不改变 LastStatus/FailedAt
// （失败后仅重新开始运行不会让 heartbeat_failed 告警误恢复，直到成功完成）。
func (m *Manager) Start(token, ip, msg string) (Result, bool) {
	token = strings.TrimSpace(token)
	if token == "" {
		return Result{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	hit := m.findEnabledLocked(token)
	if hit == nil {
		return Result{}, false
	}
	now := m.now()
	msg = cleanMsg(msg)
	hit.LastAt = now
	hit.LastIP = ip
	hit.LastMsg = msg
	hit.StartedAt = now
	hit.appendPing(PingRecord{At: now, Kind: PingKindStart, Msg: msg})
	m.saveReportLocked()
	return Result{Item: hit.Clone(), Status: StatusRunning, At: now}, true
}

// Fail 显式标记任务失败（/fail）：不携带退出码，记录 LastAt 与 kind=fail 日志。
// 若此前有 /start，则按开始时刻计算耗时并结束本次运行。不做关键字判断。
func (m *Manager) Fail(token, ip, msg string) (Result, bool) {
	return m.complete(token, ip, msg, nil, true)
}

// Complete 记录一次带可选退出码的完成上报。exitCode 为 nil 表示旧式无退出码
// 上报（仍做关键字过滤）；非 nil 时必须是 0–255。0 仍需通过关键字过滤，
// 非 0 直接失败（原因「退出码 N」）。返回结果包含最终状态/退出码/耗时/原因。
func (m *Manager) Complete(token, ip, msg string, exitCode *int) (Result, bool) {
	if exitCode != nil && !ValidExitCode(*exitCode) {
		return Result{}, false
	}
	return m.complete(token, ip, msg, exitCode, false)
}

// Exit 按退出码完成一次上报（/<exitcode>）：0 成功、非 0 失败（仍受关键字
// 过滤影响：退出码 0 但命中失败关键字/缺少成功关键字时同样记为失败）。
func (m *Manager) Exit(token, ip, msg string, exitCode int) (Result, bool) {
	if !ValidExitCode(exitCode) {
		return Result{}, false
	}
	return m.complete(token, ip, msg, &exitCode, false)
}

// complete 是 Start/Fail 之外所有完成上报的统一入口。
func (m *Manager) complete(token, ip, msg string, exitCode *int, explicitFail bool) (Result, bool) {
	token = strings.TrimSpace(token)
	if token == "" {
		return Result{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	hit := m.findEnabledLocked(token)
	if hit == nil {
		return Result{}, false
	}
	now := m.now()
	// 关键字过滤对收到的完整内容做匹配（body 最多读 512 字节），展示与日志里
	// 的 msg 则截断到 200 字符：避免关键字落在 200 字之后时漏判。
	res := m.completeLocked(hit, now, ip, clampText(msg, MaxMsgLen), normalizeText(msg), exitCode, explicitFail)
	return res, true
}

// completeLocked 结束一次运行并分类结果（调用方须持 m.mu）。
//
// 失败优先级：显式失败 > 非 0 退出码 > 命中失败关键字 > 缺少成功关键字。
// 成功关键字为空时不检查；失败关键字优先于成功关键字（同时配置且内容包含
// 失败关键字时，即便也包含成功关键字仍判失败）。
func (m *Manager) completeLocked(hit *Item, now int64, ip, msg, matchText string, exitCode *int, explicitFail bool) Result {
	hit.LastAt = now
	hit.LastIP = ip
	hit.LastMsg = msg
	var durationMs int64
	if hit.StartedAt > 0 && now > hit.StartedAt {
		durationMs = (now - hit.StartedAt) * 1000
	}
	hit.StartedAt = 0

	status, reason := StatusSuccess, ""
	switch {
	case explicitFail:
		status, reason = StatusFailed, "显式失败"
		exitCode = nil
	case exitCode != nil && !ValidExitCode(*exitCode):
		// 公开方法已校验；这里只做防御，绝不把非法退出码写进状态。
		status, reason = StatusFailed, "退出码无效"
		exitCode = nil
	case exitCode != nil && *exitCode != 0:
		status, reason = StatusFailed, fmt.Sprintf("退出码 %d", *exitCode)
	case hit.FailureKeyword != "" && strings.Contains(matchText, hit.FailureKeyword):
		status, reason = StatusFailed, "命中失败关键字"
	case hit.SuccessKeyword != "" && !strings.Contains(matchText, hit.SuccessKeyword):
		status, reason = StatusFailed, "缺少成功关键字"
	}

	hit.LastStatus = status
	hit.LastDurationMs = durationMs
	hit.LastReason = reason
	if status == StatusFailed {
		hit.FailedAt = now
	} else {
		hit.FailedAt = 0
	}
	if exitCode != nil {
		v := *exitCode
		hit.LastExitCode = &v
	} else {
		hit.LastExitCode = nil
	}
	kind := PingKindSuccess
	if status == StatusFailed {
		kind = PingKindFail
	}
	hit.appendPing(PingRecord{
		At: now, Kind: kind, ExitCode: cloneIntPtr(exitCode),
		DurationMs: durationMs, Msg: msg, Reason: reason,
	})
	m.saveReportLocked()
	return Result{
		Item: hit.Clone(), Status: status, ExitCode: cloneIntPtr(exitCode),
		DurationMs: durationMs, Reason: reason, At: now,
	}
}

// saveReportLocked 在上报后落盘。与旧 Ping 不同，现在每次上报都会追加日志，
// 因此即使同一秒内的重复上报也有状态变化；失败只记日志不打断上报响应。
func (m *Manager) saveReportLocked() {
	if err := m.saveLocked(); err != nil {
		log.Printf("保存心跳记录失败（下一条上报会重试）: %v", err)
	}
}

// appendPing 追加一条有界日志（只保留最近 MaxPings 条）。
func (it *Item) appendPing(rec PingRecord) {
	it.Pings = append(it.Pings, rec)
	if len(it.Pings) > MaxPings {
		// 复制尾部到新切片，避免旧底层数组继续被引用造成内存滞留。
		it.Pings = append([]PingRecord(nil), it.Pings[len(it.Pings)-MaxPings:]...)
	}
}

// saveLocked 持久化到磁盘（调用方须持 m.mu）。
func (m *Manager) saveLocked() error {
	items := make([]*Item, 0, len(m.items))
	for _, it := range m.items {
		cp := it.Clone()
		items = append(items, &cp)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	raw, err := json.MarshalIndent(fileFormat{Version: 1, Items: items}, "", "  ")
	if err != nil {
		return err
	}
	if dir := filepath.Dir(m.path); dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	return atomicfile.Write(m.path+".tmp", m.path, append(raw, '\n'), 0o600)
}

// ValidExitCode 判断退出码是否在 0–255 之间。
func ValidExitCode(code int) bool { return code >= 0 && code <= 255 }

// ParseExitCode 解析上报路径里的退出码：只接受纯十进制数字且值在 0–255
// 之间。带符号、小数、十六进制、空串、负数与超范围一律返回 false
// （公开端点据此按未知 token 一样返回 404）。
func ParseExitCode(raw string) (int, bool) {
	if raw == "" || len(raw) > 8 {
		return 0, false
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(raw)
	if err != nil || !ValidExitCode(n) {
		return 0, false
	}
	return n, true
}

// normalizeLoaded 对从磁盘加载的条目做防御性清洗：旧文件缺新字段时保持零值；
// 手工改坏/超限的日志与关键字被裁剪，避免落盘与内存无界增长。
func normalizeLoaded(it *Item) {
	it.Name = clampText(it.Name, MaxNameLen)
	it.Note = clampText(it.Note, MaxNoteLen)
	it.Schedule = strings.TrimSpace(it.Schedule)
	it.SuccessKeyword = clampText(it.SuccessKeyword, MaxKeywordLen)
	it.FailureKeyword = clampText(it.FailureKeyword, MaxKeywordLen)
	it.LastMsg = cleanMsg(it.LastMsg)
	it.LastReason = cleanReason(it.LastReason)
	if it.LastAt < 0 {
		it.LastAt = 0
	}
	if it.CreatedAt < 0 {
		it.CreatedAt = 0
	}
	if it.StartedAt < 0 {
		it.StartedAt = 0
	}
	if it.LastDurationMs < 0 {
		it.LastDurationMs = 0
	}
	if it.FailedAt < 0 {
		it.FailedAt = 0
	}
	if it.LastStatus != StatusSuccess && it.LastStatus != StatusFailed {
		it.LastStatus = ""
	}
	if it.LastStatus != StatusFailed {
		it.FailedAt = 0
	}
	if it.LastExitCode != nil && !ValidExitCode(*it.LastExitCode) {
		it.LastExitCode = nil
	}
	// DeadlineAt 只在管理列表响应里按当前时间计算，绝不从文件继承旧值。
	it.DeadlineAt = 0
	if len(it.Pings) > MaxPings {
		it.Pings = append([]PingRecord(nil), it.Pings[len(it.Pings)-MaxPings:]...)
	}
	for i := range it.Pings {
		p := &it.Pings[i]
		if p.At < 0 {
			p.At = 0
		}
		if p.DurationMs < 0 {
			p.DurationMs = 0
		}
		p.Msg = cleanMsg(p.Msg)
		p.Reason = cleanReason(p.Reason)
		if len(p.Kind) > 16 {
			p.Kind = p.Kind[:16]
		}
		if p.ExitCode != nil && !ValidExitCode(*p.ExitCode) {
			p.ExitCode = nil
		}
	}
}

// normTiming 校验并补默认值。
func normTiming(intervalSec, graceSec int, defaults bool) (int, int, error) {
	if intervalSec == 0 && defaults {
		intervalSec = DefaultIntervalSec
	}
	// 注意：graceSec=0 是合法值（严格按间隔上报，不额外宽限），不能补默认值。
	// 面板接口在未提供 graceSec 时由调用方先填 DefaultGraceSec。
	if intervalSec < MinIntervalSec || intervalSec > MaxIntervalSec {
		return 0, 0, fmt.Errorf("心跳间隔必须在 %d–%d 秒之间", MinIntervalSec, MaxIntervalSec)
	}
	// 宽限允许 0（要求严格按间隔上报）；负值拒绝。
	if graceSec < 0 || graceSec > MaxGraceSec {
		return 0, 0, fmt.Errorf("宽限秒数必须在 0–%d 之间", MaxGraceSec)
	}
	return intervalSec, graceSec, nil
}

// normalizeText 清理控制字符、压缩首尾空白（换行/制表符转为空格）。
func normalizeText(s string) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		if r == '\n' || r == '\t' {
			return ' '
		}
		return r
	}, s)
	return strings.TrimSpace(s)
}

// cleanText 清理控制字符、压缩首尾空白并校验长度（按字符）。
func cleanText(s string, max int) (string, error) {
	s = normalizeText(s)
	if utf8.RuneCountInString(s) > max {
		return "", fmt.Errorf("不能超过 %d 个字符", max)
	}
	return s, nil
}

// clampText 与 cleanText 相同的清洗规则，但超长时截断而不是报错
// （用于上报内容/日志，避免一次超长请求把整个上报拒掉）。
func clampText(s string, max int) string {
	s = normalizeText(s)
	if utf8.RuneCountInString(s) > max {
		r := []rune(s)
		s = strings.TrimSpace(string(r[:max]))
	}
	return s
}

func cleanKeyword(s string) (string, error) { return cleanText(s, MaxKeywordLen) }
func cleanMsg(s string) string              { return clampText(s, MaxMsgLen) }
func cleanReason(s string) string           { return clampText(s, MaxReasonLen) }

func cloneIntPtr(p *int) *int {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func randomToken() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("生成心跳 token 失败: %w", err)
	}
	return hex.EncodeToString(b), nil
}

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("crypto/rand 失败: " + err.Error())
	}
	return hex.EncodeToString(b)
}
