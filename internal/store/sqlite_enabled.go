//go:build sqlite

package store

// SQLite 后端的实际驱动（仅 `go build -tags sqlite` 时编入）。
// 驱动：modernc.org/sqlite（纯 Go，无 CGO）；默认构建不编译本文件。

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"

	"github.com/motao123/rollcall/internal/model"
)

func init() { sqliteOpen = openSQLiteStore }

type sqliteBackend struct {
	db *sql.DB
}

const sqliteSchemaVersion = 1

func openSQLiteStore(dataDir, dsn string) (sqliteStore, error) {
	dsn = strings.TrimSpace(dsn)
	if dsn == "" {
		dsn = filepath.Join(dataDir, "rollcall.db")
	}
	if !strings.HasPrefix(dsn, "file:") && !strings.Contains(dsn, ":memory:") {
		if dir := filepath.Dir(dsn); dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o750); err != nil {
				return nil, fmt.Errorf("创建 SQLite 目录 %s: %w", dir, err)
			}
		}
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("打开 SQLite 数据库: %w", err)
	}
	// 单连接：写入由 saveMu 串行，读也走同一连接避免 SQLITE_BUSY 抖动。
	db.SetMaxOpenConns(1)
	for _, q := range []string{
		"PRAGMA busy_timeout = 5000",
		"PRAGMA journal_mode = WAL",
		"PRAGMA synchronous = NORMAL",
	} {
		if _, err := db.Exec(q); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("SQLite 初始化 %q: %w", q, err)
		}
	}
	for _, q := range []string{
		`CREATE TABLE IF NOT EXISTS kv (
			key TEXT PRIMARY KEY,
			value BLOB NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS series_points (
			node_id TEXT NOT NULL,
			ts INTEGER NOT NULL,
			data BLOB NOT NULL,
			PRIMARY KEY (node_id, ts)
		) WITHOUT ROWID`,
		fmt.Sprintf("PRAGMA user_version = %d", sqliteSchemaVersion),
	} {
		if _, err := db.Exec(q); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("SQLite 建表失败: %w", err)
		}
	}
	return &sqliteBackend{db: db}, nil
}

func (b *sqliteBackend) Close() error { return b.db.Close() }

func (b *sqliteBackend) HasState() (bool, error) {
	var one int
	err := b.db.QueryRow(`SELECT 1 FROM kv WHERE key = 'state'`).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (b *sqliteBackend) LoadState() ([]byte, bool, error) {
	return b.loadKV("state")
}

func (b *sqliteBackend) SaveState(raw []byte) error {
	return b.saveKV("state", raw)
}

func (b *sqliteBackend) LoadHistory() ([]byte, bool, error) {
	return b.loadKV("history")
}

func (b *sqliteBackend) SaveHistory(raw []byte) error {
	return b.saveKV("history", raw)
}

func (b *sqliteBackend) loadKV(key string) ([]byte, bool, error) {
	var v []byte
	err := b.db.QueryRow(`SELECT value FROM kv WHERE key = ?`, key).Scan(&v)
	if err == sql.ErrNoRows {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return v, true, nil
}

func (b *sqliteBackend) saveKV(key string, raw []byte) error {
	tx, err := b.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`INSERT INTO kv (key, value, updated_at) VALUES (?, ?, strftime('%s','now'))
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, key, raw); err != nil {
		return err
	}
	return tx.Commit()
}

func (b *sqliteBackend) LoadSeriesPoints() (map[string][]model.Metrics, error) {
	rows, err := b.db.Query(`SELECT node_id, data FROM series_points ORDER BY node_id, ts`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]model.Metrics{}
	for rows.Next() {
		var id string
		var data []byte
		if err := rows.Scan(&id, &data); err != nil {
			return nil, err
		}
		var p model.Metrics
		if err := json.Unmarshal(data, &p); err != nil {
			// 单行损坏只跳过该点，不影响其它历史。
			continue
		}
		out[id] = append(out[id], p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (b *sqliteBackend) UpsertSeries(nodeID string, pts []model.Metrics) error {
	if len(pts) == 0 {
		return nil
	}
	tx, err := b.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.Prepare(`INSERT INTO series_points (node_id, ts, data) VALUES (?, ?, ?)
		ON CONFLICT(node_id, ts) DO UPDATE SET data = excluded.data`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, p := range pts {
		raw, err := json.Marshal(p)
		if err != nil {
			return err
		}
		if _, err := stmt.Exec(nodeID, p.TS, raw); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (b *sqliteBackend) DeleteSeries(nodeID string) error {
	_, err := b.db.Exec(`DELETE FROM series_points WHERE node_id = ?`, nodeID)
	return err
}

func (b *sqliteBackend) PruneSeries(live map[string]bool) (int, error) {
	rows, err := b.db.Query(`SELECT DISTINCT node_id FROM series_points`)
	if err != nil {
		return 0, err
	}
	var dead []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		if !live[id] {
			dead = append(dead, id)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	if len(dead) == 0 {
		return 0, nil
	}
	tx, err := b.db.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	for _, id := range dead {
		if _, err := tx.Exec(`DELETE FROM series_points WHERE node_id = ?`, id); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(dead), nil
}
