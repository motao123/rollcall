/* {{.Title}} — Rollcall 公开状态页主题包（{{.Name}}）
 *
 * 本文件在内置 status.css 之后加载，可覆盖任意公开页样式。
 * 推荐优先改设计令牌（--rc-*）：亮色写在 html[data-theme-pack="..."] 下，
 * 暗色写在 html[data-theme-pack="..."][data-theme="dark"] 下；完整令牌清单见
 * 仓库 internal/web/dist/tokens.css。
 */
html[data-theme-pack="{{.Name}}"] {
  --rc-accent: #2f5d8a;
  --rc-accent-2: #3d76ab;
  --rc-accent-soft: rgba(47, 93, 138, 0.09);
  --rc-radius: 12px;
}

html[data-theme-pack="{{.Name}}"][data-theme="dark"] {
  --rc-accent: #6ea8d8;
  --rc-accent-2: #8bbce5;
  --rc-accent-soft: rgba(110, 168, 216, 0.12);
}

/* 示例：给顶栏加一条强调色细线（不需要可删除） */
html[data-theme-pack="{{.Name}}"] .topbar {
  border-bottom-color: var(--rc-accent);
}
