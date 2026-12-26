// Package heartbeat 实现「心跳 / 被动监测」：由外部脚本或设备定期调用一个
// 不可猜测的公开 URL，服务端记录最近一次上报时间；超过「间隔 + 宽限」仍未
// 收到上报即触发告警。
//
// 与既有探测/Agent 的区别：
//   - 覆盖「该发生却没发生」的场景（备份脚本、批处理任务、NAT 后的设备、
//     没有 Agent 的主机），这是只测「在线/可达」的主动探测永远发现不了的；
//   - 服务端不主动连接任何目标，只接受入站的一次 HTTP 请求——不引入新的
//     出站面，也没有 SSRF 风险；
//   - 只保存最近时间戳与最多 200 字备注，不保存请求载荷，避免成为存储放大入口。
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
)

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
	Schedule  string `json:"schedule,omitempty"`
	Enabled   bool   `json:"enabled"`
	Note      string `json:"note,omitempty"`
	LastAt    int64  `json:"lastAt,omitempty"` // 最近一次收到心跳的 Unix 秒
	LastIP    string `json:"lastIp,omitempty"`
	LastMsg   string `json:"lastMsg,omitempty"`
	CreatedAt int64  `json:"createdAt"`
	// DeadlineAt 是「超时截止时刻」（Unix 秒），仅管理接口读取列表时按当前时间
	// 计算后填入响应，不落盘（持久化里恒为 0）；JSON 字段名为 deadline。
	DeadlineAt int64 `json:"deadline,omitempty"`
}

// Clone 返回条目的副本（避免调用方直接改 manager 内部状态）。
func (it Item) Clone() Item { return it }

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
		out = append(out, *it)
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
	return *it, true
}

// Create 新建心跳项。token 用 24 字节随机数（48 位十六进制），不可猜测。
func (m *Manager) Create(name, note, schedule string, intervalSec, graceSec int) (Item, error) {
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
		Schedule: schedule, Enabled: true, Note: note, CreatedAt: m.now(),
	}
	m.items[id] = it
	if serr := m.saveLocked(); serr != nil {
		delete(m.items, id)
		return Item{}, fmt.Errorf("保存心跳配置失败: %w", serr)
	}
	return *it, nil
}

// Update 修改心跳项。指针字段为 nil 表示不变。
func (m *Manager) Update(id string, name, note, schedule *string, intervalSec, graceSec *int, enabled *bool) (Item, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	it, ok := m.items[id]
	if !ok {
		return Item{}, os.ErrNotExist
	}
	if name != nil {
		v, err := cleanText(*name, MaxNameLen)
		if err != nil {
			return Item{}, fmt.Errorf("名称%v", err)
		}
		if v == "" {
			return Item{}, errors.New("名称不能为空")
		}
		it.Name = v
	}
	if note != nil {
		v, err := cleanText(*note, MaxNoteLen)
		if err != nil {
			return Item{}, fmt.Errorf("备注%v", err)
		}
		it.Note = v
	}
	if schedule != nil {
		ns, err := NormalizeSchedule(*schedule)
		if err != nil {
			return Item{}, err
		}
		it.Schedule = ns
	}
	if intervalSec != nil || graceSec != nil {
		iv, gv := it.IntervalSec, it.GraceSec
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
		it.IntervalSec, it.GraceSec = nv, ng
	}
	if enabled != nil {
		it.Enabled = *enabled
	}
	if serr := m.saveLocked(); serr != nil {
		return Item{}, fmt.Errorf("保存心跳配置失败: %w", serr)
	}
	return *it, nil
}

// Delete 删除心跳项并返回是否找到。
func (m *Manager) Delete(id string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.items[id]; !ok {
		return false, nil
	}
	delete(m.items, id)
	if err := m.saveLocked(); err != nil {
		return false, fmt.Errorf("保存心跳配置失败: %w", err)
	}
	return true, nil
}

// Ping 记录一次心跳。token 必须匹配且条目处于启用状态，否则返回 false。
//
// 同一秒内的重复请求不重复落盘（时间戳没变），避免被脚本误配置成
// 「每秒 ping」时把落盘变成写放大；LastMsg 长度与字符做清洗。
func (m *Manager) Ping(token, ip, msg string) (Item, bool) {
	token = strings.TrimSpace(token)
	if token == "" {
		return Item{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var hit *Item
	for _, it := range m.items {
		if it.Token == token {
			hit = it
			break
		}
	}
	if hit == nil || !hit.Enabled {
		return Item{}, false
	}
	now := m.now()
	prev := *hit
	hit.LastAt = now
	hit.LastIP = ip
	if v, err := cleanText(msg, MaxMsgLen); err == nil {
		hit.LastMsg = v
	}
	if hit.LastAt != prev.LastAt || hit.LastIP != prev.LastIP || hit.LastMsg != prev.LastMsg {
		if err := m.saveLocked(); err != nil {
			log.Printf("保存心跳记录失败（下一条心跳会重试）: %v", err)
		}
	}
	return *hit, true
}

// saveLocked 持久化到磁盘（调用方须持 m.mu）。
func (m *Manager) saveLocked() error {
	items := make([]*Item, 0, len(m.items))
	for _, it := range m.items {
		cp := *it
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

// cleanText 清理控制字符、压缩首尾空白并校验长度（按字符）。
func cleanText(s string, max int) (string, error) {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		if r == '\n' || r == '\t' {
			return ' '
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > max {
		return "", fmt.Errorf("不能超过 %d 个字符", max)
	}
	return s, nil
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
