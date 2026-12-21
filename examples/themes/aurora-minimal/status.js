/* 极光极简（aurora-minimal）— 示例主题脚本
 * 演示主题脚本的挂载方式：给 <html> 加标记并输出一条控制台提示。
 * 脚本与公开页同源运行（CSP 仍为 script-src 'self'），请只使用可信代码。
 */
(function () {
  'use strict';
  document.documentElement.setAttribute('data-theme-pack-js', 'aurora-minimal');
  if (window.console && console.info) console.info('[theme] aurora-minimal loaded');
})();
