package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/motao123/rollcall/internal/auth"
	"github.com/motao123/rollcall/internal/store"
	"github.com/motao123/rollcall/internal/themepack"
)

type themePackListResp struct {
	Active           string             `json:"active"`
	Dir              string             `json:"dir"`
	Packs            []themePackView    `json:"packs"`
	Warning          string             `json:"warning"`
	Gallery          []themeGalleryView `json:"gallery"`
	GalleryUpdatedAt string             `json:"galleryUpdatedAt"`
	GalleryWarning   string             `json:"galleryWarning"`
}

func newGalleryTestServer(t *testing.T) (*Server, string) {
	t.Helper()
	dataDir := t.TempDir()
	st := store.New(dataDir)
	enablePublicStatus(st)
	srv := New(st, nil, nil, Config{AdminToken: themeTestToken, DataDir: dataDir})
	return srv, dataDir
}

func galleryList(t *testing.T, srv *Server) themePackListResp {
	t.Helper()
	w := doThemeReq(t, srv, http.MethodGet, "/api/admin/theme-packs", themeTestToken, "")
	if w.Code != http.StatusOK {
		t.Fatalf("画廊列表应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	var out themePackListResp
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("解析画廊列表失败: %v (%s)", err, w.Body.String())
	}
	return out
}

func galleryEntry(t *testing.T, list themePackListResp, name string) themeGalleryView {
	t.Helper()
	for _, g := range list.Gallery {
		if g.Name == name {
			return g
		}
	}
	t.Fatalf("画廊缺少主题 %q", name)
	return themeGalleryView{}
}

func listDirNames(t *testing.T, dir string) []string {
	t.Helper()
	des, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		t.Fatal(err)
	}
	out := make([]string, 0, len(des))
	for _, de := range des {
		out = append(out, de.Name())
	}
	sort.Strings(out)
	return out
}

// TestOfficialThemeGalleryEmbeddedData 锁定内置官方的数据完整性：
// theme_gallery.json（嵌入）== themes/index.json == examples/themes/*，
// 每套主题通过 themepack 校验、只含白名单文件、纯 CSS（仅 aurora-minimal 保留示例脚本）。
func TestOfficialThemeGalleryEmbeddedData(t *testing.T) {
	reg, err := officialThemeGallery()
	if err != nil {
		t.Fatalf("内置画廊解析失败: %v", err)
	}
	names := make([]string, 0, len(reg.Themes))
	byName := map[string]galleryTheme{}
	for _, th := range reg.Themes {
		names = append(names, th.Name)
		byName[th.Name] = th
	}
	if len(reg.Themes) < 5 {
		t.Fatalf("官方主题至少需要 5 套，实际 %d: %v", len(reg.Themes), names)
	}
	for _, want := range []string{"aurora-minimal", "nord-frost", "solarized-light", "tokyo-night", "dracula"} {
		if _, ok := byName[want]; !ok {
			t.Errorf("官方画廊缺少主题 %q（实际 %v）", want, names)
		}
	}
	if reg.UpdatedAt == "" {
		t.Error("画廊缺少 updatedAt")
	}
	if _, ok := byName["aurora-minimal"].Files[themepack.JSName]; !ok {
		t.Error("aurora-minimal 应保留示例 status.js")
	}

	// 与仓库单一事实源 themes/index.json 严格同步（逐字节）。
	rawRegistry, rerr := os.ReadFile(filepath.Join("..", "..", "themes", "index.json"))
	if rerr != nil {
		t.Fatalf("读取 themes/index.json 失败: %v", rerr)
	}
	if !bytes.Equal(bytes.TrimSpace(rawRegistry), bytes.TrimSpace(themeGalleryJSON)) {
		t.Fatal("internal/web/theme_gallery.json 与 themes/index.json 不一致（请重新生成并同步嵌入副本）")
	}
	var fileReg galleryRegistry
	if jerr := json.Unmarshal(rawRegistry, &fileReg); jerr != nil {
		t.Fatalf("themes/index.json 不是合法 JSON: %v", jerr)
	}
	if !reflect.DeepEqual(*reg, fileReg) {
		t.Fatal("内置画廊解析结果与 themes/index.json 不一致")
	}

	// 与 examples/themes/* 严格同步：文件集合、内容逐字节一致。
	srcRoot := filepath.Join("..", "..", "examples", "themes")
	srcNames := listDirNames(t, srcRoot)
	if !reflect.DeepEqual(srcNames, names) {
		t.Errorf("examples/themes 目录与注册表主题集合不一致: dirs=%v registry=%v", srcNames, names)
	}
	for _, th := range reg.Themes {
		dir := filepath.Join(srcRoot, th.Name)
		fileNames := listDirNames(t, dir)
		wantFiles := make([]string, 0, len(th.Files))
		for fn := range th.Files {
			wantFiles = append(wantFiles, fn)
		}
		sort.Strings(wantFiles)
		if !reflect.DeepEqual(fileNames, wantFiles) {
			t.Errorf("主题 %s 的示例文件集合 %v 与注册表 %v 不一致", th.Name, fileNames, wantFiles)
		}
		for fn, want := range th.Files {
			got, ferr := os.ReadFile(filepath.Join(dir, fn))
			if ferr != nil {
				t.Errorf("读取示例文件失败 %s/%s: %v", th.Name, fn, ferr)
				continue
			}
			if string(got) != want {
				t.Errorf("主题 %s 的 %s 与注册表内容不一致（请运行 node tools/theme-registry.mjs）", th.Name, fn)
			}
		}
	}

	// 内容规范：纯 CSS、自包含、均使用主题作用域与真实令牌覆盖。
	for _, th := range reg.Themes {
		css, ok := th.Files[themepack.CSSName]
		if !ok || strings.TrimSpace(css) == "" {
			t.Errorf("主题 %s 缺少 status.css", th.Name)
			continue
		}
		if !strings.Contains(css, `html[data-theme-pack="`+th.Name+`"]`) {
			t.Errorf("主题 %s 的 CSS 未用 html[data-theme-pack=\"%s\"] 限定作用域", th.Name, th.Name)
		}
		if !strings.Contains(css, `html[data-theme-pack="`+th.Name+`"][data-theme="dark"]`) {
			t.Errorf("主题 %s 缺少深色作用域色板", th.Name)
		}
		for _, banned := range []string{"</style", "@import", "url(", "http://", "https://", "expression("} {
			if strings.Contains(strings.ToLower(css), banned) {
				t.Errorf("主题 %s 的 CSS 含不允许内容 %q（预览内联/离线约束）", th.Name, banned)
			}
		}
		if strings.Contains(strings.ToLower(css), "<script") {
			t.Errorf("主题 %s 的 CSS 含 <script", th.Name)
		}
		if th.Name == "aurora-minimal" {
			js := th.Files[themepack.JSName]
			if !strings.Contains(js, "aurora-minimal") {
				t.Error("aurora-minimal 的 status.js 内容异常")
			}
		} else {
			if _, hasJS := th.Files[themepack.JSName]; hasJS {
				t.Errorf("主题 %s 应为纯 CSS（不携带 status.js）", th.Name)
			}
		}
		if len(th.Files) > 4 {
			t.Errorf("主题 %s 文件数超过白名单上限: %v", th.Name, th.Files)
		}
		// 缩略图色板必须来自该主题 CSS（区别于默认令牌）。
		pal := extractGalleryPalette(th.Name, css)
		if pal.Light["accent"] == "" || pal.Dark["accent"] == "" {
			t.Errorf("主题 %s 未能提取色板", th.Name)
		}
		if pal.Light["accent"] == galleryPaletteBase["light"]["accent"] &&
			pal.Dark["accent"] == galleryPaletteBase["dark"]["accent"] {
			t.Errorf("主题 %s 色板与默认令牌完全相同（未被解析？）", th.Name)
		}
		if !galleryColorRe.MatchString(pal.Light["bg"]) || !galleryColorRe.MatchString(pal.Dark["bg"]) {
			t.Errorf("主题 %s 色板含非法颜色: %+v", th.Name, pal)
		}
	}

	// 每套主题都能离线安装并通过 themepack.Load；只写入白名单文件；无残留临时目录。
	for _, th := range reg.Themes {
		dataDir := t.TempDir()
		if _, ierr := installGalleryTheme(filepath.Join(dataDir, "themes"), th, false); ierr != nil {
			t.Errorf("主题 %s 离线安装失败: %v", th.Name, ierr)
			continue
		}
		pack, lerr := themepack.Load(filepath.Join(dataDir, "themes"), th.Name)
		if lerr != nil {
			t.Errorf("主题 %s 安装后未通过 themepack.Load: %v", th.Name, lerr)
			continue
		}
		if pack.Title != th.Title || pack.Version != th.Version || !pack.HasCSS {
			t.Errorf("主题 %s 安装后元数据异常: %+v", th.Name, pack)
		}
		gotFiles := listDirNames(t, filepath.Join(dataDir, "themes", th.Name))
		wantFiles := make([]string, 0, len(th.Files))
		for fn := range th.Files {
			wantFiles = append(wantFiles, fn)
		}
		sort.Strings(wantFiles)
		if !reflect.DeepEqual(gotFiles, wantFiles) {
			t.Errorf("主题 %s 安装后文件集合 %v != %v", th.Name, gotFiles, wantFiles)
		}
		if leftovers := listDirNames(t, dataDir); !reflect.DeepEqual(leftovers, []string{"themes"}) {
			t.Errorf("主题 %s 安装后留下临时文件: %v", th.Name, leftovers)
		}
		if runtime.GOOS != "windows" {
			if fi, serr := os.Stat(filepath.Join(dataDir, "themes")); serr != nil || fi.Mode().Perm() != 0o750 {
				t.Errorf("主题根目录权限应为 0750: %v %v", fi, serr)
			}
			for fn := range th.Files {
				path := filepath.Join(dataDir, "themes", th.Name, fn)
				if fi, serr := os.Stat(path); serr != nil || fi.Mode().Perm() != 0o600 {
					t.Errorf("主题 %s 文件 %s 权限应为 0600: %v %v", th.Name, fn, fi, serr)
				}
			}
			if fi, serr := os.Stat(filepath.Join(dataDir, "themes", th.Name)); serr != nil || fi.Mode().Perm() != 0o700 {
				t.Errorf("主题 %s 目录权限应为 0700: %v %v", th.Name, fi, serr)
			}
		}
	}
}

func TestThemeGalleryListInstallApply(t *testing.T) {
	srv, dataDir := newGalleryTestServer(t)

	// 列表：认证 + 画廊 + 初始未安装。
	if w := doThemeReq(t, srv, http.MethodGet, "/api/admin/theme-packs", "", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("未授权读取画廊应 401，实际 %d", w.Code)
	}
	list := galleryList(t, srv)
	if list.GalleryWarning != "" || len(list.Gallery) < 5 || len(list.Packs) != 0 || list.Active != "" {
		t.Fatalf("初始画廊列表异常: %+v", list)
	}
	for _, g := range list.Gallery {
		if g.Installed || g.Active || g.UpdateAvailable || len(g.Palette.Light) == 0 || len(g.Palette.Dark) == 0 {
			t.Fatalf("初始画廊条目异常: %+v", g)
		}
	}

	// 写操作需要管理权限（未授权 401）。
	for _, body := range []string{
		`{"install":"nord-frost"}`, `{"install":"nord-frost","apply":true}`, `{"name":"nord-frost"}`,
	} {
		if w := doThemeReq(t, srv, http.MethodPost, "/api/admin/theme-packs", "", body); w.Code != http.StatusUnauthorized {
			t.Fatalf("未授权写操作 %s 应 401，实际 %d", body, w.Code)
		}
	}

	// 严格请求体解析：未知字段、冲突组合、非法名称、不存在主题、大小写/穿越等一律 4xx。
	bad := []struct {
		body string
		code int
	}{
		{`{}`, 400},
		{`null`, 400},
		{`[]`, 400},
		{`{"install":"nord-frost"} x`, 400},
		{`{"install":"nord-frost","x":1}`, 400},
		{`{"install":""}`, 400},
		{`{"install":"../evil"}`, 400},
		{`{"install":"Nord-Frost"}`, 400},
		{`{"install":"nord-frost","name":"dracula"}`, 400},
		{`{"install":"nord-frost","force":"yes"}`, 400},
		{`{"install":"nord-frost","apply":"yes"}`, 400},
		{`{"apply":true}`, 400},
		{`{"force":true}`, 400},
		{`{"name":"nord-frost","apply":true}`, 400},
		{`{"install":"missing"}`, 404},
		{`{"install":"aurora"}`, 404},
	}
	for _, tc := range bad {
		if w := doThemeReq(t, srv, http.MethodPost, "/api/admin/theme-packs", themeTestToken, tc.body); w.Code != tc.code {
			t.Errorf("请求 %s 应 %d，实际 %d: %s", tc.body, tc.code, w.Code, w.Body.String())
		}
	}
	if entries := listDirNames(t, filepath.Join(dataDir, "themes")); len(entries) != 0 {
		t.Fatalf("非法安装请求不应写入主题目录: %v", entries)
	}

	// 安装并应用 aurora-minimal（带示例脚本）：文件落盘、设置生效、公开页注入。
	w := doThemeReq(t, srv, http.MethodPost, "/api/admin/theme-packs", themeTestToken, `{"install":"aurora-minimal","apply":true}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"installed":true`) ||
		!strings.Contains(w.Body.String(), `"applied":true`) {
		t.Fatalf("安装并应用失败: %d %s", w.Code, w.Body.String())
	}
	for _, fn := range []string{"theme.json", "status.css", "status.js", "README.md"} {
		if fi, err := os.Stat(filepath.Join(dataDir, "themes", "aurora-minimal", fn)); err != nil || fi.Size() == 0 {
			t.Fatalf("安装后缺少 %s: %v", fn, err)
		}
	}
	if srv.st.GetSetting(themePackSetting) != "aurora-minimal" {
		t.Fatalf("安装并应用未写入选择: %q", srv.st.GetSetting(themePackSetting))
	}
	page := doThemeReq(t, srv, http.MethodGet, "/status", "", "").Body.String()
	for _, want := range []string{
		`data-theme-pack="aurora-minimal"`,
		`<link rel="stylesheet" href="/themes/aurora-minimal/status.css">`,
		`<script src="/themes/aurora-minimal/status.js"></script>`,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("公开页缺少 %q", want)
		}
	}
	if w := doThemeReq(t, srv, http.MethodGet, "/themes/aurora-minimal/status.css", "", ""); w.Code != http.StatusOK {
		t.Fatalf("已安装主题资源应可访问，实际 %d", w.Code)
	}

	list = galleryList(t, srv)
	aurora := galleryEntry(t, list, "aurora-minimal")
	if !aurora.Installed || !aurora.Active || aurora.UpdateAvailable || !aurora.HasJS {
		t.Fatalf("安装后画廊状态异常: %+v", aurora)
	}
	if len(list.Packs) != 1 || list.Packs[0].Name != "aurora-minimal" || list.Packs[0].Error != "" {
		t.Fatalf("已安装主题包列表异常: %+v", list.Packs)
	}

	// 已安装：默认拒绝（409），不破坏现有文件；显式 force 才覆盖并清理旧目录中的杂项文件。
	marker := filepath.Join(dataDir, "themes", "aurora-minimal", "notes.txt")
	if err := os.WriteFile(marker, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if w := doThemeReq(t, srv, http.MethodPost, "/api/admin/theme-packs", themeTestToken, `{"install":"aurora-minimal"}`); w.Code != http.StatusConflict {
		t.Fatalf("重复安装应 409，实际 %d: %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("409 时不应改动已安装目录")
	}
	w = doThemeReq(t, srv, http.MethodPost, "/api/admin/theme-packs", themeTestToken, `{"install":"aurora-minimal","force":true}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"overwritten":true`) ||
		!strings.Contains(w.Body.String(), `"applied":false`) {
		t.Fatalf("force 覆盖失败: %d %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("force 覆盖应完整替换旧目录（旧杂项文件不应保留）")
	}
	if srv.st.GetSetting(themePackSetting) != "aurora-minimal" {
		t.Fatal("仅安装（未 apply）不应改变当前选择")
	}

	// 仅安装 nord-frost：不改变当前选择；随后用既有 {"name":...} 接口应用。
	w = doThemeReq(t, srv, http.MethodPost, "/api/admin/theme-packs", themeTestToken, `{"install":"nord-frost"}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"applied":false`) {
		t.Fatalf("仅安装失败: %d %s", w.Code, w.Body.String())
	}
	if srv.st.GetSetting(themePackSetting) != "aurora-minimal" {
		t.Fatal("仅安装不应改变当前选择")
	}
	list = galleryList(t, srv)
	nord := galleryEntry(t, list, "nord-frost")
	if !nord.Installed || nord.Active || nord.HasJS || nord.UpdateAvailable {
		t.Fatalf("nord-frost 安装状态异常: %+v", nord)
	}
	if w := doThemeReq(t, srv, http.MethodPut, "/api/admin/theme-packs", themeTestToken, `{"name":"nord-frost"}`); w.Code != http.StatusOK {
		t.Fatalf("应用已安装主题失败: %d %s", w.Code, w.Body.String())
	}
	if srv.st.GetSetting(themePackSetting) != "nord-frost" {
		t.Fatal("应用后设置未更新")
	}
	page = doThemeReq(t, srv, http.MethodGet, "/status", "", "").Body.String()
	if !strings.Contains(page, `data-theme-pack="nord-frost"`) || !strings.Contains(page, `/themes/nord-frost/status.css`) {
		t.Fatal("应用 nord-frost 后公开页未注入主题")
	}

	// 更新检测：篡改已安装文件后 updateAvailable=true；force 重装后恢复为 false。
	cssPath := filepath.Join(dataDir, "themes", "nord-frost", "status.css")
	orig, err := os.ReadFile(cssPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cssPath, append(append([]byte{}, orig...), []byte("\n/* local edit */\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	if g := galleryEntry(t, galleryList(t, srv), "nord-frost"); !g.Installed || !g.UpdateAvailable {
		t.Fatalf("修改已安装文件后应检测到可更新: %+v", g)
	}
	if w := doThemeReq(t, srv, http.MethodPost, "/api/admin/theme-packs", themeTestToken, `{"install":"nord-frost","force":true}`); w.Code != http.StatusOK {
		t.Fatalf("重新安装失败: %d %s", w.Code, w.Body.String())
	}
	if g := galleryEntry(t, galleryList(t, srv), "nord-frost"); g.UpdateAvailable || !g.Installed || !g.Active {
		t.Fatalf("重装后应为最新且保持使用中: %+v", g)
	}

	// 安装并应用 dracula（纯 CSS）：一键切换生效。
	w = doThemeReq(t, srv, http.MethodPost, "/api/admin/theme-packs", themeTestToken, `{"install":"dracula","apply":true}`)
	if w.Code != http.StatusOK || srv.st.GetSetting(themePackSetting) != "dracula" {
		t.Fatalf("安装并应用 dracula 失败: %d %s", w.Code, w.Body.String())
	}
	list = galleryList(t, srv)
	if !galleryEntry(t, list, "dracula").Active || galleryEntry(t, list, "nord-frost").Active {
		t.Fatalf("active 状态异常: %+v", list.Gallery)
	}
	page = doThemeReq(t, srv, http.MethodGet, "/status", "", "").Body.String()
	if !strings.Contains(page, `data-theme-pack="dracula"`) || strings.Contains(page, `nord-frost/status.css`) {
		t.Fatal("切换到 dracula 后公开页主题未更新")
	}

	// 同名目标已被普通文件占用：拒绝覆盖（即使 force），不得破坏原文件。
	blocker := filepath.Join(dataDir, "themes", "tokyo-night")
	if err := os.WriteFile(blocker, []byte("payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{`{"install":"tokyo-night"}`, `{"install":"tokyo-night","force":true}`} {
		if w := doThemeReq(t, srv, http.MethodPost, "/api/admin/theme-packs", themeTestToken, body); w.Code != http.StatusConflict {
			t.Fatalf("目标被普通文件占用时 %s 应 409，实际 %d: %s", body, w.Code, w.Body.String())
		}
	}
	if b, err := os.ReadFile(blocker); err != nil || string(b) != "payload" {
		t.Fatalf("被占用文件不应被改写: %v %q", err, b)
	}
	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}

	// 权限：只读成员 403、管理员成员 200（authAdmin：GET 与写操作都不对只读开放）。
	e := newTeamEnv(t)
	teamCreateUser(t, e.h, "viewer1", "v1@example.com", auth.RoleViewer, teamViewerPwd)
	teamCreateUser(t, e.h, "admin1", "a1@example.com", auth.RoleAdmin, teamMgrPwd)
	_, vCk, _ := teamLogin(e.h, "viewer1", teamViewerPwd)
	if vCk == nil {
		t.Fatal("viewer 登录失败")
	}
	if w := teamReq(e.h, http.MethodGet, "/api/admin/theme-packs", nil, vCk, false, nil); w.Code != http.StatusForbidden {
		t.Fatalf("viewer GET 画廊应 403，实际 %d", w.Code)
	}
	if w := teamReq(e.h, http.MethodPost, "/api/admin/theme-packs", map[string]any{"install": "nord-frost"}, vCk, true, nil); w.Code != http.StatusForbidden {
		t.Fatalf("viewer 安装应 403，实际 %d", w.Code)
	}
	if w := teamReq(e.h, http.MethodGet, "/api/admin/theme-packs?preview=nord-frost", nil, vCk, false, nil); w.Code != http.StatusForbidden {
		t.Fatalf("viewer 预览应 403，实际 %d", w.Code)
	}
	_, aCk, _ := teamLogin(e.h, "admin1", teamMgrPwd)
	if aCk == nil {
		t.Fatal("admin 登录失败")
	}
	if w := teamReq(e.h, http.MethodGet, "/api/admin/theme-packs", nil, aCk, false, nil); w.Code != http.StatusOK ||
		!strings.Contains(w.Body.String(), `"gallery":[`) {
		t.Fatalf("admin GET 画廊应 200 且含 gallery，实际 %d: %s", w.Code, w.Body.String())
	}
	if w := teamReq(e.h, http.MethodGet, "/api/admin/theme-packs?preview=nord-frost", nil, aCk, false, nil); w.Code != http.StatusOK {
		t.Fatalf("admin 预览应 200，实际 %d", w.Code)
	}
}

// TestThemeGalleryInstallValidationAndRollback 覆盖内置数据被篡改时的 422 拒绝、
// 校验失败/写入失败后的回滚（含覆盖安装恢复旧目录），以及符号链接/路径穿越防护。
func TestThemeGalleryInstallValidationAndRollback(t *testing.T) {
	reg, err := officialThemeGallery()
	if err != nil {
		t.Fatal(err)
	}
	var base galleryTheme
	for _, th := range reg.Themes {
		if th.Name == "nord-frost" {
			base = th
		}
	}
	if base.Name == "" {
		t.Fatal("缺少 nord-frost")
	}
	root := filepath.Join(t.TempDir(), "themes")

	// 摘要不匹配 → 422 且不落盘。
	tampered := base
	tampered.Files = cloneStringMap(base.Files)
	tampered.Files["status.css"] += "\n/* tampered */\n"
	if _, err := installGalleryTheme(root, tampered, false); err == nil ||
		!strings.Contains(err.Error(), "摘要校验失败") {
		t.Fatalf("篡改内容应被摘要校验拒绝: %v", err)
	} else {
		var ie *galleryInstallError
		if !errors.As(err, &ie) || ie.status != http.StatusUnprocessableEntity {
			t.Fatalf("摘要失败应 422: %#v", err)
		}
	}
	if entries := listDirNames(t, root); len(entries) != 0 {
		t.Fatalf("校验失败不应留下目标目录: %v", entries)
	}

	// 非白名单文件 → 422。
	extra := base
	extra.Files = cloneStringMap(base.Files)
	extra.Files["evil.sh"] = "echo pwn"
	if _, err := installGalleryTheme(root, extra, false); err == nil || !strings.Contains(err.Error(), "不允许的文件") {
		t.Fatalf("非白名单文件应被拒绝: %v", err)
	}

	// 文件超限 → 422（status.css 上限 512 KiB）。
	oversize := base
	oversize.Files = cloneStringMap(base.Files)
	oversize.Files["status.css"] = strings.Repeat("a", (512<<10)+1)
	if _, err := installGalleryTheme(root, oversize, false); err == nil || !strings.Contains(err.Error(), "大小上限") {
		t.Fatalf("超大文件应被拒绝: %v", err)
	}

	// CSS 含 </style> 且摘要重新计算为“合法” → 仍必须拒绝（防预览页提前闭合样式标签）。
	closing := base
	closing.Files = cloneStringMap(base.Files)
	closing.Files["status.css"] += "\n</style><script>alert(1)</script>\n"
	closing.SHA256 = themeFilesDigest(closing.Files)
	if _, err := installGalleryTheme(root, closing, false); err == nil || !strings.Contains(err.Error(), "</style") {
		t.Fatalf("含 </style> 的 CSS 应被拒绝: %v", err)
	}

	// 路径穿越主题名（绕过画廊直接调用）→ 400，且不会在 root 之外写文件。
	outside := filepath.Join(filepath.Dir(root), "escaped")
	if _, err := installThemeFiles(root, "../escaped", base.Files, false, nil); err == nil {
		t.Fatal("穿越主题名应被拒绝")
	}
	if _, err := os.Stat(outside); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("穿越主题名不应写出目录")
	}

	// 正常安装作为回滚基线。
	if _, err := installGalleryTheme(root, base, false); err != nil {
		t.Fatalf("基线安装失败: %v", err)
	}
	origCSS, err := os.ReadFile(filepath.Join(root, "nord-frost", "status.css"))
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(root, "nord-frost", "marker.txt")
	if err := os.WriteFile(marker, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 覆盖安装：写入成功后 verify 失败 → 回滚恢复旧目录（旧文件与 marker 均保留），无残留。
	changed := cloneStringMap(base.Files)
	changed["README.md"] = "# changed\n"
	changed["status.css"] = origCSS2(t, base) // 确保新内容与旧内容不同
	failVerify := func(string, string) error { return errors.New("simulated verify failure") }
	if _, err := installThemeFiles(root, "nord-frost", changed, true, failVerify); err == nil ||
		!strings.Contains(err.Error(), "已回滚") {
		t.Fatalf("verify 失败应回滚: %v", err)
	}
	if got, rerr := os.ReadFile(filepath.Join(root, "nord-frost", "status.css")); rerr != nil || !bytes.Equal(got, origCSS) {
		t.Fatalf("回滚后旧 status.css 应恢复: %v", rerr)
	}
	if got, rerr := os.ReadFile(marker); rerr != nil || string(got) != "old" {
		t.Fatalf("回滚后旧目录杂项文件应保留: %v %q", rerr, got)
	}
	if leftovers := listDirNames(t, filepath.Dir(root)); !reflect.DeepEqual(leftovers, []string{"themes"}) {
		t.Fatalf("回滚后不应残留临时/备份目录: %v", leftovers)
	}

	// 首次安装 verify 失败 → 新目录被移除。
	if _, err := installThemeFiles(root, "fresh-theme", changed, false, failVerify); err == nil {
		t.Fatal("首次安装 verify 失败应报错")
	}
	if _, serr := os.Stat(filepath.Join(root, "fresh-theme")); !errors.Is(serr, os.ErrNotExist) {
		t.Fatal("首次安装 verify 失败不应留下目录")
	}

	// 符号链接目标：拒绝覆盖（即使 force），链接指向的外部目录不受影响。
	if runtime.GOOS != "windows" || os.Getenv("ROLLCALL_TEST_SYMLINK") == "1" {
		extDir := t.TempDir()
		extFile := filepath.Join(extDir, "keep.txt")
		if err := os.WriteFile(extFile, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(root, "linked-theme")
		if lerr := os.Symlink(extDir, link); lerr == nil {
			if _, ierr := installThemeFiles(root, "linked-theme", changed, true, nil); ierr == nil {
				t.Fatal("符号链接目标不应被覆盖")
			}
			if b, rerr := os.ReadFile(extFile); rerr != nil || string(b) != "keep" {
				t.Fatal("符号链接指向的外部目录不应被修改")
			}
		}
	}
}

func origCSS2(t *testing.T, th galleryTheme) string {
	t.Helper()
	return th.Files["status.css"] + "\n/* replacement */\n"
}

// TestThemeGalleryPreview 锁定在线预览的权限、CSP/防嵌入边界与内容：
// 仅管理员可读；只内联已校验 CSS、不执行/不包含主题脚本；仅允许同源 iframe 嵌入。
func TestThemeGalleryPreview(t *testing.T) {
	srv, _ := newGalleryTestServer(t)

	// 权限：未认证 401。
	if w := doThemeReq(t, srv, http.MethodGet, "/api/admin/theme-packs?preview=nord-frost", "", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("未授权预览应 401，实际 %d", w.Code)
	}
	w := doThemeReq(t, srv, http.MethodGet, "/api/admin/theme-packs?preview=nord-frost", themeTestToken, "")
	if w.Code != http.StatusOK {
		t.Fatalf("预览应 200，实际 %d: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	for _, want := range []string{
		`data-theme-pack="nord-frost"`, `data-theme="light"`, "#3b6a94", "#f1f4f9",
		"--rc-bg", "Rollcall 服务状态", "部分服务响应波动", "延迟偏高", "离线", "预览仅展示样式",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("浅色预览缺少 %q", want)
		}
	}
	for _, banned := range []string{"<script", "status.js", "javascript:", "onclick=", "onload="} {
		if strings.Contains(strings.ToLower(body), banned) {
			t.Errorf("预览页不应包含 %q", banned)
		}
	}
	ct := w.Header().Get("Content-Type")
	if !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("预览 Content-Type 异常: %q", ct)
	}
	if xfo := w.Header().Get("X-Frame-Options"); xfo != "SAMEORIGIN" {
		t.Fatalf("预览 X-Frame-Options 应为 SAMEORIGIN: %q", xfo)
	}
	csp := w.Header().Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'none'", "style-src 'unsafe-inline'", "frame-ancestors 'self'", "script-src"} {
		if want == "script-src" {
			if strings.Contains(csp, "script-src") {
				t.Errorf("预览 CSP 不应放行脚本: %q", csp)
			}
			continue
		}
		if !strings.Contains(csp, want) {
			t.Errorf("预览 CSP 缺少 %q: %q", want, csp)
		}
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("预览 Cache-Control 应为 no-store: %q", cc)
	}

	// 深色预览：使用深色令牌与主题深色色板。
	w = doThemeReq(t, srv, http.MethodGet, "/api/admin/theme-packs?preview=nord-frost&mode=dark", themeTestToken, "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `data-theme="dark"`) ||
		!strings.Contains(w.Body.String(), "#222831") {
		t.Fatalf("深色预览异常: %d", w.Code)
	}
	// 未安装的主题同样可预览；无数据目录的实例也可预览（纯内置数据）。
	st := store.New(t.TempDir())
	srvNoDir := New(st, nil, nil, Config{AdminToken: themeTestToken})
	if w := doThemeReq(t, srvNoDir, http.MethodGet, "/api/admin/theme-packs?preview=dracula", themeTestToken, ""); w.Code != http.StatusOK ||
		!strings.Contains(w.Body.String(), "#bd93f9") {
		t.Fatalf("无数据目录时预览应可用: %d", w.Code)
	}
	// aurora-minimal 的 status.js 不得进入预览页。
	w = doThemeReq(t, srv, http.MethodGet, "/api/admin/theme-packs?preview=aurora-minimal", themeTestToken, "")
	if w.Code != http.StatusOK {
		t.Fatalf("aurora 预览失败: %d", w.Code)
	}
	for _, banned := range []string{"data-theme-pack-js", "console.info", "theme] aurora"} {
		if strings.Contains(w.Body.String(), banned) {
			t.Errorf("预览页不应包含主题脚本内容 %q", banned)
		}
	}
	// HEAD 只回头部（直接调用预览处理器；路由表只把 GET 分派给预览）。
	hreq := httptest.NewRequest(http.MethodHead, "/api/admin/theme-packs?preview=nord-frost", nil)
	hrec := httptest.NewRecorder()
	srv.handleThemePreview(hrec, hreq)
	if hrec.Code != http.StatusOK || hrec.Body.Len() != 0 || hrec.Header().Get("X-Frame-Options") != "SAMEORIGIN" {
		t.Fatalf("预览 HEAD 异常: %d body=%d", hrec.Code, hrec.Body.Len())
	}
	// 不存在 / 非法参数 / 未知参数 → 4xx。
	for _, path := range []string{
		"/api/admin/theme-packs?preview=missing",
		"/api/admin/theme-packs?preview=../themes",
		"/api/admin/theme-packs?preview=",
		"/api/admin/theme-packs?preview=nord-frost&mode=auto",
		"/api/admin/theme-packs?preview=nord-frost&mode=",
		"/api/admin/theme-packs?preview=nord-frost&x=1",
		"/api/admin/theme-packs?preview=nord-frost&preview=dracula",
	} {
		w := doThemeReq(t, srv, http.MethodGet, path, themeTestToken, "")
		if w.Code != http.StatusNotFound && w.Code != http.StatusBadRequest {
			t.Errorf("%s 应 404/400，实际 %d", path, w.Code)
		}
	}
	// 非 GET/HEAD 直接调用预览处理器 → 405。
	req := httptest.NewRequest(http.MethodPost, "/api/admin/theme-packs?preview=nord-frost", nil)
	rec := httptest.NewRecorder()
	srv.handleThemePreview(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("预览 POST 应 405，实际 %d", rec.Code)
	}
	// 列表接口拒绝未知查询参数，避免把列表请求误当预览。
	if w := doThemeReq(t, srv, http.MethodGet, "/api/admin/theme-packs?foo=1", themeTestToken, ""); w.Code != http.StatusBadRequest {
		t.Fatalf("列表未知查询参数应 400，实际 %d", w.Code)
	}
}

// TestThemeGalleryFrontendWiring 固定管理台画廊接线，防止后续改版误删。
func TestThemeGalleryFrontendWiring(t *testing.T) {
	js := appBundle(t)
	for _, want := range []string{
		"官方主题画廊",
		"安装并应用",
		"仅安装",
		"重新安装",
		"主题预览",
		"data-theme-preview",
		"data-theme-install",
		"data-theme-apply",
		"data-theme-reinstall",
		"/api/admin/theme-packs?preview=",
		"themeGallery",
		"在线预览仅加载主题样式（不执行主题脚本）",
		"主题脚本与公开页同源运行，安装主题等同授予管理员权限，只使用可信来源。",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("管理台前端缺少官方主题画廊接线: %q", want)
		}
	}
}
