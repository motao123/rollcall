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
		"dist/app-settings-health.js",
		"dist/app-settings-view.js",
		"dist/app-settings-bind.js",
		"dist/app-settings-agent.js",
		"dist/app-settings-panels.js",
		"dist/app-webhooks.js",
		"dist/app-team.js",
		"dist/app-my.js",
		"dist/app-i18n.js",
		"dist/app-admin-theme.js",
		"dist/app-statuspage.js",
		"dist/app-audit.js",
		"dist/app-gitops.js",
		"dist/app-sla.js",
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

// TestAdminBundleIsNativeESM 锁定管理台的原生 ES 模块形态：
// index.html 只以 type="module" 加载入口 /app.js，不再用经典脚本标签逐个引 app-*.js；
// 其余模块必须有显式 import（from './app*.js'）与 export，避免退回共享全局词法环境。
func TestAdminBundleIsNativeESM(t *testing.T) {
	raw, err := assets.ReadFile("dist/index.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(raw)
	if !strings.Contains(html, `<script type="module" src="/app.js"></script>`) {
		t.Fatal("index.html 缺少入口模块 <script type=\"module\" src=\"/app.js\">")
	}
	if strings.Contains(html, `<script src="/app`) {
		t.Fatal("index.html 不应再以经典脚本标签加载 app-*.js")
	}
	for _, n := range []string{
		"dist/app-core.js", "dist/app-tables.js", "dist/app-ui.js", "dist/app-admin.js",
		"dist/app-views-overview.js", "dist/app-views-detail.js", "dist/app-views-services.js",
		"dist/app-views-alerts.js", "dist/app-views-assets.js",
		"dist/app-settings-health.js", "dist/app-settings-view.js", "dist/app-settings-bind.js",
		"dist/app-settings-agent.js", "dist/app-settings-panels.js",
		"dist/app-webhooks.js",
		"dist/app-statuspage.js", "dist/app-audit.js", "dist/app.js",
		"dist/app-gitops.js", "dist/app-sla.js",
	} {
		b, err := assets.ReadFile(n)
		if err != nil {
			t.Fatalf("读取前端脚本 %s 失败: %v", n, err)
		}
		src := string(b)
		if strings.Contains(src, "'use strict';") {
			t.Errorf("%s 仍残留经典脚本的 'use strict'（模块默认严格模式）", n)
		}
		if !strings.Contains(src, "export ") {
			t.Errorf("%s 没有任何 export（不是有效的模块拆分）", n)
		}
		if !strings.Contains(src, " from './app") {
			t.Errorf("%s 缺少显式相对 import（依赖仍靠全局作用域）", n)
		}
	}
}

// TestAppClosesStreamOnPagehide 管理台页面卸载时必须主动关闭 SSE：
// Chromium 同源 HTTP/1.1 连接上限为 6，只依赖浏览器回收连接时，连续整页刷新
// 5 次后新页面的 /api/admin/settings 等请求会被排队约 10 秒（面板停在骨架）。
func TestAppClosesStreamOnPagehide(t *testing.T) {
	raw, err := assets.ReadFile("dist/app.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	if !strings.Contains(src, "window.__closeStream") {
		t.Fatal("app.js 缺少 __closeStream 定义")
	}
	if !strings.Contains(src, "addEventListener('pagehide'") || !strings.Contains(src, "__closeStream();") {
		t.Fatal("app.js 缺少 pagehide 时关闭 SSE 的监听")
	}
}
