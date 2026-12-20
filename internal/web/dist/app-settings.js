/* Rollcall 管理台模块：实例健康、设置页与节点接入/导入/升级
 * 零构建链（go:embed 直接分发）。原生 ES 模块：index.html 仅加载入口 /app.js，其余模块通过显式 import 声明依赖。
 */

import { $, $$, TRAFFIC_MODES, api, bytes, clock, copyText, dur, esc, pct, sectionActions, setBusy, state } from './app-core.js';
import { adminApi, checkbox, field, formData, selectField, setServerTheme, showAccountDialog, showPasswordDialog, showRawToken, showTOTPDisableDialog, showTOTPSetupDialog, toast } from './app-admin.js';
import { openServiceDialog, testServiceNow } from './app-views-services.js';
import { modalConfirm, openDialog, openNotifyJobsDialog, openUpgradeBatchDialog, showNodeEdit, splitTags } from './app-statuspage.js';
import { THEME_DEFAULT_ACCENT, THEME_DEFAULT_ACCENT_DARK, applyThemeVars, doLogout, render, showLoginGate, showPasskeyRegisterDialog, showPasskeyRevokeDialog } from './app.js';

/* ---------------- 实例健康 ---------------- */

let healthTimer = null;

// SSE 连接（见 tickLive 附近的 __ensureStream）

// healthBody 渲染卡片主体。所有数值都可缺省：老服务端没有该接口时
// 前端不应整页报错，只是不显示这块。
function healthBody(h) {
  if (!h || !h.nodes) return `<div class="empty">实例状态暂时不可用</div>`;
  const s = h.save || {}, mem = h.memory || {}, rep = h.reports || {};
  const nodes = h.nodes || {}, nt = h.notify || {};

  const up = Number(h.uptimeSeconds) || 0;
  const upText = up >= 86400
    ? `${Math.floor(up / 86400)} 天 ${Math.floor((up % 86400) / 3600)} 小时`
    : up >= 3600 ? `${Math.floor(up / 3600)} 小时 ${Math.floor((up % 3600) / 60)} 分`
      : up >= 60 ? `${Math.floor(up / 60)} 分钟` : `${Math.round(up)} 秒`;

  const expected = Number(rep.expected) || 0;
  const got = Number(rep.last60s) || 0;
  // 低于预期的 60% 才算"掉队"：上报本来就有抖动，卡太严会长期显示黄色。
  const reportOk = expected === 0 || got >= expected * 0.6;

  const total = Math.max(1, (s.copyMs || 0) + (s.marshalMs || 0) + (s.encodeMs || 0) + (s.writeMs || 0));
  // 亚毫秒的段显示 <0.1 而不是 0.0：后者会被误读成"没花时间"
  const msText = (v) => {
    const n = Number(v) || 0;
    if (n <= 0) return '0 ms';
    return n < 0.05 ? '<0.1 ms' : n.toFixed(1) + ' ms';
  };
  const seg = (label, ms, color) => `
    <div data-s="display:flex;align-items:center;gap:8px;margin:5px 0">
      <span data-s="width:56px;color:var(--fg-3);font-size:11.5px">${label}</span>
      <span data-s="flex:1;height:6px;background:var(--panel-2);border-radius:3px;overflow:hidden">
        <span data-s="display:block;height:100%;width:${Math.max(1, (Number(ms) || 0) / total * 100).toFixed(1)}%;background:${color}"></span>
      </span>
      <span class="mono" data-s="width:62px;text-align:right;font-size:11.5px">${msText(ms)}</span>
    </div>`;

  return `
    <div class="health-grid">
      <div>
        <div data-s="display:flex;gap:8px;flex-wrap:wrap;margin-bottom:10px">
          <span class="badge mute">${esc(h.version || 'dev')}</span>
          <span class="badge mute">运行 ${upText}</span>
          <span class="badge ${nodes.online === nodes.total ? 'ok' : 'warn'}">在线 ${nodes.online}/${nodes.total}</span>
          <span class="badge mute">限速条目 ${Number(h.limiterEntries) || 0}</span>
        </div>
        <div class="field-hint" data-s="display:grid;grid-template-columns:repeat(auto-fit,minmax(150px,1fr));gap:6px 14px">
          <span class="health-stat">内存（堆）：<b class="mono">${bytes(mem.heapAllocBytes)}</b></span>
          <span class="health-stat">协程：<b class="mono">${Number(h.goroutines) || 0}</b></span>
          <span class="health-stat">上报（60s）：<b class="mono">${got}</b> / 预期 <b class="mono">${expected}</b></span>
          <span class="health-stat">速率：<b class="mono">${(Number(rep.perSecond) || 0).toFixed(2)}</b> 次/秒</span>
          <span class="health-stat">通知队列：<b class="mono">${Number(nt.pending) || 0}</b> 待投递</span>
          <span class="health-stat">已送达：<b class="mono">${Number(nt.sent) || 0}</b></span>
        </div>
        <div data-s="margin-top:10px">
          <span class="badge ${reportOk ? 'ok' : 'warn'}">${reportOk ? '采集正常' : '采集可能掉队'}</span>
          <span class="badge ${(Number(s.failures) || 0) === 0 ? 'ok' : 'crit'}">快照失败 ${Number(s.failures) || 0}</span>
        </div>
      </div>
      <div>
        <div data-s="display:flex;justify-content:space-between;align-items:baseline;margin-bottom:6px">
          <span class="sub-title">最近一次快照</span>
          <span class="mono" data-s="font-size:11.5px;color:var(--fg-3)">
            ${(Number(s.lastDurationMs) || 0).toFixed(0)} ms · ${bytes(s.bytes)}
          </span>
        </div>
        ${seg('深拷贝', s.copyMs, 'var(--accent)')}
        ${seg('JSON', s.marshalMs, 'var(--accent-2)')}
        ${seg('gzip', s.encodeMs, 'var(--ok)')}
        ${seg('写盘', s.writeMs, 'var(--fg-3)')}
        ${Number(s.seriesMs) > 0 ? seg('历史分片', s.seriesMs, 'var(--crit)') : ''}
        <div class="field-hint" data-s="margin-top:8px">
          配置与当前态每 60 秒一次，历史分片每 5 分钟一次（各自独立计费）；
          编码与压缩都在锁外。上次成功：${Number(s.lastSuccessAgoSeconds) || 0} 秒前。
        </div>
      </div>
    </div>`;
}

async function refreshHealthCard() {
  const el = document.getElementById('healthBody');
  // 切走页面后定时器还在跑，这里必须自检，否则会往不存在的节点写。
  if (!el || state.route !== 'settings') return;
  try {
    const h = await adminApi('/api/admin/health');
    el.innerHTML = healthBody(h);
  } catch (e) {
    // 轮询失败不覆盖页面：卡片保留上一次的数据，避免闪成错误态。
  }
}

// 能力矩阵：设置页尾部的静态自述。只陈述事实、与 README 功能清单同步维护，
// 不从接口取数——它是文档，不是状态面板；口径与竞品对照页一致（● ◐ ○ –）。
const CAP_MATRIX = [
  ['采集与指标', [
    ['基础资源指标（CPU / 内存 / Swap / 磁盘 / 负载 / TCP / 进程 / 运行时长 / 网络）', 'yes', '#/nodes', '节点详情 1h–365d 时序图'],
    ['多挂载点 / 每网卡 / 磁盘 I/O 分项采集', 'yes', '#/nodes', '节点详情可展开'],
    ['平台范围：仅 Linux 有指标采集', 'part', '', 'Windows/macOS 可接入但无数据（占位实现）'],
    ['SSH 登录记录（Agent 读 wtmp，只报增量）', 'part', '#/nodes', '依赖节点 sshd 实际写入 wtmp'],
    ['GPU / 温度 / 容器级指标', 'no', '', '未采集'],
    ['统计网卡自动过滤（bond 从属 / veth / docker / cni）', 'yes', '', '网卡集合不可手动指定'],
  ]],
  ['服务探测', [
    ['HTTP(S) / TCP / DNS / ICMP 四种探测', 'yes', '#/services', '异常自动置顶，同目标并排对比'],
    ['证书到期 / 丢包率 / 抖动指标与阈值告警', 'yes', '#/alerts', '规则模板一键套用'],
    ['探测由控制端统一发起', 'yes', '#/services', '节点侧探测刻意不做（Agent 单向边界）'],
  ]],
  ['告警与通知', [
    ['资源 / 离线 / 流量配额 / 到期 / 延迟 / 丢包 / 抖动规则', 'yes', '#/alerts', '逐规则静默与全局免打扰'],
    ['10 通知通道 + 本地插件', 'yes', '#/settings', 'Outbox 持久化重试，逐通道测试'],
    ['IP 变更 / 后台登录 / 多台离线合并通知', 'yes', '#/settings', ''],
  ]],
  ['历史与容量', [
    ['分层保留：24h 原始 / 7d 1m / 30d 5m / 365d 1h', 'yes', '#/nodes', '长范围自动聚合，不拉全量原始点'],
    ['加密配置备份 + 自动调度', 'yes', '#/settings', 'AES-256-GCM'],
  ]],
  ['公开状态页', [
    ['总开关 + 访问令牌 + 逐台隐藏 + 公开备注', 'yes', '#/statuspage', '默认开启；显式关闭时匿名一律 404'],
    ['24h 色块 / 历史趋势 / 地图 / 活动流 / 维护窗口 / 事件', 'yes', '#/statuspage', '板块可拖拽排序'],
    ['主题包（公开页皮肤）', 'part', '#/settings', '脚本与面板同源执行，安装等同授予管理员权限'],
  ]],
  ['安全', [
    ['Agent 只读（无 os/exec、无监听端口）', 'yes', '', 'go list -deps 可验证'],
    ['上报签名（时间戳 + nonce + HMAC-SHA256，可强制）', 'yes', '#/settings', '强制开启后未签名节点被拒绝'],
    ['Ed25519 发行验签 + Agent 签名自更新 + 自动回滚', 'yes', '#/settings', ''],
    ['TOTP / 登录失败限速 / 管理操作审计', 'yes', '#/audit', ''],
    ['Passkey / 安全入口 / 多用户', 'no', '', '未提供；多用户为刻意不做'],
  ]],
  ['接口与集成', [
    ['作用域 API 令牌 / Prometheus /metrics / CSV 导出', 'yes', '#/settings', ''],
    ['只读 MCP 服务器（rollcall-mcp，stdio）', 'yes', '#/settings', '7 个只读工具，scopes=read 令牌'],
  ]],
  ['部署', [
    ['单二进制零外部依赖 / Linux 四架构', 'yes', '', 'amd64 / arm64 / arm / 386'],
    ['Docker（Dockerfile 自行构建）', 'yes', '', 'docker build --build-arg VERSION=vX.Y.Z'],
    ['一键升级 / 回滚（验签 + 健康检查 + 失败自动回滚）', 'yes', '', 'deploy/rollcall-server-upgrade.sh'],
  ]],
];

function capMatrixHTML() {
  const sym = { yes: ['●', 'cap-yes'], part: ['◐', 'cap-part'], no: ['○', 'cap-no'], na: ['–', 'cap-na'] };
  const body = CAP_MATRIX.map(([group, rows]) => {
    const trs = rows.map(([name, st, link, desc]) => {
      const s = sym[st] || sym.no;
      const label = link ? `<a class="row-link" href="${esc(link)}">${esc(name)}</a>` : esc(name);
      return `<tr><td class="strong">${label}</td>
        <td class="num"><span class="cap-dot ${s[1]}" title="${st === 'yes' ? '具备' : st === 'part' ? '部分或有前提' : '未提供'}">${s[0]}</span></td>
        <td class="cap-desc">${esc(desc || '—')}</td></tr>`;
    }).join('');
    return `<tr class="cap-group"><td colspan="3">${esc(group)}</td></tr>${trs}`;
  }).join('');
  return `
    <section class="section">
      <div class="section-head">
        <h2 class="section-title">能力矩阵</h2>
        <span class="section-meta">静态自述 · 与 README 功能清单同步维护</span>
      </div>
      <div class="panel panel-pad">
        <div class="cap-legend">
          <span><span class="cap-dot cap-yes">●</span> 具备</span>
          <span><span class="cap-dot cap-part">◐</span> 部分或有前提</span>
          <span><span class="cap-dot cap-no">○</span> 未提供</span>
        </div>
        <div class="table-wrap"><table class="assets-table">
          <thead><tr><th>能力</th><th class="num">状态</th><th>说明 / 去哪看</th></tr></thead>
          <tbody>${body}</tbody>
        </table></div>
      </div>
    </section>`;
}

// 切换设置页分类页签：只切换可见性，不重新拉数据（DOM 全量在册，绑定不受影响）。
// 用 replaceState 写回 ?tab= 便于刷新/分享定位——它不触发 hashchange，不会整页重渲染。
function activateSettingsTab(id) {
  const VALID = ['health', 'nodes', 'monitor', 'account', 'appearance', 'storage'];
  if (!VALID.includes(id)) id = 'health';
  $$('#settingsTabs .settings-tab').forEach((b) => {
    const on = b.dataset.tab === id;
    b.classList.toggle('active', on);
    b.setAttribute('aria-selected', on ? 'true' : 'false');
    b.tabIndex = on ? 0 : -1;
  });
  $$('#view .tab-page').forEach((p) => p.classList.toggle('active', p.dataset.tp === id));
  try { localStorage.setItem('rollcall.settings.tab', id); } catch (_) { /* 隐私模式忽略 */ }
  history.replaceState(null, '', '#/settings?tab=' + id);
}

// 页签吸顶位置 = 顶栏实际高度（顶栏 sticky 在窗口滚动之上，页签紧贴其下）。
// CSS 里给了 58px 兜底，这里按真实布局校正；窄屏顶栏换行变高也跟得上。
function positionSettingsTabs() {
  const bar = document.getElementById('settingsTabs');
  const tb = document.querySelector('.topbar');
  if (!bar || !tb) return;
  bar.style.top = tb.offsetHeight + 'px';
}
window.addEventListener('resize', positionSettingsTabs);

export async function viewSettings() {
  if (!state.authenticated) {
    // 与首屏登录共用同一个全屏登录层：验证通过后 render() 会回到当前路由
    // （hash 仍是 #/settings），自然落回设置页。
    state.authRequired = true;
    showLoginGate();
    return;
  }

  let nodes = [], services = [], cfg = null, chans = [], defs = [];
  let themeCfg = null;
  let themePacks = { active: '', dir: '', packs: [] };
  let queue = { stats: {}, jobs: [] };
  let tokens = [];
  let health = null;
  let loadErr = '';
  let autoBk = null;
  let remoteBk = null;
  let upgrades = { items: [], serverVersion: '' };
  let storage = null;
  let repSec = null;
  try {
    const [n, svc, q, th, tk, hl, tp, ab, rb, au, sg, rs] = await Promise.all([
      adminApi('/api/admin/nodes'),
      adminApi('/api/admin/services'),
      adminApi('/api/admin/notify/jobs'),
      adminApi('/api/admin/theme'),
      adminApi('/api/admin/tokens').catch(() => []),
      adminApi('/api/admin/health').catch(() => null),
      adminApi('/api/admin/theme-packs').catch(() => null),
      adminApi('/api/admin/backup/auto').catch(() => null),
      adminApi('/api/admin/backup/remote').catch(() => null),
      adminApi('/api/admin/agent-upgrades').catch(() => null),
      adminApi('/api/admin/storage').catch(() => null),
      adminApi('/api/admin/report-security').catch(() => null),
    ]);
    repSec = rs;
    health = hl;
    autoBk = ab;
    remoteBk = rb;
    storage = sg;
    if (au) upgrades = au;
    nodes = n; services = svc; queue = q || queue; tokens = Array.isArray(tk) ? tk : [];
    themeCfg = th || {};
    if (tp) themePacks = tp;
    const st = await adminApi('/api/admin/settings');
    cfg = st.notify || {};
    chans = st.channels || [];
    defs = st.defs || [];
    state.panelLink = st.panelLink || '';
    state.timezone = st.timezone || '';
    state.timezoneOffsetMin = (st.timezoneOffsetMin === undefined ? null : st.timezoneOffsetMin);
    state.serverVersion = st.version || '';
  } catch (e) {
    if (e.status === 401) return;
    loadErr = e.message;
  }

  if (loadErr) {
    $('#view').innerHTML = `
      <div class="panel panel-pad">
        <div data-s="color:var(--crit);font-weight:600;font-size:13px;margin-bottom:4px">管理接口不可用</div>
        <div data-s="font-size:12px;color:var(--fg-2)">${esc(loadErr)}</div>
        <div class="form-actions" data-s="margin-top:14px">
          <button class="btn" id="retryBtn">重新加载</button>
          <button class="btn danger" id="logoutBtn">退出登录</button>
        </div>
      </div>`;
    $('#retryBtn').onclick = viewSettings;
    $('#logoutBtn').onclick = doLogout;
    return;
  }

  const t = cfg.telegram || {}, w = cfg.webhook || {}, m = cfg.email || {};
  const hourOpts = Array.from({ length: 24 }, (_, i) => ({ v: String(i), t: String(i).padStart(2, '0') + ':00' }));
  const quietStart = cfg.quietStart == null ? -1 : Number(cfg.quietStart);
  const quietEnd = cfg.quietEnd == null ? 7 : Number(cfg.quietEnd);
  const qJobs = queue.jobs || [], qStats = queue.stats || {};
  const qBadge = {
    pending: ['warn', '待投递'], failed: ['crit', '失败'],
    suppressed: ['mute', '已拦截'], sent: ['ok', '已送达'],
  };
  const account = state.user || {};
  const accountName = account.username || 'admin';
  const accountEmail = account.email || '未设置邮箱';
  const accountInitial = accountName.slice(0, 1).toUpperCase();
  const serverVersion = state.serverVersion || '';
  const panelBase = (state.panelLink || location.origin).replace(/\/+$/, '');
  const totpOn = String(account.totpEnabled) === 'true';
  // Passkey 清单：与 TOTP 一样在进入设置页时拉取，失败按空处理（不阻塞设置页）。
  let passkeys = [];
  try {
    const pkResp = await adminApi('/api/admin/account/passkeys');
    passkeys = pkResp.passkeys || [];
  } catch (ex) { /* 列表失败不阻塞设置页 */ }
  const tokenRows = tokens.map((tk) => `<tr>
    <td class="strong">${esc(tk.name)}</td>
    <td class="mono" data-s="font-size:11.5px">${esc(tk.prefix)}…</td>
    <td>${(tk.scopes || []).map((x) => `<span class="badge ${x === 'admin' ? 'warn' : 'mute'}">${esc(x)}</span>`).join(' ')}</td>
    <td class="${(tk.paths && tk.paths.length) ? 'mono' : ''}" data-s="font-size:11.5px">${(tk.paths && tk.paths.length) ? tk.paths.map((p) => esc(p)).join('<br>') : '<span class="text-faint">全部</span>'}</td>
    <td class="mono" data-s="font-size:11.5px">${clock(tk.createdAt)}</td>
    <td data-s="font-size:11.5px">${tk.expiresAt ? `<span class="mono">${clock(tk.expiresAt)}</span>` : '永不过期'}</td>
    <td data-s="font-size:11.5px">${tk.lastUsedAt
      ? `<span class="mono">${clock(tk.lastUsedAt)}</span>${tk.lastUsedIp ? `<br><span class="text-faint mono">${esc(tk.lastUsedIp)}</span>` : ''}`
      : '<span class="text-faint">从未使用</span>'}</td>
    <td class="num"><button class="btn tiny danger" data-del-token="${esc(tk.id)}">删除</button></td>
  </tr>`).join('') || `<tr><td colspan="8"><div class="empty">尚未创建 API 令牌</div></td></tr>`;
  const packList = Array.isArray(themePacks.packs) ? themePacks.packs : [];
  const packOpts = [{ v: '', t: '内置（默认）' }].concat(
    packList.filter((p) => !p.error).map((p) => ({
      v: p.name,
      t: p.title && p.title !== p.name ? p.title + ' · ' + p.name : p.name,
    }))
  );
  const badPacks = packList.filter((p) => p.error);
  const themeDirHint = themePacks.dir || '<数据目录>/themes';
  const ab = autoBk || { enabled: false };
  const abLatest = (ab.files || [])[0];
  const upList = Array.isArray(upgrades.items) ? upgrades.items : [];
  const upState = { done: ['ok', '已完成'], pending: ['warn', '待升级'], missing: ['mute', '已删除'] };
  const upgradeCards = upList.map((b) => {
    const pct = b.total ? Math.round((b.done / b.total) * 100) : 0;
    const rows = (b.targets || []).map((t) => {
      const [cls, label] = upState[t.state] || ['mute', t.state];
      const doneRow = t.state === 'done';
      return `<tr>
        <td class="strong">${esc(t.name || t.id)}</td>
        <td class="mono">${esc(t.before || '—')}</td>
        <td class="mono">${esc(t.current || '—')}</td>
        <td><span class="badge ${cls}">${label}</span></td>
        <td class="num">${doneRow
          ? '<span class="text-faint" data-s="font-size:11px">已完成</span>'
          : `<button class="btn tiny" data-node-agent="${esc(t.id)}">接入命令</button>`}</td>
      </tr>`;
    }).join('') || `<tr><td colspan="4"><div class="empty">清单为空</div></td></tr>`;
    return `<div class="panel panel-pad" data-s="margin-bottom:10px">
      <div class="panel-head">
        <span class="panel-title">目标 ${esc(b.targetVersion || '—')}
          <span class="badge ${pct === 100 ? 'ok' : 'warn'}">${b.done}/${b.total} 完成</span>
          ${b.note ? `<span class="field-hint" data-s="margin-left:8px">${esc(b.note)}</span>` : ''}
        </span>
        <button class="btn tiny danger" data-upgrade-del="${esc(b.id)}">删除</button>
      </div>
      <div class="meter" data-s="margin:8px 0 4px"><i data-s="width:${pct}%;background:${pct === 100 ? 'var(--ok)' : 'var(--warn)'}"></i></div>
      <div class="field-hint" data-s="margin-bottom:10px">创建于 ${esc(clock(b.createdAt))} · ${b.total} 台 · 按各节点最近上报的 Agent 版本推导进度</div>
      <details>
        <summary class="sum">查看节点明细</summary>
        <div class="table-wrap" data-s="margin-top:8px"><table class="maint-table" data-page-size="10">
          <thead><tr><th>节点</th><th>创建时版本</th><th>当前版本</th><th>状态</th><th>操作</th></tr></thead>
          <tbody>${rows}</tbody>
        </table></div>
      </details>
    </div>`;
  }).join('') || `<div class="empty" data-s="padding:18px">还没有升级批次。升级时先建一份清单，节点上报新版本后会自动标记完成。</div>`;

  // 存储与容量：目录占用、历史点数、保留期与审计/备份体积。
  const stg = storage || {};
  const stgEntries = Array.isArray(stg.entries) ? stg.entries : [];
  const stgTotal = stg.totalBytes || 0;
  const stgHist = stg.history || { nodes: [], totals: {}, retentionDays: {} };
  const stgTotals = stgHist.totals || {};
  const stgDays = stgHist.retentionDays || {};
  const stgAudit = stg.audit || {};
  const storageBars = stgEntries.map((e) => {
    const pct = stgTotal > 0 ? Math.max(1, (e.bytes / stgTotal) * 100) : 0;
    return `<div class="kv-row">
      <span class="kv-key mono" data-s="font-size:11.5px">${esc(e.name)}</span>
      <span class="kv-val" data-s="display:flex;align-items:center;gap:8px;justify-content:flex-end">
        <span class="nb-track" data-s="width:90px"><span class="nb-fill" data-s="width:${pct.toFixed(1)}%;background:var(--accent)"></span></span>
        <span class="mono" data-s="font-size:11.5px">${bytes(e.bytes)} · ${e.files} 个文件</span>
      </span>
    </div>`;
  }).join('') || '<div class="empty">数据目录为空或不可读</div>';
  const histNodeRows = (stgHist.nodes || []).map((n) => `<tr>
      <td class="strong">${esc(n.name)}</td>
      <td class="num mono">${(n.points && n.points['1m']) || 0}</td>
      <td class="num mono">${(n.points && n.points['5m']) || 0}</td>
      <td class="num mono">${(n.points && n.points['1h']) || 0}</td>
    </tr>`).join('') || `<tr><td colspan="4"><div class="empty">暂无历史数据</div></td></tr>`;

  // 页签状态：URL ?tab= 优先（可分享/刷新定位），其次记住上次所在页签，默认「实例状态」。
  const SETTINGS_TABS = ['health', 'nodes', 'monitor', 'account', 'appearance', 'storage'];
  let tabId = new URLSearchParams(location.hash.split('?')[1] || '').get('tab') || '';
  if (!SETTINGS_TABS.includes(tabId)) {
    try { tabId = localStorage.getItem('rollcall.settings.tab') || ''; } catch (_) { /* 隐私模式忽略 */ }
  }
  if (!SETTINGS_TABS.includes(tabId)) tabId = 'health';

  $('#view').innerHTML = settingsTemplate({ nodes, services, cfg, chans, defs, themeCfg, themePacks, queue, health, upgrades, storage, repSec, t, w, hourOpts, quietStart, quietEnd, qJobs, qStats, qBadge, account, accountName, accountEmail, accountInitial, serverVersion, panelBase, totpOn, passkeys, tokenRows, packOpts, badPacks, themeDirHint, ab, abLatest, remoteBk, upgradeCards, stg, stgTotal, stgTotals, stgDays, stgAudit, storageBars, histNodeRows, tabId });

  // 实例健康轮询：每次进入设置页重置定时器，避免离开后堆积多个 interval。
  if (healthTimer) clearInterval(healthTimer);
  healthTimer = setInterval(refreshHealthCard, 5000);

  // 从升级清单创建流程跳转过来：切到「节点管理」页签，滚到升级批次并短暂高亮。
  if (state.scrollToAgentUpgrades) {
    state.scrollToAgentUpgrades = false;
    activateSettingsTab('nodes');
    const sec = document.getElementById('agentUpgradesSection');
    if (sec) {
      sec.scrollIntoView({ behavior: 'smooth', block: 'start' });
      sec.style.transition = 'background-color 1.6s';
      sec.style.backgroundColor = 'var(--accent-soft)';
      setTimeout(() => { sec.style.backgroundColor = ''; }, 1800);
    }
  }

  // 分类页签：切页签只显隐板块，不重新请求（数据在进入设置页时已一次取全）。
  const settingsTabs = $$('#settingsTabs .settings-tab');
  settingsTabs.forEach((b, i) => {
    b.onclick = () => activateSettingsTab(b.dataset.tab);
    // 方向键在页签间移动（WAI-ARIA tabs 惯例）：左/右循环，Home/End 首尾
    b.onkeydown = (e) => {
      if (e.key !== 'ArrowRight' && e.key !== 'ArrowLeft' && e.key !== 'Home' && e.key !== 'End') return;
      e.preventDefault();
      let next = i;
      if (e.key === 'ArrowRight') next = (i + 1) % settingsTabs.length;
      else if (e.key === 'ArrowLeft') next = (i - 1 + settingsTabs.length) % settingsTabs.length;
      else if (e.key === 'Home') next = 0;
      else next = settingsTabs.length - 1;
      settingsTabs[next].focus();
      activateSettingsTab(settingsTabs[next].dataset.tab);
    };
  });
  positionSettingsTabs();

  bindSettingsEvents({ nodes, services, cfg, defs, tokens, upgrades, repSec, t, m, quietStart, quietEnd });
}

function settingsTemplate({ nodes, services, cfg, chans, defs, themeCfg, themePacks, queue, health, upgrades, storage, repSec, t, w, hourOpts, quietStart, quietEnd, qJobs, qStats, qBadge, account, accountName, accountEmail, accountInitial, serverVersion, panelBase, totpOn, passkeys, tokenRows, packOpts, badPacks, themeDirHint, ab, abLatest, remoteBk, upgradeCards, stg, stgTotal, stgTotals, stgDays, stgAudit, storageBars, histNodeRows, tabId }) {
  const rb = remoteBk || { config: {}, status: {}, autoBackup: false };
  const rbCfg = rb.config || {};
  const rbStatus = rb.status || {};
  const rbOn = !!rbCfg.enabled && !!rbCfg.kind;
  const rbAuto = !!rb.autoBackup;
  const rbKindNow = rbCfg.kind || '';
  return `
    <nav class="settings-tabs" id="settingsTabs" role="tablist" aria-label="设置分类">
      <button type="button" role="tab" id="stab-health" aria-controls="tp-health" aria-selected="${tabId === 'health'}" tabindex="${tabId === 'health' ? 0 : -1}" class="settings-tab${tabId === 'health' ? ' active' : ''}" data-tab="health">实例状态</button>
      <button type="button" role="tab" id="stab-nodes" aria-controls="tp-nodes" aria-selected="${tabId === 'nodes'}" tabindex="${tabId === 'nodes' ? 0 : -1}" class="settings-tab${tabId === 'nodes' ? ' active' : ''}" data-tab="nodes">节点管理</button>
      <button type="button" role="tab" id="stab-monitor" aria-controls="tp-monitor" aria-selected="${tabId === 'monitor'}" tabindex="${tabId === 'monitor' ? 0 : -1}" class="settings-tab${tabId === 'monitor' ? ' active' : ''}" data-tab="monitor">监控告警</button>
      <button type="button" role="tab" id="stab-account" aria-controls="tp-account" aria-selected="${tabId === 'account'}" tabindex="${tabId === 'account' ? 0 : -1}" class="settings-tab${tabId === 'account' ? ' active' : ''}" data-tab="account">账号安全</button>
      <button type="button" role="tab" id="stab-appearance" aria-controls="tp-appearance" aria-selected="${tabId === 'appearance'}" tabindex="${tabId === 'appearance' ? 0 : -1}" class="settings-tab${tabId === 'appearance' ? ' active' : ''}" data-tab="appearance">外观主题</button>
      <button type="button" role="tab" id="stab-storage" aria-controls="tp-storage" aria-selected="${tabId === 'storage'}" tabindex="${tabId === 'storage' ? 0 : -1}" class="settings-tab${tabId === 'storage' ? ' active' : ''}" data-tab="storage">存储备份</button>
    </nav>
    <div class="tab-page${tabId === 'health' ? ' active' : ''}" data-tp="health" id="tp-health" role="tabpanel" aria-labelledby="stab-health">
    <section class="section">
      <div class="section-head">
        <h2 class="section-title">实例健康</h2>
        <span class="section-meta">运行状态与快照成本 · 每 5 秒刷新</span>
      </div>
      <div class="panel panel-pad" id="healthBody">${healthBody(health)}</div>
      <div id="ucSlot"></div>
    </section>
    ${capMatrixHTML()}
    </div>

    <div class="tab-page${tabId === 'nodes' ? ' active' : ''}" data-tp="nodes" id="tp-nodes" role="tabpanel" aria-labelledby="stab-nodes">
    <section class="section">
      <div class="section-head">
        <h2 class="section-title">节点管理</h2>
        <span class="section-meta">${nodes.length} 台${serverVersion ? ' · 控制端 ' + esc(serverVersion) : ''}</span>
      </div>
      <div class="table-wrap" data-s="margin-bottom:12px"><table class="settings-nodes-table" data-page-size="10">
        <thead><tr><th>名称</th><th>服务商</th><th>位置</th><th>分组</th><th>到期</th><th title="节点上报的 Agent 版本">Agent</th><th class="num">操作</th></tr></thead>
        <tbody>${nodes.map((n) => `<tr>
          <td class="strong">${esc(n.name)}</td>
          <td>${esc(n.provider || '—')}</td>
          <td>${esc(n.region || '—')}</td>
          <td>${esc(n.group || '—')}</td>
          <td class="mono">${esc(n.expireAt || '—')}</td>
          <td>${n.agentVersion
            ? `<span class="mono">${esc(n.agentVersion)}</span>${n.agentOutdated ? ` <span class="badge warn" title="低于控制端 ${esc(serverVersion)}">可升级</span>` : ''}`
            : '<span data-s="color:var(--fg-3)">—</span>'}</td>
          <td class="num"><button class="btn tiny" data-agent-node="${esc(n.id)}">接入</button>
            <button class="btn tiny" data-edit-node="${esc(n.id)}">编辑</button>
            <button class="btn tiny danger" data-del-node="${esc(n.id)}">删除</button></td>
        </tr>`).join('') || `<tr><td colspan="7"><div class="empty">暂无节点</div></td></tr>`}</tbody>
      </table></div>
      <p class="field-hint" data-s="margin:0 0 12px">
        Agent 版本低于控制端时会标记「可升级」。在目标节点执行
        <code>curl -fsSL ${esc(panelBase)}/agent/install.sh | sudo sh -s -- ${installInsecureFlag(panelBase)}--upgrade</code>
        即可只替换二进制、保留现有配置（需服务端启用 <code>-agent-dir</code>）。
      </p>
      <details class="panel panel-pad">
        <summary class="sum">⚙ 面板对外地址（域名反代）</summary>
        <p class="field-hint" data-s="margin:8px 0">
          用域名反代到 <code>ip:端口</code> 时填这里：<b>告警通知里的链接</b>与
          <b>Agent 接入命令里的地址</b>都会用它。留空表示用当前浏览器访问的地址。
          只支持站点根路径（<code>https://monitor.example.com</code>），不支持
          <code>/rollcall/</code> 这类子路径部署。
        </p>
        <form id="panelLinkForm" class="form-grid">
          <label class="field">
            <span class="field-label">对外地址</span>
            <input type="text" name="link" value="${esc(state.panelLink || '')}"
              placeholder="https://monitor.example.com" autocomplete="off">
            <span class="field-hint">
              生效前提：反代要传 <code>X-Forwarded-Proto</code>，且服务端用
              <code>-trusted-proxies</code> 信任该代理地址；否则记不到真实客户端 IP，
              登录 Cookie 也不会带 Secure。
            </span>
          </label>
          <div class="form-actions"><button class="btn primary" type="submit">保存地址</button></div>
        </form>
        <p class="field-hint" id="panelLinkHint" data-s="margin:6px 0 0"></p>
        <p class="field-hint" data-s="margin:8px 0 0">
          服务器时区：<code>${esc(timezoneLabel())}</code>
          —— 日报/周报的发送时刻、免打扰窗口、流量周期的每月起始日都按它算。
          服务器（尤其容器）默认是 <code>UTC</code>：此时「每天 9 点」会在另一个时刻触发。
          用启动参数 <code>-timezone Asia/Shanghai</code> 或环境变量 <code>TZ</code> 指定。
        </p>
      </details>
      <details class="panel panel-pad">
        <summary class="sum">⇪ 批量导入（迁移用）</summary>
        <p class="field-hint" data-s="margin:8px 0">
          一行一台，逗号或制表符分隔：<code>名称,服务商,地区,国家,分组</code>（后四项可留空）。
          重名或格式不对的行会被跳过并逐行列出，不会打断整批。导入后每台都会生成一行接入命令。
        </p>
        <form id="nodeImportForm">
          <label class="field">
            <span class="field-label">节点列表</span>
            <textarea name="list" rows="5" placeholder="香港-01,腾讯云,香港,CN,prod
东京-02,棉花云,东京,JP,prod"></textarea>
          </label>
          <div class="form-actions"><button class="btn primary" type="submit">导入并生成接入命令</button></div>
        </form>
      </details>
      <details class="panel panel-pad">
        <summary class="sum">＋ 新增节点</summary>
        <form id="nodeForm" class="form-grid">
          ${field('名称', 'name', '', { required: true, placeholder: '例如 prod-01', hint: '会显示在公开状态页，勿填主机名/IP' })}
          ${field('服务商', 'provider', '', { placeholder: '棉花云 / 腾讯云 …' })}
          ${field('位置', 'region', '', { placeholder: '美国 / 香港 …' })}
          ${field('国家代码', 'country', '', { placeholder: 'US / JP / DE', hint: '两位 ISO 代码，用于公开页分布图' })}
          ${field('分组', 'group', '', { placeholder: 'prod / test' })}
          ${field('到期日', 'expireAt', '', { placeholder: '2027-06-01' })}
          ${field('年付价', 'price', '', { type: 'number', placeholder: '11.00' })}
          ${selectField('币种', 'currency', 'USD', [{ v: 'USD', t: 'USD ($)' }, { v: 'CNY', t: 'CNY (¥)' }])}
          ${field('月度流量配额（GB）', 'trafficQuotaGb', '', { type: 'number', placeholder: '0 = 不限制' })}
          ${field('流量重置日', 'trafficResetDay', '1', { type: 'number', hint: '每月 1–28 日' })}
          ${selectField('流量计费口径', 'trafficMode', 'sum', TRAFFIC_MODES.map((x) => ({ v: x.v, t: x.t })))}
          ${field('备注', 'note', '', { placeholder: '可选' })}
          ${field('标签', 'tags', '', { placeholder: 'cn2, 高防', hint: '逗号分隔，最多 8 个' })}
          ${field('排序权重', 'weight', '', { type: 'number', placeholder: '0' })}
          ${checkbox('收藏（对比页优先展示）', 'favorite', false)}
          <div class="form-actions"><button class="btn primary" type="submit">创建并获取令牌</button></div>
        </form>
      </details>
    </section>

    <section class="section" id="agentUpgradesSection">
      <div class="section-head">
        <h2 class="section-title">Agent 升级批次</h2>
        ${sectionActions('只记录清单与基线版本，不远程执行升级', '<button class="btn sm primary" id="upBatchAdd">＋ 新建升级清单</button>')}
      </div>
      <p class="section-note">节点升级完成后会随下一次上报写入新版本，这里按「当前版本 ≠ 创建时版本」自动标记完成。控制端当前版本 ${esc(upgrades.serverVersion || serverVersion || '—')}。</p>
      <div id="upgradeList">${upgradeCards}</div>
    </section>
    </div>

    <div class="tab-page${tabId === 'monitor' ? ' active' : ''}" data-tp="monitor" id="tp-monitor" role="tabpanel" aria-labelledby="stab-monitor">
    <section class="section">
      <div class="section-head">
        <h2 class="section-title">服务探测</h2>
        ${sectionActions(`${services.length} 个目标 · 与「服务」页共用同一份配置`, '<button class="btn sm primary" id="settingsSvcAdd">＋ 新增探测</button>')}
      </div>
      <div class="table-wrap"><table class="settings-services-table" data-page-size="10">
        <thead><tr><th>状态</th><th>名称</th><th>类型</th><th>目标</th><th class="num">间隔</th><th class="num">操作</th></tr></thead>
        <tbody>${services.map((s) => {
          const on = s.enabled !== false;
          return `<tr>
          <td><span class="dot ${on ? 'ok' : 'off'}"></span>${on ? '' : ' <span class="badge mute">已停用</span>'}</td>
          <td class="strong">${esc(s.name)}</td>
          <td><span class="badge mute">${esc(s.type.toUpperCase())}</span></td>
          <td class="mono target-cell" title="${esc(s.target)}">${esc(s.target)}</td>
          <td class="num mono">${s.interval}s</td>
          <td class="num"><div class="row-actions">
            <button class="btn tiny" data-svc-setting-test="${esc(s.id)}">检测</button>
            <button class="btn tiny" data-svc-setting-edit="${esc(s.id)}">编辑</button>
            <button class="btn tiny" data-svc-setting-toggle="${esc(s.id)}">${on ? '停用' : '启用'}</button>
            <button class="btn tiny danger" data-del-svc="${esc(s.id)}">删除</button>
          </div></td>
        </tr>`;
        }).join('') || `<tr><td colspan="6"><div class="empty">暂无探测目标</div></td></tr>`}</tbody>
      </table></div>
    </section>

    <section class="section">
      <div class="section-head">
        <h2 class="section-title">告警通知</h2>
        <span class="section-meta">${chans.length ? '已启用：' + chans.join(' / ') : '尚未配置通道'}</span>
      </div>

      <div class="panel panel-pad" data-s="margin-bottom:12px">
        <div class="sub-title" data-s="margin-bottom:10px">基础</div>
        <div class="form-grid">
          ${checkbox('启用通知', 'nEnabled', !!cfg.enabled)}
          ${selectField('最低严重度', 'nMinSeverity', cfg.minSeverity || 'warn',
            [{ v: 'info', t: '信息及以上' }, { v: 'warn', t: '警告及以上' }, { v: 'critical', t: '仅严重' }])}
          ${field('重复提醒间隔（秒）', 'nRepeat', cfg.repeatInterval || 0,
            { type: 'number', hint: '0 = 只通知一次，不重复' })}
          ${field('离线宽限下限（秒）', 'nOfflineGrace', cfg.offlineGraceSec || 0,
            { type: 'number', hint: '0 = 不干预；「节点失联」规则至少持续这么久才告警（规则设得更长以规则为准）' })}
          ${field('未确认升级阈值（分钟）', 'nEscalate', cfg.escalateMins || 0,
            { type: 'number', hint: '0 = 关闭；告警持续超过该分钟数仍未在面板确认时，追加一次升级提醒' })}
        </div>
        <div class="sub-title" data-s="margin:16px 0 10px">降噪、摘要与到期提醒</div>
        <div class="form-grid">
          ${selectField('免打扰开始', 'quietStart', String(quietStart),
            [{ v: '-1', t: '关闭免打扰' }].concat(hourOpts))}
          ${selectField('免打扰结束', 'quietEnd', String(quietEnd), hourOpts)}
          ${field('摘要聚合窗口（分钟）', 'digestMins', cfg.digestMins || 0,
            { type: 'number', hint: '0 = 逐条发送；5–1440 内的告警合并为一条摘要' })}
          ${field('到期提醒提前天数', 'expiryDays', cfg.expiryDays == null ? 7 : cfg.expiryDays,
            { type: 'number', hint: '-1 关闭；0 表示仅到期当天提醒' })}
        </div>
        <label class="field" data-s="margin-top:10px">
          <span class="field-label">未确认升级渠道（可多选，留空 = 沿用规则自己的渠道）</span>
          <select name="nEscalateChannels" multiple size="3">
            ${(cfg.channels || []).map((c) => `<option value="${esc(c.id)}"${(cfg.escalateChannels || []).includes(c.id) ? ' selected' : ''}>${esc(c.name || c.type)}（${esc(c.type)}${c.enabled ? '' : '，已停用'}）</option>`).join('')}
          </select>
          <span class="field-hint">仅在「未确认升级阈值」大于 0 时生效；留空表示升级提醒仍发到触发规则的通知渠道。已确认的告警不会再提醒或升级。</span>
        </label>
        <p class="field-hint" data-s="margin:6px 0 0">
          免打扰期间严重告警与恢复通知仍会发送；普通告警延后到窗口结束。窗口跨午夜时（例如 22 → 7）自动按次日计算。
        </p>
        <div class="sub-title" data-s="margin:16px 0 10px">消息模板</div>
        <div class="form-grid">
          <label class="field">
            <span class="field-label">标题模板</span>
            <input name="titleFormat" value="${esc(cfg.titleFormat || '')}" maxlength="500" placeholder="留空使用默认标题">
            <span class="field-hint">可用变量：{status} {node} {title} {rule} {value} {severity} {time}</span>
          </label>
          <label class="field">
            <span class="field-label">正文模板</span>
            <input name="bodyFormat" value="${esc(cfg.bodyFormat || '')}" maxlength="2000" placeholder="留空使用默认正文">
            <span class="field-hint">可用变量：{status} {node} {title} {rule} {value} {detail} {time} {link}</span>
          </label>
        </div>
        <div class="sub-title" data-s="margin:16px 0 10px">运行报告</div>
        <div class="form-grid">
          ${checkbox('每日运行报告', 'reportDaily', !!cfg.reportDaily)}
          ${checkbox('每周运行报告（周一）', 'reportWeekly', !!cfg.reportWeekly)}
          ${checkbox('每月运行报告（1 日）', 'reportMonthly', !!cfg.reportMonthly)}
          ${selectField('报告发送时间', 'reportHour', String(cfg.reportHour == null ? 9 : cfg.reportHour), hourOpts)}
        </div>
        <p class="field-hint" data-s="margin:6px 0 0">报告经由通知通道发送，包含节点状态、均值、活跃告警、流量、成本与 30 天内到期资产。</p>
      </div>

      <div id="chList"></div>

      <div class="panel panel-pad">
        <div class="ch-add">
          <select id="chType">
            ${defs.map((d) => `<option value="${esc(d.type)}">${esc(d.label)}</option>`).join('')}
          </select>
          <button class="btn" id="addCh" type="button">＋ 添加通道</button>
          <span data-s="flex:1"></span>
          <button class="btn" id="testAll" type="button">测试全部</button>
          <button class="btn primary" id="saveNotify" type="button">保存通知配置</button>
        </div>
        <p class="field-hint" id="chDesc" data-s="margin:8px 0 0">${esc((defs[0] || {}).desc || '')}</p>
      </div>
    </section>

    <section class="section">
      <div class="section-head">
        <h2 class="section-title">通知队列</h2>
        ${sectionActions(`待投递 ${qStats.pending || 0} · 失败 ${qStats.failed || 0} · 已送达 ${qStats.sent || 0} · 重试 ${qStats.retries || 0} · 拒收 ${qStats.rejected || 0}`, '<button class="btn sm" id="qJobsAllBtn">全部记录</button>')}
      </div>
      <div class="table-wrap"><table class="queue-table" data-page-size="10">
        <thead><tr><th>状态</th><th>通知</th><th>规则 / 节点</th><th class="num" title="已投递尝试次数">尝试</th><th>创建时间</th><th>最近错误</th><th class="num">操作</th></tr></thead>
        <tbody>${qJobs.map((j) => {
          const [cls, label] = qBadge[j.status] || ['mute', j.status];
          const canRetry = j.status === 'failed' || j.status === 'suppressed';
          return `<tr>
            <td><span class="badge ${cls}">${label}</span></td>
            <td class="strong" data-s="max-width:220px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap" title="${esc(j.title)}">${esc(j.title)}</td>
            <td data-s="font-size:11.5px">${esc(j.ruleName || j.ruleId || '—')}<div class="field-hint">${esc(j.nodeName || j.nodeId || '—')}${j.resolved ? ' · 恢复通知' : ''}</div></td>
            <td class="num mono">${j.attempts || 0}</td>
            <td class="mono" data-s="font-size:11.5px">${clock(j.createdAt)}</td>
            <td data-s="max-width:240px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap" title="${esc(j.lastError || '')}">${esc(j.lastError || '—')}</td>
            <td class="num">${canRetry ? `<button class="btn tiny" data-retry-job="${esc(j.id)}">重试</button>` : '<span class="state-text">—</span>'}</td>
          </tr>`;
        }).join('') || `<tr><td colspan="7"><div class="empty">队列为空</div></td></tr>`}</tbody>
      </table></div>
      <p class="field-hint" data-s="margin:8px 0 0">
        失败或被静默拦截的任务可在修复通道后手动重试，重试会重置尝试次数；此处仅显示最近 100 条，
        更早的记录用「全部记录」分页查看，累计计数见 /metrics。
      </p>
    </section>

    <section class="section" id="heartbeatSection">
      <div class="section-head">
        <h2 class="section-title">心跳监控（被动监测）</h2>
        ${sectionActions('外部脚本 / 定时任务 / 设备定期调用公开 URL；超时未上报触发「心跳超时未上报」规则', '<button class="btn sm primary" id="hbAddBtn" type="button">＋ 新增心跳项</button>')}
      </div>
      <div id="hbPanel"></div>
    </section>

    <section class="section" id="vantageSection">
      <div class="section-head">
        <h2 class="section-title">多视角探测节点</h2>
        ${sectionActions('独立 worker 从其他网络位置探测同一批服务；只拉取目标并上报结果，不复用 Agent 通道', '<button class="btn sm primary" id="vgAddBtn" type="button">＋ 新增探测节点</button>')}
      </div>
      <div id="vgPanel"></div>
    </section>
    </div>

    <div class="tab-page${tabId === 'account' ? ' active' : ''}" data-tp="account" id="tp-account" role="tabpanel" aria-labelledby="stab-account">
    <section class="section">
      <div class="section-head">
        <h2 class="section-title">管理员账号</h2>
        <span class="section-meta">密码仅以 PBKDF2 哈希保存在服务端</span>
      </div>
      <div class="panel panel-pad account-panel">
        <span class="account-avatar" aria-hidden="true">${esc(accountInitial)}</span>
        <div class="account-info">
          <div class="account-name">${esc(accountName)}</div>
          <div class="field-hint">${esc(accountEmail)} · 会话有效期 7 天</div>
        </div>
        <div class="account-actions">
          <button class="btn" id="editAccountBtn" type="button">编辑账号</button>
          <button class="btn" id="changePasswordBtn" type="button">修改密码</button>
          <a class="btn" href="/status" target="_blank" rel="noopener">公开状态页 ↗</a>
          <button class="btn danger" id="logoutBtn" type="button">退出登录</button>
        </div>
      </div>
      <p class="field-hint section-hint">
        账号资料与密码可在此直接修改，保存时需验证当前密码；修改后当前浏览器自动续签，其他设备需重新登录。
        忘记密码时需在服务器上停止服务，执行 <code>rollcall-server -reset-admin-password</code> 重置一次后再启动（见 README「重置管理员密码」）。
      </p>
    </section>

    <section class="section">
      <div class="section-head">
        <h2 class="section-title">安全与自动化</h2>
        <span class="section-meta">两步验证与范围化 API 令牌</span>
      </div>
      <div class="panel panel-pad inline-panel">
        <span class="badge ${totpOn ? 'ok' : 'mute'}">${totpOn ? '两步验证已启用' : '两步验证未启用'}</span>
        <span class="section-meta">登录时在密码之外额外校验身份验证器动态码（TOTP，30 秒轮换）。</span>
        <button class="btn ${totpOn ? 'danger' : 'primary'}" id="totpBtn" type="button">${totpOn ? '停用两步验证' : '启用两步验证'}</button>
      </div>
      <div class="panel panel-pad" id="passkeyPanel">
        <div data-s="display:flex;align-items:center;gap:10px;flex-wrap:wrap">
          <span class="badge ${passkeys.length ? 'ok' : 'mute'}">${passkeys.length ? `已注册 ${passkeys.length} 把 Passkey` : '未注册 Passkey'}</span>
          <span class="section-meta">Passkey（设备指纹/PIN）可替代密码登录——注册后登录层会出现「使用 Passkey 登录」。凭据只保存在本机账号文件，随加密备份一起走。</span>
          <button class="btn primary" id="passkeyAddBtn" type="button">添加 Passkey</button>
        </div>
        ${passkeys.length ? `<div data-s="margin-top:10px">${passkeys.map((p, i) => `
          <div data-s="display:flex;align-items:center;gap:10px;padding:6px 0;border-top:1px solid var(--line)">
            <span class="strong">${esc(p.name || 'Passkey')}</span>
            <span class="section-meta">添加于 ${p.createdAt ? new Date(p.createdAt * 1000).toLocaleDateString('zh-CN') : '—'}${p.lastUsedAt ? ' · 上次使用 ' + new Date(p.lastUsedAt * 1000).toLocaleString('zh-CN') : ' · 未使用过'}</span>
            <span data-s="flex:1"></span>
            <button class="btn tiny danger" data-passkey-revoke="${esc(p.id)}" data-passkey-name="${esc(p.name)}" type="button">吊销</button>
          </div>`).join('')}</div>` : ''}
      </div>
      <div class="panel panel-pad inline-panel">
        <span class="badge ${repSec && repSec.requireSignature ? 'ok' : 'mute'}">${repSec && repSec.requireSignature ? '已要求签名上报' : '未强制签名上报'}</span>
        <span class="section-meta">
          上报带时间戳与 HMAC-SHA256 签名，服务端只接受 ±${repSec ? repSec.windowSeconds : 90} 秒内的请求，重复 nonce 直接拒绝。
          关闭时未签名的旧 Agent 仍可上报${repSec && repSec.signedCount ? `（当前 ${repSec.signedCount} 台已签名` : ''}${repSec && (repSec.unsignedNodes || []).length ? `，未签名：${esc((repSec.unsignedNodes || []).join('、'))}）` : repSec && repSec.signedCount ? '）' : ''}。
        </span>
        <button class="btn ${repSec && repSec.requireSignature ? 'danger' : 'primary'}" id="repSigBtn" type="button">${repSec && repSec.requireSignature ? '取消强制' : '要求签名上报'}</button>
      </div>
      <div class="panel panel-pad">
        <div class="toolbar token-form">
          <input id="tokenName" type="text" maxlength="64" placeholder="令牌名称，例如 CI 只读" class="w-name">
          <select id="tokenScope">
            <option value="read">只读（read）</option>
            <option value="admin">管理（admin）</option>
          </select>
          <input id="tokenPaths" type="text" maxlength="400" placeholder="路径限定（可选，逗号分隔）" class="w-paths">
          <select id="tokenTTL">
            <option value="30">30 分钟</option>
            <option value="120">2 小时</option>
            <option value="1440">24 小时</option>
            <option value="10080">7 天</option>
            <option value="43200" selected>30 天</option>
            <option value="0">永不过期</option>
          </select>
          <button class="btn primary" id="createTokenBtn" type="button">创建令牌</button>
        </div>
        <p class="field-hint section-hint">
          使用 <code>Authorization: Bearer rct_…</code> 调用 API；令牌只保存 SHA-256 摘要，明文仅在创建时显示一次。
          管理范围可执行写操作，请仅授予可信自动化。路径限定可把令牌收窄到
          <code>/api/overview</code>、<code>/api/nodes/n1</code> 等前缀（留空=全部）。
        </p>
        <div class="table-wrap"><table class="queue-table" data-page-size="10">
          <thead><tr><th>名称</th><th>前缀</th><th>范围</th><th>路径限定</th><th>创建时间</th><th>过期时间</th><th>最近使用</th><th class="num">操作</th></tr></thead>
          <tbody>${tokenRows}</tbody>
        </table></div>
      </div>
    </section>
    </div>

    <div class="tab-page${tabId === 'appearance' ? ' active' : ''}" data-tp="appearance" id="tp-appearance" role="tabpanel" aria-labelledby="stab-appearance">
    <section class="section">
      <div class="section-head">
        <h2 class="section-title">外观主题</h2>
        <span class="section-meta">仅固定字段，不下发 CSS 文本</span>
      </div>
      <div class="panel panel-pad">
        <form id="themeForm" class="form-grid">
          ${selectField('默认模式', 'mode', themeCfg.mode || 'auto',
            [{ v: 'auto', t: '跟随系统' }, { v: 'light', t: '浅色' }, { v: 'dark', t: '深色' }])}
          <label class="field">
            <span class="field-label">浅色强调色</span>
            <input type="color" name="accent" value="${esc(themeCfg.accent || THEME_DEFAULT_ACCENT)}">
          </label>
          <label class="field">
            <span class="field-label">深色强调色</span>
            <input type="color" name="accentDark" value="${esc(themeCfg.accentDark || THEME_DEFAULT_ACCENT_DARK)}">
          </label>
          <label class="field">
            <span class="field-label">圆角（px）</span>
            <input type="number" name="radius" min="0" max="24" value="${themeCfg.radius == null ? 10 : esc(themeCfg.radius)}">
          </label>
          ${checkbox('紧凑布局', 'themeCompact', !!themeCfg.compact)}
          <div class="form-actions">
            <button class="btn" type="button" id="themePreview">预览</button>
            <button class="btn" type="button" id="themeReset">恢复默认</button>
            <button class="btn primary" type="submit">保存外观</button>
          </div>
        </form>
        <p class="field-hint section-hint">
          强调色、圆角与紧凑密度对仪表盘和公开状态页生效；默认模式只是访客的初始值，右上角手动切换过则优先本机选择。
        </p>
      </div>
      <div class="panel panel-pad" data-s="margin-top:10px">
        <form id="themePackForm" class="form-grid">
          ${selectField('公开状态页主题包', 'statusTheme', themePacks.active || '', packOpts)}
          <div class="form-actions">
            <button class="btn" type="button" id="themePackRefresh">重新扫描</button>
            <button class="btn primary" type="submit">应用主题包</button>
          </div>
        </form>
        <p class="field-hint section-hint">
          主题包放在 <code>${esc(themeDirHint)}</code>：每个目录一个 <code>theme.json</code>，
          可含 <code>status.css</code> 与 <code>status.js</code>（至少一个），仅作用于公开状态页。
          <strong>主题脚本与站点同源运行，安装主题等同授予管理员权限，只使用可信来源。</strong>
        </p>
        ${themePacks.warning ? `<p class="field-hint" data-s="color:var(--warn)">${esc(themePacks.warning)}</p>` : ''}
        ${badPacks.length ? `<p class="field-hint" data-s="color:var(--warn)">未通过校验：${badPacks.map((p) => esc(p.name) + '（' + esc(p.error) + '）').join('；')}</p>` : ''}
      </div>
    </section>

    </div>

    <div class="tab-page${tabId === 'storage' ? ' active' : ''}" data-tp="storage" id="tp-storage" role="tabpanel" aria-labelledby="stab-storage">
    <section class="section">
      <div class="section-head">
        <h2 class="section-title">加密备份与恢复</h2>
        <span class="section-meta">AES-256-GCM · 仅配置文件，不含监控历史</span>
      </div>
      <div class="panel panel-pad">
        <div class="grid-2">
          <div>
            <div class="sub-title">导出备份</div>
            <div class="form-grid">
              ${field('备份密码', 'backupPwd', '', { type: 'password', hint: '至少 8 个字符；恢复时需要同一密码' })}
            </div>
            <div class="form-actions start">
              <button class="btn primary" id="backupBtn" type="button">下载加密备份</button>
            </div>
          </div>
          <div>
            <div class="sub-title">导入备份</div>
            <div class="form-grid">
              ${field('备份密码', 'restorePwd', '', { type: 'password' })}
              <label class="field">
                <span class="field-label">备份文件（.rcbk）</span>
                <input type="file" id="restoreFile" accept=".rcbk,text/plain">
              </label>
              ${checkbox('我确认导入会覆盖备份中包含的配置项', 'restoreConfirm', false)}
            </div>
            <div class="form-actions start">
              <button class="btn danger" id="restoreBtn" type="button">导入并覆盖配置</button>
            </div>
          </div>
        </div>
        <p class="field-hint section-hint">
          备份包含节点、探测、规则、静默、续费、设置（含节点令牌）与聚合监控历史（v1.42.0 起，365 天可用率/负载曲线）。
          导入会整体覆盖以上内容；告警记录与通知队列不在备份内。导入后通知配置与节点令牌立即生效，请妥善保管备份文件与密码。
        </p>
      </div>
      <div class="panel panel-pad" data-s="margin-top:10px">
        <div class="section-head" data-s="margin-bottom:10px">
          <div class="sub-title">自动备份</div>
          <span class="badge ${ab.enabled ? 'ok' : 'mute'}">${ab.enabled ? '已启用' : '未启用'}</span>
          ${sectionActions(ab.enabled ? `每 ${dur(ab.intervalSeconds || 86400)} · 保留 ${ab.keep || 0} 份` : '',
            ab.enabled ? '<button class="btn tiny primary" id="autoBackupRun" type="button">立即备份</button>' : '')}
        </div>
        ${ab.enabled ? `
          <div class="grid-2" data-s="gap:18px">
            <div>
              <div class="kv-row"><span class="kv-key">最近运行</span><span class="kv-val">${ab.lastAt ? clock(ab.lastAt) : '尚未运行'}</span></div>
              <div class="kv-row"><span class="kv-key">下次运行</span><span class="kv-val">${ab.nextAt ? clock(ab.nextAt) : '—'}</span></div>
              <div class="kv-row"><span class="kv-key">累计运行</span><span class="kv-val">${ab.runs || 0} 次 · 失败 ${ab.failures || 0} 次</span></div>
              <div class="kv-row"><span class="kv-key">最近文件</span><span class="kv-val mono" data-s="font-size:11.5px">${esc(ab.lastFile || '—')}</span></div>
            </div>
            <div>
              <div class="kv-row"><span class="kv-key">备份目录</span><span class="kv-val mono" data-s="font-size:11.5px">${esc(ab.dir || '—')}</span></div>
              <div class="kv-row"><span class="kv-key">已有备份</span><span class="kv-val">${(ab.files || []).length} 份 · ${bytes(ab.totalBytes || 0)}</span></div>
              <div class="kv-row"><span class="kv-key">最近校验</span><span class="kv-val mono" data-s="font-size:11.5px">${esc(ab.lastChecksum || '—')}${ab.lastSize ? ' · ' + bytes(ab.lastSize) : ''}</span></div>
              <div class="kv-row"><span class="kv-key">最新文件</span><span class="kv-val">${abLatest ? clock(abLatest.modTime) : '—'}</span></div>
            </div>
          </div>
          ${ab.lastError ? `<p class="field-hint" data-s="color:var(--crit)">最近一次失败：${esc(ab.lastError)}</p>` : ''}
          <p class="field-hint section-hint">
            自动备份使用服务端配置的备份密码加密，写入前会解密回读比对，确认文件可用后才计为成功；失败会进入通知队列。
            调整间隔与保留份数请修改服务端启动参数 <code class="code-inline">-backup-interval</code> / <code class="code-inline">-backup-keep</code>。
          </p>` : `
          <p class="field-hint section-hint">${esc(ab.reason || '未启用：启动时需提供备份密码（-backup-password-file 或 ROLLCALL_BACKUP_PASSWORD）。')}</p>`}
      </div>
      <div class="panel panel-pad" data-s="margin-top:10px" id="remoteBackupPanel">
        <div class="section-head" data-s="margin-bottom:10px">
          <div class="sub-title">异地备份</div>
          <span class="badge ${rbOn && rbStatus.enabled ? 'ok' : 'mute'}">${rbOn && rbStatus.enabled ? '已启用 · ' + (rbCfg.kind === 's3' ? 'S3 兼容' : 'WebDAV') : '未启用'}</span>
          ${sectionActions(rbOn && rbStatus.enabled ? `远端保留 ${rbCfg.keep || 14} 份` : '',
            rbOn && rbStatus.enabled ? '<button class="btn tiny primary" id="rbRunBtn" type="button">立即上传</button> <button class="btn tiny" id="rbListBtn" type="button">远端恢复</button>' : '')}
        </div>
        ${!rbAuto ? '<p class="field-hint" data-s="color:var(--warn)">自动备份未启用：需要先在服务端配置备份密码（-backup-password-file 或 ROLLCALL_BACKUP_PASSWORD），启用后才能保存并上传到远端。</p>' : ''}
        ${rbOn && rbStatus.enabled ? `
          <div class="grid-2" data-s="gap:18px;margin-bottom:10px">
            <div>
              <div class="kv-row"><span class="kv-key">最近上传</span><span class="kv-val">${rbStatus.lastAt ? clock(rbStatus.lastAt) : '尚未上传'}</span></div>
              <div class="kv-row"><span class="kv-key">最近文件</span><span class="kv-val mono" data-s="font-size:11.5px">${esc(rbStatus.lastFile || '—')}</span></div>
            </div>
            <div>
              <div class="kv-row"><span class="kv-key">累计上传</span><span class="kv-val">${rbStatus.uploaded || 0} 次 · 失败 ${rbStatus.failures || 0} 次</span></div>
              <div class="kv-row"><span class="kv-key">最近错误</span><span class="kv-val">${rbStatus.lastError ? `<span data-s="color:var(--crit)">${esc(rbStatus.lastError)}</span>` : '<span class="text-faint">无</span>'}</span></div>
            </div>
          </div>` : ''}
        <form id="rbForm" class="form-grid">
          ${selectField('类型', 'rbKind', rbKindNow, [{ v: '', t: '关闭' }, { v: 'webdav', t: 'WebDAV（Nextcloud / 坚果云 / Alist 等）' }, { v: 's3', t: 'S3 兼容（R2 / OSS / COS / MinIO / B2）' }])}
          ${field('远端保留份数', 'rbKeep', rbCfg.keep || 14, { type: 'number', hint: '1–365；超出后自动删除最旧的远端备份' })}
          <div class="field" id="rbDavFields">
            <label class="field"><span class="field-label">WebDAV 地址</span><input name="rbUrl" value="${esc(rbCfg.url || '')}" placeholder="https://dav.example.com/path/to/rollcall"></label>
            <label class="field"><span class="field-label">用户名</span><input name="rbUser" value="${esc(rbCfg.username || '')}" autocomplete="off"></label>
            <label class="field"><span class="field-label">密码 / 应用专用密码</span><input name="rbPass" type="password" value="${esc(rbCfg.password || '')}" autocomplete="new-password"></label>
          </div>
          <div class="field" id="rbS3Fields">
            <label class="field"><span class="field-label">Endpoint</span><input name="rbEndpoint" value="${esc(rbCfg.endpoint || '')}" placeholder="https://account.r2.cloudflarestorage.com"></label>
            <label class="field"><span class="field-label">Region</span><input name="rbRegion" value="${esc(rbCfg.region || '')}" placeholder="auto 或 us-east-1"></label>
            <label class="field"><span class="field-label">Bucket</span><input name="rbBucket" value="${esc(rbCfg.bucket || '')}" placeholder="rollcall-backups"></label>
            <label class="field"><span class="field-label">前缀（可选）</span><input name="rbPrefix" value="${esc(rbCfg.prefix || '')}" placeholder="rollcall"></label>
            <label class="field"><span class="field-label">Access Key</span><input name="rbAk" value="${esc(rbCfg.accessKey || '')}" autocomplete="off"></label>
            <label class="field"><span class="field-label">Secret Key</span><input name="rbSk" type="password" value="${esc(rbCfg.secretKey || '')}" autocomplete="new-password"></label>
            ${checkbox('路径风格（Path-Style，MinIO 常用）', 'rbPathStyle', !!rbCfg.pathStyle)}
          </div>
          <div class="form-actions">
            <button class="btn primary" type="submit"${rbAuto ? '' : ' disabled'}>保存异地备份配置</button>
            <button class="btn" type="button" id="rbTestBtn"${rbAuto ? '' : ' disabled'}>测试连接</button>
            <button class="btn" type="button" id="rbClearBtn">清空并关闭</button>
          </div>
        </form>
        <p class="field-hint section-hint">
          每次自动备份成功后上传加密的 .rcbk（仍受备份密码保护），远端只保留最近 N 份。目标默认拒绝回环/私网地址，自建内网 WebDAV/MinIO 需以 <code class="code-inline">-allow-private-offsite</code> 启动；凭据保存在服务端配置里，并随加密配置备份一起导出。密码/Secret Key 显示为掩码时表示保持不变。
        </p>
      </div>
    </section>

    <section class="section">
      <div class="section-head">
        <h2 class="section-title">存储与容量</h2>
        <span class="section-meta">数据目录 ${esc(stg.dataDir || '—')} · 合计 ${bytes(stgTotal)}</span>
      </div>
      <div class="panel panel-pad">
        <div class="grid-2" data-s="gap:18px">
          <div>
            <div class="sub-title" data-s="margin-bottom:8px">目录占用</div>
            ${storageBars}
          </div>
          <div>
            <div class="sub-title" data-s="margin-bottom:8px">历史与保留</div>
            <div class="kv-row"><span class="kv-key">1 分钟粒度</span><span class="kv-val">${stgTotals['1m'] || 0} 点 · 保留 ${stgDays['1m'] || 0} 天</span></div>
            <div class="kv-row"><span class="kv-key">5 分钟粒度</span><span class="kv-val">${stgTotals['5m'] || 0} 点 · 保留 ${stgDays['5m'] || 0} 天</span></div>
            <div class="kv-row"><span class="kv-key">1 小时粒度</span><span class="kv-val">${stgTotals['1h'] || 0} 点 · 保留 ${stgDays['1h'] || 0} 天</span></div>
            <div class="kv-row"><span class="kv-key">审计日志</span><span class="kv-val">${stgAudit.count || 0} 条 · ${bytes(stgAudit.bytes || 0)} · 保留 ${stgAudit.retentionDays || 0} 天</span></div>
            <div class="kv-row"><span class="kv-key">自动备份</span><span class="kv-val">${stg.backup && stg.backup.enabled ? `${stg.backup.files || 0} 份 · ${bytes(stg.backup.totalBytes || 0)}` : '未启用'}</span></div>
          </div>
        </div>
        <details data-s="margin-top:10px">
          <summary class="sum">按节点查看历史点数</summary>
          <div class="table-wrap" data-s="margin-top:8px"><table class="maint-table" data-page-size="10">
            <thead><tr><th>节点</th><th class="num">1 分钟</th><th class="num">5 分钟</th><th class="num">1 小时</th></tr></thead>
            <tbody>${histNodeRows}</tbody>
          </table></div>
        </details>
      </div>
    </section>

    <section class="section">
      <div class="section-head">
        <h2 class="section-title">数据导出</h2>
        <span class="section-meta">CSV 带 BOM，Excel 可直接打开；指标导出含 24 小时全量采样</span>
      </div>
      <div class="panel panel-pad">
        <div class="toolbar">
          <button class="btn" data-exp="assets">资产台账 CSV</button>
          <button class="btn" data-exp="alerts">告警历史 CSV</button>
          <select id="expNode">
            ${nodes.map((n) => `<option value="${esc(n.id)}">${esc(n.name)}</option>`).join('')}
          </select>
          <select id="expRange">
            <option value="1h">最近 1 小时</option>
            <option value="6h">最近 6 小时</option>
            <option value="24h" selected>最近 24 小时</option>
            <option value="7d">最近 7 天</option>
            <option value="30d">最近 30 天</option>
            <option value="365d">最近 365 天</option>
          </select>
          <button class="btn" data-exp="metrics">指标 CSV</button>
        </div>
        <div class="toolbar" data-s="margin-top:9px">
          <select id="expArchiveRange" aria-label="归档时间范围">
            <option value="24h" selected>归档：最近 24 小时（5 分钟粒度）</option>
            <option value="7d">归档：最近 7 天（1 小时粒度）</option>
            <option value="30d">归档：最近 30 天（1 小时粒度）</option>
            <option value="365d">归档：最近一年（1 小时粒度）</option>
          </select>
          <button class="btn" data-exp="history">全机群历史归档 CSV</button>
        </div>
        <p class="field-hint section-hint">
          Prometheus 抓取端点：<code class="code-inline">GET /metrics</code>
          （Basic Auth 密码填管理令牌，用户名任意）；接口延迟、5xx 与 SSE 连接数均已输出。
        </p>
      </div>
    </section>
    </div>`;
}

function bindSettingsEvents({ nodes, services, cfg, defs, tokens, upgrades, repSec, t, m, quietStart, quietEnd }) {
  // 心跳 / 多视角探测 / 版本更新提示（各自从接口加载并填充占位容器）。
  bindHeartbeatUI();
  bindVantageUI();
  loadUpdateHint();
  // 事件绑定
  $('#logoutBtn').onclick = doLogout;
  $('#editAccountBtn').onclick = showAccountDialog;
  $('#changePasswordBtn').onclick = showPasswordDialog;

  // 升级批次明细行的「接入命令」：与节点页同一弹窗（含该节点自己的令牌）。
  $$('[data-node-agent]', $('#view')).forEach((b) => {
    b.onclick = async (e) => {
      e.stopPropagation();
      try {
        const n = await adminApi('/api/admin/nodes/' + encodeURIComponent(b.dataset.nodeAgent));
        showAgentConfig(n);
      } catch (err) { toast('读取接入信息失败：' + err.message, 'err'); }
    };
  });

  /* ---- 两步验证 ---- */
  $('#totpBtn').onclick = () => {
    if (String((state.user || {}).totpEnabled) === 'true') showTOTPDisableDialog();
    else showTOTPSetupDialog();
  };

  /* ---- Passkey 管理（注册需浏览器 WebAuthn API + 当前密码确认） ---- */
  $('#passkeyAddBtn').onclick = () => showPasskeyRegisterDialog();
  $$('[data-passkey-revoke]').forEach((b) => {
    b.onclick = () => showPasskeyRevokeDialog(b.dataset.passkeyRevoke, b.dataset.passkeyName);
  });

  /* ---- 上报签名策略 ---- */
  const repSigBtn = $('#repSigBtn');
  if (repSigBtn) {
    repSigBtn.onclick = async () => {
      const on = !(repSec && repSec.requireSignature);
      const pending = (repSec && repSec.unsignedNodes) || [];
      // 开启会把没签名的节点踢下线（它们会一直 401），必须先说清楚。
      if (on && pending.length) {
        const ok = await modalConfirm('这些节点会立刻失联',
          `以下 ${pending.length} 台节点还没有签名上报，开启后会立刻被 401 拒绝、在面板上显示离线：${pending.join('、')}。建议先把它们升到 v1.16.0 再开启。`,
          { danger: true, okText: '仍然开启' });
        if (!ok) return;
      }
      setBusy(repSigBtn, true);
      try {
        await adminApi('/api/admin/report-security', {
          method: 'PUT', body: JSON.stringify({ requireSignature: on }),
        });
        toast(on ? '已要求签名上报' : '已取消强制签名');
        viewSettings();
      } catch (e) {
        toast('保存失败：' + e.message, 'err');
      } finally {
        setBusy(repSigBtn, false);
      }
    };
  }

  /* ---- API 令牌 ---- */
  $('#createTokenBtn').onclick = async () => {
    const name = $('#tokenName').value.trim();
    if (!name) { toast('请填写令牌名称', 'err'); return; }
    const btn = $('#createTokenBtn');
    setBusy(btn, true);
    try {
      const r = await adminApi('/api/admin/tokens', {
        method: 'POST',
        body: JSON.stringify({
          name,
          scopes: [$('#tokenScope').value],
          paths: $('#tokenPaths').value.split(',').map((s) => s.trim()).filter(Boolean),
          expiresMinutes: Number($('#tokenTTL').value) || 0,
        }),
      });
      showRawToken(r.token, r.meta);
      viewSettings();
    } catch (e) {
      toast('创建失败：' + e.message, 'err');
    } finally {
      setBusy(btn, false);
    }
  };
  $$('[data-del-token]').forEach((b) => {
    b.onclick = async () => {
      if (!(await modalConfirm('删除 API 令牌', '删除该 API 令牌？使用它的自动化会立即失去访问权限。',
        { danger: true, okText: '删除' }))) return;
      try {
        await adminApi('/api/admin/tokens/' + encodeURIComponent(b.dataset.delToken), { method: 'DELETE' });
        toast('令牌已删除');
        viewSettings();
      } catch (e) { toast('删除失败：' + e.message, 'err'); }
    };
  });

  /* ---- 加密备份 ---- */
  $('#backupBtn').onclick = async () => {
    const pwd = $('#view [name="backupPwd"]').value;
    if (pwd.length < 8) { toast('备份密码至少 8 个字符', 'err'); return; }
    const btn = $('#backupBtn');
    setBusy(btn, true);
    try {
      const r = await adminApi('/api/admin/backup', { method: 'POST', body: JSON.stringify({ password: pwd }) });
      // 保存 base64 文本而不是原始字节：导入端按文本读取后原样回传，
      // 文本格式也便于通过密码管理器/配置仓库传递。
      const blob = new Blob([r.data + '\n'], { type: 'text/plain' });
      const a = document.createElement('a');
      a.href = URL.createObjectURL(blob);
      a.download = r.filename || 'rollcall-backup.rcbk';
      document.body.appendChild(a);
      a.click();
      a.remove();
      setTimeout(() => URL.revokeObjectURL(a.href), 4000);
      toast('备份已生成（校验 ' + r.checksum + '）');
    } catch (e) {
      toast('导出失败：' + e.message, 'err');
    } finally {
      setBusy(btn, false);
    }
  };
  $('#restoreBtn').onclick = async () => {
    const pwd = $('#view [name="restorePwd"]').value;
    const file = $('#restoreFile').files[0];
    const confirmBox = $('#view [name="restoreConfirm"]');
    if (!file) { toast('请选择备份文件', 'err'); return; }
    if (!pwd) { toast('请输入备份密码', 'err'); return; }
    if (!confirmBox.checked) { toast('请先勾选确认覆盖配置', 'err'); return; }
    if (!(await modalConfirm('恢复配置备份',
      '导入会覆盖备份中的节点、探测、规则与设置（本机独有的设置项保留），且无法撤销。继续？',
      { danger: true, okText: '继续导入' }))) return;
    const btn = $('#restoreBtn');
    setBusy(btn, true);
    try {
      const data = (await file.text()).trim();
      const r = await adminApi('/api/admin/restore', {
        method: 'POST',
        body: JSON.stringify({ password: pwd, data, confirm: true }),
      });
      toast('导入完成：' + r.nodes + ' 节点 / ' + r.services + ' 服务 / ' + r.rules + ' 规则');
      viewSettings();
    } catch (e) {
      toast('导入失败：' + e.message, 'err');
    } finally {
      setBusy(btn, false);
    }
  };

  /* ---- 自动备份 ---- */
  const autoBkRun = $('#autoBackupRun');
  if (autoBkRun) {
    autoBkRun.onclick = async () => {
      setBusy(autoBkRun, true);
      try {
        const r = await adminApi('/api/admin/backup/auto/run', { method: 'POST' });
        const res = (r && r.result) || {};
        toast('自动备份完成：' + (res.file || '已写入') + (res.checksum ? '（' + res.checksum + '）' : ''));
        viewSettings();
      } catch (e) {
        toast('自动备份失败：' + e.message, 'err');
        setBusy(autoBkRun, false);
      }
    };
  }

  /* ---- 异地备份 ---- */
  const rbForm = $('#rbForm');
  if (rbForm) {
    const rbKindSel = rbForm.querySelector('[name=rbKind]');
    const rbSync = () => {
      const k = rbKindSel ? rbKindSel.value : '';
      const dav = $('#rbDavFields'), s3 = $('#rbS3Fields');
      if (dav) dav.style.display = k === 'webdav' ? 'contents' : 'none';
      if (s3) s3.style.display = k === 's3' ? 'contents' : 'none';
    };
    if (rbKindSel) rbKindSel.onchange = rbSync;
    rbSync();
    const rbVal = (n) => { const el = rbForm.querySelector('[name="' + n + '"]'); return el ? el.value : ''; };
    const rbChk = (n) => { const el = rbForm.querySelector('[name="' + n + '"]'); return !!(el && el.checked); };
    const readCfg = () => {
      const k = rbKindSel ? rbKindSel.value : '';
      return {
        enabled: !!k, kind: k,
        keep: Math.max(1, Math.min(365, Number(rbVal('rbKeep')) || 14)),
        url: k === 'webdav' ? rbVal('rbUrl').trim() : '',
        username: k === 'webdav' ? rbVal('rbUser').trim() : '',
        password: k === 'webdav' ? rbVal('rbPass') : '',
        endpoint: k === 's3' ? rbVal('rbEndpoint').trim() : '',
        region: k === 's3' ? rbVal('rbRegion').trim() : '',
        bucket: k === 's3' ? rbVal('rbBucket').trim() : '',
        prefix: k === 's3' ? rbVal('rbPrefix').trim() : '',
        accessKey: k === 's3' ? rbVal('rbAk').trim() : '',
        secretKey: k === 's3' ? rbVal('rbSk') : '',
        pathStyle: k === 's3' ? rbChk('rbPathStyle') : false,
      };
    };
    rbForm.onsubmit = async (e) => {
      e.preventDefault();
      const btn = rbForm.querySelector('button[type=submit]');
      if (btn) setBusy(btn, true);
      try {
        await adminApi('/api/admin/backup/remote', { method: 'PUT', body: JSON.stringify(readCfg()) });
        toast('异地备份配置已保存');
        viewSettings();
      } catch (err) {
        toast('保存失败：' + err.message, 'err');
        if (btn) setBusy(btn, false);
      }
    };
    const rbTestBtn = $('#rbTestBtn');
    if (rbTestBtn) rbTestBtn.onclick = async () => {
      const cfg = readCfg();
      if (!cfg.kind) { toast('请先选择异地备份类型（WebDAV 或 S3 兼容）', 'err'); return; }
      setBusy(rbTestBtn, true);
      try {
        await adminApi('/api/admin/backup/remote/test', { method: 'POST', body: JSON.stringify(cfg) });
        toast('连接测试通过：远端可写');
      } catch (err) {
        toast('连接测试失败：' + err.message, 'err');
      }
      setBusy(rbTestBtn, false);
    };
    const rbClearBtn = $('#rbClearBtn');
    if (rbClearBtn) rbClearBtn.onclick = async () => {
      if (!(await modalConfirm('关闭异地备份', '确认清空异地备份配置并停止上传？远端已有文件不会被删除。', { danger: true, okText: '清空并关闭' }))) return;
      try {
        await adminApi('/api/admin/backup/remote', { method: 'PUT', body: JSON.stringify({ enabled: false, kind: '', keep: 14 }) });
        toast('异地备份已关闭');
        viewSettings();
      } catch (err) { toast('关闭失败：' + err.message, 'err'); }
    };
    const rbRunBtn = $('#rbRunBtn');
    if (rbRunBtn) rbRunBtn.onclick = async () => {
      setBusy(rbRunBtn, true);
      try {
        await adminApi('/api/admin/backup/remote/run', { method: 'POST' });
        toast('已上传最近一份自动备份到远端');
        viewSettings();
      } catch (err) {
        toast('上传失败：' + err.message, 'err');
        setBusy(rbRunBtn, false);
      }
    };
    const rbListBtn = $('#rbListBtn');
    if (rbListBtn) rbListBtn.onclick = () => openRemoteRestoreDialog();
  }

  /* ---- 外观主题 ---- */
  const themeForm = $('#themeForm');
  const readThemeForm = () => {
    const d = formData(themeForm);
    return {
      mode: d.mode,
      accent: d.accent,
      accentDark: d.accentDark,
      radius: d.radius === '' ? null : Number(d.radius),
      compact: !!d.themeCompact,
    };
  };
  const previewTheme = () => {
    setServerTheme(readThemeForm());
    applyThemeVars(document.documentElement.dataset.theme || 'light');
  };
  $('#themePreview').onclick = () => {
    previewTheme();
    toast('已在本机预览，保存后对所有访客生效');
  };
  $('#themeReset').onclick = () => {
    themeForm.querySelector('[name=mode]').value = 'auto';
    themeForm.querySelector('[name=accent]').value = THEME_DEFAULT_ACCENT;
    themeForm.querySelector('[name=accentDark]').value = THEME_DEFAULT_ACCENT_DARK;
    themeForm.querySelector('[name=radius]').value = '10';
    themeForm.querySelector('[name=themeCompact]').checked = false;
    previewTheme();
    toast('已恢复默认预览，保存后生效');
  };
  themeForm.onsubmit = async (e) => {
    e.preventDefault();
    try {
      const body = readThemeForm();
      const r = await adminApi('/api/admin/theme', { method: 'PUT', body: JSON.stringify(body) });
      setServerTheme(r.theme || body);
      applyThemeVars(document.documentElement.dataset.theme || 'light');
      toast('外观配置已保存');
    } catch (err) { toast('保存失败：' + err.message, 'err'); }
  };

  const themePackForm = $('#themePackForm');
  $('#themePackRefresh').onclick = () => viewSettings();
  themePackForm.onsubmit = async (e) => {
    e.preventDefault();
    const name = themePackForm.querySelector('[name=statusTheme]').value;
    try {
      await adminApi('/api/admin/theme-packs', { method: 'PUT', body: JSON.stringify({ name }) });
      toast(name ? '已应用主题包' : '已恢复内置主题');
      viewSettings();
    } catch (err) { toast('应用失败：' + err.message, 'err'); }
  };

  const qJobsAllBtn = $('#qJobsAllBtn');
  if (qJobsAllBtn) qJobsAllBtn.onclick = () => openNotifyJobsDialog();
  $$('[data-retry-job]').forEach((b) => {
    b.onclick = async () => {
      setBusy(b, true);
      try {
        await adminApi('/api/admin/notify/jobs/' + encodeURIComponent(b.dataset.retryJob) + '/retry', { method: 'POST' });
        toast('已重新入队');
        viewSettings();
      } catch (e) {
        toast('重试失败：' + e.message, 'err');
        setBusy(b, false);
      }
    };
  });

  // CSV 导出：同源会话 Cookie 鉴权，下载为文件
  $$('[data-exp]').forEach((b) => {
    b.onclick = async () => {
      let url = '/api/export/' + b.dataset.exp + '.csv';
      if (b.dataset.exp === 'metrics') {
        const nid = $('#expNode') ? $('#expNode').value : '';
        const rng = $('#expRange') ? $('#expRange').value : '24h';
        if (!nid) { toast('没有可导出的节点', 'err'); return; }
        url += '?node=' + encodeURIComponent(nid) + '&range=' + rng;
      } else if (b.dataset.exp === 'history') {
        const rng = $('#expArchiveRange') ? $('#expArchiveRange').value : '24h';
        url += '?range=' + rng;
      }
      setBusy(b, true);
      try {
        const r = await fetch(url, { credentials: 'same-origin', headers: { Accept: 'text/csv' } });
        if (!r.ok) throw new Error('HTTP ' + r.status);
        const blob = await r.blob();
        const cd = r.headers.get('Content-Disposition') || '';
        const m = cd.match(/filename="([^"]+)"/);
        const a = document.createElement('a');
        a.href = URL.createObjectURL(blob);
        a.download = m ? m[1] : (b.dataset.exp + '.csv');
        document.body.appendChild(a);
        a.click();
        a.remove();
        setTimeout(() => URL.revokeObjectURL(a.href), 4000);
        toast('已开始下载');
      } catch (e) {
        toast('导出失败：' + e.message, 'err');
      } finally {
        setBusy(b, false);
      }
    };
  });

  $$('[data-agent-node]').forEach((b) => {
    b.onclick = async () => {
      try {
        const n = await adminApi('/api/admin/nodes/' + encodeURIComponent(b.dataset.agentNode));
        showAgentConfig(n);
      } catch (e) { toast('读取接入信息失败：' + e.message, 'err'); }
    };
  });

  $$('[data-edit-node]').forEach((b) => {
    b.onclick = () => {
      const n = nodes.find((x) => x.id === b.dataset.editNode);
      if (n) showNodeEdit(n);
    };
  });

  $$('[data-del-node]').forEach((b) => {
    b.onclick = async () => {
      if (!(await modalConfirm('删除节点', '确认删除该节点？其监控数据也会一并移除。',
        { danger: true, okText: '删除' }))) return;
      try {
        await adminApi('/api/admin/nodes/' + b.dataset.delNode, { method: 'DELETE' });
        toast('节点已删除'); viewSettings();
      } catch (e) { toast('删除失败：' + e.message, 'err'); }
    };
  });

  $$('[data-del-svc]').forEach((b) => {
    b.onclick = async () => {
      if (!(await modalConfirm('删除探测目标', '确认删除该探测目标？', { danger: true, okText: '删除' }))) return;
      try {
        await adminApi('/api/admin/services/' + b.dataset.delSvc, { method: 'DELETE' });
        toast('探测目标已删除'); viewSettings();
      } catch (e) { toast('删除失败：' + e.message, 'err'); }
    };
  });

  $('#panelLinkForm').onsubmit = async (e) => {
    e.preventDefault();
    const input = e.target.querySelector('input[name=link]');
    const btn = e.target.querySelector('button[type=submit]');
    setBusy(btn, true);
    try {
      const r = await adminApi('/api/admin/settings/panel-link', {
        method: 'POST',
        body: JSON.stringify({ link: (input.value || '').trim() }),
      });
      state.panelLink = r.panelLink || '';
      input.value = state.panelLink;
      toast(state.panelLink ? '已保存：' + state.panelLink : '已清空，改用当前访问地址');
    } catch (err) {
      // 后端会把「不支持子路径」「缺少 scheme」等原因原样返回，直接显示比笼统报错有用
      toast('保存失败：' + err.message, 'err');
    } finally {
      setBusy(btn, false);
    }
  };

  $('#nodeImportForm').onsubmit = async (e) => {
    e.preventDefault();
    const raw = (e.target.querySelector('textarea[name=list]').value || '');
    const rows = raw.split(/\r?\n/).map((x) => x.trim()).filter((x) => x && !x.startsWith('#'));
    if (!rows.length) { toast('没有可导入的行', 'err'); return; }
    // 列序固定：名称,服务商,地区,国家,分组；多余列忽略。
    const nodes = rows.map((line) => {
      const c = line.split(/[,\t]/).map((x) => x.trim());
      return { name: c[0] || '', provider: c[1] || '', region: c[2] || '',
        country: (c[3] || '').toUpperCase(), group: c[4] || '' };
    });
    const btn = e.target.querySelector('button[type=submit]');
    setBusy(btn, true);
    try {
      const r = await adminApi('/api/admin/nodes/import', { method: 'POST', body: JSON.stringify({ nodes }) });
      showImportResult(r);
    } catch (err) {
      toast('导入失败：' + err.message, 'err');
    } finally {
      setBusy(btn, false);
    }
  };

  $('#nodeForm').onsubmit = async (e) => {
    e.preventDefault();
    const d = formData(e.target);
    try {
      const r = await adminApi('/api/admin/nodes', { method: 'POST', body: JSON.stringify({
        name: d.name, provider: d.provider, region: d.region, group: d.group,
        country: (d.country || '').toUpperCase(),
        expireAt: d.expireAt, price: Number(d.price) || 0, currency: d.currency,
        trafficQuotaGb: Number(d.trafficQuotaGb) || 0,
        trafficResetDay: Number(d.trafficResetDay) || 0,
        trafficMode: d.trafficMode || 'sum',
        tags: splitTags(d.tags),
        note: d.note, weight: Number(d.weight) || 0, favorite: !!d.favorite,
      }) });
      toast('节点已创建');
      showAgentConfig(r);
      viewSettings();
    } catch (err) { toast('创建失败：' + err.message, 'err'); }
  };

  const upAdd = $('#upBatchAdd');
  if (upAdd) upAdd.onclick = () => openUpgradeBatchDialog(nodes);
  $$('[data-upgrade-del]').forEach((b) => {
    b.onclick = async () => {
      if (!(await modalConfirm('删除升级清单', '删除这条升级清单记录？不会影响节点本身。',
        { danger: true, okText: '删除' }))) return;
      try {
        await adminApi('/api/admin/agent-upgrades/' + encodeURIComponent(b.dataset.upgradeDel), { method: 'DELETE' });
        toast('升级清单已删除');
        viewSettings();
      } catch (e) { toast('删除失败：' + e.message, 'err'); }
    };
  });

  $('#settingsSvcAdd').onclick = () => openServiceDialog(null, nodes, viewSettings);
  $$('[data-svc-setting-test]').forEach((b) => {
    b.onclick = () => {
      const svc = services.find((x) => x.id === b.dataset.svcSettingTest);
      if (svc) testServiceNow(svc, b);
    };
  });
  $$('[data-svc-setting-edit]').forEach((b) => {
    b.onclick = () => {
      const svc = services.find((x) => x.id === b.dataset.svcSettingEdit);
      if (svc) openServiceDialog(svc, nodes, viewSettings);
    };
  });
  $$('[data-svc-setting-toggle]').forEach((b) => {
    b.onclick = async () => {
      const svc = services.find((x) => x.id === b.dataset.svcSettingToggle);
      if (!svc) return;
      setBusy(b, true);
      try {
        await adminApi('/api/admin/services/' + encodeURIComponent(svc.id), {
          method: 'PUT',
          body: JSON.stringify({
            name: svc.name, type: svc.type, target: svc.target,
            interval: svc.interval, nodeId: svc.nodeId || '', enabled: svc.enabled === false,
          }),
        });
        toast(svc.enabled === false ? '探测已启用' : '探测已停用');
        viewSettings();
      } catch (e) {
        toast('操作失败：' + e.message, 'err');
        setBusy(b, false);
      }
    };
  });

  /* ---- 通道动态渲染 ---- */
  let chState = JSON.parse(JSON.stringify(cfg.channels || []));

  const defMap = {};
  defs.forEach((d) => { defMap[d.type] = d; });

  function channelCard(ch) {
    const d = defMap[ch.type];
    if (!d) return '';
    return `<div class="ch-card" data-id="${esc(ch.id)}" data-type="${esc(ch.type)}">
      <div class="ch-head">
        <span class="badge mute">${esc(d.label)}</span>
        <input class="ch-name" value="${esc(ch.name || d.label)}" placeholder="通道名称">
        <label class="check inline"><input type="checkbox" class="ch-en"${ch.enabled ? ' checked' : ''}><span>启用</span></label>
        <button class="btn tiny" data-act="test" type="button">测试</button>
        <button class="btn tiny danger" data-act="del" type="button">删除</button>
      </div>
      <div class="form-grid ch-fields">
        ${d.fields.map((f) => `<label class="field">
          <span class="field-label">${esc(f.label)}${f.required ? ' *' : ''}</span>
          <input type="${f.type === 'number' ? 'number' : (f.secret ? 'password' : 'text')}"
                 class="ch-opt" data-key="${esc(f.key)}"
                 value="${esc((ch.options || {})[f.key] || f.default || '')}"
                 placeholder="${esc(f.placeholder || '')}" autocomplete="off">
          ${f.hint ? `<span class="field-hint">${esc(f.hint)}</span>` : ''}
        </label>`).join('')}
      </div>
    </div>`;
  }

  function renderChannels() {
    const box = $('#chList');
    if (!chState.length) {
      box.innerHTML = `<div class="panel panel-pad" data-s="text-align:center;color:var(--fg-3);font-size:12.5px;margin-bottom:12px">
        还没有通知通道。从下方选择类型后添加，支持企业微信 / 钉钉 / 飞书 / Telegram / Bark / Server酱 / PushPlus / Gotify / 邮件 / Webhook。
      </div>`;
      return;
    }
    box.innerHTML = chState.map(channelCard).join('');
    $$('.ch-card', box).forEach((card) => {
      const id = card.dataset.id;
      card.querySelector('[data-act=del]').onclick = () => {
        chState = chState.filter((x) => x.id !== id);
        renderChannels();
      };
      card.querySelector('[data-act=test]').onclick = async (ev) => {
        const btn = ev.target;
        setBusy(btn, true); btn.textContent = '发送中…';
        try {
          collectChannels();
          await apiSaveSettings(true); // 先保存再测，确保后端用的是最新配置
          const r = await adminApi('/api/admin/test-notify', {
            method: 'POST', body: JSON.stringify({ channelId: id }),
          });
          const res = r.results || [];
          const ok = res.filter((x) => x.ok);
          const bad = res.filter((x) => !x.ok);
          if (ok.length) toast('测试通知已送达：' + ok.map((x) => x.channel).join(', '));
          if (bad.length) toast(bad.map((x) => x.channel + ' — ' + x.error).join('；'), 'err');
        } catch (e) {
          toast('测试失败：' + e.message, 'err');
        } finally {
          setBusy(btn, false); btn.textContent = '测试';
        }
      };
    });
  }

  // 把 DOM 里编辑的内容写回 chState
  function collectChannels() {
    $$('.ch-card', $('#chList')).forEach((card) => {
      const id = card.dataset.id;
      const ch = chState.find((x) => x.id === id);
      if (!ch) return;
      ch.name = card.querySelector('.ch-name').value.trim();
      ch.enabled = card.querySelector('.ch-en').checked;
      ch.options = ch.options || {};
      card.querySelectorAll('.ch-opt').forEach((inp) => {
        ch.options[inp.dataset.key] = inp.value.trim();
      });
    });
  }

  async function apiSaveSettings(silent) {
    collectChannels();
    const v = (name) => {
      const el = document.querySelector('#view [name="' + name + '"]');
      return el ? el.value : '';
    };
    const c = (name) => {
      const el = document.querySelector('#view [name="' + name + '"]');
      return !!(el && el.checked);
    };
    const body = {
      enabled: c('nEnabled'),
      minSeverity: v('nMinSeverity'),
      repeatInterval: Number(v('nRepeat')) || 0,
      quietStart: Number(v('quietStart')),
      quietEnd: Number(v('quietEnd')),
      digestMins: Number(v('digestMins')) || 0,
      expiryDays: Number(v('expiryDays')),
      titleFormat: v('titleFormat').trim(),
      bodyFormat: v('bodyFormat').trim(),
      reportDaily: c('reportDaily'),
      reportWeekly: c('reportWeekly'),
      reportMonthly: c('reportMonthly'),
      reportHour: Number(v('reportHour')),
      offlineGraceSec: Math.max(0, Number(v('nOfflineGrace')) || 0),
      escalateMins: Math.max(0, Number(v('nEscalate')) || 0),
      escalateChannels: (() => {
        const sel = document.querySelector('#view [name="nEscalateChannels"]');
        return sel ? Array.from(sel.selectedOptions).map((o) => o.value) : [];
      })(),
      channels: chState,
    };
    const r = await adminApi('/api/admin/settings', { method: 'POST', body: JSON.stringify(body) });
    if (!silent) {
      toast('通知配置已保存' + (r.channels && r.channels.length ? '（已启用：' + r.channels.join(' / ') + '）' : ''));
      viewSettings();
    }
    return r;
  }

  renderChannels();

  $('#chType').onchange = (e) => {
    const d = defMap[e.target.value];
    $('#chDesc').textContent = d ? d.desc : '';
  };
  $('#chDesc').textContent = (defMap[$('#chType').value] || {}).desc || '';

  $('#addCh').onclick = () => {
    const type = $('#chType').value;
    const d = defMap[type];
    if (!d) return;
    collectChannels();
    chState.push({
      id: 'ch_' + Math.random().toString(36).slice(2, 10),
      type,
      name: d.label,
      enabled: true,
      options: {},
    });
    renderChannels();
    toast('已添加「' + d.label + '」，填写参数后保存');
  };

  $('#saveNotify').onclick = async () => {
    try { await apiSaveSettings(false); } catch (e) { toast('保存失败：' + e.message, 'err'); }
  };

  $('#testAll').onclick = async () => {
    const btn = $('#testAll');
    setBusy(btn, true); btn.textContent = '发送中…';
    try {
      await apiSaveSettings(true);
      const r = await adminApi('/api/admin/test-notify', { method: 'POST', body: '{}' });
      const res = r.results || [];
      const ok = res.filter((x) => x.ok);
      const bad = res.filter((x) => !x.ok);
      if (ok.length) toast('已送达 ' + ok.length + ' 个通道：' + ok.map((x) => x.channel).join(', '));
      if (bad.length) toast(bad.map((x) => x.channel + ' — ' + x.error).join('；'), 'err');
    } catch (e) {
      toast('测试失败：' + e.message, 'err');
    } finally {
      setBusy(btn, false); btn.textContent = '测试全部';
    }
  };
}


function isLoopbackHost(hostname) {
  return hostname === '127.0.0.1' || hostname === 'localhost' || hostname === '::1' || hostname === '[::1]';
}

// 安装脚本对非回环明文 HTTP 强制要求 --allow-insecure（下载即 root 执行）。
function installInsecureFlag(base) {
  let host = '';
  try { host = new URL(base).hostname; } catch (e) { return ''; }
  return base.startsWith('http://') && !isLoopbackHost(host) ? '--allow-insecure ' : '';
}

function agentServerURL() {
  const configured = (state.panelLink || '').trim().replace(/\/+$/, '');
  return configured || location.origin;
}

// showNodeUpgrade：给出一台机器的 Agent 升级命令。
//
// 为什么不是「点一下就远程升级」：本产品的硬边界是 Agent 只读、单向、
// 服务端不下发指令 —— 攻击面从任意 RCE 降为「只能伪造指标」。升级因此
// 只能给出在目标机器上执行的命令（与「接入」同理）。
// 命令走控制端自己的 install.sh --upgrade：脚本内 uname -m 自动识别架构、
// 下载后校验 SHA-256、替换二进制并重启，配置文件与令牌保持不变。
export async function showNodeUpgrade(n) {
  const base = agentServerURL();
  const cmd = `curl -fsSL ${base}/agent/install.sh | sh -s -- --upgrade`;
  const cur = n.agentVersion || '未上报';
  // 目标版本：列表接口不带 serverVersion（只有详情接口带），
  // state.serverVersion 也只在设置页加载过 —— 直接打开节点页时两者都可能是空。
  // 这里补一次详情请求（单台、走缓存，代价可忽略），拿不到就不写死错误文案。
  let target = n.serverVersion || state.serverVersion || '';
  if (!target) {
    try {
      const d = await api('/api/nodes/' + encodeURIComponent(n.id));
      target = (d && d.serverVersion) || '';
    } catch (err) { /* 拿不到就退化为不显示目标版本 */ }
  }
  const verLine = target
    ? `当前 <span class="mono">${esc(cur)}</span> → 目标 <span class="mono">${esc(target)}</span>（控制端版本）。`
    : `当前 <span class="mono">${esc(cur)}</span>。升级后与控制端版本一致。`;
  const dlg = openDialog('升级 Agent · ' + n.name, `
    <p class="modal-sub">${verLine}</p>
    <div class="field">
      <span class="field-label">在 ${esc(n.name)} 上以 root 执行</span>
      <pre class="code" data-s="max-height:120px;overflow:auto;word-break:break-all">${esc(cmd)}</pre>
    </div>
    <div class="field-hint">脚本会：识别架构 → 从控制端下载 Agent → 校验 SHA-256 → 替换 /usr/local/bin/rollcall-agent → 重启服务。配置与上报令牌不受影响。</div>
    <div class="field-hint">多台设备建议先用「加入升级清单」建立批次（只做进度跟踪），再逐台执行命令；清单会按 Agent 版本自动计算完成数。</div>
    <div class="form-actions">
      <button class="btn" type="button" data-close>关闭</button>
      <button class="btn primary" type="button" id="upCmdCopy">复制命令</button>
    </div>`);
  const copyBtn = dlg.querySelector('#upCmdCopy');
  if (copyBtn) {
    copyBtn.onclick = async () => {
      try {
        await navigator.clipboard.writeText(cmd);
        toast('已复制升级命令');
      } catch (err) {
        toast('复制失败，请手动选中命令文本', 'err');
      }
    };
  }
}

// showAgentConfig 展示（或轮换后重新展示）节点接入指引
// showImportResult 展示批量导入结果：每台的接入命令 + 被跳过的行。
// 用弹窗而不是页面内嵌块：导入后要刷新节点列表，内嵌块会被重渲染清掉；
// 而这批命令正是用户接下来要逐台粘贴的东西，不能刷一下就没。
// timezoneLabel 把服务器时区显示成一眼能懂的形式。
// time.Local.String() 在 TZ 未设置时是 "Local"，单看它无法判断实际时区，
// 所以带上偏移："Local (UTC+0)" / "Asia/Shanghai (UTC+8)"。
function timezoneLabel() {
  const name = state.timezone || '跟随系统';
  const off = state.timezoneOffsetMin;
  if (off === null || off === undefined) return name;
  const sign = off < 0 ? '-' : '+';
  const abs = Math.abs(off);
  const h = Math.floor(abs / 60);
  const m = abs % 60;
  return `${name} (UTC${sign}${h}${m ? ':' + String(m).padStart(2, '0') : ''})`;
}

export function showImportResult(r) {
  const created = r.created || [];
  const skipped = r.skipped || [];
  const cmds = created.map((c) => `# ${c.name}
${c.command}`).join('\n');
  const dlg = document.createElement('div');
  dlg.className = 'modal-mask';
  dlg.innerHTML = `<div class="modal" data-s="max-width:720px">
    <div class="modal-title">批量导入结果</div>
    <p class="modal-sub">已创建 <b>${created.length}</b> 个节点${skipped.length ? `，跳过 <b>${skipped.length}</b> 行` : ''}。
      把下面的命令逐条贴到对应服务器的 root shell（每台一条，已含该节点自己的令牌）。</p>
    ${created.length ? `<pre class="code" data-s="max-height:240px;overflow:auto">${esc(cmds)}</pre>
      <div class="form-actions" data-s="justify-content:flex-start">
        <button class="btn tiny" id="copyImportCmds" type="button">复制全部命令</button>
      </div>` : ''}
    ${skipped.length ? `<p class="modal-sub" data-s="color:var(--warn)">跳过的行：<br>${skipped
      .map((x) => `第 ${x.index + 1} 行 ${esc(x.name || '(空)')} — ${esc(x.reason)}`).join('<br>')}</p>` : ''}
    <div class="form-actions"><button class="btn primary" id="importDone" type="button">完成</button></div>
  </div>`;
  document.body.appendChild(dlg);
  const close = () => { dlg.remove(); viewSettings(); };
  dlg.querySelector('#importDone').onclick = close;
  dlg.onclick = (e) => { if (e.target === dlg) close(); };
  const cb = dlg.querySelector('#copyImportCmds');
  if (cb) {
    cb.onclick = async () => {
      await navigator.clipboard.writeText(cmds);
      toast('已复制 ' + created.length + ' 条命令');
    };
  }
}

export function showAgentConfig(node) {
  const server = agentServerURL();
  let host = '';
  try { host = new URL(server).hostname; } catch (e) { host = ''; }
  const insecure = server.startsWith('http://') && !isLoopbackHost(host);
  // 明文 HTTP 下安装脚本要求显式 --allow-insecure，否则拒绝以 root 执行下载的二进制。
  const oneCmd = `curl -fsSL ${server}/agent/install.sh | sh -s -- ${insecure ? '--allow-insecure ' : ''}${server} ${node.id} ${node.token}`;
  const cfg = JSON.stringify({
    server,
    nodeId: node.id,
    token: node.token,
    interval: 30,
  }, null, 2);

  const manual = `# 手动安装（脚本不可用时的备选路径）
install -m 0755 rollcall-agent /usr/local/bin/rollcall-agent
install -d -m 0700 /etc/rollcall
# 将下面的 JSON 写入 /etc/rollcall/agent.json（权限 0600）
# systemd 单元模板：curl -fsSLO https://raw.githubusercontent.com/motao123/rollcall/main/deploy/rollcall-agent.service
systemctl enable --now rollcall-agent`;

  const dlg = document.createElement('div');
  dlg.className = 'modal-mask';
  dlg.innerHTML = `<div class="modal" data-s="max-width:640px">
    <div class="modal-title">节点接入 · ${esc(node.name || node.id)}</div>
    <p class="modal-sub">在目标服务器的 root shell 里执行这一行，Agent 会自动下载、注册为 systemd 服务并开始上报：</p>
    <div class="onecmd">
      <pre class="code" id="oneCmdText">${esc(oneCmd)}</pre>
      <button class="btn primary" id="copyCmd" type="button">复制命令</button>
    </div>
    <p class="modal-sub" id="agentDirCheck" hidden></p>
    <p class="modal-sub" id="tlsPinLine" hidden></p>
    <p class="modal-sub" data-s="margin-top:10px">脚本会自动识别架构（amd64/arm64）；明文 HTTP 场景需显式加 --allow-insecure（上方命令已按当前地址自动补上）才会继续安装。约 30 秒后面板即可看到该节点。</p>
    ${insecure ? '<p class="modal-sub" data-s="color:var(--warn)">注意：控制端当前是明文 HTTP，节点令牌会在链路上明文传输。长期使用建议上 TLS 或保持隧道。</p>' : ''}
    <details data-s="margin-top:12px">
      <summary class="modal-sub" data-s="cursor:pointer">手动安装（备选）</summary>
      <pre class="code" data-s="margin-top:8px">${esc(manual)}</pre>
      <pre class="code" id="manualCfg">${esc(cfg)}</pre>
    </details>
    <p class="modal-sub" data-s="color:var(--warn)">令牌等同于该节点的上报凭据：轮换后旧令牌立即失效，需同步更新 agent.json 并重启 Agent。</p>
    <div class="form-actions">
      <button class="btn danger" id="rotateTok" type="button">轮换令牌</button>
      <button class="btn primary" id="dlgOk">完成</button>
    </div>
  </div>`;
  document.body.appendChild(dlg);
  const close = () => dlg.remove();
  dlg.querySelector('#dlgOk').onclick = close;
  dlg.onclick = (e) => { if (e.target === dlg) close(); };
  // 异步探测 Agent 分发是否启用：未配置 -agent-dir 时，上面这条命令会在
  // 下载步失败。与其让用户跑完再读报错，弹窗直接给指引（含正确顺序）。
  // 探测用任意合法 arch 即可——未启用时与 arch 无关地 404。
  fetch(`${server}/agent/download.sha256?arch=amd64`, { cache: 'no-store' })
    .then((r) => {
      if (r.ok) return;
      const p = dlg.querySelector('#agentDirCheck');
      if (!p) return;
      p.hidden = false;
      p.style.color = 'var(--warn)';
      p.textContent = '⚠ 服务端未启用 Agent 分发（启动参数 -agent-dir 未配置），上面的命令会下载失败。在服务端启动参数追加 -agent-dir <目录>、把 rollcall-agent-linux-<arch> 放进该目录并重启服务端后，这条命令即可使用；此前可先用下方「手动安装」。';
    })
    .catch(() => {});
  // 控制端证书指纹：Agent 装了它就会校验服务端身份，而不是盲信任何自签证书。
  // 显示出来是为了让安装者能人工核对——首次安装时链路若已被控制，
  // 脚本取到的指纹也会被替换，那是 TOFU 的固有盲区，只能靠人看。
  fetch(`${server}/agent/tls-pin`, { cache: 'no-store' })
    .then((r) => (r.ok ? r.text() : ''))
    .then((t) => {
      const pin = (t || '').trim();
      if (!pin) return;
      const line = dlg.querySelector('#tlsPinLine');
      const pre = dlg.querySelector('#manualCfg');
      if (line) {
        line.hidden = false;
        line.innerHTML = `服务端证书指纹 <code class="mono">${esc(pin)}</code>` +
          `<br>安装脚本会自动写进 agent.json；Agent 会拒绝指纹不符的控制端。换证书后需同步更新各节点配置。`;
      }
      if (pre) {
        pre.textContent = JSON.stringify({
          server, nodeId: node.id, token: node.token, interval: 30, serverCertPin: pin,
        }, null, 2);
      }
    })
    .catch(() => {});
  dlg.querySelector('#copyCmd').onclick = async (ev) => {
    try {
      await navigator.clipboard.writeText(oneCmd);
      ev.target.textContent = '已复制 ✓';
      setTimeout(() => { ev.target.textContent = '复制命令'; }, 1800);
    } catch (e) {
      // 非 https / 无剪贴板权限时退化为选中文本
      const range = document.createRange();
      range.selectNodeContents(dlg.querySelector('#oneCmdText'));
      const sel = getSelection(); sel.removeAllRanges(); sel.addRange(range);
      toast('已选中命令文本，请 Ctrl+C 复制');
    }
  };
  dlg.querySelector('#rotateTok').onclick = async (ev) => {
    if (!(await modalConfirm('轮换节点令牌',
      '确认轮换该节点的令牌？旧令牌会立即失效，现有 Agent 将停止上报，直到更新配置。',
      { danger: true, okText: '轮换' }))) return;
    setBusy(ev.target, true);
    try {
      const updated = await adminApi('/api/admin/nodes/' + encodeURIComponent(node.id) + '/rotate-token', { method: 'POST' });
      close();
      showAgentConfig(updated);
      toast('令牌已轮换，请更新节点配置');
    } catch (err) {
      setBusy(ev.target, false);
      toast('轮换失败：' + err.message, 'err');
    }
  };
}

// openRemoteRestoreDialog 列出远端备份并恢复到本机（先下载、解密校验，再整体覆盖配置）。
function openRemoteRestoreDialog() {
  (async () => {
    let items = [];
    try {
      const r = await adminApi('/api/admin/backup/remote/list');
      items = r.items || [];
    } catch (e) {
      toast('读取远端备份列表失败：' + e.message, 'err');
      return;
    }
    if (!items.length) { toast('远端还没有备份文件', 'err'); return; }
    const dlg = openDialog('从远端恢复备份', `
      <p class="modal-sub">下载远端备份并用备份密码解密，然后与「导入配置备份」一样整体覆盖当前配置（节点、探测、规则、设置与聚合历史）。恢复前建议先做一次本地备份。</p>
      <form id="rbRestoreForm" class="form-grid">
        ${selectField('远端备份文件', 'rbName', items[0].name, items.map((o) => ({ v: o.name, t: o.name + ' · ' + bytes(o.size || 0) })))}
        <label class="field"><span class="field-label">备份密码</span><input name="rbRestorePass" type="password" autocomplete="off" required></label>
        ${checkbox('我确认恢复会覆盖当前配置', 'rbRestoreConfirm', false)}
        <div class="form-actions">
          <button class="btn danger" type="submit">下载并恢复</button>
          <button class="btn" type="button" data-close>取消</button>
        </div>
      </form>`);
    dlg.querySelector('#rbRestoreForm').onsubmit = async (e) => {
      e.preventDefault();
      const ck = e.target.querySelector('[name=rbRestoreConfirm]');
      if (!ck || !ck.checked) { toast('请先勾选确认', 'err'); return; }
      const f = formData(e.target);
      const btn = e.target.querySelector('button[type=submit]');
      setBusy(btn, true);
      try {
        const r = await adminApi('/api/admin/backup/remote/restore', {
          method: 'POST',
          body: JSON.stringify({ name: f.rbName, password: f.rbRestorePass, confirm: true }),
        });
        dlg.close();
        toast('已从远端恢复：' + (r.nodes || 0) + ' 节点 / ' + (r.services || 0) + ' 服务 / ' + (r.rules || 0) + ' 规则');
        viewSettings();
      } catch (err) {
        toast('恢复失败：' + err.message, 'err');
        setBusy(btn, false);
      }
    };
  })();
}

/* ---------------- 心跳监控 / 多视角探测 / 版本更新提示（v1.56.0） ---------------- */

function bindHeartbeatUI() {
  const panel = $('#hbPanel');
  if (!panel) return;
  let items = [];
  const copyText = async (txt) => {
    try { await navigator.clipboard.writeText(txt); toast('已复制到剪贴板'); }
    catch (_) { toast('复制失败，请手动选择复制', 'err'); }
  };
  const pingUrl = (it) => location.origin + '/api/ping/' + it.token;
  const render = (data) => {
    items = data.items || [];
    const now = data.now || Math.floor(Date.now() / 1000);
    if (!items.length) {
      panel.innerHTML = '<div class="panel panel-pad"><div class="empty">尚未配置心跳项。适合监控备份脚本、定时任务或没有 Agent 的设备：脚本每次成功后访问一次心跳 URL 即可。</div></div>';
      return;
    }
    panel.innerHTML = `<div class="table-wrap"><table class="heartbeat-table">
      <thead><tr><th>状态</th><th>名称</th><th class="num" title="两次心跳的最大允许间隔">间隔</th><th class="num" title="超过间隔后额外等待的宽限时间">宽限</th><th>最近上报</th><th>上报地址</th><th class="num">操作</th></tr></thead>
      <tbody>${items.map((it) => {
        const ref = Math.max(it.lastAt || 0, it.createdAt || 0);
        const overdue = now - ref > (it.intervalSec || 0) + (it.graceSec || 0);
        const state = !it.enabled ? '<span class="badge mute">已停用</span>'
          : !it.lastAt ? '<span class="badge mute">等待首次上报</span>'
            : overdue ? '<span class="badge crit">超时</span>' : '<span class="badge ok">正常</span>';
        return `<tr>
          <td>${state}</td>
          <td class="strong">${esc(it.name)}${it.note ? `<div class="field-hint">${esc(it.note)}</div>` : ''}</td>
          <td class="num mono">${esc(String(it.intervalSec))}s</td>
          <td class="num mono">${esc(String(it.graceSec))}s</td>
          <td data-s="font-size:11.5px">${it.lastAt ? esc(clock(it.lastAt)) : '—'}${it.lastMsg ? `<div class="field-hint" title="${esc(it.lastMsg)}">${esc(it.lastMsg)}</div>` : ''}</td>
          <td><div class="row-actions"><input class="mono" data-s="width:200px" readonly value="${esc(pingUrl(it))}" aria-label="心跳上报地址"><button class="btn tiny" type="button" data-hb-copy="${esc(it.id)}">复制</button></div></td>
          <td class="num"><div class="row-actions">
            <button class="btn tiny" type="button" data-hb-edit="${esc(it.id)}">编辑</button>
            <button class="btn tiny" type="button" data-hb-toggle="${esc(it.id)}">${it.enabled ? '停用' : '启用'}</button>
            <button class="btn tiny danger" type="button" data-hb-del="${esc(it.id)}">删除</button>
          </div></td>
        </tr>`;
      }).join('')}</tbody></table></div>
      <p class="field-hint" data-s="margin:8px 0 0">把上报地址配到脚本末尾（如 <code>curl -fsS -m 5 URL</code>）；超过「间隔 + 宽限」未收到即触发「心跳超时未上报」告警（可在告警页调整开关、严重度与通知渠道）。</p>`;
  };
  const load = async () => {
    panel.innerHTML = '<div class="panel panel-pad"><div class="empty">正在读取心跳项…</div></div>';
    try { render(await adminApi('/api/admin/heartbeats')); }
    catch (e) { panel.innerHTML = `<div class="panel panel-pad"><div class="empty">读取心跳项失败：${esc(e.message)}</div></div>`; }
  };
  const openForm = (it) => {
    const isEdit = !!it;
    const dlg = openDialog(isEdit ? '编辑心跳项' : '新增心跳项', `
      <form id="hbForm" class="form-grid">
        <label class="field"><span class="field-label">名称</span><input name="name" required maxlength="60" value="${esc(isEdit ? it.name : '')}" placeholder="例如：每晚备份脚本"></label>
        <label class="field"><span class="field-label">备注（可选，最多 200 字）</span><input name="note" maxlength="200" value="${esc(isEdit ? (it.note || '') : '')}" placeholder="例如：每天 3 点整点备份"></label>
        <div class="grid-2">
          <label class="field"><span class="field-label">心跳间隔（秒）</span><input name="intervalSec" type="number" min="1" max="604800" required value="${esc(String(isEdit ? it.intervalSec : 3600))}"><span class="field-hint">脚本多久调用一次心跳 URL</span></label>
          <label class="field"><span class="field-label">宽限（秒）</span><input name="graceSec" type="number" min="0" max="86400" required value="${esc(String(isEdit ? it.graceSec : 300))}"><span class="field-hint">间隔后再等多久仍未上报才告警；0 表示无宽限</span></label>
        </div>
        <div class="form-actions">
          <button class="btn primary" type="submit">${isEdit ? '保存修改' : '创建心跳项'}</button>
          <button class="btn" type="button" data-close>取消</button>
        </div>
      </form>`);
    dlg.querySelector('#hbForm').onsubmit = async (e) => {
      e.preventDefault();
      const f = formData(e.target);
      const payload = { name: String(f.name || '').trim(), note: String(f.note || '').trim(), intervalSec: Number(f.intervalSec), graceSec: Number(f.graceSec) };
      if (!payload.name) { toast('名称不能为空', 'err'); return; }
      if (!Number.isInteger(payload.intervalSec) || payload.intervalSec < 1) { toast('间隔必须是正整数秒', 'err'); return; }
      if (!Number.isInteger(payload.graceSec) || payload.graceSec < 0) { toast('宽限必须是非负整数秒', 'err'); return; }
      const btn = e.target.querySelector('button[type=submit]');
      setBusy(btn, true);
      try {
        if (isEdit) await adminApi('/api/admin/heartbeats/' + encodeURIComponent(it.id), { method: 'PUT', body: JSON.stringify(payload) });
        else await adminApi('/api/admin/heartbeats', { method: 'POST', body: JSON.stringify(payload) });
        dlg.close();
        toast(isEdit ? '心跳项已更新' : '心跳项已创建');
        load();
      } catch (err) { toast((isEdit ? '更新' : '创建') + '失败：' + err.message, 'err'); setBusy(btn, false); }
    };
  };
  const addBtn = $('#hbAddBtn');
  if (addBtn) addBtn.onclick = () => openForm(null);
  panel.onclick = async (e) => {
    const el = e.target.closest ? e.target.closest('button') : null;
    if (!el) return;
    if (el.dataset.hbCopy) {
      const it = items.find((x) => x.id === el.dataset.hbCopy);
      if (it) copyText(pingUrl(it));
      return;
    }
    if (el.dataset.hbEdit) {
      const it = items.find((x) => x.id === el.dataset.hbEdit);
      if (it) openForm(it);
      return;
    }
    if (el.dataset.hbToggle) {
      const it = items.find((x) => x.id === el.dataset.hbToggle);
      if (!it) return;
      setBusy(el, true);
      try {
        await adminApi('/api/admin/heartbeats/' + encodeURIComponent(it.id), { method: 'PUT', body: JSON.stringify({ enabled: !it.enabled }) });
        toast(it.enabled ? '已停用' : '已启用');
        load();
      } catch (err) { toast('操作失败：' + err.message, 'err'); setBusy(el, false); }
      return;
    }
    if (el.dataset.hbDel) {
      const it = items.find((x) => x.id === el.dataset.hbDel);
      if (!it) return;
      if (!(await modalConfirm('删除心跳项', `确认删除「${it.name}」？其名下活跃的超时告警会一并关闭。`, { danger: true, okText: '删除' }))) return;
      try {
        await adminApi('/api/admin/heartbeats/' + encodeURIComponent(it.id), { method: 'DELETE' });
        toast('已删除');
        load();
      } catch (err) { toast('删除失败：' + err.message, 'err'); }
    }
  };
  load();
}

function bindVantageUI() {
  const panel = $('#vgPanel');
  if (!panel) return;
  let workers = [];
  let lastCmd = '';
  const workerCmd = (wk) => `rollcall-vantage -server ${location.origin} -token ${wk.token} -interval 60`;
  const render = (data) => {
    workers = data.workers || [];
    const summary = data.summary || {};
    const covered = Object.keys(summary).filter((k) => summary[k] && summary[k].total > 0).length;
    if (!workers.length) {
      panel.innerHTML = '<div class="panel panel-pad"><div class="empty">尚未配置多视角探测节点。新增后把返回的令牌与命令配到异地 VPS 运行 <code>rollcall-vantage</code>，服务列表会显示「外部视角」可达情况。</div></div>';
      return;
    }
    panel.innerHTML = `<div class="table-wrap"><table class="vantage-table">
      <thead><tr><th>状态</th><th>名称</th><th>区域</th><th>最近拉取</th><th>接入命令</th><th class="num">操作</th></tr></thead>
      <tbody>${workers.map((wk) => {
        const age = wk.lastSeen ? (Math.floor(Date.now() / 1000) - wk.lastSeen) : 0;
        const state = !wk.enabled ? '<span class="badge mute">已停用</span>'
          : !wk.lastSeen ? '<span class="badge mute">等待首次拉取</span>'
            : age > 600 ? '<span class="badge warn">超过 10 分钟无拉取</span>' : '<span class="badge ok">在线</span>';
        return `<tr>
          <td>${state}</td>
          <td class="strong">${esc(wk.name)}</td>
          <td>${esc(wk.region || '—')}</td>
          <td data-s="font-size:11.5px">${wk.lastSeen ? esc(clock(wk.lastSeen)) : '—'}${wk.lastIp ? `<div class="field-hint mono">${esc(wk.lastIp)}</div>` : ''}</td>
          <td><div class="row-actions"><input class="mono" data-s="width:210px" readonly value="${esc(workerCmd(wk))}" aria-label="worker 接入命令"><button class="btn tiny" type="button" data-vg-copy="${esc(wk.id)}">复制</button></div></td>
          <td class="num"><div class="row-actions">
            <button class="btn tiny" type="button" data-vg-toggle="${esc(wk.id)}">${wk.enabled ? '停用' : '启用'}</button>
            <button class="btn tiny danger" type="button" data-vg-del="${esc(wk.id)}">删除</button>
          </div></td>
        </tr>`;
      }).join('')}</tbody></table></div>
      <p class="field-hint" data-s="margin:8px 0 0">已收到 ${covered} 个服务的外部视角结果。worker 二进制在 release 的 <code>rollcall-vantage-linux-&lt;arch&gt;</code>（或 <code>go build ./cmd/vantage</code>）；它只拉取探测目标并上报结果，不接收管理指令、不复用 Agent 上报通道。</p>`;
  };
  const load = async () => {
    panel.innerHTML = '<div class="panel panel-pad"><div class="empty">正在读取探测节点…</div></div>';
    try { render(await adminApi('/api/admin/vantages')); }
    catch (e) { panel.innerHTML = `<div class="panel panel-pad"><div class="empty">读取探测节点失败：${esc(e.message)}</div></div>`; }
  };
  const openAdd = () => {
    const dlg = openDialog('新增多视角探测节点', `
      <form id="vgForm" class="form-grid">
        <label class="field"><span class="field-label">名称</span><input name="name" required maxlength="60" placeholder="例如：东京探针"></label>
        <label class="field"><span class="field-label">区域（可选）</span><input name="region" maxlength="40" placeholder="例如：jp / 香港机房"></label>
        <p class="field-hint" data-s="margin:0">创建后会生成独立令牌（X-Vantage-Token），并给出 worker 启动命令。</p>
        <div class="form-actions">
          <button class="btn primary" type="submit">创建并生成令牌</button>
          <button class="btn" type="button" data-close>取消</button>
        </div>
      </form>`);
    dlg.querySelector('#vgForm').onsubmit = async (e) => {
      e.preventDefault();
      const f = formData(e.target);
      const btn = e.target.querySelector('button[type=submit]');
      setBusy(btn, true);
      try {
        const wk = await adminApi('/api/admin/vantages', { method: 'POST', body: JSON.stringify({ name: String(f.name || '').trim(), region: String(f.region || '').trim() }) });
        dlg.close();
        lastCmd = workerCmd(wk);
        toast('探测节点已创建');
        const d2 = openDialog('worker 接入命令', `
          <p class="modal-sub">把下面这条命令配到异地的 VPS / 容器里长期运行（令牌只在此处完整显示一次，也可在列表中复制）：</p>
          <label class="field"><span class="field-label">启动命令</span><textarea id="vgCmdText" rows="2" readonly>${esc(lastCmd)}</textarea></label>
          <div class="form-actions">
            <button class="btn primary" type="button" id="vgCmdCopy">复制命令</button>
            <button class="btn" type="button" data-close>完成</button>
          </div>
          <p class="field-hint" data-s="margin:8px 0 0">worker 只做服务探测（http/https/tcp/dns/icmp），不采集主机指标、不接收管理指令。</p>`);
        d2.querySelector('#vgCmdCopy').onclick = async () => {
          try { await navigator.clipboard.writeText(lastCmd); toast('已复制到剪贴板'); }
          catch (_) { toast('复制失败，请手动选择复制', 'err'); }
        };
        load();
      } catch (err) { toast('创建失败：' + err.message, 'err'); setBusy(btn, false); }
    };
  };
  const addBtn = $('#vgAddBtn');
  if (addBtn) addBtn.onclick = openAdd;
  panel.onclick = async (e) => {
    const el = e.target.closest ? e.target.closest('button') : null;
    if (!el) return;
    if (el.dataset.vgCopy) {
      const wk = workers.find((x) => x.id === el.dataset.vgCopy);
      if (wk) {
        try { await navigator.clipboard.writeText(workerCmd(wk)); toast('已复制到剪贴板'); }
        catch (_) { toast('复制失败，请手动选择复制', 'err'); }
      }
      return;
    }
    if (el.dataset.vgToggle) {
      const wk = workers.find((x) => x.id === el.dataset.vgToggle);
      if (!wk) return;
      setBusy(el, true);
      try {
        await adminApi('/api/admin/vantages/' + encodeURIComponent(wk.id), { method: 'PUT', body: JSON.stringify({ enabled: !wk.enabled }) });
        toast(wk.enabled ? '已停用' : '已启用');
        load();
      } catch (err) { toast('操作失败：' + err.message, 'err'); setBusy(el, false); }
      return;
    }
    if (el.dataset.vgDel) {
      const wk = workers.find((x) => x.id === el.dataset.vgDel);
      if (!wk) return;
      if (!(await modalConfirm('删除探测节点', `确认删除「${wk.name}」？其全部探测结果会一并清除，对应令牌立即失效。`, { danger: true, okText: '删除' }))) return;
      try {
        await adminApi('/api/admin/vantages/' + encodeURIComponent(wk.id), { method: 'DELETE' });
        toast('已删除');
        load();
      } catch (err) { toast('删除失败：' + err.message, 'err'); }
    }
  };
  load();
}

// loadUpdateHint 填充实例状态页的版本更新提示（-update-check 未开启时留空）。
function loadUpdateHint() {
  const slot = $('#ucSlot');
  if (!slot) return;
  adminApi('/api/admin/update-check').then((r) => {
    if (!r || !r.enabled) { slot.innerHTML = ''; return; }
    if (r.updateAvailable && r.latest) {
      slot.innerHTML = `<div class="field-hint" data-s="margin:8px 0 0">发现新版本 <span class="mono">${esc(r.latest)}</span>（当前 <span class="mono">${esc(r.current)}</span>）：<a href="${esc(r.url || '')}" target="_blank" rel="noopener noreferrer">查看发布说明</a>。升级请用 <code>rollcall-server-upgrade.sh</code>（验签 + 失败回滚），服务端不会自动替换二进制。</div>`;
    } else if (r.error) {
      slot.innerHTML = `<div class="field-hint" data-s="margin:8px 0 0">更新检查：${esc(r.error)}</div>`;
    } else {
      slot.innerHTML = `<div class="field-hint" data-s="margin:8px 0 0">已是最新版本 <span class="mono">${esc(r.current)}</span>（只提示，不自动升级；查询自 GitHub Releases）。</div>`;
    }
  }).catch(() => {});
}
