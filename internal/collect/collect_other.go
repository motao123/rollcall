//go:build !linux && !windows && !darwin && !freebsd

// 未实现真实采集的平台（plan9/js 等）的占位实现：仅用于编译校验与联调。
// Linux 见 collect_linux.go，Windows 见 collect_windows.go，macOS / FreeBSD 见 collect_bsd.go。
// Linux 真实采集见 collect_linux.go，Windows 核心指标见 collect_windows.go。
package collect

import (
	"os"
	"runtime"
	"sync"

	"github.com/motao123/rollcall/internal/model"
)

type Collector struct {
	hostOnce sync.Once
	host     model.HostInfo
}

func New() *Collector { return &Collector{} }

// DetectCaps 在非 Linux 平台没有可选采集能力（与 Supported() 一致：
// 这里根本不采集真实指标，也就谈不上"支持温度"）。
func DetectCaps() []string { return nil }

// Supported 表示当前平台是否有真实采集实现。
// Agent 在非 Linux 上据此拒绝上报全零指标，而不是把它们当成真实数据。
func Supported() bool { return false }

func (c *Collector) Host() model.HostInfo {
	c.hostOnce.Do(func() {
		// 查不到主机名时用 unknown，不要编造一个看起来像真名的 dev-host。
		hostname := "unknown"
		if hn, err := os.Hostname(); err == nil && hn != "" {
			hostname = hn
		}
		c.host = model.HostInfo{
			Hostname: hostname,
			OS:       runtime.GOOS + " (demo)",
			Arch:     runtime.GOARCH,
			Cores:    runtime.NumCPU(),
		}
	})
	return c.host
}

// Collect 在非 Linux 平台返回零值，仅用于本地调试 UI。
// agent 启动时已明确警告该平台不会采集真实指标。
func (c *Collector) Collect() model.Metrics {
	return model.Metrics{TS: timeNow()}
}
