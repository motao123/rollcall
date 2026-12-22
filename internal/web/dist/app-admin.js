import { tr } from './app-i18n.js';
/* Rollcall 管理台模块：通用后台助手、管理员账号与两步验证
 * 零构建链（go:embed 直接分发）。原生 ES 模块：index.html 仅加载入口 /app.js，其余模块通过显式 import 声明依赖。
 */

import { $, authLost, esc, reqEnd, reqStart, setBusy, state } from './app-core.js';
import { viewSettings } from './app-settings-view.js';
import { openDialog } from './app-statuspage.js';
import { updateUserMenu } from './app.js';

/* ---------------- 设置 / 管理 ---------------- */

// 主题偏好仍保存在本机；管理会话由服务端 HttpOnly Cookie 承载，
// 前端不再保存任何凭证。
export const LS_THEME = 'rollcall-theme';
export const LS_THEME_LEGACY = 'probe-theme';

// 服务端下发的外观配置（仅固定字段）。用户本机手动切换模式仍优先，
// 强调色 / 圆角 / 密度则始终跟随运营配置。
export let serverTheme = null;

// ES 模块的导入绑定对导入方只读：其他模块修改 serverTheme 统一调用 setServerTheme，
// 读取仍可直接 import（live binding 会看到更新后的值）。
export function setServerTheme(v) { serverTheme = v; }

export function lsGet(key, legacy) {
  return localStorage.getItem(key) || localStorage.getItem(legacy) || '';
}
export function lsSet(key, legacy, v) {
  localStorage.setItem(key, v);
  localStorage.removeItem(legacy); // 迁移后清掉旧 key，避免两份不一致
}

// 登录后所有管理请求都靠同源 Cookie；写操作额外带 X-Requested-With，
// 与服务端的 CSRF 校验配套。
export async function adminApi(path, opts = {}) {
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
        const err = new Error(tr("请求超时（30 秒），请稍后重试"));
        err.status = 0;
        throw err;
      }
      const err = new Error(tr("网络请求失败，请检查与服务端的连接"));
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

/* ---------------- 通知（Toast 队列 + 消息记录） ----------------
   v1.59.0 起从「单条覆盖」改为最多同时显示 3 条的堆叠队列：
   - 连续相同的文案只重置计时，不重复堆叠；
   - 错误停留 4.6s、提示 3.2s，鼠标悬停暂停倒计时，点击立即关闭；
   - #toast 仍是容器（保留 id 兼容既有断言与样式钩子），每条是 .toast 子项；
   - 最近 40 条只留在本页内存，可在「命令面板 → 最近消息记录」查看。 */
export const toastLog = [];
const TOAST_MAX_VISIBLE = 3;
let toastSeq = 0;

function toastStackEl() {
  let el = document.getElementById('toast');
  if (!el) {
    el = document.createElement('div');
    el.id = 'toast';
    el.className = 'toast-stack';
    el.setAttribute('aria-live', 'polite');
    el.setAttribute('aria-atomic', 'false');
    el.setAttribute('role', 'region');
    el.setAttribute('aria-label', tr("操作通知"));
    document.body.appendChild(el);
  }
  return el;
}

function dismissToast(el) {
  if (!el || el.dataset.leaving === '1') return;
  el.dataset.leaving = '1';
  clearTimeout(Number(el.dataset.timer) || 0);
  el.classList.remove('show');
  el.classList.add('out');
  setTimeout(() => {
    if (el.parentNode) el.parentNode.removeChild(el);
    const stack = document.getElementById('toast');
    if (stack && !stack.querySelector('.toast')) stack.classList.remove('show');
  }, 180);
}

// toast 统一反馈：默认成功（深底），err 红底并持续更久，info 强调色。
export function toast(msg, kind = 'ok') {
  const text = String(msg ?? '');
  const ts = Date.now();
  toastLog.push({ id: ++toastSeq, ts, msg: text, kind });
  if (toastLog.length > 40) toastLog.shift();

  const stack = toastStackEl();
  // 连续触发同一文案：重置已有项的计时并重新播放入场动效，避免堆叠重复。
  const same = Array.from(stack.querySelectorAll('.toast')).find(
    (x) => x.dataset.msg === text && x.dataset.kind === kind && x.dataset.leaving !== '1');
  if (same) {
    clearTimeout(Number(same.dataset.timer) || 0);
    same.classList.remove('show');
    void same.offsetWidth;
    same.classList.add('show');
    const ttlSame = kind === 'err' ? 4600 : 3200;
    same.dataset.timer = String(setTimeout(() => dismissToast(same), ttlSame));
    return;
  }

  const visible = Array.from(stack.querySelectorAll('.toast')).filter((x) => x.dataset.leaving !== '1');
  if (visible.length >= TOAST_MAX_VISIBLE) dismissToast(visible[0]);

  const el = document.createElement('div');
  el.className = 'toast ' + kind;
  el.dataset.msg = text;
  el.dataset.kind = kind;
  el.textContent = text;
  // 读屏播报：错误用 alert 立即播报，其余用 status 礼貌播报。
  el.setAttribute('role', kind === 'err' ? 'alert' : 'status');
  el.setAttribute('aria-live', kind === 'err' ? 'assertive' : 'polite');
  el.title = tr("点击关闭");
  el.addEventListener('click', () => dismissToast(el));
  // 悬停时暂停自动消失（用户正在阅读错误信息，不应该被计时器抢走）
  el.addEventListener('mouseenter', () => { clearTimeout(Number(el.dataset.timer) || 0); });
  el.addEventListener('mouseleave', () => {
    el.dataset.timer = String(setTimeout(() => dismissToast(el), 1600));
  });
  stack.appendChild(el);
  stack.classList.add('show');
  void el.offsetWidth;
  el.classList.add('show');
  const ttl = kind === 'err' ? 4600 : 3200;
  el.dataset.timer = String(setTimeout(() => dismissToast(el), ttl));
}

export function toastClock(ts) {
  const d = new Date(ts);
  const p = (n) => String(n).padStart(2, '0');
  return `${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`;
}

// openToastHistory：查看本页最近的通知记录（错误 / 提示 / 完成）。
export function openToastHistory() {
  const renderRows = () => (toastLog.length
    ? toastLog.slice().reverse().map((t) => `<li class="toast-log-item ${esc(t.kind)}">
        <span class="toast-log-time mono">${toastClock(t.ts)}</span>
        <span class="toast-log-kind">${t.kind === 'err' ? tr("错误") : t.kind === 'info' ? tr("提示") : tr("完成")}</span>
        <span class="toast-log-msg">${esc(t.msg)}</span>
      </li>`).join('')
    : tr("<li class=\"empty compact\">本页还没有操作通知</li>"));
  const d = openDialog(tr("最近消息记录"), `${tr("\n    <p class=\"modal-sub\">只保留当前页面最近 40 条操作反馈，刷新页面后清空；不会写入服务器。</p>\n    <ul class=\"toast-log\" id=\"toastLogList\">")}${renderRows()}${tr("</ul>\n    <div class=\"form-actions\">\n      <button class=\"btn\" type=\"button\" id=\"toastLogClear\">清空记录</button>\n      <button class=\"btn primary\" type=\"button\" data-close>关闭</button>\n    </div>")}`);
  d.querySelector('#toastLogClear').onclick = () => {
    toastLog.length = 0;
    const list = d.querySelector('#toastLogList');
    if (list) list.innerHTML = renderRows();
  };
}

export function field(label, name, value, opts = {}) {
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

export function checkbox(label, name, checked) {
  return `<label class="check">
    <input type="checkbox" name="${name}"${checked ? ' checked' : ''}>
    <span>${esc(label)}</span>
  </label>`;
}

export function selectField(label, name, value, options) {
  return `<label class="field">
    <span class="field-label">${esc(label)}</span>
    <select name="${name}">
      ${options.map((o) => `<option value="${esc(o.v)}"${o.v === value ? ' selected' : ''}>${esc(o.t)}</option>`).join('')}
    </select>
  </label>`;
}

export function formData(form) {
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
  if (info) info.textContent = `${u.email || tr("未设置邮箱")}${tr(" · 会话有效期 7 天")}`;
  updateUserMenu();
}

function applyAccountResponse(res) {
  if (res && res.user) state.user = res.user;
  refreshAccountCard();
}

export function showAccountDialog() {
  const u = state.user || {};
  const dlg = openDialog(tr("编辑管理员账号"), `${tr("\n    <p class=\"modal-sub\">保存后当前浏览器会自动续签会话，其他已登录设备需要重新登录。</p>\n    <form class=\"form-grid\" id=\"accountForm\">\n      <label class=\"field\">\n        <span class=\"field-label\">用户名 *</span>\n        <input type=\"text\" name=\"username\" value=\"")}${esc(u.username || '')}${tr("\" required minlength=\"2\" maxlength=\"32\"\n          pattern=\"[A-Za-z0-9][A-Za-z0-9._-]{1,31}\" autocomplete=\"username\">\n        <span class=\"field-hint\">2–32 位字母、数字、点、下划线或连字符</span>\n      </label>\n      <label class=\"field\">\n        <span class=\"field-label\">邮箱</span>\n        <input type=\"email\" name=\"email\" value=\"")}${esc(u.email || '')}${tr("\" maxlength=\"254\" autocomplete=\"email\">\n        <span class=\"field-hint\">可选；填写后可用邮箱登录</span>\n      </label>\n      <label class=\"field\">\n        <span class=\"field-label\">当前密码 *</span>\n        <input type=\"password\" name=\"currentPassword\" required autocomplete=\"current-password\">\n        <span class=\"field-hint\">验证身份后才能保存</span>\n      </label>\n      ")}${String(u.totpEnabled) === 'true' ? `${tr("\n      <label class=\"field\">\n        <span class=\"field-label\">动态验证码 *</span>\n        <input type=\"text\" name=\"code\" inputmode=\"numeric\" pattern=\"[0-9]{6}\" maxlength=\"6\"\n          autocomplete=\"one-time-code\" placeholder=\"身份验证器中的 6 位数字\" required>\n        <span class=\"field-hint\">已启用两步验证，修改账号需要动态码（每个码只能用一次）</span>\n      </label>")}` : ''}${tr("\n      <div class=\"form-actions\">\n        <button class=\"btn\" type=\"button\" data-close>取消</button>\n        <button class=\"btn primary\" type=\"submit\">保存账号</button>\n      </div>\n    </form>")}`);
  const form = dlg.querySelector('#accountForm');
  form.onsubmit = async (e) => {
    e.preventDefault();
    const d = formData(form);
    const btn = form.querySelector('button[type=submit]');
    setBusy(btn, true);
    btn.textContent = tr("保存中…");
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
      toast(tr("账号已更新"));
    } catch (err) {
      setBusy(btn, false);
      btn.textContent = tr("保存账号");
      toast(tr("保存失败：") + err.message, 'err');
    }
  };
  form.querySelector('input[name=username]').focus();
}

export function showPasswordDialog() {
  const dlg = openDialog(tr("修改管理员密码"), `${tr("\n    <p class=\"modal-sub\">密码至少 12 个字符。修改成功后其他设备上的会话立即失效，当前浏览器自动续签。</p>\n    <form class=\"form-grid\" id=\"passwordForm\">\n      <label class=\"field\">\n        <span class=\"field-label\">当前密码 *</span>\n        <input type=\"password\" name=\"currentPassword\" required autocomplete=\"current-password\">\n      </label>\n      <label class=\"field\">\n        <span class=\"field-label\">新密码 *</span>\n        <input type=\"password\" name=\"newPassword\" required minlength=\"12\" autocomplete=\"new-password\">\n        <span class=\"field-hint\">至少 12 个字符</span>\n      </label>\n      <label class=\"field\">\n        <span class=\"field-label\">确认新密码 *</span>\n        <input type=\"password\" name=\"confirmPassword\" required minlength=\"12\" autocomplete=\"new-password\">\n      </label>\n      ")}${String((state.user || {}).totpEnabled) === 'true' ? `${tr("\n      <label class=\"field\">\n        <span class=\"field-label\">动态验证码 *</span>\n        <input type=\"text\" name=\"code\" inputmode=\"numeric\" pattern=\"[0-9]{6}\" maxlength=\"6\"\n          autocomplete=\"one-time-code\" placeholder=\"身份验证器中的 6 位数字\" required>\n        <span class=\"field-hint\">已启用两步验证，修改密码需要动态码（每个码只能用一次）</span>\n      </label>")}` : ''}${tr("\n      <div class=\"form-actions\">\n        <button class=\"btn\" type=\"button\" data-close>取消</button>\n        <button class=\"btn primary\" type=\"submit\">修改密码</button>\n      </div>\n    </form>")}`);
  const form = dlg.querySelector('#passwordForm');
  form.onsubmit = async (e) => {
    e.preventDefault();
    const d = formData(form);
    if (d.newPassword !== d.confirmPassword) {
      toast(tr("两次输入的新密码不一致"), 'err');
      return;
    }
    const btn = form.querySelector('button[type=submit]');
    setBusy(btn, true);
    btn.textContent = tr("提交中…");
    try {
      const res = await adminApi('/api/admin/account/password', {
        method: 'POST',
        body: JSON.stringify({
          currentPassword: d.currentPassword, newPassword: d.newPassword, code: d.code || '',
        }),
      });
      applyAccountResponse(res);
      dlg.close();
      toast(tr("密码已修改，其他设备需重新登录"));
    } catch (err) {
      setBusy(btn, false);
      btn.textContent = tr("修改密码");
      toast(tr("修改失败：") + err.message, 'err');
    }
  };
  form.querySelector('input[name=currentPassword]').focus();
}

/* ---------------- 两步验证 ---------------- */

export function showTOTPSetupDialog() {
  const dlg = openDialog(tr("启用两步验证"), `${tr("\n    <p class=\"modal-sub\">使用 Google Authenticator、1Password、Microsoft Authenticator 等扫描或手动录入密钥。启用后登录需要额外输入 6 位动态码。</p>\n    <form id=\"totpSetupForm\" class=\"form-grid\">\n      <label class=\"field\">\n        <span class=\"field-label\">当前密码 *</span>\n        <input type=\"password\" name=\"password\" required autocomplete=\"current-password\">\n        <span class=\"field-hint\">生成密钥前需要验证身份</span>\n      </label>\n      <div class=\"form-actions\">\n        <button class=\"btn primary\" type=\"button\" id=\"totpGen\">生成密钥</button>\n        <button class=\"btn\" type=\"button\" data-close>取消</button>\n      </div>\n    </form>\n    <div id=\"totpStep2\" hidden>\n      <div class=\"panel panel-pad\" data-s=\"margin-top:12px\">\n        <div class=\"field-label\">手动录入密钥</div>\n        <pre class=\"code\" id=\"totpSecret\" data-s=\"word-break:break-all\"></pre>\n        <p class=\"field-hint\" data-s=\"margin:6px 0 0\">在身份验证器中选择「手动输入」，类型选 TOTP，粘贴上面的密钥。</p>\n        <details data-s=\"margin-top:8px\">\n          <summary class=\"field-hint\" data-s=\"cursor:pointer\">显示 otpauth 链接</summary>\n          <pre class=\"code\" id=\"totpURL\" data-s=\"word-break:break-all\"></pre>\n        </details>\n      </div>\n      <form id=\"totpEnableForm\" class=\"form-grid\" data-s=\"margin-top:10px\">\n        <label class=\"field\">\n          <span class=\"field-label\">动态验证码 *</span>\n          <input type=\"text\" name=\"code\" inputmode=\"numeric\" pattern=\"[0-9]{6}\" maxlength=\"6\" placeholder=\"6 位数字\" required autocomplete=\"one-time-code\">\n          <span class=\"field-hint\">输入身份验证器中当前显示的 6 位数字</span>\n        </label>\n        <div class=\"form-actions\">\n          <button class=\"btn primary\" type=\"submit\">验证并启用</button>\n        </div>\n      </form>\n    </div>")}`);
  const form = dlg.querySelector('#totpSetupForm');
  let password = '';
  dlg.querySelector('#totpGen').onclick = async (e) => {
    const pwd = form.password.value;
    if (!pwd) { toast(tr("请输入当前密码"), 'err'); return; }
    setBusy(e.target, true);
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
      toast(tr("生成失败：") + err.message, 'err');
      setBusy(e.target, false);
    }
  };
  dlg.querySelector('#totpEnableForm').onsubmit = async (e) => {
    e.preventDefault();
    const code = e.target.code.value.trim();
    const btn = e.target.querySelector('button[type=submit]');
    setBusy(btn, true);
    try {
      const r = await adminApi('/api/admin/account/totp', {
        method: 'POST', body: JSON.stringify({ action: 'enable', currentPassword: password, code }),
      });
      applyAccountResponse(r);
      dlg.close();
      toast(tr("两步验证已启用，下次登录需输入动态码"));
      viewSettings();
    } catch (err) {
      toast(tr("启用失败：") + err.message, 'err');
      setBusy(btn, false);
    }
  };
}

export function showTOTPDisableDialog() {
  const dlg = openDialog(tr("停用两步验证"), `${tr("\n    <p class=\"modal-sub\" data-s=\"color:var(--warn)\">停用后仅凭密码即可登录，安全性会下降。请输入当前密码与动态验证码确认。</p>\n    <form id=\"totpDisableForm\" class=\"form-grid\">\n      <label class=\"field\">\n        <span class=\"field-label\">当前密码 *</span>\n        <input type=\"password\" name=\"password\" required autocomplete=\"current-password\">\n      </label>\n      <label class=\"field\">\n        <span class=\"field-label\">动态验证码 *</span>\n        <input type=\"text\" name=\"code\" inputmode=\"numeric\" pattern=\"[0-9]{6}\" maxlength=\"6\" required autocomplete=\"one-time-code\">\n      </label>\n      <div class=\"form-actions\">\n        <button class=\"btn danger\" type=\"submit\">确认停用</button>\n        <button class=\"btn\" type=\"button\" data-close>取消</button>\n      </div>\n    </form>")}`);
  const form = dlg.querySelector('#totpDisableForm');
  form.onsubmit = async (e) => {
    e.preventDefault();
    const v = formData(form);
    const btn = form.querySelector('button[type=submit]');
    setBusy(btn, true);
    try {
      const r = await adminApi('/api/admin/account/totp', {
        method: 'POST', body: JSON.stringify({ action: 'disable', currentPassword: v.password, code: v.code }),
      });
      applyAccountResponse(r);
      dlg.close();
      toast(tr("两步验证已停用"));
      viewSettings();
    } catch (err) {
      toast(tr("停用失败：") + err.message, 'err');
      setBusy(btn, false);
    }
  };
}

export function showRawToken(token, meta) {
  const dlg = openDialog(tr("API 令牌已创建"), `${tr("\n    <p class=\"modal-sub\">明文只显示这一次，关闭后无法再次查看。请立即复制并保存到密钥管理系统。</p>\n    <pre class=\"code\" id=\"rawTokenText\" data-s=\"word-break:break-all\"></pre>\n    <p class=\"field-hint\">名称：")}${esc((meta && meta.name) || '')}${tr(" · 范围：")}${esc(((meta && meta.scopes) || []).join(', '))}${tr(" · 路径：")}${esc(((meta && meta.paths) || []).join(', ') || tr("全部"))}${tr("</p>\n    <div class=\"form-actions\">\n      <button class=\"btn primary\" id=\"copyTokenBtn\" type=\"button\">复制令牌</button>\n      <button class=\"btn\" type=\"button\" data-close>关闭</button>\n    </div>")}`);
  dlg.querySelector('#rawTokenText').textContent = token;
  dlg.querySelector('#copyTokenBtn').onclick = async (e) => {
    try {
      await navigator.clipboard.writeText(token);
      e.target.textContent = tr("已复制 ✓");
    } catch (err) {
      const range = document.createRange();
      range.selectNodeContents(dlg.querySelector('#rawTokenText'));
      const sel = getSelection(); sel.removeAllRanges(); sel.addRange(range);
      toast(tr("已选中令牌文本，请 Ctrl+C 复制"));
    }
  };
}
