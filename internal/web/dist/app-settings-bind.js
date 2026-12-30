import { tr } from './app-i18n.js';
/* Rollcall 管理台模块：设置页事件绑定（bindSettingsEvents）
 * 零构建链（go:embed 直接分发）。原生 ES 模块：index.html 仅加载入口 /app.js，其余模块通过显式 import 声明依赖。
 */

import { $, $$, esc, setBusy, state } from './app-core.js';
import { adminApi, formData, setServerTheme, showAccountDialog, showPasswordDialog, showRawToken, showTOTPDisableDialog, showTOTPSetupDialog, toast } from './app-admin.js';
import { openServiceDialog, testServiceNow } from './app-views-services.js';
import { modalConfirm, openDialog, openNotifyJobsDialog, openUpgradeBatchDialog, showNodeEdit, splitTags } from './app-statuspage.js';
import { THEME_DEFAULT_ACCENT, THEME_DEFAULT_ACCENT_DARK, applyThemeVars, doLogout, showPasskeyRegisterDialog, showPasskeyRevokeDialog } from './app.js';

import { viewSettings } from './app-settings-view.js';
import { openRemoteRestoreDialog, showAgentConfig, showImportResult } from './app-settings-agent.js';
import { bindHeartbeatUI, bindVantageUI, loadUpdateHint } from './app-settings-panels.js';
import { bindWebhookUI } from './app-webhooks.js';

export function bindSettingsEvents({ nodes, services, cfg, defs, tokens, upgrades, repSec, t, m, quietStart, quietEnd }) {
  // 心跳 / 多视角探测 / 版本更新提示（各自从接口加载并填充占位容器）。
  bindHeartbeatUI();
  bindVantageUI();
  bindWebhookUI();
  loadUpdateHint();
  // 事件绑定：账号资料 / 改密 / TOTP / Passkey 仅主账号视图渲染（团队成员看不到这些按钮），
  // 绑定前判空，避免非主账号打开设置页时因元素缺失抛错。
  const logoutBtn = $('#logoutBtn');
  if (logoutBtn) logoutBtn.onclick = doLogout;
  const editAccountBtn = $('#editAccountBtn');
  if (editAccountBtn) editAccountBtn.onclick = showAccountDialog;
  const changePasswordBtn = $('#changePasswordBtn');
  if (changePasswordBtn) changePasswordBtn.onclick = showPasswordDialog;

  // 升级批次明细行的「接入命令」：与节点页同一弹窗（含该节点自己的令牌）。
  $$('[data-node-agent]', $('#view')).forEach((b) => {
    b.onclick = async (e) => {
      e.stopPropagation();
      try {
        const n = await adminApi('/api/admin/nodes/' + encodeURIComponent(b.dataset.nodeAgent));
        showAgentConfig(n);
      } catch (err) { toast(tr("读取接入信息失败：") + err.message, 'err'); }
    };
  });

  /* ---- 两步验证（仅主账号） ---- */
  const totpBtn = $('#totpBtn');
  if (totpBtn) {
    totpBtn.onclick = () => {
      if (String((state.user || {}).totpEnabled) === 'true') showTOTPDisableDialog();
      else showTOTPSetupDialog();
    };
  }

  /* ---- Passkey 管理（仅主账号；注册需浏览器 WebAuthn API + 当前密码确认） ---- */
  const passkeyAddBtn = $('#passkeyAddBtn');
  if (passkeyAddBtn) passkeyAddBtn.onclick = () => showPasskeyRegisterDialog();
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
        const ok = await modalConfirm(tr("这些节点会立刻失联"),
          `${tr("以下 ")}${pending.length}${tr(" 台节点还没有签名上报，开启后会立刻被 401 拒绝、在面板上显示离线：")}${pending.join('、')}${tr("。建议先把它们升到 v1.16.0 再开启。")}`,
          { danger: true, okText: tr("仍然开启") });
        if (!ok) return;
      }
      setBusy(repSigBtn, true);
      try {
        await adminApi('/api/admin/report-security', {
          method: 'PUT', body: JSON.stringify({ requireSignature: on }),
        });
        toast(on ? tr("已要求签名上报") : tr("已取消强制签名"));
        viewSettings();
      } catch (e) {
        toast(tr("保存失败：") + e.message, 'err');
      } finally {
        setBusy(repSigBtn, false);
      }
    };
  }

  /* ---- API 令牌 ---- */
  $('#createTokenBtn').onclick = async () => {
    const name = $('#tokenName').value.trim();
    if (!name) { toast(tr("请填写令牌名称"), 'err'); return; }
    const btn = $('#createTokenBtn');
    setBusy(btn, true);
    try {
      // 来源白名单支持逗号（含全角）或换行分隔；空项不提交，整体留空=不限来源。
      const ipAllowlist = $('#tokenIPAllowlist').value.split(/[,，\r\n]+/).map((s) => s.trim()).filter(Boolean);
      const r = await adminApi('/api/admin/tokens', {
        method: 'POST',
        body: JSON.stringify({
          name,
          scopes: [$('#tokenScope').value],
          paths: $('#tokenPaths').value.split(',').map((s) => s.trim()).filter(Boolean),
          ipAllowlist,
          expiresMinutes: Number($('#tokenTTL').value) || 0,
        }),
      });
      showRawToken(r.token, r.meta);
      viewSettings();
    } catch (e) {
      toast(tr("创建失败：") + e.message, 'err');
    } finally {
      setBusy(btn, false);
    }
  };
  $$('[data-del-token]').forEach((b) => {
    b.onclick = async () => {
      if (!(await modalConfirm(tr("删除 API 令牌"), tr("删除该 API 令牌？使用它的自动化会立即失去访问权限。"),
        { danger: true, okText: tr("删除") }))) return;
      try {
        await adminApi('/api/admin/tokens/' + encodeURIComponent(b.dataset.delToken), { method: 'DELETE' });
        toast(tr("令牌已删除"));
        viewSettings();
      } catch (e) { toast(tr("删除失败：") + e.message, 'err'); }
    };
  });

  /* ---- 加密备份 ---- */
  $('#backupBtn').onclick = async () => {
    const pwd = $('#view [name="backupPwd"]').value;
    if (pwd.length < 8) { toast(tr("备份密码至少 8 个字符"), 'err'); return; }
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
      toast(tr("备份已生成（校验 ") + r.checksum + '）');
    } catch (e) {
      toast(tr("导出失败：") + e.message, 'err');
    } finally {
      setBusy(btn, false);
    }
  };
  $('#restoreBtn').onclick = async () => {
    const pwd = $('#view [name="restorePwd"]').value;
    const file = $('#restoreFile').files[0];
    const confirmBox = $('#view [name="restoreConfirm"]');
    if (!file) { toast(tr("请选择备份文件"), 'err'); return; }
    if (!pwd) { toast(tr("请输入备份密码"), 'err'); return; }
    if (!confirmBox.checked) { toast(tr("请先勾选确认覆盖配置"), 'err'); return; }
    if (!(await modalConfirm(tr("恢复配置备份"),
      tr("导入会覆盖备份中的节点、探测、规则与设置（本机独有的设置项保留），且无法撤销。继续？"),
      { danger: true, okText: tr("继续导入") }))) return;
    const btn = $('#restoreBtn');
    setBusy(btn, true);
    try {
      const data = (await file.text()).trim();
      const r = await adminApi('/api/admin/restore', {
        method: 'POST',
        body: JSON.stringify({ password: pwd, data, confirm: true }),
      });
      toast(tr("导入完成：") + r.nodes + tr(" 节点 / ") + r.services + tr(" 服务 / ") + r.rules + tr(" 规则"));
      viewSettings();
    } catch (e) {
      toast(tr("导入失败：") + e.message, 'err');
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
        toast(tr("自动备份完成：") + (res.file || tr("已写入")) + (res.checksum ? '（' + res.checksum + '）' : ''));
        viewSettings();
      } catch (e) {
        toast(tr("自动备份失败：") + e.message, 'err');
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
        toast(tr("异地备份配置已保存"));
        viewSettings();
      } catch (err) {
        toast(tr("保存失败：") + err.message, 'err');
        if (btn) setBusy(btn, false);
      }
    };
    const rbTestBtn = $('#rbTestBtn');
    if (rbTestBtn) rbTestBtn.onclick = async () => {
      const cfg = readCfg();
      if (!cfg.kind) { toast(tr("请先选择异地备份类型（WebDAV 或 S3 兼容）"), 'err'); return; }
      setBusy(rbTestBtn, true);
      try {
        await adminApi('/api/admin/backup/remote/test', { method: 'POST', body: JSON.stringify(cfg) });
        toast(tr("连接测试通过：远端可写"));
      } catch (err) {
        toast(tr("连接测试失败：") + err.message, 'err');
      }
      setBusy(rbTestBtn, false);
    };
    const rbClearBtn = $('#rbClearBtn');
    if (rbClearBtn) rbClearBtn.onclick = async () => {
      if (!(await modalConfirm(tr("关闭异地备份"), tr("确认清空异地备份配置并停止上传？远端已有文件不会被删除。"), { danger: true, okText: tr("清空并关闭") }))) return;
      try {
        await adminApi('/api/admin/backup/remote', { method: 'PUT', body: JSON.stringify({ enabled: false, kind: '', keep: 14 }) });
        toast(tr("异地备份已关闭"));
        viewSettings();
      } catch (err) { toast(tr("关闭失败：") + err.message, 'err'); }
    };
    const rbRunBtn = $('#rbRunBtn');
    if (rbRunBtn) rbRunBtn.onclick = async () => {
      setBusy(rbRunBtn, true);
      try {
        await adminApi('/api/admin/backup/remote/run', { method: 'POST' });
        toast(tr("已上传最近一份自动备份到远端"));
        viewSettings();
      } catch (err) {
        toast(tr("上传失败：") + err.message, 'err');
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
    toast(tr("已在本机预览，保存后对所有访客生效"));
  };
  $('#themeReset').onclick = () => {
    themeForm.querySelector('[name=mode]').value = 'auto';
    themeForm.querySelector('[name=accent]').value = THEME_DEFAULT_ACCENT;
    themeForm.querySelector('[name=accentDark]').value = THEME_DEFAULT_ACCENT_DARK;
    themeForm.querySelector('[name=radius]').value = '10';
    themeForm.querySelector('[name=themeCompact]').checked = false;
    previewTheme();
    toast(tr("已恢复默认预览，保存后生效"));
  };
  themeForm.onsubmit = async (e) => {
    e.preventDefault();
    try {
      const body = readThemeForm();
      const r = await adminApi('/api/admin/theme', { method: 'PUT', body: JSON.stringify(body) });
      setServerTheme(r.theme || body);
      applyThemeVars(document.documentElement.dataset.theme || 'light');
      toast(tr("外观配置已保存"));
    } catch (err) { toast(tr("保存失败：") + err.message, 'err'); }
  };

  const themePackForm = $('#themePackForm');
  $('#themePackRefresh').onclick = () => viewSettings();
  themePackForm.onsubmit = async (e) => {
    e.preventDefault();
    const name = themePackForm.querySelector('[name=statusTheme]').value;
    try {
      await adminApi('/api/admin/theme-packs', { method: 'PUT', body: JSON.stringify({ name }) });
      toast(name ? tr("已应用主题包") : tr("已恢复内置主题"));
      viewSettings();
    } catch (err) { toast(tr("应用失败：") + err.message, 'err'); }
  };

  /* ---- 官方主题画廊：在线预览 / 安装 / 安装并应用 / 应用 / 重新安装 ----
   * 安装走 POST /api/admin/theme-packs {install, apply?, force?}；预览页为同源
   * iframe（GET ?preview=<name>&mode=light|dark），只加载经服务端校验的 CSS。 */
  const openThemePreview = (name, title) => {
    const safeName = String(name || '');
    const src = (mode) => '/api/admin/theme-packs?preview=' + encodeURIComponent(safeName) + '&mode=' + mode;
    const frame = (mode, label) => `<div data-s="min-width:0">
      <div class="field-label" data-s="margin-bottom:4px">${label}</div>
      <iframe title="${esc((title || safeName) + ' · ' + label)}" sandbox src="${esc(src(mode))}" data-s="display:block;width:100%;height:460px;border:1px solid var(--line);border-radius:10px;background:var(--panel-2)"></iframe>
    </div>`;
    const d = openDialog(`${tr("主题预览")} · ${title || safeName}`, `
      <p class="modal-sub">${tr("在线预览仅加载主题样式（不执行主题脚本），展示简化的公开状态页组件；实际效果以公开状态页为准。")}</p>
      <div data-s="display:grid;grid-template-columns:repeat(auto-fit,minmax(260px,1fr));gap:12px">
        ${frame('light', tr("浅色"))}
        ${frame('dark', tr("深色"))}
      </div>
      <p class="field-hint" data-s="margin:10px 0 0">${tr("主题脚本与公开页同源运行，安装主题等同授予管理员权限，只使用可信来源。")}</p>
      <div class="form-actions">
        <button class="btn primary" type="button" data-close>${tr("关闭")}</button>
      </div>`);
    // 双栏预览需要更宽的弹窗（默认 620px 放得下但偏挤）；仅本次弹窗内联加宽。
    const modal = d.querySelector('.modal');
    if (modal) {
      modal.style.maxWidth = '980px';
      modal.style.width = 'min(980px, calc(100vw - 32px))';
    }
  };

  const themeGallery = $('#themeGallery');
  if (themeGallery) {
    const installTheme = async (btn, name, apply, force) => {
      setBusy(btn, true);
      try {
        const body = force ? { install: name, force: true, apply: !!apply } : { install: name, apply: !!apply };
        const r = await adminApi('/api/admin/theme-packs', { method: 'POST', body: JSON.stringify(body) });
        const title = (r && r.pack && r.pack.title) || name;
        toast(apply ? tr("已安装并应用主题：") + title : tr("已安装主题：") + title);
        viewSettings();
      } catch (err) {
        setBusy(btn, false);
        if (err && err.status === 409 && !force) {
          const ok = await modalConfirm(tr("覆盖安装主题"),
            tr("目标位置已存在同名主题目录（可能是之前安装的版本或手工放置的文件）。覆盖会先完整替换该目录，再校验内置文件；是否继续？"),
            { danger: true, okText: tr("覆盖安装") });
          if (ok) { await installTheme(btn, name, apply, true); return; }
          return;
        }
        toast(tr("安装失败：") + ((err && err.message) || ''), 'err');
      }
    };
    $$('[data-theme-preview]', themeGallery).forEach((b) => {
      b.onclick = () => openThemePreview(b.dataset.themePreview, b.dataset.themeTitle || '');
    });
    $$('[data-theme-install]', themeGallery).forEach((b) => {
      b.onclick = () => installTheme(b, b.dataset.themeInstall, b.dataset.themeInstallApply === '1', false);
    });
    $$('[data-theme-apply]', themeGallery).forEach((b) => {
      b.onclick = async () => {
        const name = b.dataset.themeApply;
        setBusy(b, true);
        try {
          await adminApi('/api/admin/theme-packs', { method: 'PUT', body: JSON.stringify({ name }) });
          toast(tr("已应用主题包"));
          viewSettings();
        } catch (err) {
          setBusy(b, false);
          toast(tr("应用失败：") + err.message, 'err');
        }
      };
    });
    $$('[data-theme-reinstall]', themeGallery).forEach((b) => {
      b.onclick = async () => {
        const name = b.dataset.themeReinstall;
        const title = b.dataset.themeTitle || name;
        const ok = await modalConfirm(tr("重新安装主题"),
          `${tr("将用内置官方文件覆盖已安装的主题「")}${title}${tr("」并重新校验；你在该主题目录里手工修改过的内容会被替换。是否继续？")}`,
          { danger: true, okText: tr("重新安装") });
        if (!ok) return;
        await installTheme(b, name, false, true);
      };
    });
  }

  const qJobsAllBtn = $('#qJobsAllBtn');
  if (qJobsAllBtn) qJobsAllBtn.onclick = () => openNotifyJobsDialog();
  $$('[data-retry-job]').forEach((b) => {
    b.onclick = async () => {
      setBusy(b, true);
      try {
        await adminApi('/api/admin/notify/jobs/' + encodeURIComponent(b.dataset.retryJob) + '/retry', { method: 'POST' });
        toast(tr("已重新入队"));
        viewSettings();
      } catch (e) {
        toast(tr("重试失败：") + e.message, 'err');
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
        if (!nid) { toast(tr("没有可导出的节点"), 'err'); return; }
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
        toast(tr("已开始下载"));
      } catch (e) {
        toast(tr("导出失败：") + e.message, 'err');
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
      } catch (e) { toast(tr("读取接入信息失败：") + e.message, 'err'); }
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
      if (!(await modalConfirm(tr("删除节点"), tr("确认删除该节点？其监控数据也会一并移除。"),
        { danger: true, okText: tr("删除") }))) return;
      try {
        await adminApi('/api/admin/nodes/' + b.dataset.delNode, { method: 'DELETE' });
        toast(tr("节点已删除")); viewSettings();
      } catch (e) { toast(tr("删除失败：") + e.message, 'err'); }
    };
  });

  $$('[data-del-svc]').forEach((b) => {
    b.onclick = async () => {
      if (!(await modalConfirm(tr("删除探测目标"), tr("确认删除该探测目标？"), { danger: true, okText: tr("删除") }))) return;
      try {
        await adminApi('/api/admin/services/' + b.dataset.delSvc, { method: 'DELETE' });
        toast(tr("探测目标已删除")); viewSettings();
      } catch (e) { toast(tr("删除失败：") + e.message, 'err'); }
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
      toast(state.panelLink ? tr("已保存：") + state.panelLink : tr("已清空，改用当前访问地址"));
    } catch (err) {
      // 后端会把「不支持子路径」「缺少 scheme」等原因原样返回，直接显示比笼统报错有用
      toast(tr("保存失败：") + err.message, 'err');
    } finally {
      setBusy(btn, false);
    }
  };

  $('#nodeImportForm').onsubmit = async (e) => {
    e.preventDefault();
    const raw = (e.target.querySelector('textarea[name=list]').value || '');
    const rows = raw.split(/\r?\n/).map((x) => x.trim()).filter((x) => x && !x.startsWith('#'));
    if (!rows.length) { toast(tr("没有可导入的行"), 'err'); return; }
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
      toast(tr("导入失败：") + err.message, 'err');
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
      toast(tr("节点已创建"));
      showAgentConfig(r);
      viewSettings();
    } catch (err) { toast(tr("创建失败：") + err.message, 'err'); }
  };

  const upAdd = $('#upBatchAdd');
  if (upAdd) upAdd.onclick = () => openUpgradeBatchDialog(nodes);
  $$('[data-upgrade-del]').forEach((b) => {
    b.onclick = async () => {
      if (!(await modalConfirm(tr("删除升级清单"), tr("删除这条升级清单记录？不会影响节点本身。"),
        { danger: true, okText: tr("删除") }))) return;
      try {
        await adminApi('/api/admin/agent-upgrades/' + encodeURIComponent(b.dataset.upgradeDel), { method: 'DELETE' });
        toast(tr("升级清单已删除"));
        viewSettings();
      } catch (e) { toast(tr("删除失败：") + e.message, 'err'); }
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
        toast(svc.enabled === false ? tr("探测已启用") : tr("探测已停用"));
        viewSettings();
      } catch (e) {
        toast(tr("操作失败：") + e.message, 'err');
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
        <input class="ch-name" value="${esc(ch.name || d.label)}${tr("\" placeholder=\"通道名称\">\n        <label class=\"check inline\"><input type=\"checkbox\" class=\"ch-en\"")}${ch.enabled ? ' checked' : ''}${tr("><span>启用</span></label>\n        <button class=\"btn tiny\" data-act=\"test\" type=\"button\">测试</button>\n        <button class=\"btn tiny danger\" data-act=\"del\" type=\"button\">删除</button>\n      </div>\n      <div class=\"form-grid ch-fields\">\n        ")}${d.fields.map((f) => `<label class="field">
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
      box.innerHTML = `${tr("<div class=\"panel panel-pad\" data-s=\"text-align:center;color:var(--fg-3);font-size:12.5px;margin-bottom:12px\">\n        还没有通知通道。从下方选择类型后添加，支持企业微信 / 钉钉 / 飞书 / Telegram / Bark / Server酱 / PushPlus / Gotify / 邮件 / Webhook。\n      </div>")}`;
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
        setBusy(btn, true); btn.textContent = tr("发送中…");
        try {
          collectChannels();
          await apiSaveSettings(true); // 先保存再测，确保后端用的是最新配置
          const r = await adminApi('/api/admin/test-notify', {
            method: 'POST', body: JSON.stringify({ channelId: id }),
          });
          const res = r.results || [];
          const ok = res.filter((x) => x.ok);
          const bad = res.filter((x) => !x.ok);
          if (ok.length) toast(tr("测试通知已送达：") + ok.map((x) => x.channel).join(', '));
          if (bad.length) toast(bad.map((x) => x.channel + ' — ' + x.error).join('；'), 'err');
        } catch (e) {
          toast(tr("测试失败：") + e.message, 'err');
        } finally {
          setBusy(btn, false); btn.textContent = tr("测试");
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
      lang: v('nLang') === 'en' ? 'en' : 'zh',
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
      toast(tr("通知配置已保存") + (r.channels && r.channels.length ? tr("（已启用：") + r.channels.join(' / ') + '）' : ''));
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
    toast(tr("已添加「") + d.label + tr("」，填写参数后保存"));
  };

  $('#saveNotify').onclick = async () => {
    try { await apiSaveSettings(false); } catch (e) { toast(tr("保存失败：") + e.message, 'err'); }
  };

  $('#testAll').onclick = async () => {
    const btn = $('#testAll');
    setBusy(btn, true); btn.textContent = tr("发送中…");
    try {
      await apiSaveSettings(true);
      const r = await adminApi('/api/admin/test-notify', { method: 'POST', body: '{}' });
      const res = r.results || [];
      const ok = res.filter((x) => x.ok);
      const bad = res.filter((x) => !x.ok);
      if (ok.length) toast(tr("已送达 ") + ok.length + tr(" 个通道：") + ok.map((x) => x.channel).join(', '));
      if (bad.length) toast(bad.map((x) => x.channel + ' — ' + x.error).join('；'), 'err');
    } catch (e) {
      toast(tr("测试失败：") + e.message, 'err');
    } finally {
      setBusy(btn, false); btn.textContent = tr("测试全部");
    }
  };
}
