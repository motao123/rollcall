package web

import (
	"bytes"
	"compress/flate"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/motao123/rollcall/internal/auth"
	samlpkg "github.com/motao123/rollcall/internal/saml"
)

type testSAMLIdP struct {
	key *rsa.PrivateKey
	pem string
}

func newTestSAMLIdP(t *testing.T) *testSAMLIdP {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "rollcall-test-idp"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return &testSAMLIdP{key: key, pem: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))}
}

// buildSignedSAMLResponse 构造 IdP 侧签名断言（Assertion 级 enveloped 签名）。
func buildSignedSAMLResponse(t *testing.T, idp *testSAMLIdP, now time.Time, reqID, assertionID, nameID, email, audience, recipient, issuer string) string {
	t.Helper()
	const acs = "SENTINEL"
	_ = acs
	issue := now.UTC().Format(time.RFC3339)
	nb := now.Add(-time.Minute).UTC().Format(time.RFC3339)
	na := now.Add(5 * time.Minute).UTC().Format(time.RFC3339)
	head := `<samlp:Response xmlns:samlp="urn:oasis:names:tc:SAML:2.0:protocol" ID="resp-` + assertionID + `" Version="2.0" IssueInstant="` + issue + `">` +
		`<samlp:Status><samlp:StatusCode Value="urn:oasis:names:tc:SAML:2.0:status:Success"/></samlp:Status>` +
		`<saml:Assertion xmlns:saml="urn:oasis:names:tc:SAML:2.0:assertion" ID="` + assertionID + `" Version="2.0" IssueInstant="` + issue + `">` +
		`<saml:Issuer>` + issuer + `</saml:Issuer>` +
		`<saml:Subject><saml:NameID Format="urn:oasis:names:tc:SAML:1.1:nameid-format:emailAddress">` + nameID + `</saml:NameID>` +
		`<saml:SubjectConfirmation Method="urn:oasis:names:tc:SAML:2.0:cm:bearer">` +
		`<saml:SubjectConfirmationData Recipient="` + recipient + `" NotOnOrAfter="` + na + `" InResponseTo="` + reqID + `"/></saml:SubjectConfirmation></saml:Subject>` +
		`<saml:Conditions NotBefore="` + nb + `" NotOnOrAfter="` + na + `">` +
		`<saml:AudienceRestriction><saml:Audience>` + audience + `</saml:Audience></saml:AudienceRestriction></saml:Conditions>` +
		`<saml:AttributeStatement><saml:Attribute Name="email"><saml:AttributeValue>` + email + `</saml:AttributeValue></saml:Attribute>` +
		`<saml:Attribute Name="displayName"><saml:AttributeValue>Alice SAML</saml:AttributeValue></saml:Attribute></saml:AttributeStatement>` +
		`</saml:Assertion></samlp:Response>`

	doc, err := samlpkg.Parse([]byte(head))
	if err != nil {
		t.Fatal(err)
	}
	assertion := doc.FindByLocal(samlpkg.NsAssertion, "Assertion")
	canon := samlpkg.Canonicalize(assertion, true, nil)
	sh := sha256.Sum256(canon)
	digest := base64.StdEncoding.EncodeToString(sh[:])

	signedInfo := `<ds:SignedInfo xmlns:ds="` + samlpkg.NsDsig + `">` +
		`<ds:CanonicalizationMethod Algorithm="http://www.w3.org/2001/10/xml-exc-c14n#"/>` +
		`<ds:SignatureMethod Algorithm="http://www.w3.org/2001/04/xmldsig-more#rsa-sha256"/>` +
		`<ds:Reference URI="#` + assertionID + `">` +
		`<ds:Transforms><ds:Transform Algorithm="http://www.w3.org/2000/09/xmldsig#enveloped-signature"/><ds:Transform Algorithm="http://www.w3.org/2001/10/xml-exc-c14n#"><ec:InclusiveNamespaces xmlns:ec="http://www.w3.org/2001/10/xml-exc-c14n#" PrefixList="saml"/></ds:Transform></ds:Transforms>` +
		`<ds:DigestMethod Algorithm="http://www.w3.org/2001/04/xmlenc#sha256"/><ds:DigestValue>` + digest + `</ds:DigestValue>` +
		`</ds:Reference></ds:SignedInfo>`
	siNode, err := samlpkg.Parse([]byte(signedInfo))
	if err != nil {
		t.Fatal(err)
	}
	canonSI := samlpkg.Canonicalize(siNode, true, nil)
	hh := sha256.Sum256(canonSI)
	sig, err := rsa.SignPKCS1v15(rand.Reader, idp.key, crypto.SHA256, hh[:])
	if err != nil {
		t.Fatal(err)
	}
	signature := `<ds:Signature xmlns:ds="` + samlpkg.NsDsig + `">` + signedInfo +
		`<ds:SignatureValue>` + base64.StdEncoding.EncodeToString(sig) + `</ds:SignatureValue></ds:Signature>`
	return strings.Replace(head, `</saml:Assertion>`, signature+`</saml:Assertion>`, 1)
}

// startSAMLLogin 调 /api/auth/saml/login，从 302 Location 解析 SAMLRequest 与 RelayState，
// 解码出 AuthnRequest 里的 ID。
func startSAMLLogin(t *testing.T, h http.Handler) (state, reqID string, stateCookie *http.Cookie) {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, "/api/auth/saml/login", nil)
	r.Host = "example.com"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusFound {
		t.Fatalf("SAML login 应 302，实际 %d: %s", w.Code, w.Body.String())
	}
	loc, err := url.Parse(w.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	state = loc.Query().Get("RelayState")
	enc := loc.Query().Get("SAMLRequest")
	raw, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		t.Fatal(err)
	}
	fr := flate.NewReader(bytes.NewReader(raw))
	xmlBody, _ := io.ReadAll(fr)
	_ = fr.Close()
	s := string(xmlBody)
	i := strings.Index(s, `ID="`)
	if i < 0 {
		t.Fatalf("AuthnRequest 缺少 ID: %s", s)
	}
	rest := s[i+4:]
	reqID = rest[:strings.Index(rest, `"`)]
	for _, c := range w.Result().Cookies() {
		if c.Name == samlStateCookie {
			stateCookie = c
		}
	}
	if state == "" || stateCookie == nil || reqID == "" {
		t.Fatalf("SAML 登录上下文不完整: state=%q cookie=%v reqID=%q", state, stateCookie, reqID)
	}
	return state, reqID, stateCookie
}

// TestSAMLEndToEnd 覆盖 SAML SSO 完整链路：管理配置 → 登录跳转 → 签名断言回调 →
// 自动开通成员并签发会话 → 断言重放拒绝 → 错误 RelayState / 未签名响应拒绝。
func TestSAMLEndToEnd(t *testing.T) {
	e := newTeamEnv(t)
	h := e.h
	idp := newTestSAMLIdP(t)

	// 1) 未授权访问管理接口 401
	if w := teamReq(h, http.MethodGet, "/api/admin/saml", nil, nil, false, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("未授权访问 /api/admin/saml 应 401，实际 %d", w.Code)
	}
	// 管理员保存配置（先测非法证书 400）
	adminHdr := map[string]string{"X-Admin-Token": extAdminToken}
	if w := teamReq(h, http.MethodPut, "/api/admin/saml", map[string]any{"enabled": true, "idpEntityId": "https://idp.example.com", "idpSsoUrl": "https://idp.example.com/sso", "idpCert": "not-a-cert"}, nil, false, adminHdr); w.Code != http.StatusBadRequest {
		t.Fatalf("非法证书应 400，实际 %d: %s", w.Code, w.Body.String())
	}
	// http 非回环 SSO URL 拒绝
	if w := teamReq(h, http.MethodPut, "/api/admin/saml", map[string]any{"enabled": true, "idpEntityId": "https://idp.example.com", "idpSsoUrl": "http://idp.example.com/sso", "idpCert": idp.pem}, nil, false, adminHdr); w.Code != http.StatusBadRequest {
		t.Fatalf("非 HTTPS SSO URL 应 400，实际 %d: %s", w.Code, w.Body.String())
	}
	w := teamReq(h, http.MethodPut, "/api/admin/saml", map[string]any{
		"enabled": true, "idpEntityId": "https://idp.example.com", "idpSsoUrl": "https://idp.example.com/sso",
		"idpCert": idp.pem, "spEntityId": "https://panel.example.com", "autoProvision": true,
		"defaultRole": "viewer", "allowedDomains": []string{"example.com"},
	}, nil, false, adminHdr)
	if w.Code != http.StatusOK {
		t.Fatalf("保存 SAML 配置应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	// 保存后不泄露原始证书内容（只回 certSet/certValid）
	if strings.Contains(w.Body.String(), "BEGIN CERTIFICATE") {
		t.Fatalf("SAML 配置响应不应回显证书原文")
	}
	// 自检接口
	tw := teamReq(h, http.MethodPost, "/api/admin/saml/test", nil, nil, false, adminHdr)
	if tw.Code != 200 || !strings.Contains(tw.Body.String(), `"ok":true`) {
		t.Fatalf("SAML 自检应通过: %d %s", tw.Code, tw.Body.String())
	}
	// 状态接口
	sw := teamReq(h, http.MethodGet, "/api/auth/saml/status", nil, nil, false, nil)
	if sw.Code != 200 || !strings.Contains(sw.Body.String(), `"enabled":true`) {
		t.Fatalf("SAML 状态接口异常: %d %s", sw.Code, sw.Body.String())
	}

	// 2) 发起登录，构造 IdP 签名响应（Audience=自定义 SP Entity ID；Recipient 默认 ACS）
	state1, reqID1, ck1 := startSAMLLogin(t, h)
	now := time.Now()
	acs := "http://example.com/api/auth/saml/acs"
	respXML := buildSignedSAMLResponse(t, idp, now, reqID1, "_assert-1", "alice@example.com", "alice@example.com", "https://panel.example.com", acs, "https://idp.example.com")

	// 错误 RelayState（Cookie 不匹配）→ 重定向错误码 state
	postACS := func(xmlDoc, relay string, cookie *http.Cookie, remoteIP string) *httptest.ResponseRecorder {
		form := url.Values{}
		form.Set("SAMLResponse", base64.StdEncoding.EncodeToString([]byte(xmlDoc)))
		form.Set("RelayState", relay)
		r := httptest.NewRequest(http.MethodPost, "/api/auth/saml/acs", strings.NewReader(form.Encode()))
		r.Host = "example.com"
		r.RemoteAddr = remoteIP + ":1234"
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if cookie != nil {
			r.AddCookie(cookie)
		}
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, r)
		return rr
	}
	bad := postACS(respXML, state1, &http.Cookie{Name: samlStateCookie, Value: "forged"}, teamNextIP())
	if bad.Code != http.StatusFound || !strings.Contains(bad.Header().Get("Location"), "saml=error&code=state") {
		t.Fatalf("伪造 RelayState 应重定向 state 错误: %d %s", bad.Code, bad.Header().Get("Location"))
	}

	// 3) 正常回调：state 已在上一步被拒绝时是否被消费？不匹配在查表前就拒绝，状态仍有效。
	good := postACS(respXML, state1, ck1, teamNextIP())
	if good.Code != http.StatusFound || good.Header().Get("Location") != "/" {
		t.Fatalf("合法 SAML 回调应 302 到 /，实际 %d loc=%q body=%s", good.Code, good.Header().Get("Location"), good.Body.String())
	}
	sess := findCookie(good, sessionCookieName)
	if sess == nil {
		t.Fatal("SAML 登录未签发会话 Cookie")
	}
	// 会话可用，且成员已自动开通（source=saml, role=viewer）
	sr := teamReq(h, http.MethodGet, "/api/auth/session", nil, sess, false, nil)
	var sOut struct {
		Authenticated bool `json:"authenticated"`
		User          struct {
			Username string `json:"username"`
			Role     string `json:"role"`
			Source   string `json:"source"`
			Email    string `json:"email"`
		} `json:"user"`
	}
	_ = json.Unmarshal(sr.Body.Bytes(), &sOut)
	if !sOut.Authenticated || sOut.User.Role != "viewer" || sOut.User.Source != "saml" || sOut.User.Email != "alice@example.com" {
		t.Fatalf("SAML 会话载荷异常: %d %s", sr.Code, sr.Body.String())
	}
	team, err := auth.LoadTeam(e.usersPath)
	if err != nil || len(team) != 1 || team[0].Source != auth.TeamSourceSAML || !strings.HasPrefix(team[0].Subject, "https://idp.example.com|") {
		t.Fatalf("SAML 自动开通成员落盘异常: %v %+v", err, team)
	}

	// 4) 重放：新的登录（新 requestID）但复用同一断言 ID（重新签名）→ code=replay
	state2, reqID2, ck2 := startSAMLLogin(t, h)
	replayXML := buildSignedSAMLResponse(t, idp, time.Now(), reqID2, "_assert-1", "alice@example.com", "alice@example.com", "https://panel.example.com", acs, "https://idp.example.com")
	rp := postACS(replayXML, state2, ck2, teamNextIP())
	if rp.Code != http.StatusFound || !strings.Contains(rp.Header().Get("Location"), "code=replay") {
		t.Fatalf("断言重放应被拒绝（code=replay），实际 %d loc=%q", rp.Code, rp.Header().Get("Location"))
	}

	// 5) 未签名响应 → code=assertion
	state3, reqID3, ck3 := startSAMLLogin(t, h)
	unsigned := strings.Replace(buildSignedSAMLResponse(t, idp, time.Now(), reqID3, "_assert-3", "bob@example.com", "bob@example.com", "https://panel.example.com", acs, "https://idp.example.com"), "<ds:Signature", "<ds:SignatureX", 1)
	un := postACS(unsigned, state3, ck3, teamNextIP())
	if un.Code != http.StatusFound || !strings.Contains(un.Header().Get("Location"), "saml=error&code=assertion") {
		t.Fatalf("未签名响应应被拒绝（code=assertion），实际 %d loc=%q", un.Code, un.Header().Get("Location"))
	}

	// 6) 不允许重复使用同一 state：再次提交相同 state1 → state 错误
	again := postACS(respXML, state1, ck1, teamNextIP())
	if again.Code != http.StatusFound || !strings.Contains(again.Header().Get("Location"), "code=state") {
		t.Fatalf("state 应单次消费，实际 %d loc=%q", again.Code, again.Header().Get("Location"))
	}
	// 7) 关闭 SAML 后状态接口 enabled=false，登录端点 404
	teamReq(h, http.MethodPut, "/api/admin/saml", map[string]any{"enabled": false}, nil, false, adminHdr)
	if w := teamReq(h, http.MethodGet, "/api/auth/saml/login", nil, nil, false, nil); w.Code != http.StatusNotFound {
		t.Fatalf("关闭后 SAML 登录端点应 404，实际 %d", w.Code)
	}
}
