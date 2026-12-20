package main

import (
	"testing"
	"time"
)

func TestEnvStr(t *testing.T) {
	t.Setenv("ROLLCALL_TEST_STR", "")
	if got := envStr("ROLLCALL_TEST_STR", "def"); got != "def" {
		t.Fatalf("空值应回退默认: got %q", got)
	}
	t.Setenv("ROLLCALL_TEST_STR", "  spaced  ")
	if got := envStr("ROLLCALL_TEST_STR", "def"); got != "spaced" {
		t.Fatalf("应去首尾空白: got %q", got)
	}
	t.Setenv("ROLLCALL_TEST_STR", "   ")
	if got := envStr("ROLLCALL_TEST_STR", "def"); got != "def" {
		t.Fatalf("纯空白应回退默认: got %q", got)
	}
}

func TestEnvBool(t *testing.T) {
	t.Setenv("ROLLCALL_TEST_BOOL", "")
	if got := envBool("ROLLCALL_TEST_BOOL", true); !got {
		t.Fatal("未设置应返回默认 true")
	}
	for _, s := range []string{"1", "true", "TRUE", "True"} {
		t.Setenv("ROLLCALL_TEST_BOOL", s)
		if got := envBool("ROLLCALL_TEST_BOOL", false); !got {
			t.Fatalf("%q 应解析为 true", s)
		}
	}
	for _, s := range []string{"0", "false", "FALSE"} {
		t.Setenv("ROLLCALL_TEST_BOOL", s)
		if got := envBool("ROLLCALL_TEST_BOOL", true); got {
			t.Fatalf("%q 应解析为 false", s)
		}
	}
}

func TestEnvInt(t *testing.T) {
	t.Setenv("ROLLCALL_TEST_INT", "")
	if got := envInt("ROLLCALL_TEST_INT", 14); got != 14 {
		t.Fatalf("未设置应回退默认: got %d", got)
	}
	t.Setenv("ROLLCALL_TEST_INT", "7")
	if got := envInt("ROLLCALL_TEST_INT", 14); got != 7 {
		t.Fatalf("got %d, want 7", got)
	}
}

func TestEnvDuration(t *testing.T) {
	t.Setenv("ROLLCALL_TEST_DUR", "")
	if got := envDuration("ROLLCALL_TEST_DUR", 24*time.Hour); got != 24*time.Hour {
		t.Fatalf("未设置应回退默认: got %s", got)
	}
	t.Setenv("ROLLCALL_TEST_DUR", "90s")
	if got := envDuration("ROLLCALL_TEST_DUR", 24*time.Hour); got != 90*time.Second {
		t.Fatalf("got %s, want 90s", got)
	}
}
