package themepack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestBundledExampleThemesAreValid 锁定仓库自带的示例主题（examples/themes/*）
// 必须能通过服务端同款校验：示例是文档与 CLI 模板的“活样例”，校验逻辑收紧后
// 不能让示例悄悄失效。
func TestBundledExampleThemesAreValid(t *testing.T) {
	root := filepath.Join("..", "..", "examples", "themes")
	entries := Discover(root)
	if len(entries) == 0 {
		t.Fatal("examples/themes 下没有示例主题包")
	}
	found := false
	for _, e := range entries {
		if e.Err != nil {
			t.Errorf("示例主题 %s 校验失败: %v", e.Name, e.Err)
			continue
		}
		if e.Name == "aurora-minimal" {
			if !e.Pack.HasCSS || !e.Pack.HasJS {
				t.Errorf("示例主题 aurora-minimal 应同时提供 status.css 与 status.js，实际 CSS=%v JS=%v", e.Pack.HasCSS, e.Pack.HasJS)
			}
			if e.Pack.Title == "" || e.Pack.Version == "" || e.Pack.Author == "" {
				t.Errorf("示例主题 aurora-minimal 元数据不完整: %+v", e.Pack)
			}
			found = true
		}
	}
	if !found {
		t.Fatal("缺少示例主题 aurora-minimal")
	}
	// 示例主题的 CSS/JS 必须按主题名限定作用域，避免直接污染其他主题。
	css, err := os.ReadFile(filepath.Join(root, "aurora-minimal", CSSName))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(css), `data-theme-pack="aurora-minimal"`) {
		t.Fatal("示例主题 CSS 未用 html[data-theme-pack=\"aurora-minimal\"] 限定作用域")
	}
}
