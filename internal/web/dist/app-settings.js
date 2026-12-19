/* Rollcall 管理台模块（按原 app.js 分区行号切分，浏览器按加载顺序执行）
 * 零构建链：这些文件由 go:embed 直接分发，无打包/转译步骤。
 * 加载顺序见 index.html：app-core → app-tables → app-ui → app-views → app-settings → app.js
 */
'use strict';
/* ---------------- 设置 / 管理 ---------------- */

// 主题偏好仍保存在本机；管理会话由服务端 HttpOnly Cookie 承载，
// 前端不再保存任何凭证。
const LS_THEME = 'rollcall-theme';
const LS_THEME_LEGACY = 'probe-theme';

// 服务端下发的外观配置（仅固定字段）。用户本机手动切换模式仍优先，
// 强调色 / 圆角 / 密度则始终跟随运营配置。
let serverTheme = null;

function lsGet(key, legacy) {
  return localStorage.getItem(key) || localStorage.getItem(legacy) || '';
}
function lsSet(key, legacy, v) {
  localStorage.setItem(key, v);
  localStorage.removeItem(legacy); // 迁移后清掉旧 key，避免两份不一致
}

// 登录后所有管理请求都靠同源 Cookie；写操作额外带 X-Requested-With，
// 与服务端的 CSRF 校验配套。
async function adminApi(path, opts = {}) {
  const method = (opts.method || 'GET').toUpperCase();
  const headers = { Accept: 'application/json', ...(opts.headers || {}) };
  if (opts.body != null) headers['Content-Type'] = 'application/json';
  if (method !== 'GET' && method !== 'HEAD') headers['X-Requested-With'] = 'XMLHttpRequest';
  const r = await fetch(path, {
    ...opts,
    headers,
    credentials: 'same-origin',
  });
  const txt = await r.text();
  let data = null;
  try { data = txt ? JSON.parse(txt) : null; } catch (e) { data = { raw: txt }; }
  if (r.status === 401) authLost();
  if (!r.ok) {
    const err = new Error((data && (data.error || data.message)) || ('HTTP ' + r.status));
    err.status = r.status;
    throw err;
  }
  return data;
}

let toastTimer = null;
function toast(msg, kind = 'ok') {
  let el = document.getElementById('toast');
  if (!el) {
    el = document.createElement('div');
    el.id = 'toast';
    el.className = 'toast';
    // 读屏用户的操作结果反馈：toast 是唯一的成功/失败提示通道，必须可播报
    el.setAttribute('role', 'status');
    el.setAttribute('aria-live', 'polite');
    document.body.appendChild(el);
  }
  el.textContent = msg;
  el.className = 'toast show ' + kind;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => { el.className = 'toast'; }, 3200);
}

function field(label, name, value, opts = {}) {
  const type = opts.type || 'text';
  const ph = opts.placeholder ? ` placeholder="${esc(opts.placeholder)}"` : '';
  const req = opts.required ? ' required' : '';
  const hint = opts.hint ? `<span class="field-hint">${esc(opts.hint)}</span>` : '';
  return `<label class="field">
    <span class="field-label">${esc(label)}${opts.required ? ' *' : ''}</span>
    <input type="${type}" name="${name}" value="${esc(value ?? '')}"${ph}${req} autocomplete="off">
    ${hint}
  </label>`;
}

function checkbox(label, name, checked) {
  return `<label class="check">
    <input type="checkbox" name="${name}"${checked ? ' checked' : ''}>
    <span>${esc(label)}</span>
  </label>`;
}

function selectField(label, name, value, options) {
  return `<label class="field">
    <span class="field-label">${esc(label)}</span>
    <select name="${name}">
      ${options.map((o) => `<option value="${esc(o.v)}"${o.v === value ? ' selected' : ''}>${esc(o.t)}</option>`).join('')}
    </select>
  </label>`;
}

function formData(form) {
  const o = {};
  new FormData(form).forEach((v, k) => { o[k] = typeof v === 'string' ? v.trim() : v; });
  form.querySelectorAll('input[type=checkbox]').forEach((c) => { o[c.name] = c.checked; });
  return o;
}

/* ---------------- 管理员账号 ---------------- */

function refreshAccountCard() {
  const u = state.user || {};
  const name = u.username || 'admin';
  const avatar = $('.account-avatar');
  if (avatar) avatar.textContent = (name.trim()[0] || 'A').toUpperCase();
  const nameEl = $('.account-name');
  if (nameEl) nameEl.textContent = name;
  const info = $('.account-info .field-hint');
  if (info) info.textContent = `${u.email || '未设置邮箱'} · 会话有效期 7 天`;
  updateUserMenu();
}

function applyAccountResponse(res) {
  if (res && res.user) state.user = res.user;
  refreshAccountCard();
}

function showAccountDialog() {
  const u = state.user || {};
  const dlg = openDialog('编辑管理员账号', `
    <p class="modal-sub">保存后当前浏览器会自动续签会话，其他已登录设备需要重新登录。</p>
    <form class="form-grid" id="accountForm">
      <label class="field">
        <span class="field-label">用户名 *</span>
        <input type="text" name="username" value="${esc(u.username || '')}" required minlength="2" maxlength="32"
          pattern="[A-Za-z0-9][A-Za-z0-9._-]{1,31}" autocomplete="username">
        <span class="field-hint">2–32 位字母、数字、点、下划线或连字符</span>
      </label>
      <label class="field">
        <span class="field-label">邮箱</span>
        <input type="email" name="email" value="${esc(u.email || '')}" maxlength="254" autocomplete="email">
        <span class="field-hint">可选；填写后可用邮箱登录</span>
      </label>
      <label class="field">
        <span class="field-label">当前密码 *</span>
        <input type="password" name="currentPassword" required autocomplete="current-password">
        <span class="field-hint">验证身份后才能保存</span>
      </label>
      ${String(u.totpEnabled) === 'true' ? `
      <label class="field">
        <span class="field-label">动态验证码 *</span>
        <input type="text" name="code" inputmode="numeric" pattern="[0-9]{6}" maxlength="6"
          autocomplete="one-time-code" placeholder="身份验证器中的 6 位数字" required>
        <span class="field-hint">已启用两步验证，修改账号需要动态码（每个码只能用一次）</span>
      </label>` : ''}
      <div class="form-actions">
        <button class="btn" type="button" data-close>取消</button>
        <button class="btn primary" type="submit">保存账号</button>
      </div>
    </form>`);
  const form = dlg.querySelector('#accountForm');
  form.onsubmit = async (e) => {
    e.preventDefault();
    const d = formData(form);
    const btn = form.querySelector('button[type=submit]');
    btn.disabled = true;
    btn.textContent = '保存中…';
    try {
      const res = await adminApi('/api/admin/account', {
        method: 'POST',
        body: JSON.stringify({
          username: d.username, email: d.email,
          currentPassword: d.currentPassword, code: d.code || '',
        }),
      });
      applyAccountResponse(res);
      dlg.close();
      toast('账号已更新');
    } catch (err) {
      btn.disabled = false;
      btn.textContent = '保存账号';
      toast('保存失败：' + err.message, 'err');
    }
  };
  form.querySelector('input[name=username]').focus();
}

function showPasswordDialog() {
  const dlg = openDialog('修改管理员密码', `
    <p class="modal-sub">密码至少 12 个字符。修改成功后其他设备上的会话立即失效，当前浏览器自动续签。</p>
    <form class="form-grid" id="passwordForm">
      <label class="field">
        <span class="field-label">当前密码 *</span>
        <input type="password" name="currentPassword" required autocomplete="current-password">
      </label>
      <label class="field">
        <span class="field-label">新密码 *</span>
        <input type="password" name="newPassword" required minlength="12" autocomplete="new-password">
        <span class="field-hint">至少 12 个字符</span>
      </label>
      <label class="field">
        <span class="field-label">确认新密码 *</span>
        <input type="password" name="confirmPassword" required minlength="12" autocomplete="new-password">
      </label>
      ${String((state.user || {}).totpEnabled) === 'true' ? `
      <label class="field">
        <span class="field-label">动态验证码 *</span>
        <input type="text" name="code" inputmode="numeric" pattern="[0-9]{6}" maxlength="6"
          autocomplete="one-time-code" placeholder="身份验证器中的 6 位数字" required>
        <span class="field-hint">已启用两步验证，修改密码需要动态码（每个码只能用一次）</span>
      </label>` : ''}
      <div class="form-actions">
        <button class="btn" type="button" data-close>取消</button>
        <button class="btn primary" type="submit">修改密码</button>
      </div>
    </form>`);
  const form = dlg.querySelector('#passwordForm');
  form.onsubmit = async (e) => {
    e.preventDefault();
    const d = formData(form);
    if (d.newPassword !== d.confirmPassword) {
      toast('两次输入的新密码不一致', 'err');
      return;
    }
    const btn = form.querySelector('button[type=submit]');
    btn.disabled = true;
    btn.textContent = '提交中…';
    try {
      const res = await adminApi('/api/admin/account/password', {
        method: 'POST',
        body: JSON.stringify({
          currentPassword: d.currentPassword, newPassword: d.newPassword, code: d.code || '',
        }),
      });
      applyAccountResponse(res);
      dlg.close();
      toast('密码已修改，其他设备需重新登录');
    } catch (err) {
      btn.disabled = false;
      btn.textContent = '修改密码';
      toast('修改失败：' + err.message, 'err');
    }
  };
  form.querySelector('input[name=currentPassword]').focus();
}

/* ---------------- 两步验证 ---------------- */

function showTOTPSetupDialog() {
  const dlg = openDialog('启用两步验证', `
    <p class="modal-sub">使用 Google Authenticator、1Password、Microsoft Authenticator 等扫描或手动录入密钥。启用后登录需要额外输入 6 位动态码。</p>
    <form id="totpSetupForm" class="form-grid">
      <label class="field">
        <span class="field-label">当前密码 *</span>
        <input type="password" name="password" required autocomplete="current-password">
        <span class="field-hint">生成密钥前需要验证身份</span>
      </label>
      <div class="form-actions">
        <button class="btn primary" type="button" id="totpGen">生成密钥</button>
        <button class="btn" type="button" data-close>取消</button>
      </div>
    </form>
    <div id="totpStep2" hidden>
      <div class="panel panel-pad" style="margin-top:12px">
        <div class="field-label">手动录入密钥</div>
        <pre class="code" id="totpSecret" style="word-break:break-all"></pre>
        <p class="field-hint" style="margin:6px 0 0">在身份验证器中选择「手动输入」，类型选 TOTP，粘贴上面的密钥。</p>
        <details style="margin-top:8px">
          <summary class="field-hint" style="cursor:pointer">显示 otpauth 链接</summary>
          <pre class="code" id="totpURL" style="word-break:break-all"></pre>
        </details>
      </div>
      <form id="totpEnableForm" class="form-grid" style="margin-top:10px">
        <label class="field">
          <span class="field-label">动态验证码 *</span>
          <input type="text" name="code" inputmode="numeric" pattern="[0-9]{6}" maxlength="6" placeholder="6 位数字" required autocomplete="one-time-code">
          <span class="field-hint">输入身份验证器中当前显示的 6 位数字</span>
        </label>
        <div class="form-actions">
          <button class="btn primary" type="submit">验证并启用</button>
        </div>
      </form>
    </div>`);
  const form = dlg.querySelector('#totpSetupForm');
  let password = '';
  dlg.querySelector('#totpGen').onclick = async (e) => {
    const pwd = form.password.value;
    if (!pwd) { toast('请输入当前密码', 'err'); return; }
    e.target.disabled = true;
    try {
      const r = await adminApi('/api/admin/account/totp', {
        method: 'POST', body: JSON.stringify({ action: 'setup', currentPassword: pwd }),
      });
      password = pwd;
      dlg.querySelector('#totpSecret').textContent = r.secret || '';
      dlg.querySelector('#totpURL').textContent = r.otpauth || '';
      dlg.querySelector('#totpStep2').hidden = false;
      form.hidden = true;
      dlg.querySelector('#totpEnableForm [name=code]').focus();
    } catch (err) {
      toast('生成失败：' + err.message, 'err');
      e.target.disabled = false;
    }
  };
  dlg.querySelector('#totpEnableForm').onsubmit = async (e) => {
    e.preventDefault();
    const code = e.target.code.value.trim();
    const btn = e.target.querySelector('button[type=submit]');
    btn.disabled = true;
    try {
      const r = await adminApi('/api/admin/account/totp', {
        method: 'POST', body: JSON.stringify({ action: 'enable', currentPassword: password, code }),
      });
      applyAccountResponse(r);
      dlg.close();
      toast('两步验证已启用，下次登录需输入动态码');
      viewSettings();
    } catch (err) {
      toast('启用失败：' + err.message, 'err');
      btn.disabled = false;
    }
  };
}

function showTOTPDisableDialog() {
  const dlg = openDialog('停用两步验证', `
    <p class="modal-sub" style="color:var(--warn)">停用后仅凭密码即可登录，安全性会下降。请输入当前密码与动态验证码确认。</p>
    <form id="totpDisableForm" class="form-grid">
      <label class="field">
        <span class="field-label">当前密码 *</span>
        <input type="password" name="password" required autocomplete="current-password">
      </label>
      <label class="field">
        <span class="field-label">动态验证码 *</span>
        <input type="text" name="code" inputmode="numeric" pattern="[0-9]{6}" maxlength="6" required autocomplete="one-time-code">
      </label>
      <div class="form-actions">
        <button class="btn danger" type="submit">确认停用</button>
        <button class="btn" type="button" data-close>取消</button>
      </div>
    </form>`);
  const form = dlg.querySelector('#totpDisableForm');
  form.onsubmit = async (e) => {
    e.preventDefault();
    const v = formData(form);
    const btn = form.querySelector('button[type=submit]');
    btn.disabled = true;
    try {
      const r = await adminApi('/api/admin/account/totp', {
        method: 'POST', body: JSON.stringify({ action: 'disable', currentPassword: v.password, code: v.code }),
      });
      applyAccountResponse(r);
      dlg.close();
      toast('两步验证已停用');
      viewSettings();
    } catch (err) {
      toast('停用失败：' + err.message, 'err');
      btn.disabled = false;
    }
  };
}

function showRawToken(token, meta) {
  const dlg = openDialog('API 令牌已创建', `
    <p class="modal-sub">明文只显示这一次，关闭后无法再次查看。请立即复制并保存到密钥管理系统。</p>
    <pre class="code" id="rawTokenText" style="word-break:break-all"></pre>
    <p class="field-hint">名称：${esc((meta && meta.name) || '')} · 范围：${esc(((meta && meta.scopes) || []).join(', '))} · 路径：${esc(((meta && meta.paths) || []).join(', ') || '全部')}</p>
    <div class="form-actions">
      <button class="btn primary" id="copyTokenBtn" type="button">复制令牌</button>
      <button class="btn" type="button" data-close>关闭</button>
    </div>`);
  dlg.querySelector('#rawTokenText').textContent = token;
  dlg.querySelector('#copyTokenBtn').onclick = async (e) => {
    try {
      await navigator.clipboard.writeText(token);
      e.target.textContent = '已复制 ✓';
    } catch (err) {
      const range = document.createRange();
      range.selectNodeContents(dlg.querySelector('#rawTokenText'));
      const sel = getSelection(); sel.removeAllRanges(); sel.addRange(range);
      toast('已选中令牌文本，请 Ctrl+C 复制');
    }
  };
}

/* ---------------- 实例健康 ---------------- */

let healthTimer = null;

// SSE 连接（见 tickLive 附近的 __ensureStream）
let liveStream = null;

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
    <div style="display:flex;align-items:center;gap:8px;margin:5px 0">
      <span style="width:56px;color:var(--fg-3);font-size:11.5px">${label}</span>
      <span style="flex:1;height:6px;background:var(--panel-2);border-radius:3px;overflow:hidden">
        <span style="display:block;height:100%;width:${Math.max(1, (Number(ms) || 0) / total * 100).toFixed(1)}%;background:${color}"></span>
      </span>
      <span class="mono" style="width:62px;text-align:right;font-size:11.5px">${msText(ms)}</span>
    </div>`;

  return `
    <div class="health-grid">
      <div>
        <div style="display:flex;gap:8px;flex-wrap:wrap;margin-bottom:10px">
          <span class="badge mute">${esc(h.version || 'dev')}</span>
          <span class="badge mute">运行 ${upText}</span>
          <span class="badge ${nodes.online === nodes.total ? 'ok' : 'warn'}">在线 ${nodes.online}/${nodes.total}</span>
          <span class="badge mute">限速条目 ${Number(h.limiterEntries) || 0}</span>
        </div>
        <div class="field-hint" style="display:grid;grid-template-columns:repeat(auto-fit,minmax(150px,1fr));gap:6px 14px">
          <span class="health-stat">内存（堆）：<b class="mono">${bytes(mem.heapAllocBytes)}</b></span>
          <span class="health-stat">协程：<b class="mono">${Number(h.goroutines) || 0}</b></span>
          <span class="health-stat">上报（60s）：<b class="mono">${got}</b> / 预期 <b class="mono">${expected}</b></span>
          <span class="health-stat">速率：<b class="mono">${(Number(rep.perSecond) || 0).toFixed(2)}</b> 次/秒</span>
          <span class="health-stat">通知队列：<b class="mono">${Number(nt.pending) || 0}</b> 待投递</span>
          <span class="health-stat">已送达：<b class="mono">${Number(nt.sent) || 0}</b></span>
        </div>
        <div style="margin-top:10px">
          <span class="badge ${reportOk ? 'ok' : 'warn'}">${reportOk ? '采集正常' : '采集可能掉队'}</span>
          <span class="badge ${(Number(s.failures) || 0) === 0 ? 'ok' : 'crit'}">快照失败 ${Number(s.failures) || 0}</span>
        </div>
      </div>
      <div>
        <div style="display:flex;justify-content:space-between;align-items:baseline;margin-bottom:6px">
          <span class="sub-title">最近一次快照</span>
          <span class="mono" style="font-size:11.5px;color:var(--fg-3)">
            ${(Number(s.lastDurationMs) || 0).toFixed(0)} ms · ${bytes(s.bytes)}
          </span>
        </div>
        ${seg('深拷贝', s.copyMs, 'var(--accent)')}
        ${seg('JSON', s.marshalMs, 'var(--accent-2)')}
        ${seg('gzip', s.encodeMs, 'var(--ok)')}
        ${seg('写盘', s.writeMs, 'var(--fg-3)')}
        ${Number(s.seriesMs) > 0 ? seg('历史分片', s.seriesMs, 'var(--crit)') : ''}
        <div class="field-hint" style="margin-top:8px">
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

async function viewSettings() {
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
  let upgrades = { items: [], serverVersion: '' };
  let storage = null;
  let repSec = null;
  try {
    const [n, svc, q, th, tk, hl, tp, ab, au, sg, rs] = await Promise.all([
      adminApi('/api/admin/nodes'),
      adminApi('/api/admin/services'),
      adminApi('/api/admin/notify/jobs'),
      adminApi('/api/admin/theme'),
      adminApi('/api/admin/tokens').catch(() => []),
      adminApi('/api/admin/health').catch(() => null),
      adminApi('/api/admin/theme-packs').catch(() => null),
      adminApi('/api/admin/backup/auto').catch(() => null),
      adminApi('/api/admin/agent-upgrades').catch(() => null),
      adminApi('/api/admin/storage').catch(() => null),
      adminApi('/api/admin/report-security').catch(() => null),
    ]);
    repSec = rs;
    health = hl;
    autoBk = ab;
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
        <div style="color:var(--crit);font-weight:600;font-size:13px;margin-bottom:4px">管理接口不可用</div>
        <div style="font-size:12px;color:var(--fg-2)">${esc(loadErr)}</div>
        <div class="form-actions" style="margin-top:14px">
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
    <td class="mono" style="font-size:11.5px">${esc(tk.prefix)}…</td>
    <td>${(tk.scopes || []).map((x) => `<span class="badge ${x === 'admin' ? 'warn' : 'mute'}">${esc(x)}</span>`).join(' ')}</td>
    <td class="${(tk.paths && tk.paths.length) ? 'mono' : ''}" style="font-size:11.5px">${(tk.paths && tk.paths.length) ? tk.paths.map((p) => esc(p)).join('<br>') : '<span class="text-faint">全部</span>'}</td>
    <td class="mono" style="font-size:11.5px">${clock(tk.createdAt)}</td>
    <td style="font-size:11.5px">${tk.expiresAt ? `<span class="mono">${clock(tk.expiresAt)}</span>` : '永不过期'}</td>
    <td style="font-size:11.5px">${tk.lastUsedAt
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
          ? '<span class="text-faint" style="font-size:11px">已完成</span>'
          : `<button class="btn tiny" data-node-agent="${esc(t.id)}">接入命令</button>`}</td>
      </tr>`;
    }).join('') || `<tr><td colspan="4"><div class="empty">清单为空</div></td></tr>`;
    return `<div class="panel panel-pad" style="margin-bottom:10px">
      <div class="panel-head">
        <span class="panel-title">目标 ${esc(b.targetVersion || '—')}
          <span class="badge ${pct === 100 ? 'ok' : 'warn'}">${b.done}/${b.total} 完成</span>
          ${b.note ? `<span class="field-hint" style="margin-left:8px">${esc(b.note)}</span>` : ''}
        </span>
        <button class="btn tiny danger" data-upgrade-del="${esc(b.id)}">删除</button>
      </div>
      <div class="meter" style="margin:8px 0 4px"><i style="width:${pct}%;background:${pct === 100 ? 'var(--ok)' : 'var(--warn)'}"></i></div>
      <div class="field-hint" style="margin-bottom:10px">创建于 ${esc(clock(b.createdAt))} · ${b.total} 台 · 按各节点最近上报的 Agent 版本推导进度</div>
      <details>
        <summary class="sum">查看节点明细</summary>
        <div class="table-wrap" style="margin-top:8px"><table class="maint-table" data-page-size="10">
          <thead><tr><th>节点</th><th>创建时版本</th><th>当前版本</th><th>状态</th><th>操作</th></tr></thead>
          <tbody>${rows}</tbody>
        </table></div>
      </details>
    </div>`;
  }).join('') || `<div class="empty" style="padding:18px">还没有升级批次。升级时先建一份清单，节点上报新版本后会自动标记完成。</div>`;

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
      <span class="kv-key mono" style="font-size:11.5px">${esc(e.name)}</span>
      <span class="kv-val" style="display:flex;align-items:center;gap:8px;justify-content:flex-end">
        <span class="nb-track" style="width:90px"><span class="nb-fill" style="width:${pct.toFixed(1)}%;background:var(--accent)"></span></span>
        <span class="mono" style="font-size:11.5px">${bytes(e.bytes)} · ${e.files} 个文件</span>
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

  $('#view').innerHTML = `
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
    </section>
    ${capMatrixHTML()}
    </div>

    <div class="tab-page${tabId === 'nodes' ? ' active' : ''}" data-tp="nodes" id="tp-nodes" role="tabpanel" aria-labelledby="stab-nodes">
    <section class="section">
      <div class="section-head">
        <h2 class="section-title">节点管理</h2>
        <span class="section-meta">${nodes.length} 台${serverVersion ? ' · 控制端 ' + esc(serverVersion) : ''}</span>
      </div>
      <div class="table-wrap" style="margin-bottom:12px"><table class="settings-nodes-table" data-page-size="10">
        <thead><tr><th>名称</th><th>服务商</th><th>位置</th><th>分组</th><th>到期</th><th title="节点上报的 Agent 版本">Agent</th><th class="num">操作</th></tr></thead>
        <tbody>${nodes.map((n) => `<tr>
          <td class="strong">${esc(n.name)}</td>
          <td>${esc(n.provider || '—')}</td>
          <td>${esc(n.region || '—')}</td>
          <td>${esc(n.group || '—')}</td>
          <td class="mono">${esc(n.expireAt || '—')}</td>
          <td>${n.agentVersion
            ? `<span class="mono">${esc(n.agentVersion)}</span>${n.agentOutdated ? ` <span class="badge warn" title="低于控制端 ${esc(serverVersion)}">可升级</span>` : ''}`
            : '<span style="color:var(--fg-3)">—</span>'}</td>
          <td class="num"><button class="btn tiny" data-agent-node="${esc(n.id)}">接入</button>
            <button class="btn tiny" data-edit-node="${esc(n.id)}">编辑</button>
            <button class="btn tiny danger" data-del-node="${esc(n.id)}">删除</button></td>
        </tr>`).join('') || `<tr><td colspan="7"><div class="empty">暂无节点</div></td></tr>`}</tbody>
      </table></div>
      <p class="field-hint" style="margin:0 0 12px">
        Agent 版本低于控制端时会标记「可升级」。在目标节点执行
        <code>curl -fsSL ${esc(panelBase)}/agent/install.sh | sudo sh -s -- ${installInsecureFlag(panelBase)}--upgrade</code>
        即可只替换二进制、保留现有配置（需服务端启用 <code>-agent-dir</code>）。
      </p>
      <details class="panel panel-pad">
        <summary class="sum">⚙ 面板对外地址（域名反代）</summary>
        <p class="field-hint" style="margin:8px 0">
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
        <p class="field-hint" id="panelLinkHint" style="margin:6px 0 0"></p>
        <p class="field-hint" style="margin:8px 0 0">
          服务器时区：<code>${esc(timezoneLabel())}</code>
          —— 日报/周报的发送时刻、免打扰窗口、流量周期的每月起始日都按它算。
          服务器（尤其容器）默认是 <code>UTC</code>：此时「每天 9 点」会在另一个时刻触发。
          用启动参数 <code>-timezone Asia/Shanghai</code> 或环境变量 <code>TZ</code> 指定。
        </p>
      </details>
      <details class="panel panel-pad">
        <summary class="sum">⇪ 批量导入（迁移用）</summary>
        <p class="field-hint" style="margin:8px 0">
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

      <div class="panel panel-pad" style="margin-bottom:12px">
        <div class="sub-title" style="margin-bottom:10px">基础</div>
        <div class="form-grid">
          ${checkbox('启用通知', 'nEnabled', !!cfg.enabled)}
          ${selectField('最低严重度', 'nMinSeverity', cfg.minSeverity || 'warn',
            [{ v: 'info', t: '信息及以上' }, { v: 'warn', t: '警告及以上' }, { v: 'critical', t: '仅严重' }])}
          ${field('重复提醒间隔（秒）', 'nRepeat', cfg.repeatInterval || 0,
            { type: 'number', hint: '0 = 只通知一次，不重复' })}
          ${field('离线宽限下限（秒）', 'nOfflineGrace', cfg.offlineGraceSec || 0,
            { type: 'number', hint: '0 = 不干预；「节点失联」规则至少持续这么久才告警（规则设得更长以规则为准）' })}
        </div>
        <div class="sub-title" style="margin:16px 0 10px">降噪、摘要与到期提醒</div>
        <div class="form-grid">
          ${selectField('免打扰开始', 'quietStart', String(quietStart),
            [{ v: '-1', t: '关闭免打扰' }].concat(hourOpts))}
          ${selectField('免打扰结束', 'quietEnd', String(quietEnd), hourOpts)}
          ${field('摘要聚合窗口（分钟）', 'digestMins', cfg.digestMins || 0,
            { type: 'number', hint: '0 = 逐条发送；5–1440 内的告警合并为一条摘要' })}
          ${field('到期提醒提前天数', 'expiryDays', cfg.expiryDays == null ? 7 : cfg.expiryDays,
            { type: 'number', hint: '-1 关闭；0 表示仅到期当天提醒' })}
        </div>
        <p class="field-hint" style="margin:6px 0 0">
          免打扰期间严重告警与恢复通知仍会发送；普通告警延后到窗口结束。窗口跨午夜时（例如 22 → 7）自动按次日计算。
        </p>
        <div class="sub-title" style="margin:16px 0 10px">消息模板</div>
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
        <div class="sub-title" style="margin:16px 0 10px">运行报告</div>
        <div class="form-grid">
          ${checkbox('每日运行报告', 'reportDaily', !!cfg.reportDaily)}
          ${checkbox('每周运行报告（周一）', 'reportWeekly', !!cfg.reportWeekly)}
          ${checkbox('每月运行报告（1 日）', 'reportMonthly', !!cfg.reportMonthly)}
          ${selectField('报告发送时间', 'reportHour', String(cfg.reportHour == null ? 9 : cfg.reportHour), hourOpts)}
        </div>
        <p class="field-hint" style="margin:6px 0 0">报告经由通知通道发送，包含节点状态、均值、活跃告警、流量、成本与 30 天内到期资产。</p>
      </div>

      <div id="chList"></div>

      <div class="panel panel-pad">
        <div class="ch-add">
          <select id="chType">
            ${defs.map((d) => `<option value="${esc(d.type)}">${esc(d.label)}</option>`).join('')}
          </select>
          <button class="btn" id="addCh" type="button">＋ 添加通道</button>
          <span style="flex:1"></span>
          <button class="btn" id="testAll" type="button">测试全部</button>
          <button class="btn primary" id="saveNotify" type="button">保存通知配置</button>
        </div>
        <p class="field-hint" id="chDesc" style="margin:8px 0 0">${esc((defs[0] || {}).desc || '')}</p>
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
            <td class="strong" style="max-width:220px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap" title="${esc(j.title)}">${esc(j.title)}</td>
            <td style="font-size:11.5px">${esc(j.ruleName || j.ruleId || '—')}<div class="field-hint">${esc(j.nodeName || j.nodeId || '—')}${j.resolved ? ' · 恢复通知' : ''}</div></td>
            <td class="num mono">${j.attempts || 0}</td>
            <td class="mono" style="font-size:11.5px">${clock(j.createdAt)}</td>
            <td style="max-width:240px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap" title="${esc(j.lastError || '')}">${esc(j.lastError || '—')}</td>
            <td class="num">${canRetry ? `<button class="btn tiny" data-retry-job="${esc(j.id)}">重试</button>` : '<span class="state-text">—</span>'}</td>
          </tr>`;
        }).join('') || `<tr><td colspan="7"><div class="empty">队列为空</div></td></tr>`}</tbody>
      </table></div>
      <p class="field-hint" style="margin:8px 0 0">
        失败或被静默拦截的任务可在修复通道后手动重试，重试会重置尝试次数；此处仅显示最近 100 条，
        更早的记录用「全部记录」分页查看，累计计数见 /metrics。
      </p>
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
        <div style="display:flex;align-items:center;gap:10px;flex-wrap:wrap">
          <span class="badge ${passkeys.length ? 'ok' : 'mute'}">${passkeys.length ? `已注册 ${passkeys.length} 把 Passkey` : '未注册 Passkey'}</span>
          <span class="section-meta">Passkey（设备指纹/PIN）可替代密码登录——注册后登录层会出现「使用 Passkey 登录」。凭据只保存在本机账号文件，随加密备份一起走。</span>
          <button class="btn primary" id="passkeyAddBtn" type="button">添加 Passkey</button>
        </div>
        ${passkeys.length ? `<div style="margin-top:10px">${passkeys.map((p, i) => `
          <div style="display:flex;align-items:center;gap:10px;padding:6px 0;border-top:1px solid var(--line)">
            <span class="strong">${esc(p.name || 'Passkey')}</span>
            <span class="section-meta">添加于 ${p.createdAt ? new Date(p.createdAt * 1000).toLocaleDateString('zh-CN') : '—'}${p.lastUsedAt ? ' · 上次使用 ' + new Date(p.lastUsedAt * 1000).toLocaleString('zh-CN') : ' · 未使用过'}</span>
            <span style="flex:1"></span>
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
      <div class="panel panel-pad" style="margin-top:10px">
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
        ${themePacks.warning ? `<p class="field-hint" style="color:var(--warn)">${esc(themePacks.warning)}</p>` : ''}
        ${badPacks.length ? `<p class="field-hint" style="color:var(--warn)">未通过校验：${badPacks.map((p) => esc(p.name) + '（' + esc(p.error) + '）').join('；')}</p>` : ''}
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
      <div class="panel panel-pad" style="margin-top:10px">
        <div class="section-head" style="margin-bottom:10px">
          <div class="sub-title">自动备份</div>
          <span class="badge ${ab.enabled ? 'ok' : 'mute'}">${ab.enabled ? '已启用' : '未启用'}</span>
          ${sectionActions(ab.enabled ? `每 ${dur(ab.intervalSeconds || 86400)} · 保留 ${ab.keep || 0} 份` : '',
            ab.enabled ? '<button class="btn tiny primary" id="autoBackupRun" type="button">立即备份</button>' : '')}
        </div>
        ${ab.enabled ? `
          <div class="grid-2" style="gap:18px">
            <div>
              <div class="kv-row"><span class="kv-key">最近运行</span><span class="kv-val">${ab.lastAt ? clock(ab.lastAt) : '尚未运行'}</span></div>
              <div class="kv-row"><span class="kv-key">下次运行</span><span class="kv-val">${ab.nextAt ? clock(ab.nextAt) : '—'}</span></div>
              <div class="kv-row"><span class="kv-key">累计运行</span><span class="kv-val">${ab.runs || 0} 次 · 失败 ${ab.failures || 0} 次</span></div>
              <div class="kv-row"><span class="kv-key">最近文件</span><span class="kv-val mono" style="font-size:11.5px">${esc(ab.lastFile || '—')}</span></div>
            </div>
            <div>
              <div class="kv-row"><span class="kv-key">备份目录</span><span class="kv-val mono" style="font-size:11.5px">${esc(ab.dir || '—')}</span></div>
              <div class="kv-row"><span class="kv-key">已有备份</span><span class="kv-val">${(ab.files || []).length} 份 · ${bytes(ab.totalBytes || 0)}</span></div>
              <div class="kv-row"><span class="kv-key">最近校验</span><span class="kv-val mono" style="font-size:11.5px">${esc(ab.lastChecksum || '—')}${ab.lastSize ? ' · ' + bytes(ab.lastSize) : ''}</span></div>
              <div class="kv-row"><span class="kv-key">最新文件</span><span class="kv-val">${abLatest ? clock(abLatest.modTime) : '—'}</span></div>
            </div>
          </div>
          ${ab.lastError ? `<p class="field-hint" style="color:var(--crit)">最近一次失败：${esc(ab.lastError)}</p>` : ''}
          <p class="field-hint section-hint">
            自动备份使用服务端配置的备份密码加密，写入前会解密回读比对，确认文件可用后才计为成功；失败会进入通知队列。
            调整间隔与保留份数请修改服务端启动参数 <code class="code-inline">-backup-interval</code> / <code class="code-inline">-backup-keep</code>。
          </p>` : `
          <p class="field-hint section-hint">${esc(ab.reason || '未启用：启动时需提供备份密码（-backup-password-file 或 ROLLCALL_BACKUP_PASSWORD）。')}</p>`}
      </div>
    </section>

    <section class="section">
      <div class="section-head">
        <h2 class="section-title">存储与容量</h2>
        <span class="section-meta">数据目录 ${esc(stg.dataDir || '—')} · 合计 ${bytes(stgTotal)}</span>
      </div>
      <div class="panel panel-pad">
        <div class="grid-2" style="gap:18px">
          <div>
            <div class="sub-title" style="margin-bottom:8px">目录占用</div>
            ${storageBars}
          </div>
          <div>
            <div class="sub-title" style="margin-bottom:8px">历史与保留</div>
            <div class="kv-row"><span class="kv-key">1 分钟粒度</span><span class="kv-val">${stgTotals['1m'] || 0} 点 · 保留 ${stgDays['1m'] || 0} 天</span></div>
            <div class="kv-row"><span class="kv-key">5 分钟粒度</span><span class="kv-val">${stgTotals['5m'] || 0} 点 · 保留 ${stgDays['5m'] || 0} 天</span></div>
            <div class="kv-row"><span class="kv-key">1 小时粒度</span><span class="kv-val">${stgTotals['1h'] || 0} 点 · 保留 ${stgDays['1h'] || 0} 天</span></div>
            <div class="kv-row"><span class="kv-key">审计日志</span><span class="kv-val">${stgAudit.count || 0} 条 · ${bytes(stgAudit.bytes || 0)} · 保留 ${stgAudit.retentionDays || 0} 天</span></div>
            <div class="kv-row"><span class="kv-key">自动备份</span><span class="kv-val">${stg.backup && stg.backup.enabled ? `${stg.backup.files || 0} 份 · ${bytes(stg.backup.totalBytes || 0)}` : '未启用'}</span></div>
          </div>
        </div>
        <details style="margin-top:10px">
          <summary class="sum">按节点查看历史点数</summary>
          <div class="table-wrap" style="margin-top:8px"><table class="maint-table" data-page-size="10">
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
        <div class="toolbar" style="margin-top:9px">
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
      repSigBtn.disabled = true;
      try {
        await adminApi('/api/admin/report-security', {
          method: 'PUT', body: JSON.stringify({ requireSignature: on }),
        });
        toast(on ? '已要求签名上报' : '已取消强制签名');
        viewSettings();
      } catch (e) {
        toast('保存失败：' + e.message, 'err');
      } finally {
        repSigBtn.disabled = false;
      }
    };
  }

  /* ---- API 令牌 ---- */
  $('#createTokenBtn').onclick = async () => {
    const name = $('#tokenName').value.trim();
    if (!name) { toast('请填写令牌名称', 'err'); return; }
    const btn = $('#createTokenBtn');
    btn.disabled = true;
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
      btn.disabled = false;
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
    btn.disabled = true;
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
      btn.disabled = false;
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
    btn.disabled = true;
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
      btn.disabled = false;
    }
  };

  /* ---- 自动备份 ---- */
  const autoBkRun = $('#autoBackupRun');
  if (autoBkRun) {
    autoBkRun.onclick = async () => {
      autoBkRun.disabled = true;
      try {
        const r = await adminApi('/api/admin/backup/auto/run', { method: 'POST' });
        const res = (r && r.result) || {};
        toast('自动备份完成：' + (res.file || '已写入') + (res.checksum ? '（' + res.checksum + '）' : ''));
        viewSettings();
      } catch (e) {
        toast('自动备份失败：' + e.message, 'err');
        autoBkRun.disabled = false;
      }
    };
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
    serverTheme = readThemeForm();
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
      serverTheme = r.theme || body;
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
      b.disabled = true;
      try {
        await adminApi('/api/admin/notify/jobs/' + encodeURIComponent(b.dataset.retryJob) + '/retry', { method: 'POST' });
        toast('已重新入队');
        viewSettings();
      } catch (e) {
        toast('重试失败：' + e.message, 'err');
        b.disabled = false;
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
      b.disabled = true;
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
        b.disabled = false;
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
    btn.disabled = true;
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
      btn.disabled = false;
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
    btn.disabled = true;
    try {
      const r = await adminApi('/api/admin/nodes/import', { method: 'POST', body: JSON.stringify({ nodes }) });
      showImportResult(r);
    } catch (err) {
      toast('导入失败：' + err.message, 'err');
    } finally {
      btn.disabled = false;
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
      b.disabled = true;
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
        b.disabled = false;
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
      box.innerHTML = `<div class="panel panel-pad" style="text-align:center;color:var(--fg-3);font-size:12.5px;margin-bottom:12px">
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
        btn.disabled = true; btn.textContent = '发送中…';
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
          btn.disabled = false; btn.textContent = '测试';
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
    btn.disabled = true; btn.textContent = '发送中…';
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
      btn.disabled = false; btn.textContent = '测试全部';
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
async function showNodeUpgrade(n) {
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
      <pre class="code" style="max-height:120px;overflow:auto;word-break:break-all">${esc(cmd)}</pre>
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

function showImportResult(r) {
  const created = r.created || [];
  const skipped = r.skipped || [];
  const cmds = created.map((c) => `# ${c.name}
${c.command}`).join('\n');
  const dlg = document.createElement('div');
  dlg.className = 'modal-mask';
  dlg.innerHTML = `<div class="modal" style="max-width:720px">
    <div class="modal-title">批量导入结果</div>
    <p class="modal-sub">已创建 <b>${created.length}</b> 个节点${skipped.length ? `，跳过 <b>${skipped.length}</b> 行` : ''}。
      把下面的命令逐条贴到对应服务器的 root shell（每台一条，已含该节点自己的令牌）。</p>
    ${created.length ? `<pre class="code" style="max-height:240px;overflow:auto">${esc(cmds)}</pre>
      <div class="form-actions" style="justify-content:flex-start">
        <button class="btn tiny" id="copyImportCmds" type="button">复制全部命令</button>
      </div>` : ''}
    ${skipped.length ? `<p class="modal-sub" style="color:var(--warn)">跳过的行：<br>${skipped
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

function showAgentConfig(node) {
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
  dlg.innerHTML = `<div class="modal" style="max-width:640px">
    <div class="modal-title">节点接入 · ${esc(node.name || node.id)}</div>
    <p class="modal-sub">在目标服务器的 root shell 里执行这一行，Agent 会自动下载、注册为 systemd 服务并开始上报：</p>
    <div class="onecmd">
      <pre class="code" id="oneCmdText">${esc(oneCmd)}</pre>
      <button class="btn primary" id="copyCmd" type="button">复制命令</button>
    </div>
    <p class="modal-sub" id="agentDirCheck" hidden></p>
    <p class="modal-sub" id="tlsPinLine" hidden></p>
    <p class="modal-sub" style="margin-top:10px">脚本会自动识别架构（amd64/arm64）；明文 HTTP 场景需显式加 --allow-insecure（上方命令已按当前地址自动补上）才会继续安装。约 30 秒后面板即可看到该节点。</p>
    ${insecure ? '<p class="modal-sub" style="color:var(--warn)">注意：控制端当前是明文 HTTP，节点令牌会在链路上明文传输。长期使用建议上 TLS 或保持隧道。</p>' : ''}
    <details style="margin-top:12px">
      <summary class="modal-sub" style="cursor:pointer">手动安装（备选）</summary>
      <pre class="code" style="margin-top:8px">${esc(manual)}</pre>
      <pre class="code" id="manualCfg">${esc(cfg)}</pre>
    </details>
    <p class="modal-sub" style="color:var(--warn)">令牌等同于该节点的上报凭据：轮换后旧令牌立即失效，需同步更新 agent.json 并重启 Agent。</p>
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
    ev.target.disabled = true;
    try {
      const updated = await adminApi('/api/admin/nodes/' + encodeURIComponent(node.id) + '/rotate-token', { method: 'POST' });
      close();
      showAgentConfig(updated);
      toast('令牌已轮换，请更新节点配置');
    } catch (err) {
      ev.target.disabled = false;
      toast('轮换失败：' + err.message, 'err');
    }
  };
}

/* ---------------- 状态页管理 ---------------- *
 *
 * 这里改的每一项都会立刻反映到公开状态页（/status）：
 * 标题、公告、字段可见性、区块开关、维护窗口、人工事件。
 * 维护窗口同时作用于告警引擎 —— 窗口内的节点不再产生新告警。
 */

// openNotifyJobsDialog 浏览完整通知投递记录（服务端分页）。
//
// 为什么需要它：设置页「通知队列」固定取最近 100 条
// （/api/admin/notify/jobs → Store.NotifyJobs(100)），而队列上限是
// MaxNotifyJobs=2000 条——更早的已送达记录在界面上完全不可达，
// 排障时（"上周那条告警到底发出去没有"）无从查起。
// 这里走 /api/v1/admin/notify/jobs 按页取，并支持按状态筛选。
//
// 为什么用弹窗而不是把设置页的表格改成服务端分页：设置页一次要拉十几个
// 接口，为翻一页而重渲染整页代价过大；弹窗可以只重取队列这一块。
function openNotifyJobsDialog() {
  const pageSize = 10;
  // 与设置页 qBadge 保持一致的文案与配色；两处若不一致，同一状态在
  // 两个界面会显示成不同颜色的标签。
  const badge = {
    pending: ['warn', '待投递'], failed: ['crit', '失败'],
    suppressed: ['mute', '已拦截'], sent: ['ok', '已送达'],
  };
  let page = 1;
  let status = '';

  const dlg = openDialog('通知投递记录', `
    <p class="modal-sub">队列最多保留 2000 条；设置页只显示最近 100 条，这里可翻完全部并按状态筛选。</p>
    <div class="field">
      <span class="field-label">投递状态</span>
      <select id="qJobStatus">
        <option value="">全部</option>
        <option value="pending">待投递</option>
        <option value="failed">失败</option>
        <option value="suppressed">已拦截</option>
        <option value="sent">已送达</option>
      </select>
    </div>
    <div id="qJobBox"><div class="empty">加载中…</div></div>
    <div class="form-actions"><button class="btn" type="button" data-close>关闭</button></div>
  `);
  const box = dlg.querySelector('#qJobBox');
  const sel = dlg.querySelector('#qJobStatus');

  const rowHTML = (j) => {
    const [cls, label] = badge[j.status] || ['mute', j.status];
    const canRetry = j.status === 'failed' || j.status === 'suppressed';
    return `<tr>
      <td><span class="badge ${cls}">${label}</span></td>
      <td class="strong" style="max-width:200px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap" title="${esc(j.title)}">${esc(j.title)}</td>
      <td style="font-size:11.5px">${esc(j.ruleName || j.ruleId || '—')}<div class="field-hint">${esc(j.nodeName || j.nodeId || '—')}${j.resolved ? ' · 恢复通知' : ''}</div></td>
      <td class="num mono">${j.attempts || 0}</td>
      <td class="mono" style="font-size:11.5px">${clock(j.createdAt)}</td>
      <td style="max-width:200px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap" title="${esc(j.lastError || '')}">${esc(j.lastError || '—')}</td>
      <td class="num">${canRetry ? `<button class="btn tiny" data-qjob-retry="${esc(j.id)}">重试</button>` : '<span class="state-text">—</span>'}</td>
    </tr>`;
  };

  const render = async () => {
    let d;
    try {
      const qs = new URLSearchParams({ limit: String(pageSize), offset: String((page - 1) * pageSize) });
      if (status) qs.set('status', status);
      d = await adminApi('/api/v1/admin/notify/jobs?' + qs.toString());
    } catch (e) {
      box.innerHTML = `<div class="empty">加载失败：${esc(e.message)}</div>`;
      return;
    }
    const jobs = d.items || [];
    const total = d.total || 0;
    const pages = Math.max(1, Math.ceil(total / pageSize));
    // 换筛选条件后总量可能变小：页码越界时夹回末页重取，避免停在空页。
    if (page > pages) { page = pages; return render(); }
    box.innerHTML = `
      <div class="table-wrap"><table class="queue-table">
        <thead><tr><th>状态</th><th>通知</th><th>规则 / 节点</th><th class="num" title="已投递尝试次数">尝试</th><th>创建时间</th><th>最近错误</th><th class="num">操作</th></tr></thead>
        <tbody>${jobs.map(rowHTML).join('') || `<tr><td colspan="7"><div class="empty">该状态下没有记录</div></td></tr>`}</tbody>
      </table></div>
      <div class="table-pager" style="padding:10px 0 0">
        <button class="btn tiny" data-qp="-1" ${page <= 1 ? 'disabled' : ''}>上一页</button>
        <span class="pager-info">第 <b class="mono">${page}</b> / ${pages} 页 · 共 ${total} 条</span>
        <button class="btn tiny" data-qp="1" ${page >= pages ? 'disabled' : ''}>下一页</button>
      </div>`;
    box.querySelectorAll('[data-qp]').forEach((b) => {
      b.onclick = () => { page = Math.max(1, page + Number(b.dataset.qp)); render(); };
    });
    box.querySelectorAll('[data-qjob-retry]').forEach((b) => {
      b.onclick = async () => {
        b.disabled = true;
        try {
          await adminApi('/api/admin/notify/jobs/' + encodeURIComponent(b.dataset.qjobRetry) + '/retry', { method: 'POST' });
          toast('已重新入队');
          render();
        } catch (e) {
          toast('重试失败：' + e.message, 'err');
          b.disabled = false;
        }
      };
    });
  };

  sel.onchange = () => { status = sel.value; page = 1; render(); };
  render();
}

// openDialog 统一的模态框脚手架。
// 返回 { close, querySelector }：close 关闭并解绑，
// querySelector 委托到弹窗根节点，调用方不用再自己 create/remove。
// onClose 在任意方式关闭后触发（含点击遮罩），供确认框回传"取消"。
/* 弹窗无障碍增强：手绘的 .modal-mask 弹窗统一补 role=dialog / aria-modal、
 * 标题关联、初始焦点、Esc 关闭、Tab 焦点圈定与关闭后焦点归还。
 * 不改各弹窗自己的关闭逻辑（点遮罩/Esc 都走它原本的 onclick 路径，
 * 这样 onClose 回调与 modalConfirm 的 Promise 结果不会被绕过）。 */
const dialogStack = [];
let dialogSeq = 0;

function enhanceDialog(mask) {
  if (!mask || mask.dataset.a11y === '1') return;
  const modal = mask.querySelector('.modal');
  if (!modal) return;
  mask.dataset.a11y = '1';
  mask.setAttribute('role', 'dialog');
  mask.setAttribute('aria-modal', 'true');
  const titleEl = modal.querySelector('.modal-title');
  if (titleEl) {
    if (!titleEl.id) titleEl.id = 'rcDlgTitle' + (++dialogSeq);
    mask.setAttribute('aria-labelledby', titleEl.id);
  }
  const prevFocus = document.activeElement;
  dialogStack.push(mask);
  if (!mask.contains(document.activeElement)) {
    const first = modal.querySelector('input:not([type=hidden]):not([disabled]), select:not([disabled]), textarea:not([disabled])') ||
      modal.querySelector('[data-ok], button.primary, button.danger, button, [href]');
    if (first) {
      try { first.focus(); } catch (_) {}
    } else {
      modal.tabIndex = -1;
      try { modal.focus(); } catch (_) {}
    }
  }
  const origRemove = mask.remove.bind(mask);
  mask.remove = function () {
    const i = dialogStack.indexOf(mask);
    if (i >= 0) dialogStack.splice(i, 1);
    origRemove();
    if (prevFocus && prevFocus !== document.body && document.contains(prevFocus)) {
      try { prevFocus.focus(); } catch (_) {}
    }
  };
}

function closeTopDialog() {
  const mask = dialogStack[dialogStack.length - 1];
  if (!mask) return false;
  if (mask.tagName === 'DIALOG' && typeof mask.close === 'function') { mask.close(); return true; }
  // 复用各弹窗「点遮罩关闭」路径，保证 onClose / Promise 正常收尾
  if (typeof mask.onclick === 'function') { mask.click(); return true; }
  return false;
}

function trapDialogFocus(e) {
  const mask = dialogStack[dialogStack.length - 1];
  if (!mask) return;
  const modal = mask.querySelector('.modal') || mask;
  const nodes = Array.from(modal.querySelectorAll(
    'a[href], button:not([disabled]), input:not([disabled]):not([type=hidden]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])'
  )).filter((el) => el.offsetParent !== null);
  if (!nodes.length) { e.preventDefault(); return; }
  const first = nodes[0], last = nodes[nodes.length - 1];
  const active = document.activeElement;
  if (e.shiftKey && (active === first || !modal.contains(active))) {
    e.preventDefault(); last.focus();
  } else if (!e.shiftKey && active === last) {
    e.preventDefault(); first.focus();
  }
}

function openDialog(title, bodyHTML, onClose) {
  const mask = document.createElement('div');
  mask.className = 'modal-mask';
  mask.innerHTML = `<div class="modal"><div class="modal-title">${esc(title)}</div>${bodyHTML}</div>`;
  document.body.appendChild(mask);
  enhanceDialog(mask);
  let closed = false;
  const close = () => {
    if (closed) return;
    closed = true;
    mask.remove();
    if (onClose) onClose();
  };
  mask.onclick = (e) => { if (e.target === mask) close(); };
  $$('[data-close]', mask).forEach((b) => { b.onclick = close; });
  return {
    close,
    querySelector: (s) => mask.querySelector(s),
    querySelectorAll: (s) => mask.querySelectorAll(s),
  };
}

// modalConfirm 用界面内弹窗代替原生 confirm：
// 原生 confirm 在部分浏览器里会被"阻止此页面再显示对话框"静默吞掉，
// 导致删除操作既不执行也没有任何反馈。
function modalConfirm(title, text, opts = {}) {
  return new Promise((resolve) => {
    let answered = false;
    const d = openDialog(title, `
      <p class="modal-text">${esc(text)}</p>
      <div class="form-actions">
        <button class="btn" type="button" data-cancel>取消</button>
        <button class="btn ${opts.danger ? 'danger' : 'primary'}" type="button" data-ok>${esc(opts.okText || '确认')}</button>
      </div>`, () => { if (!answered) resolve(false); });
    d.querySelector('[data-ok]').onclick = () => { answered = true; d.close(); resolve(true); };
    d.querySelector('[data-cancel]').onclick = () => { answered = true; d.close(); resolve(false); };
    d.querySelector('[data-ok]').focus();
  });
}

// modalPrompt 对应原生 prompt；返回 null 表示取消，空字符串仅在 allowEmpty 时出现。
function modalPrompt(title, label, opts = {}) {
  return new Promise((resolve) => {
    let answered = false;
    const attrs = [
      `type="${esc(opts.type || 'text')}"`,
      `value="${esc(opts.value || '')}"`,
      `placeholder="${esc(opts.placeholder || '')}"`,
      opts.min != null ? `min="${esc(String(opts.min))}"` : '',
      opts.max != null ? `max="${esc(String(opts.max))}"` : '',
    ].filter(Boolean).join(' ');
    const d = openDialog(title, `
      <div class="modal-form">
        <label class="field-label" for="modalPromptInput">${esc(label)}</label>
        <input class="input" id="modalPromptInput" ${attrs}>
        ${opts.hint ? `<div class="hint">${esc(opts.hint)}</div>` : ''}
      </div>
      <div class="form-actions">
        <button class="btn" type="button" data-cancel>取消</button>
        <button class="btn primary" type="button" data-ok>${esc(opts.okText || '确定')}</button>
      </div>`, () => { if (!answered) resolve(null); });
    const input = d.querySelector('#modalPromptInput');
    const submit = () => {
      const v = input.value.trim();
      if (!v && !opts.allowEmpty) { toast('请输入内容', 'err'); input.focus(); return; }
      answered = true;
      d.close();
      resolve(v);
    };
    d.querySelector('[data-ok]').onclick = submit;
    d.querySelector('[data-cancel]').onclick = () => { answered = true; d.close(); resolve(null); };
    input.onkeydown = (e) => { if (e.key === 'Enter') { e.preventDefault(); submit(); } };
    input.focus();
    input.select();
  });
}

const STATUS_VIS_ITEMS = [
  ['metrics', 'CPU / 内存 / 磁盘使用率'],
  ['load', '负载（1/5/15 分钟）'],
  ['uptime', '连续运行时间'],
  ['traffic', '实时网速与累计流量'],
  ['procs', '进程数'],
  ['tcpConn', 'TCP 连接数'],
  ['swap', 'Swap 用量'],
  ['region', '地区'],
  ['provider', '服务商'],
  ['tags', '节点标签（资产台账中的自由标签）'],
  ['billing', '续费价格与币种（资产类，慎开）'],
  ['expire', '到期日（资产类，慎开）'],
  ['quota', '流量配额与周期用量'],
  ['country', '国家/地区（用于「地区分布」区块）'],
  ['hostname', '真实主机名（可用于指纹识别，慎开）'],
  ['os', '操作系统'],
  ['kernel', '内核版本'],
  ['arch', 'CPU 架构'],
  ['cpuModel', 'CPU 型号'],
  ['cores', '核心数'],
  ['virt', '虚拟化类型'],
];
const STATUS_BLOCK_ITEMS = [
  ['summary', '顶部总览卡片'],
  ['services', '服务探测区'],
  ['incidents', '事件时间线'],
  ['history', 'N 天可用率日柱'],
  ['map', '地区分布（需开启「国家/地区」）'],
  ['activity', '最近活动流'],
  ['nodeDetail', '允许访客点进节点详情'],
];

const INC_UPDATE_LABELS = {
  investigating: '调查中',
  identified: '已定位',
  monitoring: '观察中',
  resolved: '已恢复',
};

async function viewStatusPage() {
  const [cfgRes, nodes, mtRes, incRes] = await Promise.all([
    adminApi('/api/admin/status-page'),
    api('/api/nodes'),
    adminApi('/api/admin/maintenance'),
    adminApi('/api/admin/incidents'),
  ]);
  const cfg = cfgRes.config || {};
  const vis = cfg.visibility || {};
  const blocks = cfg.blocks || {};
  const ann = cfg.announcement || {};
  state.data.nodes = nodes;

  // 逐台可见性：勾选=公开。令牌/隐藏节点都在同一个表单里保存。
  const hiddenSet = {};
  (cfg.hiddenNodes || []).forEach((id) => { hiddenSet[id] = true; });
  const noteMap = cfg.publicNotes || {};
  const spNodeRows = nodes.length
    ? nodes.map((n) => `<tr>
        <td class="strong">${esc(n.name)}</td>
        <td><input type="checkbox" data-hide-node="${esc(n.id)}" ${hiddenSet[n.id] ? '' : 'checked'}></td>
        <td><input type="text" maxlength="120" placeholder="可选，公开可见" data-note-node="${esc(n.id)}" value="${esc(noteMap[n.id] || '')}"></td>
      </tr>`).join('')
    : '<tr><td colspan="3"><div class="empty">还没有节点</div></td></tr>';

  const visBoxes = STATUS_VIS_ITEMS.map(([k, label]) =>
    checkbox(label, 'vis_' + k, !!vis[k])).join('');
  const blockBoxes = STATUS_BLOCK_ITEMS.map(([k, label]) =>
    checkbox(label, 'blk_' + k, !!blocks[k])).join('');

  const nowSec = Date.now() / 1000;
  const mts = mtRes.items || [];
  const incs = incRes.items || [];
  const sevText = { info: '信息', warn: '警告', critical: '严重' };

  const mtRows = mts.map((m) => {
    const scope = (m.nodeIds && m.nodeIds.length)
      ? m.nodeIds.map((id) => { const n = nodes.find((x) => x.id === id); return n ? n.name : id; }).join('、')
      : '全部节点';
    const active = nowSec >= m.startAt && nowSec < m.endAt;
    const status = active
      ? '<span class="badge ok">进行中</span>'
      : nowSec < m.startAt ? '<span class="badge mute">未开始</span>' : '<span class="badge mute">已结束</span>';
    return `<tr>
      <td class="strong">${esc(m.title)}${m.reason ? `<div class="cell-sub">${esc(m.reason)}</div>` : ''}</td>
      <td>${esc(scope)}</td>
      <td class="mono cell-compact">${esc(fullTs(m.startAt))}<br>${esc(fullTs(m.endAt))}</td>
      <td>${status}</td>
      <td class="num"><div class="row-actions">
        ${active ? `<button class="btn tiny" data-end-mt="${esc(m.id)}">结束</button>` : ''}
        <button class="btn tiny" data-edit-mt="${esc(m.id)}">编辑</button>
        <button class="btn tiny danger" data-del-mt="${esc(m.id)}">删除</button>
      </div></td>
    </tr>`;
  }).join('');

  const incRows = incs.map((it) => {
    const scope = (it.nodeIds && it.nodeIds.length)
      ? it.nodeIds.map((id) => { const n = nodes.find((x) => x.id === id); return n ? n.name : id; }).join('、')
      : '全局';
    const ongoing = !it.endAt;
    const updates = it.updates || [];
    const latest = updates.length ? updates[updates.length - 1] : null;
    return `<tr>
      <td class="strong">${esc(it.title)}${it.body ? `<div class="cell-sub">${esc(it.body.slice(0, 60))}</div>` : ''}
        ${latest ? `<div class="cell-sub">最新：${esc(INC_UPDATE_LABELS[latest.status] || latest.status)} · ${esc(latest.text.slice(0, 40))}</div>` : ''}</td>
      <td><span class="badge ${it.level === 'critical' ? 'crit' : it.level === 'warn' ? 'warn' : 'mute'}">${sevText[it.level] || esc(it.level)}</span></td>
      <td>${esc(scope)}</td>
      <td class="mono cell-compact">${esc(fullTs(it.startAt))}${it.endAt ? '<br>→ ' + esc(fullTs(it.endAt)) : '<br><span class="text-warn">进行中</span>'}</td>
      <td class="num"><div class="row-actions">
        <button class="btn tiny" data-update-inc="${esc(it.id)}">进展${updates.length ? ` (${updates.length})` : ''}</button>
        ${ongoing && nowSec >= it.startAt ? `<button class="btn tiny" data-end-inc="${esc(it.id)}">结束</button>` : ''}
        <button class="btn tiny" data-edit-inc="${esc(it.id)}">编辑</button>
        <button class="btn tiny danger" data-del-inc="${esc(it.id)}">删除</button>
      </div></td>
    </tr>`;
  }).join('');

  $('#view').innerHTML = `
    <section class="section">
      <div class="section-head">
        <h2 class="section-title">展示配置</h2>
        ${sectionActions('公开页 /status', '<a class="btn sm" href="/status" target="_blank" rel="noopener">打开公开页 ↗</a>')}
      </div>
      <form id="spForm" class="panel panel-pad form-stack">
        <div class="field">
          <span class="field-label">访问门槛</span>
          <div class="grid-2">
            ${checkbox('启用公开页（关闭后 /status 与 /api/status* 一律 404）', 'spEnabled', !!cfg.enabled)}
            <div>
              <span class="field-label">访问令牌（可选；留空表示知道地址即可访问）</span>
              <div class="row-actions" style="gap:8px">
                <input id="spToken" name="spToken" type="text" maxlength="64" value="${esc(cfg.token || '')}"
                  placeholder="16–64 位字母 / 数字 / - / _">
                <button type="button" class="btn sm" id="spTokenGen">生成</button>
              </div>
              <p class="field-hint">令牌会出现在链接里（?t=…）；怀疑外泄点「生成」即立刻换链，旧链接立即失效。</p>
            </div>
          </div>
        </div>
        <div class="field">
          <span class="field-label">逐台可见性</span>
          <p class="field-hint">取消「对外公开」即从公开页隐藏（连详情页一起 404）；备注只在公开页显示，与台账里的内部备注互不影响。</p>
          <div class="table-wrap"><table class="maint-table" data-page-size="10">
            <thead><tr><th>节点</th><th style="width:96px">对外公开</th><th>公开备注</th></tr></thead>
            <tbody>${spNodeRows}</tbody>
          </table></div>
        </div>
        <div class="grid-2">
          ${field('站点标题', 'title', cfg.title || '', { required: true, hint: '浏览器标签页与页面主标题' })}
          ${selectField('可用率日柱天数', 'historyDays', String(cfg.historyDays || 90),
            [{ v: '30', t: '30 天' }, { v: '60', t: '60 天' }, { v: '90', t: '90 天' }])}
        </div>
        <div class="field">
          <span class="field-label">置顶公告</span>
          <textarea name="annText" rows="2" placeholder="例如：今晚 23:00 主控迁移，期间可能短暂不可用。">${esc(ann.text || '')}</textarea>
        </div>
        <div class="grid-2">
          ${checkbox('启用公告', 'annEnabled', !!ann.enabled)}
          ${selectField('公告级别', 'annLevel', ann.level || 'info',
            [{ v: 'info', t: '信息' }, { v: 'warn', t: '警告' }, { v: 'critical', t: '严重' }])}
        </div>
        <div>
          <div class="field-label">公开字段（未勾选的字段不会出现在公开页，关闭是安全的默认值）</div>
          <div class="check-grid">${visBoxes}</div>
        </div>
        <div>
          <div class="field-label">显示区块</div>
          <div class="check-grid">${blockBoxes}</div>
        </div>
        <div class="form-footer">
          <button class="btn primary" type="submit">保存配置</button>
          <span id="spSaved" class="form-note"></span>
        </div>
      </form>
    </section>

    <section class="section">
      <div class="section-head">
        <h2 class="section-title">维护窗口</h2>
        ${sectionActions('窗口内不产生新告警，公开页显示「维护中」', '<button class="btn sm primary" id="mtAdd">＋ 新建维护窗口</button>')}
      </div>
      <div class="table-wrap"><table class="maint-table" data-page-size="10">
        <thead><tr><th>标题</th><th>范围</th><th>起止</th><th>状态</th><th class="num">操作</th></tr></thead>
        <tbody>${mtRows || '<tr><td colspan="5"><div class="empty">没有维护窗口</div></td></tr>'}</tbody>
      </table></div>
    </section>

    <section class="section">
      <div class="section-head">
        <h2 class="section-title">人工事件</h2>
        ${sectionActions('与告警一起出现在公开页时间线', '<button class="btn sm primary" id="incAdd">＋ 登记事件</button>')}
      </div>
      <div class="table-wrap"><table class="maint-table" data-page-size="10">
        <thead><tr><th>标题</th><th>级别</th><th>影响范围</th><th>时间</th><th class="num">操作</th></tr></thead>
        <tbody>${incRows || '<tr><td colspan="5"><div class="empty">没有人工事件</div></td></tr>'}</tbody>
      </table></div>
    </section>`;

  // ---- 生成访问令牌（立即保存并生效）----
  const genBtn = $('#spTokenGen');
  if (genBtn) {
    genBtn.onclick = async () => {
      try {
        const r = await adminApi('/api/admin/status-page/token', { method: 'POST' });
        $('#spToken').value = r.token || '';
        toast('已生成新令牌，旧链接立即失效');
      } catch (err) {
        toast('生成失败：' + err.message, 'err');
      }
    };
  }

  // ---- 保存展示配置 ----
  $('#spForm').onsubmit = async (ev) => {
    ev.preventDefault();
    const f = ev.target;
    const vis = {};
    STATUS_VIS_ITEMS.forEach(([k]) => { vis[k] = f.querySelector(`[name="vis_${k}"]`).checked; });
    const blocks = {};
    STATUS_BLOCK_ITEMS.forEach(([k]) => { blocks[k] = f.querySelector(`[name="blk_${k}"]`).checked; });
    const hiddenNodes = [];
    f.querySelectorAll('[data-hide-node]').forEach((el) => {
      if (!el.checked) hiddenNodes.push(el.dataset.hideNode);
    });
    const publicNotes = {};
    f.querySelectorAll('[data-note-node]').forEach((el) => {
      const v = el.value.trim();
      if (v) publicNotes[el.dataset.noteNode] = v;
    });
    const body = {
      enabled: f.querySelector('[name="spEnabled"]').checked,
      token: f.spToken.value.trim(),
      hiddenNodes,
      publicNotes,
      title: f.title.value.trim(),
      historyDays: parseInt(f.historyDays.value, 10) || 90,
      announcement: {
        enabled: f.querySelector('[name="annEnabled"]').checked,
        level: f.annLevel.value,
        text: f.annText.value.trim(),
      },
      visibility: vis,
      blocks,
    };
    try {
      await adminApi('/api/admin/status-page', { method: 'PUT', body: JSON.stringify(body) });
      $('#spSaved').textContent = '已保存 ✓';
      setTimeout(() => { const el = $('#spSaved'); if (el) el.textContent = ''; }, 2500);
      toast('公开页配置已更新');
    } catch (err) {
      toast('保存失败：' + err.message, 'err');
    }
  };

  // ---- 维护窗口 ----
  $('#mtAdd').onclick = () => openMaintenanceDialog(nodes);
  $$('[data-edit-mt]').forEach((b) => {
    b.onclick = () => {
      const m = mts.find((x) => x.id === b.dataset.editMt);
      if (m) openMaintenanceDialog(nodes, m);
    };
  });
  $$('[data-end-mt]').forEach((b) => {
    b.onclick = async () => {
      const m = mts.find((x) => x.id === b.dataset.endMt);
      if (!m) return;
      if (!(await modalConfirm('结束维护窗口', `立即结束维护窗口「${m.title}」？`, { okText: '结束' }))) return;
      try {
        await adminApi('/api/admin/maintenance', {
          method: 'POST',
          body: JSON.stringify({
            id: m.id, title: m.title, reason: m.reason, nodeIds: m.nodeIds || [],
            startAt: m.startAt, endAt: Math.max(m.startAt + 1, Math.floor(Date.now() / 1000)),
          }),
        });
        toast('维护窗口已结束');
        viewStatusPage();
      } catch (err) { toast('结束失败：' + err.message, 'err'); }
    };
  });
  $$('[data-del-mt]').forEach((b) => {
    b.onclick = async () => {
      if (!(await modalConfirm('删除维护窗口', '删除该维护窗口？窗口内正在进行的维护不会再显示。',
        { danger: true, okText: '删除' }))) return;
      try {
        await adminApi('/api/admin/maintenance/' + encodeURIComponent(b.dataset.delMt), { method: 'DELETE' });
        toast('已删除');
        viewStatusPage();
      } catch (err) { toast('删除失败：' + err.message, 'err'); }
    };
  });

  // ---- 人工事件 ----
  $('#incAdd').onclick = () => openIncidentDialog(nodes);
  $$('[data-update-inc]').forEach((b) => {
    b.onclick = () => {
      const it = incs.find((x) => x.id === b.dataset.updateInc);
      if (it) openIncidentUpdateDialog(it);
    };
  });
  $$('[data-edit-inc]').forEach((b) => {
    b.onclick = () => {
      const it = incs.find((x) => x.id === b.dataset.editInc);
      if (it) openIncidentDialog(nodes, it);
    };
  });
  $$('[data-end-inc]').forEach((b) => {
    b.onclick = async () => {
      const it = incs.find((x) => x.id === b.dataset.endInc);
      if (!it) return;
      if (!(await modalConfirm('结束事件', `将事件「${it.title}」标记为已结束？`, { okText: '标记结束' }))) return;
      try {
        await adminApi('/api/admin/incidents', {
          method: 'POST',
          body: JSON.stringify({
            id: it.id, title: it.title, body: it.body, level: it.level,
            nodeIds: it.nodeIds || [], startAt: it.startAt,
            endAt: Math.max(it.startAt + 1, Math.floor(Date.now() / 1000)),
          }),
        });
        toast('事件已结束');
        viewStatusPage();
      } catch (err) { toast('结束失败：' + err.message, 'err'); }
    };
  });
  $$('[data-del-inc]').forEach((b) => {
    b.onclick = async () => {
      if (!(await modalConfirm('删除事件', '删除该事件？它会同时从公开页时间线消失。',
        { danger: true, okText: '删除' }))) return;
      try {
        await adminApi('/api/admin/incidents/' + encodeURIComponent(b.dataset.delInc), { method: 'DELETE' });
        toast('已删除');
        viewStatusPage();
      } catch (err) { toast('删除失败：' + err.message, 'err'); }
    };
  });
}

function fullTs(ts) {
  const d = new Date(ts * 1000);
  const p = (n) => (n < 10 ? '0' : '') + n;
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
}

// dtLocal 把 Unix 秒转成 datetime-local 输入框需要的本地时间格式。
function dtLocal(ts) {
  if (!ts) return '';
  const d = new Date(ts * 1000);
  const p = (n) => (n < 10 ? '0' : '') + n;
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}T${p(d.getHours())}:${p(d.getMinutes())}`;
}

// nodePicker 生成"影响范围"多选框列表（全部节点 + 分组归类展示）。
function nodePicker(nodes, name, selected = []) {
  if (!nodes.length) return '<div class="empty">暂无节点</div>';
  const picked = new Set(selected);
  return `<div class="check-grid">${nodes.map((n) =>
    `<label class="check"><input type="checkbox" name="${name}" value="${esc(n.id)}"${picked.has(n.id) ? ' checked' : ''}><span>${esc(n.name)}</span></label>`
  ).join('')}</div>`;
}
function pickedIDs(form, name) {
  return $$(`input[name="${name}"]:checked`, form).map((c) => c.value);
}

function openMaintenanceDialog(nodes, mt) {
  const editing = !!mt;
  const dlg = openDialog(editing ? '编辑维护窗口' : '新建维护窗口', `
    <form id="mtForm" class="form-stack">
      ${field('标题', 'title', mt?.title || '', { required: true, placeholder: '例如：主控迁移' })}
      ${field('说明（可选）', 'reason', mt?.reason || '', { placeholder: '访客会在公开页看到这段说明' })}
      <div class="field"><span class="field-label">影响范围（不选 = 全部节点）</span>${nodePicker(nodes, 'mtNode', mt?.nodeIds || [])}</div>
      <div class="grid-2">
        ${field('开始（留空 = 立即）', 'startAt', editing ? dtLocal(mt.startAt) : '', { type: 'datetime-local' })}
        ${field('持续（分钟，默认 60）', 'minutes', editing ? String(Math.max(1, Math.round((mt.endAt - mt.startAt) / 60))) : '', { type: 'number', placeholder: '60' })}
      </div>
      <div class="form-actions">
        <button class="btn" type="button" data-close>取消</button>
        <button class="btn primary" type="submit">${editing ? '保存修改' : '创建'}</button>
      </div>
    </form>`);
  const f = dlg.querySelector('#mtForm');
  f.onsubmit = async (ev) => {
    ev.preventDefault();
    const start = f.startAt.value ? Math.floor(new Date(f.startAt.value).getTime() / 1000) : 0;
    const minutes = parseInt(f.minutes.value, 10) || 0;
    try {
      await adminApi('/api/admin/maintenance', {
        method: 'POST',
        body: JSON.stringify({
          id: editing ? mt.id : '',
          title: f.title.value.trim(),
          reason: f.reason.value.trim(),
          nodeIds: pickedIDs(f, 'mtNode'),
          startAt: start,
          minutes,
        }),
      });
      dlg.close();
      toast(editing ? '维护窗口已更新' : '维护窗口已创建');
      viewStatusPage();
    } catch (err) { toast((editing ? '保存失败：' : '创建失败：') + err.message, 'err'); }
  };
}

function openIncidentDialog(nodes, inc) {
  const editing = !!inc;
  const dlg = openDialog(editing ? '编辑事件' : '登记事件', `
    <form id="incForm" class="form-stack">
      ${field('标题', 'title', inc?.title || '', { required: true, placeholder: '例如：上游出口抖动' })}
      <div class="field"><span class="field-label">详情（可选）</span>
        <textarea name="body" rows="3" placeholder="发生了什么、影响什么、怎么处理">${esc(inc?.body || '')}</textarea></div>
      <div class="grid-2">
        ${selectField('级别', 'level', inc?.level || 'info',
          [{ v: 'info', t: '信息' }, { v: 'warn', t: '警告' }, { v: 'critical', t: '严重' }])}
        ${field('结束时间（留空 = 进行中）', 'endAt', inc?.endAt ? dtLocal(inc.endAt) : '', { type: 'datetime-local' })}
      </div>
      <div class="field"><span class="field-label">受影响节点（不选 = 全局）</span>${nodePicker(nodes, 'incNode', inc?.nodeIds || [])}</div>
      <div class="form-actions">
        <button class="btn" type="button" data-close>取消</button>
        <button class="btn primary" type="submit">${editing ? '保存修改' : '登记'}</button>
      </div>
    </form>`);
  const f = dlg.querySelector('#incForm');
  f.onsubmit = async (ev) => {
    ev.preventDefault();
    const end = f.endAt.value ? Math.floor(new Date(f.endAt.value).getTime() / 1000) : 0;
    try {
      await adminApi('/api/admin/incidents', {
        method: 'POST',
        body: JSON.stringify({
          id: editing ? inc.id : '',
          title: f.title.value.trim(),
          body: f.body.value.trim(),
          level: f.level.value,
          nodeIds: pickedIDs(f, 'incNode'),
          startAt: editing ? inc.startAt : 0,
          endAt: end,
        }),
      });
      dlg.close();
      toast(editing ? '事件已更新' : '事件已登记');
      viewStatusPage();
    } catch (err) { toast((editing ? '保存失败：' : '登记失败：') + err.message, 'err'); }
  };
}

// openIncidentUpdateDialog 给已有事件追加一条公开进展。
// 与"编辑事件"分开：编辑改的是标题/级别等元数据，进展是追加记录，
// 后者会保留时间线，访客能看到事件的处理过程。
function openIncidentUpdateDialog(inc) {
  const updates = inc.updates || [];
  const history = updates.length
    ? `<div class="info-list" style="margin-bottom:4px">${updates.slice().reverse().map((u) => `
        <div class="kv-row"><span class="kv-key mono">${esc(fullTs(u.ts))}</span>
        <span class="kv-val"><b>${esc(INC_UPDATE_LABELS[u.status] || u.status)}</b> · ${esc(u.text)}</span></div>`).join('')}</div>`
    : '<div class="field-hint">还没有进展记录。</div>';
  const dlg = openDialog('事件进展 · ' + inc.title, `
    <form id="incUpdForm" class="form-stack">
      <div class="field-hint">已发布记录（${updates.length}）</div>
      ${history}
      <div class="grid-2">
        ${selectField('状态', 'status', updates.length ? 'monitoring' : 'investigating',
          Object.entries(INC_UPDATE_LABELS).map(([v, t]) => ({ v, t })))}
      </div>
      <div class="field"><span class="field-label">进展说明</span>
        <textarea name="text" rows="3" required maxlength="500"
          placeholder="例如：已定位上游线路问题，正在切换备用出口。">${esc('')}</textarea></div>
      <div class="field-hint">发布后立即出现在公开事件时间线；状态选择「已恢复」时会同时把事件标记为结束。</div>
      <div class="form-actions">
        <button class="btn" type="button" data-close>取消</button>
        <button class="btn primary" type="submit">发布进展</button>
      </div>
    </form>`);
  const f = dlg.querySelector('#incUpdForm');
  f.onsubmit = async (ev) => {
    ev.preventDefault();
    const text = f.text.value.trim();
    if (!text) { toast('请填写进展说明', 'err'); return; }
    try {
      await adminApi('/api/admin/incidents/' + encodeURIComponent(inc.id) + '/updates', {
        method: 'POST',
        body: JSON.stringify({ status: f.status.value, text }),
      });
      dlg.close();
      toast('进展已发布');
      viewStatusPage();
    } catch (err) { toast('发布失败：' + err.message, 'err'); }
  };
}

// openUpgradeBatchDialog 创建 Agent 升级清单。
// 服务端不远程执行升级，清单只记录"升级前的版本"用于推导进度；
// 目标版本默认填控制端版本，便于统一升级到同一版本。
function openUpgradeBatchDialog(nodes, presetIDs, after) {
  if (!nodes.length) { toast('还没有节点可以加入清单', 'err'); return; }
  const picked = new Set(presetIDs || []);
  const current = state.serverVersion || '';
  const rows = nodes.map((n) => `<label class="check">
      <input type="checkbox" name="upNode" value="${esc(n.id)}"${picked.has(n.id) ? ' checked' : ''}>
      <span>${esc(n.name)} <span class="mono" style="color:var(--fg-3);font-size:11px">${esc(n.agentVersion || '未上报')}</span></span>
    </label>`).join('');
  const dlg = openDialog('新建 Agent 升级清单', `
    <form id="upBatchForm" class="form-stack">
      <div class="grid-2">
        ${field('目标版本', 'targetVersion', current, { placeholder: current || '例如 v1.14.0', hint: '留空则使用控制端版本' })}
        ${field('备注', 'note', '', { placeholder: '例如：周末维护窗口内升级' })}
      </div>
      <div class="field">
        <span class="field-label">选择节点（${nodes.length} 台）</span>
        <div class="row-actions" style="margin-bottom:8px">
          <button class="btn tiny" type="button" id="upPickOutdated">仅选可升级</button>
          <button class="btn tiny" type="button" id="upPickAll">全选</button>
          <button class="btn tiny" type="button" id="upPickNone">清空</button>
        </div>
        <div class="check-grid">${rows}</div>
      </div>
      <div class="field-hint">清单创建后按「节点当前 Agent 版本 ≠ 创建时版本」自动计算完成数；节点删除后标记为「已删除」。</div>
      <div class="form-actions">
        <button class="btn" type="button" data-close>取消</button>
        <button class="btn primary" type="submit">创建清单</button>
      </div>
    </form>`);
  const f = dlg.querySelector('#upBatchForm');
  const setPick = (fn) => {
    $$('input[name="upNode"]', f).forEach((c) => {
      const n = nodes.find((x) => x.id === c.value);
      c.checked = fn(n);
    });
  };
  dlg.querySelector('#upPickOutdated').onclick = () => setPick((n) => !!n && !!n.agentVersion && n.agentVersion !== current);
  dlg.querySelector('#upPickAll').onclick = () => setPick(() => true);
  dlg.querySelector('#upPickNone').onclick = () => setPick(() => false);
  f.onsubmit = async (ev) => {
    ev.preventDefault();
    const ids = pickedIDs(f, 'upNode');
    if (!ids.length) { toast('至少选择一个节点', 'err'); return; }
    try {
      await adminApi('/api/admin/agent-upgrades', {
        method: 'POST',
        body: JSON.stringify({
          nodeIds: ids,
          targetVersion: f.targetVersion.value.trim(),
          note: f.note.value.trim(),
        }),
      });
      dlg.close();
      // 创建成功必须有下一步指引：清单在设置页，这里直接弹确认 + 跳转按钮，
      // 不让用户猜"清单去哪了、接下来干什么"。
      const target = f.targetVersion.value.trim() || current || '—';
      const done = openDialog('升级清单已创建', `
        <p class="modal-sub">已为 <b>${ids.length}</b> 台节点建立升级清单，目标版本 <b class="mono">${esc(target)}</b>。</p>
        <p class="modal-sub">清单是<b>进度跟踪器</b>：到各节点执行接入命令升级 Agent，节点上报新版本后这里会自动标记完成。
          清单与进度在 <b>设置 → Agent 升级批次</b> 查看。</p>
        <div class="form-actions">
          <button class="btn" type="button" data-close>留在本页</button>
          <button class="btn primary" type="button" id="gotoUpgrades">前往升级批次</button>
        </div>`);
      done.querySelector('#gotoUpgrades').onclick = () => {
        done.close();
        state.scrollToAgentUpgrades = true;
        location.hash = '#/settings';
      };
      if (after) after();
    } catch (err) { toast('创建失败：' + err.message, 'err'); }
  };
}

// showNodeEdit 编辑节点台账，避免为了改名/改价删除节点、丢失历史。
// editNodeById 拉取完整节点台账后打开编辑弹窗，完成后刷新调用方页面。
async function editNodeById(id, after) {
  const n = await adminApi('/api/admin/nodes/' + encodeURIComponent(id));
  showNodeEdit(n, after);
}

// splitTags 解析逗号分隔的标签输入（中英文逗号都接受）。
function splitTags(s) {
  return String(s || '').split(/[,，]/).map((t) => t.trim()).filter(Boolean).slice(0, 8);
}

function showNodeEdit(n, after) {
  const dlg = document.createElement('div');
  dlg.className = 'modal-mask';
  dlg.innerHTML = `<div class="modal">
    <div class="modal-title">编辑节点</div>
    <p class="modal-sub">节点名称会显示在公开状态页，请勿填写主机名、IP 或可识别信息。</p>
    <form id="editNodeForm" class="form-grid">
      ${field('名称', 'name', n.name, { required: true, placeholder: '例如 prod-01' })}
      ${field('服务商', 'provider', n.provider, { placeholder: '棉花云 / 腾讯云 …' })}
      ${field('位置', 'region', n.region, { placeholder: '美国 / 香港 …' })}
      ${field('国家代码', 'country', n.country, { placeholder: 'US / JP / DE', hint: '两位 ISO 代码，公开页分布图使用' })}
      ${field('分组', 'group', n.group, { placeholder: 'prod / test' })}
      ${field('到期日', 'expireAt', n.expireAt, { placeholder: '2027-06-01' })}
      ${field('年付价', 'price', n.price, { type: 'number', placeholder: '11.00' })}
      ${selectField('币种', 'currency', n.currency || 'USD', [{ v: 'USD', t: 'USD ($)' }, { v: 'CNY', t: 'CNY (¥)' }])}
      ${field('月度流量配额（GB）', 'trafficQuotaGb', n.trafficQuotaGb || '', { type: 'number', placeholder: '0 = 不限制' })}
      ${field('流量重置日', 'trafficResetDay', n.trafficResetDay == null ? 1 : n.trafficResetDay, { type: 'number', hint: '每月 1–28 日' })}
      ${selectField('流量计费口径', 'trafficMode', n.trafficMode || 'sum', TRAFFIC_MODES.map((x) => ({ v: x.v, t: x.t })))}
      <div class="field-hint" style="grid-column:1/-1;margin-top:-6px">按商家计费方式选择：双边计费用「收发合计」，只算单向用对应单边口径。切换后本周期已用量会立即按新口径重算。</div>
      ${field('备注', 'note', n.note, { placeholder: '可选' })}
      ${field('标签', 'tags', (n.tags || []).join(', '), { placeholder: '例如：cn2, 高防, 备机', hint: '逗号分隔，最多 8 个；公开页开启「节点标签」后可见' })}
      ${field('排序权重', 'weight', n.weight, { type: 'number', placeholder: '0' })}
      ${checkbox('收藏（对比页优先展示）', 'favorite', !!n.favorite)}
      ${checkbox('告警豁免（不再评估该节点的任何指标规则）', 'alertExempt', !!n.alertExempt)}
      <div class="form-actions">
        <button class="btn" type="button" id="editCancel">取消</button>
        <button class="btn primary" type="submit">保存</button>
      </div>
    </form>
  </div>`;
  document.body.appendChild(dlg);
  const close = () => dlg.remove();
  dlg.querySelector('#editCancel').onclick = close;
  dlg.onclick = (e) => { if (e.target === dlg) close(); };
  dlg.querySelector('#editNodeForm').onsubmit = async (e) => {
    e.preventDefault();
    const d = formData(e.target);
    try {
      await adminApi('/api/admin/nodes/' + encodeURIComponent(n.id), {
        method: 'PUT',
        body: JSON.stringify({
          name: d.name, provider: d.provider, region: d.region, group: d.group,
          country: (d.country || '').toUpperCase(),
          expireAt: d.expireAt, price: Number(d.price) || 0, currency: d.currency,
          trafficQuotaGb: Number(d.trafficQuotaGb) || 0,
          trafficResetDay: Number(d.trafficResetDay) || 0,
          trafficMode: d.trafficMode || 'sum',
          tags: splitTags(d.tags),
          note: d.note, weight: Number(d.weight) || 0, favorite: !!d.favorite,
          alertExempt: !!d.alertExempt,
        }),
      });
      close();
      toast('节点已更新');
      (after || viewSettings)();
    } catch (err) {
      toast('保存失败：' + err.message, 'err');
    }
  };
}

/* ---------------- 审计日志 ---------------- */

const AUDIT_ACTIONS = [
  ['', '全部动作'],
  ['auth.login', '登录成功'],
  ['auth.login_failed', '登录失败'],
  ['auth.logout', '退出登录'],
  ['nodes.create', '新增节点'],
  ['nodes.update', '编辑节点'],
  ['nodes.delete', '删除节点'],
  ['nodes.batch', '批量操作节点'],
  ['agent-upgrades.create', '创建升级清单'],
  ['agent-upgrades.delete', '删除升级清单'],
  ['services.create', '新增服务'],
  ['services.update', '编辑服务'],
  ['services.delete', '删除服务'],
  ['rules.create', '新增告警规则'],
  ['rules.update', '编辑告警规则'],
  ['rules.delete', '删除告警规则'],
  ['settings.update', '修改设置'],
  ['statuspage.update', '修改状态页'],
  ['incidents.create', '发布事件'],
  ['incidents.update', '更新事件进展'],
  ['maintenance.create', '创建维护窗口'],
  ['tokens.create', '创建令牌'],
  ['tokens.delete', '删除令牌'],
  ['backup.export', '导出备份'],
  ['backup.run', '手动自动备份'],
  ['backup.restore', '导入备份'],
  ['export.action', '导出数据'],
  ['notify.test', '测试通知'],
];

async function viewAudit() {
  if (!state.authenticated) {
    state.authRequired = true;
    showLoginGate();
    return;
  }
  const f = state.auditFilters;
  const limit = 20;
  const params = new URLSearchParams({
    limit: String(limit),
    offset: String(Math.max(0, (state.auditPage - 1) * limit)),
    range: f.range,
  });
  if (f.action) params.set('action', f.action);
  if (state.search) params.set('q', state.search);
  const d = await adminApi('/api/admin/audit?' + params.toString());
  const entries = d.entries || [];
  const stats = d.stats || {};
  const total = d.total || 0;
  const pages = Math.max(1, Math.ceil(total / limit));
  const page = Math.max(1, Math.min(pages, state.auditPage));
  state.auditPage = page;

  const statusBadge = (code) => {
    const cls = code >= 500 ? 'crit' : code >= 400 ? 'warn' : 'ok';
    return `<span class="badge ${cls}">${code || '—'}</span>`;
  };
  const roleLabel = { session: '会话', 'api-token': 'API 令牌', 'admin-token': '管理令牌', basic: 'Basic' };
  const fmtTime = (ts) => new Date(ts * 1000).toLocaleString('zh-CN', { hour12: false });

  $('#view').innerHTML = `
    <div class="kpis" style="margin-bottom:20px">
      ${kpi('匹配记录', total, '条', `当前筛选 · 每页 ${limit} 条`)}
      ${kpi('内存保留', stats.count || 0, '条', '最近操作可直接检索')}
      ${kpi('保留期', stats.retentionDays || 90, '天', '过期自动清理')}
      ${kpi('审计文件', bytes(stats.bytes || 0), '', stats.earliest ? '最早 ' + clock(stats.earliest) : '尚无记录')}
    </div>

    <section class="section">
      <div class="section-head">
        <h2 class="section-title">管理操作</h2>
        ${sectionActions('只记录元数据，不保存请求体与密码')}
      </div>
      <div class="panel panel-pad" style="margin-bottom:12px">
        <div class="toolbar">
          <select id="auditRange">
            ${[['24h', '最近 24 小时'], ['7d', '最近 7 天'], ['30d', '最近 30 天'], ['90d', '最近 90 天'], ['', '全部时间']]
              .map(([v, t]) => `<option value="${v}"${v === f.range ? ' selected' : ''}>${t}</option>`).join('')}
          </select>
          <select id="auditAction">
            ${AUDIT_ACTIONS.map(([v, t]) => `<option value="${esc(v)}"${v === f.action ? ' selected' : ''}>${esc(t)}</option>`).join('')}
          </select>
          <span class="section-meta">${state.search ? '关键词：' + esc(state.search) : '可在右上角搜索操作人、路径或 IP'}</span>
        </div>
      </div>
      <div class="table-wrap">
        <table class="audit-table" data-page-size="10">
          <thead><tr><th>时间</th><th>动作</th><th>操作人</th><th>方式</th><th>方法</th><th>路径</th><th class="num">状态</th><th>IP</th></tr></thead>
          <tbody>${entries.map((e) => `<tr>
            <td class="mono" style="font-size:11.5px;white-space:nowrap">${esc(fmtTime(e.ts))}</td>
            <td class="strong">${esc(e.action)}${e.detail ? `<div class="field-hint">${esc(e.detail)}</div>` : ''}</td>
            <td>${esc(e.actor || '—')}</td>
            <td>${roleLabel[e.role] ? `<span class="badge mute">${roleLabel[e.role]}</span>` : '—'}</td>
            <td class="mono" style="font-size:11px">${esc(e.method || '—')}</td>
            <td class="mono" style="font-size:11.5px">${esc(e.path || '—')}</td>
            <td class="num">${statusBadge(e.status)}</td>
            <td class="mono" style="font-size:11.5px">${esc(e.ip || '—')}</td>
          </tr>`).join('') || `<tr><td colspan="8"><div class="empty">没有匹配的审计记录</div></td></tr>`}</tbody>
        </table>
      </div>
      ${pages > 1 ? `<div class="table-pager">
        <button class="btn tiny" data-audit-page="-1" ${page <= 1 ? 'disabled' : ''}>上一页</button>
        <span class="pager-info">第 <b class="mono">${page}</b> / ${pages} 页 · 共 ${total} 条</span>
        <button class="btn tiny" data-audit-page="1" ${page >= pages ? 'disabled' : ''}>下一页</button>
      </div>` : ''}
      <p class="field-hint section-hint">
        审计日志保存在数据目录的 <code>audit.jsonl</code>（权限 0600），保留 ${stats.retentionDays || 90} 天。
        登录失败、令牌增删、配置修改与数据导出都会记录；不记录请求体，避免密码与令牌泄露。
      </p>
    </section>`;

  $('#auditRange').onchange = (e) => {
    state.auditFilters.range = e.target.value;
    state.auditPage = 1;
    viewAudit();
  };
  $('#auditAction').onchange = (e) => {
    state.auditFilters.action = e.target.value;
    state.auditPage = 1;
    viewAudit();
  };
  $$('[data-audit-page]').forEach((b) => {
    b.onclick = () => {
      state.auditPage = page + Number(b.dataset.auditPage);
      viewAudit();
    };
  });
}
