package web

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/motao123/rollcall/internal/model"
	"github.com/motao123/rollcall/internal/store"
)

const ipTestAdminToken = "ip-allowlist-test-admin-token-123456"

// ipTestPostToken 以管理令牌创建 API 令牌；remoteAddr 可控制管理请求的来源。
func ipTestPostToken(t *testing.T, h http.Handler, adminTok, body, remoteAddr string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/admin/tokens", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Admin-Token", adminTok)
	if remoteAddr != "" {
		req.RemoteAddr = remoteAddr
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

// ipTestCreateToken 创建令牌并解析一次性的明文与元数据；失败直接终止测试。
func ipTestCreateToken(t *testing.T, h http.Handler, adminTok, body string) (string, model.APIToken, *httptest.ResponseRecorder) {
	t.Helper()
	w := ipTestPostToken(t, h, adminTok, body, "192.0.2.10:1234")
	if w.Code != http.StatusCreated {
		t.Fatalf("创建 API 令牌应 201，实际 %d: %s", w.Code, w.Body.String())
	}
	var out struct {
		Token string         `json:"token"`
		Meta  model.APIToken `json:"meta"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("解析创建响应: %v (body=%s)", err, w.Body.String())
	}
	return out.Token, out.Meta, w
}

// ipTestBearerReq 发送带 Bearer 的请求并强制设置真实 RemoteAddr；xff 可附加可信代理转发的来源。
func ipTestBearerReq(h http.Handler, method, path, raw, body, remoteAddr string, xff ...string) *httptest.ResponseRecorder {
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, rd)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if raw != "" {
		req.Header.Set("Authorization", "Bearer "+raw)
	}
	req.RemoteAddr = remoteAddr
	for _, v := range xff {
		req.Header.Add("X-Forwarded-For", v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

// ipTestTokenList 以管理令牌列出 API 令牌并解析。
func ipTestTokenList(t *testing.T, h http.Handler, adminTok string) []model.APIToken {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/admin/tokens", nil)
	req.Header.Set("X-Admin-Token", adminTok)
	req.RemoteAddr = "192.0.2.10:1234"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("列出 API 令牌应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	var list []model.APIToken
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatalf("解析令牌列表: %v (body=%s)", err, w.Body.String())
	}
	return list
}

// ipTestStoredToken 从 Store 的令牌视图按 ID 取令牌。
func ipTestStoredToken(t *testing.T, st *store.Store, id string) *model.APIToken {
	t.Helper()
	for _, tok := range st.APITokens() {
		if tok.ID == id {
			return tok
		}
	}
	t.Fatalf("令牌 %s 不在存储中", id)
	return nil
}

// TestCreateAPITokenIPAllowlistNormalization 覆盖 trim、单 IP 补全前缀、CIDR
// 规范化、去重保序，以及创建响应与列表都返回规范化后的 ipAllowlist。
func TestCreateAPITokenIPAllowlistNormalization(t *testing.T) {
	e := newMCPTestEnv(t, true)
	body := `{"name":"ip-norm","scopes":["read"],"ipAllowlist":[" 203.0.113.7 ","10.0.0.0/8","10.1.2.3/8","2001:db8::1","2001:DB8::/32","203.0.113.7/32","10.0.0.0/8"]}`
	raw, meta, w := ipTestCreateToken(t, e.h, mcpTestAdminToken, body)
	want := []string{"203.0.113.7/32", "10.0.0.0/8", "2001:db8::1/128", "2001:db8::/32"}
	if !reflect.DeepEqual(meta.IPAllowlist, want) {
		t.Fatalf("创建响应 ipAllowlist = %v, want %v", meta.IPAllowlist, want)
	}
	if !strings.Contains(w.Body.String(), `"ipAllowlist":["203.0.113.7/32","10.0.0.0/8","2001:db8::1/128","2001:db8::/32"]`) {
		t.Errorf("创建响应 JSON 缺少规范化后的 ipAllowlist: %s", w.Body.String())
	}

	list := ipTestTokenList(t, e.h, mcpTestAdminToken)
	found := false
	for _, tk := range list {
		if tk.ID != meta.ID {
			continue
		}
		found = true
		if tk.Name != "ip-norm" {
			t.Errorf("列表令牌名称 = %q, want ip-norm", tk.Name)
		}
		if !reflect.DeepEqual(tk.IPAllowlist, want) {
			t.Errorf("列表 ipAllowlist = %v, want %v", tk.IPAllowlist, want)
		}
	}
	if !found {
		t.Fatalf("令牌列表里找不到刚创建的令牌 %s", meta.ID)
	}

	// 规范化后的单 IP 与 CIDR 都能实际放行，未列入的来源被拒。
	if w := ipTestBearerReq(e.h, http.MethodGet, "/api/overview", raw, "", "203.0.113.7:4567"); w.Code != http.StatusOK {
		t.Errorf("单 IP 来源应放行，实际 %d: %s", w.Code, w.Body.String())
	}
	if w := ipTestBearerReq(e.h, http.MethodGet, "/api/overview", raw, "", "203.0.113.8:4567"); w.Code != http.StatusUnauthorized {
		t.Errorf("非白名单来源应 401，实际 %d", w.Code)
	}
}

// TestCreateAPITokenIPAllowlistEmptyMeansUnlimited 验证缺省字段（旧请求兼容）、
// 空数组与 null 都保存为不限来源；omitempty 使空白名单不出现在响应 JSON 中。
func TestCreateAPITokenIPAllowlistEmptyMeansUnlimited(t *testing.T) {
	e := newMCPTestEnv(t, true)
	cases := []struct {
		name string
		body string
	}{
		{"旧请求缺省 ipAllowlist", `{"name":"legacy-no-field","scopes":["read"]}`},
		{"空数组", `{"name":"empty-array","scopes":["read"],"ipAllowlist":[]}`},
		{"null", `{"name":"null-field","scopes":["read"],"ipAllowlist":null}`},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, meta, w := ipTestCreateToken(t, e.h, mcpTestAdminToken, tc.body)
			if len(meta.IPAllowlist) != 0 {
				t.Fatalf("空白名单应视为不限来源，实际 %v", meta.IPAllowlist)
			}
			if strings.Contains(w.Body.String(), `"ipAllowlist"`) {
				t.Errorf("空白名单不应出现在创建响应 JSON（omitempty）: %s", w.Body.String())
			}
			// 任意来源（包括通常会被白名单拒绝的地址）都不受限。
			source := fmt.Sprintf("198.51.100.%d:4567", 20+i)
			if w := ipTestBearerReq(e.h, http.MethodGet, "/api/overview", raw, "", source); w.Code != http.StatusOK {
				t.Errorf("不限来源的令牌应放行 %s，实际 %d: %s", source, w.Code, w.Body.String())
			}
			var listed *model.APIToken
			for _, tk := range ipTestTokenList(t, e.h, mcpTestAdminToken) {
				if tk.ID == meta.ID {
					tk := tk
					listed = &tk
					break
				}
			}
			if listed == nil {
				t.Fatalf("列表里找不到令牌 %s", meta.ID)
			}
			if len(listed.IPAllowlist) != 0 {
				t.Errorf("列表中的空白名单应保持为空，实际 %v", listed.IPAllowlist)
			}
		})
	}
}

// TestCreateAPITokenIPAllowlistRejectsInvalid 覆盖非法条目的 400 文案：
// 空项、非 IP/CIDR、端口、方括号、zone、前导零、非法前缀长度、类型错误、
// 未知字段与超过 20 条；恰好 20 条应成功。
func TestCreateAPITokenIPAllowlistRejectsInvalid(t *testing.T) {
	e := newMCPTestEnv(t, true)
	many := make([]string, 21)
	for i := range many {
		many[i] = fmt.Sprintf("203.0.113.%d/32", i+1)
	}
	manyJSON, err := json.Marshal(many)
	if err != nil {
		t.Fatalf("构造 21 条白名单: %v", err)
	}
	tooManyBody := fmt.Sprintf(`{"name":"too-many","scopes":["read"],"ipAllowlist":%s}`, manyJSON)

	cases := []struct {
		name string
		body string
		want string // 错误文案应包含的固定片段
	}{
		{"数组内空字符串", `{"name":"x","scopes":["read"],"ipAllowlist":[""]}`, ipAllowlistEmptyMsg},
		{"数组内纯空白项", `{"name":"x","scopes":["read"],"ipAllowlist":["203.0.113.7","   "]}`, ipAllowlistEmptyMsg},
		{"非 IP/CIDR", `{"name":"x","scopes":["read"],"ipAllowlist":["not-an-ip"]}`, ipAllowlistInvalidMsg},
		{"带端口", `{"name":"x","scopes":["read"],"ipAllowlist":["203.0.113.7:80"]}`, ipAllowlistInvalidMsg},
		{"IPv6 带方括号", `{"name":"x","scopes":["read"],"ipAllowlist":["[2001:db8::1]"]}`, ipAllowlistInvalidMsg},
		{"IPv4 前缀越界", `{"name":"x","scopes":["read"],"ipAllowlist":["203.0.113.7/33"]}`, ipAllowlistInvalidMsg},
		{"IPv6 前缀越界", `{"name":"x","scopes":["read"],"ipAllowlist":["2001:db8::/129"]}`, ipAllowlistInvalidMsg},
		{"单 IP 带 zone", `{"name":"x","scopes":["read"],"ipAllowlist":["fe80::1%eth0"]}`, ipAllowlistInvalidMsg},
		{"CIDR 带 zone", `{"name":"x","scopes":["read"],"ipAllowlist":["fe80::1%eth0/64"]}`, ipAllowlistInvalidMsg},
		{"IPv4 前导零", `{"name":"x","scopes":["read"],"ipAllowlist":["012.0.0.1"]}`, ipAllowlistInvalidMsg},
		{"CIDR 含空格", `{"name":"x","scopes":["read"],"ipAllowlist":["10.0.0.0/ 8"]}`, ipAllowlistInvalidMsg},
		{"重复斜杠", `{"name":"x","scopes":["read"],"ipAllowlist":["10.0.0.0/8/16"]}`, ipAllowlistInvalidMsg},
		{"数组内非字符串", `{"name":"x","scopes":["read"],"ipAllowlist":["203.0.113.7", 42]}`, "bad json"},
		{"字段不是数组", `{"name":"x","scopes":["read"],"ipAllowlist":"203.0.113.7"}`, "bad json"},
		{"未知字段仍拒绝", `{"name":"x","scopes":["read"],"ipAllowlist":["203.0.113.7"],"oops":1}`, "bad json"},
		{"超过 20 条", tooManyBody, ipAllowlistTooManyMsg},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := ipTestPostToken(t, e.h, mcpTestAdminToken, tc.body, "192.0.2.10:1234")
			if w.Code != http.StatusBadRequest {
				t.Fatalf("应 400，实际 %d: %s", w.Code, w.Body.String())
			}
			if !strings.Contains(w.Body.String(), tc.want) {
				t.Errorf("错误文案应包含 %q，实际 %s", tc.want, w.Body.String())
			}
		})
	}

	// 恰好 20 条应成功，且顺序与内容完整保留。
	okBody := fmt.Sprintf(`{"name":"twenty","scopes":["read"],"ipAllowlist":%s}`, ipTestMustJSON(t, many[:20]))
	_, meta, _ := ipTestCreateToken(t, e.h, mcpTestAdminToken, okBody)
	if !reflect.DeepEqual(meta.IPAllowlist, many[:20]) {
		t.Fatalf("20 条白名单应完整保留，实际 %v", meta.IPAllowlist)
	}

	// 非法请求不应签发令牌：列表数量只增加了上面这一条成功创建的。
	if got := len(ipTestTokenList(t, e.h, mcpTestAdminToken)); got != 1 {
		t.Fatalf("非法请求不应创建令牌，列表应有 1 条，实际 %d", got)
	}
}

func ipTestMustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return string(b)
}

// TestRESTAPITokenIPAllowlistByRemoteAddr 用真实 RemoteAddr 验证 REST
// /api/overview：允许来源 200、非白名单或不可解析来源 401；拒绝不更新 LastUsed；
// 无白名单旧令牌保持放行。
func TestRESTAPITokenIPAllowlistByRemoteAddr(t *testing.T) {
	e := newMCPTestEnv(t, true)
	raw, meta, _ := ipTestCreateToken(t, e.h, mcpTestAdminToken,
		`{"name":"rest-ip","scopes":["read"],"ipAllowlist":["203.0.113.7","10.0.0.0/8","2001:db8::/32"]}`)

	allowed := []string{
		"203.0.113.7:4321",        // IPv4 单 IP
		"10.20.30.40:4321",        // IPv4 CIDR
		"[2001:db8:abcd::9]:4321", // IPv6 CIDR
		"203.0.113.7",             // 无端口时 clientIP 回落整串
	}
	for _, remoteAddr := range allowed {
		w := ipTestBearerReq(e.h, http.MethodGet, "/api/overview", raw, "", remoteAddr)
		if w.Code != http.StatusOK {
			t.Errorf("白名单来源 RemoteAddr=%q 应 200，实际 %d: %s", remoteAddr, w.Code, w.Body.String())
		}
	}
	denied := []string{
		"198.51.100.9:4321",  // IPv4 不在白名单
		"[2001:db9::1]:4321", // IPv6 不在 2001:db8::/32 内（2001:db8:1::1 仍属于该 /32）
		"not-an-ip:4321",     // 来源无法解析
	}
	for _, remoteAddr := range denied {
		w := ipTestBearerReq(e.h, http.MethodGet, "/api/overview", raw, "", remoteAddr)
		if w.Code != http.StatusUnauthorized {
			t.Errorf("非白名单来源 RemoteAddr=%q 应 401，实际 %d: %s", remoteAddr, w.Code, w.Body.String())
		}
	}
	used := ipTestStoredToken(t, e.st, meta.ID)
	if used.LastUsedAt == 0 || used.LastUsedIP != "203.0.113.7" {
		t.Errorf("成功使用应记录首次白名单来源，实际 at=%d ip=%q", used.LastUsedAt, used.LastUsedIP)
	}

	// 从未成功使用过的令牌：先来一次非白名单请求，LastUsed 必须保持为空。
	rawDenied, metaDenied, _ := ipTestCreateToken(t, e.h, mcpTestAdminToken,
		`{"name":"rest-deny-first","scopes":["read"],"ipAllowlist":["203.0.113.7"]}`)
	if w := ipTestBearerReq(e.h, http.MethodGet, "/api/overview", rawDenied, "", "198.51.100.10:4321"); w.Code != http.StatusUnauthorized {
		t.Fatalf("非白名单来源应 401，实际 %d", w.Code)
	}
	untouched := ipTestStoredToken(t, e.st, metaDenied.ID)
	if untouched.LastUsedAt != 0 || untouched.LastUsedIP != "" {
		t.Errorf("拒绝请求不应更新 LastUsed，实际 at=%d ip=%q", untouched.LastUsedAt, untouched.LastUsedIP)
	}
	if w := ipTestBearerReq(e.h, http.MethodGet, "/api/overview", rawDenied, "", "203.0.113.7:4321"); w.Code != http.StatusOK {
		t.Errorf("随后从白名单来源访问应 200，实际 %d", w.Code)
	}

	// 旧式无白名单令牌：任意来源仍放行。
	rawOpen, _, _ := ipTestCreateToken(t, e.h, mcpTestAdminToken, `{"name":"rest-open","scopes":["read"]}`)
	if w := ipTestBearerReq(e.h, http.MethodGet, "/api/overview", rawOpen, "", "198.51.100.11:4321"); w.Code != http.StatusOK {
		t.Errorf("无白名单旧令牌应放行任意来源，实际 %d: %s", w.Code, w.Body.String())
	}
}

// TestAPITokenIPAllowlistKeepsPathScopeExpirySemantics 验证新增白名单后：
// 路径限定、read/admin 作用域与过期判定均保持原有语义。
func TestAPITokenIPAllowlistKeepsPathScopeExpirySemantics(t *testing.T) {
	e := newMCPTestEnv(t, true)

	// 路径限定 + 白名单：两个条件必须同时满足。
	pathRaw, pathMeta, _ := ipTestCreateToken(t, e.h, mcpTestAdminToken,
		`{"name":"rest-path","scopes":["read"],"paths":["/api/overview"],"ipAllowlist":["10.0.0.0/8"],"expiresMinutes":30}`)
	if pathMeta.ExpiresAt <= time.Now().Unix() {
		t.Errorf("expiresMinutes 未生效: %+v", pathMeta.ExpiresAt)
	}
	if w := ipTestBearerReq(e.h, http.MethodGet, "/api/overview", pathRaw, "", "10.0.0.5:4321"); w.Code != http.StatusOK {
		t.Errorf("来源与路径均命中应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	if w := ipTestBearerReq(e.h, http.MethodGet, "/api/nodes", pathRaw, "", "10.0.0.6:4321"); w.Code != http.StatusUnauthorized {
		t.Errorf("来源命中但路径越界应 401，实际 %d", w.Code)
	}
	if w := ipTestBearerReq(e.h, http.MethodGet, "/api/overview", pathRaw, "", "198.51.100.30:4321"); w.Code != http.StatusUnauthorized {
		t.Errorf("路径命中但来源越界应 401，实际 %d", w.Code)
	}

	// read 作用域令牌即使来源命中也不能写。
	readRaw, _, _ := ipTestCreateToken(t, e.h, mcpTestAdminToken,
		`{"name":"rest-read-only","scopes":["read"],"ipAllowlist":["10.0.0.0/8"]}`)
	if w := ipTestBearerReq(e.h, http.MethodPost, "/api/admin/nodes", readRaw, `{"name":"should-not-exist"}`, "10.0.0.8:4321"); w.Code != http.StatusUnauthorized {
		t.Errorf("read 令牌写管理接口应 401，实际 %d: %s", w.Code, w.Body.String())
	}
	// admin 作用域令牌来源命中时可写，说明作用域语义未被白名单改变。
	adminRaw, _, _ := ipTestCreateToken(t, e.h, mcpTestAdminToken,
		`{"name":"rest-admin-write","scopes":["admin"],"ipAllowlist":["10.0.0.0/8"]}`)
	if w := ipTestBearerReq(e.h, http.MethodPost, "/api/admin/nodes", adminRaw, `{"name":"allowlisted-admin-node"}`, "10.0.0.20:4321"); w.Code != http.StatusCreated {
		t.Errorf("admin 令牌从白名单来源写管理接口应 201，实际 %d: %s", w.Code, w.Body.String())
	}

	// 过期令牌：即便来源与路径均命中仍 401，且不更新 LastUsed。
	expiredRaw := "rct_ipallowlist_expired_token"
	now := time.Now().Unix()
	e.st.AddAPIToken(&model.APIToken{
		ID: "tk-ip-expired", Name: "ip-expired", Prefix: expiredRaw[:12], Hash: hashAPIToken(expiredRaw),
		Scopes: []string{"read"}, Paths: []string{"/api/overview"}, IPAllowlist: []string{"10.0.0.0/8"},
		CreatedAt: now, ExpiresAt: now - 1,
	})
	if w := ipTestBearerReq(e.h, http.MethodGet, "/api/overview", expiredRaw, "", "10.0.0.7:4321"); w.Code != http.StatusUnauthorized {
		t.Errorf("过期令牌应 401，实际 %d", w.Code)
	}
	expired := ipTestStoredToken(t, e.st, "tk-ip-expired")
	if expired.LastUsedAt != 0 || expired.LastUsedIP != "" {
		t.Errorf("过期令牌不应更新 LastUsed，实际 at=%d ip=%q", expired.LastUsedAt, expired.LastUsedIP)
	}
}

// TestRESTAPITokenIPAllowlistTrustedProxySource 验证白名单比较的是 clientIP：
// 可信代理转发的真实客户端生效，不可信直连伪造的 XFF 被忽略，多跳 XFF 取最右非可信地址。
func TestRESTAPITokenIPAllowlistTrustedProxySource(t *testing.T) {
	_, trusted, err := net.ParseCIDR("10.0.0.0/8")
	if err != nil {
		t.Fatalf("解析可信代理网段: %v", err)
	}
	st := store.New(t.TempDir())
	st.UpsertNode(&model.Node{ID: "n1", Name: "proxy节点", Token: "proxy-node-token"})
	h := New(st, nil, nil, Config{
		AdminToken:     ipTestAdminToken,
		TrustedProxies: []*net.IPNet{trusted},
	}).Handler()
	raw, _, _ := ipTestCreateToken(t, h, ipTestAdminToken,
		`{"name":"proxy-ip","scopes":["read"],"ipAllowlist":["203.0.113.7"]}`)

	// 来自可信代理（10.0.0.5）且 XFF 真实客户端为白名单地址：200。
	if w := ipTestBearerReq(h, http.MethodGet, "/api/overview", raw, "", "10.0.0.5:4321", "203.0.113.7"); w.Code != http.StatusOK {
		t.Errorf("可信代理转发的白名单客户端应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	// 可信代理但真实客户端不在白名单：401。
	if w := ipTestBearerReq(h, http.MethodGet, "/api/overview", raw, "", "10.0.0.5:4321", "198.51.100.9"); w.Code != http.StatusUnauthorized {
		t.Errorf("可信代理转发的非白名单客户端应 401，实际 %d", w.Code)
	}
	// 不可信直连伪造 XFF 为白名单地址：XFF 被忽略，按直连来源拒绝。
	if w := ipTestBearerReq(h, http.MethodGet, "/api/overview", raw, "", "198.51.100.10:4321", "203.0.113.7"); w.Code != http.StatusUnauthorized {
		t.Errorf("不可信直连伪造 XFF 不应放行，实际 %d", w.Code)
	}
	// 可信代理 + 多跳 XFF：左侧可伪造，取从右往左第一个不可信地址 198.51.100.11 → 拒绝。
	if w := ipTestBearerReq(h, http.MethodGet, "/api/overview", raw, "", "10.0.0.5:4321", "203.0.113.7, 198.51.100.11"); w.Code != http.StatusUnauthorized {
		t.Errorf("多跳 XFF 最右非可信地址不在白名单应 401，实际 %d", w.Code)
	}
}

// TestIPAllowlistDoesNotAffectOtherAuthMethods 验证白名单只约束 API 令牌：
// 管理令牌、Basic 面板凭据与面板会话从同一非白名单来源仍可访问只读接口，
// 管理令牌也仍可创建令牌。对照：同一来源的受限 API 令牌返回 401。
func TestIPAllowlistDoesNotAffectOtherAuthMethods(t *testing.T) {
	e := newMCPTestEnv(t, true)
	raw, _, _ := ipTestCreateToken(t, e.h, mcpTestAdminToken,
		`{"name":"only-api-token-limited","scopes":["read"],"ipAllowlist":["203.0.113.7"]}`)
	const deniedIP = "198.51.100.200:4321"

	// 对照：受限 API 令牌在同一来源被拒。
	if w := ipTestBearerReq(e.h, http.MethodGet, "/api/overview", raw, "", deniedIP); w.Code != http.StatusUnauthorized {
		t.Fatalf("受限 API 令牌从非白名单来源应 401，实际 %d", w.Code)
	}

	doRead := func(setup func(*http.Request)) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/overview", nil)
		req.RemoteAddr = deniedIP
		setup(req)
		w := httptest.NewRecorder()
		e.h.ServeHTTP(w, req)
		return w
	}

	// 管理令牌（X-Admin-Token）。
	if w := doRead(func(r *http.Request) { r.Header.Set("X-Admin-Token", mcpTestAdminToken) }); w.Code != http.StatusOK {
		t.Errorf("管理令牌不应受 IP 白名单影响，实际 %d: %s", w.Code, w.Body.String())
	}
	// 面板 Basic 凭据。
	if w := doRead(func(r *http.Request) { r.SetBasicAuth(mcpTestPanelUser, mcpTestPanelPass) }); w.Code != http.StatusOK {
		t.Errorf("Basic 面板凭据不应受 IP 白名单影响，实际 %d: %s", w.Code, w.Body.String())
	}
	// 面板会话 Cookie。
	sess, _, err := e.sessions.Issue(e.user.Username, e.user.SessionVersion())
	if err != nil {
		t.Fatalf("签发测试会话: %v", err)
	}
	if w := doRead(func(r *http.Request) { r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sess}) }); w.Code != http.StatusOK {
		t.Errorf("面板会话不应受 IP 白名单影响，实际 %d: %s", w.Code, w.Body.String())
	}

	// 管理令牌创建 API 令牌同样不受其来源限制。
	w := ipTestPostToken(t, e.h, mcpTestAdminToken, `{"name":"created-from-denied-ip","scopes":["read"]}`, "198.51.100.201:4321")
	if w.Code != http.StatusCreated {
		t.Errorf("管理令牌创建 API 令牌不应受 IP 白名单影响，实际 %d: %s", w.Code, w.Body.String())
	}
}

// TestMCPAPITokenIPAllowlistByRemoteAddr 验证 /mcp 入口与内部 REST 共用同一来源
// 校验：非白名单来源 401 且不更新 LastUsed；白名单来源可 initialize 并成功调用工具。
func TestMCPAPITokenIPAllowlistByRemoteAddr(t *testing.T) {
	e := newMCPTestEnv(t, true)
	raw, meta, _ := ipTestCreateToken(t, e.h, mcpTestAdminToken,
		`{"name":"mcp-ip","scopes":["read"],"ipAllowlist":["203.0.113.7","2001:db8::/32"]}`)

	doMCP := func(body, remoteAddr string) *httptest.ResponseRecorder {
		return e.request(http.MethodPost, body, func(r *http.Request) {
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Authorization", "Bearer "+raw)
			r.RemoteAddr = remoteAddr
		})
	}
	initBody := mcpRPCBody("initialize", map[string]any{"protocolVersion": "2025-06-18"})

	// 非白名单来源：MCP 入口直接 401，令牌未使用过，LastUsed 不得被写入。
	w := doMCP(initBody, "198.51.100.77:4321")
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("MCP 非白名单来源应 401，实际 %d: %s", w.Code, w.Body.String())
	}
	mcpAssertJSONHeaders(t, w)
	if !strings.Contains(w.Body.String(), "unauthorized") {
		t.Errorf("MCP 401 响应应说明未授权: %s", w.Body.String())
	}
	untouched := ipTestStoredToken(t, e.st, meta.ID)
	if untouched.LastUsedAt != 0 || untouched.LastUsedIP != "" {
		t.Errorf("MCP 拒绝请求不应更新 LastUsed，实际 at=%d ip=%q", untouched.LastUsedAt, untouched.LastUsedIP)
	}

	// 白名单 IPv4 单 IP：initialize 通过。
	w = doMCP(initBody, "203.0.113.7:4321")
	if w.Code != http.StatusOK {
		t.Fatalf("MCP 白名单来源 initialize 应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	mcpAssertJSONHeaders(t, w)

	// 白名单 IPv6 CIDR：tools/call 端到端成功；工具内部 REST 按同一来源再次校验也通过。
	w = doMCP(mcpToolCallBody(1, "get_overview", nil), "[2001:db8:abcd::9]:4321")
	if w.Code != http.StatusOK {
		t.Fatalf("MCP 白名单来源 tools/call 应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	callRes := mcpResult(t, w)
	if callRes["isError"] == true {
		t.Fatalf("白名单来源调用 get_overview 不应 isError: %v", callRes)
	}
	if text := mcpResultText(t, callRes); !strings.Contains(text, `"nodes": 1`) {
		t.Errorf("get_overview 应返回节点数 1，实际 %q", text)
	}

	// 非白名单来源再次调用工具：仍在 MCP 入口 401，不进入工具。
	w = doMCP(mcpToolCallBody(2, "get_overview", nil), "198.51.100.78:4321")
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("MCP 工具调用从非白名单来源应 401，实际 %d: %s", w.Code, w.Body.String())
	}
	used := ipTestStoredToken(t, e.st, meta.ID)
	if used.LastUsedAt == 0 {
		t.Error("白名单来源成功调用 MCP 后应记录 LastUsedAt")
	}
	if used.LastUsedIP != "203.0.113.7" && used.LastUsedIP != "2001:db8:abcd::9" {
		t.Errorf("LastUsedIP 只应来自白名单来源，实际 %q", used.LastUsedIP)
	}
}
