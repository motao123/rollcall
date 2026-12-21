// Package oidc 实现 OpenID Connect 依赖方（Relying Party）所需的最小协议零件：
// 服务发现、JWKS 解析、ID Token（JWT）签名校验与 PKCE。
//
// 只依赖标准库，不引入外部 SDK；覆盖授权码流程（authorization code + PKCE）
// 与 RS*/PS*/ES* 签名的 ID Token 校验。不支持的算法（含 none 与 HS*）一律拒绝。
package oidc

import (
	"context"
	"crypto"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// ClockSkew 是校验 exp / nbf 时允许的时钟偏差。
	ClockSkew = 60 * time.Second
	// maxBodyBytes 是发现文档 / JWKS / 令牌响应的读取上限。
	maxBodyBytes = 1 << 20
)

// ErrUnknownKey 表示 ID Token 使用的签名密钥不在当前 JWKS 中
// （通常意味着提供方轮换了密钥，调用方应刷新一次 JWKS 后重试）。
var ErrUnknownKey = errors.New("id_token 使用了未知的签名密钥")

// HTTPClient 是 Discover / FetchJWKS 需要的最小客户端接口。
type HTTPClient interface {
	Do(*http.Request) (*http.Response, error)
}

// Provider 是 OIDC 发现文档中本实现关心的字段。
type Provider struct {
	Issuer                   string   `json:"issuer"`
	AuthorizationEndpoint    string   `json:"authorization_endpoint"`
	TokenEndpoint            string   `json:"token_endpoint"`
	JWKSURI                  string   `json:"jwks_uri"`
	UserinfoEndpoint         string   `json:"userinfo_endpoint,omitempty"`
	ScopesSupported          []string `json:"scopes_supported,omitempty"`
	TokenEndpointAuthMethods []string `json:"token_endpoint_auth_methods_supported,omitempty"`
	IDTokenAlgs              []string `json:"id_token_signing_alg_values_supported,omitempty"`
}

// TokenAuthMethod 返回令牌端点应使用的客户端认证方式：
// 仅当提供方声明支持 client_secret_basic 且未声明 client_secret_post 时用 Basic，
// 其余情况（含未声明）默认 client_secret_post。
func (p *Provider) TokenAuthMethod() string {
	hasBasic, hasPost := false, false
	for _, m := range p.TokenEndpointAuthMethods {
		switch strings.TrimSpace(m) {
		case "client_secret_basic":
			hasBasic = true
		case "client_secret_post":
			hasPost = true
		}
	}
	if hasBasic && !hasPost {
		return "client_secret_basic"
	}
	return "client_secret_post"
}

// NormalizeIssuer 归一化并校验 Issuer URL：仅 https（回环地址允许 http 调试）、
// 不允许查询串 / 片段 / 用户信息，去掉末尾斜杠。
func NormalizeIssuer(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("issuer 不能为空")
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", errors.New("issuer 不是合法的 URL")
	}
	if err := validateSchemeHost(u); err != nil {
		return "", err
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("issuer 不能包含用户信息、查询串或片段")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	return u.String(), nil
}

// ValidateEndpointURL 校验提供方下发的端点 URL（授权 / 令牌 / JWKS）：
// 仅 https（回环地址允许 http），不允许用户信息与片段。
func ValidateEndpointURL(raw string) error {
	s := strings.TrimSpace(raw)
	if s == "" {
		return errors.New("URL 为空")
	}
	u, err := url.Parse(s)
	if err != nil {
		return errors.New("不是合法的 URL")
	}
	if err := validateSchemeHost(u); err != nil {
		return err
	}
	if u.User != nil {
		return errors.New("不能包含用户信息")
	}
	if u.Fragment != "" {
		return errors.New("不能包含片段")
	}
	return nil
}

func validateSchemeHost(u *url.URL) error {
	if u.Hostname() == "" {
		return errors.New("缺少主机名")
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return nil
	case "http":
		if !isLoopbackHost(u.Hostname()) {
			return errors.New("仅支持 HTTPS（本机回环地址可使用 HTTP 调试）")
		}
		return nil
	default:
		return errors.New("仅支持 http / https 协议")
	}
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Discover 拉取 <issuer>/.well-known/openid-configuration 并校验必需端点与 issuer 一致性。
func Discover(ctx context.Context, hc HTTPClient, issuer string) (*Provider, error) {
	norm, err := NormalizeIssuer(issuer)
	if err != nil {
		return nil, err
	}
	var p Provider
	if err := getJSON(ctx, hc, norm+"/.well-known/openid-configuration", &p, "OpenID 发现文档"); err != nil {
		return nil, err
	}
	if _, err := NormalizeIssuer(p.Issuer); err != nil {
		return nil, fmt.Errorf("提供方返回的 issuer 无效: %w", err)
	}
	if !strings.EqualFold(strings.TrimRight(p.Issuer, "/"), norm) {
		return nil, fmt.Errorf("提供方 issuer（%s）与配置的 Issuer 不一致", p.Issuer)
	}
	endpoints := []struct{ name, raw string }{
		{"authorization_endpoint", p.AuthorizationEndpoint},
		{"token_endpoint", p.TokenEndpoint},
		{"jwks_uri", p.JWKSURI},
	}
	for _, ep := range endpoints {
		if err := ValidateEndpointURL(ep.raw); err != nil {
			return nil, fmt.Errorf("提供方的 %s 无效: %w", ep.name, err)
		}
	}
	return &p, nil
}

// FetchJWKS 拉取并解析 JWKS。
func FetchJWKS(ctx context.Context, hc HTTPClient, jwksURL string) (*JWKS, error) {
	if err := ValidateEndpointURL(jwksURL); err != nil {
		return nil, fmt.Errorf("jwks_uri 无效: %w", err)
	}
	var raw json.RawMessage
	if err := getJSON(ctx, hc, jwksURL, &raw, "JWKS"); err != nil {
		return nil, err
	}
	return ParseJWKS(raw)
}

func getJSON(ctx context.Context, hc HTTPClient, rawURL string, out any, what string) error {
	if hc == nil {
		return errors.New("未配置 HTTP 客户端")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("请求%s失败: %w", what, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("获取%s失败: HTTP %d", what, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil {
		return fmt.Errorf("读取%s失败: %w", what, err)
	}
	if len(body) > maxBodyBytes {
		return fmt.Errorf("%s超过 1MB 上限", what)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("%s不是合法 JSON: %w", what, err)
	}
	return nil
}

// ---------- JWKS ----------

type jwkJSON struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	N   string `json:"n"`
	E   string `json:"e"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

type jwksJSON struct {
	Keys []jwkJSON `json:"keys"`
}

// Key 是一把可用于验签的公钥。
type Key struct {
	Kid string
	Alg string
	Use string
	pub any // *rsa.PublicKey 或 *ecdsa.PublicKey
}

// JWKS 是提供方当前发布的签名密钥集合。
type JWKS struct {
	Keys []Key
}

// ParseJWKS 解析 JWKS：只保留可用的 RSA / EC 签名密钥（无法解析或不支持的密钥跳过）。
func ParseJWKS(raw []byte) (*JWKS, error) {
	var doc jwksJSON
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("JWKS 不是合法 JSON: %w", err)
	}
	out := &JWKS{}
	for _, k := range doc.Keys {
		if k.Use != "" && k.Use != "sig" {
			continue
		}
		key, ok := parseJWK(k)
		if !ok {
			continue
		}
		out.Keys = append(out.Keys, key)
	}
	if len(out.Keys) == 0 {
		return nil, errors.New("JWKS 中没有可用的签名密钥")
	}
	return out, nil
}

func parseJWK(k jwkJSON) (Key, bool) {
	key := Key{Kid: strings.TrimSpace(k.Kid), Alg: strings.TrimSpace(k.Alg), Use: strings.TrimSpace(k.Use)}
	switch k.Kty {
	case "RSA":
		nb, err := base64.RawURLEncoding.DecodeString(k.N)
		if err != nil {
			return key, false
		}
		eb, err := base64.RawURLEncoding.DecodeString(k.E)
		if err != nil || len(eb) == 0 || len(eb) > 8 {
			return key, false
		}
		n := new(big.Int).SetBytes(nb)
		if n.BitLen() < 2048 {
			// 2048 位以下视为弱密钥直接拒绝。
			return key, false
		}
		e := 0
		for _, b := range eb {
			e = e<<8 | int(b)
		}
		if e < 3 || e > 1<<31-1 {
			return key, false
		}
		key.pub = &rsa.PublicKey{N: n, E: e}
		return key, true
	case "EC":
		var curve elliptic.Curve
		var ecdhCurve ecdh.Curve
		switch k.Crv {
		case "P-256":
			curve, ecdhCurve = elliptic.P256(), ecdh.P256()
		case "P-384":
			curve, ecdhCurve = elliptic.P384(), ecdh.P384()
		case "P-521":
			curve, ecdhCurve = elliptic.P521(), ecdh.P521()
		default:
			return key, false
		}
		xb, err := base64.RawURLEncoding.DecodeString(k.X)
		if err != nil {
			return key, false
		}
		yb, err := base64.RawURLEncoding.DecodeString(k.Y)
		if err != nil {
			return key, false
		}
		size := (curve.Params().BitSize + 7) / 8
		if len(xb) > size || len(yb) > size {
			return key, false
		}
		uncompressed := make([]byte, 1+2*size)
		uncompressed[0] = 4
		copy(uncompressed[1+size-len(xb):1+size], xb)
		copy(uncompressed[1+2*size-len(yb):], yb)
		// 用 crypto/ecdh 验证点确实在曲线上，再用标准库解析为 ecdsa 公钥
		// （Go 1.26 起不再直接读写 PublicKey.X / Y 字段）。
		if _, err := ecdhCurve.NewPublicKey(uncompressed); err != nil {
			return key, false
		}
		pub, err := ecdsa.ParseUncompressedPublicKey(curve, uncompressed)
		if err != nil {
			return key, false
		}
		key.pub = pub
		return key, true
	default:
		return key, false
	}
}

// ---------- JWT / ID Token ----------

// Claims 是校验通过后的 ID Token 声明（本实现关心的子集）。
type Claims struct {
	Issuer            string
	Subject           string
	Audience          []string
	ExpiresAt         time.Time
	NotBefore         time.Time
	IssuedAt          time.Time
	Nonce             string
	Email             string
	EmailVerified     bool
	PreferredUsername string
	Name              string
}

type jwtHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	Typ string `json:"typ"`
}

type sigAlg struct {
	hash crypto.Hash
	kty  string
	kind string
}

var supportedAlgs = map[string]sigAlg{
	"RS256": {crypto.SHA256, "RSA", "pkcs1v15"},
	"RS384": {crypto.SHA384, "RSA", "pkcs1v15"},
	"RS512": {crypto.SHA512, "RSA", "pkcs1v15"},
	"PS256": {crypto.SHA256, "RSA", "pss"},
	"PS384": {crypto.SHA384, "RSA", "pss"},
	"PS512": {crypto.SHA512, "RSA", "pss"},
	"ES256": {crypto.SHA256, "EC", "ecdsa"},
	"ES384": {crypto.SHA384, "EC", "ecdsa"},
	"ES512": {crypto.SHA512, "EC", "ecdsa"},
}

// VerifyIDToken 校验 ID Token 的签名与声明：
// 算法白名单（拒绝 none 与 HMAC）、签名、iss、aud、exp、nbf、nonce 与 sub。
// jwks 为 nil 或为空视为配置错误。
func VerifyIDToken(raw string, jwks *JWKS, wantIssuer, clientID, wantNonce string, now time.Time) (*Claims, error) {
	if jwks == nil || len(jwks.Keys) == 0 {
		return nil, errors.New("缺少签名密钥（JWKS 为空）")
	}
	parts := strings.Split(raw, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return nil, errors.New("id_token 格式无效")
	}
	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, errors.New("id_token 头部编码无效")
	}
	var hdr jwtHeader
	if err := json.Unmarshal(headerBytes, &hdr); err != nil {
		return nil, errors.New("id_token 头部不是合法 JSON")
	}
	alg := strings.TrimSpace(hdr.Alg)
	if alg == "" || strings.EqualFold(alg, "none") {
		return nil, errors.New("不接受 alg=none 的 id_token")
	}
	sa, ok := supportedAlgs[alg]
	if !ok {
		return nil, fmt.Errorf("不支持的 id_token 签名算法: %s", alg)
	}
	if hdr.Typ != "" && !strings.EqualFold(hdr.Typ, "JWT") {
		return nil, fmt.Errorf("不支持的 id_token 类型: %s", hdr.Typ)
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, errors.New("id_token 签名编码无效")
	}
	signingInput := parts[0] + "." + parts[1]
	digest := hashFor(sa.hash, []byte(signingInput))
	if digest == nil {
		return nil, errors.New("不支持的哈希算法")
	}

	// 候选密钥：按 kid 过滤；未提供 kid 时尝试全部密钥。
	var candidates []Key
	for _, k := range jwks.Keys {
		if hdr.Kid != "" && k.Kid != hdr.Kid {
			continue
		}
		candidates = append(candidates, k)
	}
	if len(candidates) == 0 {
		return nil, fmt.Errorf("%w: kid=%q", ErrUnknownKey, hdr.Kid)
	}
	verified := false
	for _, k := range candidates {
		if verifyWithKey(k, alg, sa, digest, sig) {
			verified = true
			break
		}
	}
	if !verified {
		// 未提供 kid 且签名不匹配：可能是密钥轮换，归为未知密钥让调用方刷新 JWKS 重试。
		if hdr.Kid == "" {
			return nil, fmt.Errorf("%w: 未匹配到签名密钥", ErrUnknownKey)
		}
		return nil, errors.New("id_token 签名校验失败")
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, errors.New("id_token 载荷编码无效")
	}
	claims, err := parseClaims(payloadBytes)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(strings.TrimRight(claims.Issuer, "/"), strings.TrimRight(wantIssuer, "/")) {
		return nil, errors.New("id_token 的 iss 与提供方不一致")
	}
	if !hasAudience(claims.Audience, clientID) {
		return nil, errors.New("id_token 的 aud 不包含当前 Client ID")
	}
	if claims.Subject == "" {
		return nil, errors.New("id_token 缺少 sub")
	}
	if claims.ExpiresAt.IsZero() {
		return nil, errors.New("id_token 缺少 exp")
	}
	if !now.Before(claims.ExpiresAt.Add(ClockSkew)) {
		return nil, errors.New("id_token 已过期")
	}
	if !claims.NotBefore.IsZero() && now.Add(ClockSkew).Before(claims.NotBefore) {
		return nil, errors.New("id_token 尚未生效")
	}
	if wantNonce != "" && claims.Nonce != wantNonce {
		return nil, errors.New("id_token 的 nonce 不匹配")
	}
	return claims, nil
}

func hashFor(h crypto.Hash, data []byte) []byte {
	switch h {
	case crypto.SHA256:
		s := sha256.Sum256(data)
		return s[:]
	case crypto.SHA384:
		s := sha512.Sum384(data)
		return s[:]
	case crypto.SHA512:
		s := sha512.Sum512(data)
		return s[:]
	}
	return nil
}

func verifyWithKey(k Key, alg string, sa sigAlg, digest, sig []byte) bool {
	switch sa.kind {
	case "pkcs1v15":
		pub, ok := k.pub.(*rsa.PublicKey)
		if !ok {
			return false
		}
		return rsa.VerifyPKCS1v15(pub, sa.hash, digest, sig) == nil
	case "pss":
		pub, ok := k.pub.(*rsa.PublicKey)
		if !ok {
			return false
		}
		return rsa.VerifyPSS(pub, sa.hash, digest, sig, &rsa.PSSOptions{
			SaltLength: rsa.PSSSaltLengthAuto, Hash: sa.hash,
		}) == nil
	case "ecdsa":
		pub, ok := k.pub.(*ecdsa.PublicKey)
		if !ok {
			return false
		}
		if !ecdsaAlgMatchesCurve(alg, pub.Curve) {
			return false
		}
		n := (pub.Curve.Params().BitSize + 7) / 8
		if len(sig) != 2*n {
			return false
		}
		r := new(big.Int).SetBytes(sig[:n])
		s := new(big.Int).SetBytes(sig[n:])
		if r.Sign() <= 0 || s.Sign() <= 0 {
			return false
		}
		return ecdsa.Verify(pub, digest, r, s)
	default:
		return false
	}
}

func ecdsaAlgMatchesCurve(alg string, curve elliptic.Curve) bool {
	switch alg {
	case "ES256":
		return curve == elliptic.P256()
	case "ES384":
		return curve == elliptic.P384()
	case "ES512":
		return curve == elliptic.P521()
	}
	return false
}

func parseClaims(raw []byte) (*Claims, error) {
	var doc struct {
		Iss               string          `json:"iss"`
		Sub               string          `json:"sub"`
		Aud               json.RawMessage `json:"aud"`
		Exp               json.Number     `json:"exp"`
		Nbf               json.Number     `json:"nbf"`
		Iat               json.Number     `json:"iat"`
		Nonce             string          `json:"nonce"`
		Email             string          `json:"email"`
		EmailVerified     json.RawMessage `json:"email_verified"`
		PreferredUsername string          `json:"preferred_username"`
		Name              string          `json:"name"`
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return nil, errors.New("id_token 载荷不是合法 JSON")
	}
	c := &Claims{
		Issuer:            strings.TrimSpace(doc.Iss),
		Subject:           strings.TrimSpace(doc.Sub),
		Nonce:             doc.Nonce,
		Email:             strings.TrimSpace(doc.Email),
		EmailVerified:     parseFlexibleBool(doc.EmailVerified),
		PreferredUsername: strings.TrimSpace(doc.PreferredUsername),
		Name:              strings.TrimSpace(doc.Name),
	}
	c.Audience = parseAudience(doc.Aud)
	c.ExpiresAt = parseUnix(doc.Exp)
	c.NotBefore = parseUnix(doc.Nbf)
	c.IssuedAt = parseUnix(doc.Iat)
	return c, nil
}

func parseAudience(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var one string
	if err := json.Unmarshal(raw, &one); err == nil {
		if one == "" {
			return nil
		}
		return []string{one}
	}
	var many []string
	if err := json.Unmarshal(raw, &many); err == nil {
		out := make([]string, 0, len(many))
		for _, v := range many {
			if v != "" {
				out = append(out, v)
			}
		}
		return out
	}
	return nil
}

func hasAudience(aud []string, clientID string) bool {
	if clientID == "" {
		return false
	}
	for _, a := range aud {
		if a == clientID {
			return true
		}
	}
	return false
}

func parseUnix(n json.Number) time.Time {
	if n == "" {
		return time.Time{}
	}
	f, err := n.Float64()
	if err != nil || f <= 0 {
		return time.Time{}
	}
	return time.Unix(int64(f), 0)
}

func parseFlexibleBool(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var b bool
	if err := json.Unmarshal(raw, &b); err == nil {
		return b
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return strings.EqualFold(s, "true")
	}
	return false
}

// ---------- PKCE ----------

// NewPKCE 生成 PKCE 校验串（verifier）与 S256 挑战值（challenge）。
func NewPKCE() (verifier, challenge string, err error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", "", err
	}
	verifier = base64.RawURLEncoding.EncodeToString(buf)
	return verifier, ChallengeS256(verifier), nil
}

// ChallengeS256 计算 verifier 的 S256 挑战值（base64url(sha256(verifier))）。
func ChallengeS256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}
