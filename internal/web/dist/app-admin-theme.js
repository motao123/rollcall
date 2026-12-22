import { tr } from './app-i18n.js';
/* Rollcall 管理台模块：管理台主题预设与自定义色板（v1.73.0）
 * 在「设置 → 外观主题」页的首个面板后插入「管理台主题」面板：
 *   - 预设：default / midnight / paper / contrast / custom（静态样式表 admin-themes.css）
 *   - 自定义：只允许 9 个白名单 --rc-* 颜色变量（#RRGGBB），通过 CSSOM 写入，不拼接 CSS 文本
 * GET /api/admin/admin-theme 任意登录角色可读；PUT 需要管理级权限（服务端二次校验）。
 */
import { esc, isAdminRole, setBusy } from './app-core.js';
import { adminApi, toast } from './app-admin.js';
import { applyAdminTheme } from './app.js';

const TOKEN_LABELS = {
  '--rc-bg': tr("页面背景"),
  '--rc-panel': tr("面板背景"),
  '--rc-panel-2': tr("次级面板"),
  '--rc-line': tr("分割线"),
  '--rc-fg': tr("主文字"),
  '--rc-fg-2': tr("次文字"),
  '--rc-fg-3': tr("弱文字"),
  '--rc-accent': tr("强调色"),
  '--rc-accent-2': tr("强调色（悬停）"),
};

// mountAdminThemePanel 读取主题配置并挂载编辑面板（渲染完成异步填充，不阻塞设置页）。
export async function mountAdminThemePanel() {
  const tab = document.querySelector('#tp-appearance');
  if (!tab || document.querySelector('#adminThemePanel')) return;
  const first = tab.querySelector('.panel');
  if (!first || !first.parentNode) return;
  const panel = document.createElement('div');
  panel.className = 'panel panel-pad';
  panel.id = 'adminThemePanel';
  panel.setAttribute('data-s', 'margin-top:10px');
  panel.innerHTML = tr("<div class=\"field-hint\">正在读取管理台主题配置…</div>");
  first.parentNode.insertBefore(panel, first.nextSibling);
  let cfg;
  try {
    cfg = await adminApi('/api/admin/admin-theme');
  } catch (err) {
    panel.innerHTML = `${tr("<div class=\"field-hint\">读取管理台主题失败：")}${esc(err.message)}</div>`;
    return;
  }
  const presets = Array.isArray(cfg.presets) ? cfg.presets : [];
  const tokens = Array.isArray(cfg.tokens) ? cfg.tokens : [];
  const custom = cfg.custom || {};
  const canEdit = isAdminRole();
  panel.innerHTML = `${tr("\n    <form id=\"adminThemeForm\" class=\"form-grid\">\n      <label class=\"field\">\n        <span class=\"field-label\">管理台主题预设</span>\n        <select name=\"adminThemePreset\" ")}${canEdit ? '' : 'disabled'}>
          ${presets.map((p) => `<option value="${esc(p.id)}"${cfg.preset === p.id ? ' selected' : ''}>${esc(p.label || p.id)}</option>`).join('')}${tr("\n        </select>\n        <span class=\"field-hint\">内置预设只含静态色值（admin-themes.css），不注入自定义 CSS/JS；选择「自定义」时使用下方白名单颜色变量。</span>\n      </label>\n      <div class=\"field\" id=\"adminThemeCustom\" ")}${cfg.preset === 'custom' ? '' : 'hidden'}${tr(">\n        <span class=\"field-label\">自定义色板（#RRGGBB，留空继承当前预设/深浅色）</span>\n        <div class=\"form-grid\">\n          ")}${tokens.map((t) => `<label class="field">
            <span class="field-label">${esc(TOKEN_LABELS[t] || t)} <code>${esc(t)}</code></span>
            <input type="text" name="at_${esc(t.replace(/^--/, ''))}" data-token="${esc(t)}" value="${esc(custom[t] || '')}" maxlength="7" placeholder="#2f5d8a" autocomplete="off" spellcheck="false" ${canEdit ? '' : 'disabled'}>
          </label>`).join('')}
        </div>
      </div>
      <div class="form-actions">
        ${canEdit ? tr("<button class=\"btn primary\" type=\"submit\">保存管理台主题</button>") : tr("<span class=\"field-hint\">当前角色只读，仅管理员或主账号可修改管理台主题。</span>")}${tr("\n      </div>\n    </form>\n    <p class=\"field-hint section-hint\">管理台主题对整个面板生效（含登录页），与「公开状态页主题包」相互独立；深浅色切换由右上角主题按钮控制，预设同时提供浅色与深色两套色值。</p>")}`;

  const form = panel.querySelector('#adminThemeForm');
  const presetSel = form.querySelector('[name=adminThemePreset]');
  const customBox = form.querySelector('#adminThemeCustom');
  const collect = () => {
    const out = {};
    form.querySelectorAll('[data-token]').forEach((inp) => {
      const v = String(inp.value || '').trim();
      if (v) out[inp.dataset.token] = v;
    });
    return out;
  };
  const paintPreview = () => {
    customBox.hidden = presetSel.value !== 'custom';
    applyAdminTheme({ preset: presetSel.value, custom: collect() });
  };
  if (canEdit) {
    presetSel.onchange = paintPreview;
    form.querySelectorAll('[data-token]').forEach((inp) => { inp.oninput = paintPreview; });
  }
  form.onsubmit = async (ev) => {
    ev.preventDefault();
    const btn = form.querySelector('button[type=submit]');
    setBusy(btn, true);
    try {
      const r = await adminApi('/api/admin/admin-theme', {
        method: 'PUT',
        body: JSON.stringify({ preset: presetSel.value, custom: collect() }),
      });
      const saved = (r && r.config) || { preset: presetSel.value, custom: collect() };
      applyAdminTheme(saved);
      toast(tr("管理台主题已保存"));
      mountAdminThemePanel();
    } catch (err) {
      toast(tr("保存失败：") + err.message, 'err');
    }
    setBusy(btn, false);
  };
}
