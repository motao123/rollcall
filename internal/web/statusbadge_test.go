package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/motao123/rollcall/internal/model"
)

func badgeReq(h http.Handler, method, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestBadgeUptimeMessage(t *testing.T) {
	cases := []struct {
		avg      float64
		has      bool
		wantMsg  string
		wantColr string
	}{
		{0, false, "n/a", badgeColorInfo},
		{100, true, "100.0% uptime", badgeColorOK},
		{99.9, true, "99.9% uptime", badgeColorOK},
		{99.84, true, "99.8% uptime", badgeColorWarn},
		{95, true, "95.0% uptime", badgeColorWarn},
		{94.94, true, "94.9% uptime", badgeColorCrit},
	}
	for _, c := range cases {
		msg, colr := badgeUptimeMessage(c.avg, c.has)
		if msg != c.wantMsg || colr != c.wantColr {
			t.Errorf("badgeUptimeMessage(%v,%v) = %q,%s; want %q,%s", c.avg, c.has, msg, colr, c.wantMsg, c.wantColr)
		}
	}
}

func TestRenderStatusBadgeEscapesText(t *testing.T) {
	svg := string(renderStatusBadge(`a<b&"c"`, "ok", badgeColorOK))
	if strings.Contains(svg, `<b&`) || !strings.Contains(svg, `a&lt;b&amp;&#34;c&#34;`) {
		t.Fatalf("标签未正确转义: %s", svg)
	}
	if !strings.Contains(svg, `role="img"`) || !strings.Contains(svg, `<title>`) {
		t.Fatalf("缺少无障碍属性: %s", svg)
	}
	if !strings.Contains(svg, `fill="#1f7a4d"`) {
		t.Fatalf("右侧颜色块缺失: %s", svg)
	}
	// 标签变长，总宽必须变大（宽度按字符估算），不能出现文字溢出色块后宽度不变。
	w1 := badgeTextWidth("rollcall")
	w2 := badgeTextWidth("rollcall-with-a-longer-label")
	if w2 <= w1 {
		t.Fatalf("宽度未随文本增长: %d <= %d", w2, w1)
	}
}

func TestStatusBadgeHTTP(t *testing.T) {
	st, h := statusTestEnv(t)

	// 两个节点均未上报：total=2、noData=2 → degraded；uptime 无数据 → n/a
	w := badgeReq(h, http.MethodGet, "/badge.svg")
	if w.Code != http.StatusOK {
		t.Fatalf("徽章应 200，实际 %d", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); ct != "image/svg+xml; charset=utf-8" {
		t.Fatalf("Content-Type 异常: %q", ct)
	}
	if cc := w.Header().Get("Cache-Control"); !strings.Contains(cc, "max-age=60") {
		t.Fatalf("Cache-Control 异常: %q", cc)
	}
	if w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("缺少 nosniff")
	}
	body := w.Body.String()
	if !strings.Contains(body, ">degraded<") || !strings.Contains(body, `fill="`+badgeColorWarn+`"`) {
		t.Fatalf("无数据节点应显示 degraded/warn: %s", body)
	}
	// 无采样数据的 uptime 徽章显示 n/a（灰色）
	w = badgeReq(h, http.MethodGet, "/badge.svg?metric=uptime")
	if !strings.Contains(w.Body.String(), ">n/a<") || !strings.Contains(w.Body.String(), `fill="`+badgeColorInfo+`"`) {
		t.Fatalf("无数据的 uptime 徽章应为 n/a: %s", w.Body.String())
	}

	// 隐藏全部节点 → 没有可见数据 → no data（灰色）
	cfg := st.StatusPage()
	cfg.HiddenNodes = []string{"n1", "n2"}
	st.SetStatusPage(cfg)
	if body := badgeReq(h, http.MethodGet, "/badge.svg").Body.String(); !strings.Contains(body, ">no data<") || !strings.Contains(body, `fill="`+badgeColorInfo+`"`) {
		t.Fatalf("全部隐藏应显示 no data: %s", body)
	}

	// 只设服务且探测失败：节点仍全部隐藏，但 svcDown>0 优先判 outage
	st.UpsertService(&model.Service{ID: "s1", Name: "站点", Type: "http", Target: "https://example.com/", Interval: 60, Enabled: true})
	st.AddServiceResult(model.ServiceResult{ServiceID: "s1", TS: time.Now().Unix(), OK: false})
	if body := badgeReq(h, http.MethodGet, "/badge.svg").Body.String(); !strings.Contains(body, ">outage<") || !strings.Contains(body, `fill="`+badgeColorCrit+`"`) {
		t.Fatalf("服务异常应显示 outage/crit: %s", body)
	}

	// 非法 metric → 400；写方法 → 405
	if w := badgeReq(h, http.MethodGet, "/badge.svg?metric=bogus"); w.Code != http.StatusBadRequest {
		t.Fatalf("未知 metric 应 400，实际 %d", w.Code)
	}
	if w := badgeReq(h, http.MethodPost, "/badge.svg"); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST 应 405，实际 %d", w.Code)
	}
}

func TestStatusBadgeOnlineAndOperational(t *testing.T) {
	st, h := statusTestEnv(t)
	statusReport(h,
		`{"hostname":"h1","os":"Debian 12"}`,
		`{"cpuPct":10,"load1":0.5,"load5":0.4,"load15":0.3,"uptime":3600,
		  "memUsed":1000,"memTotal":4000,"diskUsed":1000,"diskTotal":4000,
		  "swapUsed":10,"swapTotal":100,"netRx":1000,"netTx":2000,"procs":42,"tcpConn":7}`)

	// n1 在线、n2 尚未接入 → degraded；uptime 只统计有数据的 n1 → 100.0% uptime / ok
	if body := badgeReq(h, http.MethodGet, "/badge.svg").Body.String(); !strings.Contains(body, ">degraded<") {
		t.Fatalf("存在待接入节点应 degraded: %s", body)
	}
	if body := badgeReq(h, http.MethodGet, "/badge.svg?metric=uptime").Body.String(); !strings.Contains(body, "100.0% uptime") || !strings.Contains(body, `fill="`+badgeColorOK+`"`) {
		t.Fatalf("单台在线节点 uptime 应为 100.0%%/ok: %s", body)
	}

	// 隐藏未接入的 n2 → 仅 n1 可见 → operational；自定义 label 生效
	cfg := st.StatusPage()
	cfg.HiddenNodes = []string{"n2"}
	st.SetStatusPage(cfg)
	body := badgeReq(h, http.MethodGet, "/badge.svg?label=my%20box").Body.String()
	if !strings.Contains(body, ">operational<") || !strings.Contains(body, ">my box<") || !strings.Contains(body, `fill="`+badgeColorOK+`"`) {
		t.Fatalf("可见节点均在线应 operational 且使用自定义 label: %s", body)
	}
}

func TestStatusBadgeFollowsPublicGate(t *testing.T) {
	st, h := statusTestEnv(t)

	// 公开页关闭 → 徽章同样 404
	off := false
	cfg := st.StatusPage()
	cfg.Enabled = &off
	st.SetStatusPage(cfg)
	if w := badgeReq(h, http.MethodGet, "/badge.svg"); w.Code != http.StatusNotFound {
		t.Fatalf("公开页关闭时徽章应 404，实际 %d", w.Code)
	}

	// 开启并设置访问令牌 → 无令牌 404，?t= 正确 200
	on := true
	cfg.Enabled = &on
	cfg.Token = "badge-secret-token"
	st.SetStatusPage(cfg)
	if w := badgeReq(h, http.MethodGet, "/badge.svg"); w.Code != http.StatusNotFound {
		t.Fatalf("带访问令牌时无令牌请求应 404，实际 %d", w.Code)
	}
	if w := badgeReq(h, http.MethodGet, "/badge.svg?t=badge-secret-token"); w.Code != http.StatusOK {
		t.Fatalf("携带正确令牌应 200，实际 %d: %s", w.Code, w.Body.String())
	}
}
