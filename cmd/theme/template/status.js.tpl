/* {{.Title}} — Rollcall 公开状态页主题包脚本（{{.Name}}，可选）
 *
 * 本文件在内置 status.js 之后加载，与公开页同源运行：可读写公开页 DOM、
 * 读取公开页可见数据并发起同源请求 —— 安装主题等同授予管理员权限，只使用可信来源。
 * 不需要脚本时直接删除本文件（theme.json 不改也能通过校验）。
 * 注意：公开页每次数据刷新都会重绘部分节点，需要操作节点卡片时请用
 * MutationObserver 或在 DOM 上做幂等挂载。
 */
(function () {
  'use strict';
  // 示例：标记主题脚本已加载，便于在控制台与样式里确认主题生效（可按需删除）。
  document.documentElement.setAttribute('data-theme-pack-js', '{{.Name}}');
})();
