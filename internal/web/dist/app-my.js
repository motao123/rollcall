/* Rollcall 管理台模块：我的账号（所有已登录成员可访问）
 * 零构建链（go:embed 直接分发）。原生 ES 模块：index.html 仅加载入口 /app.js，其余模块通过显式 import 声明依赖。
 *
 * 主账号的账号资料 / 密码 / TOTP / Passkey 在「设置 → 账号安全」中管理；
 * 团队成员（admin / operator / viewer 任意角色）在此自助管理两步验证（TOTP，v1.72.0）。
 * 启用与停用都要求当前密码；停用还需提供并消费一个动态码。接口为 authSelf（仅面板会话）。
 */

import { $, ROLE_LABELS, esc, isOwner, setBusy, state, userRole } from './app-core.js';
import { adminApi, formData, toast } from './app-admin.js';
import { openDialog } from './app-statuspage.js';

// openMyTOTPSetupDialog 团队成员启用两步验证：先验证当前密码生成密钥，再输入 6 位动态码确认。
function openMyTOTPSetupDialog() {
  const dlg = openDialog('启用两步验证', `
    <p class="modal-sub">使用 Google Authenticator、1Password、Microsoft Authenticator 等录入密钥。启用后密码登录需要额外输入 6 位动态码；SSO 登录不受影响。</p>
    <form id="myTotpSetupForm" class="form-grid">
      <label class="field">
        <span class="field-label">当前密码 *</span>
        <input type="password" name="password" required autocomplete="current-password">
        <span class="field-hint">生成密钥前需要验证身份</span>
      </label>
      <div class="form-actions">
        <button class="btn primary" type="button" id="myTotpGen">生成密钥</button>
        <button class="btn" type="button" data-close>取消</button>
      </div>
    </form>
    <div id="myTotpStep2" hidden>
      <div class="panel panel-pad" data-s="margin-top:12px">
        <div class="field-label">手动录入密钥</div>
        <pre class="code" id="myTotpSecret" data-s="word-break:break-all"></pre>
        <p class="field-hint" data-s="margin:6px 0 0">在身份验证器中选择「手动输入」，类型选 TOTP，粘贴上面的密钥。</p>
        <details data-s="margin-top:8px">
          <summary class="field-hint" data-s="cursor:pointer">显示 otpauth 链接</summary>
          <pre class="code" id="myTotpURL" data-s="word-break:break-all"></pre>
        </details>
      </div>
      <form id="myTotpEnableForm" class="form-grid" data-s="margin-top:10px">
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
  const form = dlg.querySelector('#myTotpSetupForm');
  let password = '';
  const gen = dlg.querySelector('#myTotpGen');
  gen.onclick = async () => {
    const pwd = form.password.value;
    if (!pwd) { toast('请输入当前密码', 'err'); return; }
    setBusy(gen, true);
    try {
      const r = await adminApi('/api/admin/me/totp', { method: 'POST', body: JSON.stringify({ action: 'setup', currentPassword: pwd }) });
      password = pwd;
      dlg.querySelector('#myTotpSecret').textContent = r.secret || '';
      dlg.querySelector('#myTotpURL').textContent = r.otpauth || '';
      dlg.querySelector('#myTotpStep2').hidden = false;
      form.hidden = true;
      dlg.querySelector('#myTotpEnableForm [name=code]').focus();
    } catch (err) {
      toast('生成失败：' + err.message, 'err');
      setBusy(gen, false);
    }
  };
  dlg.querySelector('#myTotpEnableForm').onsubmit = async (e) => {
    e.preventDefault();
    const code = e.target.code.value.trim();
    const btn = e.target.querySelector('button[type=submit]');
    setBusy(btn, true);
    try {
      const r = await adminApi('/api/admin/me/totp', { method: 'POST', body: JSON.stringify({ action: 'enable', currentPassword: password, code }) });
      if (r && r.user) state.user = Object.assign({}, state.user, r.user);
      dlg.close();
      toast('两步验证已启用，下次密码登录需输入动态码');
      viewMyAccount();
    } catch (err) {
      toast('启用失败：' + err.message, 'err');
      setBusy(btn, false);
    }
  };
}

// openMyTOTPDisableDialog 团队成员停用两步验证（当前密码 + 动态验证码）。
function openMyTOTPDisableDialog() {
  const dlg = openDialog('停用两步验证', `
    <p class="modal-sub" data-s="color:var(--warn)">停用后仅凭密码即可登录，安全性会下降。请输入当前密码与动态验证码确认。</p>
    <form id="myTotpDisableForm" class="form-grid">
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
  const form = dlg.querySelector('#myTotpDisableForm');
  form.onsubmit = async (e) => {
    e.preventDefault();
    const v = formData(form);
    const btn = form.querySelector('button[type=submit]');
    setBusy(btn, true);
    try {
      const r = await adminApi('/api/admin/me/totp', { method: 'POST', body: JSON.stringify({ action: 'disable', currentPassword: v.password, code: v.code }) });
      if (r && r.user) state.user = Object.assign({}, state.user, r.user);
      dlg.close();
      toast('两步验证已停用');
      viewMyAccount();
    } catch (err) {
      toast('停用失败：' + err.message, 'err');
      setBusy(btn, false);
    }
  };
}

// viewMyAccount 渲染「我的账号」页面（路由 #/account，所有登录角色可访问）。
export function viewMyAccount() {
  const u = state.user || {};
  const roleLabel = ROLE_LABELS[userRole()] || userRole();
  if (isOwner()) {
    $('#view').innerHTML = `
      <section class="section">
        <div class="section-head">
          <h2 class="section-title">我的账号</h2>
          <span class="section-meta">主账号</span>
        </div>
        <div class="panel panel-pad account-panel">
          <span class="account-avatar" aria-hidden="true">${esc((u.username || 'A').slice(0, 1).toUpperCase())}</span>
          <div class="account-info">
            <div class="account-name">${esc(u.username || 'admin')}</div>
            <div class="field-hint">${esc(u.email || '未设置邮箱')} · 角色 主账号</div>
          </div>
          <div class="account-actions">
            <a class="btn primary" href="#/settings?tab=account">前往 设置 → 账号安全</a>
          </div>
        </div>
        <p class="field-hint section-hint">主账号的账号资料、密码、两步验证（TOTP）与 Passkey 在「设置 → 账号安全」中管理。</p>
      </section>`;
    return;
  }
  const totpOn = u.totpEnabled === true || String(u.totpEnabled) === 'true';
  const source = u.source === 'oidc' ? 'SSO 账号' : '面板账号';
  $('#view').innerHTML = `
    <section class="section">
      <div class="section-head">
        <h2 class="section-title">我的账号</h2>
        <span class="section-meta">${esc(roleLabel)} · ${esc(source)}</span>
      </div>
      <div class="panel panel-pad account-panel">
        <span class="account-avatar" aria-hidden="true">${esc((u.username || 'U').slice(0, 1).toUpperCase())}</span>
        <div class="account-info">
          <div class="account-name">${esc(u.username || '')}</div>
          <div class="field-hint">${esc(u.email || '未设置邮箱')} · 角色 ${esc(roleLabel)}</div>
        </div>
      </div>
      <p class="field-hint section-hint">账号资料、角色、邮箱与密码由主账号在「设置 → 账号安全 → 团队成员」中管理；两步验证可在此自助开启或停用。</p>
    </section>
    <section class="section">
      <div class="section-head">
        <h2 class="section-title">两步验证</h2>
        <span class="section-meta">登录时在密码之外额外校验身份验证器动态码（TOTP，30 秒轮换）</span>
      </div>
      <div class="panel panel-pad inline-panel">
        <span class="badge ${totpOn ? 'ok' : 'mute'}">${totpOn ? '两步验证已启用' : '两步验证未启用'}</span>
        <span class="section-meta">${totpOn ? '密码登录需要输入 6 位动态码；SSO 登录不受影响。' : '启用后密码登录需额外输入 6 位动态码；不影响 SSO 登录。'}</span>
        <button class="btn ${totpOn ? 'danger' : 'primary'}" id="myTotpBtn" type="button">${totpOn ? '停用两步验证' : '启用两步验证'}</button>
      </div>
    </section>`;
  $('#myTotpBtn').onclick = () => {
    if (totpOn) openMyTOTPDisableDialog();
    else openMyTOTPSetupDialog();
  };
}
