package web

import (
	"strings"
	"testing"
)

// appBundle 按 index.html 的加载顺序拼接管理台全部脚本（与管理台模块拆分保持同步）。
//
// 前端拆分为多个经典脚本后，只读 dist/app.js 的接线断言会漏掉其他文件里的
// 代码（后台入口、主题包设置等），必须按实际加载顺序拼起来再断言。
func appBundle(t *testing.T) string {
	t.Helper()
	names := []string{
		"dist/app-core.js",
		"dist/app-tables.js",
		"dist/app-ui.js",
		"dist/app-admin.js",
		"dist/app-views-overview.js",
		"dist/app-views-detail.js",
		"dist/app-views-services.js",
		"dist/app-views-alerts.js",
		"dist/app-views-assets.js",
		"dist/app-settings.js",
		"dist/app-statuspage.js",
		"dist/app-audit.js",
		"dist/app.js",
	}
	var b strings.Builder
	for _, n := range names {
		raw, err := assets.ReadFile(n)
		if err != nil {
			t.Fatalf("读取前端脚本 %s 失败: %v", n, err)
		}
		b.Write(raw)
		b.WriteByte('\n')
	}
	return b.String()
}
