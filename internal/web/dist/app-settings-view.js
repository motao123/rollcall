import { tr } from './app-i18n.js';
/* Rollcall 管理台模块：设置页视图与模板（viewSettings / settingsTemplate）
 * 零构建链（go:embed 直接分发）。原生 ES 模块：index.html 仅加载入口 /app.js，其余模块通过显式 import 声明依赖。
 */

import { $, $$, ROLE_LABELS, TRAFFIC_MODES, bytes, clock, dur, emptyStateHTML, esc, isOwner, sectionActions, state, userRole } from './app-core.js';
import { adminApi, checkbox, field, selectField } from './app-admin.js';
import { THEME_DEFAULT_ACCENT, THEME_DEFAULT_ACCENT_DARK, doLogout, showLoginGate } from './app.js';

import { activateSettingsTab, capMatrixHTML, healthBody, positionSettingsTabs, startHealthTimer } from './app-settings-health.js';
import { bindSettingsEvents } from './app-settings-bind.js';
import { installInsecureFlag, timezoneLabel } from './app-settings-agent.js';
import { bindRolesUI, bindSAMLUI, bindSSOUI, bindTeamUI } from './app-team.js';
import { mountAdminThemePanel } from './app-admin-theme.js';

/* ---------------- 官方主题画廊缩略图（内联 SVG，无外部图片依赖） ----------------
   服务端只下发经校验的 #rgb/#rrggbb 色值与 Npx 圆角；这里再做一次白名单校验，
   用主题色板画出「浅色 | 深色」两半状态页缩略图。未知值回退到内置令牌色。 */
function themeSwatch(v, fallback) {
  return (typeof v === 'string' && /^#(?:[0-9a-fA-F]{3}|[0-9a-fA-F]{6})$/.test(v)) ? v : fallback;
}
function themeThumb(palette, label) {
  const l = (palette && palette.light) || {};
  const d = (palette && palette.dark) || {};
  const L = {
    bg: themeSwatch(l.bg, '#f5f6f8'), panel: themeSwatch(l.panel, '#ffffff'), line: themeSwatch(l.line, '#e4e7ec'),
    fg: themeSwatch(l.fg, '#111827'), fg2: themeSwatch(l.fg2, '#4b5563'), accent: themeSwatch(l.accent, '#2f5d8a'),
    ok: themeSwatch(l.ok, '#15803d'), warn: themeSwatch(l.warn, '#b45309'), crit: themeSwatch(l.crit, '#b91c1c'),
  };
  const D = {
    bg: themeSwatch(d.bg, '#0d1117'), panel: themeSwatch(d.panel, '#141a22'), line: themeSwatch(d.line, '#232c38'),
    fg: themeSwatch(d.fg, '#e6edf3'), fg2: themeSwatch(d.fg2, '#9ba7b4'), accent: themeSwatch(d.accent, '#6ea8d8'),
    ok: themeSwatch(d.ok, '#3fb950'), warn: themeSwatch(d.warn, '#d29922'), crit: themeSwatch(d.crit, '#f85149'),
  };
  const half = (p, shift) => `<g transform="translate(${shift},2)">
      <rect x="0" y="0" width="116" height="116" rx="9" fill="${p.bg}"/>
      <rect x="7" y="8" width="102" height="16" rx="5" fill="${p.panel}" stroke="${p.line}"/>
      <circle cx="15" cy="16" r="4" fill="${p.accent}"/>
      <rect x="23" y="13" width="34" height="3" rx="1.5" fill="${p.fg}"/>
      <rect x="23" y="18" width="22" height="2.5" rx="1.25" fill="${p.fg2}"/>
      <rect x="86" y="11" width="18" height="8" rx="4" fill="${p.accent}"/>
      <rect x="7" y="30" width="102" height="30" rx="6" fill="${p.panel}" stroke="${p.line}"/>
      <circle cx="18" cy="45" r="5" fill="${p.ok}"/>
      <rect x="27" y="39" width="44" height="4" rx="2" fill="${p.fg}"/>
      <rect x="27" y="47" width="30" height="3" rx="1.5" fill="${p.fg2}"/>
      <rect x="80" y="40" width="22" height="12" rx="4" fill="${p.accent}"/>
      <rect x="7" y="66" width="49" height="42" rx="5" fill="${p.panel}" stroke="${p.line}"/>
      <circle cx="15" cy="75" r="3" fill="${p.ok}"/>
      <rect x="21" y="72" width="24" height="3.5" rx="1.5" fill="${p.fg}"/>
      <rect x="12" y="83" width="38" height="4" rx="2" fill="${p.line}"/>
      <rect x="12" y="83" width="24" height="4" rx="2" fill="${p.accent}"/>
      <rect x="12" y="92" width="38" height="4" rx="2" fill="${p.line}"/>
      <rect x="12" y="92" width="30" height="4" rx="2" fill="${p.warn}"/>
      <rect x="60" y="66" width="49" height="42" rx="5" fill="${p.panel}" stroke="${p.line}"/>
      <circle cx="68" cy="75" r="3" fill="${p.warn}"/>
      <rect x="74" y="72" width="24" height="3.5" rx="1.5" fill="${p.fg}"/>
      <rect x="65" y="83" width="38" height="4" rx="2" fill="${p.line}"/>
      <rect x="65" y="83" width="18" height="4" rx="2" fill="${p.crit}"/>
      <rect x="65" y="92" width="38" height="4" rx="2" fill="${p.line}"/>
      <rect x="65" y="92" width="28" height="4" rx="2" fill="${p.ok}"/>
    </g>`;
  return `<svg viewBox="0 0 240 120" width="100%" role="img" aria-label="${esc(label || '主题缩略图')}" data-s="display:block;width:100%;height:auto;border-radius:10px;border:1px solid var(--line);background:var(--panel-2)">
    <rect width="240" height="120" rx="10" fill="${L.bg}"/>
    ${half(L, 2)}${half(D, 122)}
  </svg>`;
}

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
  let team = { items: [], roles: [], max: 50 };
  const owner = isOwner();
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
    $('#view').innerHTML = `${tr("\n      <div class=\"panel panel-pad\">\n        <div data-s=\"color:var(--crit);font-weight:600;font-size:13px;margin-bottom:4px\">管理接口不可用</div>\n        <div data-s=\"font-size:12px;color:var(--fg-2)\">")}${esc(loadErr)}${tr("</div>\n        <div class=\"form-actions\" data-s=\"margin-top:14px\">\n          <button class=\"btn\" id=\"retryBtn\">重新加载</button>\n          <button class=\"btn danger\" id=\"logoutBtn\">退出登录</button>\n        </div>\n      </div>")}`;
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
    pending: ['warn', tr("待投递")], failed: ['crit', tr("失败")],
    suppressed: ['mute', tr("已拦截")], sent: ['ok', tr("已送达")],
  };
  const account = state.user || {};
  const accountName = account.username || 'admin';
  const accountEmail = account.email || tr("未设置邮箱");
  const accountInitial = accountName.slice(0, 1).toUpperCase();
  const serverVersion = state.serverVersion || '';
  const panelBase = (state.panelLink || location.origin).replace(/\/+$/, '');
  const totpOn = String(account.totpEnabled) === 'true';
  // Passkey 清单：与 TOTP 一样在进入设置页时拉取，失败按空处理（不阻塞设置页）。
  // 仅主账号可用（团队成员不支持 Passkey，接口为 authOwner）。
  let passkeys = [];
  if (owner) {
    try {
      const pkResp = await adminApi('/api/admin/account/passkeys');
      passkeys = pkResp.passkeys || [];
    } catch (ex) { /* 列表失败不阻塞设置页 */ }
  }

  // 团队成员（仅主账号可读 / 可管理；成员管理接口为 authOwner）。
  if (owner) {
    try { team = await adminApi('/api/admin/users'); } catch (ex) { /* 列表失败不阻塞设置页 */ }
  }
  // 单点登录（OIDC / SSO）、SAML 与自定义角色配置：仅主账号可读写（接口为 authOwner）。
  let sso = null;
  let saml = null;
  let rolesCfg = null;
  if (owner) {
    try { sso = await adminApi('/api/admin/oidc'); } catch (ex) { /* 读取失败不阻塞设置页 */ }
    try { saml = await adminApi('/api/admin/saml'); } catch (ex) { /* 读取失败不阻塞设置页 */ }
    try { rolesCfg = await adminApi('/api/admin/roles'); } catch (ex) { /* 读取失败不阻塞设置页 */ }
  }
  const TEAM_ROLE_LABELS = Object.assign({ admin: tr("管理员"), operator: tr("运维"), viewer: tr("只读") }, (team && team.roleLabels) || {});
  const teamItems = (team && team.items) || [];
  const teamRows = teamItems.map((m) => `<tr>
      <td class="strong">${esc(m.username)}${(m.source === 'oidc' || m.source === 'saml') ? tr(" <span class=\"badge mute\" title=\"通过 SSO 绑定或自动开通\">SSO</span>") : ''}</td>
      <td>${esc(m.email || '—')}</td>
      <td><span class="badge ${m.role === 'admin' ? 'warn' : m.role === 'operator' ? 'ok' : (m.role === 'viewer' ? 'mute' : 'info')}">${esc(TEAM_ROLE_LABELS[m.role] || m.role)}</span></td>
      <td>${m.disabled ? tr("<span class=\"badge mute\">已禁用</span>") : tr("<span class=\"badge ok\">启用</span>")}${m.totpEnabled ? tr(" <span class=\"badge ok\" title=\"该成员已启用两步验证（TOTP）\">2FA</span>") : ''}${m.passkeyCount ? tr(" <span class=\"badge ok\" title=\"该成员已注册 Passkey 数量\">Passkey×") + Number(m.passkeyCount) + '</span>' : ''}</td>
      <td class="mono" data-s="font-size:11.5px">${esc(clock(m.createdAt))}</td>
      <td class="num"><div class="row-actions">
        <button class="btn tiny" type="button" data-team-edit="${esc(m.username)}${tr("\">编辑</button>\n        <button class=\"btn tiny\" type=\"button\" data-team-pwd=\"")}${esc(m.username)}${tr("\">重置密码</button>\n        <button class=\"btn tiny danger\" type=\"button\" data-team-del=\"")}${esc(m.username)}${tr("\">删除</button>\n      </div></td>\n    </tr>")}`).join('') || `<tr><td colspan="6" class="cell-empty">${emptyStateHTML(tr("还没有团队成员"), { hint: tr("只有主账号一人也能正常使用；新建成员后可分配管理员 / 运维 / 只读角色。") })}</td></tr>`;
  const tokenRows = tokens.map((tk) => `<tr>
    <td class="strong">${esc(tk.name)}</td>
    <td class="mono" data-s="font-size:11.5px">${esc(tk.prefix)}…</td>
    <td>${(tk.scopes || []).map((x) => `<span class="badge ${x === 'admin' ? 'warn' : 'mute'}">${esc(x)}</span>`).join(' ')}</td>
    <td class="${(tk.paths && tk.paths.length) ? 'mono' : ''}" data-s="font-size:11.5px">${(tk.paths && tk.paths.length) ? tk.paths.map((p) => esc(p)).join('<br>') : tr("<span class=\"text-faint\">全部</span>")}</td>
    <td class="${(Array.isArray(tk.ipAllowlist) && tk.ipAllowlist.length) ? 'mono' : ''}" data-s="font-size:11.5px;word-break:break-all">${(Array.isArray(tk.ipAllowlist) && tk.ipAllowlist.length) ? tk.ipAllowlist.map((p) => esc(p)).join('<br>') : tr("<span class=\"text-faint\">不限</span>")}</td>
    <td class="mono" data-s="font-size:11.5px">${clock(tk.createdAt)}</td>
    <td data-s="font-size:11.5px">${tk.expiresAt ? `<span class="mono">${clock(tk.expiresAt)}</span>` : tr("永不过期")}</td>
    <td data-s="font-size:11.5px">${tk.lastUsedAt
      ? `<span class="mono">${clock(tk.lastUsedAt)}</span>${tk.lastUsedIp ? `<br><span class="text-faint mono">${esc(tk.lastUsedIp)}</span>` : ''}`
      : tr("<span class=\"text-faint\">从未使用</span>")}</td>
    <td class="num"><button class="btn tiny danger" data-del-token="${esc(tk.id)}${tr("\">删除</button></td>\n  </tr>")}`).join('') || `${tr("<tr><td colspan=\"9\"><div class=\"empty\">尚未创建 API 令牌</div></td></tr>")}`;
  const packList = Array.isArray(themePacks.packs) ? themePacks.packs : [];
  const packOpts = [{ v: '', t: tr("内置（默认）") }].concat(
    packList.filter((p) => !p.error).map((p) => ({
      v: p.name,
      t: p.title && p.title !== p.name ? p.title + ' · ' + p.name : p.name,
    }))
  );
  const badPacks = packList.filter((p) => p.error);
  const themeDirHint = themePacks.dir || tr("<数据目录>/themes");
  const ab = autoBk || { enabled: false };
  const abLatest = (ab.files || [])[0];
  const upList = Array.isArray(upgrades.items) ? upgrades.items : [];
  const upState = { done: ['ok', tr("已完成")], pending: ['warn', tr("待升级")], missing: ['mute', tr("已删除")] };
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
          ? tr("<span class=\"text-faint\" data-s=\"font-size:11px\">已完成</span>")
          : `<button class="btn tiny" data-node-agent="${esc(t.id)}${tr("\">接入命令</button>")}`}</td>
      </tr>`;
    }).join('') || `${tr("<tr><td colspan=\"4\"><div class=\"empty\">清单为空</div></td></tr>")}`;
    return `${tr("<div class=\"panel panel-pad\" data-s=\"margin-bottom:10px\">\n      <div class=\"panel-head\">\n        <span class=\"panel-title\">目标 ")}${esc(b.targetVersion || '—')}
          <span class="badge ${pct === 100 ? 'ok' : 'warn'}">${b.done}/${b.total}${tr(" 完成</span>\n          ")}${b.note ? `<span class="field-hint" data-s="margin-left:8px">${esc(b.note)}</span>` : ''}
        </span>
        <button class="btn tiny danger" data-upgrade-del="${esc(b.id)}${tr("\">删除</button>\n      </div>\n      <div class=\"meter\" data-s=\"margin:8px 0 4px\"><i data-s=\"width:")}${pct}%;background:${pct === 100 ? 'var(--ok)' : 'var(--warn)'}${tr("\"></i></div>\n      <div class=\"field-hint\" data-s=\"margin-bottom:10px\">创建于 ")}${esc(clock(b.createdAt))} · ${b.total}${tr(" 台 · 按各节点最近上报的 Agent 版本推导进度</div>\n      <details>\n        <summary class=\"sum\">查看节点明细</summary>\n        <div class=\"table-wrap\" data-s=\"margin-top:8px\"><table class=\"maint-table\" data-page-size=\"10\">\n          <thead><tr><th>节点</th><th>创建时版本</th><th>当前版本</th><th>状态</th><th>操作</th></tr></thead>\n          <tbody>")}${rows}</tbody>
        </table></div>
      </details>
    </div>`;
  }).join('') || `${tr("<div class=\"empty\" data-s=\"padding:18px\">还没有升级批次。升级时先建一份清单，节点上报新版本后会自动标记完成。</div>")}`;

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
        <span class="mono" data-s="font-size:11.5px">${bytes(e.bytes)} · ${e.files}${tr(" 个文件</span>\n      </span>\n    </div>")}`;
  }).join('') || tr("<div class=\"empty\">数据目录为空或不可读</div>");
  const histNodeRows = (stgHist.nodes || []).map((n) => `<tr>
      <td class="strong">${esc(n.name)}</td>
      <td class="num mono">${(n.points && n.points['1m']) || 0}</td>
      <td class="num mono">${(n.points && n.points['5m']) || 0}</td>
      <td class="num mono">${(n.points && n.points['1h']) || 0}</td>
    </tr>`).join('') || `${tr("<tr><td colspan=\"4\"><div class=\"empty\">暂无历史数据</div></td></tr>")}`;

  // 页签状态：URL ?tab= 优先（可分享/刷新定位），其次记住上次所在页签，默认「实例状态」。
  const SETTINGS_TABS = ['health', 'nodes', 'monitor', 'webhooks', 'account', 'appearance', 'storage'];
  let tabId = new URLSearchParams(location.hash.split('?')[1] || '').get('tab') || '';
  if (!SETTINGS_TABS.includes(tabId)) {
    try { tabId = localStorage.getItem('rollcall.settings.tab') || ''; } catch (_) { /* 隐私模式忽略 */ }
  }
  if (!SETTINGS_TABS.includes(tabId)) tabId = 'health';

  $('#view').innerHTML = settingsTemplate({ nodes, services, cfg, chans, defs, themeCfg, themePacks, queue, health, upgrades, storage, repSec, t, w, hourOpts, quietStart, quietEnd, qJobs, qStats, qBadge, account, accountName, accountEmail, accountInitial, serverVersion, panelBase, totpOn, passkeys, tokenRows, packOpts, badPacks, themeDirHint, ab, abLatest, remoteBk, upgradeCards, stg, stgTotal, stgTotals, stgDays, stgAudit, storageBars, histNodeRows, tabId, teamRows, owner, teamMax: (team && team.max) || 50, sso, saml, rolesCfg });

  // 实例健康轮询：每次进入设置页重置定时器，避免离开后堆积多个 interval。
  startHealthTimer();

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
  mountAdminThemePanel();
  if (owner) {
    bindTeamUI(teamItems, (team && team.customRoles) || []);
    bindSSOUI();
    bindSAMLUI();
    bindRolesUI();
  }
}

// ssoSectionHTML 渲染「单点登录（OIDC / SSO）」配置区块（仅主账号可见；
// 字段与 PUT /api/admin/oidc 的合并语义对应，Client Secret 永不回显）。
function ssoSectionHTML(sso) {
  const c = sso || {};
  const roles = Array.isArray(c.roles) && c.roles.length ? c.roles : ['admin', 'operator', 'viewer'];
  const roleOpts = roles.map((r) => ({ v: r, t: (ROLE_LABELS[r] || r) + '（' + r + '）' }));
  const curRole = c.defaultRole || 'viewer';
  const scopes = Array.isArray(c.scopes) && c.scopes.length ? c.scopes : ['openid', 'profile', 'email'];
  const domains = Array.isArray(c.allowedDomains) ? c.allowedDomains : [];
  const redirectUri = c.redirectUri || (location.origin + '/api/auth/oidc/callback');
  return `${tr("<section class=\"section\" id=\"ssoSection\">\n      <div class=\"section-head\">\n        <h2 class=\"section-title\">单点登录（OIDC / SSO）</h2>\n        ")}${sectionActions(tr("用外部 OpenID Connect 身份提供方（Keycloak / Authentik / Dex 等）登录；按已绑定主体、已验证邮箱或用户名映射团队成员，可自动开通"), `<span class="badge ${c.enabled ? 'ok' : 'mute'}">${c.enabled ? tr("SSO 已启用") : tr("SSO 未启用")}</span>`)}${tr("\n      </div>\n      <form id=\"ssoForm\" class=\"form-stack\">\n        <div class=\"grid-2\">\n          <label class=\"field\">\n            <span class=\"field-label\">Issuer 地址</span>\n            <input type=\"text\" name=\"ssoIssuer\" value=\"")}${esc(c.issuer || '')}${tr("\" placeholder=\"https://idp.example.com/realms/main\" autocomplete=\"off\" spellcheck=\"false\">\n            <span class=\"field-hint\">提供方的 Issuer（会请求 &lt;Issuer&gt;/.well-known/openid-configuration）；仅支持 HTTPS，本机回环地址可用 HTTP 调试</span>\n          </label>\n          <label class=\"field\">\n            <span class=\"field-label\">Client ID</span>\n            <input type=\"text\" name=\"ssoClientId\" value=\"")}${esc(c.clientId || '')}${tr("\" placeholder=\"rollcall\" autocomplete=\"off\" spellcheck=\"false\">\n            <span class=\"field-hint\">在提供方应用里登记的回调地址：<code>")}${esc(redirectUri)}</code></span>
          </label>
        </div>
        <div class="grid-2">
          <label class="field">
            <span class="field-label">Client Secret${c.clientSecretSet ? tr("（已保存，留空保持不变）") : tr("（可选，公共客户端留空）")}</span>
            <input type="password" name="ssoClientSecret" value="" placeholder="${c.clientSecretSet ? tr("••••••••（留空不修改）") : tr("客户端密钥")}" autocomplete="new-password">
            ${c.clientSecretSet ? tr("<label class=\"check\" data-s=\"margin-top:6px\"><input type=\"checkbox\" name=\"ssoClearSecret\"><span>清除已保存的密钥（改用 PKCE 公共客户端）</span></label>") : ''}${tr("\n          </label>\n          <label class=\"field\">\n            <span class=\"field-label\">登录按钮文案</span>\n            <input type=\"text\" name=\"ssoButtonLabel\" maxlength=\"40\" value=\"")}${esc(c.buttonLabel || tr("使用 SSO 登录"))}${tr("\" autocomplete=\"off\">\n            <span class=\"field-hint\">显示在登录页 SSO 按钮上的文字（最多 40 字符）</span>\n          </label>\n        </div>\n        <div class=\"grid-2\">\n          <label class=\"field\">\n            <span class=\"field-label\">Scopes</span>\n            <input type=\"text\" name=\"ssoScopes\" value=\"")}${esc(scopes.join(' '))}${tr("\" autocomplete=\"off\" spellcheck=\"false\">\n            <span class=\"field-hint\">空格或逗号分隔；必须包含 openid（服务端会自动补齐并置首）</span>\n          </label>\n          <label class=\"field\">\n            <span class=\"field-label\">允许的邮箱域名（可选）</span>\n            <textarea name=\"ssoDomains\" rows=\"2\" placeholder=\"example.com\">")}${esc(domains.join('\n'))}${tr("</textarea>\n            <span class=\"field-hint\">每行一个；填写后只允许「已验证」邮箱属于这些域名的用户登录</span>\n          </label>\n        </div>\n        <div class=\"grid-2\">\n          <div class=\"field\">\n            <span class=\"field-label\">自动开通与默认角色</span>\n            <label class=\"check\"><input type=\"checkbox\" name=\"ssoAutoProvision\" ")}${c.autoProvision ? 'checked' : ''}${tr("><span>首次 SSO 登录且没有匹配成员时，自动创建团队成员（需要邮箱声明）</span></label>\n            <div data-s=\"margin-top:8px\">")}${selectField(tr("自动开通成员的默认角色"), 'ssoDefaultRole', curRole, roleOpts)}${tr("</div>\n          </div>\n          <div class=\"field\">\n            <span class=\"field-label\">登录开关</span>\n            <label class=\"check\"><input type=\"checkbox\" name=\"ssoEnabled\" ")}${c.enabled ? 'checked' : ''}${tr("><span>启用 SSO 登录（登录页显示 SSO 按钮；关闭后不影响密码登录）</span></label>\n            <p class=\"field-hint\">SSO 自动开通的成员没有可用密码，只能走 SSO 登录；主账号按已验证邮箱匹配。修改配置后请先「保存」再「测试连接」。</p>\n          </div>\n        </div>\n        <label class=\"field\">\n          <span class=\"field-label\">额外租户身份源（每行一个，可选）</span>\n          <textarea name=\"ssoProviders\" rows=\"3\" spellcheck=\"false\" placeholder=\"tenant-b | 租户 B | https://idp2.example.com | client-b | 密钥（留空保持不变） | operator | tenant-b.example | true\">")}${esc((Array.isArray(c.providers) ? c.providers : []).map((p) => [p.id, p.name || '', p.issuer || '', p.clientId || '', '', p.defaultRole || 'viewer', (p.allowedDomains || []).join(','), p.enabled ? 'true' : 'false'].join(' | ')).join('\n'))}${tr("</textarea>\n          <span class=\"field-hint\">格式：<code>id | 名称 | Issuer | ClientID | ClientSecret | 默认角色 | 邮箱域名(逗号分隔) | true/false</code>；每个身份源对应一个组织/租户，登录页会显示各自的登录按钮，主体按租户隔离。</span>\n        </label>\n        <div class=\"form-actions\" data-s=\"justify-content:space-between\">\n          <span id=\"ssoStatus\" class=\"field-hint\" role=\"status\"></span>\n          <span data-s=\"display:flex;gap:8px\">\n            <button class=\"btn\" id=\"ssoTestBtn\" type=\"button\">测试连接</button>\n            <button class=\"btn primary\" type=\"submit\">保存 SSO 配置</button>\n          </span>\n        </div>\n      </form>\n    </section>")}`;
}

// samlSectionHTML 渲染 SAML 2.0 SSO 配置区块（仅主账号可见；证书只回显是否已设置）。
function samlSectionHTML(saml) {
  const c = saml || {};
  const roles = Array.isArray(c.roles) && c.roles.length ? c.roles : ['admin', 'operator', 'viewer'];
  const roleOpts = roles.map((r) => ({ v: r, t: (ROLE_LABELS[r] || r) + '（' + r + '）' }));
  const curRole = c.defaultRole || 'viewer';
  const domains = Array.isArray(c.allowedDomains) ? c.allowedDomains : [];
  return `${tr("<section class=\"section\" id=\"samlSection\">\n      <div class=\"section-head\">\n        <h2 class=\"section-title\">SAML 2.0 单点登录</h2>\n        ")}${sectionActions(tr("对接企业 IdP（ADFS / Keycloak / Azure AD / Okta 等）的 SAML 2.0 Web SSO：HTTP-Redirect 发起 AuthnRequest，HTTP-POST 回调校验 XML 签名断言，断言 ID 一次性防重放"), `<span class="badge ${c.enabled ? 'ok' : 'mute'}">${c.enabled ? tr("SAML 已启用") : tr("SAML 未启用")}</span>`)}
      </div>
      <form id="samlForm" class="form-stack">
        <div class="grid-2">
          <label class="field">
            <span class="field-label">IdP Entity ID</span>
            <input type="text" name="samlIdpEntityId" value="${esc(c.idpEntityId || '')}${tr("\" placeholder=\"https://idp.example.com/saml\" autocomplete=\"off\" spellcheck=\"false\">\n            <span class=\"field-hint\">提供方元数据里的 entityID，回调时校验断言 Issuer 必须与它一致</span>\n          </label>\n          <label class=\"field\">\n            <span class=\"field-label\">IdP SSO URL（HTTP-Redirect 绑定）</span>\n            <input type=\"text\" name=\"samlIdpSsoUrl\" value=\"")}${esc(c.idpSsoUrl || '')}${tr("\" placeholder=\"https://idp.example.com/sso/saml\" autocomplete=\"off\" spellcheck=\"false\">\n            <span class=\"field-hint\">仅支持 HTTPS（本机回环可用 HTTP）；AuthnRequest 会 302 跳转到这里</span>\n          </label>\n        </div>\n        <div class=\"grid-2\">\n          <label class=\"field\">\n            <span class=\"field-label\">SP Entity ID（可选，默认取面板地址）</span>\n            <input type=\"text\" name=\"samlSpEntityId\" value=\"")}${esc(c.spEntityId || '')}" placeholder="${esc(c.defaultSpId || 'https://panel.example.com')}${tr("\" autocomplete=\"off\" spellcheck=\"false\">\n            <span class=\"field-hint\">在 IdP 侧登记的本服务标识；断言的 Audience 必须包含它。ACS 回调地址：<code>")}${esc(c.acsUrl || '')}${tr("</code></span>\n          </label>\n          <label class=\"field\">\n            <span class=\"field-label\">登录按钮文案</span>\n            <input type=\"text\" name=\"samlButtonLabel\" maxlength=\"40\" value=\"")}${esc(c.buttonLabel || tr("使用 SAML SSO 登录"))}${tr("\" autocomplete=\"off\">\n          </label>\n        </div>\n        <label class=\"field\">\n          <span class=\"field-label\">IdP 签名证书（PEM 或 base64 DER")}${c.idpCertSet ? tr("，已保存，留空保持不变") : ''}）</span>
          <textarea name="samlIdpCert" rows="3" spellcheck="false" placeholder="${c.idpCertSet ? tr("••••••••（留空不修改已保存的证书）") : '-----BEGIN CERTIFICATE-----'}"></textarea>
          ${c.idpCertSet ? `${tr("<label class=\"check\" data-s=\"margin-top:6px\"><input type=\"checkbox\" name=\"samlClearCert\"><span>清除已保存的证书</span></label>")}` : ''}${tr("\n          <span class=\"field-hint\">用于校验 SAMLResponse 的 XML 数字签名（RSA / ECDSA）；不接受未签名或签名证书不匹配的断言</span>\n        </label>\n        <div class=\"grid-2\">\n          <div class=\"field\">\n            <span class=\"field-label\">自动开通与默认角色</span>\n            <label class=\"check\"><input type=\"checkbox\" name=\"samlAutoProvision\" ")}${c.autoProvision ? 'checked' : ''}${tr("><span>首次 SAML 登录且没有匹配成员时，自动创建团队成员（需要邮箱属性）</span></label>\n            <div data-s=\"margin-top:8px\">")}${selectField(tr("自动开通成员的默认角色"), 'samlDefaultRole', curRole, roleOpts)}${tr("</div>\n          </div>\n          <div class=\"field\">\n            <span class=\"field-label\">允许的邮箱域名（可选）</span>\n            <textarea name=\"samlDomains\" rows=\"2\" placeholder=\"example.com\">")}${esc(domains.join('\n'))}${tr("</textarea>\n            <span class=\"field-hint\">每行一个；填写后只允许这些域名的邮箱登录</span>\n          </div>\n        </div>\n        <div class=\"grid-2\">\n          <div class=\"field\">\n            <span class=\"field-label\">登录开关</span>\n            <label class=\"check\"><input type=\"checkbox\" name=\"samlEnabled\" ")}${c.enabled ? 'checked' : ''}${tr("><span>启用 SAML SSO 登录（登录页显示 SAML 按钮；关闭后不影响密码登录）</span></label>\n          </div>\n          <div class=\"field\">\n            <span class=\"field-label\">属性映射</span>\n            <p class=\"field-hint\">NameID / 属性 <code>email</code> / <code>mail</code> 作为邮箱；<code>username</code> / <code>uid</code> / <code>preferred_username</code> 作为用户名候选；成员主体按 <code>IdP Entity ID + NameID</code> 绑定。</p>\n          </div>\n        </div>\n        <div class=\"form-actions\" data-s=\"justify-content:space-between\">\n          <span id=\"samlStatus\" class=\"field-hint\" role=\"status\"></span>\n          <span data-s=\"display:flex;gap:8px\">\n            <button class=\"btn\" id=\"samlTestBtn\" type=\"button\">检查配置</button>\n            <button class=\"btn primary\" type=\"submit\">保存 SAML 配置</button>\n          </span>\n        </div>\n      </form>\n    </section>")}`;
}

// rolesSectionHTML 渲染自定义角色定义区块（每行：名称 | 显示名 | 权限）。
function rolesSectionHTML(rolesData) {
  const d = rolesData || {};
  const items = Array.isArray(d.items) ? d.items : [];
  const lines = items.map((r) => [r.name, r.label || '', (r.permissions || []).join(',')].join(' | ')).join('\n');
  return `${tr("<section class=\"section\" id=\"rolesSection\">\n      <div class=\"section-head\">\n        <h2 class=\"section-title\">自定义角色</h2>\n        ")}${sectionActions(tr("在内置的 admin / operator / viewer 之外定义角色：权限按 operate（运维级）、manage（管理级）、users（用户级，等同主账号管理 API）三档粗粒度授予；读权限对所有已登录成员隐含"), `<span class="badge ${items.length ? 'ok' : 'mute'}">${items.length ? items.length + tr(" 个自定义角色") : tr("未定义自定义角色")}</span>`)}${tr("\n      </div>\n      <form id=\"rolesForm\" class=\"form-stack\">\n        <label class=\"field\">\n          <span class=\"field-label\">角色列表（每行一个）</span>\n          <textarea name=\"rolesLines\" rows=\"3\" spellcheck=\"false\" placeholder=\"auditor | 审计员 | operate\">")}${esc(lines)}${tr("</textarea>\n          <span class=\"field-hint\">格式：<code>名称(2–24 位小写字母/数字/-/_) | 显示名 | 权限(逗号分隔: operate,manage,users)</code>；仍被成员使用的角色不能删除（请先调整成员角色）。内置角色：admin（manage,operate）、operator（operate）、viewer（只读）。</span>\n        </label>\n        <div class=\"form-actions\" data-s=\"justify-content:space-between\">\n          <span id=\"rolesStatus\" class=\"field-hint\" role=\"status\"></span>\n          <button class=\"btn primary\" type=\"submit\">保存角色定义</button>\n        </div>\n      </form>\n    </section>")}`;
}

function settingsTemplate({ nodes, services, cfg, chans, defs, themeCfg, themePacks, queue, health, upgrades, storage, repSec, t, w, hourOpts, quietStart, quietEnd, qJobs, qStats, qBadge, account, accountName, accountEmail, accountInitial, serverVersion, panelBase, totpOn, passkeys, tokenRows, packOpts, badPacks, themeDirHint, ab, abLatest, remoteBk, upgradeCards, stg, stgTotal, stgTotals, stgDays, stgAudit, storageBars, histNodeRows, tabId, teamRows = '', owner = true, teamMax = 50, sso = null, saml = null, rolesCfg = null }) {
  const rb = remoteBk || { config: {}, status: {}, autoBackup: false };
  const rbCfg = rb.config || {};
  const rbStatus = rb.status || {};
  const rbOn = !!rbCfg.enabled && !!rbCfg.kind;
  const rbAuto = !!rb.autoBackup;
  const rbKindNow = rbCfg.kind || '';
  /* 官方主题画廊：内置数据来自 GET /api/admin/theme-packs 的 gallery 字段。 */
  const galleryList = Array.isArray(themePacks.gallery) ? themePacks.gallery : [];
  const galleryWarning = themePacks.galleryWarning || '';
  const galleryCards = galleryList.map((g) => {
    const gname = String(g.name || '');
    const gtitle = String(g.title || gname);
    const gactive = !!g.active;
    const ginstalled = !!g.installed;
    const gupdate = !!g.updateAvailable;
    const gbadges = [];
    if (gactive) gbadges.push(`<span class="badge ok">${tr("使用中")}</span>`);
    else if (ginstalled) gbadges.push(`<span class="badge info">${tr("已安装")}</span>`);
    else gbadges.push(`<span class="badge mute">${tr("未安装")}</span>`);
    if (gupdate) gbadges.push(`<span class="badge warn">${tr("有更新")}</span>`);
    const gactions = [`<button class="btn tiny" type="button" data-theme-preview="${esc(gname)}" data-theme-title="${esc(gtitle)}">${tr("预览")}</button>`];
    if (!ginstalled) {
      gactions.push(`<button class="btn tiny primary" type="button" data-theme-install="${esc(gname)}" data-theme-install-apply="1">${tr("安装并应用")}</button>`);
      gactions.push(`<button class="btn tiny" type="button" data-theme-install="${esc(gname)}" data-theme-install-apply="0">${tr("仅安装")}</button>`);
    } else {
      if (!gactive) gactions.push(`<button class="btn tiny primary" type="button" data-theme-apply="${esc(gname)}">${tr("应用")}</button>`);
      gactions.push(`<button class="btn tiny" type="button" data-theme-reinstall="${esc(gname)}" data-theme-title="${esc(gtitle)}">${gupdate ? tr("更新") : tr("重新安装")}</button>`);
    }
    const gmeta = [g.version ? 'v' + g.version : '', g.author ? esc(g.author) : '', g.hasJs ? tr("含示例脚本") : ''].filter(Boolean).join(' · ');
    return `<div class="panel panel-pad" data-s="padding:12px;display:flex;flex-direction:column;gap:9px;min-width:0" data-theme-card="${esc(gname)}">
      ${themeThumb(g.palette, gtitle)}
      <div data-s="display:flex;align-items:center;gap:6px;flex-wrap:wrap;min-width:0">
        <span class="strong" data-s="font-size:13px">${esc(gtitle)}</span>
        <span class="badge mute mono" data-s="font-size:10.5px">${esc(gname)}</span>
      </div>
      <div data-s="display:flex;align-items:center;gap:6px;flex-wrap:wrap">${gbadges.join('')}</div>
      <div class="field-hint" data-s="flex:1;min-height:34px">${esc(g.description || '')}</div>
      <div class="field-hint" data-s="display:flex;justify-content:space-between;gap:8px;flex-wrap:wrap">
        <span>${gmeta}</span>
        ${g.installedVersion ? `<span>${tr("已安装版本")} v${esc(g.installedVersion)}</span>` : ''}
      </div>
      <div data-s="display:flex;gap:6px;flex-wrap:wrap">${gactions.join('')}</div>
    </div>`;
  }).join('');
  return `${tr("\n    <nav class=\"settings-tabs\" id=\"settingsTabs\" role=\"tablist\" aria-label=\"设置分类\">\n      <button type=\"button\" role=\"tab\" id=\"stab-health\" aria-controls=\"tp-health\" aria-selected=\"")}${tabId === 'health'}" tabindex="${tabId === 'health' ? 0 : -1}" class="settings-tab${tabId === 'health' ? ' active' : ''}${tr("\" data-tab=\"health\">实例状态</button>\n      <button type=\"button\" role=\"tab\" id=\"stab-nodes\" aria-controls=\"tp-nodes\" aria-selected=\"")}${tabId === 'nodes'}" tabindex="${tabId === 'nodes' ? 0 : -1}" class="settings-tab${tabId === 'nodes' ? ' active' : ''}${tr("\" data-tab=\"nodes\">节点管理</button>\n      <button type=\"button\" role=\"tab\" id=\"stab-monitor\" aria-controls=\"tp-monitor\" aria-selected=\"")}${tabId === 'monitor'}" tabindex="${tabId === 'monitor' ? 0 : -1}" class="settings-tab${tabId === 'monitor' ? ' active' : ''}${tr("\" data-tab=\"monitor\">监控告警</button>\n      <button type=\"button\" role=\"tab\" id=\"stab-webhooks\" aria-controls=\"tp-webhooks\" aria-selected=\"")}${tabId === 'webhooks'}" tabindex="${tabId === 'webhooks' ? 0 : -1}" class="settings-tab${tabId === 'webhooks' ? ' active' : ''}${tr("\" data-tab=\"webhooks\">事件订阅</button>\n      <button type=\"button\" role=\"tab\" id=\"stab-account\" aria-controls=\"tp-account\" aria-selected=\"")}${tabId === 'account'}" tabindex="${tabId === 'account' ? 0 : -1}" class="settings-tab${tabId === 'account' ? ' active' : ''}${tr("\" data-tab=\"account\">账号安全</button>\n      <button type=\"button\" role=\"tab\" id=\"stab-appearance\" aria-controls=\"tp-appearance\" aria-selected=\"")}${tabId === 'appearance'}" tabindex="${tabId === 'appearance' ? 0 : -1}" class="settings-tab${tabId === 'appearance' ? ' active' : ''}${tr("\" data-tab=\"appearance\">外观主题</button>\n      <button type=\"button\" role=\"tab\" id=\"stab-storage\" aria-controls=\"tp-storage\" aria-selected=\"")}${tabId === 'storage'}" tabindex="${tabId === 'storage' ? 0 : -1}" class="settings-tab${tabId === 'storage' ? ' active' : ''}${tr("\" data-tab=\"storage\">存储备份</button>\n    </nav>\n    <div class=\"tab-page")}${tabId === 'health' ? ' active' : ''}${tr("\" data-tp=\"health\" id=\"tp-health\" role=\"tabpanel\" aria-labelledby=\"stab-health\">\n    <section class=\"section\">\n      <div class=\"section-head\">\n        <h2 class=\"section-title\">实例健康</h2>\n        <span class=\"section-meta\">运行状态与快照成本 · 每 5 秒刷新</span>\n      </div>\n      <div class=\"panel panel-pad\" id=\"healthBody\">")}${healthBody(health)}</div>
      <div id="ucSlot"></div>
    </section>
    ${capMatrixHTML()}
    </div>

    <div class="tab-page${tabId === 'nodes' ? ' active' : ''}${tr("\" data-tp=\"nodes\" id=\"tp-nodes\" role=\"tabpanel\" aria-labelledby=\"stab-nodes\">\n    <section class=\"section\">\n      <div class=\"section-head\">\n        <h2 class=\"section-title\">节点管理</h2>\n        <span class=\"section-meta\">")}${nodes.length}${tr(" 台")}${serverVersion ? tr(" · 控制端 ") + esc(serverVersion) : ''}${tr("</span>\n      </div>\n      <div class=\"table-wrap\" data-s=\"margin-bottom:12px\"><table class=\"settings-nodes-table\" data-page-size=\"10\">\n        <thead><tr><th>名称</th><th>服务商</th><th>位置</th><th>分组</th><th>到期</th><th title=\"节点上报的 Agent 版本\">Agent</th><th class=\"num\">操作</th></tr></thead>\n        <tbody>")}${nodes.map((n) => `<tr>
          <td class="strong">${esc(n.name)}</td>
          <td>${esc(n.provider || '—')}</td>
          <td>${esc(n.region || '—')}</td>
          <td>${esc(n.group || '—')}</td>
          <td class="mono">${esc(n.expireAt || '—')}</td>
          <td>${n.agentVersion
            ? `<span class="mono">${esc(n.agentVersion)}</span>${n.agentOutdated ? `${tr(" <span class=\"badge warn\" title=\"低于控制端 ")}${esc(serverVersion)}${tr("\">可升级</span>")}` : ''}`
            : '<span data-s="color:var(--fg-3)">—</span>'}</td>
          <td class="num"><button class="btn tiny" data-agent-node="${esc(n.id)}${tr("\">接入</button>\n            <button class=\"btn tiny\" data-edit-node=\"")}${esc(n.id)}${tr("\">编辑</button>\n            <button class=\"btn tiny danger\" data-del-node=\"")}${esc(n.id)}${tr("\">删除</button></td>\n        </tr>")}`).join('') || `${tr("<tr><td colspan=\"7\"><div class=\"empty\">暂无节点</div></td></tr>")}`}${tr("</tbody>\n      </table></div>\n      <p class=\"field-hint\" data-s=\"margin:0 0 12px\">\n        Agent 版本低于控制端时会标记「可升级」。在目标节点执行\n        <code>curl -fsSL ")}${esc(panelBase)}/agent/install.sh | sudo sh -s -- ${installInsecureFlag(panelBase)}${tr("--upgrade</code>\n        即可只替换二进制、保留现有配置（需服务端启用 <code>-agent-dir</code>）。\n      </p>\n      <details class=\"panel panel-pad\">\n        <summary class=\"sum\">⚙ 面板对外地址（域名反代）</summary>\n        <p class=\"field-hint\" data-s=\"margin:8px 0\">\n          用域名反代到 <code>ip:端口</code> 时填这里：<b>告警通知里的链接</b>与\n          <b>Agent 接入命令里的地址</b>都会用它。留空表示用当前浏览器访问的地址。\n          只支持站点根路径（<code>https://monitor.example.com</code>），不支持\n          <code>/rollcall/</code> 这类子路径部署。\n        </p>\n        <form id=\"panelLinkForm\" class=\"form-grid\">\n          <label class=\"field\">\n            <span class=\"field-label\">对外地址</span>\n            <input type=\"text\" name=\"link\" value=\"")}${esc(state.panelLink || '')}${tr("\"\n              placeholder=\"https://monitor.example.com\" autocomplete=\"off\">\n            <span class=\"field-hint\">\n              生效前提：反代要传 <code>X-Forwarded-Proto</code>，且服务端用\n              <code>-trusted-proxies</code> 信任该代理地址；否则记不到真实客户端 IP，\n              登录 Cookie 也不会带 Secure。\n            </span>\n          </label>\n          <div class=\"form-actions\"><button class=\"btn primary\" type=\"submit\">保存地址</button></div>\n        </form>\n        <p class=\"field-hint\" id=\"panelLinkHint\" data-s=\"margin:6px 0 0\"></p>\n        <p class=\"field-hint\" data-s=\"margin:8px 0 0\">\n          服务器时区：<code>")}${esc(timezoneLabel())}${tr("</code>\n          —— 日报/周报的发送时刻、免打扰窗口、流量周期的每月起始日都按它算。\n          服务器（尤其容器）默认是 <code>UTC</code>：此时「每天 9 点」会在另一个时刻触发。\n          用启动参数 <code>-timezone Asia/Shanghai</code> 或环境变量 <code>TZ</code> 指定。\n        </p>\n      </details>\n      <details class=\"panel panel-pad\">\n        <summary class=\"sum\">⇪ 批量导入（迁移用）</summary>\n        <p class=\"field-hint\" data-s=\"margin:8px 0\">\n          一行一台，逗号或制表符分隔：<code>名称,服务商,地区,国家,分组</code>（后四项可留空）。\n          重名或格式不对的行会被跳过并逐行列出，不会打断整批。导入后每台都会生成一行接入命令。\n        </p>\n        <form id=\"nodeImportForm\">\n          <label class=\"field\">\n            <span class=\"field-label\">节点列表</span>\n            <textarea name=\"list\" rows=\"5\" placeholder=\"香港-01,腾讯云,香港,CN,prod\n东京-02,棉花云,东京,JP,prod\"></textarea>\n          </label>\n          <div class=\"form-actions\"><button class=\"btn primary\" type=\"submit\">导入并生成接入命令</button></div>\n        </form>\n      </details>\n      <details class=\"panel panel-pad\">\n        <summary class=\"sum\">＋ 新增节点</summary>\n        <form id=\"nodeForm\" class=\"form-grid\">\n          ")}${field(tr("名称"), 'name', '', { required: true, placeholder: tr("例如 prod-01"), hint: tr("会显示在公开状态页，勿填主机名/IP") })}
          ${field(tr("服务商"), 'provider', '', { placeholder: tr("棉花云 / 腾讯云 …") })}
          ${field(tr("位置"), 'region', '', { placeholder: tr("美国 / 香港 …") })}
          ${field(tr("国家代码"), 'country', '', { placeholder: 'US / JP / DE', hint: tr("两位 ISO 代码，用于公开页分布图") })}
          ${field(tr("分组"), 'group', '', { placeholder: 'prod / test' })}
          ${field(tr("到期日"), 'expireAt', '', { placeholder: '2027-06-01' })}
          ${field(tr("年付价"), 'price', '', { type: 'number', placeholder: '11.00' })}
          ${selectField(tr("币种"), 'currency', 'USD', [{ v: 'USD', t: 'USD ($)' }, { v: 'CNY', t: 'CNY (¥)' }])}
          ${field(tr("月度流量配额（GB）"), 'trafficQuotaGb', '', { type: 'number', placeholder: tr("0 = 不限制") })}
          ${field(tr("流量重置日"), 'trafficResetDay', '1', { type: 'number', hint: tr("每月 1–28 日") })}
          ${selectField(tr("流量计费口径"), 'trafficMode', 'sum', TRAFFIC_MODES.map((x) => ({ v: x.v, t: x.t })))}
          ${field(tr("备注"), 'note', '', { placeholder: tr("可选") })}
          ${field(tr("标签"), 'tags', '', { placeholder: tr("cn2, 高防"), hint: tr("逗号分隔，最多 8 个") })}
          ${field(tr("排序权重"), 'weight', '', { type: 'number', placeholder: '0' })}
          ${checkbox(tr("收藏（对比页优先展示）"), 'favorite', false)}${tr("\n          <div class=\"form-actions\"><button class=\"btn primary\" type=\"submit\">创建并获取令牌</button></div>\n        </form>\n      </details>\n    </section>\n\n    <section class=\"section\" id=\"agentUpgradesSection\">\n      <div class=\"section-head\">\n        <h2 class=\"section-title\">Agent 升级批次</h2>\n        ")}${sectionActions(tr("只记录清单与基线版本，不远程执行升级"), tr("<button class=\"btn sm primary\" id=\"upBatchAdd\">＋ 新建升级清单</button>"))}${tr("\n      </div>\n      <p class=\"section-note\">节点升级完成后会随下一次上报写入新版本，这里按「当前版本 ≠ 创建时版本」自动标记完成。控制端当前版本 ")}${esc(upgrades.serverVersion || serverVersion || '—')}。</p>
      <div id="upgradeList">${upgradeCards}</div>
    </section>
    </div>

    <div class="tab-page${tabId === 'monitor' ? ' active' : ''}${tr("\" data-tp=\"monitor\" id=\"tp-monitor\" role=\"tabpanel\" aria-labelledby=\"stab-monitor\">\n    <section class=\"section\">\n      <div class=\"section-head\">\n        <h2 class=\"section-title\">服务探测</h2>\n        ")}${sectionActions(`${services.length}${tr(" 个目标 · 与「服务」页共用同一份配置")}`, tr("<button class=\"btn sm primary\" id=\"settingsSvcAdd\">＋ 新增探测</button>"))}${tr("\n      </div>\n      <div class=\"table-wrap\"><table class=\"settings-services-table\" data-page-size=\"10\">\n        <thead><tr><th>状态</th><th>名称</th><th>类型</th><th>目标</th><th class=\"num\">间隔</th><th class=\"num\">操作</th></tr></thead>\n        <tbody>")}${services.map((s) => {
          const on = s.enabled !== false;
          return `<tr>
          <td><span class="dot ${on ? 'ok' : 'off'}"></span>${on ? '' : tr(" <span class=\"badge mute\">已停用</span>")}</td>
          <td class="strong">${esc(s.name)}</td>
          <td><span class="badge mute">${esc(s.type.toUpperCase())}</span></td>
          <td class="mono target-cell" title="${esc(s.target)}">${esc(s.target)}</td>
          <td class="num mono">${s.interval}s</td>
          <td class="num"><div class="row-actions">
            <button class="btn tiny" data-svc-setting-test="${esc(s.id)}${tr("\">检测</button>\n            <button class=\"btn tiny\" data-svc-setting-edit=\"")}${esc(s.id)}${tr("\">编辑</button>\n            <button class=\"btn tiny\" data-svc-setting-toggle=\"")}${esc(s.id)}">${on ? tr("停用") : tr("启用")}</button>
            <button class="btn tiny danger" data-del-svc="${esc(s.id)}${tr("\">删除</button>\n          </div></td>\n        </tr>")}`;
        }).join('') || `${tr("<tr><td colspan=\"6\"><div class=\"empty\">暂无探测目标</div></td></tr>")}`}${tr("</tbody>\n      </table></div>\n    </section>\n\n    <section class=\"section\">\n      <div class=\"section-head\">\n        <h2 class=\"section-title\">告警通知</h2>\n        <span class=\"section-meta\">")}${chans.length ? tr("已启用：") + chans.join(' / ') : tr("尚未配置通道")}${tr("</span>\n      </div>\n\n      <div class=\"panel panel-pad\" data-s=\"margin-bottom:12px\">\n        <div class=\"sub-title\" data-s=\"margin-bottom:10px\">基础</div>\n        <div class=\"form-grid\">\n          ")}${checkbox(tr("启用通知"), 'nEnabled', !!cfg.enabled)}
          ${selectField(tr("最低严重度"), 'nMinSeverity', cfg.minSeverity || 'warn',
            [{ v: 'info', t: tr("信息及以上") }, { v: 'warn', t: tr("警告及以上") }, { v: 'critical', t: tr("仅严重") }])}
          ${field(tr("重复提醒间隔（秒）"), 'nRepeat', cfg.repeatInterval || 0,
            { type: 'number', hint: tr("0 = 只通知一次，不重复") })}
          ${field(tr("离线宽限下限（秒）"), 'nOfflineGrace', cfg.offlineGraceSec || 0,
            { type: 'number', hint: tr("0 = 不干预；「节点失联」规则至少持续这么久才告警（规则设得更长以规则为准）") })}
          ${field(tr("未确认升级阈值（分钟）"), 'nEscalate', cfg.escalateMins || 0,
            { type: 'number', hint: tr("0 = 关闭；告警持续超过该分钟数仍未在面板确认时，追加一次升级提醒") })}
          ${selectField(tr("通知文案语言"), 'nLang', cfg.lang === 'en' ? 'en' : 'zh',
            [{ v: 'zh', t: tr("中文（默认）") }, { v: 'en', t: 'English' }])}${tr("\n        </div>\n        <div class=\"sub-title\" data-s=\"margin:16px 0 10px\">降噪、摘要与到期提醒</div>\n        <div class=\"form-grid\">\n          ")}${selectField(tr("免打扰开始"), 'quietStart', String(quietStart),
            [{ v: '-1', t: tr("关闭免打扰") }].concat(hourOpts))}
          ${selectField(tr("免打扰结束"), 'quietEnd', String(quietEnd), hourOpts)}
          ${field(tr("摘要聚合窗口（分钟）"), 'digestMins', cfg.digestMins || 0,
            { type: 'number', hint: tr("0 = 逐条发送；5–1440 内的告警合并为一条摘要") })}
          ${field(tr("到期提醒提前天数"), 'expiryDays', cfg.expiryDays == null ? 7 : cfg.expiryDays,
            { type: 'number', hint: tr("-1 关闭；0 表示仅到期当天提醒") })}${tr("\n        </div>\n        <label class=\"field\" data-s=\"margin-top:10px\">\n          <span class=\"field-label\">未确认升级渠道（可多选，留空 = 沿用规则自己的渠道）</span>\n          <select name=\"nEscalateChannels\" multiple size=\"3\">\n            ")}${(cfg.channels || []).map((c) => `<option value="${esc(c.id)}"${(cfg.escalateChannels || []).includes(c.id) ? ' selected' : ''}>${esc(c.name || c.type)}（${esc(c.type)}${c.enabled ? '' : tr("，已停用")}）</option>`).join('')}${tr("\n          </select>\n          <span class=\"field-hint\">仅在「未确认升级阈值」大于 0 时生效；留空表示升级提醒仍发到触发规则的通知渠道。已确认的告警不会再提醒或升级。</span>\n        </label>\n        <p class=\"field-hint\" data-s=\"margin:6px 0 0\">\n          免打扰期间严重告警与恢复通知仍会发送；普通告警延后到窗口结束。窗口跨午夜时（例如 22 → 7）自动按次日计算。\n        </p>\n        <div class=\"sub-title\" data-s=\"margin:16px 0 10px\">消息模板</div>\n        <div class=\"form-grid\">\n          <label class=\"field\">\n            <span class=\"field-label\">标题模板</span>\n            <input name=\"titleFormat\" value=\"")}${esc(cfg.titleFormat || '')}${tr("\" maxlength=\"500\" placeholder=\"留空使用默认标题\">\n            <span class=\"field-hint\">可用变量：{status} {node} {title} {rule} {value} {severity} {time}</span>\n          </label>\n          <label class=\"field\">\n            <span class=\"field-label\">正文模板</span>\n            <input name=\"bodyFormat\" value=\"")}${esc(cfg.bodyFormat || '')}${tr("\" maxlength=\"2000\" placeholder=\"留空使用默认正文\">\n            <span class=\"field-hint\">可用变量：{status} {node} {title} {rule} {value} {detail} {time} {link}</span>\n          </label>\n        </div>\n        <div class=\"sub-title\" data-s=\"margin:16px 0 10px\">运行报告</div>\n        <div class=\"form-grid\">\n          ")}${checkbox(tr("每日运行报告"), 'reportDaily', !!cfg.reportDaily)}
          ${checkbox(tr("每周运行报告（周一）"), 'reportWeekly', !!cfg.reportWeekly)}
          ${checkbox(tr("每月运行报告（1 日）"), 'reportMonthly', !!cfg.reportMonthly)}
          ${selectField(tr("报告发送时间"), 'reportHour', String(cfg.reportHour == null ? 9 : cfg.reportHour), hourOpts)}${tr("\n        </div>\n        <p class=\"field-hint\" data-s=\"margin:6px 0 0\">报告经由通知通道发送，包含节点状态、均值、活跃告警、流量、成本与 30 天内到期资产。</p>\n      </div>\n\n      <div id=\"chList\"></div>\n\n      <div class=\"panel panel-pad\">\n        <div class=\"ch-add\">\n          <select id=\"chType\">\n            ")}${defs.map((d) => `<option value="${esc(d.type)}">${esc(d.label)}</option>`).join('')}${tr("\n          </select>\n          <button class=\"btn\" id=\"addCh\" type=\"button\">＋ 添加通道</button>\n          <span data-s=\"flex:1\"></span>\n          <button class=\"btn\" id=\"testAll\" type=\"button\">测试全部</button>\n          <button class=\"btn primary\" id=\"saveNotify\" type=\"button\">保存通知配置</button>\n        </div>\n        <p class=\"field-hint\" id=\"chDesc\" data-s=\"margin:8px 0 0\">")}${esc((defs[0] || {}).desc || '')}${tr("</p>\n      </div>\n    </section>\n\n    <section class=\"section\">\n      <div class=\"section-head\">\n        <h2 class=\"section-title\">通知队列</h2>\n        ")}${sectionActions(`${tr("待投递 ")}${qStats.pending || 0}${tr(" · 失败 ")}${qStats.failed || 0}${tr(" · 已送达 ")}${qStats.sent || 0}${tr(" · 重试 ")}${qStats.retries || 0}${tr(" · 拒收 ")}${qStats.rejected || 0}`, tr("<button class=\"btn sm\" id=\"qJobsAllBtn\">全部记录</button>"))}${tr("\n      </div>\n      <div class=\"table-wrap\"><table class=\"queue-table\" data-page-size=\"10\">\n        <thead><tr><th>状态</th><th>通知</th><th>规则 / 节点</th><th class=\"num\" title=\"已投递尝试次数\">尝试</th><th>创建时间</th><th>最近错误</th><th class=\"num\">操作</th></tr></thead>\n        <tbody>")}${qJobs.map((j) => {
          const [cls, label] = qBadge[j.status] || ['mute', j.status];
          const canRetry = j.status === 'failed' || j.status === 'suppressed';
          return `<tr>
            <td><span class="badge ${cls}">${label}</span></td>
            <td class="strong" data-s="max-width:220px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap" title="${esc(j.title)}">${esc(j.title)}</td>
            <td data-s="font-size:11.5px">${esc(j.ruleName || j.ruleId || '—')}<div class="field-hint">${esc(j.nodeName || j.nodeId || '—')}${j.resolved ? tr(" · 恢复通知") : ''}</div></td>
            <td class="num mono">${j.attempts || 0}</td>
            <td class="mono" data-s="font-size:11.5px">${clock(j.createdAt)}</td>
            <td data-s="max-width:240px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap" title="${esc(j.lastError || '')}">${esc(j.lastError || '—')}</td>
            <td class="num">${canRetry ? `<button class="btn tiny" data-retry-job="${esc(j.id)}${tr("\">重试</button>")}` : '<span class="state-text">—</span>'}</td>
          </tr>`;
        }).join('') || `${tr("<tr><td colspan=\"7\"><div class=\"empty\">队列为空</div></td></tr>")}`}${tr("</tbody>\n      </table></div>\n      <p class=\"field-hint\" data-s=\"margin:8px 0 0\">\n        失败或被静默拦截的任务可在修复通道后手动重试，重试会重置尝试次数；此处仅显示最近 100 条，\n        更早的记录用「全部记录」分页查看，累计计数见 /metrics。\n      </p>\n    </section>\n\n    <section class=\"section\" id=\"heartbeatSection\">\n      <div class=\"section-head\">\n        <h2 class=\"section-title\">心跳监控（任务与被动监测）</h2>\n        ")}${sectionActions(tr("外部脚本、定时任务与设备调用公开 URL，支持 /start、/fail、退出码与关键字；超时触发「心跳超时未上报」，失败触发「心跳任务失败」规则"), tr("<button class=\"btn sm primary\" id=\"hbAddBtn\" type=\"button\">＋ 新增心跳项</button>"))}${tr("\n      </div>\n      <div id=\"hbPanel\"></div>\n    </section>\n\n    <section class=\"section\" id=\"vantageSection\">\n      <div class=\"section-head\">\n        <h2 class=\"section-title\">多视角探测节点</h2>\n        ")}${sectionActions(tr("独立 worker 从其他网络位置探测同一批服务；只拉取目标并上报结果，不复用 Agent 通道"), tr("<button class=\"btn sm primary\" id=\"vgAddBtn\" type=\"button\">＋ 新增探测节点</button>"))}
      </div>
      <div id="vgPanel"></div>
    </section>
    </div>

    <div class="tab-page${tabId === 'webhooks' ? ' active' : ''}${tr("\" data-tp=\"webhooks\" id=\"tp-webhooks\" role=\"tabpanel\" aria-labelledby=\"stab-webhooks\">\n    <section class=\"section\" id=\"webhookSection\">\n      <div class=\"section-head\">\n        <h2 class=\"section-title\">事件订阅（Webhook）</h2>\n        ")}${sectionActions(tr("事件发生时向订阅地址发送带 HMAC 签名的 JSON POST；失败自动退避重试"), tr("<button class=\"btn sm\" id=\"whRefreshBtn\" type=\"button\">刷新</button><button class=\"btn sm primary\" id=\"whAddBtn\" type=\"button\">＋ 新增订阅</button>"))}${tr("\n      </div>\n      <div id=\"whPanel\"><div class=\"panel panel-pad\"><div class=\"empty\">正在读取事件订阅…</div></div></div>\n      <div id=\"whDeliveries\" data-s=\"margin-top:14px\"></div>\n    </section>\n    </div>\n\n    <div class=\"tab-page")}${tabId === 'account' ? ' active' : ''}${tr("\" data-tp=\"account\" id=\"tp-account\" role=\"tabpanel\" aria-labelledby=\"stab-account\">\n    <section class=\"section\">\n      <div class=\"section-head\">\n        <h2 class=\"section-title\">管理员账号</h2>\n        <span class=\"section-meta\">密码仅以 PBKDF2 哈希保存在服务端</span>\n      </div>\n      <div class=\"panel panel-pad account-panel\">\n        <span class=\"account-avatar\" aria-hidden=\"true\">")}${esc(accountInitial)}</span>
        <div class="account-info">
          <div class="account-name">${esc(accountName)}</div>
          <div class="field-hint">${esc(accountEmail)}${tr(" · 会话有效期 7 天</div>\n        </div>\n        <div class=\"account-actions\">\n          ")}${owner ? `${tr("<button class=\"btn\" id=\"editAccountBtn\" type=\"button\">编辑账号</button>\n          <button class=\"btn\" id=\"changePasswordBtn\" type=\"button\">修改密码</button>")}` : ''}${tr("\n          <a class=\"btn\" href=\"/status\" target=\"_blank\" rel=\"noopener\">公开状态页 ↗</a>\n          <button class=\"btn danger\" id=\"logoutBtn\" type=\"button\">退出登录</button>\n        </div>\n      </div>\n      <p class=\"field-hint section-hint\">\n        ")}${owner
    ? tr("账号资料与密码可在此直接修改，保存时需验证当前密码；修改后当前浏览器自动续签，其他设备需重新登录。忘记密码时需在服务器上停止服务，执行 <code>rollcall-server -reset-admin-password</code> 重置一次后再启动（见 README「重置管理员密码」）。")
    : `${tr("团队成员账号的角色、邮箱、密码与启用状态由主账号在下方「团队成员」中管理；当前角色为 <b>")}${esc(ROLE_LABELS[userRole()] || userRole())}</b>。`}
      </p>
    </section>

    ${owner ? `${tr("<section class=\"section\" id=\"teamSection\">\n      <div class=\"section-head\">\n        <h2 class=\"section-title\">团队成员</h2>\n        ")}${sectionActions(`${tr("多用户与角色：管理员 / 运维 / 只读（最多 ")}${esc(String(teamMax))}${tr(" 个）；成员使用独立密码登录，改密、改角色或禁用会立即使其旧会话失效")}`, tr("<button class=\"btn sm primary\" id=\"teamAddBtn\" type=\"button\">＋ 新建成员</button>"))}${tr("\n      </div>\n      <div class=\"table-wrap\"><table class=\"maint-table\" data-page-size=\"10\">\n        <thead><tr><th>用户名</th><th>邮箱</th><th>角色</th><th>状态</th><th>创建时间</th><th class=\"num\">操作</th></tr></thead>\n        <tbody>")}${teamRows}</tbody>
      </table></div>
    </section>` : ''}

    ${owner ? ssoSectionHTML(sso || {}) : ''}
    ${owner ? samlSectionHTML(saml || {}) : ''}
    ${owner ? rolesSectionHTML(rolesCfg || {}) : ''}${tr("\n\n    <section class=\"section\">\n      <div class=\"section-head\">\n        <h2 class=\"section-title\">安全与自动化</h2>\n        <span class=\"section-meta\">")}${owner ? tr("两步验证与范围化 API 令牌") : tr("范围化 API 令牌")}</span>
      </div>
      ${owner ? `<div class="panel panel-pad inline-panel">
        <span class="badge ${totpOn ? 'ok' : 'mute'}">${totpOn ? tr("两步验证已启用") : tr("两步验证未启用")}${tr("</span>\n        <span class=\"section-meta\">登录时在密码之外额外校验身份验证器动态码（TOTP，30 秒轮换）。</span>\n        <button class=\"btn ")}${totpOn ? 'danger' : 'primary'}" id="totpBtn" type="button">${totpOn ? tr("停用两步验证") : tr("启用两步验证")}</button>
      </div>
      <div class="panel panel-pad" id="passkeyPanel">
        <div data-s="display:flex;align-items:center;gap:10px;flex-wrap:wrap">
          <span class="badge ${passkeys.length ? 'ok' : 'mute'}">${passkeys.length ? `${tr("已注册 ")}${passkeys.length}${tr(" 把 Passkey")}` : tr("未注册 Passkey")}${tr("</span>\n          <span class=\"section-meta\">Passkey（设备指纹/PIN）可替代密码登录——注册后登录层会出现「使用 Passkey 登录」。凭据只保存在本机账号文件，随加密备份一起走。</span>\n          <button class=\"btn primary\" id=\"passkeyAddBtn\" type=\"button\">添加 Passkey</button>\n        </div>\n        ")}${passkeys.length ? `<div data-s="margin-top:10px">${passkeys.map((p, i) => `
          <div data-s="display:flex;align-items:center;gap:10px;padding:6px 0;border-top:1px solid var(--line)">
            <span class="strong">${esc(p.name || 'Passkey')}${tr("</span>\n            <span class=\"section-meta\">添加于 ")}${p.createdAt ? new Date(p.createdAt * 1000).toLocaleDateString('zh-CN') : '—'}${p.lastUsedAt ? tr(" · 上次使用 ") + new Date(p.lastUsedAt * 1000).toLocaleString('zh-CN') : tr(" · 未使用过")}</span>
            <span data-s="flex:1"></span>
            <button class="btn tiny danger" data-passkey-revoke="${esc(p.id)}" data-passkey-name="${esc(p.name)}${tr("\" type=\"button\">吊销</button>\n          </div>")}`).join('')}</div>` : ''}
      </div>` : ''}
      <div class="panel panel-pad inline-panel">
        <span class="badge ${repSec && repSec.requireSignature ? 'ok' : 'mute'}">${repSec && repSec.requireSignature ? tr("已要求签名上报") : tr("未强制签名上报")}${tr("</span>\n        <span class=\"section-meta\">\n          上报带时间戳与 HMAC-SHA256 签名，服务端只接受 ±")}${repSec ? repSec.windowSeconds : 90}${tr(" 秒内的请求，重复 nonce 直接拒绝。\n          关闭时未签名的旧 Agent 仍可上报")}${repSec && repSec.signedCount ? `${tr("（当前 ")}${repSec.signedCount}${tr(" 台已签名")}` : ''}${repSec && (repSec.unsignedNodes || []).length ? `${tr("，未签名：")}${esc((repSec.unsignedNodes || []).join('、'))}）` : repSec && repSec.signedCount ? '）' : ''}。
        </span>
        <button class="btn ${repSec && repSec.requireSignature ? 'danger' : 'primary'}" id="repSigBtn" type="button">${repSec && repSec.requireSignature ? tr("取消强制") : tr("要求签名上报")}${tr("</button>\n      </div>\n      <div class=\"panel panel-pad\">\n        <div class=\"toolbar token-form\">\n          <input id=\"tokenName\" type=\"text\" maxlength=\"64\" placeholder=\"令牌名称，例如 CI 只读\" class=\"w-name\">\n          <select id=\"tokenScope\">\n            <option value=\"read\">只读（read）</option>\n            <option value=\"admin\">管理（admin）</option>\n          </select>\n          <input id=\"tokenPaths\" type=\"text\" maxlength=\"400\" placeholder=\"路径限定（可选，逗号分隔）\" class=\"w-paths\">\n          <select id=\"tokenTTL\">\n            <option value=\"30\">30 分钟</option>\n            <option value=\"120\">2 小时</option>\n            <option value=\"1440\">24 小时</option>\n            <option value=\"10080\">7 天</option>\n            <option value=\"43200\" selected>30 天</option>\n            <option value=\"0\">永不过期</option>\n          </select>\n        </div>\n        <div class=\"field\" data-s=\"margin-top:10px;max-width:720px\">\n          <label class=\"field-label\" for=\"tokenIPAllowlist\">IP / CIDR 白名单（可选）</label>\n          <textarea id=\"tokenIPAllowlist\" rows=\"2\" maxlength=\"2048\" spellcheck=\"false\" autocomplete=\"off\" placeholder=\"例如：203.0.113.7, 10.0.0.0/8, 2001:db8::/32（逗号或换行分隔）\" aria-describedby=\"tokenIPHint\"></textarea>\n          <span class=\"field-hint\" id=\"tokenIPHint\">限制该令牌的来源 IP：填写 IPv4/IPv6 单 IP 或 CIDR，逗号或换行分隔，最多 20 条；留空表示不限来源。单个 IP 会规范化为 /32（IPv4）或 /128（IPv6）。</span>\n        </div>\n        <p class=\"field-hint section-hint\">\n          使用 <code>Authorization: Bearer rct_…</code> 调用 API；令牌只保存 SHA-256 摘要，明文仅在创建时显示一次。\n          管理范围可执行写操作，请仅授予可信自动化。路径限定可把令牌收窄到\n          <code>/api/overview</code>、<code>/api/nodes/n1</code> 等前缀（留空=全部）。\n        </p>\n        <div class=\"form-actions\" data-s=\"margin-top:10px\">\n          <button class=\"btn primary\" id=\"createTokenBtn\" type=\"button\">创建令牌</button>\n        </div>\n        <div class=\"table-wrap\"><table class=\"queue-table\" data-page-size=\"10\">\n          <thead><tr><th>名称</th><th>前缀</th><th>范围</th><th>路径限定</th><th>来源限制</th><th>创建时间</th><th>过期时间</th><th>最近使用</th><th class=\"num\">操作</th></tr></thead>\n          <tbody>")}${tokenRows}</tbody>
        </table></div>
      </div>
    </section>
    </div>

    <div class="tab-page${tabId === 'appearance' ? ' active' : ''}${tr("\" data-tp=\"appearance\" id=\"tp-appearance\" role=\"tabpanel\" aria-labelledby=\"stab-appearance\">\n    <section class=\"section\">\n      <div class=\"section-head\">\n        <h2 class=\"section-title\">外观主题</h2>\n        <span class=\"section-meta\">仅固定字段，不下发 CSS 文本</span>\n      </div>\n      <div class=\"panel panel-pad\">\n        <form id=\"themeForm\" class=\"form-grid\">\n          ")}${selectField(tr("默认模式"), 'mode', themeCfg.mode || 'auto',
            [{ v: 'auto', t: tr("跟随系统") }, { v: 'light', t: tr("浅色") }, { v: 'dark', t: tr("深色") }])}${tr("\n          <label class=\"field\">\n            <span class=\"field-label\">浅色强调色</span>\n            <input type=\"color\" name=\"accent\" value=\"")}${esc(themeCfg.accent || THEME_DEFAULT_ACCENT)}${tr("\">\n          </label>\n          <label class=\"field\">\n            <span class=\"field-label\">深色强调色</span>\n            <input type=\"color\" name=\"accentDark\" value=\"")}${esc(themeCfg.accentDark || THEME_DEFAULT_ACCENT_DARK)}${tr("\">\n          </label>\n          <label class=\"field\">\n            <span class=\"field-label\">圆角（px）</span>\n            <input type=\"number\" name=\"radius\" min=\"0\" max=\"24\" value=\"")}${themeCfg.radius == null ? 10 : esc(themeCfg.radius)}">
          </label>
          ${checkbox(tr("紧凑布局"), 'themeCompact', !!themeCfg.compact)}${tr("\n          <div class=\"form-actions\">\n            <button class=\"btn\" type=\"button\" id=\"themePreview\">预览</button>\n            <button class=\"btn\" type=\"button\" id=\"themeReset\">恢复默认</button>\n            <button class=\"btn primary\" type=\"submit\">保存外观</button>\n          </div>\n        </form>\n        <p class=\"field-hint section-hint\">\n          强调色、圆角与紧凑密度对仪表盘和公开状态页生效；默认模式只是访客的初始值，右上角手动切换过则优先本机选择。\n        </p>\n      </div>\n      <div class=\"panel panel-pad\" data-s=\"margin-top:10px\">\n        <form id=\"themePackForm\" class=\"form-grid\">\n          ")}${selectField(tr("公开状态页主题包"), 'statusTheme', themePacks.active || '', packOpts)}${tr("\n          <div class=\"form-actions\">\n            <button class=\"btn\" type=\"button\" id=\"themePackRefresh\">重新扫描</button>\n            <button class=\"btn primary\" type=\"submit\">应用主题包</button>\n          </div>\n        </form>\n        <p class=\"field-hint section-hint\">\n          主题包放在 <code>")}${esc(themeDirHint)}${tr("</code>：每个目录一个 <code>theme.json</code>，\n          可含 <code>status.css</code> 与 <code>status.js</code>（至少一个），仅作用于公开状态页。\n          <strong>主题脚本与站点同源运行，安装主题等同授予管理员权限，只使用可信来源。</strong>\n        </p>\n        ")}${themePacks.warning ? `<p class="field-hint" data-s="color:var(--warn)">${esc(themePacks.warning)}</p>` : ''}
        ${badPacks.length ? `${tr("<p class=\"field-hint\" data-s=\"color:var(--warn)\">未通过校验：")}${badPacks.map((p) => esc(p.name) + '（' + esc(p.error) + '）').join('；')}</p>` : ''}
      </div>
      <div class="panel panel-pad" data-s="margin-top:10px" id="themeGalleryPanel">
        <div class="section-head" data-s="margin-bottom:10px;align-items:flex-start">
          <div>
            <div class="sub-title">${tr("官方主题画廊")}</div>
            <span class="field-hint">${tr("内置官方主题，离线可安装，无需访问外网；安装与预览只使用内置并校验过的文件。")}</span>
          </div>
          <span class="badge mute">${galleryList.length} ${tr("套官方主题")}</span>
        </div>
        ${galleryWarning ? `<p class="field-hint" data-s="color:var(--warn)">${esc(galleryWarning)}</p>` : ''}
        ${galleryList.length
          ? `<div data-s="display:grid;grid-template-columns:repeat(auto-fill,minmax(230px,1fr));gap:10px" id="themeGallery">${galleryCards}</div>`
          : `<div class="empty">${tr("没有可用的官方主题数据，请检查服务端版本。")}</div>`}
        <p class="field-hint section-hint">
          ${tr("官方主题以纯 CSS 为主，只覆盖设计令牌与少量细节；在线预览只加载样式，不执行主题脚本。")}
          <strong>${tr("主题脚本与公开页同源运行，安装主题等同授予管理员权限，只使用可信来源。")}</strong>
        </p>
      </div>
    </section>

    </div>

    <div class="tab-page${tabId === 'storage' ? ' active' : ''}${tr("\" data-tp=\"storage\" id=\"tp-storage\" role=\"tabpanel\" aria-labelledby=\"stab-storage\">\n    <section class=\"section\">\n      <div class=\"section-head\">\n        <h2 class=\"section-title\">加密备份与恢复</h2>\n        <span class=\"section-meta\">AES-256-GCM · 配置 + 聚合监控历史（v3）</span>\n      </div>\n      <div class=\"panel panel-pad\">\n        <div class=\"grid-2\">\n          <div>\n            <div class=\"sub-title\">导出备份</div>\n            <div class=\"form-grid\">\n              ")}${field(tr("备份密码"), 'backupPwd', '', { type: 'password', hint: tr("至少 8 个字符；恢复时需要同一密码") })}${tr("\n            </div>\n            <div class=\"form-actions start\">\n              <button class=\"btn primary\" id=\"backupBtn\" type=\"button\">下载加密备份</button>\n            </div>\n          </div>\n          <div>\n            <div class=\"sub-title\">导入备份</div>\n            <div class=\"form-grid\">\n              ")}${field(tr("备份密码"), 'restorePwd', '', { type: 'password' })}${tr("\n              <label class=\"field\">\n                <span class=\"field-label\">备份文件（.rcbk）</span>\n                <input type=\"file\" id=\"restoreFile\" accept=\".rcbk,text/plain\">\n              </label>\n              ")}${checkbox(tr("我确认导入会覆盖备份中包含的配置项"), 'restoreConfirm', false)}${tr("\n            </div>\n            <div class=\"form-actions start\">\n              <button class=\"btn danger\" id=\"restoreBtn\" type=\"button\">导入并覆盖配置</button>\n            </div>\n          </div>\n        </div>\n        <p class=\"field-hint section-hint\">\n          备份包含节点、探测、规则、静默、续费、设置（含节点令牌）与聚合监控历史（v1.42.0 起，365 天可用率/负载曲线）。\n          导入会整体覆盖以上内容；告警记录与通知队列不在备份内。导入后通知配置与节点令牌立即生效，请妥善保管备份文件与密码。\n        </p>\n      </div>\n      <div class=\"panel panel-pad\" data-s=\"margin-top:10px\">\n        <div class=\"section-head\" data-s=\"margin-bottom:10px\">\n          <div class=\"sub-title\">自动备份</div>\n          <span class=\"badge ")}${ab.enabled ? 'ok' : 'mute'}">${ab.enabled ? tr("已启用") : tr("未启用")}</span>
          ${sectionActions(ab.enabled ? `${tr("每 ")}${dur(ab.intervalSeconds || 86400)}${tr(" · 保留 ")}${ab.keep || 0}${tr(" 份")}` : '',
            ab.enabled ? tr("<button class=\"btn tiny primary\" id=\"autoBackupRun\" type=\"button\">立即备份</button>") : '')}
        </div>
        ${ab.enabled ? `${tr("\n          <div class=\"grid-2\" data-s=\"gap:18px\">\n            <div>\n              <div class=\"kv-row\"><span class=\"kv-key\">最近运行</span><span class=\"kv-val\">")}${ab.lastAt ? clock(ab.lastAt) : tr("尚未运行")}${tr("</span></div>\n              <div class=\"kv-row\"><span class=\"kv-key\">下次运行</span><span class=\"kv-val\">")}${ab.nextAt ? clock(ab.nextAt) : '—'}${tr("</span></div>\n              <div class=\"kv-row\"><span class=\"kv-key\">累计运行</span><span class=\"kv-val\">")}${ab.runs || 0}${tr(" 次 · 失败 ")}${ab.failures || 0}${tr(" 次</span></div>\n              <div class=\"kv-row\"><span class=\"kv-key\">最近文件</span><span class=\"kv-val mono\" data-s=\"font-size:11.5px\">")}${esc(ab.lastFile || '—')}${tr("</span></div>\n            </div>\n            <div>\n              <div class=\"kv-row\"><span class=\"kv-key\">备份目录</span><span class=\"kv-val mono\" data-s=\"font-size:11.5px\">")}${esc(ab.dir || '—')}${tr("</span></div>\n              <div class=\"kv-row\"><span class=\"kv-key\">已有备份</span><span class=\"kv-val\">")}${(ab.files || []).length}${tr(" 份 · ")}${bytes(ab.totalBytes || 0)}${tr("</span></div>\n              <div class=\"kv-row\"><span class=\"kv-key\">最近校验</span><span class=\"kv-val mono\" data-s=\"font-size:11.5px\">")}${esc(ab.lastChecksum || '—')}${ab.lastSize ? ' · ' + bytes(ab.lastSize) : ''}${tr("</span></div>\n              <div class=\"kv-row\"><span class=\"kv-key\">最新文件</span><span class=\"kv-val\">")}${abLatest ? clock(abLatest.modTime) : '—'}</span></div>
            </div>
          </div>
          ${ab.lastError ? `${tr("<p class=\"field-hint\" data-s=\"color:var(--crit)\">最近一次失败：")}${esc(ab.lastError)}</p>` : ''}${tr("\n          <p class=\"field-hint section-hint\">\n            自动备份使用服务端配置的备份密码加密，写入前会解密回读比对，确认文件可用后才计为成功；失败会进入通知队列。\n            调整间隔与保留份数请修改服务端启动参数 <code class=\"code-inline\">-backup-interval</code> / <code class=\"code-inline\">-backup-keep</code>。\n          </p>")}` : `
          <p class="field-hint section-hint">${esc(ab.reason || tr("未启用：启动时需提供备份密码（-backup-password-file 或 ROLLCALL_BACKUP_PASSWORD）。"))}</p>`}${tr("\n      </div>\n      <div class=\"panel panel-pad\" data-s=\"margin-top:10px\" id=\"remoteBackupPanel\">\n        <div class=\"section-head\" data-s=\"margin-bottom:10px\">\n          <div class=\"sub-title\">异地备份</div>\n          <span class=\"badge ")}${rbOn && rbStatus.enabled ? 'ok' : 'mute'}">${rbOn && rbStatus.enabled ? tr("已启用 · ") + (rbCfg.kind === 's3' ? tr("S3 兼容") : 'WebDAV') : tr("未启用")}</span>
          ${sectionActions(rbOn && rbStatus.enabled ? `${tr("远端保留 ")}${rbCfg.keep || 14}${tr(" 份")}` : '',
            rbOn && rbStatus.enabled ? tr("<button class=\"btn tiny primary\" id=\"rbRunBtn\" type=\"button\">立即上传</button> <button class=\"btn tiny\" id=\"rbListBtn\" type=\"button\">远端恢复</button>") : '')}
        </div>
        ${!rbAuto ? tr("<p class=\"field-hint\" data-s=\"color:var(--warn)\">自动备份未启用：需要先在服务端配置备份密码（-backup-password-file 或 ROLLCALL_BACKUP_PASSWORD），启用后才能保存并上传到远端。</p>") : ''}
        ${rbOn && rbStatus.enabled ? `${tr("\n          <div class=\"grid-2\" data-s=\"gap:18px;margin-bottom:10px\">\n            <div>\n              <div class=\"kv-row\"><span class=\"kv-key\">最近上传</span><span class=\"kv-val\">")}${rbStatus.lastAt ? clock(rbStatus.lastAt) : tr("尚未上传")}${tr("</span></div>\n              <div class=\"kv-row\"><span class=\"kv-key\">最近文件</span><span class=\"kv-val mono\" data-s=\"font-size:11.5px\">")}${esc(rbStatus.lastFile || '—')}${tr("</span></div>\n            </div>\n            <div>\n              <div class=\"kv-row\"><span class=\"kv-key\">累计上传</span><span class=\"kv-val\">")}${rbStatus.uploaded || 0}${tr(" 次 · 失败 ")}${rbStatus.failures || 0}${tr(" 次</span></div>\n              <div class=\"kv-row\"><span class=\"kv-key\">最近错误</span><span class=\"kv-val\">")}${rbStatus.lastError ? `<span data-s="color:var(--crit)">${esc(rbStatus.lastError)}</span>` : tr("<span class=\"text-faint\">无</span>")}</span></div>
            </div>
          </div>` : ''}
        <form id="rbForm" class="form-grid">
          ${selectField(tr("类型"), 'rbKind', rbKindNow, [{ v: '', t: tr("关闭") }, { v: 'webdav', t: tr("WebDAV（Nextcloud / 坚果云 / Alist 等）") }, { v: 's3', t: tr("S3 兼容（R2 / OSS / COS / MinIO / B2）") }])}
          ${field(tr("远端保留份数"), 'rbKeep', rbCfg.keep || 14, { type: 'number', hint: tr("1–365；超出后自动删除最旧的远端备份") })}${tr("\n          <div class=\"field\" id=\"rbDavFields\">\n            <label class=\"field\"><span class=\"field-label\">WebDAV 地址</span><input name=\"rbUrl\" value=\"")}${esc(rbCfg.url || '')}${tr("\" placeholder=\"https://dav.example.com/path/to/rollcall\"></label>\n            <label class=\"field\"><span class=\"field-label\">用户名</span><input name=\"rbUser\" value=\"")}${esc(rbCfg.username || '')}${tr("\" autocomplete=\"off\"></label>\n            <label class=\"field\"><span class=\"field-label\">密码 / 应用专用密码</span><input name=\"rbPass\" type=\"password\" value=\"")}${esc(rbCfg.password || '')}" autocomplete="new-password"></label>
          </div>
          <div class="field" id="rbS3Fields">
            <label class="field"><span class="field-label">Endpoint</span><input name="rbEndpoint" value="${esc(rbCfg.endpoint || '')}" placeholder="https://account.r2.cloudflarestorage.com"></label>
            <label class="field"><span class="field-label">Region</span><input name="rbRegion" value="${esc(rbCfg.region || '')}${tr("\" placeholder=\"auto 或 us-east-1\"></label>\n            <label class=\"field\"><span class=\"field-label\">Bucket</span><input name=\"rbBucket\" value=\"")}${esc(rbCfg.bucket || '')}${tr("\" placeholder=\"rollcall-backups\"></label>\n            <label class=\"field\"><span class=\"field-label\">前缀（可选）</span><input name=\"rbPrefix\" value=\"")}${esc(rbCfg.prefix || '')}" placeholder="rollcall"></label>
            <label class="field"><span class="field-label">Access Key</span><input name="rbAk" value="${esc(rbCfg.accessKey || '')}" autocomplete="off"></label>
            <label class="field"><span class="field-label">Secret Key</span><input name="rbSk" type="password" value="${esc(rbCfg.secretKey || '')}" autocomplete="new-password"></label>
            ${checkbox(tr("路径风格（Path-Style，MinIO 常用）"), 'rbPathStyle', !!rbCfg.pathStyle)}
          </div>
          <div class="form-actions">
            <button class="btn primary" type="submit"${rbAuto ? '' : ' disabled'}${tr(">保存异地备份配置</button>\n            <button class=\"btn\" type=\"button\" id=\"rbTestBtn\"")}${rbAuto ? '' : ' disabled'}${tr(">测试连接</button>\n            <button class=\"btn\" type=\"button\" id=\"rbClearBtn\">清空并关闭</button>\n          </div>\n        </form>\n        <p class=\"field-hint section-hint\">\n          每次自动备份成功后上传加密的 .rcbk（仍受备份密码保护），远端只保留最近 N 份。目标默认拒绝回环/私网地址，自建内网 WebDAV/MinIO 需以 <code class=\"code-inline\">-allow-private-offsite</code> 启动；凭据保存在服务端配置里，并随加密配置备份一起导出。密码/Secret Key 显示为掩码时表示保持不变。\n        </p>\n      </div>\n    </section>\n\n    <section class=\"section\">\n      <div class=\"section-head\">\n        <h2 class=\"section-title\">存储与容量</h2>\n        <span class=\"section-meta\">数据目录 ")}${esc(stg.dataDir || '—')}${tr(" · 合计 ")}${bytes(stgTotal)}${tr("</span>\n      </div>\n      <div class=\"panel panel-pad\">\n        <div class=\"grid-2\" data-s=\"gap:18px\">\n          <div>\n            <div class=\"sub-title\" data-s=\"margin-bottom:8px\">目录占用</div>\n            ")}${storageBars}${tr("\n          </div>\n          <div>\n            <div class=\"sub-title\" data-s=\"margin-bottom:8px\">历史与保留</div>\n            <div class=\"kv-row\"><span class=\"kv-key\">1 分钟粒度</span><span class=\"kv-val\">")}${stgTotals['1m'] || 0}${tr(" 点 · 保留 ")}${stgDays['1m'] || 0}${tr(" 天</span></div>\n            <div class=\"kv-row\"><span class=\"kv-key\">5 分钟粒度</span><span class=\"kv-val\">")}${stgTotals['5m'] || 0}${tr(" 点 · 保留 ")}${stgDays['5m'] || 0}${tr(" 天</span></div>\n            <div class=\"kv-row\"><span class=\"kv-key\">1 小时粒度</span><span class=\"kv-val\">")}${stgTotals['1h'] || 0}${tr(" 点 · 保留 ")}${stgDays['1h'] || 0}${tr(" 天</span></div>\n            <div class=\"kv-row\"><span class=\"kv-key\">审计日志</span><span class=\"kv-val\">")}${stgAudit.count || 0}${tr(" 条 · ")}${bytes(stgAudit.bytes || 0)}${tr(" · 保留 ")}${stgAudit.retentionDays || 0}${tr(" 天</span></div>\n            <div class=\"kv-row\"><span class=\"kv-key\">自动备份</span><span class=\"kv-val\">")}${stg.backup && stg.backup.enabled ? `${stg.backup.files || 0}${tr(" 份 · ")}${bytes(stg.backup.totalBytes || 0)}` : tr("未启用")}${tr("</span></div>\n          </div>\n        </div>\n        <details data-s=\"margin-top:10px\">\n          <summary class=\"sum\">按节点查看历史点数</summary>\n          <div class=\"table-wrap\" data-s=\"margin-top:8px\"><table class=\"maint-table\" data-page-size=\"10\">\n            <thead><tr><th>节点</th><th class=\"num\">1 分钟</th><th class=\"num\">5 分钟</th><th class=\"num\">1 小时</th></tr></thead>\n            <tbody>")}${histNodeRows}${tr("</tbody>\n          </table></div>\n        </details>\n      </div>\n    </section>\n\n    <section class=\"section\">\n      <div class=\"section-head\">\n        <h2 class=\"section-title\">数据导出</h2>\n        <span class=\"section-meta\">CSV 带 BOM，Excel 可直接打开；指标导出含 24 小时全量采样</span>\n      </div>\n      <div class=\"panel panel-pad\">\n        <div class=\"toolbar\">\n          <button class=\"btn\" data-exp=\"assets\">资产台账 CSV</button>\n          <button class=\"btn\" data-exp=\"alerts\">告警历史 CSV</button>\n          <select id=\"expNode\">\n            ")}${nodes.map((n) => `<option value="${esc(n.id)}">${esc(n.name)}</option>`).join('')}${tr("\n          </select>\n          <select id=\"expRange\">\n            <option value=\"1h\">最近 1 小时</option>\n            <option value=\"6h\">最近 6 小时</option>\n            <option value=\"24h\" selected>最近 24 小时</option>\n            <option value=\"7d\">最近 7 天</option>\n            <option value=\"30d\">最近 30 天</option>\n            <option value=\"365d\">最近 365 天</option>\n          </select>\n          <button class=\"btn\" data-exp=\"metrics\">指标 CSV</button>\n        </div>\n        <div class=\"toolbar\" data-s=\"margin-top:9px\">\n          <select id=\"expArchiveRange\" aria-label=\"归档时间范围\">\n            <option value=\"24h\" selected>归档：最近 24 小时（5 分钟粒度）</option>\n            <option value=\"7d\">归档：最近 7 天（1 小时粒度）</option>\n            <option value=\"30d\">归档：最近 30 天（1 小时粒度）</option>\n            <option value=\"365d\">归档：最近一年（1 小时粒度）</option>\n          </select>\n          <button class=\"btn\" data-exp=\"history\">全机群历史归档 CSV</button>\n        </div>\n        <p class=\"field-hint section-hint\">\n          Prometheus 抓取端点：<code class=\"code-inline\">GET /metrics</code>\n          （Basic Auth 密码填管理令牌，用户名任意）；接口延迟、5xx 与 SSE 连接数均已输出。\n        </p>\n      </div>\n    </section>\n    </div>")}`;
}
