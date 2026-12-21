/* Rollcall 管理台模块（按原 app.js 分区行号切分，浏览器按加载顺序执行）
 * 零构建链：这些文件由 go:embed 直接分发，无打包/转译步骤。
 * 原生 ES 模块：index.html 仅加载入口 /app.js，其余模块通过显式 import 声明依赖。
 */

import { $, $$, ROLE_LABELS, VALID_RANGES, api, bindChartHover, clearSearch, clientErrorLog, copyText, esc, isAdminRole, markOffline, markReconnecting, markSynced, setBusy, state, userRole, withBusy } from './app-core.js';
import { enhanceTables } from './app-tables.js';
import { LS_THEME, LS_THEME_LEGACY, adminApi, field, formData, lsGet, lsSet, openToastHistory, selectField, serverTheme, setServerTheme, toast, toastClock, toastLog } from './app-admin.js';
import { patchLive, viewNodes, viewOverview } from './app-views-overview.js';
import { viewNodeDetail } from './app-views-detail.js';
import { viewServices } from './app-views-services.js';
import { viewAlerts } from './app-views-alerts.js';
import { viewAssets, viewCompare } from './app-views-assets.js';
import { showAgentConfig, showImportResult } from './app-settings-agent.js';
import { viewSettings } from './app-settings-view.js';
import { closeTopDialog, dialogStack, enhanceDialog, openDialog, trapDialogFocus, viewStatusPage } from './app-statuspage.js';
import { viewAudit } from './app-audit.js';
import { viewMyAccount } from './app-my.js';

// SSE 长连接的 EventSource 实例（原在 app-settings.js；ES 模块导入绑定只读，故归位到入口模块）
let liveStream = null;

// 管理台 UI 巡检桥：tools/ui-check.mjs 通过它调用内部函数做断言，不参与业务逻辑。
window.__rcTestHooks = Object.freeze({ setBusy, toast, openToastHistory });

// 仅管理员 / 主账号可见的路由（状态页配置、审计日志、设置）；运维与只读角色隐藏入口并拒绝渲染。
const ADMIN_ONLY_ROUTES = ['statuspage', 'audit', 'settings'];

// applyRoleNav 按当前角色显隐导航项（侧栏与移动端「更多」浮层共用路由集合）。
function applyRoleNav() {
  const admin = isAdminRole();
  $$('.nav-item, .nav-more-item').forEach((a) => {
    const r = a.dataset.route || a.dataset.moreRoute;
    if (ADMIN_ONLY_ROUTES.indexOf(r) >= 0) a.style.display = admin ? '' : 'none';
  });
}

/* ---------------- 路由 ---------------- */

const ROUTES = {
  overview: { title: '概览', sub: '机群健康状态与关键指标', fn: viewOverview, search: '搜索节点 / 服务商…' },
  nodes: { title: '节点', sub: '全部受监控服务器', fn: viewNodes, search: '搜索名称 / 服务商 / 地区…' },
  compare: { title: '节点对比', sub: '跨节点指标对比与分组聚合', fn: viewCompare, search: '搜索节点 / 分组…' },
  services: { title: '服务', sub: '网站与端口可用性探测', fn: viewServices, search: '搜索服务 / 目标…' },
  alerts: { title: '告警', sub: '规则触发与历史记录', fn: viewAlerts, search: '搜索规则 / 节点 / 告警…' },
  assets: { title: '台账', sub: '资产、到期与成本', fn: viewAssets, search: '搜索资产 / 服务商 / 到期日…' },
  statuspage: { title: '状态页', sub: '公开页 /status 的展示、维护窗口与事件', fn: viewStatusPage },
  audit: { title: '审计日志', sub: '管理操作、登录与导出记录', fn: viewAudit, search: '搜索操作人 / 路径 / IP…' },
  settings: { title: '设置', sub: '节点、探测与通知配置', fn: viewSettings },
  account: { title: '我的账号', sub: '账号信息与两步验证', fn: viewMyAccount, search: '' },
};

export function bindNodeClicks() {
  $$('[data-node]', $('#view')).forEach((el) => {
    el.onclick = () => { location.hash = '#/nodes/' + el.dataset.node; };
  });
}

function setActiveNav(route) {
  // 侧栏项（桌面）与移动端「更多」浮层项共用同一路由集合
  $$('.nav-item, .nav-more-item').forEach((a) => {
    const r = a.dataset.route || a.dataset.moreRoute;
    const active = !!r && r === route;
    a.classList.toggle('active', active);
    if (active) a.setAttribute('aria-current', 'page');
    else a.removeAttribute('aria-current');
  });
  // 移动端：当前路由属于「更多」里的三项时，给「更多」按钮加激活态，
  // 否则停在状态页/审计/设置时底部栏看不出自己在哪一档。
  const moreBtn = document.getElementById('navMoreBtn');
  if (moreBtn) {
    const inMore = route === 'statuspage' || route === 'audit' || route === 'settings';
    moreBtn.classList.toggle('active', inMore);
    if (inMore) moreBtn.setAttribute('aria-current', 'page');
    else moreBtn.removeAttribute('aria-current');
  }
}

// 登录层关闭：恢复后台骨架并清空登录页内容。
// ★ 必须同时清 innerHTML：留着旧表单会残留事件绑定与已输入的令牌。
function closeLoginLayer() {
  document.body.classList.remove('auth-gate');
  const layer = document.getElementById('loginLayer');
  if (layer) { layer.hidden = true; layer.innerHTML = ''; }
}

// showLoginGate 渲染全屏账号密码登录页。
// 会话 Cookie 由服务端签发（HttpOnly），前端不保存任何凭证。
export function showLoginGate() {
  if (window.__closeStream) window.__closeStream();
  state.authRequired = true;
  const layer = document.getElementById('loginLayer');
  if (!layer) return;
  if (!layer.hidden && layer.querySelector('#gateForm')) {
    // 已经显示时只聚焦，避免抹掉用户正在输入的账号密码。
    const cur = layer.querySelector('#gateIdentifier');
    if (cur) cur.focus();
    return;
  }
  document.body.classList.add('auth-gate');
  layer.hidden = false;
  layer.innerHTML = `
    <div class="login-card" id="loginCard">
      <div class="login-brand">
        <div class="login-mark" aria-hidden="true">
          <svg viewBox="0 0 24 24" fill="none" stroke="#fff" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round"><path d="M3 15l4-6 3.5 4.5L14 9l7 8"/></svg>
        </div>
        <div>
          <div class="login-brand-name">Rollcall</div>
          <div class="login-brand-sub">Fleet Monitor</div>
        </div>
      </div>
      <h1 class="login-title">登录管理控制台</h1>
      <p class="login-sub">使用管理员账号或邮箱登录，管理节点、告警与状态页。</p>
      <div class="login-error" id="loginError" role="alert"></div>
      <form id="gateForm" autocomplete="on">
        <label class="login-field">
          <span class="login-label">用户名或邮箱</span>
          <span class="login-input-wrap">
            <input class="login-input" id="gateIdentifier" name="identifier" type="text"
                   required spellcheck="false"
                   autocomplete="username" autocapitalize="none" aria-describedby="loginError">
          </span>
        </label>
        <label class="login-field">
          <span class="login-label">密码</span>
          <span class="login-input-wrap">
            <input class="login-input" id="gatePassword" name="password" type="password"
                   required autocomplete="current-password"
                   aria-describedby="loginError">
            <button type="button" class="login-eye" id="gateEye" title="显示 / 隐藏密码" aria-label="显示或隐藏密码">
              <svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M2 12s3.5-6.5 10-6.5S22 12 22 12s-3.5 6.5-10 6.5S2 12 2 12z"/><circle cx="12" cy="12" r="2.6"/></svg>
            </button>
          </span>
        </label>
        <label class="login-field" id="gateTotpWrap" hidden>
          <span class="login-label">动态验证码</span>
          <span class="login-input-wrap">
            <input class="login-input" id="gateTotp" name="totp" type="text"
                   inputmode="numeric"
                   pattern="[0-9]{6}" maxlength="6" autocomplete="one-time-code"
                   aria-describedby="loginError">
          </span>
        </label>
        <button class="login-btn" id="gateSubmit" type="submit">登 录</button>
        <button class="login-btn login-passkey-btn" id="gatePasskey" type="button" hidden
                title="使用已注册的 Passkey（设备指纹/PIN）登录">
          <svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="9" cy="9" r="3.2"/><path d="M4.5 19c.8-2.8 2.5-4.2 4.5-4.2s3.7 1.4 4.5 4.2"/><path d="M15 9h2.2M15.6 12h2.6M16.8 15h2.4M18.2 6.5h1.6" opacity=".55"/></svg>
          使用 Passkey 登录
        </button>
        <a class="login-btn login-passkey-btn" id="gateSSO" href="/api/auth/oidc/login" hidden
           title="使用单点登录（OIDC）登录">使用 SSO 登录</a>
      </form>
      <div class="login-foot">
        <a href="/status" target="_blank" rel="noopener">公开状态页 ↗</a>
        <button type="button" class="login-theme-btn" id="loginTheme" title="切换深浅色" aria-label="切换深浅色">
          <svg id="loginThemeIcon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M21 12.8A9 9 0 1111.2 3a7 7 0 009.8 9.8z"/></svg>
        </button>
      </div>
    </div>`;

  const userInp = layer.querySelector('#gateIdentifier');
  const passInp = layer.querySelector('#gatePassword');
  const err = layer.querySelector('#loginError');
  const card = layer.querySelector('#loginCard');
  const btn = layer.querySelector('#gateSubmit');
  // 复用主界面的主题图标与文案，登录页与首页保持一致。
  applyTheme(document.documentElement.dataset.theme || 'light', false);
  userInp.focus();

  layer.querySelector('#gateEye').onclick = () => {
    passInp.type = passInp.type === 'password' ? 'text' : 'password';
    passInp.focus();
  };
  // Passkey 登录：仅当账号上注册过凭据时显示按钮（登录层先探测一次）。
  const pkBtn = layer.querySelector('#gatePasskey');
  if (pkBtn) {
    // base64url（无填充）↔ 字节：WebAuthn JSON 交换的标准编码
    const b64urlToBytes = (s) => {
      const pad = s.length % 4 === 0 ? '' : '='.repeat(4 - (s.length % 4));
      const bin = atob(s.replace(/-/g, '+').replace(/_/g, '/') + pad);
      const out = new Uint8Array(bin.length);
      for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
      return out;
    };
    const bytesToB64url = (b) => {
      let bin = '';
      for (const c of b) bin += String.fromCharCode(c);
      return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
    };
    pkBtn.hidden = true;
    fetch('/api/auth/passkey/begin', {
      method: 'POST', credentials: 'same-origin',
      headers: { Accept: 'application/json', 'Content-Type': 'application/json' },
      body: '{}',
    }).then((r) => { if (r.ok) pkBtn.hidden = false; }).catch(() => {});
    pkBtn.onclick = async () => {
      err.classList.remove('show');
      pkBtn.disabled = true;
      try {
        const begin = await fetch('/api/auth/passkey/begin', {
          method: 'POST', credentials: 'same-origin',
          headers: { Accept: 'application/json', 'Content-Type': 'application/json' },
          body: '{}',
        });
        const options = await begin.json();
        if (!begin.ok) throw new Error(options.error || '无法开始 Passkey 登录');
        const cred = await navigator.credentials.get({
          publicKey: {
            challenge: b64urlToBytes(options.challenge),
            rpId: options.rpId,
            timeout: options.timeout || 120000,
            userVerification: options.userVerification || 'preferred',
          },
        });
        const finishBody = {
          challengeId: options.challengeId,
          id: cred.id,
          type: cred.type,
          response: {
            clientDataJSON: bytesToB64url(new Uint8Array(cred.response.clientDataJSON)),
            authenticatorData: bytesToB64url(new Uint8Array(cred.response.authenticatorData)),
            signature: bytesToB64url(new Uint8Array(cred.response.signature)),
          },
        };
        const fin = await fetch('/api/auth/passkey/login', {
          method: 'POST', credentials: 'same-origin',
          headers: { Accept: 'application/json', 'Content-Type': 'application/json' },
          body: JSON.stringify(finishBody),
        });
        const finData = await fin.json().catch(() => null);
        if (!fin.ok) throw new Error((finData && finData.error) || 'Passkey 验证失败');
        window.__closeStream && window.__closeStream();
        location.reload();
      } catch (ex) {
        pkBtn.disabled = false;
        showErr('Passkey 登录失败：' + (ex.message || '浏览器取消或凭据无效'));
      }
    };
  }
  // SSO 登录：仅当服务端启用 OIDC 时显示入口（按钮文案可在设置里配置）。
  const ssoBtn = layer.querySelector('#gateSSO');
  if (ssoBtn) {
    fetch('/api/auth/oidc/status', { credentials: 'same-origin', headers: { Accept: 'application/json' } })
      .then((r) => (r.ok ? r.json() : null))
      .then((j) => {
        if (j && j.enabled) {
          if (j.label) ssoBtn.textContent = j.label;
          ssoBtn.hidden = false;
        }
      }).catch(() => { /* 探测失败不显示入口 */ });
  }
  layer.querySelector('#loginTheme').onclick = () => {
    applyTheme(document.documentElement.dataset.theme === 'dark' ? 'light' : 'dark');
  };

  const showErr = (msg) => {
    err.textContent = msg;
    err.classList.add('show');
    // 重新触发抖动动画：先移除类、强制 reflow、再加回
    card.classList.remove('shake');
    void card.offsetWidth;
    card.classList.add('shake');
  };
  // 用户开始修正输入时收起上一次的错误提示，避免旧错误一直挂在表单上。
  layer.querySelector('#gateForm').addEventListener('input', () => { err.classList.remove('show'); });

  $('#gateForm').onsubmit = async (e) => {
    e.preventDefault();
    const d = formData(e.target);
    const identifier = String(d.identifier || '').trim();
    const password = String(d.password || '');
    const totp = String(d.totp || '').trim();
    if (!identifier || !password) {
      showErr('请输入用户名/邮箱和密码。');
      return;
    }
    btn.disabled = true;
    btn.innerHTML = '<span class="spin" aria-hidden="true"></span>正在登录…';
    err.classList.remove('show');
    try {
      const r = await fetch('/api/auth/login', {
        method: 'POST',
        credentials: 'same-origin',
        headers: {
          Accept: 'application/json',
          'Content-Type': 'application/json',
          'X-Requested-With': 'XMLHttpRequest',
        },
        body: JSON.stringify({ identifier, password, totp }),
      });
      let data = null;
      try { data = await r.json(); } catch (ex) { /* 错误页可能不是 JSON */ }
      if (r.status === 401) {
        const wrap = layer.querySelector('#gateTotpWrap');
        if (data && (data.totpRequired || !wrap.hidden)) {
          wrap.hidden = false;
          const totpInp = layer.querySelector('#gateTotp');
          totpInp.focus();
          totpInp.select();
          showErr((data && data.error) || '动态验证码错误。');
          return;
        }
        showErr('用户名或密码错误，请核对后重试。');
        passInp.value = '';
        passInp.focus();
        return;
      }
      if (r.status === 429) {
        showErr('尝试次数过多，请稍后再试。');
        return;
      }
      if (r.status === 503) {
        showErr('面板登录未启用，请联系服务端管理员。');
        return;
      }
      if (!r.ok) {
        showErr((data && data.error) || ('服务端返回 HTTP ' + r.status + '，请稍后再试。'));
        return;
      }
      state.authenticated = true;
      state.authRequired = false;
      state.user = (data && data.user) || { username: identifier, email: '' };
      state.data = {};
      closeLoginLayer();
      updateUserMenu();
      toast('已登录');
      render();
    } catch (ex) {
      showErr('无法连接服务端：' + ex.message);
    } finally {
      btn.disabled = false;
      btn.textContent = '登 录';
    }
  };

  // 从 SSO 回调失败跳回（/?oidc=error&code=...）：在登录层显示对应提示并清理地址栏。
  const oidcParams = new URLSearchParams(location.search);
  if (oidcParams.get('oidc') === 'error') {
    const SSO_ERRORS = {
      state: 'SSO 登录状态已失效或被中断，请重新点击 SSO 登录。',
      denied: '已在身份提供方取消授权。',
      provider: '暂时无法连接身份提供方，请稍后重试或改用密码登录。',
      exchange: '身份提供方返回的授权无效，请重试。',
      token: '身份令牌校验失败，请联系主账号检查 SSO 配置。',
      domain: '该邮箱域名不在允许登录的范围内。',
      disabled: '该账号已被禁用，请联系主账号。',
      no_account: '该 SSO 账号尚未开通，请联系主账号创建成员或开启自动开通。',
      limit: '团队成员数量已达上限，无法自动开通。',
      account_conflict: '该邮箱与现有账号冲突，无法自动开通。',
    };
    const code = oidcParams.get('code') || '';
    showErr(SSO_ERRORS[code] || ('SSO 登录失败（' + (code || '未知原因') + '），请重试或改用密码登录。'));
    try { history.replaceState(null, '', location.pathname + location.hash); } catch (ex) { /* 隐私模式忽略 */ }
  }
  markOffline();
}

export async function doLogout() {
  try {
    await fetch('/api/auth/logout', {
      method: 'POST',
      credentials: 'same-origin',
      headers: { Accept: 'application/json', 'X-Requested-With': 'XMLHttpRequest' },
    });
  } catch (e) { /* 网络失败也要在本地退出 */ }
  state.authenticated = false;
  state.authRequired = true;
  state.user = null;
  state.data = {};
  updateUserMenu();
  closeUserPop();
  toast('已退出登录');
  render();
}

// 错误态文案按「用户能采取的动作」分流：所有错误都提示"服务端没启动"
// 会把 403/500/超时全部引向错误方向（还会暴露默认端口这种内部细节）。
function renderErrorHTML(e) {
  const status = e && e.status;
  let title = '数据加载失败';
  let hint = '请稍后重试';
  if (status === 403) {
    title = '没有权限';
    hint = '当前登录身份无权访问该数据，请重新登录或换用管理员账号';
  } else if (status === 404) {
    title = '内容不存在';
    hint = '请求的节点或资源可能已被删除，请返回上一页重试';
  } else if (status >= 500) {
    title = '服务端内部错误';
    hint = '服务仍在运行但处理失败，请查看 rollcall-server 日志排查（HTTP ' + status + '）';
  } else if (status) {
    hint = '请求未成功（HTTP ' + status + '），请稍后重试';
  } else if (e && e.name === 'AbortError') {
    title = '请求超时';
    hint = '服务端响应过慢，请检查网络或稍后重试';
  } else {
    title = '无法连接服务端';
    hint = '请确认服务仍在运行，且当前反向代理 / 隧道可以访问';
  }
  const detail = e && e.message ? `<div class="err-detail">${esc(e.message)}</div>` : '';
  return `<div class="panel error-state">
      <div class="err-title">${esc(title)}</div>
      <div class="err-hint">${esc(hint)}</div>
      ${detail}
      <div class="err-actions">
        <button class="btn sm primary" id="errRetry" type="button">重新加载</button>
        <button class="btn sm" id="errHome" type="button">回到概览</button>
      </div>
    </div>`;
}

export async function render() {
  // 渲染是异步的（含最多 12 秒的请求超时）。期间的导航/刷新请求先记下来，
  // 等当前渲染结束后补跑，不能直接丢掉——否则点击导航后页面停在旧视图。
  if (state.rendering) {
    state.renderPending = true;
    return;
  }
  if (state.authRequired) {
    showLoginGate();
    return;
  }
  // 任何一次成功渲染都意味着鉴权已通过：确保登录层退场。
  state.rendering = true;
  closeLoginLayer();
  // 幂等：连接已存在时内部直接返回，不会重复建连。
  if (window.__ensureStream) window.__ensureStream();
  const hash = location.hash.replace(/^#\/?/, '') || 'overview';
  // 节点详情支持 #/nodes/<id>?range=7d：刷新/分享后保留所选区间。
  const qIdx = hash.indexOf('?');
  const pathPart = qIdx >= 0 ? hash.slice(0, qIdx) : hash;
  const hashQuery = new URLSearchParams(qIdx >= 0 ? hash.slice(qIdx + 1) : '');
  const [route, param] = pathPart.split('/');
  state.route = route;
  state.param = param || null;
  if (route === 'nodes' && param) {
    const r = hashQuery.get('range');
    if (VALID_RANGES.includes(r)) state.range = r;
  }

  const meta = ROUTES[route];
  if (meta) {
    $('#pageTitle').textContent = meta.title;
    $('#pageSub').textContent = meta.sub;
    setActiveNav(route);
  }
  // 搜索只对支持筛选的列表页展示，避免在设置/状态页输入后毫无反应。
  const searchBox = $('.topbar .search');
  if (searchBox) {
    searchBox.hidden = (route === 'nodes' && param) || !(meta && meta.search);
    if (meta && meta.search) $('#searchInput').placeholder = meta.search;
  }
  const searchToggle = $('#searchToggle');
  if (searchToggle) {
    // 移动端搜索按钮与搜索框同显同隐：无检索的页面（设置/状态页/详情页）不显示入口
    searchToggle.hidden = !searchBox || searchBox.hidden;
    searchToggle.setAttribute('aria-expanded', 'false');
  }
  const topbarEl = $('.topbar');
  if (topbarEl) topbarEl.classList.remove('search-open');

  $('#view').setAttribute('aria-busy', 'true');
  try {
    if (meta && ADMIN_ONLY_ROUTES.indexOf(route) >= 0 && !isAdminRole()) {
      // 服务端同样会以 403 拒绝（角色不足）：这里只做界面提示，避免整页报错。
      $('#view').innerHTML = `<div class="panel panel-pad"><div class="empty">当前角色（${esc(ROLE_LABELS[userRole()] || userRole())}）无权访问「${esc(meta.title)}」页面；该页面需要管理员或主账号权限。</div></div>`;
    } else if (route === 'nodes' && param) {
      $('#pageTitle').textContent = '节点详情';
      $('#pageSub').textContent = '历史趋势与系统信息';
      setActiveNav('nodes');
      await viewNodeDetail(param);
    } else if (meta) {
      await meta.fn();
    } else {
      location.hash = '#/overview';
    }
    markSynced();
  } catch (e) {
    if (e && e.status === 401) {
      showLoginGate();
      return;
    }
    $('#view').innerHTML = renderErrorHTML(e);
    markOffline();
    const retry = $('#errRetry');
    if (retry) retry.onclick = () => render();
    const home = $('#errHome');
    if (home) home.onclick = () => { location.hash = '#/overview'; };
  } finally {
    $('#view').removeAttribute('aria-busy');
    state.rendering = false;
    if (state.renderPending) {
      state.renderPending = false;
      render();
    }
  }
}

/* ---------------- 主题 ---------------- */

export const THEME_DEFAULT_ACCENT = '#2f5d8a';
export const THEME_DEFAULT_ACCENT_DARK = '#6ea8d8';

function themeRgb(hex) {
  const m = /^#([0-9a-f]{6})$/i.exec(hex || '');
  if (!m) return null;
  const n = parseInt(m[1], 16);
  return [(n >> 16) & 255, (n >> 8) & 255, n & 255];
}

function themeMix(rgb, amount) {
  return rgb.map((v) => Math.round(v + (255 - v) * amount));
}

// 只写入白名单变量；服务端从不下发 CSS 文本，这里也不拼接到 <style>。
export function applyThemeVars(mode) {
  const root = document.documentElement;
  const t = serverTheme;
  const accent = t ? (mode === 'dark' ? (t.accentDark || THEME_DEFAULT_ACCENT_DARK) : (t.accent || THEME_DEFAULT_ACCENT)) : '';
  const rgb = themeRgb(accent);
  if (rgb) {
    root.style.setProperty('--accent', accent);
    root.style.setProperty('--accent-2', '#' + themeMix(rgb, mode === 'dark' ? 0.22 : 0.16)
      .map((v) => v.toString(16).padStart(2, '0')).join(''));
    root.style.setProperty('--accent-soft', `rgba(${rgb.join(', ')}, ${mode === 'dark' ? 0.12 : 0.09})`);
  } else {
    root.style.removeProperty('--accent');
    root.style.removeProperty('--accent-2');
    root.style.removeProperty('--accent-soft');
  }
  if (t && t.radius !== null && t.radius !== undefined && t.radius !== '') {
    root.style.setProperty('--r', Number(t.radius) + 'px');
  } else {
    root.style.removeProperty('--r');
  }
  if (t && t.compact) root.dataset.density = 'compact';
  else delete root.dataset.density;
}

async function loadServerTheme() {
  try {
    const r = await fetch('/api/theme', { headers: { Accept: 'application/json' } });
    if (!r.ok) return;
    setServerTheme(await r.json());
    applyThemeVars(document.documentElement.dataset.theme || 'light');
  } catch (e) { /* 外观是增强功能，拉取失败不影响主流程 */ }
}

function applyTheme(t, persist = true) {
  document.documentElement.dataset.theme = t;
  if (persist) lsSet(LS_THEME, LS_THEME_LEGACY, t);
  applyThemeVars(t);
  const icon = $('#themeIcon');
  const text = $('.sidebar-foot .btn-text');
  if (t === 'dark') {
    icon.innerHTML = '<circle cx="12" cy="12" r="4.2"/><path d="M12 2v2M12 20v2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M2 12h2M20 12h2M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4"/>';
    if (text) text.textContent = '浅色模式';
  } else {
    icon.innerHTML = '<path d="M21 12.8A9 9 0 1111.2 3a7 7 0 009.8 9.8z"/>';
    if (text) text.textContent = '深色模式';
  }
  const loginIcon = $('#loginThemeIcon');
  if (loginIcon) loginIcon.innerHTML = icon.innerHTML;
  const loginBtn = $('#loginTheme');
  if (loginBtn) {
    const label = t === 'dark' ? '切换到浅色模式' : '切换到深色模式';
    loginBtn.title = label;
    loginBtn.setAttribute('aria-label', label);
  }
}

/* ---------------- 启动 ---------------- */

export function updateUserMenu() {
  const u = state.user || {};
  const name = u.username || 'admin';
  const initial = (name.trim()[0] || 'A').toUpperCase();
  const avatar = $('#userAvatar');
  if (avatar) avatar.textContent = initial;
  const label = $('#userName');
  if (label) label.textContent = name;
  const popName = $('#userPopName');
  if (popName) popName.textContent = name;
  const popEmail = $('#userPopEmail');
  if (popEmail) popEmail.textContent = (ROLE_LABELS[userRole()] || userRole()) + ' · ' + (u.email || '未设置邮箱');
  applyRoleNav();
}

function closeUserPop() {
  const pop = $('#userPop');
  if (pop) pop.classList.remove('open');
  const btn = $('#userBtn');
  if (btn) btn.setAttribute('aria-expanded', 'false');
}

// 首屏先查会话：未登录直接显示登录页，避免先渲染一屏 401 骨架。
async function initSession() {
  try {
    const r = await fetch('/api/auth/session', {
      headers: { Accept: 'application/json' },
      credentials: 'same-origin',
    });
    if (!r.ok) throw new Error('HTTP ' + r.status);
    const d = await r.json();
    state.authenticated = !!d.authenticated;
    state.user = d.user || null;
    state.serverVersion = d.serverVersion || '';
  } catch (e) {
    state.authenticated = false;
    state.user = null;
    state.serverVersion = '';
  }
  state.authRequired = !state.authenticated;
  updateUserMenu();
}

async function boot() {
  const params = new URLSearchParams(location.search);

  const qTheme = params.get('theme');
  const lsTheme = lsGet(LS_THEME, LS_THEME_LEGACY);
  const hadThemePref = qTheme === 'dark' || qTheme === 'light' || !!lsTheme;
  applyTheme(qTheme === 'dark' || qTheme === 'light' ? qTheme
    : (lsTheme || (matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light')));

  loadServerTheme().then(() => {
    // 服务端模式只是默认值：用户手动切换过就尊重本机选择。
    if (!hadThemePref && serverTheme &&
        (serverTheme.mode === 'light' || serverTheme.mode === 'dark')) {
      applyTheme(serverTheme.mode, false);
    }
  });

  $('#themeBtn').onclick = () => {
    applyTheme(document.documentElement.dataset.theme === 'dark' ? 'light' : 'dark');
  };

  const refreshBtn = $('#refreshBtn');
  if (refreshBtn) {
    refreshBtn.onclick = async () => {
      if (refreshBtn.classList.contains('spinning')) return;
      refreshBtn.classList.add('spinning');
      refreshBtn.setAttribute('aria-busy', 'true');
      state.data = {};
      try { await render(); } finally {
        refreshBtn.classList.remove('spinning');
        refreshBtn.removeAttribute('aria-busy');
      }
    };
  }

  // 跳到主要内容：直接移焦点到 main，不走 #hash（hash 会被当成路由解析并跳回概览）
  const skipLink = $('#skipLink');
  if (skipLink) {
    skipLink.onclick = (e) => {
      e.preventDefault();
      const main = $('#mainContent');
      if (main) { main.focus(); main.scrollIntoView({ block: 'start' }); }
    };
  }

  const userBtn = $('#userBtn');
  if (userBtn) {
    userBtn.onclick = (e) => {
      e.stopPropagation();
      const pop = $('#userPop');
      const open = !pop.classList.contains('open');
      pop.classList.toggle('open', open);
      userBtn.setAttribute('aria-expanded', open ? 'true' : 'false');
    };
    document.addEventListener('click', (e) => {
      const menu = $('#userMenu');
      if (menu && !menu.contains(e.target)) closeUserPop();
    });
  }
  const topLogout = $('#userLogoutBtn');
  if (topLogout) topLogout.onclick = doLogout;
  const shortcutsBtn = $('#userShortcutsBtn');
  if (shortcutsBtn) shortcutsBtn.onclick = () => { closeUserPop(); openShortcutsHelp(); };
  const cmdMenuBtn = $('#userCommandBtn');
  if (cmdMenuBtn) cmdMenuBtn.onclick = () => { closeUserPop(); openCommandPalette(); };

  let st;
  const searchInput = $('#searchInput');
  const searchClear = $('#searchClear');
  const syncSearchClear = () => { if (searchClear) searchClear.hidden = !searchInput.value; };
  searchInput.addEventListener('input', (e) => {
    const next = e.target.value.trim().toLowerCase();
    // 检索条件变了，分页必须回到第 1 页。否则用户会停在旧页码上，
    // 而新结果集更短时会被"夹到最后一页"——看到的是最旧的那几条匹配，
    // 看起来像检索结果排序错了。
    if (next !== state.search) {
      state.search = next;
      state.alertPage = 1;
      state.alertRecPage = 1;
      state.auditPage = 1;
      state.nodeCardLimit = 0;
    }
    syncSearchClear();
    clearTimeout(st);
    st = setTimeout(render, 180);
  });
  if (searchClear) {
    searchClear.onclick = () => {
      clearTimeout(st);
      searchInput.value = '';
      syncSearchClear();
      clearSearch();
      searchInput.focus();
    };
  }
  // 移动端（≤720px）顶栏把搜索框收成一个图标按钮，点开后以整行浮层展开。
  const topbar = $('.topbar');
  const searchToggleBtn = $('#searchToggle');
  const setSearchOpen = (open) => {
    if (!topbar || !searchToggleBtn) return;
    topbar.classList.toggle('search-open', open);
    searchToggleBtn.setAttribute('aria-expanded', open ? 'true' : 'false');
    if (open) searchInput.focus();
  };
  if (searchToggleBtn) {
    searchToggleBtn.onclick = (e) => {
      e.stopPropagation();
      setSearchOpen(!topbar.classList.contains('search-open'));
    };
  }
  document.addEventListener('click', (e) => {
    if (!topbar || !topbar.classList.contains('search-open')) return;
    if (topbar.contains(e.target)) return;
    setSearchOpen(false);
  });
  window.addEventListener('resize', () => { if (window.innerWidth > 720) setSearchOpen(false); });
  // 空状态里的「清除检索」按钮（列表内重新渲染，用事件委托绑定）
  document.addEventListener('click', (e) => {
    const btn = e.target.closest && e.target.closest('[data-clear-search]');
    if (!btn) return;
    clearTimeout(st);
    if (searchInput) searchInput.value = '';
    syncSearchClear();
    clearSearch();
  });

  document.addEventListener('keydown', (e) => {
    // Ctrl / Cmd + K：命令面板（页面跳转 / 常用操作）。已打开时再按一次关闭；
    // 其它弹窗打开期间不叠加，避免焦点被抢。
    if ((e.ctrlKey || e.metaKey) && !e.altKey && (e.key === 'k' || e.key === 'K')) {
      e.preventDefault();
      const openCmd = document.querySelector('.cmd-modal');
      if (openCmd) {
        const mask = openCmd.closest('.modal-mask');
        if (mask && typeof mask.onclick === 'function') mask.click();
      } else if (!dialogStack.length) {
        openCommandPalette();
      }
      return;
    }
    // 弹窗打开时优先服务弹窗：Esc 关闭最上层、Tab 圈定在弹窗内；
    // 其余快捷键与全局导航一律不触发（否则在弹窗按钮上按 g 会跳回概览）。
    if (dialogStack.length) {
      if (e.key === 'Escape') { e.preventDefault(); closeTopDialog(); }
      else if (e.key === 'Tab') { trapDialogFocus(e); }
      return;
    }
    // 带 Ctrl / Cmd / Alt 的浏览器组合键（Ctrl+R 刷新、Ctrl+T 新标签、Cmd+G 查找）不拦截
    if (e.ctrlKey || e.metaKey || e.altKey) return;
    const tag = e.target && e.target.tagName;
    if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || (e.target && e.target.isContentEditable)) {
      if (e.key === 'Escape') {
        if (e.target.id === 'searchInput') {
          clearTimeout(st);
          e.target.value = '';
          syncSearchClear();
          clearSearch();
        }
        e.target.blur();
      }
      return;
    }
    if (e.key === 'Escape') {
      if (topbar && topbar.classList.contains('search-open')) {
        setSearchOpen(false);
        if (searchToggleBtn) searchToggleBtn.focus();
        return;
      }
      if ($('#userPop') && $('#userPop').classList.contains('open')) { closeUserPop(); return; }
    }
    if (e.key === '/') {
      const box = $('.topbar .search');
      if (!box || box.hidden) return;
      e.preventDefault();
      searchInput.focus();
      searchInput.select();
      return;
    }
    if (e.key === 't' || e.key === 'T') { const b = $('#themeBtn'); if (b) b.click(); return; }
    if (e.key === 'r' || e.key === 'R') { if (refreshBtn) refreshBtn.click(); return; }
    if (e.key === 'g' || e.key === 'G') { location.hash = '#/overview'; return; }
    if (e.key === '?') { e.preventDefault(); openShortcutsHelp(); }
  });

  // 移动端「更多」浮层（≤720px）：状态页/审计/设置收进浮层，避免底部栏挤 9 项
  const moreBtn = $('#navMoreBtn');
  const moreMenu = $('#navMoreMenu');
  const setMoreOpen = (open) => {
    if (!moreBtn || !moreMenu) return;
    moreMenu.hidden = !open;
    moreBtn.setAttribute('aria-expanded', open ? 'true' : 'false');
  };
  if (moreBtn && moreMenu) {
    moreBtn.onclick = (e) => { e.stopPropagation(); setMoreOpen(moreMenu.hidden); };
    moreMenu.addEventListener('click', (e) => {
      if (e.target.closest && e.target.closest('a')) setMoreOpen(false);
    });
    document.addEventListener('click', (e) => {
      if (moreMenu.hidden) return;
      if (moreMenu.contains(e.target) || moreBtn.contains(e.target)) return;
      setMoreOpen(false);
    });
    // 竖屏转横屏/放大窗口后浮层失去意义，收起避免遮挡内容
    window.addEventListener('resize', () => { if (window.innerWidth > 720) setMoreOpen(false); });
    document.addEventListener('keydown', (e) => {
      if (e.key === 'Escape' && !moreMenu.hidden) { setMoreOpen(false); moreBtn.focus(); }
    });
  }
  window.addEventListener('hashchange', () => { setMoreOpen(false); render(); });

  // 手工 createElement 的弹窗（迁移、接入向导、账号编辑等）也走同一套增强
  new MutationObserver((muts) => {
    muts.forEach((m) => m.addedNodes.forEach((n) => {
      if (n && n.nodeType === 1 && n.classList && n.classList.contains('modal-mask')) enhanceDialog(n);
    }));
  }).observe(document.body, { childList: true });

  await initSession();
  document.body.classList.remove('auth-checking');
  render();

  // ---- 数据页静默轮询 ----
  // 概览/节点列表每 5 秒比对一次数据：只有内容变化才重绘。
  // Agent 默认 30 秒上报一次；5 秒一轮能把"刚上报的数据"尽快显示出来。
  // 每次成功拉取都会刷新顶栏的同步时间——即使指标没变，用户也能看到页面在更新。
  const LIVE_ROUTES = ['overview', 'nodes'];
  const modalOpen = () => !!document.querySelector('dialog[open], .modal-mask');
  // 表单页重绘会重建输入区，正在编辑时先不打断。
  const formBusy = () => {
    if (modalOpen()) return true;
    const el = document.activeElement;
    return !!el && /^(INPUT|TEXTAREA|SELECT)$/.test(el.tagName);
  };
  // 节点列表的勾选状态存在 DOM 里，重绘会清空批量操作的选择。
  const listBusy = () => modalOpen() || !!document.querySelector('#view .row-sel:checked');
  const tickLive = async () => {
    if (document.hidden || state.authRequired || !state.authenticated) return;
    if (LIVE_ROUTES.indexOf(state.route) < 0) return;
    if (state.route === 'nodes' && state.param) return; // 详情页单独节奏
    if (state.rendering) return;
    try {
      // 后台轮询传 background：不触发顶栏全局进度条，避免每 30 秒闪一下
      const [ov, nodes] = await Promise.all([api('/api/overview', { background: true }), api('/api/nodes', { background: true })]);
      markSynced();
      const sig = JSON.stringify([ov, nodes]);
      if (sig !== state.liveSig) {
        state.liveSig = sig;
        // 节点列表视图直接复用这次拉到的数据；否则 viewNodes 会读到旧缓存，
        // 每 5 秒用同一份旧数据重绘（并丢掉本次刷新）。
        state.data.nodes = nodes;
        state.livePending = true;
      }
      if (!state.livePending) return; // 数据没变，不重绘
      if (modalOpen()) return;
      // 列表页优先原位更新变化的行；结构变化（增删节点、筛选结果、告警集合）才整页重绘。
      // 局部更新只替换数据列，勾选与操作列不动，已勾选时也能安全刷新。
      if (patchLive(ov, nodes)) {
        state.livePending = false;
        return;
      }
      // 退回整页重绘：会重建勾选列并清空批量选择，等用户取消勾选后再画。
      if (listBusy()) return;
      state.livePending = false;
      render();
    } catch (e) {
      // 轮询失败保持旧数据，等下一轮；连续 2 次失败才把顶栏切到「离线」，
      // 单次抖动（反代重启、切网）不制造惊吓。会话失效由 api() 内的 401 分支处理。
      if (e && e.status === 401) return;
      state.liveFails = (state.liveFails || 0) + 1;
      if (state.liveFails >= 2) markOffline();
    }
  };

  // 节点详情页每 30 秒兜底比对一次数据，SSE change 会立即触发它；
  // 图表只在内容变化时才重绘。注意它不能用上面的 tickLive —— 那条路径会跳过详情页。
  let detailFetching = false;
  const tickDetail = async () => {
    if (document.hidden || state.authRequired || !state.authenticated) return;
    if (!(state.route === 'nodes' && state.param)) return;
    if (state.rendering || detailFetching || modalOpen()) return;
    const id = state.param;
    const range = state.range;
    detailFetching = true;
    try {
      const pair = await Promise.all([
        api('/api/nodes/' + id, { background: true }),
        api(`/api/nodes/${id}/series?range=${range}`, { background: true }),
      ]);
      markSynced();
      const sig = JSON.stringify(pair);
      if (sig === state.detailSig) return;
      // 这轮请求发出后用户可能已切换区间（点击「30 天」时很常见）：
      // 结果属于旧区间，一旦交给 render 就会把新区间刚画好的图表盖回去，
      // 表现为「点了 30 天没反应，但地址栏已经变成 ?range=30d」。
      // 直接丢弃，下一轮 tick 会按新区间重新取数。
      if (range !== state.range) return;
      // 交给 viewNodeDetail 复用，避免重绘时再请求一次。
      state.detailCache = { key: id + '|' + range, detail: pair[0], series: pair[1], at: Date.now() };
      render();
    } catch (e) {
      // 与列表轮询一致：失败保留旧图，下一轮再试
    } finally {
      detailFetching = false;
    }
  };

  // SSE 负责"变更即推"，这里的兜底轮询只处理"时间流逝型"状态变化
  // （在线 → 掉线，没有任何写操作，无法被事件触发），30 秒足够。
  setInterval(tickLive, 30000);
  // 详情页同样由 SSE change 即时刷新（见下方监听）；这里只做「时间流逝型」
  // 状态（在线→掉线）的兜底，5 秒一轮的双请求降到 30 秒，减少一半轮询开销。
  setInterval(tickDetail, 30000);

  // ---- SSE：服务端主动通知"数据变了" ----
  // 为什么不是 WebSocket：EventSource 是浏览器原生能力，自动重连、
  // 带同源 Cookie、穿透反代，服务端用标准库就能实现（零依赖）。
  // 收到 change 后复用 tickLive 的签名比对逻辑，数据没变不会重绘，
  // 因此不会出现"每次上报都闪一下"。
  window.__ensureStream = function () {
    if (typeof EventSource === 'undefined') return;
    if (liveStream && liveStream.readyState !== 2) return;
    try {
      liveStream = new EventSource('/api/stream');
    } catch (e) {
      liveStream = null;
      return;
    }
    liveStream.addEventListener('change', function () { state.streamAlive = true; tickLive(); tickDetail(); });
    // hello / ping 表示实时通道恢复：如果之前显示「重连中」，立即恢复「实时」。
    const onStreamAlive = function () {
      state.streamAlive = true;
      const badge = $('#liveBadge');
      if (badge && badge.classList.contains('reconnecting')) markSynced();
    };
    liveStream.addEventListener('hello', onStreamAlive);
    liveStream.addEventListener('ping', onStreamAlive);
    liveStream.addEventListener('open', function () { state.streamAlive = true; });
    liveStream.onerror = function () {
      // readyState=2 表示浏览器已放弃重连（例如 401/服务端不支持）；
      // readyState=0 表示正在自动重连 —— 顶栏显示「重连中」，不让用户
      // 以为页面还在实时更新。不要死循环重连，等下一次成功渲染再重建。
      state.streamAlive = false;
      const badge = $('#liveBadge');
      const closed = !liveStream || liveStream.readyState === 2;
      if (badge && !badge.classList.contains('live-off')) {
        if (closed) markOffline();
        else markReconnecting();
      }
      if (closed) {
        if (liveStream) liveStream.close();
        liveStream = null;
      }
    };
  };
  window.__closeStream = function () {
    if (liveStream) {
      liveStream.close();
      liveStream = null;
    }
    state.streamAlive = false;
  };
  // 页面卸载/进入往返缓存前主动关闭 SSE：Chromium 同源 HTTP/1.1 连接上限为 6，
  // 实测连续整页刷新 5 次后旧 EventSource 连接仍占着连接池，新页面的
  // /api/admin/settings 等请求被排队约 10 秒（面板停在加载骨架）。
  // pagehide 在 beforeunload/unload 之前且对 bfcache 友好；close() 是幂等的。
  window.addEventListener('pagehide', function () {
    if (window.__closeStream) window.__closeStream();
  });
  // 暴露给运维/调试：不开 DevTools 也能从控制台手动触发一次刷新。
  window.__tickLive = tickLive;
  // 启动时就尝试建连。不能只依赖 render()：render 是异步的，
  // 若它先于本段定义执行（脚本尚未跑到这里），那一次调用会被跳过，
  // 而之后没有数据变化就不会再 render —— SSE 整场都不会建立。
  setTimeout(function () { if (window.__ensureStream) window.__ensureStream(); }, 0);

  // 切回标签页/窗口获得焦点时立即刷新一次，不用等下一个 5 秒
  const tickNow = () => { tickLive(); tickDetail(); };
  document.addEventListener('visibilitychange', () => {
    if (!document.hidden) tickNow();
  });
  window.addEventListener('focus', tickNow);

  // 其它页面（设置、规则、令牌等含表单）保持 30 秒整体重绘，避免打断编辑
  setInterval(() => {
    if (document.hidden || state.authRequired) return;
    if (LIVE_ROUTES.indexOf(state.route) >= 0) return;
    if (formBusy()) return;
    render();
  }, 30000);
}

boot();

// 图表与表格增强：都依赖 #view 内新渲染出的 DOM，
// 用 MutationObserver 比在每个视图函数尾部手动调用更不容易漏。
// rAF 在窗口被完全遮挡 / 后台标签页时会被浏览器暂停（visibilityState 仍是
// visible），只挂 rAF 会让增强整段丢失——加 setTimeout 兜底通道；
// 两个通道都跑也安全：enhanceTables 幂等，bindChartHover 有 chartBound 守卫。
bindChartHover();
new MutationObserver(() => {
  requestAnimationFrame(() => {
    bindChartHover();
    enhanceTables();
  });
  setTimeout(() => {
    bindChartHover();
    enhanceTables();
  }, 60);
}).observe($('#view'), { childList: true, subtree: true });

// openShortcutsHelp 键盘快捷键说明（按 ? 或账号菜单打开）。
function openShortcutsHelp() {
  const rows = [
    ['Ctrl / ⌘ + K', '打开命令面板（页面跳转与常用操作）'],
    ['/', '聚焦顶栏搜索框（当前页面支持检索时）'],
    ['T', '切换浅色 / 深色主题'],
    ['R', '立即刷新当前页面数据'],
    ['G', '回到概览'],
    ['?', '打开本快捷键说明'],
    ['Esc', '关闭弹窗 / 退出输入框 / 清空搜索'],
    ['Tab', '在弹窗内循环移动焦点'],
  ];
  return openDialog('键盘快捷键', `
    <p class="modal-sub">输入框获得焦点时不会触发单键快捷键；Ctrl / Cmd / Alt 组合键中只有命令面板（Ctrl/⌘ + K）会被接管，其余交给浏览器。</p>
    <dl class="shortcut-list">${rows.map(([k, v]) => `<dt><span class="kbd">${esc(k)}</span></dt><dd>${esc(v)}</dd>`).join('')}</dl>
    <div class="form-actions"><button class="btn primary" type="button" data-close>知道了</button></div>`);
}

// buildDiagnosticsText 汇总运行诊断信息：只在当前页面生成，不自动上报任何服务器。
function buildDiagnosticsText() {
  const errs = (typeof clientErrorLog !== 'undefined' ? clientErrorLog : []);
  const recentErrs = errs.slice(-10).map((e) => {
    const t = typeof toastClock === 'function' ? toastClock(e.ts) : '';
    const kind = e.kind === 'rejection' ? 'Promise 拒绝' : '脚本错误';
    return `- [${t}] ${kind}: ${e.message}` +
      (e.source ? ` @ ${e.source}:${e.line || 0}` : '') + (e.count > 1 ? ` ×${e.count}` : '');
  });
  const recentToasts = (typeof toastLog !== 'undefined' ? toastLog : []).slice(-8).map((t) => {
    const time = typeof toastClock === 'function' ? toastClock(t.ts) : '';
    const kind = t.kind === 'err' ? '错误' : t.kind === 'info' ? '提示' : '完成';
    return `- [${time}] ${kind}: ${t.msg}`;
  });
  return [
    'Rollcall 前端诊断信息',
    `生成时间: ${new Date().toISOString()}`,
    `服务端版本: ${state.serverVersion || '未知'}`,
    `页面: ${location.pathname}${location.hash}`,
    `视口: ${window.innerWidth}x${window.innerHeight} @${window.devicePixelRatio || 1}x`,
    `浏览器: ${navigator.userAgent}`,
    `在线: ${navigator.onLine ? '是' : '否'} · 实时通道: ${state.streamAlive ? '已连接' : '未连接'} · 连续轮询失败: ${state.liveFails || 0}`,
    `渲染状态: ${state.rendering ? '渲染中' : '空闲'} · 弹窗数: ${document.querySelectorAll('.modal-mask').length}`,
    '',
    `最近前端错误（${recentErrs.length}）：`,
    ...(recentErrs.length ? recentErrs : ['- 无']),
    '',
    `最近操作通知（${recentToasts.length}）：`,
    ...(recentToasts.length ? recentToasts : ['- 无']),
  ].join('\n');
}

// openDiagnosticsDialog 运行诊断弹窗：版本/连接状态/最近前端错误，一键复制。
function openDiagnosticsDialog() {
  const text = buildDiagnosticsText();
  const d = openDialog('运行诊断', `
    <p class="modal-sub">汇总服务端版本、连接状态与最近的前端错误，便于排查问题或反馈缺陷；
      诊断内容只在本页生成，不会自动上传。</p>
    <pre class="diag-pre" id="diagText" tabindex="0">${esc(text)}</pre>
    <div class="form-actions">
      <button class="btn" type="button" data-close>关闭</button>
      <button class="btn primary" type="button" id="diagCopy">复制诊断信息</button>
    </div>`);
  const btn = d.querySelector('#diagCopy');
  if (btn) btn.onclick = () => withBusy(btn, async () => {
    const okCopy = await copyText(text);
    toast(okCopy ? '诊断信息已复制到剪贴板' : '复制失败，请手动选中文本复制', okCopy ? 'ok' : 'err');
  });
}

// openCommandPalette 命令面板（Ctrl / Cmd + K）：页面跳转 + 常用操作，支持筛选与键盘选择。
function openCommandPalette() {
  if (document.querySelector('.cmd-modal')) return;
  const entries = Object.keys(ROUTES).map((k) => {
    const r = ROUTES[k];
    return {
      group: '页面',
      label: '前往' + r.title,
      hint: r.sub || '',
      key: '',
      run: () => {
        const h = '#/' + k;
        if (location.hash === h) render();
        else location.hash = h;
      },
    };
  });
  entries.push(
    { group: '操作', label: '切换深浅色主题', hint: '当前为' + (document.documentElement.dataset.theme === 'dark' ? '深色' : '浅色') + '主题', key: 'T',
      run: () => { const b = $('#themeBtn'); if (b) b.click(); } },
    { group: '操作', label: '刷新当前页面数据', hint: '重新拉取当前页接口', key: 'R',
      run: () => { const b = $('#refreshBtn'); if (b) b.click(); } },
    { group: '操作', label: '打开公开状态页', hint: '/status · 新标签页', key: '↗',
      run: () => { window.open('/status', '_blank', 'noopener'); } },
    { group: '操作', label: '打开监控面板', hint: '/monitor 大屏 · 新标签页', key: '↗',
      run: () => { window.open('/monitor', '_blank', 'noopener'); } },
    { group: '操作', label: '查看最近消息记录', hint: '本页最近 40 条操作反馈', key: '',
      run: () => { openToastHistory(); } },
    { group: '操作', label: '运行诊断', hint: '版本、连接状态与最近前端错误', key: '',
      run: () => { openDiagnosticsDialog(); } },
    { group: '操作', label: '键盘快捷键', hint: '查看全部单键快捷键', key: '?',
      run: () => { openShortcutsHelp(); } },
  );
  let filtered = entries.slice();
  let sel = 0;
  const d = openDialog('命令面板', `
    <div class="cmd-head">
      <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true"><circle cx="11" cy="11" r="7"/><path d="M20 20l-3.5-3.5"/></svg>
      <input class="cmd-input" id="cmdInput" type="text" placeholder="搜索页面或操作…" autocomplete="off" spellcheck="false" role="combobox" aria-expanded="true" aria-controls="cmdList" aria-autocomplete="list" aria-label="搜索页面或操作">
      <span class="kbd">Esc</span>
    </div>
    <div class="cmd-list" id="cmdList" role="listbox" aria-label="可用命令"></div>
    <div class="cmd-foot"><span>↑↓ 选择</span><span>Enter 执行</span><span>Esc 关闭</span></div>`);
  const modal = d.querySelector('.modal');
  if (modal) modal.classList.add('cmd-modal');
  const input = d.querySelector('#cmdInput');
  const list = d.querySelector('#cmdList');
  const paint = () => {
    if (!filtered.length) {
      list.innerHTML = '<div class="cmd-empty">没有匹配的页面或操作</div>';
      return;
    }
    let html = '';
    let lastGroup = '';
    filtered.forEach((it, i) => {
      if (it.group !== lastGroup) {
        html += `<div class="cmd-group">${esc(it.group)}</div>`;
        lastGroup = it.group;
      }
      html += `<button class="cmd-item${i === sel ? ' active' : ''}" type="button" role="option" aria-selected="${i === sel}" data-cmd-idx="${i}">
        <span class="cmd-label">${esc(it.label)}</span>
        <span class="cmd-hint">${esc(it.hint)}</span>
        ${it.key ? `<span class="kbd cmd-key">${esc(it.key)}</span>` : ''}
      </button>`;
    });
    list.innerHTML = html;
  };
  const setSel = (n) => {
    if (!filtered.length) return;
    sel = (n + filtered.length) % filtered.length;
    paint();
    const active = list.querySelector('.cmd-item.active');
    if (active && active.scrollIntoView) active.scrollIntoView({ block: 'nearest' });
  };
  const runAt = (i) => {
    const it = filtered[i];
    if (!it) return;
    d.close();
    try { it.run(); } catch (e) { toast('操作失败：' + e.message, 'err'); }
  };
  input.addEventListener('input', () => {
    const q = input.value.trim().toLowerCase();
    filtered = entries.filter((it) => (it.label + ' ' + it.hint).toLowerCase().includes(q));
    sel = 0;
    paint();
  });
  input.addEventListener('keydown', (e) => {
    if (e.key === 'ArrowDown') { e.preventDefault(); setSel(sel + 1); }
    else if (e.key === 'ArrowUp') { e.preventDefault(); setSel(sel - 1); }
    else if (e.key === 'Enter') { e.preventDefault(); runAt(sel); }
  });
  list.addEventListener('click', (e) => {
    const b = e.target.closest && e.target.closest('[data-cmd-idx]');
    if (!b) return;
    runAt(Number(b.dataset.cmdIdx));
  });
  list.addEventListener('mousemove', (e) => {
    const b = e.target.closest && e.target.closest('[data-cmd-idx]');
    if (!b) return;
    const i = Number(b.dataset.cmdIdx);
    if (i !== sel) { sel = i; paint(); }
  });
  paint();
  input.focus();
}

// showNezhaImport 从 Nezha 一键迁移：服务端拉取清单并批量建档，
// 结果弹窗复用批量导入的展示（每台的接入命令 + 跳过原因）。
// Nezha 令牌只在本次请求中使用，不落盘也不回显。
export function showNezhaImport() {
  if (!state.authenticated) { showLoginGate(); return; }
  const d = document.createElement('div');
  d.className = 'modal-mask';
  d.innerHTML = `<div class="modal" data-s="max-width:560px">
    <div class="modal-title">从 Nezha 迁移</div>
    <p class="modal-sub">填写 Nezha 主控地址与管理令牌（Nezha 后台「设置 → API 调用」里生成），
      面板会拉取服务器清单并批量建档。重名的节点自动跳过；监控数据由 Rollcall Agent 重新采集。</p>
    <form id="nezhaImportForm">
      <label class="field"><span class="field-label">Nezha 主控地址</span>
        <input name="url" type="text" placeholder="https://nezha.example.com" required></label>
      <label class="field"><span class="field-label">管理令牌</span>
        <input name="token" type="password" placeholder="Nezha 管理 API 令牌" required></label>
      <p class="field-hint">令牌只用于本次拉取，不会被保存或写入日志。导入完成后到节点列表逐台点「接入」执行安装命令。</p>
      <div class="form-actions">
        <button class="btn" type="button" id="nezhaCancel">取消</button>
        <button class="btn primary" type="submit" id="nezhaGo">拉取并导入</button>
      </div>
    </form>
  </div>`;
  document.body.appendChild(d);
  const close = () => d.remove();
  d.querySelector('#nezhaCancel').onclick = close;
  d.onclick = (e) => { if (e.target === d) close(); };
  d.querySelector('#nezhaImportForm').onsubmit = async (e) => {
    e.preventDefault();
    const btn = d.querySelector('#nezhaGo');
    setBusy(btn, true);
    btn.textContent = '拉取中…';
    try {
      const r = await adminApi('/api/admin/nodes/import/nezha', {
        method: 'POST',
        body: JSON.stringify({ url: e.target.url.value.trim(), token: e.target.token.value }),
      });
      close();
      toast(`已导入 ${r.created.length} 台（跳过 ${r.skipped.length}）`);
      showImportResult(r);
      viewNodes();
    } catch (err) {
      setBusy(btn, false);
      btn.textContent = '拉取并导入';
      toast('导入失败：' + err.message, 'err');
    }
  };
}

// Passkey 注册：WebAuthn create ceremony + 当前密码确认。
// base64url 转换与登录层同一套逻辑（各处独立定义，避免跨弹窗共享状态）。
export function showPasskeyRegisterDialog() {
  const b64urlToBytes = (s) => {
    const pad = s.length % 4 === 0 ? '' : '='.repeat(4 - (s.length % 4));
    const bin = atob(s.replace(/-/g, '+').replace(/_/g, '/') + pad);
    const out = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
    return out;
  };
  const bytesToB64url = (b) => {
    let bin = '';
    for (const c of b) bin += String.fromCharCode(c);
    return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
  };
  const d = openDialog('添加 Passkey', `
    <p class="modal-sub">浏览器会弹出认证器（设备指纹 / 安全密钥 / PIN）。注册成功后，
      这台设备可以直接登录面板，无需输入密码。</p>
    <label class="field"><span class="field-label">设备别名（可选）</span>
      <input name="pkName" type="text" maxlength="64" placeholder="例如：MacBook 触控 ID"></label>
    <label class="field"><span class="field-label">当前密码</span>
      <input name="pkPassword" type="password" autocomplete="current-password" required></label>
    <p class="field-hint">Passkey 绑定当前访问的域名（RP ID），换域名后需重新注册。</p>
    <div class="form-actions">
      <button class="btn" type="button" data-close>取消</button>
      <button class="btn primary" type="button" id="pkRegisterGo">开始注册</button>
    </div>`);
  d.querySelector('#pkRegisterGo').onclick = async () => {
    const name = d.querySelector('[name=pkName]').value.trim();
    const password = d.querySelector('[name=pkPassword]').value;
    const btn = d.querySelector('#pkRegisterGo');
    btn.disabled = true;
    btn.textContent = '等待认证器…';
    try {
      const begin = await adminApi('/api/admin/account/passkey/register/begin', {
        method: 'POST', body: JSON.stringify({ name }),
      });
      const cred = await navigator.credentials.create({
        publicKey: {
          challenge: b64urlToBytes(begin.challenge),
          rp: { id: begin.rpId, name: 'Rollcall' },
          user: {
            id: b64urlToBytes(begin.userId),
            name: begin.userName,
            displayName: begin.userName,
          },
          pubKeyCredParams: [{ type: 'public-key', alg: -7 }],
          timeout: begin.timeout || 120000,
          excludeCredentials: (begin.excludeCredentials || []).map((c) => ({
            id: b64urlToBytes(c.id), type: c.type,
          })),
          authenticatorSelection: {
            residentKey: 'required',
            userVerification: 'preferred',
          },
          attestation: 'none',
        },
      });
      const finishBody = {
        challengeId: begin.challengeId,
        name: name || (cred.id.slice(-8)),
        id: cred.id,
        type: cred.type,
        currentPassword: password,
        response: {
          clientDataJSON: bytesToB64url(new Uint8Array(cred.response.clientDataJSON)),
          attestationObject: bytesToB64url(new Uint8Array(cred.response.attestationObject)),
        },
      };
      const fin = await adminApi('/api/admin/account/passkey/register/finish', {
        method: 'POST', body: JSON.stringify(finishBody),
      });
      d.close();
      toast(`Passkey 已注册（共 ${fin.passkeys} 把）`);
      viewSettings();
    } catch (ex) {
      setBusy(btn, false);
      btn.textContent = '开始注册';
      if (ex && /NotAllowedError/.test(ex.message || String(ex))) {
        toast('认证器操作被取消或超时', 'err');
      } else {
        toast('注册失败：' + (ex.message || ex), 'err');
      }
    }
  };
}

export function showPasskeyRevokeDialog(credID, name) {
  const d = openDialog('吊销 Passkey', `
    <p class="modal-sub">吊销「${esc(name || '该凭据')}」后，对应设备将无法再用 Passkey 登录。此操作需当前密码确认。</p>
    <label class="field"><span class="field-label">当前密码</span>
      <input name="pkPassword" type="password" autocomplete="current-password" required></label>
    <div class="form-actions">
      <button class="btn" type="button" data-close>取消</button>
      <button class="btn danger" type="button" id="pkRevokeGo">吊销</button>
    </div>`);
  d.querySelector('#pkRevokeGo').onclick = async () => {
    const password = d.querySelector('[name=pkPassword]').value;
    try {
      const r = await adminApi('/api/admin/account/passkey/remove', {
        method: 'POST',
        body: JSON.stringify({ currentPassword: password, id: credID }),
      });
      d.close();
      toast(`已吊销（剩余 ${r.passkeys} 把）`);
      viewSettings();
    } catch (ex) {
      toast('吊销失败：' + (ex.message || ex), 'err');
    }
  };
}

// showAgentWizard 一站式接入向导：填台账 → 创建节点 → 直接给出安装命令。
// 以前要「设置页建节点 → 复制 JSON → 手拼 systemd」，现在三步并一步。
export function showAgentWizard() {
  if (!state.authenticated) { showLoginGate(); return; }
  const dlg = document.createElement('div');
  dlg.className = 'modal-mask';
  dlg.innerHTML = `<div class="modal" data-s="max-width:560px">
    <div class="modal-title">接入新节点</div>
    <p class="modal-sub">填写台账信息并创建，随后会生成一条在目标服务器上执行的安装命令。</p>
    <form id="wizardForm" class="form-grid">
      ${field('名称', 'name', '', { required: true, placeholder: '例如 腾讯云-上海' })}
      ${field('服务商', 'provider', '', { placeholder: '棉花云 / 腾讯云 …' })}
      ${field('位置', 'region', '', { placeholder: '美国 / 香港 …' })}
      ${field('分组', 'group', 'prod', { placeholder: 'prod / test / probe' })}
      ${field('到期日', 'expireAt', '', { placeholder: '2027-06-01' })}
      ${field('年付价', 'price', '', { type: 'number', placeholder: '11.00' })}
      ${selectField('币种', 'currency', 'USD', [{ v: 'USD', t: 'USD ($)' }, { v: 'CNY', t: 'CNY (¥)' }])}
      <div class="form-actions">
        <button class="btn" type="button" id="wizCancel">取消</button>
        <button class="btn primary" type="submit">创建并生成命令</button>
      </div>
    </form>
  </div>`;
  document.body.appendChild(dlg);
  const close = () => dlg.remove();
  dlg.querySelector('#wizCancel').onclick = close;
  dlg.onclick = (e) => { if (e.target === dlg) close(); };
  dlg.querySelector('#wizardForm').onsubmit = async (e) => {
    e.preventDefault();
    const d = formData(e.target);
    const btn = e.target.querySelector('button[type=submit]');
    setBusy(btn, true);
    try {
      const r = await adminApi('/api/admin/nodes', { method: 'POST', body: JSON.stringify({
        name: d.name, provider: d.provider, region: d.region, group: d.group,
        expireAt: d.expireAt, price: Number(d.price) || 0, currency: d.currency,
      }) });
      close();
      showAgentConfig(r);
      // 刷新当前视图，让新节点立刻出现在列表
      if (typeof render === 'function') render();
    } catch (err) {
      setBusy(btn, false);
      toast('创建失败：' + err.message, 'err');
    }
  };
}
