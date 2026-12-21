package oidc

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func b64u(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func rsaJWKS(t *testing.T, kid string, pub *rsa.PublicKey) []byte {
	t.Helper()
	n := b64u(pub.N.Bytes())
	e := b64u(big.NewInt(int64(pub.E)).Bytes())
	raw, _ := json.Marshal(map[string]any{"keys": []map[string]any{
		{"kty": "RSA", "kid": kid, "use": "sig", "alg": "RS256", "n": n, "e": e},
	}})
	return raw
}

func ecJWKS(t *testing.T, kid, crv string, pub *ecdsa.PublicKey) []byte {
	t.Helper()
	size := (pub.Curve.Params().BitSize + 7) / 8
	// 公开密钥未压缩编码：0x04 || X || Y（定长 size 字节）。
	rawBytes, err := pub.Bytes()
	if err != nil || len(rawBytes) != 1+2*size {
		t.Fatalf("非预期的 EC 公钥编码长度: %d", len(rawBytes))
	}
	raw, _ := json.Marshal(map[string]any{"keys": []map[string]any{
		{"kty": "EC", "kid": kid, "use": "sig", "crv": crv, "x": b64u(rawBytes[1 : 1+size]), "y": b64u(rawBytes[1+size:])},
	}})
	return raw
}

// signToken 用指定算法签发测试用 JWT（只用于测试，不参与生产代码）。
func signToken(t *testing.T, alg string, key any, kid string, claims map[string]any) string {
	t.Helper()
	hdr, _ := json.Marshal(map[string]any{"alg": alg, "kid": kid, "typ": "JWT"})
	pl, _ := json.Marshal(claims)
	input := b64u(hdr) + "." + b64u(pl)
	var sig []byte
	var err error
	switch alg {
	case "RS256", "RS384", "RS512":
		priv := key.(*rsa.PrivateKey)
		h := map[string]crypto.Hash{"RS256": crypto.SHA256, "RS384": crypto.SHA384, "RS512": crypto.SHA512}[alg]
		sum := hashFor(h, []byte(input))
		sig, err = rsa.SignPKCS1v15(rand.Reader, priv, h, sum)
	case "PS256":
		priv := key.(*rsa.PrivateKey)
		sum := hashFor(crypto.SHA256, []byte(input))
		sig, err = rsa.SignPSS(rand.Reader, priv, crypto.SHA256, sum, &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash})
	case "ES256":
		priv := key.(*ecdsa.PrivateKey)
		sum := hashFor(crypto.SHA256, []byte(input))
		r, s, e := ecdsa.Sign(rand.Reader, priv, sum)
		err = e
		if err == nil {
			size := (priv.Curve.Params().BitSize + 7) / 8
			sig = make([]byte, 2*size)
			r.FillBytes(sig[:size])
			s.FillBytes(sig[size:])
		}
	case "HS256":
		// 测试用：HMAC 非法算法，只需产出形状合法的三段式即可。
		sum := sha256.Sum256([]byte(input))
		sig = sum[:]
	}
	if err != nil {
		t.Fatalf("签发测试令牌失败: %v", err)
	}
	return input + "." + b64u(sig)
}

func baseClaims(now time.Time) map[string]any {
	return map[string]any{
		"iss": "https://idp.example.com", "sub": "user-123", "aud": "rollcall-client",
		"exp": now.Add(time.Hour).Unix(), "iat": now.Unix(), "nonce": "n-1",
		"email": "Alice@Example.com", "email_verified": true, "preferred_username": "alice", "name": "Alice",
	}
}

func TestNormalizeIssuerAndEndpointURL(t *testing.T) {
	ok := map[string]string{
		"https://idp.example.com":                "https://idp.example.com",
		" https://idp.example.com/realms/main/ ": "https://idp.example.com/realms/main",
		"http://127.0.0.1:19099":                 "http://127.0.0.1:19099",
		"http://localhost:8080/idp":              "http://localhost:8080/idp",
		"http://[::1]:9000":                      "http://[::1]:9000",
	}
	for in, want := range ok {
		got, err := NormalizeIssuer(in)
		if err != nil || got != want {
			t.Errorf("NormalizeIssuer(%q) = %q, %v；期望 %q", in, got, err, want)
		}
	}
	bad := []string{
		"", "not a url", "ftp://idp.example.com", "http://idp.example.com",
		"https://user:pass@idp.example.com", "https://idp.example.com?x=1", "https://idp.example.com#f",
	}
	for _, in := range bad {
		if got, err := NormalizeIssuer(in); err == nil {
			t.Errorf("NormalizeIssuer(%q) 应失败，得到 %q", in, got)
		}
	}
	if err := ValidateEndpointURL("https://idp.example.com/token?a=1"); err != nil {
		t.Errorf("带查询串的 https 端点应允许: %v", err)
	}
	for _, in := range []string{"", "http://idp.example.com/jwks", "https://u:p@idp.example.com/x", "javascript:alert(1)", "https://idp.example.com/x#frag"} {
		if err := ValidateEndpointURL(in); err == nil {
			t.Errorf("ValidateEndpointURL(%q) 应失败", in)
		}
	}
}

func TestDiscover(t *testing.T) {
	var mode string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/.well-known/openid-configuration" {
			http.NotFound(w, r)
			return
		}
		base := "http://" + r.Host
		doc := map[string]any{
			"issuer":                                base,
			"authorization_endpoint":                base + "/authorize",
			"token_endpoint":                        base + "/token",
			"jwks_uri":                              base + "/jwks",
			"token_endpoint_auth_methods_supported": []string{"client_secret_basic", "client_secret_post"},
		}
		switch mode {
		case "issuer-mismatch":
			doc["issuer"] = "https://other.example.com"
		case "missing-jwks":
			delete(doc, "jwks_uri")
		case "bad-token-url":
			doc["token_endpoint"] = "http://evil.example.com/token"
		case "500":
			w.WriteHeader(500)
			return
		case "bad-json":
			_, _ = w.Write([]byte("{oops"))
			return
		}
		_ = json.NewEncoder(w).Encode(doc)
	}))
	defer srv.Close()

	p, err := Discover(context.Background(), srv.Client(), srv.URL+"/")
	if err != nil {
		t.Fatalf("合法发现文档应通过: %v", err)
	}
	if p.Issuer != srv.URL || p.TokenEndpoint != srv.URL+"/token" || p.JWKSURI != srv.URL+"/jwks" {
		t.Fatalf("发现结果异常: %+v", p)
	}
	if p.TokenAuthMethod() != "client_secret_post" {
		t.Fatalf("同时支持 basic 与 post 时应默认 post: %s", p.TokenAuthMethod())
	}
	p.TokenEndpointAuthMethods = []string{"client_secret_basic"}
	if p.TokenAuthMethod() != "client_secret_basic" {
		t.Fatalf("仅支持 basic 时应选 basic")
	}
	p.TokenEndpointAuthMethods = nil
	if p.TokenAuthMethod() != "client_secret_post" {
		t.Fatalf("未声明认证方式时应默认 post")
	}

	for _, m := range []string{"issuer-mismatch", "missing-jwks", "bad-token-url", "500", "bad-json"} {
		mode = m
		if _, err := Discover(context.Background(), srv.Client(), srv.URL); err == nil {
			t.Errorf("发现文档异常（%s）时不应通过", m)
		}
	}
	if _, err := Discover(context.Background(), srv.Client(), "https://127.0.0.1:1"); err == nil {
		t.Error("不可达的 issuer 应返回错误")
	}
}

func TestRS256VerifyAndClaims(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	jwks, err := ParseJWKS(rsaJWKS(t, "k1", &key.PublicKey))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	tok := signToken(t, "RS256", key, "k1", baseClaims(now))
	c, err := VerifyIDToken(tok, jwks, "https://idp.example.com/", "rollcall-client", "n-1", now)
	if err != nil {
		t.Fatalf("合法令牌应通过: %v", err)
	}
	if c.Subject != "user-123" || c.Email != "Alice@Example.com" || !c.EmailVerified ||
		c.PreferredUsername != "alice" || c.Name != "Alice" || len(c.Audience) != 1 || c.Audience[0] != "rollcall-client" {
		t.Fatalf("声明解析异常: %+v", c)
	}

	// aud 为数组 / email_verified 为字符串 "true" / 无 kid 时用唯一密钥
	claims := baseClaims(now)
	claims["aud"] = []string{"other", "rollcall-client"}
	claims["email_verified"] = "true"
	noKid := signToken(t, "RS256", key, "", claims)
	c, err = VerifyIDToken(noKid, jwks, "https://idp.example.com", "rollcall-client", "n-1", now)
	if err != nil || !c.EmailVerified || len(c.Audience) != 2 {
		t.Fatalf("数组 aud / 字符串 email_verified 应支持: %+v, %v", c, err)
	}

	// 篡改载荷 / 改动签名 / 错误 kid
	parts := strings.Split(tok, ".")
	tampered := parts[0] + "." + b64u([]byte(`{"iss":"https://idp.example.com","sub":"admin","aud":"rollcall-client","exp":9999999999}`)) + "." + parts[2]
	if _, err := VerifyIDToken(tampered, jwks, "https://idp.example.com", "rollcall-client", "n-1", now); err == nil {
		t.Error("篡改载荷必须失败")
	}
	badSig := parts[0] + "." + parts[1] + "." + b64u([]byte("not-a-signature"))
	if _, err := VerifyIDToken(badSig, jwks, "https://idp.example.com", "rollcall-client", "n-1", now); err == nil {
		t.Error("无效签名必须失败")
	}
	unknownKid := signToken(t, "RS256", key, "other-kid", baseClaims(now))
	if _, err := VerifyIDToken(unknownKid, jwks, "https://idp.example.com", "rollcall-client", "n-1", now); !errors.Is(err, ErrUnknownKey) {
		t.Errorf("未知 kid 应返回 ErrUnknownKey，实际 %v", err)
	}
	// 未提供 kid 且密钥不匹配 → 也归为 ErrUnknownKey（触发刷新 JWKS）
	otherKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	if _, err := VerifyIDToken(signToken(t, "RS256", otherKey, "", baseClaims(now)), jwks, "https://idp.example.com", "rollcall-client", "n-1", now); !errors.Is(err, ErrUnknownKey) {
		t.Errorf("无 kid 且密钥不匹配应返回 ErrUnknownKey，实际 %v", err)
	}
	if _, err := VerifyIDToken(tok, nil, "https://idp.example.com", "rollcall-client", "n-1", now); err == nil {
		t.Error("空 JWKS 必须失败")
	}
}

func TestVerifyRejectsClaimMismatches(t *testing.T) {
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	jwks, _ := ParseJWKS(rsaJWKS(t, "k1", &key.PublicKey))
	now := time.Now()
	mutate := []struct {
		name string
		fn   func(map[string]any)
	}{
		{"nonce", func(c map[string]any) { c["nonce"] = "other" }},
		{"aud", func(c map[string]any) { c["aud"] = "someone-else" }},
		{"aud-missing", func(c map[string]any) { delete(c, "aud") }},
		{"iss", func(c map[string]any) { c["iss"] = "https://evil.example.com" }},
		{"sub-missing", func(c map[string]any) { c["sub"] = "" }},
		{"expired", func(c map[string]any) { c["exp"] = now.Add(-2 * time.Minute).Unix() }},
		{"exp-missing", func(c map[string]any) { delete(c, "exp") }},
		{"nbf-future", func(c map[string]any) { c["nbf"] = now.Add(5 * time.Minute).Unix() }},
	}
	for _, m := range mutate {
		c := baseClaims(now)
		m.fn(c)
		if _, err := VerifyIDToken(signToken(t, "RS256", key, "k1", c), jwks, "https://idp.example.com", "rollcall-client", "n-1", now); err == nil {
			t.Errorf("%s 不匹配时必须失败", m.name)
		}
	}
	// 边界：过期 30 秒（在 60 秒时钟偏差内）仍接受；过期 120 秒拒绝
	c := baseClaims(now)
	c["exp"] = now.Add(-30 * time.Second).Unix()
	if _, err := VerifyIDToken(signToken(t, "RS256", key, "k1", c), jwks, "https://idp.example.com", "rollcall-client", "n-1", now); err != nil {
		t.Errorf("时钟偏差内的轻微过期应接受: %v", err)
	}
	if _, err := VerifyIDToken(signToken(t, "RS256", key, "k1", baseClaims(now)), jwks, "https://idp.example.com", "rollcall-client", "", now); err != nil {
		t.Errorf("未要求 nonce 时不校验 nonce: %v", err)
	}
}

func TestUnsupportedAlgorithms(t *testing.T) {
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	jwks, _ := ParseJWKS(rsaJWKS(t, "k1", &key.PublicKey))
	now := time.Now()
	// alg=none：手写三段式
	hdr := b64u([]byte(`{"alg":"none","typ":"JWT"}`))
	pl := b64u([]byte(`{"iss":"https://idp.example.com","sub":"x","aud":"rollcall-client","exp":9999999999}`))
	if _, err := VerifyIDToken(hdr+"."+pl+".", jwks, "https://idp.example.com", "rollcall-client", "", now); err == nil {
		t.Error("alg=none 必须拒绝")
	}
	hs := signToken(t, "HS256", key, "k1", baseClaims(now))
	if _, err := VerifyIDToken(hs, jwks, "https://idp.example.com", "rollcall-client", "n-1", now); err == nil {
		t.Error("HS256 必须拒绝")
	}
	// 格式错误
	for _, bad := range []string{"", "a.b", "a.b.c.d", "!!!.e30.sig"} {
		if _, err := VerifyIDToken(bad, jwks, "https://idp.example.com", "rollcall-client", "", now); err == nil {
			t.Errorf("格式错误的令牌 %q 应失败", bad)
		}
	}
}

func TestES256AndPS256(t *testing.T) {
	now := time.Now()
	ecKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	ecJ, err := ParseJWKS(ecJWKS(t, "ec1", "P-256", &ecKey.PublicKey))
	if err != nil {
		t.Fatalf("EC JWKS 应可解析: %v", err)
	}
	c, err := VerifyIDToken(signToken(t, "ES256", ecKey, "ec1", baseClaims(now)), ecJ, "https://idp.example.com", "rollcall-client", "n-1", now)
	if err != nil || c.Subject != "user-123" {
		t.Fatalf("ES256 应通过: %+v, %v", c, err)
	}
	rsaKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	if _, err := VerifyIDToken(signToken(t, "ES256", ecKey, "ec1", baseClaims(now)), ecJ, "https://idp.example.com", "rollcall-client", "n-1", now); err != nil {
		t.Fatalf("重复验证应仍通过: %v", err)
	}
	// RS256 用 EC 密钥签发（alg 与密钥类型不符）
	rsaJ, _ := ParseJWKS(rsaJWKS(t, "k1", &rsaKey.PublicKey))
	if _, err := VerifyIDToken(signToken(t, "PS256", rsaKey, "k1", baseClaims(now)), rsaJ, "https://idp.example.com", "rollcall-client", "n-1", now); err != nil {
		t.Fatalf("PS256 应通过: %v", err)
	}
	if _, err := VerifyIDToken(signToken(t, "RS256", rsaKey, "k1", baseClaims(now)), ecJ, "https://idp.example.com", "rollcall-client", "n-1", now); err == nil {
		t.Error("密钥类型与算法不符必须失败")
	}
	// ECDSA 签名长度不对
	parts := strings.Split(signToken(t, "ES256", ecKey, "ec1", baseClaims(now)), ".")
	if _, err := VerifyIDToken(parts[0]+"."+parts[1]+"."+b64u([]byte("short")), ecJ, "https://idp.example.com", "rollcall-client", "n-1", now); err == nil {
		t.Error("ECDSA 签名长度错误必须失败")
	}
}

func TestParseJWKSRejections(t *testing.T) {
	if _, err := ParseJWKS([]byte("{")); err == nil {
		t.Error("非法 JSON 应失败")
	}
	if _, err := ParseJWKS([]byte(`{"keys":[]}`)); err == nil {
		t.Error("空 JWKS 应失败")
	}
	// 弱 RSA 密钥（512 位）与加密用途密钥都被跳过
	weak, _ := rsa.GenerateKey(rand.Reader, 1024)
	raw, _ := json.Marshal(map[string]any{"keys": []map[string]any{
		{"kty": "RSA", "kid": "weak", "n": b64u(weak.PublicKey.N.Bytes()), "e": b64u(big.NewInt(int64(weak.PublicKey.E)).Bytes())},
		{"kty": "RSA", "kid": "enc", "use": "enc", "n": b64u(weak.PublicKey.N.Bytes()), "e": b64u(big.NewInt(int64(weak.PublicKey.E)).Bytes())},
		{"kty": "oct", "kid": "sym", "k": "AAAA"},
		{"kty": "EC", "kid": "badpoint", "crv": "P-256", "x": b64u([]byte{1}), "y": b64u([]byte{2})},
	}})
	if _, err := ParseJWKS(raw); err == nil {
		t.Error("没有可用密钥的 JWKS 应失败")
	}
	// 1024 位 RSA（低于 2048）也拒绝
	small, _ := rsa.GenerateKey(rand.Reader, 1024)
	if _, err := ParseJWKS([]byte(rsaJWKS(t, "k", &small.PublicKey))); err == nil {
		t.Error("1024 位 RSA 应被拒绝")
	}
	// 合法 EC 与非法条目混合时保留合法项
	ecKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	ecBytes, _ := ecKey.PublicKey.Bytes()
	mixed, _ := json.Marshal(map[string]any{"keys": []map[string]any{
		{"kty": "oct", "kid": "sym", "k": "AAAA"},
		{"kty": "EC", "kid": "ec1", "use": "sig", "crv": "P-256",
			"x": b64u(ecBytes[1:33]), "y": b64u(ecBytes[33:65])},
	}})
	j, err := ParseJWKS(mixed)
	if err != nil || len(j.Keys) != 1 || j.Keys[0].Kid != "ec1" {
		t.Fatalf("混合 JWKS 应只保留合法 EC 密钥: %+v, %v", j, err)
	}
}

func TestPKCE(t *testing.T) {
	v1, c1, err := NewPKCE()
	if err != nil {
		t.Fatal(err)
	}
	if len(v1) < 43 || len(v1) > 128 {
		t.Fatalf("verifier 长度不合规: %d", len(v1))
	}
	if c1 != ChallengeS256(v1) {
		t.Fatal("challenge 应为 S256(verifier)")
	}
	v2, c2, _ := NewPKCE()
	if v1 == v2 || c1 == c2 {
		t.Fatal("两次 PKCE 不应相同")
	}
}
