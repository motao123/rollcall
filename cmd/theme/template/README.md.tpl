# {{.Title}}（Rollcall 公开状态页主题包）

- 名称：`{{.Name}}`
- 版本：{{.Version}}
{{- if .Author}}
- 作者：{{.Author}}
{{- end}}
{{- if .Description}}
- 描述：{{.Description}}
{{- end}}

## 文件

| 文件 | 作用 |
|---|---|
| `theme.json` | 清单：`name` 必须与目录名一致；`title` / `description` / `version` / `author` 可选，未知字段会被服务端拒绝 |
| `status.css` | 在内置 `status.css` 之后加载，可覆盖 `--rc-*` 设计令牌或任意公开页样式 |
| `status.js` | 可选。在内置 `status.js` 之后加载；不需要脚本时直接删除本文件 |
| `README.md` | 本说明，不参与加载 |

## 开发与安装

```bash
# 本地校验（与服务端同一份校验代码）
rollcall-theme validate .
# 安装到服务端数据目录
cp -r . <数据目录>/themes/{{.Name}}
# 检查服务端已安装的主题
rollcall-theme list -data <数据目录>
```

然后在面板「设置 → 外观主题 → 公开状态页主题包」选择并保存即可生效（公开页无需重启）。

## 样式提示

- 作用域：亮色 `html[data-theme-pack="{{.Name}}"]`，暗色 `html[data-theme-pack="{{.Name}}"][data-theme="dark"]`
- 常用令牌：`--rc-bg` `--rc-panel` `--rc-line` `--rc-fg` `--rc-fg-2` `--rc-accent` `--rc-ok` `--rc-warn` `--rc-crit` `--rc-radius`
  完整列表见仓库 `internal/web/dist/tokens.css`
- 公开页 DOM 类名可能随版本调整；优先改令牌，其次再写具体选择器

## 安全边界

主题脚本与公开页同源运行，可读取公开页可见数据并发起同源请求；**安装主题等同授予管理员权限**，只使用可信来源。
主题资源不在加密备份内，迁移时需单独备份 `<数据目录>/themes/`。
