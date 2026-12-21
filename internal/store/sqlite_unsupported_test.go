//go:build !sqlite

package store

import (
	"errors"
	"testing"
)

// TestNewSQLiteUnsupportedWithoutTag 确认默认构建不包含 SQLite 驱动，
// 且启用时报错清晰（保留零依赖默认路径）。
func TestNewSQLiteUnsupportedWithoutTag(t *testing.T) {
	if SQLiteSupported() {
		t.Fatal("默认构建（无 sqlite tag）不应包含 SQLite 后端")
	}
	if _, err := NewSQLite(t.TempDir(), "rollcall.db"); !errors.Is(err, ErrSQLiteUnsupported) {
		t.Fatalf("应返回 ErrSQLiteUnsupported，实际 %v", err)
	}
}
