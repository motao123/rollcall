// Package updatecheck 实现「控制端更新提示」：只检查 GitHub Releases 是否有
// 比当前运行版本更新的正式版本，从不在服务端替换自身二进制。
//
// 升级仍走既有链路：`rollcall-server-upgrade.sh`（SHA-256 + Ed25519 签名校验、
// 健康检查失败回滚）。默认关闭（`-update-check` 未开启时不发起任何外部请求），
// 离线/内网环境保持完全静默。
package updatecheck

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/motao123/rollcall/internal/netguard"
)

// DefaultAPIURL 是 GitHub 最新正式版接口。
const DefaultAPIURL = "https://api.github.com/repos/motao123/rollcall/releases/latest"

// 默认缓存时长：成功结果 6 小时，失败结果 2 分钟（避免每次开设置页都打网络）。
const (
	defaultTTL = 6 * time.Hour
	errorTTL   = 2 * time.Minute
	// maxBodyBytes 是响应体读取上限（GitHub release JSON 通常几 KB）。
	maxBodyBytes = 256 << 10
	// maxNotesRunes 是发布说明截断长度。
	maxNotesRunes = 600
)

// Result 是更新检查结果（直接作为接口响应）。
type Result struct {
	Enabled         bool   `json:"enabled"`
	Current         string `json:"current"`
	Latest          string `json:"latest,omitempty"`
	UpdateAvailable bool   `json:"updateAvailable"`
	URL             string `json:"url,omitempty"`
	PublishedAt     string `json:"publishedAt,omitempty"`
	Notes           string `json:"notes,omitempty"`
	CheckedAt       int64  `json:"checkedAt,omitempty"`
	Error           string `json:"error,omitempty"`
}

// Config 是 Checker 的构造参数（测试可注入 APIURL / AllowPrivate / Now / TTL）。
type Config struct {
	Current      string
	APIURL       string
	AllowPrivate bool
	TTL          time.Duration
	Now          func() time.Time
}

// Checker 缓存最近一次检查结果并串行化外部请求。
type Checker struct {
	current  string
	apiURL   string
	policy   netguard.Policy
	client   *http.Client
	ttl      time.Duration
	now      func() time.Time
	fetchMu  sync.Mutex
	mu       sync.Mutex
	lastAt   time.Time
	lastRes  Result
	lastKind time.Duration // 本次缓存的有效时长（成功 TTL / 失败 errorTTL）
}

// New 构造 Checker。APIURL 为空用 GitHub；Current 为当前版本（如 v1.55.0 或 dev）。
func New(cfg Config) *Checker {
	api := strings.TrimSpace(cfg.APIURL)
	if api == "" {
		api = DefaultAPIURL
	}
	ttl := cfg.TTL
	if ttl <= 0 {
		ttl = defaultTTL
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	policy := netguard.Policy{AllowPrivate: cfg.AllowPrivate, Timeout: 6 * time.Second}
	client := &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			DialContext:           policy.DialContext,
			TLSHandshakeTimeout:   6 * time.Second,
			ResponseHeaderTimeout: 8 * time.Second,
			DisableKeepAlives:     true,
		},
		// 不跟随重定向：避免被带到未校验的主机（GitHub API 正常不会 3xx）。
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return &Checker{current: cfg.Current, apiURL: api, policy: policy, client: client, ttl: ttl, now: nowFn}
}

// Get 返回缓存的检查结果；缓存过期或无缓存时发起一次请求。
func (c *Checker) Get(ctx context.Context) Result {
	if res, ok := c.cached(); ok {
		return res
	}
	c.fetchMu.Lock()
	defer c.fetchMu.Unlock()
	// 拿到锁后复查：并发请求只应有一次真正发出。
	if res, ok := c.cached(); ok {
		return res
	}
	res := c.fetch(ctx)
	c.mu.Lock()
	c.lastRes, c.lastAt = res, c.now()
	if res.Error != "" {
		c.lastKind = errorTTL
	} else {
		c.lastKind = c.ttl
	}
	c.mu.Unlock()
	return res
}

func (c *Checker) cached() (Result, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lastAt.IsZero() || c.now().Sub(c.lastAt) >= c.lastKind {
		return Result{}, false
	}
	return c.lastRes, true
}

func (c *Checker) fail(msg string) Result {
	return Result{Enabled: true, Current: c.current, CheckedAt: c.now().Unix(), Error: msg}
}

func (c *Checker) fetch(ctx context.Context) Result {
	u, err := url.Parse(c.apiURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return c.fail("更新检查地址无效")
	}
	if err := c.policy.CheckURL(u); err != nil {
		return c.fail("更新检查地址不被出站策略允许")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.apiURL, nil)
	if err != nil {
		return c.fail("构造更新检查请求失败")
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "rollcall-update-check/"+c.current)
	resp, err := c.client.Do(req)
	if err != nil {
		if ctx.Err() != nil || isTimeout(err) {
			return c.fail("检查更新超时")
		}
		return c.fail("检查更新失败（网络不可达）")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return c.fail(fmt.Sprintf("GitHub Releases 返回 HTTP %d", resp.StatusCode))
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil || len(raw) > maxBodyBytes {
		return c.fail("更新检查响应读取失败")
	}
	var rel struct {
		TagName     string `json:"tag_name"`
		HTMLURL     string `json:"html_url"`
		PublishedAt string `json:"published_at"`
		Body        string `json:"body"`
		Draft       bool   `json:"draft"`
		Prerelease  bool   `json:"prerelease"`
	}
	if err := json.Unmarshal(raw, &rel); err != nil {
		return c.fail("更新检查响应不是合法 JSON")
	}
	tag := strings.TrimSpace(rel.TagName)
	if rel.Draft || rel.Prerelease || !validTag(tag) {
		return c.fail("最新发布不是有效的正式版本号")
	}
	urlStr := strings.TrimSpace(rel.HTMLURL)
	if !strings.HasPrefix(urlStr, "https://github.com/") {
		urlStr = "https://github.com/motao123/rollcall/releases"
	}
	res := Result{
		Enabled:     true,
		Current:     c.current,
		Latest:      tag,
		URL:         urlStr,
		PublishedAt: strings.TrimSpace(rel.PublishedAt),
		Notes:       clipRunes(strings.TrimSpace(rel.Body), maxNotesRunes),
		CheckedAt:   c.now().Unix(),
	}
	// 当前版本无法解析（例如本地 dev 构建）时不做「有更新」判断，只展示最新版本。
	if CompareVersions(tag, c.current) > 0 {
		res.UpdateAvailable = true
	}
	return res
}

func isTimeout(err error) bool {
	var ne net.Error
	if ok := asNetErr(err, &ne); ok && ne.Timeout() {
		return true
	}
	return false
}

func asNetErr(err error, target *net.Error) bool {
	for err != nil {
		if ne, ok := err.(net.Error); ok {
			*target = ne
			return true
		}
		type unwrapper interface{ Unwrap() error }
		u, ok := err.(unwrapper)
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

func validTag(tag string) bool {
	v := strings.TrimPrefix(tag, "v")
	parts := strings.SplitN(v, "-", 2)[0]
	segs := strings.Split(parts, ".")
	if len(segs) < 2 || len(segs) > 4 {
		return false
	}
	for _, s := range segs {
		if s == "" {
			return false
		}
		if _, err := strconv.Atoi(s); err != nil {
			return false
		}
	}
	return true
}

// CompareVersions 比较两个版本号（忽略前导 v 与预发布后缀 "-..."）。
// 返回 1（a>b）、-1（a<b）、0（相等或无法比较）。
func CompareVersions(a, b string) int {
	pa, okA := parseVersion(a)
	pb, okB := parseVersion(b)
	if !okA || !okB {
		return 0
	}
	for i := 0; i < 4; i++ {
		if pa[i] != pb[i] {
			if pa[i] > pb[i] {
				return 1
			}
			return -1
		}
	}
	return 0
}

func parseVersion(s string) ([4]int, bool) {
	var out [4]int
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "v")
	if s == "" {
		return out, false
	}
	core := strings.SplitN(s, "-", 2)[0]
	segs := strings.Split(core, ".")
	if len(segs) < 2 || len(segs) > 4 {
		return out, false
	}
	for i, seg := range segs {
		n, err := strconv.Atoi(seg)
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

func clipRunes(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return string(r[:max]) + "…"
}
