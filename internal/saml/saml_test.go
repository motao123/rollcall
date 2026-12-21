package saml

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"math/big"
	"strings"
	"testing"
	"time"
)

// TestCanonicalizeExclusive 用人工推导的期望输出校验 Exclusive C14N：
// 默认命名空间 + 前缀排序（默认在前、其后字典序）、属性排序（无前缀在前，
// 其余按命名空间 URI 再按本地名）、文本转义。
func TestCanonicalizeExclusive(t *testing.T) {
	in := `<doc xmlns:b="urn:b" xmlns:a="urn:a" xmlns="urn:def" b:x="1" a:y="2" z="3">` +
		`<child b:k="v">text &amp; &lt;x&gt;</child></doc>`
	root, err := Parse([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	got := string(Canonicalize(root, true, nil))
	want := `<doc xmlns="urn:def" xmlns:a="urn:a" xmlns:b="urn:b" z="3" a:y="2" b:x="1">` +
		`<child b:k="v">text &amp; &lt;x&gt;</child></doc>`
	if got != want {
		t.Fatalf("exclusive C14N 不符:\n got: %s\nwant: %s", got, want)
	}
	// Inclusive C14N：根元素带全部命名空间（同样排序）
	inc := string(Canonicalize(root, false, nil))
	if !strings.HasPrefix(inc, `<doc xmlns="urn:def" xmlns:a="urn:a" xmlns:b="urn:b" z="3" a:y="2" b:x="1">`) {
		t.Fatalf("inclusive C14N 头部不符: %s", inc)
	}
}

func TestCanonicalizeAttrEscaping(t *testing.T) {
	in := `<a xmlns:x="urn:x" x:v="q&quot;w&#xA;e&#x9;r&amp;s">a&gt;b</a>`
	root, err := Parse([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	got := string(Canonicalize(root, true, nil))
	want := `<a xmlns:x="urn:x" x:v="q&quot;w&#xA;e&#x9;r&amp;s">a&gt;b</a>`
	if got != want {
		t.Fatalf("属性转义不符:\n got: %s\nwant: %s", got, want)
	}
}

func TestRejectDoctype(t *testing.T) {
	bad := `<!DOCTYPE foo [<!ENTITY xxe SYSTEM "file:///etc/passwd">]><samlp:Response xmlns:samlp="urn:oasis:names:tc:SAML:2.0:protocol"/>`
	if _, err := Parse([]byte(bad)); err == nil {
		t.Fatal("带 DOCTYPE 的 XML 应被拒绝")
	}
}

type testIdP struct {
	key  *rsa.PrivateKey
	cert *x509.Certificate
	pem  string
}

func newTestIdP(t *testing.T) *testIdP {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "test-idp"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pemStr := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	return &testIdP{key: key, cert: cert, pem: pemStr}
}

// signedResponse 构造带 Assertion 级签名的 SAMLResponse（签名算法参数化）。
func signedResponse(t *testing.T, idp *testIdP, now time.Time, sigAlg, digestAlg string, mutate func(string) string) string {
	t.Helper()
	const reqID = "_req-1"
	const spEntity = "https://panel.example.com"
	const acs = "https://panel.example.com/api/auth/saml/acs"
	issue := now.UTC().Format(time.RFC3339)
	notBefore := now.Add(-time.Minute).UTC().Format(time.RFC3339)
	notAfter := now.Add(5 * time.Minute).UTC().Format(time.RFC3339)
	head := `<samlp:Response xmlns:samlp="urn:oasis:names:tc:SAML:2.0:protocol" ID="resp-1" Version="2.0" IssueInstant="` + issue + `">` +
		`<samlp:Status><samlp:StatusCode Value="urn:oasis:names:tc:SAML:2.0:status:Success"/></samlp:Status>` +
		`<saml:Assertion xmlns:saml="urn:oasis:names:tc:SAML:2.0:assertion" ID="assert-1" Version="2.0" IssueInstant="` + issue + `">` +
		`<saml:Issuer>https://idp.example.com</saml:Issuer>` +
		`<saml:Subject><saml:NameID Format="urn:oasis:names:tc:SAML:1.1:nameid-format:emailAddress">alice@example.com</saml:NameID>` +
		`<saml:SubjectConfirmation Method="urn:oasis:names:tc:SAML:2.0:cm:bearer">` +
		`<saml:SubjectConfirmationData Recipient="` + acs + `" NotOnOrAfter="` + notAfter + `" InResponseTo="` + reqID + `"/></saml:SubjectConfirmation></saml:Subject>` +
		`<saml:Conditions NotBefore="` + notBefore + `" NotOnOrAfter="` + notAfter + `">` +
		`<saml:AudienceRestriction><saml:Audience>` + spEntity + `</saml:Audience></saml:AudienceRestriction></saml:Conditions>` +
		`<saml:AttributeStatement><saml:Attribute Name="displayName"><saml:AttributeValue>Alice</saml:AttributeValue></saml:Attribute>` +
		`<saml:Attribute Name="email"><saml:AttributeValue>alice@example.com</saml:AttributeValue></saml:Attribute></saml:AttributeStatement>` +
		`</saml:Assertion></samlp:Response>`

	// 先解析出 Assertion，按 enveloped + exc-c14n 计算摘要（等价于真实 IdP 对规范化结果的摘要）。
	doc, err := Parse([]byte(head))
	if err != nil {
		t.Fatal(err)
	}
	assertion := doc.FindByLocal(NsAssertion, "Assertion")
	canonAssertion := canonicalize(assertion, c14nOpts{exclusive: true})

	dh, _, err := newHash(digestAlg)
	if err != nil {
		t.Fatal(err)
	}
	dh.Write(canonAssertion)
	digest := base64.StdEncoding.EncodeToString(dh.Sum(nil))

	signedInfo := `<ds:SignedInfo xmlns:ds="` + NsDsig + `">` +
		`<ds:CanonicalizationMethod Algorithm="` + algExcC14N + `"/>` +
		`<ds:SignatureMethod Algorithm="` + sigAlg + `"/>` +
		`<ds:Reference URI="#assert-1">` +
		`<ds:Transforms><ds:Transform Algorithm="` + algEnveloped + `"/><ds:Transform Algorithm="` + algExcC14N + `"><ec:InclusiveNamespaces xmlns:ec="` + algExcC14N + `" PrefixList="saml"/></ds:Transform></ds:Transforms>` +
		`<ds:DigestMethod Algorithm="` + digestAlg + `"/><ds:DigestValue>` + digest + `</ds:DigestValue>` +
		`</ds:Reference></ds:SignedInfo>`

	siNode, err := Parse([]byte(signedInfo))
	if err != nil {
		t.Fatal(err)
	}
	canonSI := canonicalize(siNode, c14nOpts{exclusive: true})
	hh := sha256.New()
	hh.Write(canonSI)
	sig, err := rsa.SignPKCS1v15(rand.Reader, idp.key, crypto.SHA256, hh.Sum(nil))
	if err != nil {
		t.Fatalf("签名失败: %v", err)
	}
	signature := `<ds:Signature xmlns:ds="` + NsDsig + `">` + signedInfo +
		`<ds:SignatureValue>` + base64.StdEncoding.EncodeToString(sig) + `</ds:SignatureValue>` + `</ds:Signature>`

	// 把签名插入 Assertion 末尾（enveloped）。
	out := strings.Replace(head, `</saml:Assertion>`, signature+`</saml:Assertion>`, 1)
	if mutate != nil {
		out = mutate(out)
	}
	return out
}

func TestVerifyResponseRSA(t *testing.T) {
	idp := newTestIdP(t)
	t.Cleanup(func() { _ = idp })
	now := time.Now()
	raw := signedResponse(t, idp, now, algRSA256, algDigestSHA256, nil)
	opts := VerifyOptions{
		Now: now, RequestID: "_req-1", Recipient: "https://panel.example.com/api/auth/saml/acs",
		Audience: "https://panel.example.com", ExpectedIssuer: "https://idp.example.com",
	}
	a, err := VerifyResponse([]byte(raw), idp.cert, opts)
	if err != nil {
		t.Fatalf("合法响应应校验通过: %v", err)
	}
	if a.Email != "alice@example.com" || a.Username != "" || a.Attributes["displayName"] != "Alice" || a.NameID != "alice@example.com" || a.ID != "assert-1" {
		t.Fatalf("断言字段异常: %+v", a)
	}

	// 篡改断言内容 → 摘要不匹配
	tampered := strings.Replace(raw, "alice@example.com</saml:AttributeValue>", "evil@example.com</saml:AttributeValue>", 1)
	if _, err := VerifyResponse([]byte(tampered), idp.cert, opts); err == nil {
		t.Fatal("篡改后的响应应被拒绝")
	}
	// 用另一张证书验证 → 签名失败
	other := newTestIdP(t)
	if _, err := VerifyResponse([]byte(raw), other.cert, opts); err == nil {
		t.Fatal("错误证书应校验失败")
	}
	// InResponseTo 不匹配
	badOpts := opts
	badOpts.RequestID = "_other"
	if _, err := VerifyResponse([]byte(raw), idp.cert, badOpts); err == nil {
		t.Fatal("InResponseTo 不匹配应被拒绝")
	}
	// Audience 不匹配
	badOpts = opts
	badOpts.Audience = "https://evil.example.com"
	if _, err := VerifyResponse([]byte(raw), idp.cert, badOpts); err == nil {
		t.Fatal("Audience 不匹配应被拒绝")
	}
	// 过期（now 晚于 NotOnOrAfter+skew）
	badOpts = opts
	badOpts.Now = now.Add(10 * time.Minute)
	if _, err := VerifyResponse([]byte(raw), idp.cert, badOpts); err == nil {
		t.Fatal("过期断言应被拒绝")
	}
	// 未签名响应（去掉 Signature）→ 拒绝
	unsigned := strings.Replace(raw, `<ds:Signature`, `<ds:SignatureX`, 1)
	if _, err := VerifyResponse([]byte(unsigned), idp.cert, opts); err == nil {
		t.Fatal("未签名响应应被拒绝")
	}
}

func TestParseCertificateAndAuthnRequest(t *testing.T) {
	idp := newTestIdP(t)
	c1, err := ParseCertificate(idp.pem)
	if err != nil || c1.SerialNumber.Cmp(idp.cert.SerialNumber) != 0 {
		t.Fatalf("PEM 证书解析失败: %v", err)
	}
	// 裸 base64 DER 也接受
	c2, err := ParseCertificate(base64.StdEncoding.EncodeToString(idp.cert.Raw))
	if err != nil || c2.SerialNumber.Cmp(idp.cert.SerialNumber) != 0 {
		t.Fatalf("base64 DER 证书解析失败: %v", err)
	}
	if _, err := ParseCertificate("not a cert"); err == nil {
		t.Fatal("非法证书应报错")
	}

	reqID, err := NewRequestID()
	if err != nil || !strings.HasPrefix(reqID, "_") || len(reqID) < 20 {
		t.Fatalf("请求 ID 异常: %q %v", reqID, err)
	}
	enc, body, err := BuildAuthnRequest("_abc", "2026-12-21T10:00:00Z", "https://idp.example.com/sso", "https://panel.example.com/api/auth/saml/acs", "https://panel.example.com", true)
	if err != nil || enc == "" || !strings.Contains(body, "AuthnRequest") || !strings.Contains(body, "ForceAuthn=\"true\"") {
		t.Fatalf("AuthnRequest 构造异常: %v %s", err, body)
	}
	u, err := RedirectURL("https://idp.example.com/sso?existing=1", enc, "state-1")
	if err != nil || !strings.Contains(u, "SAMLRequest=") || !strings.Contains(u, "RelayState=state-1") || !strings.Contains(u, "existing=1") {
		t.Fatalf("RedirectURL 异常: %v %s", err, u)
	}
}
