import { tr } from './app-i18n.js';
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
  const dlg = openDialog(tr("启用两步验证"), `${tr("\n    <p class=\"modal-sub\">使用 Google Authenticator、1Password、Microsoft Authenticator 等录入密钥。启用后密码登录需要额外输入 6 位动态码；SSO 登录不受影响。</p>\n    <form id=\"myTotpSetupForm\" class=\"form-grid\">\n      <label class=\"field\">\n        <span class=\"field-label\">当前密码 *</span>\n        <input type=\"password\" name=\"password\" required autocomplete=\"current-password\">\n        <span class=\"field-hint\">生成密钥前需要验证身份</span>\n      </label>\n      <div class=\"form-actions\">\n        <button class=\"btn primary\" type=\"button\" id=\"myTotpGen\">生成密钥</button>\n        <button class=\"btn\" type=\"button\" data-close>取消</button>\n      </div>\n    </form>\n    <div id=\"myTotpStep2\" hidden>\n      <div class=\"panel panel-pad\" data-s=\"margin-top:12px\">\n        <div class=\"field-label\">手动录入密钥</div>\n        <pre class=\"code\" id=\"myTotpSecret\" data-s=\"word-break:break-all\"></pre>\n        <p class=\"field-hint\" data-s=\"margin:6px 0 0\">在身份验证器中选择「手动输入」，类型选 TOTP，粘贴上面的密钥。</p>\n        <details data-s=\"margin-top:8px\">\n          <summary class=\"field-hint\" data-s=\"cursor:pointer\">显示 otpauth 链接</summary>\n          <pre class=\"code\" id=\"myTotpURL\" data-s=\"word-break:break-all\"></pre>\n        </details>\n      </div>\n      <form id=\"myTotpEnableForm\" class=\"form-grid\" data-s=\"margin-top:10px\">\n        <label class=\"field\">\n          <span class=\"field-label\">动态验证码 *</span>\n          <input type=\"text\" name=\"code\" inputmode=\"numeric\" pattern=\"[0-9]{6}\" maxlength=\"6\" placeholder=\"6 位数字\" required autocomplete=\"one-time-code\">\n          <span class=\"field-hint\">输入身份验证器中当前显示的 6 位数字</span>\n        </label>\n        <div class=\"form-actions\">\n          <button class=\"btn primary\" type=\"submit\">验证并启用</button>\n        </div>\n      </form>\n    </div>")}`);
  const form = dlg.querySelector('#myTotpSetupForm');
  let password = '';
  const gen = dlg.querySelector('#myTotpGen');
  gen.onclick = async () => {
    const pwd = form.password.value;
    if (!pwd) { toast(tr("请输入当前密码"), 'err'); return; }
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
      toast(tr("生成失败：") + err.message, 'err');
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
      toast(tr("两步验证已启用，下次密码登录需输入动态码"));
      viewMyAccount();
    } catch (err) {
      toast(tr("启用失败：") + err.message, 'err');
      setBusy(btn, false);
    }
  };
}

// openMyTOTPDisableDialog 团队成员停用两步验证（当前密码 + 动态验证码）。
function openMyTOTPDisableDialog() {
  const dlg = openDialog(tr("停用两步验证"), `${tr("\n    <p class=\"modal-sub\" data-s=\"color:var(--warn)\">停用后仅凭密码即可登录，安全性会下降。请输入当前密码与动态验证码确认。</p>\n    <form id=\"myTotpDisableForm\" class=\"form-grid\">\n      <label class=\"field\">\n        <span class=\"field-label\">当前密码 *</span>\n        <input type=\"password\" name=\"password\" required autocomplete=\"current-password\">\n      </label>\n      <label class=\"field\">\n        <span class=\"field-label\">动态验证码 *</span>\n        <input type=\"text\" name=\"code\" inputmode=\"numeric\" pattern=\"[0-9]{6}\" maxlength=\"6\" required autocomplete=\"one-time-code\">\n      </label>\n      <div class=\"form-actions\">\n        <button class=\"btn danger\" type=\"submit\">确认停用</button>\n        <button class=\"btn\" type=\"button\" data-close>取消</button>\n      </div>\n    </form>")}`);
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
      toast(tr("两步验证已停用"));
      viewMyAccount();
    } catch (err) {
      toast(tr("停用失败：") + err.message, 'err');
      setBusy(btn, false);
    }
  };
}

// viewMyAccount 渲染「我的账号」页面（路由 #/account，所有登录角色可访问）。
export function viewMyAccount() {
  const u = state.user || {};
  const roleLabel = ROLE_LABELS[userRole()] || userRole();
  if (isOwner()) {
    $('#view').innerHTML = `${tr("\n      <section class=\"section\">\n        <div class=\"section-head\">\n          <h2 class=\"section-title\">我的账号</h2>\n          <span class=\"section-meta\">主账号</span>\n        </div>\n        <div class=\"panel panel-pad account-panel\">\n          <span class=\"account-avatar\" aria-hidden=\"true\">")}${esc((u.username || 'A').slice(0, 1).toUpperCase())}</span>
          <div class="account-info">
            <div class="account-name">${esc(u.username || 'admin')}</div>
            <div class="field-hint">${esc(u.email || tr("未设置邮箱"))}${tr(" · 角色 主账号</div>\n          </div>\n          <div class=\"account-actions\">\n            <a class=\"btn primary\" href=\"#/settings?tab=account\">前往 设置 → 账号安全</a>\n          </div>\n        </div>\n        <p class=\"field-hint section-hint\">主账号的账号资料、密码、两步验证（TOTP）与 Passkey 在「设置 → 账号安全」中管理。</p>\n      </section>")}`;
    return;
  }
  const totpOn = u.totpEnabled === true || String(u.totpEnabled) === 'true';
  const source = u.source === 'oidc' ? tr("SSO 账号") : tr("面板账号");
  $('#view').innerHTML = `${tr("\n    <section class=\"section\">\n      <div class=\"section-head\">\n        <h2 class=\"section-title\">我的账号</h2>\n        <span class=\"section-meta\">")}${esc(roleLabel)} · ${esc(source)}</span>
      </div>
      <div class="panel panel-pad account-panel">
        <span class="account-avatar" aria-hidden="true">${esc((u.username || 'U').slice(0, 1).toUpperCase())}</span>
        <div class="account-info">
          <div class="account-name">${esc(u.username || '')}</div>
          <div class="field-hint">${esc(u.email || tr("未设置邮箱"))}${tr(" · 角色 ")}${esc(roleLabel)}${tr("</div>\n        </div>\n      </div>\n      <p class=\"field-hint section-hint\">账号资料、角色、邮箱与密码由主账号在「设置 → 账号安全 → 团队成员」中管理；两步验证可在此自助开启或停用。</p>\n    </section>\n    <section class=\"section\">\n      <div class=\"section-head\">\n        <h2 class=\"section-title\">两步验证</h2>\n        <span class=\"section-meta\">登录时在密码之外额外校验身份验证器动态码（TOTP，30 秒轮换）</span>\n      </div>\n      <div class=\"panel panel-pad inline-panel\">\n        <span class=\"badge ")}${totpOn ? 'ok' : 'mute'}">${totpOn ? tr("两步验证已启用") : tr("两步验证未启用")}</span>
        <span class="section-meta">${totpOn ? tr("密码登录需要输入 6 位动态码；SSO 登录不受影响。") : tr("启用后密码登录需额外输入 6 位动态码；不影响 SSO 登录。")}</span>
        <button class="btn ${totpOn ? 'danger' : 'primary'}" id="myTotpBtn" type="button">${totpOn ? tr("停用两步验证") : tr("启用两步验证")}${tr("</button>\n      </div>\n    </section>\n    <section class=\"section\" id=\"myPasskeySection\">\n      <div class=\"section-head\">\n        <h2 class=\"section-title\">Passkey</h2>\n        <span class=\"section-meta\">注册后可免密码登录（设备指纹 / PIN / 安全密钥）；启用两步验证时添加或吊销凭据需额外输入动态码</span>\n      </div>\n      <div class=\"panel panel-pad\">\n        <div id=\"myPkList\" class=\"field-hint\">正在加载…</div>\n        <div class=\"form-actions\" data-s=\"margin-top:10px\">\n          <button class=\"btn primary\" id=\"myPkAddBtn\" type=\"button\">添加 Passkey</button>\n        </div>\n      </div>\n    </section>")}`;
  $('#myTotpBtn').onclick = () => {
    if (totpOn) openMyTOTPDisableDialog();
    else openMyTOTPSetupDialog();
  };
  $('#myPkAddBtn').onclick = () => openMyPasskeyAddDialog();
  refreshMyPasskeys();
}

// ---------- 成员级 Passkey 自助管理（v1.73.0） ----------
function b64urlToBytes(s) {
  const pad = s.length % 4 === 0 ? '' : '='.repeat(4 - (s.length % 4));
  const bin = atob(s.replace(/-/g, '+').replace(/_/g, '/') + pad);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

function bytesToB64url(b) {
  let bin = '';
  for (const c of b) bin += String.fromCharCode(c);
  return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}

function fmtPkTime(ts) {
  if (!ts) return '—';
  try { return new Date(ts * 1000).toLocaleString(); } catch (_) { return String(ts); }
}

async function refreshMyPasskeys() {
  const box = $('#myPkList');
  if (!box) return;
  try {
    const r = await adminApi('/api/admin/me/passkeys');
    const list = r.passkeys || [];
    box.innerHTML = list.length
      ? list.map((pk) => `<div class="info-row" data-s="align-items:center;gap:10px">
          <span class="info-k" data-s="flex:1;min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap">${esc(pk.name || 'Passkey')}${tr("<br><span class=\"field-hint\">创建 ")}${esc(fmtPkTime(pk.createdAt))}${tr(" · 最近使用 ")}${esc(pk.lastUsedAt ? fmtPkTime(pk.lastUsedAt) : tr("从未"))}</span></span>
          <button class="btn tiny danger" type="button" data-my-pk-remove="${esc(pk.id)}" data-my-pk-name="${esc(pk.name || '')}${tr("\">吊销</button>\n        </div>")}`).join('')
      : tr("<div class=\"field-hint\">尚未注册 Passkey。点击「添加 Passkey」用当前设备创建一把。</div>");
    box.querySelectorAll('[data-my-pk-remove]').forEach((b) => {
      b.onclick = () => openMyPasskeyRemoveDialog(b.dataset.myPkRemove, b.dataset.myPkName);
    });
  } catch (err) {
    box.textContent = tr("读取 Passkey 列表失败：") + err.message;
  }
}

function openMyPasskeyAddDialog() {
  const u = state.user || {};
  const totpOn = u.totpEnabled === true || String(u.totpEnabled) === 'true';
  const dlg = openDialog(tr("添加 Passkey"), `${tr("\n    <p class=\"modal-sub\">浏览器会弹出认证器（设备指纹 / 安全密钥 / PIN）。注册成功后可用它免密码登录面板。</p>\n    <label class=\"field\"><span class=\"field-label\">设备别名（可选）</span>\n      <input name=\"pkName\" type=\"text\" maxlength=\"64\" placeholder=\"例如：MacBook 触控 ID\"></label>\n    <label class=\"field\"><span class=\"field-label\">当前密码 *</span>\n      <input name=\"pkPassword\" type=\"password\" autocomplete=\"current-password\" required></label>\n    ")}${totpOn ? tr("<label class=\"field\"><span class=\"field-label\">动态验证码 *</span><input name=\"pkTotp\" type=\"text\" inputmode=\"numeric\" pattern=\"[0-9]{6}\" maxlength=\"6\" autocomplete=\"one-time-code\" required></label>") : ''}${tr("\n    <p class=\"field-hint\">Passkey 绑定当前访问的域名（RP ID），换域名后需重新注册。</p>\n    <div class=\"form-actions\">\n      <button class=\"btn\" type=\"button\" data-close>取消</button>\n      <button class=\"btn primary\" type=\"button\" id=\"myPkGo\">开始注册</button>\n    </div>")}`);
  dlg.querySelector('#myPkGo').onclick = async () => {
    const name = dlg.querySelector('[name=pkName]').value.trim();
    const password = dlg.querySelector('[name=pkPassword]').value;
    const totpEl = dlg.querySelector('[name=pkTotp]');
    const totpCode = totpEl ? totpEl.value.trim() : '';
    if (!password) { toast(tr("请输入当前密码"), 'err'); return; }
    if (totpOn && !totpCode) { toast(tr("请输入动态验证码"), 'err'); return; }
    const btn = dlg.querySelector('#myPkGo');
    btn.disabled = true;
    btn.textContent = tr("等待认证器…");
    try {
      const begin = await adminApi('/api/admin/me/passkeys/register/begin', { method: 'POST', body: JSON.stringify({ name }) });
      const cred = await navigator.credentials.create({
        publicKey: {
          challenge: b64urlToBytes(begin.challenge),
          rp: { id: begin.rpId, name: 'Rollcall' },
          user: { id: b64urlToBytes(begin.userId), name: begin.userName, displayName: begin.userName },
          pubKeyCredParams: [{ type: 'public-key', alg: -7 }],
          timeout: begin.timeout || 120000,
          excludeCredentials: (begin.excludeCredentials || []).map((c) => ({ id: b64urlToBytes(c.id), type: c.type })),
          authenticatorSelection: { residentKey: 'required', userVerification: 'preferred' },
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
      if (totpCode) finishBody.totpCode = totpCode;
      const fin = await adminApi('/api/admin/me/passkeys/register/finish', { method: 'POST', body: JSON.stringify(finishBody) });
      dlg.close();
      toast(`${tr("Passkey 已注册（共 ")}${fin.passkeys}${tr(" 把）")}`);
      if (state.user) state.user.passkeyCount = fin.passkeys;
      refreshMyPasskeys();
    } catch (ex) {
      btn.disabled = false;
      btn.textContent = tr("开始注册");
      if (ex && /NotAllowedError/.test(ex.message || String(ex))) toast(tr("认证器操作被取消或超时"), 'err');
      else toast(tr("注册失败：") + (ex.message || ex), 'err');
    }
  };
}

function openMyPasskeyRemoveDialog(credID, name) {
  const u = state.user || {};
  const totpOn = u.totpEnabled === true || String(u.totpEnabled) === 'true';
  const dlg = openDialog(tr("吊销 Passkey"), `${tr("\n    <p class=\"modal-sub\">吊销「")}${esc(name || tr("该凭据"))}${tr("」后，对应设备将无法再用它登录。需要当前密码确认。</p>\n    <label class=\"field\"><span class=\"field-label\">当前密码 *</span>\n      <input name=\"pkPassword\" type=\"password\" autocomplete=\"current-password\" required></label>\n    ")}${totpOn ? tr("<label class=\"field\"><span class=\"field-label\">动态验证码 *</span><input name=\"pkTotp\" type=\"text\" inputmode=\"numeric\" pattern=\"[0-9]{6}\" maxlength=\"6\" autocomplete=\"one-time-code\" required></label>") : ''}${tr("\n    <div class=\"form-actions\">\n      <button class=\"btn\" type=\"button\" data-close>取消</button>\n      <button class=\"btn danger\" type=\"button\" id=\"myPkRevokeGo\">吊销</button>\n    </div>")}`);
  dlg.querySelector('#myPkRevokeGo').onclick = async () => {
    const password = dlg.querySelector('[name=pkPassword]').value;
    const totpEl = dlg.querySelector('[name=pkTotp]');
    const body = { currentPassword: password, id: credID };
    if (totpEl) body.totpCode = totpEl.value.trim();
    const btn = dlg.querySelector('#myPkRevokeGo');
    setBusy(btn, true);
    try {
      await adminApi('/api/admin/me/passkeys/remove', { method: 'POST', body: JSON.stringify(body) });
      dlg.close();
      toast(tr("Passkey 已吊销"));
      refreshMyPasskeys();
    } catch (err) {
      toast(tr("吊销失败：") + err.message, 'err');
      setBusy(btn, false);
    }
  };
}
