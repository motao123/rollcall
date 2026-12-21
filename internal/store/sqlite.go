package store

// 可选 SQLite 持久化后端（默认不启用，零依赖默认路径不变）。
//
// 启用方式：
//   go build -tags sqlite ./cmd/server
//   rollcall-server -sqlite /var/lib/rollcall/rollcall.db   （或 ROLLCALL_SQLITE）
//
// 语义：
//   - 与默认文件后端互斥：启用后主快照（JSON）、各节点序列点（series_points）、
//     聚合历史（history）都写入同一个 SQLite 库；不再写 state.json / series/ / history.json。
//   - 首次启用时若库为空而数据目录里已有文件后端数据，会先载入文件数据并整库迁移。
//   - 迁移后旧文件保留不动：去掉 -sqlite 即可回退到文件后端（但会丢掉迁移后的新变更，
//     回退前请用备份/导出功能）。备份文件后端时注意 SQLite 库需用 sqlite3 .backup 或停服拷贝。
//   - 驱动使用纯 Go 的 modernc.org/sqlite，通过 build tag `sqlite` 隔离：
//     默认构建的二进制不包含 SQLite 驱动，也不引入任何第三方依赖。
//
// 本文件（无 build tag）只定义接口与 Store 侧逻辑；驱动注册在 sqlite_enabled.go。

import (
	"errors"
	"fmt"
	"log"
	"sort"
	"time"

	"github.com/motao123/rollcall/internal/model"
)

// sqliteStore 是 SQLite 后端的最小接口（实现见 sqlite_enabled.go）。
type sqliteStore interface {
	Close() error
	HasState() (bool, error)
	LoadState() (raw []byte, ok bool, err error)
	SaveState(raw []byte) error
	LoadSeriesPoints() (map[string][]model.Metrics, error)
	UpsertSeries(nodeID string, pts []model.Metrics) error
	DeleteSeries(nodeID string) error
	PruneSeries(live map[string]bool) (removedNodes int, err error)
	LoadHistory() (raw []byte, ok bool, err error)
	SaveHistory(raw []byte) error
}

// ErrSQLiteUnsupported 在未使用 `-tags sqlite` 构建时返回。
var ErrSQLiteUnsupported = errors.New("当前构建未包含 SQLite 后端：请使用 `go build -tags sqlite ./cmd/server` 重新构建后再启用 -sqlite")

// sqliteOpen 由 sqlite_enabled.go 的 init 注册；默认构建为 nil。
var sqliteOpen func(dataDir, dsn string) (sqliteStore, error)

// SQLiteSupported 报告当前二进制是否编入了 SQLite 后端。
func SQLiteSupported() bool { return sqliteOpen != nil }

// NewSQLite 创建使用 SQLite 持久化后端的 Store。
//
// 库中已有快照时直接从 SQLite 载入；库为空时先按文件后端载入旧数据
// （若存在）并写入 SQLite，完成一次性迁移。
func NewSQLite(dataDir, dsn string) (*Store, error) {
	open := sqliteOpen
	if open == nil {
		return nil, ErrSQLiteUnsupported
	}
	s := newStore(dataDir)
	if s.loadErr != nil {
		return s, s.loadErr
	}
	b, err := open(dataDir, dsn)
	if err != nil {
		return nil, err
	}
	has, err := b.HasState()
	if err != nil {
		_ = b.Close()
		return nil, fmt.Errorf("检查 SQLite 快照: %w", err)
	}
	if !has {
		// 首次启用：把文件后端已有数据载入内存，再整库写入 SQLite。
		if err := s.loadAll(); err != nil {
			_ = b.Close()
			s.loadErr = err
			return s, err
		}
		s.sqlite = b
		s.mu.Lock()
		for id := range s.seriesSeq {
			s.seriesSaved[id] = 0
			s.seriesHasBase[id] = false
			s.seriesApplied[id] = 0
		}
		s.mu.Unlock()
		s.seriesLastAt = time.Time{}
		s.mu.Lock()
		s.historyDirty = true
		s.mu.Unlock()
		if err := s.Save(); err != nil {
			_ = b.Close()
			s.sqlite = nil
			return nil, fmt.Errorf("迁移快照到 SQLite: %w", err)
		}
		if err := s.SaveHistory(); err != nil {
			_ = b.Close()
			s.sqlite = nil
			return nil, fmt.Errorf("迁移历史到 SQLite: %w", err)
		}
		log.Printf("SQLite 后端：首次启用，已把文件后端数据迁移到数据库")
		return s, nil
	}
	s.sqlite = b
	if err := s.loadAll(); err != nil {
		s.loadErr = err
		_ = b.Close()
		s.sqlite = nil
		return s, err
	}
	return s, nil
}

// Close 关闭底层 SQLite 连接（文件后端无操作）。
func (s *Store) Close() error {
	if s.sqlite != nil {
		return s.sqlite.Close()
	}
	return nil
}

// flushSeriesSQLite 把脏节点的增量点 upsert 进 series_points。
// 与 flushSeriesShards 语义一致：失败不阻断主快照，不推进 saved，下一次重试。
func (s *Store) flushSeriesSQLite(tasks []shardTask) (saveTiming, error) {
	var tm saveTiming
	if len(tasks) == 0 {
		return tm, nil
	}
	start := time.Now()
	var firstErr error
	for _, t := range tasks {
		if len(t.pts) == 0 {
			s.markSeriesSaved(t.id, t.seq)
			continue
		}
		lastTS := t.pts[len(t.pts)-1].TS
		delta := deltaSince(t.pts, t.applied)
		if len(delta) > 0 {
			if err := s.sqlite.UpsertSeries(t.id, delta); err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			// 粗略估算写入量（每行 ≈ 48 字节 JSON + 索引开销），仅用于观测。
			tm.SeriesBytes += int64(len(delta)) * 48
			tm.SeriesFiles++
		}
		s.mu.Lock()
		s.seriesApplied[t.id] = lastTS
		s.seriesHasBase[t.id] = true
		s.seriesLogRows[t.id] = 0
		if s.seriesSaved[t.id] < t.seq {
			s.seriesSaved[t.id] = t.seq
		}
		s.mu.Unlock()
	}
	tm.Series = time.Since(start)
	return tm, firstErr
}

func (s *Store) markSeriesSaved(id string, seq uint64) {
	s.mu.Lock()
	if s.seriesSaved[id] < seq {
		s.seriesSaved[id] = seq
	}
	s.mu.Unlock()
}

// loadSeriesFromSQLite 从 series_points 恢复每个节点的原始序列。
// 与文件分片一致的孤儿规则：节点已不存在的序列点跳过（Save 时清理）。
func (s *Store) loadSeriesFromSQLite() error {
	ptsMap, err := s.sqlite.LoadSeriesPoints()
	if err != nil {
		return fmt.Errorf("读取 SQLite 序列点: %w", err)
	}
	skipped := 0
	loaded := 0
	for id, pts := range ptsMap {
		if len(pts) == 0 {
			continue
		}
		if _, ok := s.nodes[id]; !ok {
			skipped++
			continue
		}
		sort.Slice(pts, func(i, j int) bool { return pts[i].TS < pts[j].TS })
		r := NewRing(RingSize)
		for _, p := range pts {
			r.Add(p)
		}
		s.mu.Lock()
		s.series[id] = r
		s.seriesSeq[id] = 1
		s.seriesSaved[id] = 1
		s.seriesHasBase[id] = true
		s.seriesLogRows[id] = 0
		s.seriesApplied[id] = pts[len(pts)-1].TS
		s.mu.Unlock()
		loaded++
	}
	if skipped > 0 {
		log.Printf("SQLite 序列点：加载 %d 个节点，跳过 %d 个孤儿节点", loaded, skipped)
	}
	return nil
}

// pruneSeriesSQLite 清理已删除节点在 SQLite 中的序列点。
func (s *Store) pruneSeriesSQLite() int {
	live := make(map[string]bool)
	s.mu.RLock()
	for id := range s.nodes {
		live[id] = true
	}
	s.mu.RUnlock()
	n, err := s.sqlite.PruneSeries(live)
	if err != nil {
		log.Printf("清理 SQLite 孤儿序列点失败: %v", err)
		return 0
	}
	return n
}
