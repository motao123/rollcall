package web

import (
	"crypto/subtle"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/motao123/rollcall/internal/model"
)

// publicStatusCookie 是公开页通过 ?t=<token> 首次访问后种下的凭据，
// 让页面里的 status.js、样式与 SSE 不必在每个请求上重复带查询串。
const publicStatusCookie = "rollcall_st"

// publicGate 给公开页及其全部资源套上"总开关 + 访问令牌"。
//
// 两层门槛的意义不同：
//   - Enabled 是总开关。v1.25.0 起默认开启（产品决策：探针装好就该有
//     状态页，脱敏保证不变）；显式关闭后对匿名一律 404。
//   - Token 是"知道链接才进得来"，不是账号体系；为空表示不校验。
//
// 关闭时一律返回 404 而不是 403：403 等于告诉扫描器"这里确实有个页面"。
func (s *Server) publicGate(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.gateStatusPage(w, r, "", s.st.StatusPage()) {
			return
		}
		h.ServeHTTP(w, r)
	})
}

// gateStatusPage 用指定页面的配置做门禁（slug 为空表示主页面，附加页用各自 slug）：
// 未启用或令牌不符一律 404（不回 403，不向扫描器暴露页面存在），通过返回 true。
// 令牌命中 ?t= 时顺手种该页专属的 Cookie（主页面 rollcall_st，附加页 rollcall_st_<slug>），
// 各页令牌互不覆盖。
func (s *Server) gateStatusPage(w http.ResponseWriter, r *http.Request, slug string, cfg model.StatusPage) bool {
	if !cfg.IsEnabled() {
		publicNotFound(w, r)
		return false
	}
	if want := strings.TrimSpace(cfg.Token); want != "" &&
		!s.publicTokenOKNamed(w, r, statusCookieName(slug), want) {
		publicNotFound(w, r)
		return false
	}
	return true
}

// publicAssetGate 是公开状态页「共享静态资源」的门禁：只要存在任意一个启用中的页面，
// 且该页面的访问令牌门槛被满足（没有令牌，或请求携带了它的令牌），资源就放行。
//
// 单页面时代它与 publicGate 完全等价（只有主页面一份配置）；
// 有附加页后，即使主页面关闭，附加页仍能加载 status.js / 样式 / 主题包；
// 所有页面都关闭时同样一律 404。资源本身不含任何节点数据，真正的数据仍由
// 各页面自己的 /api/status* 按该页门禁与可见性裁剪。
func (s *Server) publicAssetGate(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, p := range s.allStatusPages() {
			if !p.Config.IsEnabled() {
				continue
			}
			want := strings.TrimSpace(p.Config.Token)
			if want == "" || s.publicTokenOKNamed(w, r, statusCookieName(p.Slug), want) {
				h.ServeHTTP(w, r)
				return
			}
		}
		publicNotFound(w, r)
	})
}

// publicNotFound 对 API 路径回 JSON，对页面与静态资源回纯文本 404。
// 前端拿到 HTML 404 会解析失败并弹出无意义的报错，这里保持形状一致。
func publicNotFound(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		fail(w, http.StatusNotFound, "not found")
		return
	}
	http.Error(w, "not found", http.StatusNotFound)
}

// tokenFailLimiter 限制公开页访问令牌的在线枚举。
//
// 令牌是「知道链接才进得来」模型，常量时间比较只能防侧信道，防不了
// 高速在线枚举：不设限速时，攻击者可以对 ?t= 每秒成百次地猜。
// 必须用**独立的失败桶**而不是复用鉴权限速——这里的合法访客是匿名的，
// 与登录/鉴权的 401 计数互不干扰，也不会被对方清零或挤占。
type tokenFailLimiter struct {
	mu    sync.Mutex
	state map[string]*tokenFailState
}

const (
	// tokenFailWindow 是失败计数的固定窗口；窗口内超限后封禁到窗口结束。
	tokenFailWindow = time.Minute
	// tokenFailMax 是窗口内允许的失败次数。正常访客输错链接不会超过它；
	// 30 次对人工足够宽容，对枚举器是 30 次/分钟 = 每天 4.3 万次，
	// 面对 ≥16 位随机令牌（62^16）完全不可行。
	tokenFailMax = 30
	// tokenFailCap 是状态表条目上限，防伪造 IP 打爆内存（真实来源 IP
	// 不可伪造，这里只防经过可信代理时的伪造 XFF）。
	tokenFailCap = 8192
)

type tokenFailState struct {
	fails     int
	windowEnd int64
	blockedTo int64
}

func newTokenFailLimiter() *tokenFailLimiter {
	return &tokenFailLimiter{state: make(map[string]*tokenFailState)}
}

// allow 报告该来源此刻能否尝试一次令牌校验。
func (l *tokenFailLimiter) allow(ip string, now int64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	st, ok := l.state[ip]
	if !ok {
		return true
	}
	if now < st.blockedTo {
		return false
	}
	if now >= st.windowEnd {
		delete(l.state, ip)
	}
	return true
}

// fail 记录一次失败；返回该来源是否已被封禁。
func (l *tokenFailLimiter) fail(ip string, now int64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	st, ok := l.state[ip]
	if !ok || now >= st.windowEnd {
		if len(l.state) >= tokenFailCap {
			// 清理过期条目；仍满则整体清空（与 nonce 表同一取舍：
			// 丢计数好过让合法访客被无差别拒绝）。
			for k, v := range l.state {
				if now >= v.windowEnd && now >= v.blockedTo {
					delete(l.state, k)
				}
			}
			if len(l.state) >= tokenFailCap {
				l.state = make(map[string]*tokenFailState)
			}
		}
		st = &tokenFailState{windowEnd: now + int64(tokenFailWindow/time.Second)}
		l.state[ip] = st
	}
	st.fails++
	if st.fails >= tokenFailMax {
		st.blockedTo = st.windowEnd
		return true
	}
	return false
}

// succeed 清除该来源的失败计数（令牌校验成功时调用）。
func (l *tokenFailLimiter) succeed(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.state, ip)
}

// publicTokenOKNamed 校验访问令牌，命中查询串时顺手种指定名字的 Cookie
// （主页面 rollcall_st；附加页 rollcall_st_<slug>，多页令牌互不覆盖）。
//
// 失败尝试走 tokenFailLimiter 独立计数（在线枚举防护，v1.35.2）；
// 旧注释"不做限速"的理由已不成立——失败桶只统计**校验失败**，
// 携带正确令牌的正常轮询不经过任何计数。
func (s *Server) publicTokenOKNamed(w http.ResponseWriter, r *http.Request, cookieName, want string) bool {
	ip := clientIP(r, s.trustedProxies)
	now := time.Now().Unix()
	if !s.tokenFails.allow(ip, now) {
		return false
	}
	match := func(got string) bool {
		ok := subtle.ConstantTimeCompare([]byte(strings.TrimSpace(got)), []byte(want)) == 1
		if ok {
			s.tokenFails.succeed(ip)
		} else {
			s.tokenFails.fail(ip, now)
		}
		return ok
	}

	if got := r.URL.Query().Get("t"); got != "" {
		if !match(got) {
			return false
		}
		// 只有真的对上了才种 Cookie，避免把错误 token 写进浏览器。
		// Secure 走 requestIsHTTPS（可信代理的 X-Forwarded-Proto）而不是
		// r.TLS：TLS 由反代终止时 r.TLS 恒为 nil，用它会漏掉 Secure 标志
		//（与会话 Cookie 的判定保持一致，v1.35.2）。
		http.SetCookie(w, &http.Cookie{
			Name:     cookieName,
			Value:    want,
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
			Secure:   s.requestIsHTTPS(r),
			MaxAge:   int((30 * 24 * time.Hour).Seconds()),
		})
		return true
	}
	if got := r.Header.Get("X-Status-Token"); got != "" {
		return match(got)
	}
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		return match(strings.TrimPrefix(auth, "Bearer "))
	}
	if c, err := r.Cookie(cookieName); err == nil {
		return match(c.Value)
	}
	return false
}
