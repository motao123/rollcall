package store

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/motao123/rollcall/internal/model"
)

// 告警历史归档：内存与快照只保留最近 AlertRetainMax 条告警，更早的记录
// 如果不落盘就会在告警风暴后永久丢失，事后无法复盘。告警第一次置为已恢复时
// 追加一行 JSON 到 alerts-archive.jsonl（与审计日志同目录），按大小滚动保留
// 若干份——不进入 state.json，避免每分钟一次的全量快照携带只增不改的历史。
const (
	alertArchiveFile    = "alerts-archive.jsonl"
	alertArchiveMax     = 4 << 20 // 单个归档文件上限 4 MiB
	alertArchiveFiles   = 5       // 主文件 + .1 ... .4，合计最多约 20 MiB
	alertArchiveMaxRows = 500     // 单次查询最多返回条数
)

// 归档查询的错误语义。
var (
	ErrAlertNotFound = errors.New("告警不存在")
	ErrAlertResolved = errors.New("告警已恢复，无需确认")
)

func (s *Store) alertArchivePath() string {
	return filepath.Join(filepath.Dir(s.path), alertArchiveFile)
}

// queueArchiveLocked 把已恢复告警的副本排入待归档队列。
// 调用方必须持有 s.mu；真正的磁盘写入在解锁后由 FlushAlertArchive 完成。
func (s *Store) queueArchiveLocked(a *model.Alert) {
	if a == nil || a.ResolvedAt == 0 || s.path == "" {
		return
	}
	cp := *a
	s.archPending = append(s.archPending, &cp)
}

// FlushAlertArchive 把待归档告警追加到滚动归档文件。
// 写入失败只记录日志：归档是辅助历史，不能反过来阻塞告警状态机。
func (s *Store) FlushAlertArchive() {
	s.archMu.Lock()
	defer s.archMu.Unlock()
	if len(s.archPending) == 0 || s.path == "" {
		s.archPending = nil
		return
	}
	items := s.archPending
	s.archPending = nil

	var buf strings.Builder
	for _, a := range items {
		b, err := json.Marshal(a)
		if err != nil {
			continue
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	if buf.Len() == 0 {
		return
	}
	path := s.alertArchivePath()
	if err := rotateArchive(path, buf.Len()); err != nil {
		log.Printf("告警归档滚动失败: %v", err)
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		log.Printf("打开告警归档失败: %v", err)
		return
	}
	if _, err := f.WriteString(buf.String()); err != nil {
		_ = f.Close()
		log.Printf("写入告警归档失败: %v", err)
		return
	}
	// 与快照、审计同样的耐久性要求：归档是事后追溯依据，落盘前先刷。
	if err := f.Sync(); err != nil {
		_ = f.Close()
		log.Printf("同步告警归档失败: %v", err)
		return
	}
	if err := f.Close(); err != nil {
		log.Printf("关闭告警归档失败: %v", err)
	}
}

// rotateArchive 在追加前检查大小：写满一檔就顺延 .1 … .(files-1)，最旧一份丢弃。
func rotateArchive(path string, incoming int) error {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if info.Size()+int64(incoming) <= alertArchiveMax {
		return nil
	}
	_ = os.Remove(path + "." + strconv.Itoa(alertArchiveFiles-1))
	for i := alertArchiveFiles - 2; i >= 1; i-- {
		old := path + "." + strconv.Itoa(i)
		if _, err := os.Stat(old); err != nil {
			continue
		}
		if err := os.Rename(old, path+"."+strconv.Itoa(i+1)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return os.Rename(path, path+".1")
}

// AlertArchiveQuery 是归档查询的过滤条件。From/To 为 0 表示不限。
type AlertArchiveQuery struct {
	From   int64
	To     int64
	Limit  int
	Offset int
}

// AlertArchivePage 读取归档文件中满足时间窗的告警（按开始时间倒序）。
// 归档只包含已恢复的历史记录；当前仍在内存中的记录仍通过 /api/v1/alerts 查询。
func (s *Store) AlertArchivePage(q AlertArchiveQuery) ([]*model.Alert, int, error) {
	if q.Limit <= 0 {
		q.Limit = 50
	}
	if q.Limit > alertArchiveMaxRows {
		q.Limit = alertArchiveMaxRows
	}
	if q.Offset < 0 {
		q.Offset = 0
	}
	base := s.alertArchivePath()
	matched := make([]*model.Alert, 0, 64)

	// 主文件最新，.1 … 更旧；但同一告警只会被归档一次，顺序只影响读取，
	// 最终按 StartedAt 排序输出。坏行（崩溃截断）跳过，不让一行脏数据卡死查询。
	paths := make([]string, 0, alertArchiveFiles)
	paths = append(paths, base)
	for i := 1; i < alertArchiveFiles; i++ {
		paths = append(paths, base+"."+strconv.Itoa(i))
	}
	for _, p := range paths {
		f, err := os.Open(p)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, 0, fmt.Errorf("读取告警归档: %w", err)
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
		seen := map[string]struct{}{}
		for sc.Scan() {
			line := sc.Bytes()
			if len(line) == 0 {
				continue
			}
			var a model.Alert
			if err := json.Unmarshal(line, &a); err != nil || a.ID == "" {
				continue
			}
			if q.From > 0 && a.StartedAt < q.From {
				continue
			}
			if q.To > 0 && a.StartedAt > q.To {
				continue
			}
			if _, dup := seen[a.ID]; dup {
				continue
			}
			seen[a.ID] = struct{}{}
			cp := a
			matched = append(matched, &cp)
		}
		scanErr := sc.Err()
		_ = f.Close()
		if scanErr != nil {
			return nil, 0, fmt.Errorf("解析告警归档 %s: %w", filepath.Base(p), scanErr)
		}
	}

	sort.SliceStable(matched, func(i, j int) bool {
		if matched[i].StartedAt != matched[j].StartedAt {
			return matched[i].StartedAt > matched[j].StartedAt
		}
		return matched[i].ID > matched[j].ID
	})
	total := len(matched)
	if q.Offset >= total {
		return []*model.Alert{}, total, nil
	}
	end := q.Offset + q.Limit
	if end > total {
		end = total
	}
	return matched[q.Offset:end], total, nil
}

// AckAlert 确认一条仍在持续的告警：记录确认时间与可选备注。
// 确认只抑制重复提醒与升级，不会把告警置为已恢复（指标回落由引擎照常关闭）。
// 已确认过的告警再次确认时保留原确认时间，仅更新备注。
func (s *Store) AckAlert(id, note string) (*model.Alert, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, ErrAlertNotFound
	}
	note = strings.TrimSpace(note)
	if len([]rune(note)) > 200 {
		note = string([]rune(note)[:200])
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.alerts {
		if a.ID != id {
			continue
		}
		if a.ResolvedAt != 0 {
			return nil, ErrAlertResolved
		}
		changed := false
		if a.AckedAt == 0 {
			a.AckedAt = time.Now().Unix()
			changed = true
		}
		if note != "" && note != a.AckNote {
			a.AckNote = note
			changed = true
		}
		if changed {
			s.RequestSave()
		}
		cp := *a
		return &cp, nil
	}
	return nil, ErrAlertNotFound
}

// NotifyQueueHealth 是通知队列的即时健康快照（用于控制面自检）。
type NotifyQueueHealth struct {
	Pending int
	Failed  int
}

// NotifyQueueHealth 统计当前待投递与重试耗尽（failed）的任务数。
// NotifyStats 中的 Failed 是跨重启累计计数器，不代表"现在有多少条卡住"；
// 自检告警需要的是实时存量，否则历史失败会让告警永远无法恢复。
func (s *Store) NotifyQueueHealth() NotifyQueueHealth {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var h NotifyQueueHealth
	for _, j := range s.notifyJobs {
		switch j.Status {
		case model.NotifyPending:
			h.Pending++
		case model.NotifyFailed:
			h.Failed++
		}
	}
	return h
}
