// Package saml 实现 SAML 2.0 Web SSO（SP 侧）所需的最小协议子集，仅依赖标准库。
//
// 范围：
//   - 生成 HTTP-Redirect 绑定的 AuthnRequest（deflate + base64）；
//   - 校验 HTTP-POST 绑定的 SAMLResponse：XML 数字签名（RSA/ECDSA，SHA-1/256/384/512）、
//     摘要比对（含 Enveloped-Signature 与 Exclusive C14N 变换）、Status、Issuer、
//     Conditions（NotBefore/NotOnOrAfter/Audience）、SubjectConfirmationData
//     （Recipient/NotOnOrAfter/InResponseTo）；
//   - 提取 NameID 与常用属性（email/mail/displayName/uid）。
//
// 安全取舍：
//   - 拒绝带 DOCTYPE 的 XML（防实体扩展/XXE）；
//   - 只接受引用具体元素 ID 的签名（Reference URI="#..."），拒绝空 URI 或 XPath 变换；
//   - 拒绝签名算法为 none/HMAC（只信任证书公钥验证）；
//   - 断言 ID 重放由调用方（web 层）用一次性表拦截。
package saml

import (
	"bytes"
	"compress/flate"
	"crypto"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"encoding/xml"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/url"
	"sort"
	"strings"
	"time"
)

const (
	// NsProtocol / NsAssertion / NsDsig 是 SAML 2.0 与 XML DSig 的命名空间。
	NsProtocol  = "urn:oasis:names:tc:SAML:2.0:protocol"
	NsAssertion = "urn:oasis:names:tc:SAML:2.0:assertion"
	NsDsig      = "http://www.w3.org/2000/09/xmldsig#"

	statusSuccess = "urn:oasis:names:tc:SAML:2.0:status:Success"

	algExcC14N      = "http://www.w3.org/2001/10/xml-exc-c14n#"
	algExcC14N11    = "http://www.w3.org/2006/12/xml-exc-c14n#"
	algC14N         = "http://www.w3.org/TR/2001/REC-xml-c14n-20010315"
	algEnveloped    = "http://www.w3.org/2000/09/xmldsig#enveloped-signature"
	algRSA1         = "http://www.w3.org/2000/09/xmldsig#rsa-sha1"
	algRSA256       = "http://www.w3.org/2001/04/xmldsig-more#rsa-sha256"
	algRSA384       = "http://www.w3.org/2001/04/xmldsig-more#rsa-sha384"
	algRSA512       = "http://www.w3.org/2001/04/xmldsig-more#rsa-sha512"
	algECDSASHA256  = "http://www.w3.org/2001/04/xmldsig-more#ecdsa-sha256"
	algECDSASHA384  = "http://www.w3.org/2001/04/xmldsig-more#ecdsa-sha384"
	algECDSASHA512  = "http://www.w3.org/2001/04/xmldsig-more#ecdsa-sha512"
	algDigestSHA1   = "http://www.w3.org/2000/09/xmldsig#sha1"
	algDigestSHA256 = "http://www.w3.org/2001/04/xmlenc#sha256"
	algDigestSHA384 = "http://www.w3.org/2001/04/xmldsig-more#sha384"
	algDigestSHA512 = "http://www.w3.org/2001/04/xmlenc#sha512"
)

// ClockSkew 是断言时间校验允许的时钟偏差。
const ClockSkew = 90 * time.Second

// ---------- 轻量 XML 树（保留前缀，支持 C14N） ----------

// Node 是解析后的 XML 元素或文本节点。
type Node struct {
	IsText   bool
	Prefix   string // 原始前缀（未绑定命名空间时为空）
	Local    string
	Attrs    []Attr
	Children []*Node
	Text     string
	NS       map[string]string // 该元素作用域内的命名空间绑定（"" = 默认命名空间）
	Parent   *Node
}

// Attr 是元素的非 xmlns 属性（Prefix 保留原前缀）。
type Attr struct {
	Prefix string
	Local  string
	Value  string
}

func copyNS(in map[string]string) map[string]string {
	out := make(map[string]string, len(in)+2)
	for k, v := range in {
		out[k] = v
	}
	return out
}

func parseTree(raw []byte) (*Node, error) {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	// 关闭 Go 默认的实体映射（只保留 5 个预定义实体）；不提供 Entity 字典。
	dec.Strict = true
	var root *Node
	var stack []*Node
	scopes := []map[string]string{{}}
	for {
		tok, err := dec.RawToken()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("XML 解析失败: %w", err)
		}
		switch t := tok.(type) {
		case xml.Directive:
			if strings.Contains(strings.ToUpper(string(t)), "DOCTYPE") {
				return nil, errors.New("SAML 响应不允许包含 DOCTYPE/DTD")
			}
		case xml.StartElement:
			parentScope := scopes[len(scopes)-1]
			ns := copyNS(parentScope)
			attrs := make([]Attr, 0, len(t.Attr))
			for _, a := range t.Attr {
				if a.Name.Space == "xmlns" {
					ns[a.Name.Local] = a.Value
					continue
				}
				if a.Name.Space == "" && a.Name.Local == "xmlns" {
					ns[""] = a.Value
					continue
				}
				attrs = append(attrs, Attr{Prefix: a.Name.Space, Local: a.Name.Local, Value: a.Value})
			}
			n := &Node{Prefix: t.Name.Space, Local: t.Name.Local, Attrs: attrs, NS: ns}
			if len(stack) > 0 {
				n.Parent = stack[len(stack)-1]
				n.Parent.Children = append(n.Parent.Children, n)
			} else if root == nil {
				root = n
			} else {
				return nil, errors.New("XML 存在多个根元素")
			}
			stack = append(stack, n)
			scopes = append(scopes, ns)
		case xml.EndElement:
			if len(stack) == 0 {
				return nil, errors.New("XML 标签不匹配")
			}
			stack = stack[:len(stack)-1]
			scopes = scopes[:len(scopes)-1]
		case xml.CharData:
			if len(stack) == 0 {
				continue
			}
			cur := stack[len(stack)-1]
			n := &Node{IsText: true, Text: string(t), Parent: cur}
			cur.Children = append(cur.Children, n)
		}
	}
	if root == nil || len(stack) != 0 {
		return nil, errors.New("XML 文档不完整")
	}
	return root, nil
}

// Ns 返回节点的命名空间 URI。
func (n *Node) Ns() string {
	if n == nil {
		return ""
	}
	return n.NS[n.Prefix]
}

// AttrVal 返回指定本地名的属性值（忽略命名空间，SAML 属性均无前缀）。
func (n *Node) AttrVal(local string) (string, bool) {
	for _, a := range n.Attrs {
		if a.Prefix == "" && a.Local == local {
			return a.Value, true
		}
	}
	return "", false
}

// TextContent 返回元素所有文本后代的拼接（去首尾空白）。
func (n *Node) TextContent() string {
	var b strings.Builder
	var walk func(*Node)
	walk = func(x *Node) {
		if x.IsText {
			b.WriteString(x.Text)
			return
		}
		for _, c := range x.Children {
			walk(c)
		}
	}
	walk(n)
	return strings.TrimSpace(b.String())
}

// Child 返回第一个指定命名空间与本地名的直接子元素。
func (n *Node) Child(ns, local string) *Node {
	for _, c := range n.Children {
		if !c.IsText && c.Local == local && (ns == "" || c.Ns() == ns) {
			return c
		}
	}
	return nil
}

func (n *Node) children(ns, local string) []*Node {
	var out []*Node
	for _, c := range n.Children {
		if !c.IsText && c.Local == local && (ns == "" || c.Ns() == ns) {
			out = append(out, c)
		}
	}
	return out
}

func (n *Node) findFirst(ns, local string, skipSignature bool) *Node {
	for _, c := range n.Children {
		if c.IsText {
			continue
		}
		if skipSignature && c.Ns() == NsDsig && c.Local == "Signature" {
			continue
		}
		if (ns == "" || c.Ns() == ns) && c.Local == local {
			return c
		}
		if got := c.findFirst(ns, local, skipSignature); got != nil {
			return got
		}
	}
	return nil
}

func (n *Node) findByID(id string) *Node {
	if n.IsText {
		return nil
	}
	if v, ok := n.AttrVal("ID"); ok && v == id {
		return n
	}
	for _, c := range n.Children {
		if got := c.findByID(id); got != nil {
			return got
		}
	}
	return nil
}

// ---------- 规范化（C14N / Exclusive C14N） ----------

type c14nOpts struct {
	exclusive     bool
	prefixList    map[string]bool // 额外包含的前缀（含 ""）
	skipSignature bool            // Enveloped-Signature 变换：跳过 ds:Signature 子树
}

func escapeText(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '\r':
			b.WriteString("&#xD;")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func escapeAttr(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '"':
			b.WriteString("&quot;")
		case '\t':
			b.WriteString("&#x9;")
		case '\n':
			b.WriteString("&#xA;")
		case '\r':
			b.WriteString("&#xD;")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// canonicalize 按 C14N 规则规范化子树。exclusive=true 时遵循 Exclusive XML
// Canonicalization（含 InclusiveNamespaces PrefixList）。
func canonicalize(root *Node, opt c14nOpts) []byte {
	var b bytes.Buffer
	var walk func(n *Node, rendered map[string]string, depth int)
	walk = func(n *Node, rendered map[string]string, depth int) {
		if n.IsText {
			b.WriteString(escapeText(n.Text))
			return
		}
		if depth > 0 && opt.skipSignature && n.Ns() == NsDsig && n.Local == "Signature" {
			return
		}
		// 1) 命名空间声明
		nsOut := copyNS(rendered)
		var candidates []string
		if opt.exclusive {
			used := map[string]bool{}
			if n.Prefix != "" {
				used[n.Prefix] = true
			} else if n.NS[""] != "" {
				used[""] = true
			}
			for _, a := range n.Attrs {
				if a.Prefix != "" && a.Prefix != "xml" {
					used[a.Prefix] = true
				}
			}
			for p := range used {
				candidates = append(candidates, p)
			}
			for p := range opt.prefixList {
				if _, ok := n.NS[p]; ok && p != "xml" {
					candidates = append(candidates, p)
				}
			}
		} else {
			for p := range n.NS {
				if p != "xml" {
					candidates = append(candidates, p)
				}
			}
		}
		sort.Slice(candidates, func(i, j int) bool {
			// 默认命名空间（空前缀）排最前，其余按前缀字典序；去重。
			if candidates[i] == "" {
				return candidates[j] != ""
			}
			if candidates[j] == "" {
				return false
			}
			return candidates[i] < candidates[j]
		})
		// 命名空间声明必须先收集、写在起始标签名之后（<tag xmlns=... attrs>）。
		var nsDecl bytes.Buffer
		last := "\x00"
		for _, p := range candidates {
			if p == last {
				continue
			}
			last = p
			uri := n.NS[p]
			if prev, ok := rendered[p]; ok && prev == uri {
				continue
			}
			if p == "" {
				if uri == "" && rendered[""] == "" {
					continue
				}
				nsDecl.WriteString(` xmlns="`)
			} else {
				if uri == "" {
					continue
				}
				nsDecl.WriteString(` xmlns:` + p + `="`)
			}
			nsDecl.WriteString(escapeAttr(uri))
			nsDecl.WriteByte('"')
			nsOut[p] = uri
		}

		// 2) 起止标签
		tag := n.Local
		if n.Prefix != "" {
			tag = n.Prefix + ":" + n.Local
		}
		b.WriteByte('<')
		b.WriteString(tag)
		b.Write(nsDecl.Bytes())

		// 3) 普通属性：按（命名空间 URI，本地名）排序；无前缀属性排最前。
		attrs := make([]Attr, len(n.Attrs))
		copy(attrs, n.Attrs)
		attrNS := func(a Attr) string {
			if a.Prefix == "" {
				return ""
			}
			if a.Prefix == "xml" {
				return "http://www.w3.org/XML/1998/namespace"
			}
			return n.NS[a.Prefix]
		}
		sort.SliceStable(attrs, func(i, j int) bool {
			ni, nj := attrNS(attrs[i]), attrNS(attrs[j])
			if ni != nj {
				return ni < nj
			}
			return attrs[i].Local < attrs[j].Local
		})
		for _, a := range attrs {
			name := a.Local
			if a.Prefix != "" {
				name = a.Prefix + ":" + a.Local
			}
			b.WriteByte(' ')
			b.WriteString(name)
			b.WriteString(`="`)
			b.WriteString(escapeAttr(a.Value))
			b.WriteByte('"')
		}
		b.WriteByte('>')

		// 4) 子节点
		for _, c := range n.Children {
			walk(c, nsOut, depth+1)
		}
		b.WriteString("</")
		b.WriteString(tag)
		b.WriteByte('>')
	}
	rendered := map[string]string{"xml": "http://www.w3.org/XML/1998/namespace"}
	walk(root, rendered, 0)
	return b.Bytes()
}

// Canonicalize 暴露给测试与调试：返回子树规范化后的字节。
func Canonicalize(n *Node, exclusive bool, prefixList []string) []byte {
	pl := map[string]bool{}
	for _, p := range prefixList {
		if p == "#default" {
			pl[""] = true
		} else {
			pl[p] = true
		}
	}
	return canonicalize(n, c14nOpts{exclusive: exclusive, prefixList: pl})
}

// Parse 解析 XML 文档（供测试与调用方定位元素）。
func Parse(raw []byte) (*Node, error) { return parseTree(raw) }

// FindByLocal 返回第一个指定本地名与命名空间的后代元素。
func (n *Node) FindByLocal(ns, local string) *Node { return n.findFirst(ns, local, false) }

// ---------- 摘要与签名算法映射 ----------

func newHash(alg string) (hash.Hash, crypto.Hash, error) {
	switch alg {
	case algDigestSHA1:
		return sha1.New(), crypto.SHA1, nil
	case algDigestSHA256:
		return sha256.New(), crypto.SHA256, nil
	case algDigestSHA384:
		return sha512.New384(), crypto.SHA384, nil
	case algDigestSHA512:
		return sha512.New(), crypto.SHA512, nil
	}
	return nil, 0, fmt.Errorf("不支持的摘要算法: %s", alg)
}

func sigHash(alg string) (crypto.Hash, string, error) {
	switch alg {
	case algRSA1:
		return crypto.SHA1, "rsa", nil
	case algRSA256:
		return crypto.SHA256, "rsa", nil
	case algRSA384:
		return crypto.SHA384, "rsa", nil
	case algRSA512:
		return crypto.SHA512, "rsa", nil
	case algECDSASHA256:
		return crypto.SHA256, "ecdsa", nil
	case algECDSASHA384:
		return crypto.SHA384, "ecdsa", nil
	case algECDSASHA512:
		return crypto.SHA512, "ecdsa", nil
	}
	return 0, "", fmt.Errorf("不支持的签名算法（拒绝 none/HMAC 等）: %s", alg)
}

// ---------- IdP 证书 ----------

// ParseCertificate 解析 IdP 签名证书：PEM（CERTIFICATE 块）或裸 base64 DER。
func ParseCertificate(in string) (*x509.Certificate, error) {
	s := strings.TrimSpace(in)
	if s == "" {
		return nil, errors.New("IdP 签名证书为空")
	}
	der := []byte(nil)
	if strings.Contains(s, "BEGIN CERTIFICATE") {
		block, _ := pem.Decode([]byte(s))
		if block == nil || block.Type != "CERTIFICATE" {
			return nil, errors.New("无法解析 PEM 证书")
		}
		der = block.Bytes
	} else {
		clean := strings.Join(strings.Fields(s), "")
		b, err := base64.StdEncoding.DecodeString(clean)
		if err != nil {
			return nil, errors.New("证书不是合法的 PEM 或 base64 DER")
		}
		der = b
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, fmt.Errorf("X.509 证书解析失败: %w", err)
	}
	return cert, nil
}

// ---------- AuthnRequest ----------

// BuildAuthnRequest 构造 AuthnRequest XML 并返回 deflate+base64 编码（用于 HTTP-Redirect 绑定的 SAMLRequest 参数）。
func BuildAuthnRequest(id, issueInstant, destination, acsURL, issuer string, forceAuthn bool) (encoded string, xmlBody string, err error) {
	if id == "" || destination == "" || acsURL == "" || issuer == "" {
		return "", "", errors.New("AuthnRequest 缺少必要参数")
	}
	esc := func(s string) string { return escapeAttr(s) }
	force := ""
	if forceAuthn {
		force = ` ForceAuthn="true"`
	}
	xmlBody = `<samlp:AuthnRequest xmlns:samlp="` + NsProtocol + `" xmlns:saml="` + NsAssertion + `"` +
		` ID="` + esc(id) + `" Version="2.0" IssueInstant="` + esc(issueInstant) + `"` +
		` Destination="` + esc(destination) + `" ProtocolBinding="urn:oasis:names:tc:SAML:2.0:bindings:HTTP-POST"` +
		` AssertionConsumerServiceURL="` + esc(acsURL) + `"` + force + `>` +
		`<saml:Issuer>` + escapeText(issuer) + `</saml:Issuer>` +
		`</samlp:AuthnRequest>`
	var buf bytes.Buffer
	fw, err := flate.NewWriter(&buf, flate.DefaultCompression)
	if err != nil {
		return "", "", err
	}
	if _, err := fw.Write([]byte(xmlBody)); err != nil {
		return "", "", err
	}
	if err := fw.Close(); err != nil {
		return "", "", err
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes()), xmlBody, nil
}

// NewRequestID 生成 SAML 请求 ID（下划线开头的十六进制随机串）。
func NewRequestID() (string, error) {
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "_" + hex.EncodeToString(b), nil
}

// RedirectURL 拼接 HTTP-Redirect 绑定 URL（SAMLRequest + RelayState）。
func RedirectURL(ssoURL, samlRequest, relayState string) (string, error) {
	u, err := url.Parse(ssoURL)
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set("SAMLRequest", samlRequest)
	if relayState != "" {
		q.Set("RelayState", relayState)
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// ---------- 响应校验 ----------

// Assertion 是校验通过后提取的断言信息。
type Assertion struct {
	ID           string
	Issuer       string
	NameID       string
	NameIDFormat string
	Email        string
	Username     string
	Attributes   map[string]string
	SessionIndex string
	InResponseTo string
	NotOnOrAfter time.Time
}

// VerifyOptions 是响应校验的上下文。
type VerifyOptions struct {
	Now            time.Time
	RequestID      string // 期望的 InResponseTo（SP 发起）
	Recipient      string // 期望的 SubjectConfirmationData Recipient（ACS URL）
	Audience       string // 期望的 Audience（SP Entity ID）
	ExpectedIssuer string // 非空时校验 Issuer
}

// VerifyResponse 校验 SAMLResponse 原始 XML 并返回断言。
//
// 必须先通过 XML 签名验证才会解析业务字段；签名可以位于 Response 或 Assertion 上。
func VerifyResponse(raw []byte, cert *x509.Certificate, opts VerifyOptions) (*Assertion, error) {
	if cert == nil {
		return nil, errors.New("缺少 IdP 签名证书")
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	root, err := parseTree(raw)
	if err != nil {
		return nil, err
	}
	if root.Local != "Response" || root.Ns() != NsProtocol {
		return nil, errors.New("根元素不是 samlp:Response")
	}

	// 1) 状态码必须是 Success
	status := root.Child(NsProtocol, "Status")
	if status == nil {
		return nil, errors.New("SAML Response 缺少 Status")
	}
	code := status.Child(NsProtocol, "StatusCode")
	codeVal := ""
	if code != nil {
		codeVal, _ = code.AttrVal("Value")
	}
	if codeVal != statusSuccess {
		msg := ""
		if sub := status.Child(NsProtocol, "StatusMessage"); sub != nil {
			msg = sub.TextContent()
		}
		if msg != "" {
			return nil, fmt.Errorf("IdP 返回失败状态 %s：%s", codeVal, msg)
		}
		return nil, fmt.Errorf("IdP 返回失败状态 %s", codeVal)
	}

	// 2) 签名校验：Response 级或 Assertion 级（至少一个通过）
	responseSigned := false
	if sig := root.Child(NsDsig, "Signature"); sig != nil {
		if err := verifySignature(root, sig, cert); err != nil {
			return nil, fmt.Errorf("响应签名校验失败: %w", err)
		}
		responseSigned = true
	}
	assertions := root.children(NsAssertion, "Assertion")
	if len(assertions) == 0 {
		return nil, errors.New("SAML Response 中没有 Assertion")
	}
	var target *Node
	for _, a := range assertions {
		sig := a.Child(NsDsig, "Signature")
		if sig == nil {
			continue
		}
		if err := verifySignature(root, sig, cert); err != nil {
			return nil, fmt.Errorf("Assertion 签名校验失败: %w", err)
		}
		target = a
		break
	}
	if target == nil {
		if !responseSigned {
			return nil, errors.New("SAML 响应与断言均未签名")
		}
		target = assertions[0]
	}

	// 3) 业务字段校验
	issuer := ""
	if iss := root.Child(NsAssertion, "Issuer"); iss != nil {
		issuer = iss.TextContent()
	}
	if issuer == "" {
		if iss := target.Child(NsAssertion, "Issuer"); iss != nil {
			issuer = iss.TextContent()
		}
	}
	if opts.ExpectedIssuer != "" && issuer != opts.ExpectedIssuer {
		return nil, fmt.Errorf("颁发者（Issuer）不匹配: got %q", issuer)
	}

	// Conditions
	if cond := target.Child(NsAssertion, "Conditions"); cond != nil {
		if nb, ok := cond.AttrVal("NotBefore"); ok && nb != "" {
			t, perr := time.Parse(time.RFC3339, nb)
			if perr != nil {
				return nil, fmt.Errorf("NotBefore 时间格式无效: %w", perr)
			}
			if now.Add(ClockSkew).Before(t) {
				return nil, errors.New("断言尚未生效（NotBefore）")
			}
		}
		if noa, ok := cond.AttrVal("NotOnOrAfter"); ok && noa != "" {
			t, perr := time.Parse(time.RFC3339, noa)
			if perr != nil {
				return nil, fmt.Errorf("NotOnOrAfter 时间格式无效: %w", perr)
			}
			if !now.Add(-ClockSkew).Before(t) {
				return nil, errors.New("断言已过期（NotOnOrAfter）")
			}
		}
		audOK := false
		for _, ar := range cond.children(NsAssertion, "AudienceRestriction") {
			for _, aud := range ar.children(NsAssertion, "Audience") {
				if opts.Audience != "" && strings.TrimSpace(aud.TextContent()) == opts.Audience {
					audOK = true
				}
			}
		}
		if opts.Audience != "" && !audOK {
			return nil, errors.New("断言 Audience 不包含本服务（SP Entity ID）")
		}
	} else {
		return nil, errors.New("断言缺少 Conditions")
	}

	// Subject
	subject := target.Child(NsAssertion, "Subject")
	if subject == nil {
		return nil, errors.New("断言缺少 Subject")
	}
	nameIDNode := subject.Child(NsAssertion, "NameID")
	if nameIDNode == nil {
		return nil, errors.New("断言缺少 NameID")
	}
	nameID := nameIDNode.TextContent()
	nameIDFmt, _ := nameIDNode.AttrVal("Format")
	inResponseTo := ""
	var scd *Node
	for _, sc := range subject.children(NsAssertion, "SubjectConfirmation") {
		if d := sc.Child(NsAssertion, "SubjectConfirmationData"); d != nil {
			scd = d
			break
		}
	}
	if scd != nil {
		if rec, ok := scd.AttrVal("Recipient"); ok && rec != "" && opts.Recipient != "" && rec != opts.Recipient {
			return nil, errors.New("SubjectConfirmationData Recipient 不匹配")
		}
		if noa, ok := scd.AttrVal("NotOnOrAfter"); ok && noa != "" {
			t, perr := time.Parse(time.RFC3339, noa)
			if perr != nil {
				return nil, fmt.Errorf("SubjectConfirmationData 时间格式无效: %w", perr)
			}
			if !now.Add(-ClockSkew).Before(t) {
				return nil, errors.New("SubjectConfirmationData 已过期")
			}
		}
		inResponseTo, _ = scd.AttrVal("InResponseTo")
	}
	if opts.RequestID != "" && inResponseTo != opts.RequestID {
		return nil, errors.New("InResponseTo 与发起的 AuthnRequest 不匹配")
	}

	// 属性
	attrs := map[string]string{}
	for _, stmt := range target.children(NsAssertion, "AttributeStatement") {
		for _, a := range stmt.children(NsAssertion, "Attribute") {
			name, _ := a.AttrVal("Name")
			if name == "" {
				continue
			}
			if _, exists := attrs[name]; exists {
				continue
			}
			if v := a.Child(NsAssertion, "AttributeValue"); v != nil {
				attrs[name] = v.TextContent()
			}
		}
	}
	out := &Assertion{
		Issuer:       issuer,
		NameID:       nameID,
		NameIDFormat: nameIDFmt,
		Attributes:   attrs,
		InResponseTo: inResponseTo,
	}
	if id, ok := target.AttrVal("ID"); ok {
		out.ID = id
	}
	if authn := target.Child(NsAssertion, "AuthnStatement"); authn != nil {
		out.SessionIndex, _ = authn.AttrVal("SessionIndex")
	}
	// 常用属性映射
	out.Email = strings.TrimSpace(firstAttr(attrs, "email", "mail", "urn:oid:0.9.2342.19200300.100.1.3", "http://schemas.xmlsoap.org/ws/2005/05/identity/claims/emailaddress"))
	if out.Email == "" && strings.Contains(nameID, "@") && !strings.HasPrefix(nameID, "urn:") {
		out.Email = nameID
	}
	out.Username = strings.TrimSpace(firstAttr(attrs, "username", "uid", "preferred_username", "http://schemas.xmlsoap.org/ws/2005/05/identity/claims/name"))
	if out.Username == "" && out.Email == "" {
		out.Username = nameID
	}
	return out, nil
}

func firstAttr(m map[string]string, keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(m[k]); v != "" {
			return v
		}
	}
	return ""
}

// ---------- XML DSig 校验 ----------

func verifySignature(root, sig *Node, cert *x509.Certificate) error {
	signedInfo := sig.Child(NsDsig, "SignedInfo")
	sigValueNode := sig.Child(NsDsig, "SignatureValue")
	if signedInfo == nil || sigValueNode == nil {
		return errors.New("签名结构不完整")
	}
	// 规范化方法：允许 c14n / exc-c14n；exclusive 时带 InclusiveNamespaces 扩展。
	cm := signedInfo.Child(NsDsig, "CanonicalizationMethod")
	if cm == nil {
		return errors.New("缺少 CanonicalizationMethod")
	}
	cmAlg, _ := cm.AttrVal("Algorithm")
	switch cmAlg {
	case algC14N:
	case algExcC14N, algExcC14N11:
		// SignedInfo 本身按规范用声明的 c14n 方法（exclusive）；但多数实现把祖先命名空间
		// 通过 InclusiveNamespaces 带入。这里按声明的算法处理。
	default:
		return fmt.Errorf("不支持的 CanonicalizationMethod: %s", cmAlg)
	}
	siOpts := c14nOpts{exclusive: cmAlg == algExcC14N || cmAlg == algExcC14N11, prefixList: inclusivePrefixes(cm)}
	canonSI := canonicalize(signedInfo, siOpts)

	// SignatureMethod
	sm := signedInfo.Child(NsDsig, "SignatureMethod")
	if sm == nil {
		return errors.New("缺少 SignatureMethod")
	}
	smAlg, _ := sm.AttrVal("Algorithm")
	hAlg, keyType, err := sigHash(smAlg)
	if err != nil {
		return err
	}
	// SignatureValue 文本可能被格式化换行，去掉所有空白后解码。
	sigRaw, err := base64.StdEncoding.DecodeString(stripSpace(sigValueNode.TextContent()))
	if err != nil {
		return fmt.Errorf("SignatureValue base64 无效: %w", err)
	}
	switch pub := cert.PublicKey.(type) {
	case *rsa.PublicKey:
		if keyType != "rsa" {
			return errors.New("签名算法与证书公钥类型不匹配（需要 RSA）")
		}
		var hh hash.Hash
		switch hAlg {
		case crypto.SHA1:
			hh = sha1.New()
		case crypto.SHA256:
			hh = sha256.New()
		case crypto.SHA384:
			hh = sha512.New384()
		case crypto.SHA512:
			hh = sha512.New()
		}
		hh.Write(canonSI)
		if err := rsa.VerifyPKCS1v15(pub, hAlg, hh.Sum(nil), sigRaw); err != nil {
			return errors.New("RSA 签名验证失败")
		}
	case *ecdsa.PublicKey:
		if keyType != "ecdsa" {
			return errors.New("签名算法与证书公钥类型不匹配（需要 ECDSA）")
		}
		var hh hash.Hash
		switch hAlg {
		case crypto.SHA256:
			hh = sha256.New()
		case crypto.SHA384:
			hh = sha512.New384()
		case crypto.SHA512:
			hh = sha512.New()
		default:
			return errors.New("ECDSA 不支持该摘要算法")
		}
		hh.Write(canonSI)
		if !ecdsa.VerifyASN1(pub, hh.Sum(nil), sigRaw) {
			return errors.New("ECDSA 签名验证失败")
		}
	default:
		return errors.New("IdP 证书公钥类型不受支持（仅 RSA / ECDSA）")
	}

	// References（要求恰好 1 个，且必须引用具体元素 ID）
	refs := signedInfo.children(NsDsig, "Reference")
	if len(refs) != 1 {
		return fmt.Errorf("SignedInfo 必须且只能包含 1 个 Reference（实际 %d 个）", len(refs))
	}
	ref := refs[0]
	uri, _ := ref.AttrVal("URI")
	if !strings.HasPrefix(uri, "#") || len(uri) < 2 {
		return errors.New("签名 Reference URI 必须为 #<元素ID>（拒绝空 URI 与外部引用）")
	}
	refEl := root.findByID(uri[1:])
	if refEl == nil {
		return fmt.Errorf("签名引用的元素 %s 不存在", uri)
	}
	// Transforms
	tOpts := c14nOpts{exclusive: false}
	transforms := ref.Child(NsDsig, "Transforms")
	if transforms != nil {
		for _, tr := range transforms.children(NsDsig, "Transform") {
			alg, _ := tr.AttrVal("Algorithm")
			switch alg {
			case algEnveloped:
				tOpts.skipSignature = true
			case algC14N:
				tOpts.exclusive = false
			case algExcC14N, algExcC14N11:
				tOpts.exclusive = true
				for p := range inclusivePrefixes(tr) {
					if tOpts.prefixList == nil {
						tOpts.prefixList = map[string]bool{}
					}
					tOpts.prefixList[p] = true
				}
			default:
				return fmt.Errorf("不支持的 Transform: %s", alg)
			}
		}
	}
	canonRef := canonicalize(refEl, tOpts)
	// 校验 fsync 摘要
	dm := ref.Child(NsDsig, "DigestMethod")
	dv := ref.Child(NsDsig, "DigestValue")
	if dm == nil || dv == nil {
		return errors.New("签名 Reference 缺少 DigestMethod / DigestValue")
	}
	dAlg, _ := dm.AttrVal("Algorithm")
	dh, _, err := newHash(dAlg)
	if err != nil {
		return err
	}
	dh.Write(canonRef)
	want, err := base64.StdEncoding.DecodeString(stripSpace(dv.TextContent()))
	if err != nil {
		return errors.New("DigestValue base64 无效")
	}
	got := dh.Sum(nil)
	if subtle.ConstantTimeCompare(got, want) != 1 {
		return errors.New("摘要不匹配（SignedInfo 引用的内容被改动或 C14N 不一致）")
	}
	return nil
}

func inclusivePrefixes(n *Node) map[string]bool {
	out := map[string]bool{}
	for _, c := range n.Children {
		if c.IsText {
			continue
		}
		if c.Local == "InclusiveNamespaces" {
			if pl, ok := c.AttrVal("PrefixList"); ok {
				for _, p := range strings.Fields(pl) {
					if p == "#default" {
						p = ""
					}
					out[p] = true
				}
			}
			continue
		}
		for p := range inclusivePrefixes(c) {
			out[p] = true
		}
	}
	return out
}

func stripSpace(s string) string {
	return strings.Join(strings.Fields(s), "")
}
