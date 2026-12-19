// Package vantage 实现「多视角探测」：独立的只读探测 worker 从控制端
// 拉取服务探测目标，在它所在的网络位置执行探测，把结果回报控制端。
//
// 与既有「服务端单一视角探测」的关系：
//   - 既有探测只从控制端发起，无法区分「服务端网络不通」与「目标真的挂了」；
//   - 多视角 worker 是**独立角色**（独立二进制 cmd/vantage、独立令牌、独立
//     上报接口），不复用 Agent 的上报通道与身份：一台 Agent 被攻破不会污染
//     探测结果；worker 只拉取探测目标并回报结果，不接收任何管理指令；
//   - 默认关闭：只有管理员显式创建 vantage 令牌后才会工作，没有 worker 时
//     控制端行为与之前完全一致。
//
// 存储：<data>/vantage/workers.json 与 <data>/vantage/results.json
// （workers 公开令牌由控制端生成；结果只保留最近 24 小时内的最新一份/worker/service）。
package vantage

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
	// MaxWorkers 是 vantage worker 的数量上限（防存储放大）。
	MaxWorkers = 20
	// MaxNameLen / MaxRegionLen 是文本长度上限（字符）。
	MaxNameLen   = 60
	MaxRegionLen = 40
	// MaxDetailLen 是单条探测结果 detail 的长度上限（字符）。
	MaxDetailLen = 200
	// ResultTTL 是结果有效期（秒）：超过后不再展示，按陈旧数据丢弃。
	ResultTTL = 24 * 3600
	// MaxResults 是结果表的总条数上限。
	MaxResults = 20000
	// MaxLatencyMs / MaxStatus / MaxCertDays 是接受结果的物理上界。
	MaxLatencyMs = 600000
	MaxStatus    = 999
	MaxCertDays  = 36500
)

// Worker 是一个多视角探测 worker。
type Worker struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Token     string `json:"token"`
	Region    string `json:"region,omitempty"`
	Enabled   bool   `json:"enabled"`
	LastSeen  int64  `json:"lastSeen,omitempty"`
	LastIP    string `json:"lastIp,omitempty"`
	CreatedAt int64  `json:"createdAt"`
}

// Result 是一个 worker 对某个服务的最新探测结果。
type Result struct {
	WorkerID   string `json:"workerId"`
	WorkerName string `json:"workerName,omitempty"`
	ServiceID  string `json:"serviceId"`
	OK         bool   `json:"ok"`
	LatencyMs  int    `json:"latencyMs"`
	Status     int    `json:"status,omitempty"`
	CertDays   int    `json:"certDays,omitempty"`
	Detail     string `json:"detail,omitempty"`
	TS         int64  `json:"ts"`
	Region     string `json:"region,omitempty"`
}

// Summary 是某个服务在全部 worker 上的汇总。
type Summary struct {
	Total   int      `json:"total"`
	OK      int      `json:"ok"`
	Down    int      `json:"down"`
	Results []Result `json:"results"`
}

type workersFile struct {
	Version int       `json:"version"`
	Workers []*Worker `json:"workers"`
}

type resultsFile struct {
	Version int       `json:"version"`
	Results []*Result `json:"results"`
}

// Manager 持有 worker 与最新结果，负责并发安全与持久化。
type Manager struct {
	mu      sync.Mutex
	dir     string
	wPath   string
	rPath   string
	workers map[string]*Worker
	results map[string]*Result // workerID|serviceID
	now     func() int64
}

// New 从 dir 加载（缺失视为空；损坏的文件隔离改名后按空启动，不阻塞面板）。
func New(dir string) *Manager {
	m := &Manager{
		dir: dir, wPath: filepath.Join(dir, "workers.json"), rPath: filepath.Join(dir, "results.json"),
		workers: map[string]*Worker{}, results: map[string]*Result{},
		now: func() int64 { return time.Now().Unix() },
	}
	if raw, err := os.ReadFile(m.wPath); err == nil {
		var f workersFile
		if jerr := json.Unmarshal(raw, &f); jerr != nil {
			bak := fmt.Sprintf("%s.corrupt-%d", m.wPath, time.Now().Unix())
			_ = os.Rename(m.wPath, bak)
			log.Printf("⚠ 多视角探测配置损坏，已隔离到 %s: %v", bak, jerr)
		} else {
			for _, w := range f.Workers {
				if w == nil || w.ID == "" || w.Token == "" {
					continue
				}
				cp := *w
				m.workers[cp.ID] = &cp
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		log.Printf("⚠ 读取多视角探测配置失败（按空配置启动）: %v", err)
	}
	if raw, err := os.ReadFile(m.rPath); err == nil {
		var f resultsFile
		if jerr := json.Unmarshal(raw, &f); jerr != nil {
			log.Printf("⚠ 多视角探测结果文件损坏，已忽略: %v", jerr)
		} else {
			for _, r := range f.Results {
				if r == nil || r.WorkerID == "" || r.ServiceID == "" {
					continue
				}
				cp := *r
				m.results[r.WorkerID+"|"+r.ServiceID] = &cp
			}
		}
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

// Now 取当前时间（调用方不得持锁）。
func (m *Manager) Now() int64 {
	m.mu.Lock()
	fn := m.now
	m.mu.Unlock()
	return fn()
}

// List 返回全部 worker（含 token，按创建时间倒序）。
func (m *Manager) List() []Worker {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Worker, 0, len(m.workers))
	for _, w := range m.workers {
		out = append(out, *w)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt > out[j].CreatedAt
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// Create 新建 worker 并返回含 token 的条目。
func (m *Manager) Create(name, region string) (Worker, error) {
	name, err := cleanText(name, MaxNameLen)
	if err != nil || name == "" {
		if err != nil {
			return Worker{}, fmt.Errorf("名称%v", err)
		}
		return Worker{}, errors.New("名称不能为空")
	}
	region, err = cleanText(region, MaxRegionLen)
	if err != nil {
		return Worker{}, fmt.Errorf("区域%v", err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.workers) >= MaxWorkers {
		return Worker{}, fmt.Errorf("最多创建 %d 个探测 worker", MaxWorkers)
	}
	tok, terr := randomToken()
	if terr != nil {
		return Worker{}, terr
	}
	id := "vt_" + randHex(8)
	for _, dup := m.workers[id]; dup; _, dup = m.workers[id] {
		id = "vt_" + randHex(8)
	}
	w := &Worker{ID: id, Name: name, Region: region, Token: tok, Enabled: true, CreatedAt: m.now()}
	m.workers[id] = w
	if err := m.saveWorkersLocked(); err != nil {
		delete(m.workers, id)
		return Worker{}, fmt.Errorf("保存多视角配置失败: %w", err)
	}
	return *w, nil
}

// Update 修改 worker 的名称/区域/启停。
func (m *Manager) Update(id string, name, region *string, enabled *bool) (Worker, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w, ok := m.workers[id]
	if !ok {
		return Worker{}, os.ErrNotExist
	}
	if name != nil {
		v, err := cleanText(*name, MaxNameLen)
		if err != nil {
			return Worker{}, fmt.Errorf("名称%v", err)
		}
		if v == "" {
			return Worker{}, errors.New("名称不能为空")
		}
		w.Name = v
	}
	if region != nil {
		v, err := cleanText(*region, MaxRegionLen)
		if err != nil {
			return Worker{}, fmt.Errorf("区域%v", err)
		}
		w.Region = v
	}
	if enabled != nil {
		w.Enabled = *enabled
	}
	if err := m.saveWorkersLocked(); err != nil {
		return Worker{}, err
	}
	return *w, nil
}

// Delete 删除 worker 及其结果。
func (m *Manager) Delete(id string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.workers[id]; !ok {
		return false, nil
	}
	delete(m.workers, id)
	for k, r := range m.results {
		if r.WorkerID == id {
			delete(m.results, k)
		}
	}
	_ = m.saveResultsLocked()
	if err := m.saveWorkersLocked(); err != nil {
		return false, err
	}
	return true, nil
}

// Touch 校验 token（只接受启用的 worker），并更新最近心跳时间与来源 IP。
func (m *Manager) Touch(token, ip string) (Worker, bool) {
	token = strings.TrimSpace(token)
	if token == "" {
		return Worker{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var hit *Worker
	for _, w := range m.workers {
		if w.Token == token {
			hit = w
			break
		}
	}
	if hit == nil || !hit.Enabled {
		return Worker{}, false
	}
	now := m.now()
	if hit.LastSeen != now || hit.LastIP != ip {
		hit.LastSeen = now
		hit.LastIP = ip
		if err := m.saveWorkersLocked(); err != nil {
			log.Printf("保存多视角 worker 心跳失败: %v", err)
		}
	}
	return *hit, true
}

// Report 写入一个 worker 的探测结果（ServiceID 由调用方先过滤为存在的服务）。
// 返回实际接受的条数。
func (m *Manager) Report(workerID string, list []Result) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	w, ok := m.workers[workerID]
	if !ok {
		return 0
	}
	now := m.now()
	accepted := 0
	for _, r := range list {
		sid := strings.TrimSpace(r.ServiceID)
		if sid == "" || len(sid) > 64 {
			continue
		}
		lat := clampInt(r.LatencyMs, 0, MaxLatencyMs)
		st := clampInt(r.Status, 0, MaxStatus)
		cd := clampInt(r.CertDays, -1, MaxCertDays)
		detail := clipText(r.Detail, MaxDetailLen)
		cp := Result{
			WorkerID: workerID, WorkerName: w.Name, Region: w.Region,
			ServiceID: sid, OK: r.OK, LatencyMs: lat, Status: st, CertDays: cd,
			Detail: detail, TS: now,
		}
		m.results[workerID+"|"+sid] = &cp
		accepted++
	}
	m.pruneLocked(now)
	if accepted > 0 {
		if err := m.saveResultsLocked(); err != nil {
			log.Printf("保存多视角探测结果失败: %v", err)
		}
	}
	return accepted
}

// pruneLocked 丢弃过期结果/已删除 worker 的结果，并保证总条数上限。
func (m *Manager) pruneLocked(now int64) {
	for k, r := range m.results {
		if now-r.TS > ResultTTL {
			delete(m.results, k)
			continue
		}
		if _, ok := m.workers[r.WorkerID]; !ok {
			delete(m.results, k)
		}
	}
	if len(m.results) <= MaxResults {
		return
	}
	oldest := make([]*Result, 0, len(m.results))
	for _, r := range m.results {
		oldest = append(oldest, r)
	}
	sort.Slice(oldest, func(i, j int) bool { return oldest[i].TS < oldest[j].TS })
	for i := 0; i < len(oldest)-MaxResults; i++ {
		delete(m.results, oldest[i].WorkerID+"|"+oldest[i].ServiceID)
	}
}

// Summary 按服务汇总当前有效结果（只包含仍存在且启用的 worker）。
func (m *Manager) Summary() map[string]Summary {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	out := map[string]Summary{}
	for _, r := range m.results {
		if now-r.TS > ResultTTL {
			continue
		}
		w, ok := m.workers[r.WorkerID]
		if !ok || !w.Enabled {
			continue
		}
		s := out[r.ServiceID]
		cp := *r
		cp.WorkerName, cp.Region = w.Name, w.Region
		s.Results = append(s.Results, cp)
		s.Total++
		if cp.OK {
			s.OK++
		} else {
			s.Down++
		}
		out[r.ServiceID] = s
	}
	for k, s := range out {
		sort.Slice(s.Results, func(i, j int) bool {
			if s.Results[i].WorkerName != s.Results[j].WorkerName {
				return s.Results[i].WorkerName < s.Results[j].WorkerName
			}
			return s.Results[i].WorkerID < s.Results[j].WorkerID
		})
		out[k] = s
	}
	return out
}

func (m *Manager) saveWorkersLocked() error {
	list := make([]*Worker, 0, len(m.workers))
	for _, w := range m.workers {
		cp := *w
		list = append(list, &cp)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	raw, err := json.MarshalIndent(workersFile{Version: 1, Workers: list}, "", "  ")
	if err != nil {
		return err
	}
	return m.writeFile(m.wPath, append(raw, '\n'))
}

func (m *Manager) saveResultsLocked() error {
	list := make([]*Result, 0, len(m.results))
	for _, r := range m.results {
		cp := *r
		list = append(list, &cp)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].TS != list[j].TS {
			return list[i].TS < list[j].TS
		}
		return list[i].WorkerID+list[i].ServiceID < list[j].WorkerID+list[j].ServiceID
	})
	raw, err := json.Marshal(resultsFile{Version: 1, Results: list})
	if err != nil {
		return err
	}
	return m.writeFile(m.rPath, append(raw, '\n'))
}

func (m *Manager) writeFile(path string, data []byte) error {
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		return err
	}
	return atomicfile.Write(path+".tmp", path, data, 0o600)
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// clipText 清洗并截断到 max 个字符（用于上报的 detail：超长截断而不是整条拒绝）。
func clipText(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > max {
		s = string(r[:max])
	}
	return s
}

func cleanText(s string, max int) (string, error) {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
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
		return "", fmt.Errorf("生成探测令牌失败: %w", err)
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
