package store

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/motao123/rollcall/internal/atomicfile"
	"github.com/motao123/rollcall/internal/model"
)

// 历史分片（v1.11 起；v1.73.0 起追加写）：每个节点一个基础文件
// <data>/series/<id>.json.gz 与一个追加日志 <data>/series/<id>.log。
//
// 演进过程：
//   - 早期 series 内嵌在 state.json，60 秒快照要把 30MB 历史整份深拷贝、
//     编码、gzip，实测 662ms（VPS@40 节点）。
//   - v1.11 拆成每节点独立分片，按脏标记增量重写：每次仍要重写该节点的
//     全部历史点（最多 960 点 ≈ 24 小时），5 分钟一次的写放大仍不小。
//   - v1.73.0 起改为「基础快照 + 追加日志（append-only log）」：
//     已落盘过基础文件的节点，后续只把**新增点**逐行 JSON 追加到 .log
//     （一次 flush 通常只有几个点），累计追加到阈值后 compact 成新的
//     基础快照并删除日志。加载时合并基础点与日志点（同一 TS 以日志中
//     靠后的记录为准，覆盖同秒重报），再按 TS 升序灌入 Ring。
//
// 损耗模型：基础快照仍走原子写（tmp + fsync + rename），日志追加每条
// 记录前置换行并整块一次 write + fsync；追加部分失败时不推进已落盘
// 时间戳，下一次 flush 重试，最多产生重复行（加载时按 TS 去重）。
//
// 代价：回滚到 v1.11 之前的版本读不到历史（它们只认 state.json 内嵌
// series），回滚到 v1.73 之前只读 .json.gz（会少最后一段日志），升级/回滚
// 前可执行 FlushSeries 或等待 compact 完成。

const (
	seriesShardVersion = 1
	// seriesCompactEntries 是单个节点追加日志允许的最大记录数：
	// 达到后下一次 flush 改写基础快照并删除日志（每 30 秒一个点 ≈ 1 小时）。
	seriesCompactEntries = 120
)

// seriesShard 是单个节点基础分片的内容。
// 带 NodeID 而不是靠文件名反查：文件名可能是十六进制编码（见 shardFileName）。
type seriesShard struct {
	SchemaVersion int             `json:"schemaVersion"`
	NodeID        string          `json:"nodeId"`
	SavedAt       int64           `json:"savedAt"`
	Points        []model.Metrics `json:"points"`
}

// seriesLogRecord 是追加日志的一行：自带 NodeID，即使基础分片损坏或缺失，
// 单独读取日志也能归属到正确节点。
type seriesLogRecord struct {
	NodeID string        `json:"nodeId"`
	Point  model.Metrics `json:"point"`
}

func (s *Store) seriesDirPath() string {
	return filepath.Join(filepath.Dir(s.path), "series")
}

// shardFileName 生成基础分片文件名。
//
// 节点 ID 由 NewID 生成（字母数字 + 下划线），但导入备份进来的 ID 可能含
// 其它字符。对不安全字符整体做十六进制编码，避免路径穿越与非法文件名。
func shardFileName(id string) string {
	if id == "" {
		return "empty.json.gz"
	}
	safe := true
	for i := 0; i < len(id); i++ {
		c := id[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_':
		default:
			safe = false
		}
		if !safe {
			break
		}
	}
	if safe {
		return id + ".json.gz"
	}
	return "x" + hex.EncodeToString([]byte(id)) + ".json.gz"
}

// shardLogFileName 返回与基础分片同名的追加日志文件名（把 .json.gz 换成 .log）。
func shardLogFileName(id string) string {
	return strings.TrimSuffix(shardFileName(id), ".json.gz") + ".log"
}

func (s *Store) shardPath(id string) string {
	return filepath.Join(s.seriesDirPath(), shardFileName(id))
}

func (s *Store) shardLogPath(id string) string {
	return filepath.Join(s.seriesDirPath(), shardLogFileName(id))
}

// writeSeriesShard 原子写入一个节点的基础历史分片（完整环内容）。
func writeSeriesShard(dir, id string, pts []model.Metrics, savedAt int64) (int64, error) {
	sh := seriesShard{
		SchemaVersion: seriesShardVersion,
		NodeID:        id,
		SavedAt:       savedAt,
		Points:        pts,
	}
	raw, err := json.Marshal(&sh)
	if err != nil {
		return 0, err
	}
	enc, err := encodeSnapshot(raw)
	if err != nil {
		return 0, fmt.Errorf("压缩历史分片 %s: %w", id, err)
	}
	name := shardFileName(id)
	// 临时文件名带上目标名，避免同一目录下多个分片并发写时互相覆盖。
	tmp := filepath.Join(dir, ".tmp-"+name)
	if err := atomicfile.Write(tmp, filepath.Join(dir, name), enc, 0o600); err != nil {
		return 0, err
	}
	return int64(len(enc)), nil
}

// appendSeriesLog 把新增点逐行追加到 <id>.log。
//
// 每条记录前置一个换行符：即使上一次追加失败留下半行垃圾，下一条记录也会
// 从新行开始，不会被半行拼坏；加载时忽略空行与解析失败的行即可。
// 返回写入字节数与记录条数。
func appendSeriesLog(dir, id string, delta []model.Metrics) (int64, int, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return 0, 0, err
	}
	var buf []byte
	for _, p := range delta {
		line, err := json.Marshal(seriesLogRecord{NodeID: id, Point: p})
		if err != nil {
			return 0, 0, err
		}
		buf = append(buf, '\n')
		buf = append(buf, line...)
	}
	buf = append(buf, '\n')
	path := filepath.Join(dir, shardLogFileName(id))
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return 0, 0, err
	}
	n, werr := f.Write(buf)
	if werr == nil {
		werr = f.Sync()
	}
	cerr := f.Close()
	if werr != nil {
		return int64(n), 0, werr
	}
	if cerr != nil {
		return int64(n), 0, cerr
	}
	return int64(n), len(delta), nil
}

// loadedSeries 是加载阶段合并中的单节点历史。
type loadedSeries struct {
	points  map[int64]model.Metrics
	hasBase bool
	logRows int
	order   int // 首次出现顺序，保证日志/基础归属稳定
}

// loadSeriesShards 从目录加载历史：先读基础分片，再合并追加日志。
//
// 孤儿规则与 pruneSeriesShards 保持一致：没有节点记录的分片与日志都不加载。
// 单个文件损坏不阻塞启动：基础损坏仍有日志可用，日志个别行损坏只跳过该行。
func (s *Store) loadSeriesShards() error {
	if s.sqlite != nil {
		return s.loadSeriesFromSQLite()
	}
	dir := s.seriesDirPath()
	ents, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("读取历史分片目录 %s: %w", dir, err)
	}

	loaded := map[string]*loadedSeries{}
	nextOrder := 0
	get := func(id string) *loadedSeries {
		ls := loaded[id]
		if ls == nil {
			ls = &loadedSeries{points: map[int64]model.Metrics{}, order: nextOrder}
			nextOrder++
			loaded[id] = ls
		}
		return ls
	}

	sorted := make([]os.DirEntry, len(ents))
	copy(sorted, ents)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name() < sorted[j].Name() })

	// 先读基础分片，再读日志：日志中的同 TS 记录要覆盖基础点。
	for _, e := range sorted {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".json.gz") {
			continue
		}
		b, rerr := os.ReadFile(filepath.Join(dir, name))
		if rerr != nil {
			continue
		}
		raw, derr := decodeSnapshot(b)
		if derr != nil {
			continue
		}
		var sh seriesShard
		if jerr := json.Unmarshal(raw, &sh); jerr != nil || sh.NodeID == "" {
			continue
		}
		ls := get(sh.NodeID)
		ls.hasBase = true
		for _, p := range sh.Points {
			ls.points[p.TS] = p
		}
	}

	skipped := 0
	for _, e := range sorted {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".log") {
			continue
		}
		b, rerr := os.ReadFile(filepath.Join(dir, name))
		if rerr != nil {
			skipped++
			continue
		}
		// 逐行解析：空行跳过（appendSeriesLog 每条记录前后都有换行），
		// 半行/损坏行只丢该行。
		rows := 0
		for _, line := range strings.Split(string(b), "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			var rec seriesLogRecord
			if jerr := json.Unmarshal([]byte(line), &rec); jerr != nil || rec.NodeID == "" || rec.Point.TS == 0 {
				continue
			}
			ls := get(rec.NodeID)
			ls.points[rec.Point.TS] = rec.Point
			ls.logRows++
			rows++
		}
		if rows == 0 {
			skipped++
		}
	}

	for id, ls := range loaded {
		// ★ 以节点为准：没有节点记录的分片/日志视为孤儿，不加载。
		if _, ok := s.nodes[id]; !ok {
			skipped++
			continue
		}
		pts := make([]model.Metrics, 0, len(ls.points))
		for _, p := range ls.points {
			pts = append(pts, p)
		}
		sort.Slice(pts, func(i, j int) bool { return pts[i].TS < pts[j].TS })
		r := NewRing(RingSize)
		for _, p := range pts {
			r.Add(p)
		}
		s.mu.Lock()
		s.series[id] = r
		// 已落盘的内容不需要再写一次：把 seq 与 saved 对齐。
		s.seriesSeq[id] = 1
		s.seriesSaved[id] = 1
		s.seriesHasBase[id] = ls.hasBase
		s.seriesLogRows[id] = ls.logRows
		if len(pts) > 0 {
			s.seriesApplied[id] = pts[len(pts)-1].TS
		}
		s.mu.Unlock()
	}
	if skipped > 0 {
		log.Printf("历史分片：加载 %d 个节点，跳过 %d 个文件（损坏、空日志或对应节点不存在）", len(loaded), skipped)
	}
	return nil
}

// pruneSeriesShards 删除不再对应任何节点的分片与日志文件。
//
// 调用点在 Save 内（已持 saveMu，串行）：节点删除后最多几分钟磁盘就干净了。
func (s *Store) pruneSeriesShards() int {
	dir := s.seriesDirPath()
	ents, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	live := make(map[string]bool, len(ents))
	s.mu.RLock()
	for id := range s.nodes {
		live[shardFileName(id)] = true
		live[shardLogFileName(id)] = true
	}
	s.mu.RUnlock()

	removed := 0
	for _, e := range ents {
		name := e.Name()
		if e.IsDir() || strings.HasPrefix(name, ".tmp-") {
			// 临时文件由写入方负责清理；这里只兜底清掉超过 1 小时的残留。
			if strings.HasPrefix(name, ".tmp-") {
				if info, ierr := e.Info(); ierr == nil && time.Since(info.ModTime()) > time.Hour {
					if os.Remove(filepath.Join(dir, name)) == nil {
						removed++
					}
				}
			}
			continue
		}
		if (!strings.HasSuffix(name, ".json.gz") && !strings.HasSuffix(name, ".log")) || live[name] {
			continue
		}
		if os.Remove(filepath.Join(dir, name)) == nil {
			removed++
		}
	}
	return removed
}

// shardTask 是一次 flush 中待落盘的节点快照（锁内拷贝，锁外写盘）。
type shardTask struct {
	id      string
	seq     uint64
	pts     []model.Metrics // 完整环（已复制）
	applied int64           // 已落盘的最后时间戳（0=无）
	hasBase bool            // 基础快照是否存在
	logRows int             // 追加日志中已有记录数
}

// collectShardTasks 在持读锁时收集"有新数据"的节点。
//
// 返回的 pts 必须来自 Ring.Slice()（已复制），否则解锁后与写入路径撞车。
func (s *Store) collectShardTasks() []shardTask {
	tasks := make([]shardTask, 0, len(s.series))
	for id, seq := range s.seriesSeq {
		if seq <= s.seriesSaved[id] {
			continue
		}
		r := s.series[id]
		if r == nil || r.n == 0 {
			continue
		}
		tasks = append(tasks, shardTask{
			id:      id,
			seq:     seq,
			pts:     r.Slice(),
			applied: s.seriesApplied[id],
			hasBase: s.seriesHasBase[id],
			logRows: s.seriesLogRows[id],
		})
	}
	return tasks
}

// deltaSince 返回 pts 中尚未落盘的点：TS >= applied（含等于，覆盖同秒重报）。
// applied <= 0 表示从未落盘，返回全部点。
func deltaSince(pts []model.Metrics, applied int64) []model.Metrics {
	if applied <= 0 {
		return pts
	}
	i := sort.Search(len(pts), func(i int) bool { return pts[i].TS >= applied })
	if i >= len(pts) {
		return nil
	}
	return pts[i:]
}

// flushSeriesShards 写盘并推进已保存序号。
//
// 已有基础快照且日志未满阈值时只追加新增点；否则写完整基础快照并清空日志
// （首次落盘、导入/迁移后、以及每 seriesCompactEntries 条后的 compact）。
// 单个分片失败不中断其它分片与主快照：失败的分片留在 seriesSeq 里，
// 下一次 flush 会重试（因为 saved < seq）。
func (s *Store) flushSeriesShards(tasks []shardTask, savedAt int64) (saveTiming, error) {
	var tm saveTiming
	if len(tasks) == 0 {
		return tm, nil
	}
	dir := s.seriesDirPath()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return tm, fmt.Errorf("创建历史分片目录 %s: %w", dir, err)
	}

	start := time.Now()
	var firstErr error
	for _, t := range tasks {
		if len(t.pts) == 0 {
			s.mu.Lock()
			if s.seriesSaved[t.id] < t.seq {
				s.seriesSaved[t.id] = t.seq
			}
			s.mu.Unlock()
			continue
		}
		lastTS := t.pts[len(t.pts)-1].TS
		compact := !t.hasBase || t.applied <= 0 || t.applied > lastTS || t.logRows >= seriesCompactEntries
		if compact {
			n, err := writeSeriesShard(dir, t.id, t.pts, savedAt)
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			// 基础快照已包含全部点：删除追加日志，避免下次加载重复合并。
			if rerr := os.Remove(s.shardLogPath(t.id)); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
				if firstErr == nil {
					firstErr = rerr
				}
			}
			tm.SeriesBytes += n
			tm.SeriesFiles++
			s.mu.Lock()
			s.seriesHasBase[t.id] = true
			s.seriesLogRows[t.id] = 0
			s.seriesApplied[t.id] = lastTS
			if s.seriesSaved[t.id] < t.seq {
				s.seriesSaved[t.id] = t.seq
			}
			s.mu.Unlock()
			continue
		}
		delta := deltaSince(t.pts, t.applied)
		if len(delta) == 0 {
			s.mu.Lock()
			if s.seriesSaved[t.id] < t.seq {
				s.seriesSaved[t.id] = t.seq
			}
			s.mu.Unlock()
			continue
		}
		// 新点太多（例如长时间没 flush）时直接 compact，比追加一大段日志更省空间。
		if len(delta) >= seriesCompactEntries/2 {
			n, err := writeSeriesShard(dir, t.id, t.pts, savedAt)
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			if rerr := os.Remove(s.shardLogPath(t.id)); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
				if firstErr == nil {
					firstErr = rerr
				}
			}
			tm.SeriesBytes += n
			tm.SeriesFiles++
			s.mu.Lock()
			s.seriesHasBase[t.id] = true
			s.seriesLogRows[t.id] = 0
			s.seriesApplied[t.id] = lastTS
			if s.seriesSaved[t.id] < t.seq {
				s.seriesSaved[t.id] = t.seq
			}
			s.mu.Unlock()
			continue
		}
		n, rows, err := appendSeriesLog(dir, t.id, delta)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		tm.SeriesBytes += n
		tm.SeriesFiles++
		s.mu.Lock()
		s.seriesLogRows[t.id] += rows
		s.seriesApplied[t.id] = delta[len(delta)-1].TS
		if s.seriesSaved[t.id] < t.seq {
			s.seriesSaved[t.id] = t.seq
		}
		s.mu.Unlock()
	}
	tm.Series = time.Since(start)
	return tm, firstErr
}
