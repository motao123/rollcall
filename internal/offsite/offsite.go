// Package offsite 实现备份文件的异地存储目标（WebDAV 与 S3 兼容对象存储）。
//
// 设计边界：
//   - 零第三方依赖：WebDAV 用标准库 HTTP + PROPFIND XML，S3 用标准库实现
//     SigV4 签名；不引入任何 SDK。
//   - 只允许上传/下载加密后的 .rcbk 备份文件（IsBackupName 白名单），
//     不做通用文件浏览或任意路径读写。
//   - 复用 netguard 的出站地址策略：默认拒绝回环/私网/CGNAT/metadata，
//     目标为自建 MinIO / Nextcloud 且位于内网时，由启动参数
//     -allow-private-offsite 显式放行。
//   - 不跟随 3xx（避免 Authorization 头或备份内容被转发到其他主机）。
package offsite

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/motao123/rollcall/internal/netguard"
)

const (
	KindWebDAV = "webdav"
	KindS3     = "s3"

	// MaxObjectBytes 是单份备份从远端读取/写入的上限（与恢复接口的请求上限一致）。
	MaxObjectBytes = 32 << 20
	// defaultKeep 是远端保留份数的默认值。
	defaultKeep = 14
	// maskValue 是下发给前端的凭据占位符。
	maskValue = "********"
)

// Config 是异地备份配置，序列化后存入 store settings["offsiteBackup"]。
type Config struct {
	Enabled bool   `json:"enabled"`
	Kind    string `json:"kind"` // webdav | s3 | ""（未配置）

	// WebDAV
	URL      string `json:"url,omitempty"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`

	// S3 兼容（SigV4）
	Endpoint  string `json:"endpoint,omitempty"`
	Region    string `json:"region,omitempty"`
	Bucket    string `json:"bucket,omitempty"`
	Prefix    string `json:"prefix,omitempty"`
	AccessKey string `json:"accessKey,omitempty"`
	SecretKey string `json:"secretKey,omitempty"`
	PathStyle bool   `json:"pathStyle,omitempty"`

	// Keep 是远端保留的备份份数（1–365，0 时归一化为 14）。
	Keep int `json:"keep"`
}

// Object 是远端的一份备份对象。
type Object struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// Target 是具体的远端存储实现。
type Target interface {
	Kind() string
	Put(ctx context.Context, name string, data []byte) error
	Get(ctx context.Context, name string) ([]byte, error)
	Delete(ctx context.Context, name string) error
	List(ctx context.Context) ([]Object, error)
}

var (
	allowPrivate atomic.Bool

	backupNameRe = regexp.MustCompile(`^rollcall-auto-[0-9]{8}-[0-9]{6}(-[0-9]{1,4})?\.rcbk$`)
	prefixRe     = regexp.MustCompile(`^[A-Za-z0-9._/-]*$`)
	bucketRe     = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)
	regionRe     = regexp.MustCompile(`^[A-Za-z0-9-]{1,32}$`)
)

// SetAllowPrivateTargets 设置异地备份目标是否允许私网地址（仅启动时调用）。
func SetAllowPrivateTargets(v bool) { allowPrivate.Store(v) }

// IsBackupName 判断文件名是否为自动备份产物（白名单，杜绝路径穿越）。
func IsBackupName(name string) bool {
	return len(name) <= 128 && backupNameRe.MatchString(name)
}

// Normalize 清理空白并补默认值/越界值（不改变启用状态）。
func (c *Config) Normalize() {
	c.Kind = strings.ToLower(strings.TrimSpace(c.Kind))
	c.URL = strings.TrimSpace(c.URL)
	c.Username = strings.TrimSpace(c.Username)
	c.Endpoint = strings.TrimSpace(c.Endpoint)
	c.Region = strings.TrimSpace(c.Region)
	c.Bucket = strings.TrimSpace(c.Bucket)
	c.AccessKey = strings.TrimSpace(c.AccessKey)
	c.Prefix = strings.Trim(strings.TrimSpace(c.Prefix), "/")
	if c.Kind == KindS3 && c.Region == "" {
		c.Region = "us-east-1"
	}
	if c.Keep == 0 {
		c.Keep = defaultKeep
	}
	if c.Keep < 1 {
		c.Keep = 1
	}
	if c.Keep > 365 {
		c.Keep = 365
	}
}

// Validate 校验配置。未启用的配置只检查类型合法性，允许保存半成品。
func (c *Config) Validate() error {
	if c.Kind == "" {
		if c.Enabled {
			return errors.New("请选择异地备份类型（WebDAV 或 S3 兼容）")
		}
		return nil
	}
	if c.Keep < 1 || c.Keep > 365 {
		return errors.New("远端保留份数必须在 1–365 之间")
	}
	switch c.Kind {
	case KindWebDAV:
		u, err := parseTargetURL(c.URL)
		if err != nil {
			return fmt.Errorf("WebDAV 地址无效: %w", err)
		}
		_ = u
		if c.Enabled && strings.TrimSpace(c.Password) == "" {
			return errors.New("请填写 WebDAV 密码或应用专用密码")
		}
	case KindS3:
		if _, err := parseTargetURL(c.Endpoint); err != nil {
			return fmt.Errorf("S3 Endpoint 无效: %w", err)
		}
		if !regionRe.MatchString(c.Region) {
			return errors.New("S3 Region 只能包含字母、数字与连字符")
		}
		if !bucketRe.MatchString(c.Bucket) {
			return errors.New("S3 Bucket 为空或包含非法字符")
		}
		if c.Prefix != "" && (!prefixRe.MatchString(c.Prefix) || strings.Contains(c.Prefix, "..") || strings.Contains(c.Prefix, "//")) {
			return errors.New("S3 前缀只能包含字母、数字、点、下划线、连字符与斜杠，且不能含 .. 或 //")
		}
		if c.Enabled && (c.AccessKey == "" || c.SecretKey == "") {
			return errors.New("请填写 S3 Access Key 与 Secret Key")
		}
	default:
		return fmt.Errorf("不支持的异地备份类型：%s", c.Kind)
	}
	if c.Enabled {
		if c.Password == maskValue || c.SecretKey == maskValue {
			return errors.New("凭据为空：请重新填写后再启用")
		}
	}
	return nil
}

// Redacted 返回脱敏后的副本：密码与 Secret Key 以占位符替换。
func (c *Config) Redacted() *Config {
	cp := *c
	if cp.Password != "" {
		cp.Password = maskValue
	}
	if cp.SecretKey != "" {
		cp.SecretKey = maskValue
	}
	return &cp
}

// isMasked 判断字段是否仍是前端回传的占位符。
func isMasked(v string) bool { return strings.Contains(v, maskValue) }

// MergeSecrets 把前端回传的脱敏占位符还原为已保存的真实凭据。
// 只有类型与目标地址完全一致时才复用：换了服务商/主机却沿用旧密码，
// 会把旧凭据发给新主机；此时占位符直接清空，强制用户重新输入。
func (c *Config) MergeSecrets(old *Config) {
	sameTarget := old != nil && old.Kind == c.Kind && old.URL == c.URL && old.Endpoint == c.Endpoint && old.Bucket == c.Bucket
	if isMasked(c.Password) {
		if sameTarget && old != nil && !isMasked(old.Password) {
			c.Password = old.Password
		} else {
			c.Password = ""
		}
	}
	if isMasked(c.SecretKey) {
		if sameTarget && old != nil && !isMasked(old.SecretKey) {
			c.SecretKey = old.SecretKey
		} else {
			c.SecretKey = ""
		}
	}
}

// parseTargetURL 校验目标地址：仅 http/https、不允许内嵌凭据或查询串。
func parseTargetURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("地址不能为空")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, errors.New("地址格式无效")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, errors.New("仅支持 http/https")
	}
	if u.Host == "" {
		return nil, errors.New("缺少主机名")
	}
	if u.User != nil {
		return nil, errors.New("地址中不要内嵌凭据，请填写到用户名/密码字段")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("地址不能包含查询串或片段")
	}
	return u, nil
}

// New 按配置构造目标；调用方需保证 cfg 已 Normalize/Validate。
//
// 目标地址在构造时就按出站策略预检：IP 字面量（回环/私网/metadata 等）
// 在保存与连接测试阶段直接拒绝，而不是等到真正上传时才发现失败——
// 否则配置界面会显示"已启用"，直到下一次备份才在状态里看到错误。
// 域名的解析结果仍在拨号（netguard.DialContext）时校验，DNS rebinding 无法绕过。
func New(cfg Config) (Target, error) {
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	rawURL := cfg.Endpoint
	if cfg.Kind == KindWebDAV {
		rawURL = cfg.URL
	}
	u, err := parseTargetURL(rawURL)
	if err != nil {
		return nil, err
	}
	if err := (netguard.Policy{AllowPrivate: allowPrivate.Load()}).CheckURL(u); err != nil {
		return nil, fmt.Errorf("目标地址不被允许: %w（自建内网服务请以 -allow-private-offsite 启动）", err)
	}
	switch cfg.Kind {
	case KindWebDAV:
		return newWebDAV(cfg)
	case KindS3:
		return newS3(cfg)
	default:
		return nil, errors.New("未配置异地备份类型")
	}
}

// newHTTPClient 返回不跟随重定向的客户端；拨号阶段应用 netguard 策略。
func newHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				return (netguard.Policy{AllowPrivate: allowPrivate.Load()}).DialContext(ctx, network, addr)
			},
			DisableKeepAlives:     true,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 30 * time.Second,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// readLimited 读取并截断响应体，用于错误信息（不回显大段内容与凭据）。
func readLimited(r *http.Response, limit int) string {
	if r == nil || r.Body == nil {
		return ""
	}
	defer r.Body.Close()
	buf := make([]byte, limit)
	n, _ := r.Body.Read(buf)
	return strings.TrimSpace(string(buf[:n]))
}

// readObject 读取对象内容并强制 MaxObjectBytes 上限。
func readObject(r *http.Response) ([]byte, error) {
	if r.ContentLength > MaxObjectBytes {
		_ = r.Body.Close()
		return nil, fmt.Errorf("远端备份文件超过 %d MB 上限", MaxObjectBytes>>20)
	}
	defer r.Body.Close()
	buf := make([]byte, 0, 64<<10)
	tmp := make([]byte, 32<<10)
	for {
		n, err := r.Body.Read(tmp)
		if n > 0 {
			buf = append(buf, tmp[:n]...)
			if len(buf) > MaxObjectBytes {
				return nil, fmt.Errorf("远端备份文件超过 %d MB 上限", MaxObjectBytes>>20)
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, errors.New("读取远端备份失败")
		}
	}
	return buf, nil
}
