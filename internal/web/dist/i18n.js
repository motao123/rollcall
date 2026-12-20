/* Rollcall 公开状态页多语言运行时（v1.62.0）
 *
 * 零依赖：中文文案本身即词典 key，英文词典 EN 按原文查表；默认语言为中文。
 * 切换入口：URL ?lang=en|zh（会记住选择，之后以本地存储为准）或页面顶栏语言按钮。
 * API：window.RCI18N = { lang, t(s), tf(s, n), trf(s, params), setLang(l), toggle() }
 * status.js 加载时读取一次语言；切换后整页刷新（页面数据量小，刷新最稳妥）。
 */
(function () {
  'use strict';
  var LS_KEY = 'rollcall-status-lang';
  var EN = {
    " / 年": " / yr",
    " · 15 分钟 ": " · 15 min ",
    " · 事件": " · Events",
    " · 最近活动": " · Recent activity",
    " · 服务状态": " · Status",
    " 个异常": " down",
    " 个服务异常": " down",
    " 个节点待接入": " pending",
    " 个节点数据延迟": " delayed",
    " 个节点离线": " offline",
    " 个节点）": " nodes)",
    " 分": "m",
    " 分钟": " min",
    " 分钟前": " min ago",
    " 可用": " uptime",
    " 台": " nodes",
    " 台 · ": " nodes · ",
    " 台待接入": " pending",
    " 台数据延迟": " delayed",
    " 台）": " remaining)",
    " 在线": " online",
    " 天": "d",
    " 天 · 每日一格": " days · one cell per day",
    " 天前": "d ago",
    " 小时": "h",
    " 小时前": "h ago",
    " 延迟": " delayed",
    " 待接入": " pending",
    " 条": " per page",
    " 条 · 每页 ": " items · ",
    " 核": " cores",
    " 节点在线": " online",
    " 起": " onward",
    "24 小时": "24h",
    "24 小时 ": "24h ",
    "24 小时可用率": "24h uptime",
    "30 天": "30d",
    "5 分钟 ": "5 min ",
    "7 天": "7d",
    "CPU 使用率": "CPU usage",
    "CPU 型号": "CPU model",
    "CPU 核心": "CPU cores",
    "CPU 趋势": "CPU trend",
    "HTTP / TCP / DNS 可用率、延迟与网络质量": "HTTP / TCP / DNS availability, latency and network quality",
    "TCP 连接": "TCP connections",
    "{m}月{d}日": "{m}/{d}",
    "← 返回总览": "← Back to overview",
    "　": " ",
    "　↑ ": " ↑ ",
    "、": ", ",
    "。": ".",
    "」模块位置": "\" section",
    "上线": "Online",
    "上行": "Up",
    "下行": "Down",
    "丢包 ": "Loss ",
    "严重": "Critical",
    "中国": "China",
    "中国台湾": "Taiwan, China",
    "中国澳门": "Macao, China",
    "中国香港": "Hong Kong, China",
    "丹麦": "Denmark",
    "主机信息": "Host info",
    "主机名": "Hostname",
    "乌克兰": "Ukraine",
    "事件": "Events",
    "人工": "Manual",
    "以色列": "Israel",
    "俄罗斯": "Russia",
    "保加利亚": "Bulgaria",
    "保存排序失败：": "Failed to save order: ",
    "信息": "Info",
    "全部 ": "All ",
    "全部分组": "All groups",
    "全部正常": "All OK",
    "全部系统运行正常": "All systems operational",
    "全部节点": "All nodes",
    "共 ": "Showing ",
    "内存": "Memory",
    "内存使用率": "Memory usage",
    "内核": "Kernel",
    "冰岛": "Iceland",
    "切换到浅色": "Switch to light",
    "切换到深色": "Switch to dark",
    "切换语言": "Switch language",
    "刚刚": "just now",
    "到期 ": "Expires ",
    "刷新失败，以下为上次成功加载的数据": "Refresh failed; showing the last successfully loaded data",
    "加拿大": "Canada",
    "加载中…": "Loading…",
    "动态": "Activity",
    "匈牙利": "Hungary",
    "南非": "South Africa",
    "卡塔尔": "Qatar",
    "卢森堡": "Luxembourg",
    "印度": "India",
    "印度尼西亚": "Indonesia",
    "可用率": "Uptime",
    "启动 Agent 后，这里会显示实时指标与趋势。": "Start the agent and real-time metrics and trends will appear here.",
    "告警": "Alert",
    "告警自动生成 + 人工登记": "Auto-generated alerts + manual entries",
    "土耳其": "Turkey",
    "在管理后台创建节点并启动 Agent 后，这里会显示实时状态。": "Create a node in the admin panel and start its agent to see live status here.",
    "在线": "Online",
    "在线 ": "Online ",
    "在线节点": "Nodes online",
    "地区分布": "Regions",
    "埃及": "Egypt",
    "墨西哥": "Mexico",
    "失败 ": "Failed ",
    "奥地利": "Austria",
    "孟加拉国": "Bangladesh",
    "实时下行": "Live download",
    "实时网络": "Live network",
    "实时连接": "Live",
    "尼日利亚": "Nigeria",
    "峰值 ": "Peak ",
    "已定位": "Identified",
    "已恢复": "Resolved",
    "巴基斯坦": "Pakistan",
    "巴西": "Brazil",
    "希腊": "Greece",
    "平均 ": "Avg ",
    "平均 CPU": "Avg CPU",
    "平均内存": "Avg memory",
    "平均磁盘": "Avg disk",
    "延迟曲线只含成功探测": "Latency curve includes successful probes only",
    "当前使用率": "Current usage",
    "当前展示配置下没有可公开的趋势数据": "No public trend data under the current display settings",
    "待接入": "Pending",
    "德国": "Germany",
    "性能趋势": "Performance trends",
    "恢复": "Resolved",
    "意大利": "Italy",
    "所有节点与服务均在预期状态。": "All nodes and services are operating as expected.",
    "抖动 ": "Jitter ",
    "拖动调整位置，或按 Alt+上下方向键移动": "Drag to reorder, or press Alt+Up/Down to move",
    "按国家/地区统计节点": "Nodes by country/region",
    "挪威": "Norway",
    "捷克": "Czechia",
    "排序已保存，对所有访客生效": "Order saved for all visitors",
    "搜索节点": "Search nodes",
    "搜索节点、分组、地区…": "Search nodes, groups, regions…",
    "操作系统": "OS",
    "数据实时更新 · 页面隐藏时暂停": "Live updates · pauses while the page is hidden",
    "数据延迟": "Stale",
    "斯洛伐克": "Slovakia",
    "新加坡": "Singapore",
    "新西兰": "New Zealand",
    "无数据": "No data",
    "无法加载状态数据": "Unable to load status data",
    "日本": "Japan",
    "显示 ": "Showing ",
    "显示更多节点（剩余 ": "Show more nodes (",
    "智利": "Chile",
    "暂无事件记录": "No events yet",
    "暂无活动记录": "No activity yet",
    "暂无采样数据": "No samples yet",
    "更新": "Update",
    "更新于 ": "Updated ",
    "最后上报": "Last report",
    "最后上报 ": "Last seen ",
    "最近一次上报的数据": "Data from the latest report",
    "最近活动": "Recent activity",
    "有数据节点平均": "Reporting avg",
    "服务健康": "Service health",
    "服务延迟": "Service latency",
    "服务探测": "Service probes",
    "服务状态": "Service Status",
    "未分组": "Ungrouped",
    "未知": "Unknown",
    "未知错误": "Unknown error",
    "本周期已用 ": "Used this period ",
    "架构": "Architecture",
    "查看更多 ": "View more ",
    "核心数": "Cores",
    "正在连接": "Connecting",
    "比利时": "Belgium",
    "沙特阿拉伯": "Saudi Arabia",
    "没有匹配的节点": "No matching nodes",
    "法国": "France",
    "波兰": "Poland",
    "泰国": "Thailand",
    "活跃告警": "Active alerts",
    "流量 ": "Traffic ",
    "澳大利亚": "Australia",
    "爱尔兰": "Ireland",
    "状态良好": "All good",
    "瑞典": "Sweden",
    "瑞士": "Switzerland",
    "磁盘": "Disk",
    "磁盘使用率": "Disk usage",
    "离线": "Offline",
    "等待 Agent 首次上报": "Waiting for the first agent report",
    "等待第一个节点接入": "Waiting for the first node",
    "管理登录": "Admin login",
    "累计 ↓": "Cumulative ↓",
    "维护中": "Maintenance",
    "维护中：": "Maintenance: ",
    "网络吞吐": "Network throughput",
    "罗马尼亚": "Romania",
    "美国": "United States",
    "肯尼亚": "Kenya",
    "节点": "Node",
    "节点上下线与告警动态": "Node online/offline and alert activity",
    "节点不存在或详情页未开放": "Node not found or detail page is not public",
    "节点列表": "Nodes",
    "节点详情": "Node details",
    "芬兰": "Finland",
    "英国": "United Kingdom",
    "荷兰": "Netherlands",
    "菲律宾": "Philippines",
    "葡萄牙": "Portugal",
    "虚拟化": "Virtualization",
    "西班牙": "Spain",
    "观察中": "Monitoring",
    "警告": "Warning",
    "计划维护": "Scheduled maintenance",
    "该节点尚未上报数据": "This node has not reported yet",
    "请求超时，请检查网络后重试": "Request timed out; check your network and try again",
    "调整「": "Move \"",
    "调查中": "Investigating",
    "负载": "Load",
    "负载 ": "Load ",
    "越南": "Vietnam",
    "过去 ": "Past ",
    "过去一段时间没有记录到事件": "No events recorded in this period",
    "运行 ": "Uptime ",
    "运行时间": "Uptime",
    "运行状态": "Runtime status",
    "还没有节点接入": "No nodes connected yet",
    "进程数": "Processes",
    "进行中": "Ongoing",
    "连接中断": "Disconnected",
    "连接中断 · 上次更新 ": "Disconnected · Last update ",
    "部分系统需要关注": "Some systems need attention",
    "重新加载": "Reload",
    "阿根廷": "Argentina",
    "阿联酋": "UAE",
    "需关注": "Needs attention",
    "非在线 ": "Not online ",
    "韩国": "South Korea",
    "马来西亚": "Malaysia",
    "（影响 ": " (affects ",
    "，": ", ",
    "，24 小时可用率 ": ", 24h uptime ",
    "，持续 ": ", lasting ",
    "：": ": "
  };

  function normalize(v) {
    return String(v || '').toLowerCase().slice(0, 2) === 'en' ? 'en' : 'zh';
  }
  function readQuery() {
    try {
      var m = /(?:^|[?&])lang=([a-zA-Z-]+)/.exec(location.search || '');
      return m ? m[1] : '';
    } catch (e) { return ''; }
  }
  function readStored() {
    try { return localStorage.getItem(LS_KEY) || ''; } catch (e) { return ''; }
  }
  function detect() {
    var q = readQuery();
    if (q) {
      var l = normalize(q);
      try { localStorage.setItem(LS_KEY, l); } catch (e) {}
      return l;
    }
    return readStored() === 'en' ? 'en' : 'zh';
  }
  var lang = detect();

  function t(s) {
    if (lang !== 'en') return s;
    var v = EN[s];
    return typeof v === 'string' ? v : s;
  }
  function apply(s, params) {
    return String(s).replace(/\{(\w+)\}/g, function (m, k) {
      return params && params[k] != null ? String(params[k]) : m;
    });
  }
  function tf(s, n) { return apply(t(s), { n: n }); }
  function trf(s, params) { return apply(t(s), params); }

  function setLang(next) {
    var l = normalize(next);
    try { localStorage.setItem(LS_KEY, l); } catch (e) {}
    // 去掉 URL 上的 ?lang=，否则刷新时查询参数优先于刚保存的选择
    try {
      var u = new URL(location.href);
      u.searchParams.delete('lang');
      history.replaceState(null, '', u.pathname + (u.search ? u.search : '') + (u.hash || ''));
    } catch (e) {}
    location.reload();
  }
  function toggle() { setLang(lang === 'en' ? 'zh' : 'en'); }

  document.documentElement.lang = lang === 'en' ? 'en' : 'zh-CN';

  // 静态兜底文案（骨架超时提示 / 脚本加载失败提示）在英文模式下替换为英文；
  // 它们由服务端模板写死，不经过 status.js 渲染。
  function localizeShell() {
    if (lang !== 'en') return;
    var fail = document.getElementById('jsfail');
    if (fail) fail.textContent = 'Status script failed to load (blocked by a browser extension or CSP). Please refresh the page.';
  }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', localizeShell);
  else localizeShell();
  window.RCI18N = { lang: lang, t: t, tf: tf, trf: trf, setLang: setLang, toggle: toggle };
})();
