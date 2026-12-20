//go:build linux

package collect

import "time"

// nowNS 返回纳秒时间戳，供容器 CPU% 差分使用（秒级精度不足以区分 10s 级采样）。
func nowNS() int64 { return time.Now().UnixNano() }
