package selfupdate

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"time"
)

const (
	// MaxStartupAttempts 是新版本允许的启动次数；达到后自动回滚 .prev。
	MaxStartupAttempts = 3
	// FailedVersionBackoff 是回滚后不再自动尝试同一版本的时间窗口。
	FailedVersionBackoff = 7 * 24 * time.Hour
)

// updateState 记录一次待验证的更新。
// RolledBack=true 表示该版本启动失败已回滚，仅用于阻止同一版本反复安装。
type updateState struct {
	Version     string `json:"version"`
	Attempts    int    `json:"attempts"`
	InstalledAt int64  `json:"installedAt,omitempty"`
	RolledBack  bool   `json:"rolledBack,omitempty"`
	FailedAt    int64  `json:"failedAt,omitempty"`
}

func StatePath(exe string) string  { return exe + ".update-pending" }
func BackupPath(exe string) string { return exe + ".prev" }

// NewPath 是 Windows 上「已下载、待替换」的新版本暂存路径。
//
// Linux 可以直接 rename 覆盖正在运行的可执行文件（旧 inode 由进程继续持有），
// Windows 不能覆盖运行中的 exe：Apply 先把新包放到 .new，等旧进程退出后
// 由更新 helper 用 rename 原子换入。.new 与 exe 同目录，保证同卷 rename。
func NewPath(exe string) string { return exe + ".new" }

// stateMu 串行化启动标记的读-改-写。
//
// Apply 在更新 goroutine 里写标记，上报循环同时会调用 MarkStable；
// 没有锁时「读标记 → 比版本 → 删除」中间可能插入一次 Apply 的新标记写入，
// 结果被 MarkStable 删掉，崩溃循环的新版本永远等不到回滚。
var stateMu sync.Mutex

// errCorruptState 标记状态文件内容损坏；只有这种情况可以安全丢弃标记，
// 临时 I/O 错误必须保留，否则回滚计数会被清零。
var errCorruptState = errors.New("更新状态文件损坏")

func readState(exe string) (*updateState, error) {
	b, err := os.ReadFile(StatePath(exe))
	if err != nil {
		return nil, err
	}
	var st updateState
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, fmt.Errorf("%w: %v", errCorruptState, err)
	}
	return &st, nil
}

func writeState(exe string, st *updateState) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	dir := filepath.Dir(exe)
	tmp, err := os.CreateTemp(dir, ".rollcall-agent-state-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(name)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, StatePath(exe)); err != nil {
		_ = os.Remove(name)
		return err
	}
	syncDir(dir)
	return nil
}

// HandleStartup 在 main 的最开始调用：
//   - 新版本连续启动 MaxStartupAttempts 次仍未进入稳定状态时，用 .prev 回滚
//   - 返回 true 表示可执行文件已被替换，调用方应立即 re-exec
//
// 标记损坏或版本不匹配时直接清理，不阻塞 Agent 启动。
func HandleStartup(exe, currentVersion string) (bool, error) {
	stateMu.Lock()
	defer stateMu.Unlock()
	st, err := readState(exe)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if errors.Is(err, errCorruptState) {
		_ = os.Remove(StatePath(exe))
		return false, nil
	}
	if err != nil {
		// 临时 I/O 错误：保留标记，下次启动继续计数/回滚。
		return false, fmt.Errorf("读取更新标记失败: %w", err)
	}
	if st.RolledBack {
		return false, nil
	}
	if !SameVersion(st.Version, currentVersion) {
		_ = os.Remove(StatePath(exe))
		return false, nil
	}
	st.Attempts++
	if st.Attempts < MaxStartupAttempts {
		return false, writeState(exe, st)
	}
	if err := restoreBackup(exe); err != nil {
		if errors.Is(err, errNoBackup) {
			// 确实没有可用备份：清掉标记，避免每次启动都重复失败。
			_ = os.Remove(StatePath(exe))
			return false, fmt.Errorf("更新回滚失败: %w", err)
		}
		// 暂时性失败（磁盘满、目标被占用、权限抖动）：
		// 坏的新版本仍在盘上，清掉标记等于放弃唯一的恢复机会 ——
		// 下次启动会继续尝试回滚。
		return false, fmt.Errorf("更新回滚失败（下次启动重试）: %w", err)
	}
	st.Attempts = 0
	st.RolledBack = true
	st.FailedAt = time.Now().Unix()
	return true, writeState(exe, st)
}

// MarkStable 在首次成功上报后调用，删除待验证标记。
// 回滚后写入的标记会保留，用于 FailedVersionBackoff。
//
// 必须比对标记里的版本：上报是独立 goroutine，可能恰好在
// Apply 写好新版本的标记之后、reexec 替换进程之前完成一次上报。
// 此时旧进程若无条件删标记，删掉的是**新版本**的启动计数 ——
// 下次启动看不到 pending，HandleStartup 直接返回，
// 一个启动即崩溃的版本会被 systemd 无限重启而永不回滚。
func MarkStable(exe, currentVersion string) error {
	stateMu.Lock()
	defer stateMu.Unlock()
	st, err := readState(exe)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if errors.Is(err, errCorruptState) {
		_ = os.Remove(StatePath(exe))
		return nil
	}
	if err != nil {
		return fmt.Errorf("读取更新标记失败: %w", err)
	}
	if st.RolledBack {
		return nil
	}
	if !SameVersion(st.Version, currentVersion) {
		// 标记属于另一个版本（正在安装/正在回滚），不动它。
		return nil
	}
	return os.Remove(StatePath(exe))
}

// BlockedVersion 返回回滚后仍在冷却期内的版本。
func BlockedVersion(exe string) (string, bool) {
	stateMu.Lock()
	defer stateMu.Unlock()
	st, err := readState(exe)
	if err != nil || !st.RolledBack || st.FailedAt == 0 {
		return "", false
	}
	if time.Since(time.Unix(st.FailedAt, 0)) >= FailedVersionBackoff {
		return "", false
	}
	return st.Version, true
}

// Apply 备份当前可执行文件、写入启动标记并把新版本就位。
//   - Linux/macOS/FreeBSD：原子替换 exe（旧 inode 由当前进程继续持有）。
//   - Windows：当前进程正占用 exe，无法覆盖；只把新包暂存为 <exe>.new，
//     真正的替换由 ApplyAndRestart 启动的内部 helper 在旧进程退出后完成。
//
// downloaded 必须与 exe 同目录（Download 已保证）。
func Apply(exe, downloaded, newVersion string) error {
	stateMu.Lock()
	defer stateMu.Unlock()
	if _, ok := parseVersion(newVersion); !ok {
		return fmt.Errorf("更新版本号无效: %q", newVersion)
	}
	newVersion = canonicalVersion(newVersion)
	dir := filepath.Dir(exe)
	if filepath.Dir(downloaded) != dir {
		return errors.New("更新包必须与可执行文件位于同一目录")
	}
	fi, err := os.Stat(exe)
	if err != nil {
		return fmt.Errorf("当前可执行文件不可用: %w", err)
	}
	if !fi.Mode().IsRegular() {
		// err 为 nil 时 %w 会渲染成 %!w(<nil>)，掩盖真实原因。
		return fmt.Errorf("当前可执行文件不是普通文件: %s", exe)
	}
	nf, err := os.Stat(downloaded)
	if err != nil {
		return fmt.Errorf("更新包不可用: %w", err)
	}
	if !nf.Mode().IsRegular() {
		return fmt.Errorf("更新包不是普通文件: %s", downloaded)
	}
	if err := checkExecutable(downloaded); err != nil {
		return err
	}
	perm := fi.Mode().Perm()
	if perm&0o111 == 0 {
		perm |= 0o700
	}

	// 先做一份独立备份；后续 rename 覆盖 exe 时不会出现空窗。
	bakTmp, err := copyToTemp(exe, dir, perm)
	if err != nil {
		return fmt.Errorf("备份当前版本失败: %w", err)
	}
	if err := os.Rename(bakTmp, BackupPath(exe)); err != nil {
		_ = os.Remove(bakTmp)
		return fmt.Errorf("写入备份失败: %w", err)
	}

	// 标记必须在替换前落盘，否则崩溃后无法统计启动次数。
	if err := writeState(exe, &updateState{
		Version: newVersion, InstalledAt: time.Now().Unix(),
	}); err != nil {
		return fmt.Errorf("写入更新标记失败: %w", err)
	}
	if err := installNewVersion(exe, downloaded, perm); err != nil {
		// 启动标记已落盘但替换未完成：不清掉的话，下次启动会被判定为
		// 「新版本启动未稳定」，触发一次没有意义的回滚。
		_ = os.Remove(StatePath(exe))
		return err
	}
	return nil
}

// ApplyAndRestart 在 Apply 的基础上准备「切换进程」：
//   - Linux：Apply 已原子替换 exe，调用方随后 reexec（本函数不做额外动作）。
//   - Windows：Apply 只把新包暂存为 .new；本函数校验重启参数、复制出内部
//     helper 进程并让它等待当前进程退出。helper 负责替换 exe 并以 restartArgs
//     重启新版本。当前进程必须随后退出（cmd/agent 的 reexec 会识别并退出）。
//
// restartArgs 是完整 argv（元素 0 为程序名，通常是 os.Args）。
func ApplyAndRestart(exe, downloaded, newVersion string, restartArgs []string) error {
	if err := checkRestartArgsForPlatform(restartArgs); err != nil {
		return err
	}
	if err := Apply(exe, downloaded, newVersion); err != nil {
		return err
	}
	return prepareRestart(exe, restartArgs)
}

// checkExecutable 按目标平台选择预检：Windows 校验 PE，其它平台校验 ELF。
// 两者都只解析文件头，不加载/执行更新包。
func checkExecutable(path string) error {
	if runtime.GOOS == "windows" {
		return checkPE(path)
	}
	return checkELF(path)
}

// ManualRollback 把 .prev 恢复为当前可执行文件，并记录失败版本冷却。
func ManualRollback(exe, failedVersion string) error {
	stateMu.Lock()
	defer stateMu.Unlock()
	if err := restoreBackup(exe); err != nil {
		return err
	}
	return writeState(exe, &updateState{
		Version: canonicalVersion(failedVersion), RolledBack: true, FailedAt: time.Now().Unix(),
	})
}

// errNoBackup 表示 .prev 确实不可用（区别于复制/替换过程中的暂时性失败）。
var errNoBackup = errors.New("没有可用的上一版本备份（.prev）")

func restoreBackup(exe string) error {
	bak := BackupPath(exe)
	fi, err := os.Stat(bak)
	if errors.Is(err, os.ErrNotExist) {
		return errNoBackup
	}
	if err != nil {
		// 权限/IO 抖动不是「没有备份」：按暂时性失败上报，
		// 让 HandleStartup 保留启动标记并在下次启动重试。
		return fmt.Errorf("检查备份失败: %w", err)
	}
	if !fi.Mode().IsRegular() {
		return errNoBackup
	}
	perm := fi.Mode().Perm()
	if perm&0o111 == 0 {
		perm |= 0o700
	}
	tmp, err := copyToTemp(bak, filepath.Dir(exe), perm)
	if err != nil {
		return fmt.Errorf("复制备份失败: %w", err)
	}
	if err := replaceRunningExecutable(exe, tmp); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("恢复备份失败: %w", err)
	}
	syncDir(filepath.Dir(exe))
	return nil
}

func copyToTemp(src, dir string, mode os.FileMode) (string, error) {
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(dir, ".rollcall-agent-copy-*")
	if err != nil {
		return "", err
	}
	name := tmp.Name()
	fail := func(err error) (string, error) {
		_ = tmp.Close()
		_ = os.Remove(name)
		return "", err
	}
	if _, err := io.Copy(tmp, in); err != nil {
		return fail(err)
	}
	// chmod 改的是元数据，必须在 fsync 之前完成，否则崩溃后可能以
	// CreateTemp 的 0600（无执行位）落盘，内核直接拒绝 exec。
	if err := tmp.Chmod(mode); err != nil {
		return fail(err)
	}
	if err := tmp.Sync(); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	return name, nil
}

// checkELF 在替换前拒绝明显错误架构/格式的更新包。
// 否则一次错误签名会让 systemd 反复 exec 失败，而新二进制根本没机会计数回滚。
func checkELF(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("读取更新包失败: %w", err)
	}
	defer f.Close()
	var hdr [24]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		return errors.New("更新包过小，不是有效的 ELF")
	}
	if hdr[0] != 0x7f || hdr[1] != 'E' || hdr[2] != 'L' || hdr[3] != 'F' {
		return errors.New("更新包不是 ELF 可执行文件")
	}
	// EI_CLASS 必须与当前进程字长一致：32 位包在 64 位机上 exec 直接失败，
	// 而失败发生在 HandleStartup 之前，既不计启动次数也无法回滚。
	wantClass := byte(2) // ELFCLASS64
	if strconv.IntSize == 32 {
		wantClass = 1 // ELFCLASS32
	}
	if hdr[4] != wantClass {
		return fmt.Errorf("更新包字长不匹配：ELF class %d，当前 %d 位", hdr[4], strconv.IntSize)
	}
	if hdr[5] != 1 { // EI_DATA=little endian
		return errors.New("更新包不是小端 ELF")
	}
	if hdr[6] != 1 { // EI_VERSION
		return errors.New("更新包 ELF 版本无效")
	}
	// e_type 必须可执行：ET_EXEC(2) 或 ET_DYN(3, PIE，现代 Go 默认)。
	// ET_REL(1) 目标文件、ET_CORE(4) 内核转储装上去只会 exec 失败。
	if etype := binary.LittleEndian.Uint16(hdr[16:18]); etype != 2 && etype != 3 {
		return fmt.Errorf("更新包不是可执行 ELF（e_type=%d）", etype)
	}
	// e_version 在偏移 20（"e_ident 之后紧跟 e_type/e_machine/e_version"）。
	if ver := binary.LittleEndian.Uint32(hdr[20:24]); ver != 1 {
		return fmt.Errorf("更新包 e_version=%d，只支持 1", ver)
	}
	machine := binary.LittleEndian.Uint16(hdr[18:20])
	want, ok := map[string]uint16{
		"amd64": 62, "arm64": 183, "386": 3, "arm": 40,
	}[runtime.GOARCH]
	if !ok {
		// 未映射的架构无法校验，必须 fail closed：
		// 放行一个错误架构的包，结果是 exec 失败且永不回滚。
		return fmt.Errorf("不支持的架构 %s，无法校验更新包", runtime.GOARCH)
	}
	if machine != want {
		return fmt.Errorf("更新包架构不匹配：ELF machine %d，当前 %s", machine, runtime.GOARCH)
	}
	return nil
}

func syncDir(dir string) {
	d, err := os.Open(dir)
	if err != nil {
		return
	}
	_ = d.Sync()
	_ = d.Close()
}

// syncFileMode 在 chmod 之后重新 fsync，让权限变更随文件内容一起持久化。
// 只 syncDir 只能保证目录项落盘，元数据可能仍是旧模式。
func syncFileMode(path string) error {
	// 用读写句柄打开：Windows 的 FlushFileBuffers 需要写权限，
	// 只读句柄会直接 Access denied。
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		f, err = os.Open(path)
		if err != nil {
			return fmt.Errorf("打开新版本以同步权限失败: %w", err)
		}
	}
	defer f.Close()
	if err := f.Sync(); err != nil {
		if runtime.GOOS == "windows" {
			// Windows 的可执行权限来自 ACL 而不是 mode bits，
			// 不存在「权限位没落盘」这类问题，失败不应阻断更新。
			return nil
		}
		return fmt.Errorf("同步新版本权限失败: %w", err)
	}
	return nil
}
