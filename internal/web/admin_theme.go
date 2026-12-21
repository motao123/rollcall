package web

// 管理台主题化（v1.73.0）：在「公开状态页主题包」之外，为管理台本身提供受控外观预设。
//
// 安全边界（与公开页主题包的 CSS/JS 双文件不同）：
//   - 主题只包含「预设枚举 + 白名单 CSS 变量（--rc-*）」两类输入，不收任何 CSS 文本、
//     不收 JS、不收 URL；自定义颜色严格匹配 #rrggbb，其它字符一律拒绝；
//   - 服务端只存储与校验字段（settings 键 admin_theme），渲染完全由前端把白名单
//     变量写入 documentElement.style（CSSOM），不拼接样式表，不存在 CSS 注入面；
//   - 内置预设通过同源静态样式表 admin-themes.css 实现，随二进制嵌入。
//
// 管理台主题是「全站管理员偏好」（单实例共享），不按浏览器本地保存。

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
)

const adminThemeSettingKey = "admin_theme"

type adminThemeConfig struct {
	Preset string            `json:"preset"`
	Custom map[string]string `json:"custom,omitempty"`
}

var adminThemePresets = []map[string]string{
	{"id": "default", "label": "默认（浅色/深色）"},
	{"id": "midnight", "label": "午夜"},
	{"id": "paper", "label": "纸张"},
	{"id": "contrast", "label": "高对比"},
	{"id": "custom", "label": "自定义"},
}

// adminThemeTokens 是允许自定义的 CSS 变量白名单（对应 tokens.css 的 --rc-* 原始色板）。
var adminThemeTokens = []string{
	"--rc-bg", "--rc-panel", "--rc-panel-2", "--rc-line",
	"--rc-fg", "--rc-fg-2", "--rc-fg-3", "--rc-accent", "--rc-accent-2",
}

var adminThemeHexRe = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

func adminThemePresetValid(p string) bool {
	for _, v := range adminThemePresets {
		if v["id"] == p {
			return true
		}
	}
	return false
}

// normalizeAdminTheme 归一化并校验主题配置；返回规范化结果与中文错误信息（空串表示通过）。
func normalizeAdminTheme(cfg adminThemeConfig) (adminThemeConfig, string) {
	cfg.Preset = strings.ToLower(strings.TrimSpace(cfg.Preset))
	if cfg.Preset == "" {
		cfg.Preset = "default"
	}
	if !adminThemePresetValid(cfg.Preset) {
		return cfg, "未知的管理台主题预设（可选 default / midnight / paper / contrast / custom）"
	}
	clean := map[string]string{}
	for k, v := range cfg.Custom {
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		allowed := false
		for _, t := range adminThemeTokens {
			if t == k {
				allowed = true
				break
			}
		}
		if !allowed {
			return cfg, "不支持的主题变量：" + k
		}
		if v == "" {
			continue
		}
		if !adminThemeHexRe.MatchString(v) {
			return cfg, "主题颜色必须是 #RRGGBB 格式：" + k
		}
		clean[k] = strings.ToLower(v)
	}
	if len(clean) == 0 {
		clean = nil
	}
	cfg.Custom = clean
	return cfg, ""
}

// adminTheme 读取已保存的管理台主题；损坏或非法时回退默认（fail closed）。
func (s *Server) adminTheme() adminThemeConfig {
	var cfg adminThemeConfig
	if raw := strings.TrimSpace(s.st.GetSetting(adminThemeSettingKey)); raw != "" {
		if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
			return adminThemeConfig{Preset: "default"}
		}
	}
	clean, msg := normalizeAdminTheme(cfg)
	if msg != "" {
		return adminThemeConfig{Preset: "default"}
	}
	return clean
}

// handleAdminThemePrefs 读取 / 保存管理台主题：
//
//	GET /api/admin/admin-theme   任意已登录面板会话即可读取（用于设置页展示）
//	PUT /api/admin/admin-theme   需要管理级权限（authSelf 路由 + 处理器内二次校验）
func (s *Server) handleAdminThemePrefs(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		cfg := s.adminTheme()
		custom := cfg.Custom
		if custom == nil {
			custom = map[string]string{}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"preset": cfg.Preset, "custom": custom,
			"presets": adminThemePresets, "tokens": adminThemeTokens,
		})
	case http.MethodPut:
		// 路由表登记为 authSelf（仅面板会话）；写入在此收紧为管理级。
		if !s.requireSessionRole(w, r, true, authAdmin) {
			return
		}
		body := http.MaxBytesReader(w, r.Body, 8<<10)
		var in adminThemeConfig
		dec := json.NewDecoder(body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			fail(w, http.StatusBadRequest, "bad json: "+err.Error())
			return
		}
		if err := dec.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
			fail(w, http.StatusBadRequest, "请求体只能包含一个 JSON 对象")
			return
		}
		clean, msg := normalizeAdminTheme(in)
		if msg != "" {
			fail(w, http.StatusBadRequest, msg)
			return
		}
		raw, err := json.Marshal(clean)
		if err != nil {
			fail(w, http.StatusInternalServerError, "序列化失败")
			return
		}
		s.st.SetSetting(adminThemeSettingKey, string(raw))
		custom := clean.Custom
		if custom == nil {
			custom = map[string]string{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"saved": true, "config": map[string]any{"preset": clean.Preset, "custom": custom}})
	default:
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}
