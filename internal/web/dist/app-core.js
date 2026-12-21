import { tr } from './app-i18n.js';
/* ============================================================
   Rollcall 前端（零依赖，纯原生 JS）
   - 无框架、无图表库：曲线用内联 SVG 自绘
   - 无外部请求：全部同源 /api
   ============================================================ */

import { render, showLoginGate, updateUserMenu } from './app.js';

/** @param {string} s @param {ParentNode} [r] @returns {HTMLElement} */
export const $ = (s, r = document) => /** @type {HTMLElement} */ (r.querySelector(s));
/** @param {string} s @param {ParentNode} [r] @returns {HTMLElement[]} */
export const $$ = (s, r = document) => Array.from(r.querySelectorAll(s));

/* ---------------- 角色（多用户，v1.70.0） ----------------
   主账号 owner：全部权限（含主账号安全与团队成员管理）
   管理员 admin：除主账号安全与团队成员管理外的全部管理权限
   运维 operator：只读 + 告警确认 / 静默 / 通知重试 / 维护窗口 / 人工事件
   只读 viewer：仅只读接口（仪表盘浏览）
   state.user.role 缺失（旧响应缓存）按 owner 处理，保持向后兼容。 */
export const ROLE_LABELS = { owner: tr("主账号"), admin: tr("管理员"), operator: tr("运维"), viewer: tr("只读") };

export function userRole() {
  return String((state.user && state.user.role) || 'owner');
}

export function isOwner() {
  return userRole() === 'owner';
}

export function isAdminRole() {
  const r = userRole();
  return r === 'owner' || r === 'admin';
}

export function isOperatorRole() {
  const r = userRole();
  return r === 'owner' || r === 'admin' || r === 'operator';
}

export const state = {
  route: 'overview',
  param: null,
  range: '1h',
  ovRange: '24h',
  ovTopMetric: 'cpu',
  search: '',
  // 概览「正在告警」节点分页。历史上与告警记录列表共用同一个计数器，
  // 导致在一处翻页会影响另一处（进告警页时莫名从第 3 页开始）。
  alertPage: 1,
  // 告警记录（历史）分页：服务端分页，与上面的节点分页完全独立。
  alertRecPage: 1,
  // 创建升级清单后置 true：设置页渲染时滚动到 Agent 升级批次并高亮。
  scrollToAgentUpgrades: false,
  auditPage: 1,
  auditFilters: { range: '7d', action: '', q: '' },
  nodeFilter: { provider: '', group: '', state: '' },
  data: {},
  panelLink: '',
  timezone: '',
  timezoneOffsetMin: null,
  authRequired: false,
  authenticated: false,
  user: null,
  // 登录会话返回的服务端版本，供「运行诊断」展示（未登录时为空）
  serverVersion: '',
  rendering: false,
  renderPending: false,
  livePending: false,
  liveNodeSig: null,
  detailSig: '',
  detailCache: null,
  // 轮询/推送可用性：连续失败达到阈值才显示「离线」，单次抖动不打扰；
  // streamAlive 由 SSE 的 hello/ping/error 维护。
  liveFails: 0,
  streamAlive: false,
  // 节点卡片模式分块渲染：0 表示使用默认每批 12 张，点「显示更多」后累加。
  nodeCardLimit: 0,
  timers: [],
};

export const VALID_RANGES = ['1h', '6h', '24h', '7d', '30d', '365d'];
// 概览「正在告警」分页：机群规模大时异常节点可能远超一屏。
export const ALERT_PAGE_SIZE = 10;

/* ---------------- 工具 ---------------- */

export const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) =>
  ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));

export async function copyText(text) {
  try {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch (e) { /* 回退到 execCommand */ }
  const ta = document.createElement('textarea');
  ta.value = text;
  ta.style.position = 'fixed';
  ta.style.opacity = '0';
  document.body.appendChild(ta);
  ta.select();
  let ok = false;
  try { ok = document.execCommand('copy'); } catch (e) { ok = false; }
  ta.remove();
  return ok;
}

/* ---------------- 前端错误采集（运行诊断用） ----------------
   不主动外发任何数据：只在本页内存保留最近 20 条脚本错误 / 未处理的 Promise 拒绝，
   在「运行诊断」弹窗里展示并可一键复制，便于排查或提交缺陷。 */
export const clientErrorLog = [];
function recordClientError(kind, message, extra) {
  const msg = String(message == null ? '' : message).replace(/\s+/g, ' ').trim().slice(0, 240);
  if (!msg) return;
  const last = clientErrorLog[clientErrorLog.length - 1];
  if (last && last.kind === kind && last.message === msg && Date.now() - last.ts < 3000) {
    last.count = (last.count || 1) + 1;
    last.ts = Date.now();
    return;
  }
  clientErrorLog.push({ ts: Date.now(), kind, message: msg, count: 1, ...(extra || {}) });
  if (clientErrorLog.length > 20) clientErrorLog.shift();
}
window.addEventListener('error', (e) => {
  if (!e || !e.message) return; // 资源加载错误的 message 为空，不纳入脚本错误
  recordClientError('error', e.message, {
    source: String(e.filename || '').replace(location.origin, ''),
    line: e.lineno || 0,
    col: e.colno || 0,
  });
});
window.addEventListener('unhandledrejection', (e) => {
  const r = e && e.reason;
  if (r && r.status === 401) return; // 会话失效由 authLost 统一引导登录
  const msg = (r && (r.message || r.error)) || (typeof r === 'string' ? r : '') || tr("Promise 拒绝（无说明）");
  recordClientError('rejection', msg);
});
window.__rcClientErrors = () => clientErrorLog.slice();

export function pct(used, total) {
  if (!total) return 0;
  return (used / total) * 100;
}

export function bytes(n) {
  n = Number(n) || 0;
  if (n < 1024) return n + ' B';
  const u = ['KB', 'MB', 'GB', 'TB', 'PB'];
  let i = -1;
  do { n /= 1024; i++; } while (n >= 1024 && i < u.length - 1);
  return n.toFixed(n >= 100 ? 0 : n >= 10 ? 1 : 2) + ' ' + u[i];
}

export function fixed(v, n = 0) {
  return (Number(v) || 0).toFixed(n);
}

/** 坐标轴用的紧凑速率格式：293K / 1.2M / 45B */
export function rate(v) {
  v = Number(v) || 0;
  if (v >= 1048576) return (v / 1048576).toFixed(1) + 'M';
  if (v >= 1024) return Math.round(v / 1024) + 'K';
  return Math.round(v) + 'B';
}

// 流量口径文案。服务商计费方式不同：收发合计 / 只算下行 / 只算上行 / 取较大者。
// 服务端返回的 mode 已归一化，这里只需映射成中文。
export const TRAFFIC_MODES = [
  { v: 'sum', t: tr("收发合计（默认）") },
  { v: 'rx', t: tr("只计下行") },
  { v: 'tx', t: tr("只计上行") },
  { v: 'max', t: tr("取收发较大者") },
];
export function trafficModeLabel(mode) {
  const m = TRAFFIC_MODES.find((x) => x.v === (mode || 'sum'));
  return m ? m.t : tr("收发合计");
}

export function dur(sec) {  sec = Number(sec) || 0;
  if (sec < 60) return sec + tr(" 秒");
  const d = Math.floor(sec / 86400);
  const h = Math.floor((sec % 86400) / 3600);
  const m = Math.floor((sec % 3600) / 60);
  if (d > 0) return d + tr(" 天") + (h > 0 ? ' ' + h + tr(" 小时") : '');
  if (h > 0) return h + tr(" 小时") + (m > 0 ? ' ' + m + tr(" 分") : '');
  return m + tr(" 分钟");
}

export function ago(ts) {
  if (!ts) return tr("从未");
  const s = Math.floor(Date.now() / 1000) - ts;
  if (s < 60) return s + tr(" 秒前");
  if (s < 3600) return Math.floor(s / 60) + tr(" 分钟前");
  if (s < 86400) return Math.floor(s / 3600) + tr(" 小时前");
  return Math.floor(s / 86400) + tr(" 天前");
}

// 节点状态：后端 state 与 online 同时下发；旧数据缺少 state 时退回 online。
export function nodeState(n) {
  const s = n.state || (n.online ? 'online' : 'offline');
  const labels = {
    online: { text: tr("在线"), tone: 'ok' },
    stale: { text: tr("数据延迟"), tone: 'warn' },
    offline: { text: tr("离线"), tone: 'off' },
    no_data: { text: tr("待接入"), tone: 'off' },
  };
  const base = labels[s] || labels.offline;
  if (s === 'online' && n.alerts > 0) return { text: `$${n.alerts}${tr(" 告警")}`, tone: 'crit' };
  return base;
}

export function hasNodeData(n) {
  return (n.state || (n.online ? 'online' : 'offline')) !== 'no_data';
}

// ISO 3166-1 alpha-2 → 地区旗帜 emoji（区域指示符拼字）。
// country 未登记时返回空串，调用方无需再判空。
export function flagEmoji(code) {
  if (!code || !/^[A-Za-z]{2}$/.test(code)) return '';
  const cc = code.toUpperCase();
  return String.fromCodePoint(...[...cc].map((c) => 0x1f1e6 + c.charCodeAt(0) - 65));
}

// OS 家族短标签：卡片/表格里代替完整发行版字符串（悬停可见全名）。
// 顺序即优先级：先匹配具体发行版，兜底取首词。
export function osBadge(os) {
  const s = (os || '').toLowerCase();
  if (!s) return '';
  const table = [
    ['windows', 'Windows'], ['darwin|mac os|macos', 'macOS'],
    ['debian', 'Debian'], ['ubuntu', 'Ubuntu'], ['centos', 'CentOS'],
    ['rocky', 'Rocky'], ['almalinux|alma ', 'Alma'], ['fedora', 'Fedora'],
    ['alpine', 'Alpine'], ['arch', 'Arch'], ['opensuse|suse', 'openSUSE'],
    ['oracle', 'Oracle'], ['deepin', 'Deepin'], ['openwrt', 'OpenWrt'],
    ['freebsd', 'FreeBSD'], ['nixos', 'NixOS'],
  ];
  for (const [re, label] of table) {
    if (new RegExp(re).test(s)) return label;
  }
  return esc((os || '').split(/[ /]/)[0].slice(0, 10));
}

export function clock(ts) {
  const d = new Date(ts * 1000);
  const p = (n) => String(n).padStart(2, '0');
  return `${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
}

// 顶栏同步时间：每次成功拉取（含静默轮询）都刷新，
// 让"页面是否还在自动更新"可见，而不是只能靠观察数字变化。
export function markSynced() {
  const now = new Date();
  const p = (n) => String(n).padStart(2, '0');
  const hms = `${p(now.getHours())}:${p(now.getMinutes())}:${p(now.getSeconds())}`;
  const text = $('#liveText');
  const badge = $('#liveBadge');
  const time = $('#liveTime');
  state.liveFails = 0;
  if (text) text.textContent = tr("实时");
  if (badge) {
    badge.classList.remove('live-off', 'reconnecting');
    badge.title = tr("上次同步 ") + hms;
  }
  if (time) time.textContent = ' · ' + hms;
}

export function markOffline() {
  const text = $('#liveText');
  const badge = $('#liveBadge');
  const time = $('#liveTime');
  if (text) text.textContent = tr("离线");
  if (badge) { badge.classList.remove('reconnecting'); badge.classList.add('live-off'); }
  if (time) time.textContent = '';
}

// markReconnecting：SSE 断开、浏览器正在自动重连期间的状态提示。
// 与「离线」区分开：轮询仍可能成功，只是实时推送暂不可用。
export function markReconnecting() {
  const text = $('#liveText');
  const badge = $('#liveBadge');
  if (text) text.textContent = tr("重连中");
  if (badge) {
    badge.classList.remove('live-off');
    badge.classList.add('reconnecting');
  }
}

// 本地日期（YYYY-MM-DD）。toISOString 是 UTC，东八区凌晨会落到前一天。
export function localDate(d = new Date()) {
  const p = (n) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`;
}

export function tone(v, warnAt, critAt) {
  if (v >= critAt) return 'crit';
  if (v >= warnAt) return 'warn';
  return 'ok';
}

// 顶栏搜索是全局的：各列表页只需要声明参与匹配的字段。
export function matchesSearch(parts) {
  if (!state.search) return true;
  return parts.some((v) => String(v ?? '').toLowerCase().includes(state.search));
}

export function sectionActions(meta, buttons = '') {
  return `<div class="section-actions">
    ${meta ? `<span class="section-meta">${meta}</span>` : ''}
    ${buttons}
  </div>`;
}

/* ---------------- 请求 ---------------- */

/* 全局请求进度条（#reqBar）：只统计交互触发的请求。
   超过 180ms 才显现（快请求不闪），隐藏前至少可见 300ms（避免一闪而过）；
   背景轮询传 { background: true } 不计入，否则每 30 秒闪一下很打扰。 */
const reqTracker = { pending: 0, showTimer: null, hideTimer: null, shownAt: 0 };
export function reqStart() {
  reqTracker.pending++;
  if (reqTracker.pending !== 1) return;
  clearTimeout(reqTracker.showTimer);
  reqTracker.showTimer = setTimeout(() => {
    const bar = document.getElementById('reqBar');
    if (bar && reqTracker.pending > 0) {
      bar.classList.add('on');
      reqTracker.shownAt = Date.now();
    }
  }, 180);
}
export function reqEnd() {
  reqTracker.pending = Math.max(0, reqTracker.pending - 1);
  if (reqTracker.pending !== 0) return;
  clearTimeout(reqTracker.showTimer);
  const bar = document.getElementById('reqBar');
  if (!bar) return;
  const elapsed = Date.now() - reqTracker.shownAt;
  const wait = bar.classList.contains('on') ? Math.max(0, 300 - elapsed) : 0;
  clearTimeout(reqTracker.hideTimer);
  reqTracker.hideTimer = setTimeout(() => {
    if (reqTracker.pending === 0) bar.classList.remove('on');
  }, wait);
}

export async function api(path, opts = {}) {
  // 没有超时的 fetch 会永久挂起：轮询回调 await 住之后再也不返回，
  // 表现为"页面卡在旧数据上，手动刷新才恢复"。
  const background = !!opts.background;
  const ctl = new AbortController();
  const timer = setTimeout(() => ctl.abort(), 12000);
  if (!background) reqStart();
  let r;
  try {
    r = await fetch(path, {
      headers: { Accept: 'application/json' },
      credentials: 'same-origin',
      cache: 'no-store',
      signal: ctl.signal,
    });
  } catch (err) {
    // 超时保留 AbortError（renderErrorHTML 会给出「请求超时」提示）；
    // 断网/服务不可达时给出中文说明，而不是把 "Failed to fetch" 甩给用户。
    if (err && err.name === 'AbortError') throw err;
    const e = new Error(tr("网络请求失败，请检查与服务端的连接"));
    e.status = 0;
    e.cause = err;
    throw e;
  } finally {
    clearTimeout(timer);
    if (!background) reqEnd();
  }
  if (r.status === 401) {
    authLost();
    const e = new Error(tr("登录状态已失效"));
    e.status = 401;
    throw e;
  }
  if (!r.ok) {
    // 优先使用服务端 {error:"…"} 的中文原因，而不是只有 "HTTP 500"。
    let msg = '';
    try {
      const body = await r.json();
      msg = (body && (body.error || body.message)) || '';
    } catch (_) { /* 错误响应可能不是 JSON（如反代 502 页面） */ }
    const e = new Error(msg || (r.status + ' ' + (r.statusText || tr("请求失败"))));
    e.status = r.status;
    throw e;
  }
  try {
    return await r.json();
  } catch (_) {
    const e = new Error(tr("服务端返回了无法解析的数据"));
    e.status = r.status;
    throw e;
  }
}

/* ---------------- 交互辅助 ---------------- */

// setBusy：切换按钮的忙碌态（旋转指示 + 禁用 + aria-busy）。
// 管理台所有异步按钮统一走这里：手写 btn.disabled 的地方被替换成 setBusy，
// 视觉上才有一致的「正在处理」反馈。withBusy 是它的 Promise 包装。
export function setBusy(btn, on) {
  if (!btn) return;
  btn.classList.toggle('busy', !!on);
  if (on) {
    btn.setAttribute('aria-busy', 'true');
    btn.disabled = true;
  } else {
    btn.removeAttribute('aria-busy');
    btn.disabled = false;
  }
}

// withBusy：异步操作期间锁定按钮并显示旋转指示（.btn.busy），结束后恢复。
// 防止弱网下重复提交，也让用户知道「点击已生效、正在处理」。
export async function withBusy(btn, task) {
  if (!btn) return task();
  if (btn.classList.contains('busy')) return undefined;
  setBusy(btn, true);
  try {
    return await task();
  } finally {
    setBusy(btn, false);
  }
}

// emptyStateHTML 统一空状态：图标 + 标题 + 可选说明 + 可选操作按钮（HTML 片段）。
export function emptyStateHTML(title, opts = {}) {
  const icon = '<svg class="empty-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="3" y="5" width="18" height="14" rx="2"/><path d="M3 10h18M8 15h4"/></svg>';
  return `<div class="empty">
    ${icon}
    <div class="empty-title">${esc(title)}</div>
    ${opts.hint ? `<div class="empty-hint">${esc(opts.hint)}</div>` : ''}
    ${opts.action ? `<div class="empty-actions">${opts.action}</div>` : ''}
  </div>`;
}

// emptyForSearch 检索无结果时的统一空状态（带「清除检索」按钮）。
export function emptyForSearch(subject) {
  return emptyStateHTML(`${tr("没有匹配的")}${subject}`, {
    hint: tr("检索只匹配当前页面的可见字段；换个关键词，或清除检索查看全部。"),
    action: tr("<button class=\"btn sm\" type=\"button\" data-clear-search>清除检索</button>"),
  });
}

// clearSearch 清空顶栏检索并重绘（供空状态按钮与清空按钮共用）。
export function clearSearch() {
  const inp = document.getElementById('searchInput');
  if (inp) inp.value = '';
  const clearBtn = document.getElementById('searchClear');
  if (clearBtn) clearBtn.hidden = true;
  if (state.search) {
    state.search = '';
    state.alertPage = 1;
    state.alertRecPage = 1;
    state.auditPage = 1;
  }
  state.nodeCardLimit = 0;
  return render();
}

/* ---------------- 表单行内校验 ----------------
   原生校验气泡样式随浏览器而异且会自动消失；这里在 invalid 捕获阶段
   补上中文原因（.field-err + aria-invalid），用户修改后自动清除。 */
function fieldErrorText(el) {
  const v = el.validity || {};
  const holder = el.closest && el.closest('.field, .login-field');
  const labEl = holder && holder.querySelector('.field-label, .login-label');
  const label = labEl ? (labEl.textContent || '').replace(/\s*\*\s*$/, '').trim() : '';
  const pre = label ? label + '：' : '';
  if (v.valueMissing) {
    if (el.type === 'checkbox') return tr("请勾选此项");
    if (el.tagName === 'SELECT') return pre + tr("请选择一项");
    return pre + tr("请填写此项");
  }
  if (v.typeMismatch) {
    if (el.type === 'email') return pre + tr("邮箱格式不正确（例如 name@example.com）");
    if (el.type === 'url') return pre + tr("网址格式不正确（需以 http:// 或 https:// 开头）");
    return pre + tr("格式不正确");
  }
  if (v.patternMismatch) return pre + (el.title || tr("格式不符合要求，请按提示填写"));
  if (v.tooShort) return pre + `${tr("至少需要 ")}${el.minLength}${tr(" 个字符（当前 ")}${String(el.value || '').length}${tr(" 个）")}`;
  if (v.tooLong) return pre + `${tr("最多 ")}${el.maxLength}${tr(" 个字符")}`;
  if (v.rangeUnderflow) return pre + `${tr("不能小于 ")}${el.min}`;
  if (v.rangeOverflow) return pre + `${tr("不能大于 ")}${el.max}`;
  if (v.stepMismatch) return pre + tr("数值不符合步长要求");
  if (v.badInput) return pre + tr("请输入有效数值");
  if (el.validationMessage) return pre + el.validationMessage;
  return tr("请检查此项");
}

function setFieldError(el, msg) {
  const holder = el.closest && el.closest('.field, .login-field');
  if (!holder) return;
  holder.classList.add('invalid');
  el.setAttribute('aria-invalid', 'true');
  let err = holder.querySelector(':scope > .field-err');
  if (!err) {
    err = document.createElement('span');
    err.className = 'field-err';
    err.setAttribute('role', 'alert');
    err.id = 'fe' + Math.random().toString(36).slice(2, 8);
    holder.appendChild(err);
  }
  if (!el.hasAttribute('aria-describedby')) el.setAttribute('aria-describedby', err.id);
  err.textContent = msg;
}

function clearFieldError(el) {
  const holder = el.closest && el.closest('.field, .login-field');
  if (!holder) return;
  holder.classList.remove('invalid');
  el.removeAttribute('aria-invalid');
  const err = holder.querySelector(':scope > .field-err');
  if (err) err.remove();
}

document.addEventListener('invalid', (e) => {
  const el = e.target;
  if (!el || !el.closest || !el.closest('.field, .login-field')) return;
  setFieldError(el, fieldErrorText(el));
}, true);
document.addEventListener('input', (e) => {
  const el = e.target;
  if (el && el.closest && el.closest('.field.invalid, .login-field.invalid')) clearFieldError(el);
}, true);
document.addEventListener('change', (e) => {
  const el = e.target;
  if (el && el.closest && el.closest('.field.invalid, .login-field.invalid')) clearFieldError(el);
}, true);

/* 统一接管原生校验气泡：给所有表单加 novalidate（含之后动态创建的弹窗表单），
   在提交捕获阶段逐字段 checkValidity()（会同步触发 invalid → 上面的 setFieldError
   渲染中文行内错误）。有错就阻止提交并聚焦第一个无效字段。
   目的：各浏览器表现一致，不再出现「原生气泡 + 行内提示」两套文案叠在一起。 */
function markNoValidate(root) {
  if (!root || root.nodeType !== 1) return;
  if (root.tagName === 'FORM') root.noValidate = true;
  if (root.querySelectorAll) root.querySelectorAll('form').forEach((f) => { f.noValidate = true; });
}
markNoValidate(document.body);
new MutationObserver((muts) => {
  for (const m of muts) {
    for (const n of m.addedNodes) if (n.nodeType === 1) markNoValidate(n);
  }
}).observe(document.body, { childList: true, subtree: true });
document.addEventListener('submit', (e) => {
  const form = e.target;
  if (!form || form.tagName !== 'FORM') return;
  markNoValidate(form);
  let firstInvalid = null;
  for (const el of Array.from(form.elements)) {
    if (!el.willValidate) continue;
    if (!el.checkValidity() && !firstInvalid) firstInvalid = el;
  }
  if (!firstInvalid) return;
  e.preventDefault();
  e.stopImmediatePropagation();
  try {
    firstInvalid.focus();
    if (firstInvalid.scrollIntoView) firstInvalid.scrollIntoView({ block: 'center', behavior: 'smooth' });
  } catch (_) { /* 隐藏字段无法聚焦时忽略 */ }
}, true);

// 会话失效统一入口：停掉轮询并弹出登录页。authRequired 同时是
// "登录页已显示" 的标记，重复触发不再重绘，避免抹掉用户正在输入的内容。
export function authLost() {
  state.authenticated = false;
  state.user = null;
  updateUserMenu();
  if (state.authRequired) return;
  state.authRequired = true;
  setTimeout(() => { if (state.authRequired) showLoginGate(); }, 0);
}

/* ---------------- SVG 绘图 ---------------- */

function scale(vals, h, pad = 2) {
  let min = Math.min(...vals), max = Math.max(...vals);
  if (!isFinite(min) || !isFinite(max)) { min = 0; max = 1; }
  if (max - min < 0.001) { max = min + 1; }
  return (v) => h - pad - ((v - min) / (max - min)) * (h - pad * 2);
}

function pathFrom(values, w, h, pad = 2) {
  if (!values.length) return '';
  const y = scale(values, h, pad);
  const step = values.length > 1 ? w / (values.length - 1) : w;
  return values.map((v, i) => `${i ? 'L' : 'M'}${(i * step).toFixed(1)},${y(v).toFixed(1)}`).join(' ');
}

/** 迷你曲线：带渐变填充 */
export function sparkline(values, color, h = 34) {
  if (!values || values.length < 2) {
    return `<svg viewBox="0 0 100 ${h}" preserveAspectRatio="none"><line x1="0" y1="${h / 2}" x2="100" y2="${h / 2}" stroke="var(--line-2)" stroke-width="1" stroke-dasharray="2 3"/></svg>`;
  }
  const w = 100;
  const d = pathFrom(values, w, h, 3);
  const area = `${d} L${w},${h} L0,${h} Z`;
  const id = 'g' + Math.random().toString(36).slice(2, 8);
  return `<svg viewBox="0 0 ${w} ${h}" preserveAspectRatio="none">
    <defs><linearGradient id="${id}" x1="0" y1="0" x2="0" y2="1">
      <stop offset="0%" stop-color="${color}" stop-opacity="0.24"/>
      <stop offset="100%" stop-color="${color}" stop-opacity="0"/>
    </linearGradient></defs>
    <path d="${area}" fill="url(#${id})"/>
    <path d="${d}" fill="none" stroke="${color}" stroke-width="1.6" stroke-linejoin="round" stroke-linecap="round" vector-effect="non-scaling-stroke"/>
  </svg>`;
}

/* ---------------- 图表交互 ----------------
   曲线是 innerHTML 渲染出来的，事件不能内联（CSP 禁止）。
   图表数据存入 registry，由绑定在 #view 上的委托监听统一处理悬停。 */
const chartRegistry = new Map();
let chartSeq = 0;
let activeChart = null;

function chartAxisTime(ts, spanSec) {
  const d = new Date(ts * 1000);
  const p = (n) => String(n).padStart(2, '0');
  if (spanSec > 180 * 86400) return `${d.getFullYear()}-${p(d.getMonth() + 1)}`;
  if (spanSec > 2 * 86400) return `${p(d.getMonth() + 1)}-${p(d.getDate())}`;
  return `${p(d.getHours())}:${p(d.getMinutes())}`;
}

function chartTipTime(ts) {
  const d = new Date(ts * 1000);
  const p = (n) => String(n).padStart(2, '0');
  return `${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
}

function hideChartTips() {
  $$('.chart-tip').forEach((t) => { t.hidden = true; });
  if (activeChart) {
    activeChart.querySelector('.chart-cross')?.setAttribute('opacity', '0');
    activeChart._chartIdx = null;
    activeChart = null;
  }
}

// 显示某个数据点的十字线与读数。指针移动与键盘导航共用同一条渲染路径，
// 避免两套逻辑出现「鼠标有读数、键盘没有」或数值口径分叉。
function showChartPoint(wrap, idx, clientX) {
  const c = chartRegistry.get(wrap.dataset.chartId);
  if (!c || !c.pts.length) return;
  const box = wrap.getBoundingClientRect();
  if (!box.width) return;
  const i = Math.max(0, Math.min(c.pts.length - 1, idx));
  const pt = c.pts[i];
  if (activeChart && activeChart !== wrap) {
    activeChart.querySelector('.chart-cross')?.setAttribute('opacity', '0');
    const oldTip = activeChart.querySelector('.chart-tip');
    if (oldTip) oldTip.hidden = true;
  }
  activeChart = wrap;
  const cross = wrap.querySelector('.chart-cross');
  if (cross) {
    cross.setAttribute('opacity', '1');
    cross.querySelector('line').setAttribute('x1', pt.x);
    cross.querySelector('line').setAttribute('x2', pt.x);
    cross.querySelector('circle').setAttribute('cx', pt.x);
    cross.querySelector('circle').setAttribute('cy', pt.y);
  }
  const tip = wrap.querySelector('.chart-tip');
  if (tip) {
    const time = c.times ? chartTipTime(c.times[i]) : '';
    const value = c.fmt(pt.v);
    // 分位带存在时补一行 p50–p95：停在某个点上就能看到
    // "这个时刻的桶里，尾部样本到了多少"，不用回头对照统计行。
    let bandTxt = '';
    if (c.band) {
      const lo = c.band.lo[i], hi = c.band.hi[i];
      if (typeof lo === 'number' && typeof hi === 'number' && hi > 0) {
        bandTxt = `<span class="tip-val mono" data-s="color:var(--fg-2)">p50–p95 ${esc(c.fmt(lo))}–${esc(c.fmt(hi))}</span>`;
      }
    }
    tip.innerHTML = `${time ? `<span class="tip-time">${esc(time)}</span>` : ''}<span class="tip-val mono">${esc(c.label ? c.label + ' ' : '')}${esc(value)}</span>${bandTxt}`;
    tip.hidden = false;
    const px = clientX != null ? clientX - box.left : (pt.x / c.w) * box.width;
    tip.style.left = Math.max(70, Math.min(box.width - 70, px)) + 'px';
  }
}

export function bindChartHover() {
  const view = $('#view');
  if (!view || view.dataset.chartBound) return;
  view.dataset.chartBound = '1';
  view.addEventListener('pointermove', (e) => {
    const wrap = e.target.closest ? e.target.closest('.chart-wrap') : null;
    if (!wrap) { hideChartTips(); return; }
    const c = chartRegistry.get(wrap.dataset.chartId);
    if (!c || !c.pts.length) return;
    const box = wrap.getBoundingClientRect();
    const svg = wrap.querySelector('svg');
    if (!svg) return;
    // viewBox 的绘图区换算到屏幕坐标后再取最近点，
    // 避免 preserveAspectRatio=none 时直接用 offsetX 造成偏移。
    const left = box.left + box.width * (c.padL / c.w);
    const right = box.left + box.width * ((c.padL + c.iw) / c.w);
    const x = Math.max(left, Math.min(right, e.clientX));
    const ratio = (x - left) / Math.max(1, right - left);
    const idx = Math.round(ratio * (c.pts.length - 1));
    wrap._chartIdx = idx;
    showChartPoint(wrap, idx, e.clientX);
  });
  // 键盘读数：聚焦图表默认落在最新点；←/→ 逐点，PageUp/PageDown 跳 10%，
  // Home/End 到首尾。读数写进 .chart-tip（role=status aria-live=polite），
  // 读屏用户每移动一步就能听到时间与数值。
  view.addEventListener('keydown', (e) => {
    const wrap = e.target.closest ? e.target.closest('.chart-wrap') : null;
    if (!wrap) return;
    const c = chartRegistry.get(wrap.dataset.chartId);
    if (!c || !c.pts.length) return;
    const last = c.pts.length - 1;
    const pageStep = Math.max(1, Math.round(c.pts.length / 10));
    let idx = wrap._chartIdx == null ? last : wrap._chartIdx;
    switch (e.key) {
      case 'ArrowLeft': idx = Math.max(0, idx - 1); break;
      case 'ArrowRight': idx = Math.min(last, idx + 1); break;
      case 'PageUp': idx = Math.max(0, idx - pageStep); break;
      case 'PageDown': idx = Math.min(last, idx + pageStep); break;
      case 'Home': idx = 0; break;
      case 'End': idx = last; break;
      case 'Escape': hideChartTips(); return;
      default: return;
    }
    e.preventDefault();
    wrap._chartIdx = idx;
    showChartPoint(wrap, idx);
  });
  view.addEventListener('focusin', (e) => {
    const wrap = e.target.closest ? e.target.closest('.chart-wrap') : null;
    if (!wrap) return;
    const c = chartRegistry.get(wrap.dataset.chartId);
    if (!c || !c.pts.length) return;
    wrap._chartIdx = c.pts.length - 1;
    showChartPoint(wrap, wrap._chartIdx);
  });
  view.addEventListener('focusout', (e) => {
    const wrap = e.target.closest ? e.target.closest('.chart-wrap') : null;
    if (wrap) hideChartTips();
  });
  view.addEventListener('pointerleave', hideChartTips);
}

/** 大图：带网格、坐标、面积填充；可传入 times/label 启用横轴与悬停读数 */
export function areaChart(values, color, opts = {}) {
  const w = 640, h = opts.height || 132, padL = 34, padR = 6, padT = 8, padB = 18;
  if (!values || values.length < 2) {
    return `${tr("<div class=\"empty\" data-s=\"padding:34px 0\">暂无数据</div>")}`;
  }
  const iw = w - padL - padR, ih = h - padT - padB;
  // 分位带（可选）：opts.band = { lo, hi }，与 values 等长的两个数组。
  // 用途是把「均值」与「较差的 5% 样本」之间的分布形态画出来 ——
  // 一条贴着平均值的线看不出容量风险，p95 与 mean 的间距才是风险本身。
  // 缺值用 null 表示（老桶没有直方图），不能补 0，否则会画出一条从 0 起算的假阴影。
  const rawLo = opts.band && Array.isArray(opts.band.lo) && opts.band.lo.length === values.length ? opts.band.lo : null;
  const rawHi = opts.band && Array.isArray(opts.band.hi) && opts.band.hi.length === values.length ? opts.band.hi : null;
  const bandVals = [];
  if (rawLo && rawHi) {
    for (let i = 0; i < values.length; i++) {
      const lo = rawLo[i], hi = rawHi[i];
      if (typeof lo === 'number' && typeof hi === 'number' && hi > 0 && lo >= 0) {
        bandVals.push(lo, hi);
      }
    }
  }
  const scaleVals = bandVals.length ? values.concat(bandVals) : values;
  // 机群均值参考线（可选）：opts.ref 与 values 等长，null 表示该点无机群数据。
  // 参考值计入纵轴缩放，否则虚线可能画出可视区外。
  const ref = Array.isArray(opts.ref) && opts.ref.length === values.length ? opts.ref : null;
  if (ref) {
    for (const v of ref) {
      if (typeof v === 'number' && isFinite(v)) scaleVals.push(v);
    }
  }
  let min = Math.min(...scaleVals), max = Math.max(...scaleVals);
  if (max - min < 0.001) { max = min + 1; }
  // 留 10% 顶部余量，纵轴取整
  const span = max - min;
  min = Math.max(0, min - span * 0.12);
  max = max + span * 0.12;
  const y = (v) => padT + ih - ((v - min) / (max - min)) * ih;
  const step = values.length > 1 ? iw / (values.length - 1) : iw;
  const pts = values.map((v, i) => `${(padL + i * step).toFixed(1)},${y(v).toFixed(1)}`);
  const line = 'M' + pts.join(' L');
  const area = `${line} L${(padL + iw).toFixed(1)},${padT + ih} L${padL},${padT + ih} Z`;
  const id = 'a' + Math.random().toString(36).slice(2, 8);

  // 分位带路径：按「连续有效区段」分段绘制。中间缺一段（例如只有最近几天
  // 才有直方图）时不能把两端连起来，否则会跨过整个空缺画出一条错误的斜带。
  let bandPaths = [];
  let edgePaths = [];
  if (rawLo && rawHi) {
    let run = [];
    const flush = () => {
      if (run.length >= 2) {
        const top = run.map((p) => `${p.x.toFixed(1)},${p.hi.toFixed(1)}`).join(' L');
        const bottom = run.slice().reverse().map((p) => `${p.x.toFixed(1)},${p.lo.toFixed(1)}`).join(' L');
        bandPaths.push('M' + top + ' L' + bottom + ' Z');
        edgePaths.push('M' + top);
      }
      run = [];
    };
    for (let i = 0; i < values.length; i++) {
      const lo = rawLo[i], hi = rawHi[i];
      if (typeof lo === 'number' && typeof hi === 'number' && hi > 0 && lo >= 0) {
        run.push({ x: padL + i * step, lo: y(lo), hi: y(hi) });
      } else {
        flush();
      }
    }
    flush();
  }

  // 4 条横向网格
  const fmt = opts.fmt || ((v) => v.toFixed(0));
  let grid = '';
  for (let i = 0; i <= 3; i++) {
    const gv = min + ((max - min) / 3) * i;
    const gy = y(gv);
    grid += `<line x1="${padL}" y1="${gy.toFixed(1)}" x2="${w - padR}" y2="${gy.toFixed(1)}" stroke="var(--line)" stroke-width="1"/>
             <text x="${padL - 6}" y="${(gy + 3).toFixed(1)}" text-anchor="end" font-size="9" fill="var(--fg-3)" font-family="ui-monospace,monospace">${fmt(gv)}</text>`;
  }

  const times = Array.isArray(opts.times) && opts.times.length === values.length ? opts.times : null;
  let xAxis = '';
  if (times) {
    const spanSec = times[times.length - 1] - times[0];
    const picks = [...new Set([0, Math.floor((values.length - 1) / 3), Math.floor(2 * (values.length - 1) / 3), values.length - 1])];
    xAxis = `<div class="chart-x">${picks.map((i) => `<span>${esc(chartAxisTime(times[i], spanSec))}</span>`).join('')}</div>`;
  }
  const cid = 'c' + (++chartSeq);
  const validNums = values.filter((v) => typeof v === 'number' && isFinite(v));
  const numMin = validNums.length ? Math.min(...validNums) : 0;
  const numMax = validNums.length ? Math.max(...validNums) : 0;
  const numLast = validNums.length ? validNums[validNums.length - 1] : 0;
  const ariaLabel = `$${opts.label || '指标'}${tr(" 历史曲线，共 ")}${values.length}${tr(" 个点，范围 ")}${fmt(numMin)}${tr(" 至 ")}${fmt(numMax)}${tr("，最新 ")}${fmt(numLast)}${tr("；左右方向键逐点读取，PageUp/PageDown 跳 10%")}`;
  // 机群均值虚线路径：连续非空区段分段绘制（机群数据可能有缺口）。
  let refPath = '';
  if (ref) {
    let run = [];
    const flushRef = () => {
      if (run.length >= 2) refPath += 'M' + run.join(' L');
      run = [];
    };
    for (let i = 0; i < values.length; i++) {
      const v = ref[i];
      if (typeof v === 'number' && isFinite(v)) {
        run.push(`${(padL + i * step).toFixed(1)},${y(v).toFixed(1)}`);
      } else {
        flushRef();
      }
    }
    flushRef();
  }
  chartRegistry.set(cid, {
    padL, iw, w, label: opts.label || '', fmt, times,
    pts: values.map((v, i) => ({ x: +(padL + i * step).toFixed(1), y: +y(v).toFixed(1), v })),
    // 悬停读数要能显示 p50–p95，因此把原始值一并存起来（不用屏幕坐标）
    band: rawLo && rawHi ? { lo: rawLo, hi: rawHi } : null,
  });

  return `<div class="chart-wrap" data-chart-id="$${cid}${tr("\" tabindex=\"0\" role=\"group\" aria-roledescription=\"可交互图表\" aria-label=\"")}${esc(ariaLabel)}">
    <svg viewBox="0 0 $${w} $${h}" preserveAspectRatio="none" data-s="width:100%;height:$${h}px;display:block">
      <defs><linearGradient id="$${id}" x1="0" y1="0" x2="0" y2="1">
        <stop offset="0%" stop-color="$${color}" stop-opacity="0.20"/>
        <stop offset="100%" stop-color="$${color}" stop-opacity="0"/>
      </linearGradient></defs>
      $${grid}
      $${bandPaths.map((d) => `<path d="${d}" fill="${color}" fill-opacity="0.13"/>`).join('')}
      $${edgePaths.map((d) => `<path d="${d}" fill="none" stroke="${color}" stroke-width="1" stroke-opacity="0.5" stroke-dasharray="3 3"/>`).join('')}
      <path d="$${area}" fill="url(#$${id})"/>
      $${refPath ? `<path d="${refPath}" fill="none" stroke="var(--fg-3)" stroke-width="1.4" stroke-dasharray="5 4" opacity="0.85"/>` : ''}
      <path d="$${line}" fill="none" stroke="$${color}" stroke-width="1.8" stroke-linejoin="round" stroke-linecap="round"/>
      <g class="chart-cross" opacity="0" pointer-events="none">
        <line x1="0" y1="$${padT}" x2="0" y2="$${padT + ih}" stroke="var(--fg-3)" stroke-width="1" stroke-dasharray="3 3"/>
        <circle cx="0" cy="0" r="3" fill="$${color}" stroke="var(--panel)" stroke-width="1.5"/>
      </g>
    </svg>
    <div class="chart-tip" role="status" aria-live="polite" aria-atomic="true" hidden></div>
    $${xAxis}
  </div>`;
}

/* ---------------- CSP 兼容的样式赋值 ----------------
   style-src 收紧为 'self' 后，HTML 标记里的 style="..." 被浏览器拦截；
   模板统一输出 data-s="..."，插入 DOM 后通过 CSSOM（element.style）
   赋值 —— CSSOM 修改不受 style-src 限制，仍在 CSP 保护下。
   用 MutationObserver 在微任务里处理新插入节点（绘制前完成，无闪烁）。 */
function applyDataStyles(root) {
  if (!root || root.nodeType !== 1) return;
  if (root.hasAttribute && root.hasAttribute('data-s')) {
    root.style.cssText = root.getAttribute('data-s');
    root.removeAttribute('data-s');
  }
  if (!root.querySelectorAll) return;
  root.querySelectorAll('[data-s]').forEach((el) => {
    el.style.cssText = el.getAttribute('data-s');
    el.removeAttribute('data-s');
  });
}
applyDataStyles(document);
new MutationObserver((muts) => {
  for (const m of muts) {
    for (const n of m.addedNodes) if (n.nodeType === 1) applyDataStyles(n);
  }
}).observe(document.body, { childList: true, subtree: true });
