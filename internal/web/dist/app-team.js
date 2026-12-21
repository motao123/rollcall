/* Rollcall 管理台模块：团队成员管理（多用户，v1.70.0）
 * 零构建链（go:embed 直接分发）。原生 ES 模块：index.html 仅加载入口 /app.js，其余模块通过显式 import 声明依赖。
 *
 * 仅主账号可见（设置 → 账号安全 → 团队成员）：新建 / 编辑 / 重置密码 / 删除。
 * 团队成员走独立密码登录（无 TOTP / Passkey），角色决定权限边界（服务端强制）：
 *   admin    除主账号安全与团队成员管理外的全部管理权限
 *   operator 只读 + 告警确认/静默、通知重试、维护窗口、人工事件
 *   viewer   仅只读仪表盘
 */

import { $, $$, esc, setBusy } from './app-core.js';
import { adminApi, field, selectField, toast } from './app-admin.js';
import { modalConfirm, openDialog } from './app-statuspage.js';
import { viewSettings } from './app-settings-view.js';

const ROLE_OPTIONS = [
  { v: 'admin', t: '管理员（除主账号安全与成员管理外的全部权限）' },
  { v: 'operator', t: '运维（告警确认 / 静默、通知重试、维护窗口、人工事件）' },
  { v: 'viewer', t: '只读（仅浏览仪表盘）' },
];

function teamFormHTML(m) {
  const editing = !!m;
  return `<form id="teamForm" class="form-stack">
    <div class="grid-2">
      <label class="field">
        <span class="field-label">用户名${editing ? '' : ' *'}</span>
        <input type="text" name="username" value="${esc(m ? m.username : '')}" maxlength="32" ${editing ? 'readonly' : 'required'} placeholder="例如 alice" autocomplete="off">
        <span class="field-hint">2–32 位字母、数字、点、下划线或连字符，以字母或数字开头；创建后不可修改</span>
      </label>
      ${field('邮箱（可选，可用于登录）', 'email', m ? (m.email || '') : '', { hint: '同一邮箱不能与主账号或其他成员重复' })}
    </div>
    <div class="grid-2">
      ${selectField('角色', 'role', m ? m.role : 'viewer', ROLE_OPTIONS)}
      ${editing
    ? `<div class="field"><span class="field-label">状态</span>
          <label class="check"><input type="checkbox" name="disabled" ${m && m.disabled ? 'checked' : ''}><span>禁用该账号（立即无法登录，旧会话失效）</span></label>
        </div>`
    : field('初始密码 *', 'password', '', { type: 'password', required: true, placeholder: '至少 10 位', hint: '成员首次登录用；之后可在列表中重置' })}
    </div>
    ${editing ? '<p class="field-hint">修改角色、邮箱或禁用状态后，该成员已登录的会话立即失效，需要用新角色重新登录。</p>' : ''}
    <div class="form-actions">
      <button class="btn" type="button" data-close>取消</button>
      <button class="btn primary" type="submit">${editing ? '保存修改' : '创建成员'}</button>
    </div>
  </form>`;
}

// openTeamUserDialog 新建 / 编辑团队成员。
function openTeamUserDialog(member) {
  const editing = !!member;
  const dlg = openDialog(editing ? `编辑成员 ${member.username}` : '新建团队成员', teamFormHTML(member));
  const form = dlg.querySelector('#teamForm');
  form.onsubmit = async (ev) => {
    ev.preventDefault();
    const q = (n) => form.querySelector(`[name="${n}"]`);
    const username = String(q('username').value || '').trim();
    const email = String(q('email').value || '').trim();
    const role = q('role').value;
    if (!editing && !/^[A-Za-z0-9][A-Za-z0-9._-]{1,31}$/.test(username)) {
      toast('用户名需为 2–32 位字母、数字、点、下划线或连字符，且以字母或数字开头', 'err');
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
        toast('成员已更新，旧会话已失效');
      } else {
        await adminApi('/api/admin/users', { method: 'POST', body: JSON.stringify(Object.assign({ username }, body)) });
        toast('成员已创建：' + username);
      }
      dlg.close();
      viewSettings();
    } catch (err) {
      toast((editing ? '保存失败：' : '创建失败：') + err.message, 'err');
      setBusy(btn, false);
    }
  };
}

// openTeamPasswordDialog 为成员重置密码（提交后旧会话立即失效）。
function openTeamPasswordDialog(member) {
  const dlg = openDialog(`重置密码：${member.username}`, `<form id="teamPwdForm" class="form-stack">
    ${field('新密码 *', 'password', '', { type: 'password', required: true, placeholder: '至少 10 位', hint: '保存后该成员已登录的会话立即失效，需用新密码重新登录' })}
    <div class="form-actions">
      <button class="btn" type="button" data-close>取消</button>
      <button class="btn primary" type="submit">重置密码</button>
    </div>
  </form>`);
  const form = dlg.querySelector('#teamPwdForm');
  form.onsubmit = async (ev) => {
    ev.preventDefault();
    const password = String(form.querySelector('[name="password"]').value || '');
    const btn = form.querySelector('button[type=submit]');
    setBusy(btn, true);
    try {
      await adminApi('/api/admin/users/' + encodeURIComponent(member.username) + '/password', { method: 'POST', body: JSON.stringify({ password }) });
      toast('密码已重置，旧会话已失效');
      dlg.close();
      viewSettings();
    } catch (err) {
      toast('重置失败：' + err.message, 'err');
      setBusy(btn, false);
    }
  };
}

// bindTeamUI 绑定「团队成员」区块的按钮（仅主账号视图渲染该区块）。
export function bindTeamUI(members) {
  const list = Array.isArray(members) ? members : [];
  const find = (name) => list.find((m) => m.username === name);
  const addBtn = $('#teamAddBtn');
  if (addBtn) addBtn.onclick = () => openTeamUserDialog(null);
  $$('[data-team-edit]').forEach((b) => {
    b.onclick = () => {
      const m = find(b.dataset.teamEdit);
      if (m) openTeamUserDialog(m);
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
      if (!(await modalConfirm('删除团队成员', `删除成员 ${name}？其已登录的会话立即失效；历史审计记录保留。`, { danger: true, okText: '删除' }))) return;
      try {
        await adminApi('/api/admin/users/' + encodeURIComponent(name), { method: 'DELETE' });
        toast('成员已删除');
        viewSettings();
      } catch (err) { toast('删除失败：' + err.message, 'err'); }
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
      setStatus('正在检查提供方发现文档与签名密钥…', true);
      try {
        const r = await adminApi('/api/admin/oidc/test', { method: 'POST' });
        if (r && r.ok) {
          setStatus(`连通正常：${r.issuer} · 发现端点齐全 · ${r.keys} 把签名密钥 · 认证方式 ${r.tokenAuthMethod || 'client_secret_post'}`, true);
        } else {
          setStatus('连接失败：' + ((r && r.error) || '未知错误'), false);
        }
      } catch (err) {
        setStatus('连接失败：' + err.message, false);
      }
      setBusy(testBtn, false);
    };
  }
  form.onsubmit = async (ev) => {
    ev.preventDefault();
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
    const btn = form.querySelector('button[type=submit]');
    setBusy(btn, true);
    try {
      await adminApi('/api/admin/oidc', { method: 'PUT', body: JSON.stringify(body) });
      toast('SSO 配置已保存');
      viewSettings();
    } catch (err) {
      toast('保存失败：' + err.message, 'err');
      setBusy(btn, false);
    }
  };
}
