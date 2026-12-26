package web

import (
	"compress/gzip"
	"net/http"
	"strconv"
	"strings"
)

// withGzip 对 /api/ 下的 JSON/CSV 响应做透明压缩。
// 365 天曲线可达 2MB 以上，经 SSH 隧道或慢速链路传输时浏览器会长时间挂起；
// 压缩后通常降到几百 KB，且客户端不声明 gzip 时行为完全不变。
func withGzip(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !gzipPath(r.URL.Path) {
			h.ServeHTTP(w, r)
			return
		}
		w.Header().Add("Vary", "Accept-Encoding")
		if !acceptsGzip(r.Header.Get("Accept-Encoding")) {
			h.ServeHTTP(w, r)
			return
		}
		gw := &gzipResponseWriter{ResponseWriter: w}
		defer func() { _ = gw.Close() }()
		h.ServeHTTP(gw, r)
	})
}

// acceptsGzip 解析 Accept-Encoding，显式 q=0 视为拒绝。
func acceptsGzip(header string) bool {
	for _, part := range strings.Split(header, ",") {
		fields := strings.Split(strings.TrimSpace(part), ";")
		if !strings.EqualFold(strings.TrimSpace(fields[0]), "gzip") &&
			!strings.EqualFold(strings.TrimSpace(fields[0]), "x-gzip") {
			continue
		}
		for _, p := range fields[1:] {
			p = strings.TrimSpace(p)
			// 只比较字面量 "0" 会漏掉 0.0 / 0.00 / 0.000 这几种等价写法，
			// 而它们明确表示「不接受 gzip」。
			if v, ok := strings.CutPrefix(p, "q="); ok {
				if q, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil && q <= 0 {
					return false
				}
			}
		}
		return true
	}
	return false
}

// gzipResponseWriter 延迟到内容类型确定后再决定是否压缩：
// http.Error 的 text/plain、304 空响应等不应被声明为 gzip。
type gzipResponseWriter struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
	gzipBody    bool
	gz          *gzip.Writer
}

// Unwrap 让 http.ResponseController 拿到下层 ResponseWriter，
// 这样 SetWriteDeadline 之类的连接级操作能穿透中间件。
func (g *gzipResponseWriter) Unwrap() http.ResponseWriter { return g.ResponseWriter }

// Flush 透传：即使某条路径被 gzip 包装，也应能把已写内容立即推出，
// 而不是等缓冲区满。SSE 路径已在 gzipPath 里排除，这里是防御性的。
func (g *gzipResponseWriter) Flush() {
	if g.gz != nil {
		_ = g.gz.Flush()
	}
	if f, ok := g.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (g *gzipResponseWriter) WriteHeader(code int) {
	if g.wroteHeader {
		return
	}
	g.wroteHeader = true
	g.status = code
	ct := g.Header().Get("Content-Type")
	g.gzipBody = code >= 200 && code != http.StatusNoContent && code != http.StatusNotModified &&
		compressibleContentType(ct)
	if !g.gzipBody {
		g.ResponseWriter.WriteHeader(code)
	}
}

func (g *gzipResponseWriter) Write(p []byte) (int, error) {
	if !g.wroteHeader {
		g.WriteHeader(http.StatusOK)
	}
	if !g.gzipBody {
		return g.ResponseWriter.Write(p)
	}
	if g.gz == nil {
		g.Header().Del("Content-Length")
		g.Header().Set("Content-Encoding", "gzip")
		g.ResponseWriter.WriteHeader(g.status)
		g.gz = gzip.NewWriter(g.ResponseWriter)
	}
	return g.gz.Write(p)
}

func (g *gzipResponseWriter) Close() error {
	if g.gz != nil {
		return g.gz.Close()
	}
	if g.wroteHeader && g.gzipBody {
		// 类型可压缩却没有正文（如 200 空 JSON）：不声明 gzip，直接收尾。
		g.ResponseWriter.WriteHeader(g.status)
	}
	return nil
}

func withCommon(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		// 本项目无外部资源依赖，可直接上严格 CSP；同时禁止被第三方 iframe 嵌入。
		// style-src 不含 'unsafe-inline'：模板内联 style 已改为 data-s + CSSOM 赋值，
		// 状态页骨架样式拆到 /status-boot.css；内联 <style>/style 属性一律被拦截。
		w.Header().Set("Content-Security-Policy",
			"default-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; "+
				"object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'")
		// 不使用相机/麦克风/定位/支付等敏感能力：显式关闭，缩小被注入脚本后的可用面。
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=()")
		// 明文 HTTP 下浏览器会忽略该头；反向代理终止 TLS 时同样能生效。
		w.Header().Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
		} else {
			// 静态资源允许缓存但每次都要回源校验，避免升级后拿到旧 CSS/JS
			w.Header().Set("Cache-Control", "no-cache")
		}
		h.ServeHTTP(w, r)
	})
}
