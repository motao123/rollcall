//go:build windows

package main

// Windows 自更新/回滚的真实二进制端到端验证（默认跳过）。
//
// 这些测试只在显式设置 ROLLCALL_UPDATE_E2E=1 时运行：
//   - 在临时目录用 go build 构建真实 Agent（v1.0.0 / v1.1.0 / v2.0.0）
//   - 用本地回环 HTTP 服务提供 Ed25519 签名清单与更新包
//   - 全程只操作临时目录里的 Agent 副本，不注册计划任务、不触碰系统安装
//
// 运行：$env:ROLLCALL_UPDATE_E2E='1'; go test ./cmd/agent -run TestWindowsUpdate -v
// （会构建 2–3 次 Windows Agent，约 30–60 秒。）

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/motao123/rollcall/internal/selfupdate"
)

const updateE2EEnv = "ROLLCALL_UPDATE_E2E"

func requireUpdateE2E(t *testing.T) {
	t.Helper()
	if os.Getenv(updateE2EEnv) != "1" {
		t.Skip("设置 ROLLCALL_UPDATE_E2E=1 才运行真实 Windows 自更新端到端验证")
	}
}

// buildAgentAt 在临时目录构建指定版本的 Windows Agent，返回二进制字节。
func buildAgentAt(t *testing.T, version string) []byte {
	t.Helper()
	dir := t.TempDir()
	out := filepath.Join(dir, "rollcall-agent.exe")
	cmd := exec.Command("go", "build", "-trimpath", "-buildvcs=false",
		"-ldflags", "-X github.com/motao123/rollcall/internal/version.Version="+version,
		"-o", out, ".")
	cmd.Env = append(os.Environ(), "GOOS=windows", "GOARCH=amd64", "CGO_ENABLED=0")
	if msg, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("构建 Agent %s 失败: %v\n%s", version, err, msg)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func waitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(150 * time.Millisecond)
	}
	t.Fatalf("等待超时（%s）: %s", timeout, what)
}

func runAgentCmd(t *testing.T, exe string, dir string, timeout time.Duration, args ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// TestWindowsUpdateEndToEnd 验证完整签名自更新链路：
// v1.0.0 旧进程 -update-now → 验签/下载/SHA-256/PE 校验 → Apply 暂存 .new、
// 备份 .prev、写启动标记 → 内部 helper 等旧进程退出 → 替换 exe → 启动 v1.1.0
// → 新进程启动计数 1 并再次检查清单（无更新）后退出。
func TestWindowsUpdateEndToEnd(t *testing.T) {
	requireUpdateE2E(t)
	oldBytes := buildAgentAt(t, "v1.0.0")
	newBytes := buildAgentAt(t, "v1.1.0")

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(newBytes)
	shaHex := hex.EncodeToString(sum[:])

	var manifestBytes []byte
	var assetServed = newBytes
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	defer srv.Close()
	mux.HandleFunc("/manifest.json", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(manifestBytes) })
	mux.HandleFunc("/asset/rollcall-agent.exe", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(assetServed) })

	manifest := selfupdate.Manifest{
		Version:     "1.1.0",
		PublishedAt: time.Now().Unix(),
		Assets: map[string]selfupdate.Asset{
			"windows-amd64": {
				URL:    srv.URL + "/asset/rollcall-agent.exe",
				SHA256: shaHex,
				Size:   int64(len(newBytes)),
			},
		},
	}
	manifestBytes, err = selfupdate.SignManifest(&manifest, priv)
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	exe := filepath.Join(dir, "rollcall-agent.exe")
	if err := os.WriteFile(exe, oldBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "agent.json")
	logPath := filepath.Join(dir, "agent.log")
	token := "E2E-SECRET-TOKEN-DO-NOT-LOG"
	cfg := fmt.Sprintf(`{
  "server": "http://127.0.0.1:1",
  "nodeId": "n_e2e000000001",
  "token": %q,
  "interval": 30,
  "update": {
    "enabled": true,
    "manifestUrl": %q,
    "publicKey": %q,
    "checkIntervalHours": 6
  }
}`, token, srv.URL+"/manifest.json", base64.StdEncoding.EncodeToString(pub))
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}

	out, err := runAgentCmd(t, exe, dir, 90*time.Second, "-update-now", "-config", cfgPath, "-log-file", logPath)
	if err != nil {
		logTail, _ := os.ReadFile(logPath)
		t.Fatalf("旧版本 -update-now 失败: %v\nstdout/stderr:\n%s\n日志:\n%s", err, out, logTail)
	}

	// helper 在旧进程退出后完成替换并启动新版本。
	waitFor(t, 20*time.Second, "目标 exe 被替换为 v1.1.0", func() bool {
		b, err := os.ReadFile(exe)
		return err == nil && bytes.Equal(b, newBytes)
	})
	if b, err := os.ReadFile(selfupdate.BackupPath(exe)); err != nil || !bytes.Equal(b, oldBytes) {
		t.Fatalf(".prev 应为 v1.0.0 旧版本: err=%v len=%d", err, len(b))
	}
	if _, err := os.Stat(selfupdate.NewPath(exe)); !os.IsNotExist(err) {
		t.Fatalf(".new 应已被 helper 消费: %v", err)
	}

	// 新版本（由 helper 以原参数 -update-now 启动）会完成 HandleStartup 计数、
	// 再查一次清单（已是最新）后退出。
	waitFor(t, 30*time.Second, "新版本启动并完成一次更新检查", func() bool {
		b, err := os.ReadFile(logPath)
		return err == nil && strings.Contains(string(b), "未安装更新")
	})
	logData, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	logText := string(logData)
	for _, want := range []string{
		"已下载并校验 Agent 1.1.0",
		"[update-helper]",
		"已替换并启动新版本",
		"未安装更新",
	} {
		if !strings.Contains(logText, want) {
			t.Errorf("日志缺少 %q:\n%s", want, logText)
		}
	}
	if strings.Contains(logText, token) {
		t.Fatal("日志泄露了节点令牌")
	}
	// 新版本启动计数应为 1（-update-now 不触发 MarkStable，标记保留供下次启动继续计数）。
	stateRaw, err := os.ReadFile(selfupdate.StatePath(exe))
	if err != nil {
		t.Fatalf("启动标记应保留: %v", err)
	}
	var st struct {
		Version  string `json:"version"`
		Attempts int    `json:"attempts"`
	}
	if err := json.Unmarshal(stateRaw, &st); err != nil {
		t.Fatalf("启动标记损坏: %v", err)
	}
	if st.Version != "1.1.0" || st.Attempts != 1 {
		t.Fatalf("启动标记不符: %+v", st)
	}

	// 再次运行新版本 -update-now：清单里仍是 1.1.0，不应再触发更新/重启。
	out, err = runAgentCmd(t, exe, dir, 60*time.Second, "-update-now", "-config", cfgPath, "-log-file", logPath)
	if err != nil {
		t.Fatalf("新版本二次 -update-now 失败: %v\n%s", err, out)
	}
	if _, err := os.Stat(selfupdate.NewPath(exe)); !os.IsNotExist(err) {
		t.Fatal("无更新时不应产生 .new")
	}
}

// TestWindowsRollbackEndToEnd 验证 Windows 启动计数回滚：
// 模拟 v2.0.0 新版本已启动两次仍未稳定（标记 attempts=2），第三次启动时
// HandleStartup 把运行中的 v2.0.0 改名移开、用 .prev（v1.0.0）恢复 exe、
// 记录回滚冷却并 reexec 旧版本；旧版本启动后不再回滚，冷却信息保留。
func TestWindowsRollbackEndToEnd(t *testing.T) {
	requireUpdateE2E(t)
	oldBytes := buildAgentAt(t, "v1.0.0")
	badBytes := buildAgentAt(t, "v2.0.0")

	dir := t.TempDir()
	exe := filepath.Join(dir, "rollcall-agent.exe")
	if err := os.WriteFile(exe, badBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(selfupdate.BackupPath(exe), oldBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	state := map[string]any{"version": "2.0.0", "attempts": 2, "installedAt": time.Now().Unix()}
	stateRaw, _ := json.Marshal(state)
	if err := os.WriteFile(selfupdate.StatePath(exe), stateRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	// 配置不存在：回滚后的旧版本会在读取配置阶段退出（不联网、不常驻）。
	logPath := filepath.Join(dir, "agent.log")
	out, err := runAgentCmd(t, exe, dir, 60*time.Second, "-config", filepath.Join(dir, "missing.json"), "-log-file", logPath)
	if err != nil {
		t.Fatalf("回滚进程应以 0 退出（reexec 旧版本后退出）: %v\n输出:\n%s", err, out)
	}

	waitFor(t, 15*time.Second, "exe 恢复为 v1.0.0", func() bool {
		b, err := os.ReadFile(exe)
		return err == nil && bytes.Equal(b, oldBytes)
	})
	// 旧版本子进程可能会稍后才把 RolledBack 写入状态。
	waitFor(t, 15*time.Second, "状态记录回滚冷却", func() bool {
		raw, err := os.ReadFile(selfupdate.StatePath(exe))
		if err != nil {
			return false
		}
		var st struct {
			Version    string `json:"version"`
			RolledBack bool   `json:"rolledBack"`
			FailedAt   int64  `json:"failedAt"`
		}
		if json.Unmarshal(raw, &st) != nil {
			return false
		}
		return st.RolledBack && st.FailedAt > 0 && st.Version == "2.0.0"
	})
	if v, ok := selfupdate.BlockedVersion(exe); !ok || v != "2.0.0" {
		t.Fatalf("回滚版本应进入冷却: got=%q ok=%v", v, ok)
	}
	if b, err := os.ReadFile(selfupdate.BackupPath(exe)); err != nil || !bytes.Equal(b, oldBytes) {
		t.Fatal(".prev 应保留旧版本")
	}
	// 旧版本启动后不得把冷却标记删掉（否则会反复安装同一个坏版本）。
	time.Sleep(1500 * time.Millisecond)
	if v, ok := selfupdate.BlockedVersion(exe); !ok || v != "2.0.0" {
		t.Fatalf("旧版本启动后冷却信息丢失: got=%q ok=%v", v, ok)
	}
	logData, _ := os.ReadFile(logPath)
	if !strings.Contains(string(logData), "已回滚到上一版本") {
		t.Errorf("日志应记录回滚:\n%s", logData)
	}
	_ = out
}

// TestWindowsHelperCrashLoopRollbackEndToEnd 验证 helper 的启动看护让崩溃循环
// 真正触发回滚：
//   - 目标 exe = v1.0.0，.new = v2.0.0，.prev = v1.0.0，启动标记 attempts=0
//   - helper 换入 v2.0.0 并以一份非法配置（interval=999）启动它：v2.0.0 在
//     HandleStartup 计数后因 loadConfig 失败退出 1
//   - helper 在启动窗口内重启新版本；第 3 次启动时 HandleStartup 达到上限，
//     把 v2.0.0 移开、恢复 .prev 并 reexec v1.0.0；helper 看到进程退出 0 后退出
//   - 最终 exe 为 v1.0.0、状态记录 2.0.0 已回滚并进入冷却、重启次数有界（2 次）
func TestWindowsHelperCrashLoopRollbackEndToEnd(t *testing.T) {
	requireUpdateE2E(t)
	oldBytes := buildAgentAt(t, "v1.0.0")
	badBytes := buildAgentAt(t, "v2.0.0")

	dir := t.TempDir()
	exe := filepath.Join(dir, "rollcall-agent.exe")
	if err := os.WriteFile(exe, oldBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(selfupdate.NewPath(exe), badBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(selfupdate.BackupPath(exe), oldBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	stateRaw, _ := json.Marshal(map[string]any{"version": "2.0.0", "attempts": 0, "installedAt": time.Now().Unix()})
	if err := os.WriteFile(selfupdate.StatePath(exe), stateRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	badCfgPath := filepath.Join(dir, "agent.json")
	// interval=999 超出 Agent 允许的 1–60 秒：v2.0.0 会在 HandleStartup 之后退出 1。
	if err := os.WriteFile(badCfgPath, []byte(`{"server":"http://127.0.0.1:1","nodeId":"n_crash","token":"tok","interval":999}`), 0o600); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "agent.log")

	// 取一个已退出进程的 PID 作为「父进程」。
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	shortLived, err := os.StartProcess(self, []string{self, "-test.run=^$"}, &os.ProcAttr{Files: []*os.File{nil, nil, nil}})
	if err != nil {
		t.Fatal(err)
	}
	deadPID := shortLived.Pid
	if _, err := shortLived.Wait(); err != nil {
		t.Fatal(err)
	}

	// helper 是「当前运行版本」的副本，文件名编码目标 exe 与父 PID。
	helperExe := strings.TrimSuffix(exe, ".exe") + ".update-helper-" + strconv.Itoa(deadPID) + ".exe"
	if err := os.WriteFile(helperExe, badBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, helperExe, "-selfupdate-helper", strconv.Itoa(deadPID), "--", "-config", badCfgPath, "-log-file", logPath)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		logData, _ := os.ReadFile(logPath)
		t.Fatalf("helper 应以 0 退出（第 3 次启动已 reexec 回滚后的旧版本）: %v\nhelper 输出:\n%s\n日志:\n%s", err, out, logData)
	}
	waitFor(t, 15*time.Second, "exe 恢复为 v1.0.0", func() bool {
		b, err := os.ReadFile(exe)
		return err == nil && bytes.Equal(b, oldBytes)
	})
	waitFor(t, 15*time.Second, "状态记录回滚冷却", func() bool {
		v, ok := selfupdate.BlockedVersion(exe)
		return ok && v == "2.0.0"
	})
	if _, err := os.Stat(selfupdate.NewPath(exe)); !os.IsNotExist(err) {
		t.Fatalf(".new 应已被消费: %v", err)
	}
	logData, _ := os.ReadFile(logPath)
	logText := string(logData)
	for _, want := range []string{
		"[update-helper]",
		"第 1 次重启",
		"第 2 次重启",
		"已回滚到上一版本",
		"新版本进程正常退出（退出码 0）",
	} {
		if !strings.Contains(logText, want) {
			t.Errorf("日志缺少 %q:\n%s", want, logText)
		}
	}
	if strings.Contains(logText, "第 3 次重启") {
		t.Fatalf("崩溃循环应在新版本启动 %d 次后停止，不应继续重启:\n%s", selfupdate.MaxStartupAttempts, logText)
	}
}
