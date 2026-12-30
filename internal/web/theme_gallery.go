package web

// 官方主题画廊（v1.81.0）：内置官方主题、离线一键安装与在线预览。
//
// 设计要点：
//   - 不依赖外网：官方主题来自仓库 themes/index.json 的嵌入副本 theme_gallery.json
//     （与 examples/themes/*、themes/index.json 由测试锁定同步），服务端离线可用；
//   - 不新增路由：复用 /api/admin/theme-packs（authAdmin）。GET 返回画廊列表，
//     GET ?preview=<name>&mode=light|dark 返回仅供同源 iframe 嵌入的预览页；
//     POST/PUT {install:"<name>", force?, apply?} 安装（可选安装并应用）；
//   - 安装前重新校验：固定文件白名单、大小上限、规范 sha256、theme.json 清单，
//     写入临时目录后原子改名，再走 themepack.Load（与运行期同一份校验），
//     任一步失败回滚（覆盖安装时恢复旧目录）；
//   - 权限：目录 0700、文件 0600；拒绝符号链接与非目录目标；路径只由白名单主题名拼接；
//   - 预览：只内联已校验的 CSS（不执行 status.js），响应 CSP 为 default-src 'none';
//     style-src 'unsafe-inline'，并以 frame-ancestors 'self' + SAMEORIGIN 仅允许同源管理台嵌入；
//   - 安全边界不变：主题脚本与公开页同源运行，安装主题等同授予管理员权限。

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/motao123/rollcall/internal/themepack"
)

//go:embed theme_gallery.json
var themeGalleryJSON []byte

const (
	gallerySchema        = 1
	galleryMaxThemes     = 200
	galleryMaxTotalBytes = 2 << 20
	galleryReadmeName    = "README.md"
	galleryPreviewNote   = "预览仅展示样式（不执行主题脚本）；实际效果以公开状态页为准"
)

// galleryAllowedFiles 是官方主题允许携带的文件与大小上限（与 cmd/theme 注册表安装一致）。
var galleryAllowedFiles = map[string]int{
	themepack.ManifestName: 64 << 10,
	themepack.CSSName:      512 << 10,
	themepack.JSName:       512 << 10,
	galleryReadmeName:      64 << 10,
}

// galleryOrder 固定文件写入/摘要顺序，保证安装结果可复现。
var galleryOrder = []string{themepack.ManifestName, themepack.CSSName, themepack.JSName, galleryReadmeName}

type galleryTheme struct {
	Name        string            `json:"name"`
	Title       string            `json:"title"`
	Description string            `json:"description"`
	Version     string            `json:"version"`
	Author      string            `json:"author"`
	Homepage    string            `json:"homepage"`
	SHA256      string            `json:"sha256"`
	Files       map[string]string `json:"files"`
}

type galleryRegistry struct {
	Schema    int            `json:"schema"`
	UpdatedAt string         `json:"updatedAt"`
	Themes    []galleryTheme `json:"themes"`
}

// galleryPalette 是从主题 CSS 中提取的安全色板（仅 #rgb/#rrggbb 与 Npx 圆角），
// 供管理台生成内联 SVG 缩略图；解析失败/非法值一律回退内置令牌默认值。
type galleryPalette struct {
	Light map[string]string `json:"light"`
	Dark  map[string]string `json:"dark"`
}

type themeGalleryView struct {
	Name             string         `json:"name"`
	Title            string         `json:"title"`
	Description      string         `json:"description"`
	Version          string         `json:"version"`
	Author           string         `json:"author"`
	Homepage         string         `json:"homepage,omitempty"`
	HasCSS           bool           `json:"hasCss"`
	HasJS            bool           `json:"hasJs"`
	Installed        bool           `json:"installed"`
	InstalledVersion string         `json:"installedVersion,omitempty"`
	UpdateAvailable  bool           `json:"updateAvailable"`
	Active           bool           `json:"active"`
	Palette          galleryPalette `json:"palette"`
}

// galleryInstallError 携带 HTTP 状态码的安装错误（4xx 均为可预期失败）。
type galleryInstallError struct {
	status int
	msg    string
}

func (e *galleryInstallError) Error() string { return e.msg }

func galleryErr(status int, format string, args ...any) error {
	return &galleryInstallError{status: status, msg: fmt.Sprintf(format, args...)}
}

var (
	themeGalleryOnce sync.Once
	themeGalleryData *galleryRegistry
	themeGalleryErr  error
	// themeInstallMu 串行化安装/覆盖：两个并发安装同名主题不会互相踩踏。
	themeInstallMu sync.Mutex
)

// officialThemeGallery 返回已解析并校验的内置画廊（只读，调用方不得修改）。
func officialThemeGallery() (*galleryRegistry, error) {
	themeGalleryOnce.Do(func() {
		themeGalleryData, themeGalleryErr = parseThemeGallery(themeGalleryJSON)
	})
	if themeGalleryErr != nil {
		return nil, themeGalleryErr
	}
	return themeGalleryData, nil
}

// parseThemeGallery 解析并完整校验注册表/内置画廊 JSON（严格字段、白名单、摘要）。
func parseThemeGallery(raw []byte) (*galleryRegistry, error) {
	var reg galleryRegistry
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&reg); err != nil {
		return nil, fmt.Errorf("不是合法 JSON: %v", err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return nil, errors.New("只能包含单个 JSON 对象")
	}
	if reg.Schema != gallerySchema {
		return nil, fmt.Errorf("不支持的 schema=%d（期望 %d）", reg.Schema, gallerySchema)
	}
	if len(reg.Themes) == 0 {
		return nil, errors.New("画廊为空")
	}
	if len(reg.Themes) > galleryMaxThemes {
		return nil, fmt.Errorf("主题条目过多（上限 %d）", galleryMaxThemes)
	}
	seen := make(map[string]bool, len(reg.Themes))
	total := 0
	for i := range reg.Themes {
		if err := validateGalleryTheme(&reg.Themes[i]); err != nil {
			return nil, err
		}
		t := &reg.Themes[i]
		if seen[t.Name] {
			return nil, fmt.Errorf("主题 %q 重复", t.Name)
		}
		seen[t.Name] = true
		for _, content := range t.Files {
			total += len(content)
		}
	}
	if total > galleryMaxTotalBytes {
		return nil, fmt.Errorf("画廊总大小超过上限（%d 字节）", galleryMaxTotalBytes)
	}
	return &reg, nil
}

// validateGalleryTheme 是官方的主题信任边界：只信任通过这里的内容。
func validateGalleryTheme(t *galleryTheme) error {
	if !themepack.ValidName(t.Name) {
		return fmt.Errorf("主题名不合法: %q", t.Name)
	}
	prefix := "主题 " + t.Name + ": "
	t.Title = strings.TrimSpace(t.Title)
	t.Description = strings.TrimSpace(t.Description)
	t.Version = strings.TrimSpace(t.Version)
	t.Author = strings.TrimSpace(t.Author)
	t.Homepage = strings.TrimSpace(t.Homepage)
	t.SHA256 = strings.ToLower(strings.TrimSpace(t.SHA256))
	if t.Title == "" {
		t.Title = t.Name
	}
	for _, f := range []struct {
		label string
		val   string
		max   int
	}{
		{"title", t.Title, 80},
		{"description", t.Description, 500},
		{"version", t.Version, 40},
		{"author", t.Author, 80},
	} {
		if utf8.RuneCountInString(f.val) > f.max {
			return fmt.Errorf("%s%s 不能超过 %d 个字符", prefix, f.label, f.max)
		}
	}
	if t.Homepage != "" {
		if utf8.RuneCountInString(t.Homepage) > 300 {
			return fmt.Errorf("%shomepage 过长", prefix)
		}
		u, err := url.Parse(t.Homepage)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("%shomepage 必须是 http(s) 地址", prefix)
		}
	}
	if len(t.Files) == 0 {
		return fmt.Errorf("%s没有文件", prefix)
	}
	for fn, content := range t.Files {
		limit, ok := galleryAllowedFiles[fn]
		if !ok {
			return fmt.Errorf("%s包含不允许的文件 %q", prefix, fn)
		}
		if len(content) > limit {
			return fmt.Errorf("%s文件 %s 超过大小上限（%d 字节）", prefix, fn, limit)
		}
		if strings.ContainsRune(fn, '/') || strings.ContainsRune(fn, '\\') {
			return fmt.Errorf("%s文件名不合法: %q", prefix, fn)
		}
	}
	manifestRaw, ok := t.Files[themepack.ManifestName]
	if !ok {
		return fmt.Errorf("%s缺少 %s", prefix, themepack.ManifestName)
	}
	if _, ok := t.Files[themepack.CSSName]; !ok {
		if _, ok := t.Files[themepack.JSName]; !ok {
			return fmt.Errorf("%s至少需要 %s 或 %s", prefix, themepack.CSSName, themepack.JSName)
		}
	}
	// 预览页把 status.css 内联进 <style>：含 </style 会提前闭合样式标签，必须拒绝。
	if css, ok := t.Files[themepack.CSSName]; ok {
		if strings.Contains(strings.ToLower(css), "</style") {
			return fmt.Errorf("%sstatus.css 不能包含 </style", prefix)
		}
	}
	// 清单与画廊元数据必须一致（且未知字段拒绝，与 themepack.Load 对齐）。
	var m struct {
		Name        string `json:"name"`
		Title       string `json:"title"`
		Description string `json:"description"`
		Version     string `json:"version"`
		Author      string `json:"author"`
	}
	md := json.NewDecoder(strings.NewReader(manifestRaw))
	md.DisallowUnknownFields()
	if err := md.Decode(&m); err != nil {
		return fmt.Errorf("%stheme.json 解析失败: %v", prefix, err)
	}
	if err := md.Decode(&struct{}{}); err != io.EOF {
		return fmt.Errorf("%stheme.json 只能包含单个 JSON 对象", prefix)
	}
	if m.Name != "" && m.Name != t.Name {
		return fmt.Errorf("%stheme.json 的 name 必须与主题名一致", prefix)
	}
	wantTitle := strings.TrimSpace(m.Title)
	if wantTitle == "" {
		wantTitle = t.Name
	}
	wantVersion := strings.TrimSpace(m.Version)
	if wantVersion == "" {
		wantVersion = "1.0.0"
	}
	if wantTitle != t.Title || strings.TrimSpace(m.Description) != t.Description ||
		wantVersion != t.Version || strings.TrimSpace(m.Author) != t.Author {
		return fmt.Errorf("%s画廊元数据与 theme.json 不一致", prefix)
	}
	// 规范摘要与大小写无关，但必须是 64 位十六进制。
	if len(t.SHA256) != 64 {
		return fmt.Errorf("%ssha256 缺失或长度不对", prefix)
	}
	if _, err := hex.DecodeString(t.SHA256); err != nil {
		return fmt.Errorf("%ssha256 不是十六进制", prefix)
	}
	got := themeFilesDigest(t.Files)
	if subtle.ConstantTimeCompare([]byte(got), []byte(t.SHA256)) != 1 {
		return fmt.Errorf("%s摘要校验失败（期望 %s，实际 %s）", prefix, t.SHA256, got)
	}
	return nil
}

// themeFilesDigest 计算规范摘要：SHA256(Σ 按路径排序的 (path+"\n"+content+"\n"))。
// 与 tools/theme-registry.mjs、cmd/theme 的 themeDigest 保持一致。
func themeFilesDigest(files map[string]string) string {
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	h := sha256.New()
	for _, n := range names {
		h.Write([]byte(n))
		h.Write([]byte("\n"))
		h.Write([]byte(files[n]))
		h.Write([]byte("\n"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

var (
	galleryCSSBlockRe    = regexp.MustCompile(`(?s)([^{}]+)\{([^{}]*)\}`)
	galleryCSSDeclRe     = regexp.MustCompile(`--rc-([a-z0-9-]+)\s*:\s*([^;]+)`)
	galleryCSSCommentRe  = regexp.MustCompile(`(?s)/\*.*?\*/`)
	galleryColorRe       = regexp.MustCompile(`^#(?:[0-9a-fA-F]{3}|[0-9a-fA-F]{6})$`)
	galleryRadiusRe      = regexp.MustCompile(`^[0-9]{1,2}px$`)
	galleryPaletteColors = map[string]string{
		"bg": "bg", "panel": "panel", "panel-2": "panel2", "line": "line", "line-2": "line2",
		"fg": "fg", "fg-2": "fg2", "fg-3": "fg3", "accent": "accent", "accent-2": "accent2",
		"ok": "ok", "warn": "warn", "crit": "crit",
	}
	galleryPaletteRadii = map[string]string{"radius": "radius", "radius-sm": "radiusSm"}
	galleryPaletteBase  = map[string]map[string]string{
		"light": {
			"bg": "#f5f6f8", "panel": "#ffffff", "panel2": "#fafbfc", "line": "#e4e7ec", "line2": "#d3d8e0",
			"fg": "#111827", "fg2": "#4b5563", "fg3": "#868f9c", "accent": "#2f5d8a", "accent2": "#3d76ab",
			"ok": "#15803d", "warn": "#b45309", "crit": "#b91c1c", "radius": "10px", "radiusSm": "7px",
		},
		"dark": {
			"bg": "#0d1117", "panel": "#141a22", "panel2": "#1a212b", "line": "#232c38", "line2": "#2f3a49",
			"fg": "#e6edf3", "fg2": "#9ba7b4", "fg3": "#6b7785", "accent": "#6ea8d8", "accent2": "#8bbce5",
			"ok": "#3fb950", "warn": "#d29922", "crit": "#f85149", "radius": "10px", "radiusSm": "7px",
		},
	}
)

// extractGalleryPalette 从主题 CSS 的令牌作用域块中提取色板。
// 只接受固定作用域选择器（浅色 / 深色）与合法色值，其他内容忽略并回退默认值。
func extractGalleryPalette(name, css string) galleryPalette {
	out := galleryPalette{Light: map[string]string{}, Dark: map[string]string{}}
	for k, v := range galleryPaletteBase["light"] {
		out.Light[k] = v
	}
	for k, v := range galleryPaletteBase["dark"] {
		out.Dark[k] = v
	}
	clean := galleryCSSCommentRe.ReplaceAllString(css, "")
	scope := `html[data-theme-pack="` + name + `"]`
	for _, m := range galleryCSSBlockRe.FindAllStringSubmatch(clean, -1) {
		sel := strings.TrimSpace(m[1])
		if !strings.HasPrefix(sel, scope) {
			continue
		}
		rest := strings.TrimSpace(strings.TrimPrefix(sel, scope))
		mode := ""
		switch rest {
		case "":
			mode = "light"
		case `[data-theme="dark"]`, ".dark":
			mode = "dark"
		default:
			continue
		}
		dst := out.Light
		if mode == "dark" {
			dst = out.Dark
		}
		for _, d := range galleryCSSDeclRe.FindAllStringSubmatch(m[2], -1) {
			token, raw := d[1], strings.TrimSpace(d[2])
			if key, ok := galleryPaletteColors[token]; ok && galleryColorRe.MatchString(raw) {
				dst[key] = raw
			} else if key, ok := galleryPaletteRadii[token]; ok && galleryRadiusRe.MatchString(raw) {
				dst[key] = raw
			}
		}
	}
	return out
}

// installedThemeDigest 读取已安装主题的固定文件并计算规范摘要（用于判断是否有更新）。
func installedThemeDigest(root, name string) (string, error) {
	dir := filepath.Join(root, name)
	files := map[string]string{}
	for fn, limit := range galleryAllowedFiles {
		path := filepath.Join(dir, fn)
		fi, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if !fi.Mode().IsRegular() || fi.Size() > int64(limit) {
			return "", errors.New("已安装主题包含非常规文件或超出大小上限")
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		files[fn] = string(b)
	}
	if len(files) == 0 {
		return "", errors.New("已安装主题没有可读文件")
	}
	return themeFilesDigest(files), nil
}

// themeGalleryViews 组装画廊列表 + 当前安装/使用状态。返回的 warning 非空表示
// 内置画廊数据损坏（正常不会发生，由测试与启动期自检守护）。
func (s *Server) themeGalleryViews() (list []themeGalleryView, updatedAt, warning string) {
	list = []themeGalleryView{}
	reg, err := officialThemeGallery()
	if err != nil {
		return list, "", "内置官方主题画廊数据无效：" + err.Error()
	}
	active := strings.TrimSpace(s.st.GetSetting(themePackSetting))
	for _, t := range reg.Themes {
		v := themeGalleryView{
			Name: t.Name, Title: t.Title, Description: t.Description,
			Version: t.Version, Author: t.Author, Homepage: t.Homepage,
			Active:  active != "" && active == t.Name,
			Palette: extractGalleryPalette(t.Name, t.Files[themepack.CSSName]),
		}
		_, v.HasCSS = t.Files[themepack.CSSName]
		_, v.HasJS = t.Files[themepack.JSName]
		if s.themeDir != "" {
			if p, lerr := themepack.Load(s.themeDir, t.Name); lerr == nil {
				v.Installed = true
				v.InstalledVersion = p.Version
				if d, derr := installedThemeDigest(s.themeDir, t.Name); derr == nil &&
					!strings.EqualFold(d, t.SHA256) {
					v.UpdateAvailable = true
				}
			}
		}
		list = append(list, v)
	}
	return list, reg.UpdatedAt, ""
}

// writeThemePackList 响应 GET /api/admin/theme-packs：已安装主题包 + 官方画廊 + 当前选择。
func (s *Server) writeThemePackList(w http.ResponseWriter) {
	active := strings.TrimSpace(s.st.GetSetting(themePackSetting))
	gallery, galleryUpdatedAt, galleryWarning := s.themeGalleryViews()
	out := struct {
		Active           string             `json:"active"`
		Dir              string             `json:"dir"`
		Packs            []themePackView    `json:"packs"`
		Warning          string             `json:"warning,omitempty"`
		Gallery          []themeGalleryView `json:"gallery"`
		GalleryUpdatedAt string             `json:"galleryUpdatedAt,omitempty"`
		GalleryWarning   string             `json:"galleryWarning,omitempty"`
	}{Active: active, Dir: s.themeDir, Packs: []themePackView{}, Gallery: gallery,
		GalleryUpdatedAt: galleryUpdatedAt, GalleryWarning: galleryWarning}
	for _, e := range themepack.Discover(s.themeDir) {
		v := themePackView{Name: e.Name}
		if e.Err != nil {
			v.Error = e.Err.Error()
		} else {
			v.Title = e.Pack.Title
			v.Description = e.Pack.Description
			v.Version = e.Pack.Version
			v.Author = e.Pack.Author
			v.HasCSS = e.Pack.HasCSS
			v.HasJS = e.Pack.HasJS
		}
		out.Packs = append(out.Packs, v)
	}
	if active != "" {
		if _, err := s.activeThemePack(); err != nil {
			out.Warning = fmt.Sprintf("已选择的主题包 %q 不可用，公开状态页已回退为内置主题：%v", active, err)
		}
	}
	writeJSON(w, 200, out)
}

// themePackAction 是 POST/PUT /api/admin/theme-packs 的严格请求体：
//
//	{"name":"<name>"}                       选择主题包；name 为空字符串表示恢复内置外观
//	{"install":"<name>"}                    从内置官方画廊离线安装（不改变当前选择）
//	{"install":"<name>","apply":true}       安装并立即应用
//	{"install":"<name>","force":true}       覆盖已安装的同名主题目录
//
// 三种写法互斥；未知字段、空 body、冲突字段一律 400。
type themePackAction struct {
	Name    *string `json:"name"`
	Install *string `json:"install"`
	Apply   bool    `json:"apply"`
	Force   bool    `json:"force"`
}

// handleThemePackUpdate 处理选择 / 安装 / 安装并应用（写操作，路由为 authAdmin）。
func (s *Server) handleThemePackUpdate(w http.ResponseWriter, r *http.Request) {
	body := http.MaxBytesReader(w, r.Body, 1<<10)
	var in *themePackAction
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		fail(w, 400, "bad json: "+err.Error())
		return
	}
	if in == nil {
		fail(w, 400, "请求体不能为 null")
		return
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		fail(w, 400, "bad json: 只接受单个 JSON 对象")
		return
	}
	if in.Install != nil && in.Name != nil {
		fail(w, 400, "name 与 install 不能同时提供")
		return
	}
	if in.Install == nil && (in.Apply || in.Force) {
		fail(w, 400, "apply 与 force 只能和 install 一起使用")
		return
	}
	if in.Install != nil {
		name := strings.TrimSpace(*in.Install)
		if name == "" {
			fail(w, 400, "install 不能为空")
			return
		}
		if !themepack.ValidName(name) {
			fail(w, 400, "主题名只能包含小写字母、数字与连字符（1–32 位）")
			return
		}
		overwritten, err := s.installOfficialTheme(name, in.Force)
		if err != nil {
			var ie *galleryInstallError
			if errors.As(err, &ie) {
				fail(w, ie.status, ie.msg)
				return
			}
			fail(w, 500, "安装主题失败："+err.Error())
			return
		}
		if in.Apply {
			s.st.SetSetting(themePackSetting, name)
		}
		resp := map[string]any{
			"installed": true, "name": name, "overwritten": overwritten,
			"applied": in.Apply, "saved": in.Apply,
		}
		if p, perr := themepack.Load(s.themeDir, name); perr == nil {
			resp["pack"] = themePackView{Name: p.Name, Title: p.Title, Description: p.Description,
				Version: p.Version, Author: p.Author, HasCSS: p.HasCSS, HasJS: p.HasJS}
		}
		if active := strings.TrimSpace(s.st.GetSetting(themePackSetting)); active != "" {
			resp["active"] = active
		}
		writeJSON(w, 200, resp)
		return
	}
	if in.Name == nil {
		fail(w, 400, "缺少 name 或 install")
		return
	}
	name := strings.TrimSpace(*in.Name)
	if name == "" {
		s.st.SetSetting(themePackSetting, "")
		writeJSON(w, 200, map[string]any{"saved": true, "name": ""})
		return
	}
	if _, err := themepack.Load(s.themeDir, name); err != nil {
		// 选择时就要失败：否则管理员以为已启用，公开页却悄悄回退。
		fail(w, 400, err.Error())
		return
	}
	s.st.SetSetting(themePackSetting, name)
	writeJSON(w, 200, map[string]any{"saved": true, "name": name})
}

// installOfficialTheme 在 <data>/themes/<name>/ 安装内置官方主题（可选覆盖已安装目录）。
func (s *Server) installOfficialTheme(name string, force bool) (overwritten bool, err error) {
	if s.themeDir == "" {
		return false, galleryErr(http.StatusBadRequest, "未配置数据目录，无法安装主题包")
	}
	reg, gerr := officialThemeGallery()
	if gerr != nil {
		return false, galleryErr(http.StatusInternalServerError, "内置官方主题画廊数据无效：%v", gerr)
	}
	var target *galleryTheme
	for i := range reg.Themes {
		if reg.Themes[i].Name == name {
			target = &reg.Themes[i]
			break
		}
	}
	if target == nil {
		return false, galleryErr(http.StatusNotFound, "官方主题画廊中没有主题 %q", name)
	}
	themeInstallMu.Lock()
	defer themeInstallMu.Unlock()
	return installGalleryTheme(s.themeDir, *target, force)
}

// installGalleryTheme 校验、写入并验证一个内置主题；所有失败路径回滚。
func installGalleryTheme(root string, t galleryTheme, force bool) (overwritten bool, err error) {
	// 安装时再次完整校验（不信任内存中的旧数据；失败一律 422）。
	t.Files = cloneStringMap(t.Files)
	if verr := validateGalleryTheme(&t); verr != nil {
		return false, galleryErr(http.StatusUnprocessableEntity, "主题校验失败：%v", verr)
	}
	return installThemeFiles(root, t.Name, t.Files, force, nil)
}

func cloneStringMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// installThemeFiles 把已校验的文件集合安装到 root/<name>/。
//
// 流程：在 root 的父目录（数据目录）创建 0700 临时目录 → 写入 0600 文件 →
// 若覆盖则把旧目录改名为隐藏备份 → 原子改名新目录到目标 → 重新校验（verify，
// 默认为 themepack.Load）→ 成功后删除备份，失败则回滚并恢复旧目录。
// verify 参数仅用于测试注入失败以覆盖回滚路径。
func installThemeFiles(root, name string, files map[string]string, force bool, verify func(root, name string) error) (overwritten bool, err error) {
	if !themepack.ValidName(name) {
		return false, galleryErr(http.StatusBadRequest, "主题名只能包含小写字母、数字与连字符（1–32 位）")
	}
	absRoot, aerr := filepath.Abs(root)
	if aerr != nil {
		return false, galleryErr(http.StatusInternalServerError, "无法解析主题目录：%v", aerr)
	}
	root = filepath.Clean(absRoot)
	target := filepath.Join(root, name)
	if filepath.Dir(target) != root || filepath.Base(target) != name {
		return false, galleryErr(http.StatusBadRequest, "安装路径越界")
	}
	// 准备主题根目录；拒绝符号链接根目录（避免顺着链接写到数据目录之外）。
	if fi, lerr := os.Lstat(root); lerr == nil {
		if !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
			return false, galleryErr(http.StatusConflict, "主题目录不可用（不是普通目录）")
		}
	} else if errors.Is(lerr, os.ErrNotExist) {
		if merr := os.MkdirAll(root, 0o750); merr != nil {
			return false, galleryErr(http.StatusInternalServerError, "创建主题目录失败：%v", merr)
		}
		fi, lerr2 := os.Lstat(root)
		if lerr2 != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
			return false, galleryErr(http.StatusInternalServerError, "主题目录不可用")
		}
	} else {
		return false, galleryErr(http.StatusInternalServerError, "读取主题目录失败：%v", lerr)
	}
	parent := filepath.Dir(root)

	// 目标已存在：默认拒绝（409）；force 时只允许覆盖普通真实目录，符号链接/文件一律拒绝。
	targetExists := false
	if fi, lerr := os.Lstat(target); lerr == nil {
		if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			return false, galleryErr(http.StatusConflict, "目标路径已存在且不是普通主题目录，拒绝覆盖")
		}
		if !force {
			return false, galleryErr(http.StatusConflict, "主题 %q 已安装；如需覆盖请明确使用 force", name)
		}
		targetExists = true
	} else if !errors.Is(lerr, os.ErrNotExist) {
		return false, galleryErr(http.StatusInternalServerError, "检查目标目录失败：%v", lerr)
	}

	stage, serr := os.MkdirTemp(parent, ".theme-stage-")
	if serr != nil {
		return false, galleryErr(http.StatusInternalServerError, "创建临时安装目录失败：%v", serr)
	}
	backup := ""
	movedOld := false
	placedNew := false
	defer func() {
		_ = os.RemoveAll(stage)
		if err != nil {
			if placedNew {
				_ = os.RemoveAll(target)
			}
			if movedOld && backup != "" {
				_ = os.Rename(backup, target)
			}
		} else if movedOld && backup != "" {
			_ = os.RemoveAll(backup)
		}
	}()

	names := make([]string, 0, len(files))
	for fn := range files {
		names = append(names, fn)
	}
	sort.Strings(names)
	for _, fn := range names {
		if _, ok := galleryAllowedFiles[fn]; !ok || strings.ContainsAny(fn, `/\`) {
			return false, galleryErr(http.StatusUnprocessableEntity, "主题包含不允许的文件 %q", fn)
		}
		path := filepath.Join(stage, fn)
		f, oerr := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if oerr != nil {
			return false, galleryErr(http.StatusInternalServerError, "写入 %s 失败：%v", fn, oerr)
		}
		if _, werr := f.WriteString(files[fn]); werr != nil {
			_ = f.Close()
			return false, galleryErr(http.StatusInternalServerError, "写入 %s 失败：%v", fn, werr)
		}
		if cerr := f.Close(); cerr != nil {
			return false, galleryErr(http.StatusInternalServerError, "写入 %s 失败：%v", fn, cerr)
		}
	}

	if targetExists {
		bdir, berr := os.MkdirTemp(parent, ".theme-backup-")
		if berr != nil {
			return false, galleryErr(http.StatusInternalServerError, "创建备份目录失败：%v", berr)
		}
		// rename 需要目标不存在：先把占位目录移除，再把旧主题目录整体挪走。
		if rerr := os.Remove(bdir); rerr != nil {
			return false, galleryErr(http.StatusInternalServerError, "准备备份目录失败：%v", rerr)
		}
		if rerr := os.Rename(target, bdir); rerr != nil {
			return false, galleryErr(http.StatusInternalServerError, "备份已安装主题失败：%v", rerr)
		}
		backup = bdir
		movedOld = true
	}
	if rerr := os.Rename(stage, target); rerr != nil {
		return false, galleryErr(http.StatusInternalServerError, "安装主题失败：%v", rerr)
	}
	placedNew = true
	check := verify
	if check == nil {
		check = func(r, n string) error {
			_, lerr := themepack.Load(r, n)
			return lerr
		}
	}
	if verr := check(root, name); verr != nil {
		return false, galleryErr(http.StatusUnprocessableEntity, "主题校验失败（已回滚）：%v", verr)
	}
	overwritten = targetExists
	return overwritten, nil
}

// ---- 预览 ----

// handleThemePreview 输出仅供同源管理台 iframe 嵌入的主题预览页。
// 只内联已校验的 CSS（tokens.css + 预览骨架 + 主题 status.css），不执行 status.js。
func (s *Server) handleThemePreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	q := r.URL.Query()
	for k := range q {
		if k != "preview" && k != "mode" {
			fail(w, http.StatusBadRequest, "不支持的查询参数："+k)
			return
		}
	}
	if len(q["preview"]) != 1 {
		fail(w, http.StatusBadRequest, "必须且只能提供一个 preview 参数")
		return
	}
	name := strings.TrimSpace(q.Get("preview"))
	if !themepack.ValidName(name) {
		fail(w, http.StatusBadRequest, "主题名不合法")
		return
	}
	mode := "light"
	if vals, ok := q["mode"]; ok {
		if len(vals) != 1 {
			fail(w, http.StatusBadRequest, "mode 只能出现一次")
			return
		}
		mode = strings.ToLower(strings.TrimSpace(vals[0]))
	}
	if mode != "light" && mode != "dark" {
		fail(w, http.StatusBadRequest, "mode 只能是 light 或 dark")
		return
	}
	reg, gerr := officialThemeGallery()
	if gerr != nil {
		fail(w, http.StatusInternalServerError, "内置官方主题画廊数据无效："+gerr.Error())
		return
	}
	var target *galleryTheme
	for i := range reg.Themes {
		if reg.Themes[i].Name == name {
			target = &reg.Themes[i]
			break
		}
	}
	if target == nil {
		fail(w, http.StatusNotFound, "官方主题画廊中没有主题 "+name)
		return
	}
	page, perr := renderThemePreview(*target, mode)
	if perr != nil {
		fail(w, http.StatusInternalServerError, "生成主题预览失败："+perr.Error())
		return
	}
	// 预览页只允许同源管理台嵌入：覆盖 withCommon 的 DENY / frame-ancestors 'none'。
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Frame-Options", "SAMEORIGIN")
	w.Header().Set("Content-Security-Policy",
		"default-src 'none'; style-src 'unsafe-inline'; img-src data:; base-uri 'none'; form-action 'none'; frame-ancestors 'self'")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = io.WriteString(w, page)
}

// renderThemePreview 生成简化公开状态页预览（真实令牌 + 主题 status.css）。
func renderThemePreview(t galleryTheme, mode string) (string, error) {
	tokens, err := assets.ReadFile("dist/tokens.css")
	if err != nil {
		return "", err
	}
	css := t.Files[themepack.CSSName]
	if strings.Contains(strings.ToLower(css), "</style") {
		return "", errors.New("主题样式包含不允许的 </style")
	}
	title := html.EscapeString(t.Title)
	name := html.EscapeString(t.Name)
	modeLabel := "浅色"
	if mode == "dark" {
		modeLabel = "深色"
	}
	var b strings.Builder
	b.Grow(len(tokens) + len(css) + len(galleryPreviewKitCSS) + 4096)
	b.WriteString("<!DOCTYPE html>\n<html lang=\"zh-CN\" data-theme-pack=\"")
	b.WriteString(name)
	b.WriteString("\" data-theme=\"")
	b.WriteString(mode)
	b.WriteString("\">\n<head>\n<meta charset=\"utf-8\">\n<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n<meta name=\"robots\" content=\"noindex\">\n")
	b.WriteString("<title>主题预览 · ")
	b.WriteString(title)
	b.WriteString("</title>\n<style>\n")
	b.Write(tokens)
	b.WriteString("\n</style>\n<style>\n")
	b.WriteString(galleryPreviewKitCSS)
	b.WriteString("\n</style>\n<style>\n/* 官方主题 status.css（已校验摘要；仅样式，不执行脚本） */\n")
	b.WriteString(css)
	b.WriteString("\n</style>\n</head>\n<body>\n")
	b.WriteString(`<header class="topbar"><div class="topbar-inner">
  <div class="brand"><span class="brand-mark" aria-hidden="true"><i></i><i></i><i></i></span>
    <div class="brand-text"><h1>Rollcall 服务状态</h1>
      <div class="brand-sub"><span class="live-dot"></span><span>实时连接</span><span class="sep"></span><span>更新于 刚刚</span></div>
    </div>
  </div>
  <div class="top-actions"><span class="btn small">EN</span><span class="btn small">◐</span><span class="btn small primary">管理登录</span></div>
</div></header>
<main class="wrap">
  <section class="hero-card"><div class="hero-inner">
    <div class="hero-main">
      <div class="hero-status"><span class="status-orb warn"></span>
        <div><h2 class="hero-title">部分服务响应波动</h2><div class="hero-sub">1 个节点延迟偏高，1 个节点离线，其余运行正常</div></div>
      </div>
      <div class="hero-health"><div class="health-ring warn"><span>97.6%</span></div>
        <div class="health-copy"><b>2/4 节点在线</b><span>过去 24 小时可用率</span></div>
      </div>
    </div>
    <div class="kpis">
      <div class="kpi"><div class="kpi-l">节点在线</div><div class="kpi-v">2<small> / 4</small></div><div class="kpi-f">2 台需要关注</div></div>
      <div class="kpi"><div class="kpi-l">24 小时可用率</div><div class="kpi-v">97.6<small>%</small></div><div class="kpi-f">近 7 天 99.1%</div></div>
      <div class="kpi"><div class="kpi-l">平均响应</div><div class="kpi-v">128<small> ms</small></div><div class="kpi-f">过去 1 小时</div></div>
    </div>
  </div></section>
  <div class="node-grid">
    <article class="node-card state-online">
      <div class="nc-head"><div class="nc-id"><span class="status-dot"></span><div><div class="nc-name">香港 · HKG-01</div><div class="nc-meta">HKG · 32 ms</div></div></div><span class="badge ok">在线</span></div>
      <div class="nc-metrics">
        <div class="metric"><span>CPU</span><div class="bar"><i style="width:24%"></i></div><b>24%</b></div>
        <div class="metric"><span>内存</span><div class="bar"><i style="width:46%"></i></div><b>46%</b></div>
      </div>
      <div class="nc-foot"><span>24 小时可用率</span><b>99.98%</b></div>
    </article>
    <article class="node-card state-online">
      <div class="nc-head"><div class="nc-id"><span class="status-dot"></span><div><div class="nc-name">东京 · TYO-02</div><div class="nc-meta">TYO · 48 ms</div></div></div><span class="badge ok">在线</span></div>
      <div class="nc-metrics">
        <div class="metric"><span>CPU</span><div class="bar"><i style="width:37%"></i></div><b>37%</b></div>
        <div class="metric"><span>内存</span><div class="bar"><i style="width:58%"></i></div><b>58%</b></div>
      </div>
      <div class="nc-foot"><span>24 小时可用率</span><b>99.96%</b></div>
    </article>
    <article class="node-card state-attention">
      <div class="nc-head"><div class="nc-id"><span class="status-dot warn"></span><div><div class="nc-name">新加坡 · SIN-03</div><div class="nc-meta">SIN · 186 ms</div></div></div><span class="badge warn">延迟偏高</span></div>
      <div class="nc-metrics">
        <div class="metric"><span>CPU</span><div class="bar warn"><i style="width:81%"></i></div><b>81%</b></div>
        <div class="metric"><span>内存</span><div class="bar"><i style="width:64%"></i></div><b>64%</b></div>
      </div>
      <div class="nc-foot"><span>24 小时可用率</span><b>98.72%</b></div>
    </article>
    <article class="node-card state-offline">
      <div class="nc-head"><div class="nc-id"><span class="status-dot crit"></span><div><div class="nc-name">法兰克福 · FRA-04</div><div class="nc-meta">FRA · 无响应</div></div></div><span class="badge crit">离线</span></div>
      <div class="nc-metrics">
        <div class="metric"><span>CPU</span><div class="bar crit"><i style="width:0%"></i></div><b>—</b></div>
        <div class="metric"><span>内存</span><div class="bar crit"><i style="width:0%"></i></div><b>—</b></div>
      </div>
      <div class="nc-foot"><span>24 小时可用率</span><b>91.40%</b></div>
    </article>
  </div>
  <section class="panel">
    <div class="panel-head"><h3>服务探测</h3><span>HTTP · TCP · DNS</span></div>
    <div class="svc-row"><span class="status-dot"></span><span class="svc-name">主站 HTTPS</span><span class="svc-url">https://example.com</span><span class="badge ok">正常</span><span class="svc-lat">86 ms</span><span class="btn small">详情</span></div>
    <div class="svc-row"><span class="status-dot warn"></span><span class="svc-name">对象存储</span><span class="svc-url">https://cdn.example.com</span><span class="badge warn">偏慢</span><span class="svc-lat">412 ms</span><span class="btn small">详情</span></div>
    <div class="svc-row"><span class="status-dot crit"></span><span class="svc-name">备份接口</span><span class="svc-url">tcp://backup.example.com:443</span><span class="badge crit">失败</span><span class="svc-lat">—</span><span class="btn small">详情</span></div>
  </section>
  <footer class="page-foot"><span>`)
	b.WriteString(galleryPreviewNote)
	b.WriteString(`</span><span>主题 · `)
	b.WriteString(title)
	b.WriteString(" · ")
	b.WriteString(name)
	b.WriteString(" · ")
	b.WriteString(modeLabel)
	b.WriteString(` · </span></footer>
</main>
</body>
</html>`)
	return b.String(), nil
}

// galleryPreviewKitCSS 是简化公开状态页骨架：全部颜色取自共享令牌（--rc-*），
// 因此官方主题只覆盖令牌就能在预览里看到真实配色；类名尽量与公开状态页一致，
// 主题对 .topbar / .hero-card / .node-card / .panel 的细节修饰也会生效。
const galleryPreviewKitCSS = `*,*::before,*::after{box-sizing:border-box}
html,body{margin:0;padding:0}
html{color-scheme:light}
html[data-theme="dark"]{color-scheme:dark}
body{min-height:100vh;background:var(--rc-bg);color:var(--rc-fg);font-family:var(--rc-font-sans);font-size:13px;line-height:1.55;-webkit-font-smoothing:antialiased;background-image:radial-gradient(820px 380px at 8% -12%,var(--rc-accent-soft),transparent 62%)}
h1,h2,h3,p{margin:0}
.wrap{max-width:980px;margin:0 auto;padding:18px 20px 26px;display:flex;flex-direction:column;gap:14px}
.topbar{position:sticky;top:0;z-index:2;border-bottom:1px solid var(--rc-line);background:var(--rc-bg)}
.topbar-inner{max-width:980px;margin:0 auto;padding:10px 20px;display:flex;align-items:center;justify-content:space-between;gap:14px}
.brand{display:flex;align-items:center;gap:10px;min-width:0}
.brand-mark{width:34px;height:34px;border-radius:10px;background:var(--rc-accent);display:flex;align-items:flex-end;justify-content:center;gap:3px;padding:8px;flex:none}
.brand-mark i{display:block;width:4px;border-radius:2px;background:rgba(255,255,255,.92)}
.brand-mark i:nth-child(1){height:8px}.brand-mark i:nth-child(2){height:13px}.brand-mark i:nth-child(3){height:10px}
.brand-text h1{font-size:14px;font-weight:700;color:var(--rc-fg);line-height:1.3}
.brand-sub{display:flex;align-items:center;gap:6px;font-size:11px;color:var(--rc-fg-3)}
.live-dot{width:6px;height:6px;border-radius:50%;background:var(--rc-ok)}
.sep{width:1px;height:10px;background:var(--rc-line-2)}
.top-actions{display:flex;align-items:center;gap:8px}
.btn{display:inline-flex;align-items:center;justify-content:center;gap:6px;padding:5px 11px;border-radius:var(--rc-radius-sm);border:1px solid var(--rc-line-2);background:var(--rc-panel);color:var(--rc-fg);font-size:12px;font-weight:600;line-height:1.5;white-space:nowrap}
.btn.primary{background:var(--rc-accent);border-color:var(--rc-accent);color:#fff}
.btn.small{padding:4px 9px;font-size:11px}
.hero-card{background:var(--rc-panel);border:1px solid var(--rc-line);border-radius:var(--rc-radius);padding:16px 18px;box-shadow:0 8px 22px rgba(16,24,40,.05)}
.hero-inner{display:flex;flex-direction:column;gap:14px}
.hero-main{display:flex;align-items:center;justify-content:space-between;gap:16px;flex-wrap:wrap}
.hero-status{display:flex;align-items:center;gap:11px}
.status-orb{width:12px;height:12px;border-radius:50%;background:var(--rc-ok);box-shadow:0 0 0 5px var(--rc-ok-soft);flex:none}
.status-orb.warn{background:var(--rc-warn);box-shadow:0 0 0 5px var(--rc-warn-soft)}
.hero-title{font-size:17px;font-weight:700;color:var(--rc-fg)}
.hero-sub{font-size:12px;color:var(--rc-fg-2);margin-top:2px}
.hero-health{display:flex;align-items:center;gap:10px}
.health-ring{width:58px;height:58px;border-radius:50%;border:5px solid var(--rc-ok);border-right-color:var(--rc-ok-soft);display:flex;align-items:center;justify-content:center;font-family:var(--rc-font-mono);font-size:11.5px;font-weight:700;color:var(--rc-fg);flex:none}
.health-ring.warn{border-color:var(--rc-warn);border-right-color:var(--rc-warn-soft)}
.health-copy{display:flex;flex-direction:column;gap:2px;font-size:11px;color:var(--rc-fg-3)}
.health-copy b{font-size:12px;color:var(--rc-fg)}
.kpis{display:grid;grid-template-columns:repeat(3,minmax(0,1fr));gap:8px}
.kpi{border:1px solid var(--rc-line);border-radius:var(--rc-radius-sm);padding:8px 10px;background:var(--rc-panel-2)}
.kpi-l{font-size:10.5px;color:var(--rc-fg-3)}
.kpi-v{font-size:18px;font-weight:700;color:var(--rc-fg);font-variant-numeric:tabular-nums;line-height:1.3}
.kpi-v small{font-size:11px;font-weight:500;color:var(--rc-fg-3)}
.kpi-f{font-size:10.5px;color:var(--rc-fg-3)}
.node-grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(220px,1fr));gap:10px}
.node-card{background:var(--rc-panel);border:1px solid var(--rc-line);border-radius:var(--rc-radius);padding:12px 13px;display:flex;flex-direction:column;gap:9px;min-width:0}
.nc-head{display:flex;align-items:center;justify-content:space-between;gap:8px}
.nc-id{display:flex;align-items:center;gap:8px;min-width:0}
.status-dot{width:8px;height:8px;border-radius:50%;background:var(--rc-ok);flex:none}
.status-dot.warn{background:var(--rc-warn)}
.status-dot.crit{background:var(--rc-crit)}
.nc-name{font-size:12.5px;font-weight:600;color:var(--rc-fg);white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
.nc-meta{font-size:10.5px;color:var(--rc-fg-3)}
.badge{display:inline-flex;align-items:center;padding:1px 7px;border-radius:999px;font-size:10.5px;font-weight:600;line-height:1.6;white-space:nowrap}
.badge.ok{color:var(--rc-ok);background:var(--rc-ok-soft)}
.badge.warn{color:var(--rc-warn);background:var(--rc-warn-soft)}
.badge.crit{color:var(--rc-crit);background:var(--rc-crit-soft)}
.badge.mute{color:var(--rc-fg-2);background:var(--rc-panel-2)}
.badge.info{color:var(--rc-accent);background:var(--rc-accent-soft)}
.nc-metrics{display:flex;flex-direction:column;gap:5px}
.metric{display:flex;align-items:center;gap:8px;font-size:11px;color:var(--rc-fg-2)}
.metric span{width:36px;color:var(--rc-fg-3)}
.metric b{margin-left:auto;font-family:var(--rc-font-mono);font-size:11px;color:var(--rc-fg)}
.bar{flex:1;height:5px;border-radius:999px;background:var(--rc-panel-2);overflow:hidden}
.bar i{display:block;height:100%;border-radius:999px;background:var(--rc-accent)}
.bar.warn i{background:var(--rc-warn)}
.bar.crit i{background:var(--rc-crit)}
.nc-foot{display:flex;align-items:baseline;justify-content:space-between;gap:8px;border-top:1px dashed var(--rc-line);padding-top:7px;font-size:10.5px;color:var(--rc-fg-3)}
.nc-foot b{font-family:var(--rc-font-mono);font-size:12px;color:var(--rc-fg)}
.panel{background:var(--rc-panel);border:1px solid var(--rc-line);border-radius:var(--rc-radius);padding:13px 14px;display:flex;flex-direction:column;gap:8px}
.panel-head{display:flex;align-items:baseline;justify-content:space-between;gap:8px}
.panel-head h3{font-size:12.5px;font-weight:700;color:var(--rc-fg)}
.panel-head span{font-size:10.5px;color:var(--rc-fg-3)}
.svc-row{display:flex;align-items:center;gap:8px;padding:6px 0;border-top:1px solid var(--rc-line);font-size:12px;min-width:0}
.svc-row:first-of-type{border-top:0;padding-top:0}
.svc-row .svc-name{font-weight:600;color:var(--rc-fg);white-space:nowrap}
.svc-row .svc-url{color:var(--rc-fg-3);font-size:10.5px;font-family:var(--rc-font-mono);min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;flex:1}
.svc-row .svc-lat{font-family:var(--rc-font-mono);font-size:11px;color:var(--rc-fg-2);white-space:nowrap}
.page-foot{display:flex;justify-content:space-between;gap:10px;flex-wrap:wrap;font-size:10.5px;color:var(--rc-fg-3)}
@media (max-width:640px){.wrap{padding:12px 12px 20px}.topbar-inner{padding:9px 12px}.kpis{grid-template-columns:1fr 1fr}.top-actions .btn:not(.primary){display:none}.svc-url{display:none}}`
