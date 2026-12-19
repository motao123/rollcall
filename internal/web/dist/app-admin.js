/* Rollcall 管理台模块：通用后台助手、管理员账号与两步验证
 * 零构建链（go:embed 直接分发）。加载顺序见 index.html：app-core → app-tables → app-ui → app-admin → app-views-* → app-settings → app-statuspage → app-audit → app.js
 */
'use strict';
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
  reqStart();
  try {
    const method = (opts.method || 'GET').toUpperCase();
    const headers = { Accept: 'application/json', ...(opts.headers || {}) };
    if (opts.body != null) headers['Content-Type'] = 'application/json';
    if (method !== 'GET' && method !== 'HEAD') headers['X-Requested-With'] = 'XMLHttpRequest';
    // 写操作最慢的是远端连通性测试 / 备份上传，统一给 30 秒上限：
    // 没有超时的请求一旦被中间层静默挂住，按钮会永远停在禁用态。
    const ctl = new AbortController();
    const timer = setTimeout(() => ctl.abort(), opts.timeoutMs || 30000);
    let r;
    try {
      const { timeoutMs, signal, ...fetchOpts } = opts;
      r = await fetch(path, {
        ...fetchOpts,
        headers,
        credentials: 'same-origin',
        signal: signal || ctl.signal,
      });
    } catch (e) {
      if (e && e.name === 'AbortError') {
        const err = new Error('请求超时（30 秒），请稍后重试');
        err.status = 0;
        throw err;
      }
      const err = new Error('网络请求失败，请检查与服务端的连接');
      err.status = 0;
      throw err;
    } finally {
      clearTimeout(timer);
    }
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
  } finally {
    reqEnd();
  }
}

let toastTimer = null;
// toast 统一反馈：默认成功（深底），err 红底并持续更久，info 强调色。
function toast(msg, kind = 'ok') {
  let el = document.getElementById('toast');
  if (!el) {
    el = document.createElement('div');
    el.id = 'toast';
    el.className = 'toast';
    document.body.appendChild(el);
  }
  // 读屏播报：错误用 alert 立即播报，其余用 status 礼貌播报。
  el.setAttribute('role', kind === 'err' ? 'alert' : 'status');
  el.setAttribute('aria-live', kind === 'err' ? 'assertive' : 'polite');
  // 连续触发同一文案时也重新播放入场动效，避免用户误以为没有响应。
  el.classList.remove('show');
  void el.offsetWidth;
  el.textContent = msg;
  el.className = 'toast show ' + kind;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => { el.className = 'toast'; }, kind === 'err' ? 4600 : 3200);
}

function field(label, name, value, opts = {}) {
  const type = opts.type || 'text';
  const ph = opts.placeholder ? ` placeholder="${esc(opts.placeholder)}"` : '';
  const req = opts.required ? ' required' : '';
  // 约束属性（min/max/minlength/maxlength/step/pattern）写进标签后由浏览器原生校验；
  // app-core 的 invalid 捕获会把它翻成行内中文错误，不再依赖英文气泡。
  const extra = ['min', 'max', 'minlength', 'maxlength', 'step', 'pattern']
    .filter((k) => opts[k] != null && opts[k] !== '')
    .map((k) => ` ${k}="${esc(opts[k])}"`).join('')
    + (opts.title ? ` title="${esc(opts.title)}"` : '');
  const hint = opts.hint ? `<span class="field-hint">${esc(opts.hint)}</span>` : '';
  return `<label class="field">
    <span class="field-label">${esc(label)}${opts.required ? ' *' : ''}</span>
    <input type="${type}" name="${name}" value="${esc(value ?? '')}"${ph}${req}${extra} autocomplete="off">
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
      <div class="panel panel-pad" data-s="margin-top:12px">
        <div class="field-label">手动录入密钥</div>
        <pre class="code" id="totpSecret" data-s="word-break:break-all"></pre>
        <p class="field-hint" data-s="margin:6px 0 0">在身份验证器中选择「手动输入」，类型选 TOTP，粘贴上面的密钥。</p>
        <details data-s="margin-top:8px">
          <summary class="field-hint" data-s="cursor:pointer">显示 otpauth 链接</summary>
          <pre class="code" id="totpURL" data-s="word-break:break-all"></pre>
        </details>
      </div>
      <form id="totpEnableForm" class="form-grid" data-s="margin-top:10px">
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
    <p class="modal-sub" data-s="color:var(--warn)">停用后仅凭密码即可登录，安全性会下降。请输入当前密码与动态验证码确认。</p>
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
    <pre class="code" id="rawTokenText" data-s="word-break:break-all"></pre>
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
