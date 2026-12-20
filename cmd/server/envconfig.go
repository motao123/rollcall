package main

import (
	"log"
	"os"
	"strconv"
	"strings"
	"time"
)

// 环境变量映射：容器与编排平台（Compose / Kubernetes / systemd EnvironmentFile）
// 通过环境注入配置，比把几十个参数塞进 command: 列表更易维护，也能被 secrets
// 机制管理。
//
// 约定：
//   - 这里只提供 flag 的**默认值**。显式命令行参数永远优先（Go flag 包语义），
//     因此已有的 systemd 单元、compose 模板与脚本无需改动。
//   - 未设置或仅空白时回退到 def。
//   - 值非法时在解析 flag 之前直接 Fatal：配置错误不应变成「悄悄用默认值跑起来」。
//   - 密码类变量（ROLLCALL_ADMIN_* / ROLLCALL_BACKUP_PASSWORD）由既有逻辑读取，
//     不经过这里，也不做 TrimSpace 以外的加工。

func envStr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func envBool(key string, def bool) bool {
	v := envStr(key, "")
	if v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		log.Fatalf("环境变量 %s 不是合法布尔值（可用 1/0/true/false）: %q", key, v)
	}
	return b
}

func envInt(key string, def int) int {
	v := envStr(key, "")
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		log.Fatalf("环境变量 %s 不是合法整数: %q", key, v)
	}
	return n
}

func envDuration(key string, def time.Duration) time.Duration {
	v := envStr(key, "")
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		log.Fatalf("环境变量 %s 不是合法时长（如 24h、60s）: %q", key, v)
	}
	return d
}
