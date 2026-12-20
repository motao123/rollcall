// Package eventsub 实现事件订阅（Webhook）：把节点上下线、探测可用性变化、
// TLS 证书临期、自动备份失败等事件，以带 HMAC 签名的 HTTP POST 推送给管理员
// 配置的外部地址。
//
// 设计要点：
//   - 订阅配置保存在 settings 键 "webhooks"（JSON 数组），由管理 API 维护；
//   - 投递队列只在内存：每个事件为每个匹配的订阅生成一条投递任务，失败按退避
//     间隔重试（默认最多 5 次，事件 ID 跨重试保持不变，便于接收方幂等去重）；
//     进程重启后未完成的重试不保留；
//   - 请求体为 JSON（id/type/ts/data），签名放在 X-Rollcall-Signature 头：
//     sha256=hex(HMAC-SHA256(secret, timestamp + "." + body))，
//     时间戳在 X-Rollcall-Timestamp 头里（十进制 Unix 秒）；
//   - 出站拨号经 netguard 策略：默认拒绝回环/私网/链路本地（与通知通道一致，
//     由 -allow-private-notify 放行），云元数据地址永远禁止；不跟随重定向。
package eventsub

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/netguard"
)

const settingKey = "webhooks"

// 事件类型。除 EventTest（只由管理台「发送测试」触发）外，其余都可由订阅的
// Events 字段筛选；Events 为空表示订阅全部事件（不含测试事件）。
const (
	EventNodeStatus    = "node.status"
	EventServiceStatus = "service.status"
	EventCertExpiring  = "cert.expiring"
	EventBackupFailed  = "backup.failed"
	EventTest          = "webhook.test"
)

// EventDef 描述一种可供订阅的事件类型（下发给管理台渲染勾选项）。
type EventDef struct {
	Type  string `json:"type"`
	Label string `json:"label"`
	Desc  string `json:"desc"`
}

var catalog = []EventDef{
	{Type: EventNodeStatus, Label: "节点上下线", Desc: "节点从在线变为失联，或从失联恢复在线时触发（data.status 为 offline / online）"},
	{Type: EventServiceStatus, Label: "探测可用性变化", Desc: "服务探测结果在成功与失败之间翻转时触发（首次探测只记录状态，不发事件）"},
	{Type: EventCertExpiring, Label: "TLS 证书临期", Desc: "HTTPS 证书剩余天数跌破 14 / 7 / 3 / 1 / 0 天各触发一次；续期后自动重置"},
	{Type: EventBackupFailed, Label: "自动备份失败", Desc: "控制面自动备份（本地或异地）失败时触发"},
}

// Catalog 返回全部可订阅事件类型的副本。
func Catalog() []EventDef { return append([]EventDef(nil), catalog...) }

func validEvent(t string) bool {
	for _, d := range catalog {
		if d.Type == t {
			return true
		}
	}
	return false
}

// Sub 是一条 Webhook 订阅。
type Sub struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	URL       string   `json:"url"`
	Secret    string   `json:"secret,omitempty"` // HMAC-SHA256 签名密钥；列表接口下发时清空
	Events    []string `json:"events"`           // 空 = 全部事件
	Enabled   bool     `json:"enabled"`
	CreatedAt int64    `json:"createdAt"`
}

// SubInput 是创建订阅的请求体。
type SubInput struct {
	Name    string   `json:"name"`
	URL     string   `json:"url"`
	Secret  string   `json:"secret"`
	Events  []string `json:"events"`
	Enabled *bool    `json:"enabled"`
}

// SubUpdate 是修改订阅的请求体：未提供的字段保持不变。
// Secret 留空表示保持原密钥；RotateSecret 为 true 时重新生成随机密钥。
type SubUpdate struct {
	Name         *string   `json:"name"`
	URL          *string   `json:"url"`
	Secret       *string   `json:"secret"`
	RotateSecret bool      `json:"rotateSecret"`
	Events       *[]string `json:"events"`
	Enabled      *bool     `json:"enabled"`
}

// Event 是投递给订阅方的 JSON 请求体。
type Event struct {
	ID   string         `json:"id"`
	Type string         `json:"type"`
	TS   int64          `json:"ts"`
	Data map[string]any `json:"data"`
}

// Delivery 是一次投递尝试的结果记录（供管理台展示最近投递情况）。
type Delivery struct {
	ID         string `json:"id"` // 事件 ID（同一事件的重试共用）
	SubID      string `json:"subId"`
	SubName    string `json:"subName"`
	Type       string `json:"type"`
	Attempt    int    `json:"attempt"` // 第几次尝试（从 1 开始）
	OK         bool   `json:"ok"`
	Status     int    `json:"status"` // HTTP 状态码，0 = 未收到响应
	DurationMs int64  `json:"durationMs"`
	Error      string `json:"error,omitempty"`
	TS         int64  `json:"ts"`
}

// ErrNotFound 表示订阅不存在。
var ErrNotFound = errors.New("订阅不存在")

const (
	maxSubs      = 32
	maxPending   = 1024
	recentCap    = 60
	maxConcur    = 8
	requestLimit = 10 * time.Second
)

// defaultBackoff 是第 1…4 次失败后的重试等待时间（第 5 次失败后放弃）。
var defaultBackoff = []time.Duration{10 * time.Second, time.Minute, 5 * time.Minute, 15 * time.Minute}

// certThresholds 是证书临期告警的剩余天数档位（按剩余天数从宽到紧排列）：
// 剩余天数跌破某一档位时触发一次；下标越大越紧急，只有档位下标变大（更紧）才再次触发。
var certThresholds = []int{14, 7, 3, 1, 0}

// certBucket 返回剩余天数所属档位下标（下标越大越紧急）；未进入任何档位（> 14 天）返回 -1。
func certBucket(days int) int {
	if days < 0 {
		return -1
	}
	// 从最紧的档位往回找：返回满足 days <= 阈值 的最紧档位下标。
	for i := len(certThresholds) - 1; i >= 0; i-- {
		if days <= certThresholds[i] {
			return i
		}
	}
	return -1
}

// storeAPI 是 Dispatcher 需要的存储能力（*store.Store 满足）。
type storeAPI interface {
	GetSetting(key string) string
	SetSetting(key, value string)
}

// allowPrivate 控制订阅目标是否允许访问回环/私网/CGNAT（与通知通道共用开关）。
var allowPrivate atomic.Bool

// SetAllowPrivateTargets 设置是否允许私网回调目标（仅启动时调用）。
func SetAllowPrivateTargets(v bool) { allowPrivate.Store(v) }

func newHTTPClient() *http.Client {
	return &http.Client{
		Timeout: requestLimit,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				return netguard.Policy{AllowPrivate: allowPrivate.Load()}.DialContext(ctx, network, addr)
			},
			DisableKeepAlives: true,
		},
		// 不跟随重定向：避免事件内容与签名被 3xx 带到其他主机。
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// Dispatcher 管理订阅配置、事件匹配与带重试的投递。
type Dispatcher struct {
	st  storeAPI
	now func() int64

	mu        sync.Mutex
	subs      []Sub
	certLevel map[string]int  // serviceID -> 已触发的证书档位下标
	svcOK     map[string]bool // serviceID -> 上一次探测是否可用

	qmu     sync.Mutex
	queue   []*job
	started bool
	closed  bool
	recent  []Delivery
	wake    chan struct{}
	stop    chan struct{}
	done    chan struct{}
	wg      sync.WaitGroup

	backoff []time.Duration
	client  *http.Client
}

type job struct {
	sub     Sub
	ev      Event
	attempt int // 已尝试次数（0 = 尚未尝试）
	nextAt  time.Time
}

type pendingEvent struct {
	typ  string
	data map[string]any
}

// New 创建 Dispatcher 并从 settings 载入已保存的订阅。
func New(st storeAPI) *Dispatcher {
	d := &Dispatcher{
		st:        st,
		now:       func() int64 { return time.Now().Unix() },
		certLevel: map[string]int{},
		svcOK:     map[string]bool{},
		wake:      make(chan struct{}, 1),
		stop:      make(chan struct{}),
		done:      make(chan struct{}),
		backoff:   append([]time.Duration(nil), defaultBackoff...),
		client:    newHTTPClient(),
	}
	if raw := strings.TrimSpace(st.GetSetting(settingKey)); raw != "" {
		var subs []Sub
		if err := json.Unmarshal([]byte(raw), &subs); err != nil {
			log.Printf("⚠ 已保存的事件订阅配置损坏，已忽略: %v", err)
		} else {
			d.subs = normalizeSubs(subs)
		}
	}
	return d
}

func normalizeSubs(in []Sub) []Sub {
	out := make([]Sub, 0, len(in))
	for _, s := range in {
		s.ID = strings.TrimSpace(s.ID)
		s.Name = strings.TrimSpace(s.Name)
		s.URL = strings.TrimSpace(s.URL)
		if s.Events == nil {
			s.Events = []string{}
		}
		if s.ID == "" || s.URL == "" {
			continue
		}
		out = append(out, cloneSub(s))
	}
	return out
}

func cloneSub(s Sub) Sub {
	evs := make([]string, len(s.Events))
	copy(evs, s.Events)
	s.Events = evs
	return s
}

// Start 启动后台投递循环（重复调用无副作用）。
func (d *Dispatcher) Start() {
	d.qmu.Lock()
	if d.started {
		d.qmu.Unlock()
		return
	}
	d.started = true
	d.qmu.Unlock()
	go d.loop()
}

// Stop 停止投递循环并等待在途请求结束（最多约一个请求超时）。
func (d *Dispatcher) Stop() {
	d.qmu.Lock()
	if !d.started {
		d.qmu.Unlock()
		return
	}
	d.started = false
	d.closed = true
	close(d.stop)
	done := d.done
	d.qmu.Unlock()
	<-done
	d.wg.Wait()
}

func (d *Dispatcher) loop() {
	defer close(d.done)
	sem := make(chan struct{}, maxConcur)
	for {
		j, wait := d.popDue()
		if j != nil {
			select {
			case sem <- struct{}{}:
			case <-d.stop:
				return
			}
			d.wg.Add(1)
			go func(jb *job) {
				defer d.wg.Done()
				defer func() { <-sem }()
				d.runJob(jb)
			}(j)
			continue
		}
		t := time.NewTimer(wait)
		select {
		case <-d.stop:
			t.Stop()
			return
		case <-d.wake:
			t.Stop()
		case <-t.C:
		}
	}
}

func (d *Dispatcher) popDue() (*job, time.Duration) {
	now := time.Now()
	d.qmu.Lock()
	defer d.qmu.Unlock()
	if len(d.queue) == 0 {
		return nil, time.Hour
	}
	best := 0
	for i := 1; i < len(d.queue); i++ {
		if d.queue[i].nextAt.Before(d.queue[best].nextAt) {
			best = i
		}
	}
	if d.queue[best].nextAt.After(now) {
		return nil, d.queue[best].nextAt.Sub(now)
	}
	j := d.queue[best]
	d.queue = append(d.queue[:best], d.queue[best+1:]...)
	return j, 0
}

func (d *Dispatcher) enqueue(j *job) {
	d.qmu.Lock()
	if d.closed {
		d.qmu.Unlock()
		return
	}
	if len(d.queue) >= maxPending {
		drop := d.queue[0]
		d.queue = d.queue[1:]
		d.recent = append(d.recent, Delivery{
			ID: drop.ev.ID, SubID: drop.sub.ID, SubName: drop.sub.Name, Type: drop.ev.Type,
			Attempt: drop.attempt, TS: d.now(), Error: "投递队列已满，事件被丢弃",
		})
		d.trimRecentLocked()
	}
	d.queue = append(d.queue, j)
	d.qmu.Unlock()
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

func (d *Dispatcher) trimRecentLocked() {
	if len(d.recent) > recentCap {
		d.recent = append([]Delivery(nil), d.recent[len(d.recent)-recentCap:]...)
	}
}

func (d *Dispatcher) record(rec Delivery) {
	d.qmu.Lock()
	d.recent = append(d.recent, rec)
	d.trimRecentLocked()
	d.qmu.Unlock()
}

// Deliveries 返回最近的投递尝试记录（新的在前）。
func (d *Dispatcher) Deliveries() []Delivery {
	d.qmu.Lock()
	defer d.qmu.Unlock()
	out := make([]Delivery, len(d.recent))
	for i := range d.recent {
		out[len(d.recent)-1-i] = d.recent[i]
	}
	return out
}

func (d *Dispatcher) runJob(j *job) {
	attempt := j.attempt + 1
	rec := d.try(context.Background(), j.sub, j.ev, attempt)
	rec.TS = d.now()
	d.record(rec)
	if rec.OK {
		return
	}
	if attempt <= len(d.backoff) {
		delay := d.backoff[attempt-1]
		d.enqueue(&job{sub: j.sub, ev: j.ev, attempt: attempt, nextAt: time.Now().Add(delay)})
	}
}

// try 执行一次投递尝试并返回结果记录（不重试、不改队列）。
func (d *Dispatcher) try(ctx context.Context, sub Sub, ev Event, attempt int) Delivery {
	rec := Delivery{ID: ev.ID, SubID: sub.ID, SubName: sub.Name, Type: ev.Type, Attempt: attempt}
	body, err := json.Marshal(ev)
	if err != nil {
		rec.Error = truncate("事件序列化失败："+err.Error(), 240)
		return rec
	}
	u, uerr := url.Parse(sub.URL)
	if uerr != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		rec.Error = "订阅地址无效"
		return rec
	}
	// 云元数据/链路本地等永久禁止的地址在发送前就拦下（与拨号层互为兜底）。
	if cerr := (netguard.Policy{AllowPrivate: true}).CheckURL(u); cerr != nil {
		rec.Error = truncate("订阅地址不被允许："+cerr.Error(), 240)
		return rec
	}
	req, rerr := http.NewRequestWithContext(ctx, http.MethodPost, sub.URL, bytes.NewReader(body))
	if rerr != nil {
		rec.Error = truncate(rerr.Error(), 240)
		return rec
	}
	ts := d.now()
	mac := hmac.New(sha256.New, []byte(sub.Secret))
	_, _ = mac.Write([]byte(strconv.FormatInt(ts, 10) + "."))
	_, _ = mac.Write(body)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Rollcall-Webhook/1")
	req.Header.Set("X-Rollcall-Event", ev.Type)
	req.Header.Set("X-Rollcall-Delivery", ev.ID)
	req.Header.Set("X-Rollcall-Timestamp", strconv.FormatInt(ts, 10))
	req.Header.Set("X-Rollcall-Attempt", strconv.Itoa(attempt))
	req.Header.Set("X-Rollcall-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	start := time.Now()
	resp, derr := d.client.Do(req)
	rec.DurationMs = time.Since(start).Milliseconds()
	if derr != nil {
		rec.Error = truncate(derr.Error(), 240)
		return rec
	}
	defer resp.Body.Close()
	snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	rec.Status = resp.StatusCode
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		rec.OK = true
		return rec
	}
	msg := strings.Join(strings.Fields(string(snippet)), " ")
	if msg == "" {
		msg = http.StatusText(resp.StatusCode)
	}
	rec.Error = truncate("HTTP "+strconv.Itoa(resp.StatusCode)+": "+msg, 240)
	return rec
}

func randomSecret() string {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand 失败在受支持平台上不会发生；退化为时间戳混合值也比空密钥安全。
		for i := range b {
			b[i] = byte(time.Now().UnixNano() >> uint(i%8*8))
		}
	}
	return hex.EncodeToString(b)
}

func newID(prefix string) string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return prefix + strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	return prefix + hex.EncodeToString(b)
}

func truncate(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	rs := []rune(s)
	return string(rs[:max]) + "…"
}

// validateSub 规范化并校验一条订阅（ID/CreatedAt 由调用方设置）。
func validateSub(s *Sub) error {
	s.Name = strings.TrimSpace(s.Name)
	if n := utf8.RuneCountInString(s.Name); n == 0 || n > 60 {
		return errors.New("名称长度需为 1–60 个字符")
	}
	s.URL = strings.TrimSpace(s.URL)
	if len(s.URL) > 500 {
		return errors.New("订阅地址过长（上限 500 字符）")
	}
	u, err := url.Parse(s.URL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return errors.New("订阅地址必须是 http:// 或 https:// 开头的完整 URL")
	}
	if u.User != nil {
		return errors.New("订阅地址不能包含用户名或密码")
	}
	if cerr := (netguard.Policy{AllowPrivate: true}).CheckURL(u); cerr != nil {
		return errors.New("订阅地址不被允许：" + cerr.Error())
	}
	evs := make([]string, 0, len(s.Events))
	seen := make(map[string]bool, len(s.Events))
	for _, e := range s.Events {
		e = strings.TrimSpace(e)
		if e == "" || seen[e] {
			continue
		}
		if !validEvent(e) {
			return fmt.Errorf("未知事件类型：%s", truncate(e, 40))
		}
		seen[e] = true
		evs = append(evs, e)
	}
	s.Events = evs
	s.Secret = strings.TrimSpace(s.Secret)
	if s.Secret != "" {
		if n := utf8.RuneCountInString(s.Secret); n < 8 || n > 128 {
			return errors.New("签名密钥长度需为 8–128 个字符")
		}
	}
	return nil
}

// matches 判断一条订阅是否应接收该事件。
func (s Sub) matches(evType string, data map[string]any) bool {
	if !s.Enabled {
		return false
	}
	if len(s.Events) == 0 {
		return true
	}
	for _, e := range s.Events {
		if e == evType {
			return true
		}
	}
	return false
}

// Publish 向所有匹配的订阅投递一条事件（异步，不阻塞调用方）。
func (d *Dispatcher) Publish(evType string, data map[string]any) {
	if evType == "" || evType == EventTest {
		return
	}
	if data == nil {
		data = map[string]any{}
	}
	d.mu.Lock()
	if len(d.subs) == 0 {
		d.mu.Unlock()
		return
	}
	subs := append([]Sub(nil), d.subs...)
	d.mu.Unlock()
	ev := Event{ID: newID("evt_"), Type: evType, TS: d.now(), Data: data}
	for _, sub := range subs {
		if !sub.matches(evType, data) {
			continue
		}
		d.enqueue(&job{sub: sub, ev: ev, nextAt: time.Now()})
	}
}

// SeedService 用启动时已有的最近探测结果初始化状态跟踪，避免重启后
// 对「本来就已经失败」或「证书本来就已经临期」的服务重复补发一次事件。
func (d *Dispatcher) SeedService(sv model.Service, ok bool, certDays int) {
	if sv.ID == "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.svcOK[sv.ID] = ok
	if b := certBucket(certDays); b >= 0 {
		d.certLevel[sv.ID] = b
	}
}

// ObserveServiceResult 观察一次服务探测结果，在可用性翻转或证书临期档位
// 下探时发出对应事件。首次观察只记录状态，不发事件。
func (d *Dispatcher) ObserveServiceResult(sv model.Service, res model.ServiceResult) {
	if sv.ID == "" {
		return
	}
	var out []pendingEvent
	d.mu.Lock()
	if prevOK, seen := d.svcOK[sv.ID]; seen && prevOK != res.OK {
		out = append(out, pendingEvent{typ: EventServiceStatus, data: map[string]any{
			"serviceId": sv.ID, "name": sv.Name, "nodeId": sv.NodeID, "target": sv.Target,
			"ok": res.OK, "prevOk": prevOK, "latencyMs": res.LatencyMs, "status": res.Status,
			"detail": truncate(res.Detail, 200),
		}})
	}
	d.svcOK[sv.ID] = res.OK
	if res.CertDays >= 0 {
		lv := certBucket(res.CertDays)
		prev, seen := d.certLevel[sv.ID]
		if lv >= 0 {
			if !seen || lv > prev {
				out = append(out, pendingEvent{typ: EventCertExpiring, data: map[string]any{
					"serviceId": sv.ID, "name": sv.Name, "nodeId": sv.NodeID, "target": sv.Target,
					"certDays": res.CertDays, "thresholdDays": certThresholds[lv],
					"issuer": res.CertIssuer, "expiresAt": res.CertExpiresAt,
				}})
			}
			d.certLevel[sv.ID] = lv
		} else if seen {
			delete(d.certLevel, sv.ID)
		}
	}
	d.mu.Unlock()
	for _, pe := range out {
		d.Publish(pe.typ, pe.data)
	}
}

// List 返回全部订阅（含密钥，仅供服务端内部与管理写接口使用）。
func (d *Dispatcher) List() []Sub {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]Sub, len(d.subs))
	for i, s := range d.subs {
		out[i] = cloneSub(s)
	}
	return out
}

// RedactedList 返回清空密钥的订阅列表，用于 GET 列表接口下发。
func (d *Dispatcher) RedactedList() []Sub {
	out := d.List()
	for i := range out {
		out[i].Secret = ""
	}
	return out
}

// Secret 返回某条订阅的签名密钥（供管理台显式「复制密钥」动作）。
func (d *Dispatcher) Secret(id string) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, s := range d.subs {
		if s.ID == id {
			return s.Secret, nil
		}
	}
	return "", ErrNotFound
}

// Create 新增一条订阅并持久化，返回完整条目（含密钥，仅此一次由创建响应下发）。
func (d *Dispatcher) Create(in SubInput) (Sub, error) {
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	sub := Sub{
		Name: strings.TrimSpace(in.Name), URL: in.URL, Secret: strings.TrimSpace(in.Secret),
		Events: in.Events, Enabled: enabled, CreatedAt: d.now(),
	}
	if err := validateSub(&sub); err != nil {
		return Sub{}, err
	}
	if sub.Secret == "" {
		sub.Secret = randomSecret()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.subs) >= maxSubs {
		return Sub{}, fmt.Errorf("订阅数量已达上限（%d 个）", maxSubs)
	}
	sub.ID = newID("wh_")
	next := append(append([]Sub(nil), d.subs...), sub)
	if err := d.saveSubsLocked(next); err != nil {
		return Sub{}, err
	}
	d.subs = next
	return cloneSub(sub), nil
}

// Update 修改一条订阅；未提供的字段保持不变。
func (d *Dispatcher) Update(id string, in SubUpdate) (Sub, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	idx := -1
	for i := range d.subs {
		if d.subs[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return Sub{}, ErrNotFound
	}
	cur := cloneSub(d.subs[idx])
	if in.Name != nil {
		cur.Name = *in.Name
	}
	if in.URL != nil {
		cur.URL = *in.URL
	}
	if in.Events != nil {
		cur.Events = *in.Events
	}
	if in.Enabled != nil {
		cur.Enabled = *in.Enabled
	}
	if in.RotateSecret {
		cur.Secret = randomSecret()
	} else if in.Secret != nil && strings.TrimSpace(*in.Secret) != "" {
		cur.Secret = *in.Secret
	}
	if err := validateSub(&cur); err != nil {
		return Sub{}, err
	}
	if cur.Secret == "" {
		cur.Secret = randomSecret()
	}
	next := append([]Sub(nil), d.subs...)
	next[idx] = cur
	if err := d.saveSubsLocked(next); err != nil {
		return Sub{}, err
	}
	d.subs = next
	return cloneSub(cur), nil
}

// Delete 删除一条订阅。
func (d *Dispatcher) Delete(id string) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	idx := -1
	for i := range d.subs {
		if d.subs[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false, nil
	}
	next := append(append([]Sub(nil), d.subs[:idx]...), d.subs[idx+1:]...)
	if err := d.saveSubsLocked(next); err != nil {
		return false, err
	}
	d.subs = next
	return true, nil
}

func (d *Dispatcher) saveSubsLocked(subs []Sub) error {
	if subs == nil {
		subs = []Sub{}
	}
	raw, err := json.Marshal(subs)
	if err != nil {
		return err
	}
	d.st.SetSetting(settingKey, string(raw))
	return nil
}

// Test 向指定订阅同步发送一条测试事件（不重试，不看启用状态与事件筛选），
// 返回本次尝试的结果记录。
func (d *Dispatcher) Test(ctx context.Context, id string) (Delivery, error) {
	d.mu.Lock()
	var sub Sub
	found := false
	for _, s := range d.subs {
		if s.ID == id {
			sub = cloneSub(s)
			found = true
			break
		}
	}
	d.mu.Unlock()
	if !found {
		return Delivery{}, ErrNotFound
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, requestLimit)
	defer cancel()
	ev := Event{ID: newID("evt_"), Type: EventTest, TS: d.now(), Data: map[string]any{
		"message": "Rollcall 测试事件：收到这条请求说明订阅地址可达，可用签名密钥校验 X-Rollcall-Signature。",
	}}
	rec := d.try(ctx, sub, ev, 1)
	rec.TS = d.now()
	d.record(rec)
	return rec, nil
}
