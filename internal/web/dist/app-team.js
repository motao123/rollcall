import { tr } from './app-i18n.js';
/* Rollcall 管理台模块：团队成员管理（多用户，v1.70.0）
 * 零构建链（go:embed 直接分发）。原生 ES 模块：index.html 仅加载入口 /app.js，其余模块通过显式 import 声明依赖。
 *
 * 仅主账号可见（设置 → 账号安全 → 团队成员）：新建 / 编辑 / 重置密码 / 删除。
 * 团队成员走独立密码登录（可自助启用 TOTP / Passkey），角色决定权限边界（服务端强制）：
 *   admin    除主账号安全与团队成员管理外的全部管理权限
 *   operator 只读 + 告警确认/静默、通知重试、维护窗口、人工事件
 *   viewer   仅只读仪表盘
 */

import { $, $$, clock, esc, setBusy } from './app-core.js';
import { adminApi, field, selectField, toast } from './app-admin.js';
import { modalConfirm, openDialog } from './app-statuspage.js';
import { viewSettings } from './app-settings-view.js';

const ROLE_OPTIONS = [
  { v: 'admin', t: tr("管理员（除主账号安全与成员管理外的全部权限）") },
  { v: 'operator', t: tr("运维（告警确认 / 静默、通知重试、维护窗口、人工事件）") },
  { v: 'viewer', t: tr("只读（仅浏览仪表盘）") },
];

// roleOptionsFor 在内置角色之外追加自定义角色（名称 + 显示名）。
function roleOptionsFor(customRoles) {
  const extra = (Array.isArray(customRoles) ? customRoles : []).map((r) => ({ v: r.name, t: (r.label || r.name) + tr("（自定义：") + ((r.permissions || []).join('/') || tr("只读")) + '）' }));
  return ROLE_OPTIONS.concat(extra);
}

function teamFormHTML(m, options) {
  const editing = !!m;
  return `${tr("<form id=\"teamForm\" class=\"form-stack\">\n    <div class=\"grid-2\">\n      <label class=\"field\">\n        <span class=\"field-label\">用户名")}${editing ? '' : ' *'}</span>
        <input type="text" name="username" value="${esc(m ? m.username : '')}" maxlength="32" ${editing ? 'readonly' : 'required'}${tr(" placeholder=\"例如 alice\" autocomplete=\"off\">\n        <span class=\"field-hint\">2–32 位字母、数字、点、下划线或连字符，以字母或数字开头；创建后不可修改</span>\n      </label>\n      ")}${field(tr("邮箱（可选，可用于登录）"), 'email', m ? (m.email || '') : '', { hint: tr("同一邮箱不能与主账号或其他成员重复") })}
    </div>
    <div class="grid-2">
      ${selectField(tr("角色"), 'role', m ? m.role : 'viewer', options || ROLE_OPTIONS)}
      ${editing
    ? `${tr("<div class=\"field\"><span class=\"field-label\">状态</span>\n          <label class=\"check\"><input type=\"checkbox\" name=\"disabled\" ")}${m && m.disabled ? 'checked' : ''}${tr("><span>禁用该账号（立即无法登录，旧会话失效）</span></label>\n        </div>")}`
    : field(tr("初始密码 *"), 'password', '', { type: 'password', required: true, placeholder: tr("至少 12 位"), hint: tr("成员首次登录用；之后可在列表中重置") })}
    </div>
    ${editing ? tr("<p class=\"field-hint\">修改角色、邮箱或禁用状态后，该成员已登录的会话立即失效，需要用新角色重新登录。</p>") : ''}${tr("\n    <div class=\"form-actions\">\n      <button class=\"btn\" type=\"button\" data-close>取消</button>\n      <button class=\"btn primary\" type=\"submit\">")}${editing ? tr("保存修改") : tr("创建成员")}</button>
    </div>
  </form>`;
}

// openTeamUserDialog 新建 / 编辑团队成员。
function openTeamUserDialog(member, options) {
  const editing = !!member;
  const dlg = openDialog(editing ? `${tr("编辑成员 ")}${member.username}` : tr("新建团队成员"), teamFormHTML(member, options));
  const form = dlg.querySelector('#teamForm');
  form.onsubmit = async (ev) => {
    ev.preventDefault();
    const q = (n) => form.querySelector(`[name="${n}"]`);
    const username = String(q('username').value || '').trim();
    const email = String(q('email').value || '').trim();
    const role = q('role').value;
    if (!editing && !/^[A-Za-z0-9][A-Za-z0-9._-]{1,31}$/.test(username)) {
      toast(tr("用户名需为 2–32 位字母、数字、点、下划线或连字符，且以字母或数字开头"), 'err');
      q('username').focus();
      return;
    }
    const body = { role, email };
    if (editing) body.disabled = !!q('disabled').checked;
    else body.password = String(q('password').value || '');
    const btn = form.querySelector('button[type=submit]');
    setBusy(btn, true);
    try {
      if (editing) {
        await adminApi('/api/admin/users/' + encodeURIComponent(member.username), { method: 'PUT', body: JSON.stringify(body) });
        toast(tr("成员已更新，旧会话已失效"));
      } else {
        await adminApi('/api/admin/users', { method: 'POST', body: JSON.stringify(Object.assign({ username }, body)) });
        toast(tr("成员已创建：") + username);
      }
      dlg.close();
      viewSettings();
    } catch (err) {
      toast((editing ? tr("保存失败：") : tr("创建失败：")) + err.message, 'err');
      setBusy(btn, false);
    }
  };
}

// openTeamPasswordDialog 为成员重置密码（提交后旧会话立即失效）。
function openTeamPasswordDialog(member) {
  const dlg = openDialog(`${tr("重置密码：")}${member.username}`, `<form id="teamPwdForm" class="form-stack">
    ${field(tr("新密码 *"), 'password', '', { type: 'password', required: true, placeholder: tr("至少 12 位"), hint: tr("保存后该成员已登录的会话立即失效，需用新密码重新登录") })}${tr("\n    <div class=\"form-actions\">\n      <button class=\"btn\" type=\"button\" data-close>取消</button>\n      <button class=\"btn primary\" type=\"submit\">重置密码</button>\n    </div>\n  </form>")}`);
  const form = dlg.querySelector('#teamPwdForm');
  form.onsubmit = async (ev) => {
    ev.preventDefault();
    const password = String(form.querySelector('[name="password"]').value || '');
    const btn = form.querySelector('button[type=submit]');
    setBusy(btn, true);
    try {
      await adminApi('/api/admin/users/' + encodeURIComponent(member.username) + '/password', { method: 'POST', body: JSON.stringify({ password }) });
      toast(tr("密码已重置，旧会话已失效"));
      dlg.close();
      viewSettings();
    } catch (err) {
      toast(tr("重置失败：") + err.message, 'err');
      setBusy(btn, false);
    }
  };
}

// bindTeamUI 绑定「团队成员」区块的按钮（仅主账号视图渲染该区块）。
export function bindTeamUI(members, customRoles) {
  const list = Array.isArray(members) ? members : [];
  const opts = roleOptionsFor(customRoles);
  const find = (name) => list.find((m) => m.username === name);
  const addBtn = $('#teamAddBtn');
  if (addBtn) addBtn.onclick = () => openTeamUserDialog(null, opts);
  $$('[data-team-edit]').forEach((b) => {
    b.onclick = () => {
      const m = find(b.dataset.teamEdit);
      if (m) openTeamUserDialog(m, opts);
    };
  });
  $$('[data-team-pwd]').forEach((b) => {
    b.onclick = () => {
      const m = find(b.dataset.teamPwd);
      if (m) openTeamPasswordDialog(m);
    };
  });
  $$('[data-team-del]').forEach((b) => {
    b.onclick = async () => {
      const name = b.dataset.teamDel;
      if (!(await modalConfirm(tr("删除团队成员"), `${tr("删除成员 ")}${name}${tr("？其已登录的会话立即失效；历史审计记录保留。")}`, { danger: true, okText: tr("删除") }))) return;
      try {
        await adminApi('/api/admin/users/' + encodeURIComponent(name), { method: 'DELETE' });
        toast(tr("成员已删除"));
        viewSettings();
      } catch (err) { toast(tr("删除失败：") + err.message, 'err'); }
    };
  });
}

// bindSSOUI 绑定「单点登录（OIDC / SSO）」区块（仅主账号视图渲染该区块）。
// 表单字段与服务端 /api/admin/oidc 的合并语义对应：Client Secret 留空保持原值，
// 勾选「清除已保存的密钥」才清空；保存成功后重新进入设置页以刷新徽标与密钥状态。
export function bindSSOUI() {
  const form = $('#ssoForm');
  if (!form) return;
  const q = (n) => form.querySelector(`[name="${n}"]`);
  const statusEl = $('#ssoStatus');
  const setStatus = (text, ok) => {
    if (!statusEl) return;
    statusEl.textContent = text;
    statusEl.style.color = ok ? 'var(--ok)' : 'var(--crit)';
  };
  const testBtn = $('#ssoTestBtn');
  if (testBtn) {
    testBtn.onclick = async () => {
      setBusy(testBtn, true);
      setStatus(tr("正在检查提供方发现文档与签名密钥…"), true);
      try {
        const r = await adminApi('/api/admin/oidc/test', { method: 'POST' });
        if (r && r.ok) {
          setStatus(`${tr("连通正常：")}${r.issuer}${tr(" · 发现端点齐全 · ")}${r.keys}${tr(" 把签名密钥 · 认证方式 ")}${r.tokenAuthMethod || 'client_secret_post'}`, true);
        } else {
          setStatus(tr("连接失败：") + ((r && r.error) || tr("未知错误")), false);
        }
      } catch (err) {
        setStatus(tr("连接失败：") + err.message, false);
      }
      setBusy(testBtn, false);
    };
  }
  form.onsubmit = async (ev) => {
    ev.preventDefault();
    let providers;
    const provRaw = q('ssoProviders');
    if (provRaw) {
      providers = [];
      const lines = String(provRaw.value || '').split(/\r?\n/).map((x) => x.trim()).filter(Boolean);
      for (const line of lines) {
        const f = line.split('|').map((x) => x.trim());
        if (f.length < 4) {
          toast(tr("额外身份源格式：id | 名称 | Issuer | ClientID | ClientSecret | 默认角色 | 域名白名单 | true/false"), 'err');
          return;
        }
        const item = {
          id: f[0], name: f[1] || '', enabled: String(f[7] || 'false').toLowerCase() === 'true',
          issuer: f[2] || '', clientId: f[3] || '', defaultRole: f[5] || 'viewer',
          allowedDomains: (f[6] || '').split(/[\s,]+/).filter(Boolean),
        };
        if (f[4]) item.clientSecret = f[4];
        providers.push(item);
      }
    }
    const body = {
      enabled: q('ssoEnabled').checked,
      issuer: String(q('ssoIssuer').value || '').trim(),
      clientId: String(q('ssoClientId').value || '').trim(),
      scopes: String(q('ssoScopes').value || '').split(/[\s,]+/).map((x) => x.trim()).filter(Boolean),
      buttonLabel: String(q('ssoButtonLabel').value || '').trim(),
      autoProvision: q('ssoAutoProvision').checked,
      defaultRole: q('ssoDefaultRole').value,
      allowedDomains: String(q('ssoDomains').value || '').split(/[\r\n,]+/).map((x) => x.trim()).filter(Boolean),
    };
    const secret = String(q('ssoClientSecret').value || '');
    if (secret) body.clientSecret = secret;
    const clearBox = q('ssoClearSecret');
    if (clearBox && clearBox.checked) body.clearSecret = true;
    if (providers) body.providers = providers;
    const btn = form.querySelector('button[type=submit]');
    setBusy(btn, true);
    try {
      await adminApi('/api/admin/oidc', { method: 'PUT', body: JSON.stringify(body) });
      toast(tr("SSO 配置已保存"));
      viewSettings();
    } catch (err) {
      toast(tr("保存失败：") + err.message, 'err');
      setBusy(btn, false);
    }
  };
}


// bindSAMLUI 绑定「SAML 2.0 单点登录」区块（仅主账号视图渲染）。
export function bindSAMLUI() {
  const form = $('#samlForm');
  if (!form) return;
  const q = (n) => form.querySelector(`[name="${n}"]`);
  const statusEl = $('#samlStatus');
  const setStatus = (text, ok) => {
    if (!statusEl) return;
    statusEl.textContent = text;
    statusEl.style.color = ok ? 'var(--ok)' : 'var(--crit)';
  };
  const testBtn = $('#samlTestBtn');
  if (testBtn) {
    testBtn.onclick = async () => {
      setBusy(testBtn, true);
      setStatus(tr("正在检查证书与配置…"), true);
      try {
        const r = await adminApi('/api/admin/saml/test', { method: 'POST' });
        if (r && r.ok) {
          setStatus(`${tr("配置有效：证书主体 ")}${r.certSubject || '—'}${tr(" · 有效期至 ")}${clock(r.certNotAfter)} · SP Entity ID ${r.spEntityId}`, true);
        } else {
          setStatus(tr("检查未通过：") + ((r && r.error) || tr("未知错误")), false);
        }
      } catch (err) {
        setStatus(tr("检查失败：") + err.message, false);
      }
      setBusy(testBtn, false);
    };
  }
  form.onsubmit = async (ev) => {
    ev.preventDefault();
    const body = {
      enabled: q('samlEnabled').checked,
      idpEntityId: String(q('samlIdpEntityId').value || '').trim(),
      idpSsoUrl: String(q('samlIdpSsoUrl').value || '').trim(),
      spEntityId: String(q('samlSpEntityId').value || '').trim(),
      buttonLabel: String(q('samlButtonLabel').value || '').trim(),
      autoProvision: q('samlAutoProvision').checked,
      defaultRole: q('samlDefaultRole').value,
      allowedDomains: String(q('samlDomains').value || '').split(/[\r\n,]+/).map((x) => x.trim()).filter(Boolean),
    };
    const cert = String(q('samlIdpCert').value || '').trim();
    if (cert) body.idpCert = cert;
    const clearBox = q('samlClearCert');
    if (clearBox && clearBox.checked) body.clearCert = true;
    const btn = form.querySelector('button[type=submit]');
    setBusy(btn, true);
    try {
      await adminApi('/api/admin/saml', { method: 'PUT', body: JSON.stringify(body) });
      toast(tr("SAML 配置已保存"));
      viewSettings();
    } catch (err) {
      toast(tr("保存失败：") + err.message, 'err');
      setBusy(btn, false);
    }
  };
}

// bindRolesUI 绑定「自定义角色」区块（仅主账号视图渲染）。
export function bindRolesUI() {
  const form = $('#rolesForm');
  if (!form) return;
  const statusEl = $('#rolesStatus');
  form.onsubmit = async (ev) => {
    ev.preventDefault();
    const raw = String(form.querySelector('[name="rolesLines"]').value || '');
    const roles = [];
    for (const line of raw.split(/\r?\n/).map((x) => x.trim()).filter(Boolean)) {
      const f = line.split('|').map((x) => x.trim());
      if (f.length < 1 || !f[0]) {
        if (statusEl) statusEl.textContent = tr("角色格式：名称 | 显示名 | 权限");
        return;
      }
      roles.push({ name: f[0], label: f[1] || '', permissions: (f[2] || '').split(/[\s,]+/).filter(Boolean) });
    }
    const btn = form.querySelector('button[type=submit]');
    setBusy(btn, true);
    try {
      await adminApi('/api/admin/roles', { method: 'PUT', body: JSON.stringify({ roles }) });
      toast(tr("角色定义已保存"));
      viewSettings();
    } catch (err) {
      toast(tr("保存失败：") + err.message, 'err');
      if (statusEl) statusEl.textContent = err.message;
      setBusy(btn, false);
    }
  };
}
