package web

// statusPageHTML 是公开状态页的 HTML 外壳。
//
// 设计约束：
//
//   - 只加载同源静态资源（status-ui.js、ep-shim.js、status.css/js），不请求第三方 CDN
//   - v1.52.0 起用自研 status-ui.js（<12KB）替代 Vue 3 runtime（111KB）；
//     Element Plus 由 ep-shim.js 的同名纯函数组件提供，对外仍是 window.ElementPlus 接口
//   - 启用的主题包由 handleStatusPage 注入同源的 /themes/<name>/status.css|js
//   - 只读，不暴露任何管理入口以外的后台链接
//   - SSE 推送 + 10 秒轮询兜底，页面隐藏时暂停刷新
//   - CSP 为 script-src 'self'：不允许内联 <script>，也不允许 eval/new Function，
//     模板全部由 status.js 的 h() 生成
//
// 页面结构由 status.js 按 hash 路由渲染：
// #/ （默认）是分组节点总览，#/n/<hid> 是单个节点详情，
// #/events、#/activity 是事件与活动的独立分页列表。
//
// theme-boot.js 必须在样式表之前执行：它只根据 localStorage 与系统偏好
// 先给 <html> 打上 dark 类，避免深色模式下出现一帧白屏。服务端主题
// （强调色、圆角、紧凑）由 status.js 拉到 /api/theme 后再补齐。
const statusPageHTML = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="UTF-8">
<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">
<meta name="robots" content="noindex">
<meta name="color-scheme" content="light dark">
<meta name="theme-color" content="#f5f6f8">
<title>服务状态</title>
<link rel="icon" href="data:image/svg+xml,<svg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 32 32'><rect width='32' height='32' rx='8' fill='%232f5d8a'/><path d='M8 20l5-7 4 5 3-4 4 6' stroke='white' stroke-width='2.2' fill='none' stroke-linecap='round' stroke-linejoin='round'/></svg>">
<script src="/theme-boot.js"></script>
<link rel="stylesheet" href="/tokens.css">
<link rel="stylesheet" href="/status-boot.css">
<link rel="stylesheet" href="/status.css">
</head>
<body>
<noscript><div class="nojs">需要启用 JavaScript 才能显示实时状态。</div></noscript>
<div id="jsfail" class="nojs">状态脚本未能加载（可能被浏览器扩展或 CSP 拦截），请刷新页面重试。</div>
<div id="app">
  <div class="skeleton-stack">
    <div class="skel skel-hero"></div>
    <div class="skel-row"><div class="skel skel-card"></div><div class="skel skel-card"></div><div class="skel skel-card"></div></div>
  </div>
</div>
<script src="/status-ui.js"></script>
<script src="/ep-shim.js"></script>
<script src="/i18n.js"></script>
<script src="/status.js"></script>
</body>
</html>`
