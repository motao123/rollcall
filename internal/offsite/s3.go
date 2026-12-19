package offsite

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// s3Target 实现 S3 兼容对象存储的最小客户端（PUT/GET/DELETE/ListObjectsV2）。
//
// 用标准库手写 SigV4 而不是引入 SDK：只为了上传/下载备份而引入 AWS SDK
// 会破坏「零第三方依赖」；这里涉及的规范化请求、签名派生与分页列举都是
// 协议里稳定多年的部分，且由 features 测试（httptest 假服务端）覆盖。
type s3Target struct {
	scheme    string
	host      string
	bucket    string
	region    string
	prefix    string // 已归一化：无首尾斜杠，非空时带尾斜杠
	accessKey string
	secretKey string
	pathStyle bool
	client    *http.Client
	now       func() time.Time // 测试可注入固定时间
}

func newS3(cfg Config) (Target, error) {
	u, err := parseTargetURL(cfg.Endpoint)
	if err != nil {
		return nil, err
	}
	prefix := ""
	if cfg.Prefix != "" {
		prefix = strings.Trim(cfg.Prefix, "/") + "/"
	}
	return &s3Target{
		scheme:    u.Scheme,
		host:      u.Host,
		bucket:    cfg.Bucket,
		region:    cfg.Region,
		prefix:    prefix,
		accessKey: cfg.AccessKey,
		secretKey: cfg.SecretKey,
		pathStyle: cfg.PathStyle,
		client:    newHTTPClient(120 * time.Second),
	}, nil
}

func (t *s3Target) Kind() string { return KindS3 }

func (t *s3Target) objectURL(name string, query url.Values) *url.URL {
	u := &url.URL{Scheme: t.scheme}
	// name 为空表示列举桶（前缀通过 list-type=2 的 prefix 查询参数传递），
	// 此时对象键为空——不能把前缀拼进路径，否则列目录会落到某个对象上。
	key := ""
	if name != "" {
		key = t.prefix + name
	}
	if t.pathStyle {
		u.Host = t.host
		u.Path = "/" + t.bucket + "/" + key
	} else {
		u.Host = t.bucket + "." + t.host
		u.Path = "/" + key
	}
	if len(query) > 0 {
		u.RawQuery = awsQueryEncode(query)
	}
	return u
}

// do 构造并签名一次请求。payload 为 nil 时按空体签名。
func (t *s3Target) do(ctx context.Context, method string, u *url.URL, payload []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(payload))
	if err != nil {
		return nil, errors.New("构造 S3 请求失败")
	}
	sum := sha256.Sum256(payload)
	payloadHash := hex.EncodeToString(sum[:])
	now := time.Now().UTC()
	if t.now != nil {
		now = t.now().UTC()
	}
	amzDate := now.Format("20060102T150405Z")
	date := now.Format("20060102")

	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	req.Header.Set("User-Agent", "rollcall-offsite/1.0")

	canonicalURI := req.URL.EscapedPath()
	if canonicalURI == "" {
		canonicalURI = "/"
	}
	canonicalQuery := awsQueryEncode(req.URL.Query())
	canonicalHeaders := "host:" + req.URL.Host + "\n" +
		"x-amz-content-sha256:" + payloadHash + "\n" +
		"x-amz-date:" + amzDate + "\n"
	signedHeaders := "host;x-amz-content-sha256;x-amz-date"
	canonicalRequest := method + "\n" + canonicalURI + "\n" + canonicalQuery + "\n" +
		canonicalHeaders + "\n" + signedHeaders + "\n" + payloadHash
	scope := date + "/" + t.region + "/s3/aws4_request"
	stringToSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + sha256Hex(canonicalRequest)

	key := hmacSHA256([]byte("AWS4"+t.secretKey), date)
	key = hmacSHA256(key, t.region)
	key = hmacSHA256(key, "s3")
	key = hmacSHA256(key, "aws4_request")
	sig := hex.EncodeToString(hmacSHA256(key, stringToSign))
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+t.accessKey+"/"+scope+
		", SignedHeaders="+signedHeaders+", Signature="+sig)
	return t.client.Do(req)
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func hmacSHA256(key []byte, s string) []byte {
	m := hmac.New(sha256.New, key)
	_, _ = m.Write([]byte(s))
	return m.Sum(nil)
}

// awsEncode 按 AWS SigV4 规则对查询参数做百分号编码（空格为 %20 而非 +）。
func awsEncode(s string) string {
	const hexDigits = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hexDigits[c>>4])
		b.WriteByte(hexDigits[c&0x0f])
	}
	return b.String()
}

func awsQueryEncode(q url.Values) string {
	if len(q) == 0 {
		return ""
	}
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		vals := append([]string(nil), q[k]...)
		sort.Strings(vals)
		for _, v := range vals {
			parts = append(parts, awsEncode(k)+"="+awsEncode(v))
		}
	}
	return strings.Join(parts, "&")
}

type s3ErrorDoc struct {
	Code    string `xml:"Code"`
	Message string `xml:"Message"`
}

// s3Error 把非 2xx 响应转成不含凭据的错误信息（只保留错误码与截断后的消息）。
func s3Error(resp *http.Response, op string) error {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	var doc s3ErrorDoc
	if xml.Unmarshal(raw, &doc) == nil && doc.Code != "" {
		msg := strings.TrimSpace(doc.Message)
		if len([]rune(msg)) > 160 {
			msg = string([]rune(msg)[:160])
		}
		if msg != "" {
			return fmt.Errorf("S3 %s失败: HTTP %d %s: %s", op, resp.StatusCode, doc.Code, msg)
		}
		return fmt.Errorf("S3 %s失败: HTTP %d %s", op, resp.StatusCode, doc.Code)
	}
	return fmt.Errorf("S3 %s失败: HTTP %d", op, resp.StatusCode)
}

func (t *s3Target) Put(ctx context.Context, name string, data []byte) error {
	u := t.objectURL(name, nil)
	resp, err := t.do(ctx, http.MethodPut, u, data)
	if err != nil {
		return errors.New("连接对象存储失败（请检查 Endpoint、网络与证书）")
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusNoContent {
		return s3Error(resp, "上传")
	}
	resp.Body.Close()
	return nil
}

func (t *s3Target) Get(ctx context.Context, name string) ([]byte, error) {
	u := t.objectURL(name, nil)
	resp, err := t.do(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, errors.New("连接对象存储失败（请检查 Endpoint、网络与证书）")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, s3Error(resp, "下载")
	}
	data, err := readObject(resp)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func (t *s3Target) Delete(ctx context.Context, name string) error {
	u := t.objectURL(name, nil)
	resp, err := t.do(ctx, http.MethodDelete, u, nil)
	if err != nil {
		return errors.New("连接对象存储失败（请检查 Endpoint、网络与证书）")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNotFound {
		return nil
	}
	return s3Error(resp, "删除")
}

type s3ListResult struct {
	Contents []struct {
		Key  string `xml:"Key"`
		Size int64  `xml:"Size"`
	} `xml:"Contents"`
	IsTruncated           bool   `xml:"IsTruncated"`
	NextContinuationToken string `xml:"NextContinuationToken"`
}

func (t *s3Target) List(ctx context.Context) ([]Object, error) {
	out := make([]Object, 0, 16)
	token := ""
	for page := 0; page < 20; page++ {
		q := url.Values{}
		q.Set("list-type", "2")
		if t.prefix != "" {
			q.Set("prefix", t.prefix)
		}
		if token != "" {
			q.Set("continuation-token", token)
		}
		u := t.objectURL("", q)
		resp, err := t.do(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, errors.New("连接对象存储失败（请检查 Endpoint、网络与证书）")
		}
		if resp.StatusCode != http.StatusOK {
			return nil, s3Error(resp, "列目录")
		}
		raw, rerr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if rerr != nil {
			return nil, errors.New("读取对象存储列表失败")
		}
		var res s3ListResult
		if err := xml.Unmarshal(raw, &res); err != nil {
			return nil, errors.New("解析对象存储列表失败")
		}
		for _, c := range res.Contents {
			if !strings.HasPrefix(c.Key, t.prefix) {
				continue
			}
			name := strings.TrimPrefix(c.Key, t.prefix)
			if !IsBackupName(name) {
				continue
			}
			out = append(out, Object{Name: name, Size: c.Size})
		}
		if !res.IsTruncated || res.NextContinuationToken == "" {
			break
		}
		token = res.NextContinuationToken
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name > out[j].Name })
	return out, nil
}
