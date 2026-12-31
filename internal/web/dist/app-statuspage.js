import { tr } from './app-i18n.js';
/* Rollcall 管理台模块：状态页管理、维护/故障/升级批次与节点编辑弹窗
 * 零构建链（go:embed 直接分发）。原生 ES 模块：index.html 仅加载入口 /app.js，其余模块通过显式 import 声明依赖。
 */

import { $, $$, TRAFFIC_MODES, api, clock, emptyStateHTML, esc, sectionActions, setBusy, state, withBusy } from './app-core.js';
import { adminApi, checkbox, field, formData, selectField, toast } from './app-admin.js';
import { viewSettings } from './app-settings-view.js';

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
export function openNotifyJobsDialog() {
  const pageSize = 10;
  // 与设置页 qBadge 保持一致的文案与配色；两处若不一致，同一状态在
  // 两个界面会显示成不同颜色的标签。
  const badge = {
    pending: ['warn', tr("待投递")], failed: ['crit', tr("失败")],
    suppressed: ['mute', tr("已拦截")], sent: ['ok', tr("已送达")],
  };
  let page = 1;
  let status = '';

  const dlg = openDialog(tr("通知投递记录"), `${tr("\n    <p class=\"modal-sub\">队列最多保留 2000 条；设置页只显示最近 100 条，这里可翻完全部并按状态筛选。</p>\n    <div class=\"field\">\n      <span class=\"field-label\">投递状态</span>\n      <select id=\"qJobStatus\">\n        <option value=\"\">全部</option>\n        <option value=\"pending\">待投递</option>\n        <option value=\"failed\">失败</option>\n        <option value=\"suppressed\">已拦截</option>\n        <option value=\"sent\">已送达</option>\n      </select>\n    </div>\n    <div id=\"qJobBox\"><div class=\"empty\">加载中…</div></div>\n    <div class=\"form-actions\"><button class=\"btn\" type=\"button\" data-close>关闭</button></div>\n  ")}`);
  const box = dlg.querySelector('#qJobBox');
  const sel = dlg.querySelector('#qJobStatus');

  const rowHTML = (j) => {
    const [cls, label] = badge[j.status] || ['mute', j.status];
    const canRetry = j.status === 'failed' || j.status === 'suppressed';
    return `<tr>
      <td><span class="badge ${cls}">${label}</span></td>
      <td class="strong" data-s="max-width:200px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap" title="${esc(j.title)}">${esc(j.title)}</td>
      <td data-s="font-size:11.5px">${esc(j.ruleName || j.ruleId || '—')}<div class="field-hint">${esc(j.nodeName || j.nodeId || '—')}${j.resolved ? tr(" · 恢复通知") : ''}</div></td>
      <td class="num mono">${j.attempts || 0}</td>
      <td class="mono" data-s="font-size:11.5px">${clock(j.createdAt)}</td>
      <td data-s="max-width:200px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap" title="${esc(j.lastError || '')}">${esc(j.lastError || '—')}</td>
      <td class="num">${canRetry ? `<button class="btn tiny" data-qjob-retry="${esc(j.id)}${tr("\">重试</button>")}` : '<span class="state-text">—</span>'}</td>
    </tr>`;
  };

  const render = async () => {
    let d;
    try {
      const qs = new URLSearchParams({ limit: String(pageSize), offset: String((page - 1) * pageSize) });
      if (status) qs.set('status', status);
      d = await adminApi('/api/v1/admin/notify/jobs?' + qs.toString());
    } catch (e) {
      box.innerHTML = `${tr("<div class=\"empty\">加载失败：")}${esc(e.message)}</div>`;
      return;
    }
    const jobs = d.items || [];
    const total = d.total || 0;
    const pages = Math.max(1, Math.ceil(total / pageSize));
    // 换筛选条件后总量可能变小：页码越界时夹回末页重取，避免停在空页。
    if (page > pages) { page = pages; return render(); }
    box.innerHTML = `${tr("\n      <div class=\"table-wrap\"><table class=\"queue-table\">\n        <thead><tr><th>状态</th><th>通知</th><th>规则 / 节点</th><th class=\"num\" title=\"已投递尝试次数\">尝试</th><th>创建时间</th><th>最近错误</th><th class=\"num\">操作</th></tr></thead>\n        <tbody>")}${jobs.map(rowHTML).join('') || `${tr("<tr><td colspan=\"7\"><div class=\"empty\">该状态下没有记录</div></td></tr>")}`}</tbody>
      </table></div>
      <div class="table-pager" data-s="padding:10px 0 0">
        <button class="btn tiny" data-qp="-1" ${page <= 1 ? 'disabled' : ''}${tr(">上一页</button>\n        <span class=\"pager-info\">第 <b class=\"mono\">")}${page}</b> / ${pages}${tr(" 页 · 共 ")}${total}${tr(" 条</span>\n        <button class=\"btn tiny\" data-qp=\"1\" ")}${page >= pages ? 'disabled' : ''}${tr(">下一页</button>\n      </div>")}`;
    box.querySelectorAll('[data-qp]').forEach((b) => {
      b.onclick = () => { page = Math.max(1, page + Number(b.dataset.qp)); render(); };
    });
    box.querySelectorAll('[data-qjob-retry]').forEach((b) => {
      b.onclick = async () => {
        setBusy(b, true);
        try {
          await adminApi('/api/admin/notify/jobs/' + encodeURIComponent(b.dataset.qjobRetry) + '/retry', { method: 'POST' });
          toast(tr("已重新入队"));
          render();
        } catch (e) {
          toast(tr("重试失败：") + e.message, 'err');
          setBusy(b, false);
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
export const dialogStack = [];
let dialogSeq = 0;

export function enhanceDialog(mask) {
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
  document.body.classList.add('modal-open');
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
    // 最后一个弹窗关闭后才解锁背景滚动
    if (!dialogStack.length) document.body.classList.remove('modal-open');
    origRemove();
    if (prevFocus && prevFocus !== document.body && document.contains(prevFocus)) {
      try { prevFocus.focus(); } catch (_) {}
    }
  };
}

export function closeTopDialog() {
  const mask = dialogStack[dialogStack.length - 1];
  if (!mask) return false;
  if (mask.tagName === 'DIALOG' && typeof mask.close === 'function') { mask.close(); return true; }
  // 复用各弹窗「点遮罩关闭」路径，保证 onClose / Promise 正常收尾
  if (typeof mask.onclick === 'function') { mask.click(); return true; }
  return false;
}

export function trapDialogFocus(e) {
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

export function openDialog(title, bodyHTML, onClose, opts = {}) {
  const mask = document.createElement('div');
  mask.className = 'modal-mask';
  mask.innerHTML = `<div class="modal${opts.wide ? ' modal-wide' : ''}"><div class="modal-title">${esc(title)}</div>${bodyHTML}</div>`;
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
export function modalConfirm(title, text, opts = {}) {
  return new Promise((resolve) => {
    let answered = false;
    const d = openDialog(title, `
      <p class="modal-text">${esc(text)}${tr("</p>\n      <div class=\"form-actions\">\n        <button class=\"btn\" type=\"button\" data-cancel>取消</button>\n        <button class=\"btn ")}${opts.danger ? 'danger' : 'primary'}" type="button" data-ok>${esc(opts.okText || tr("确认"))}</button>
      </div>`, () => { if (!answered) resolve(false); });
    d.querySelector('[data-ok]').onclick = () => { answered = true; d.close(); resolve(true); };
    d.querySelector('[data-cancel]').onclick = () => { answered = true; d.close(); resolve(false); };
    d.querySelector('[data-ok]').focus();
  });
}

// modalPrompt 对应原生 prompt；返回 null 表示取消，空字符串仅在 allowEmpty 时出现。
export function modalPrompt(title, label, opts = {}) {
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
        ${opts.hint ? `<div class="hint">${esc(opts.hint)}</div>` : ''}${tr("\n      </div>\n      <div class=\"form-actions\">\n        <button class=\"btn\" type=\"button\" data-cancel>取消</button>\n        <button class=\"btn primary\" type=\"button\" data-ok>")}${esc(opts.okText || tr("确定"))}</button>
      </div>`, () => { if (!answered) resolve(null); });
    const input = d.querySelector('#modalPromptInput');
    const submit = () => {
      const v = input.value.trim();
      if (!v && !opts.allowEmpty) { toast(tr("请输入内容"), 'err'); input.focus(); return; }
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
  ['metrics', tr("CPU / 内存 / 磁盘使用率")],
  ['load', tr("负载（1/5/15 分钟）")],
  ['uptime', tr("连续运行时间")],
  ['traffic', tr("实时网速与累计流量")],
  ['procs', tr("进程数")],
  ['tcpConn', tr("TCP 连接数")],
  ['swap', tr("Swap 用量")],
  ['region', tr("地区")],
  ['provider', tr("服务商")],
  ['tags', tr("节点标签（资产台账中的自由标签）")],
  ['billing', tr("续费价格与币种（资产类，慎开）")],
  ['expire', tr("到期日（资产类，慎开）")],
  ['quota', tr("流量配额与周期用量")],
  ['country', tr("国家/地区（用于「地区分布」区块）")],
  ['hostname', tr("真实主机名（可用于指纹识别，慎开）")],
  ['os', tr("操作系统")],
  ['kernel', tr("内核版本")],
  ['arch', tr("CPU 架构")],
  ['cpuModel', tr("CPU 型号")],
  ['cores', tr("核心数")],
  ['virt', tr("虚拟化类型")],
];
const STATUS_BLOCK_ITEMS = [
  ['summary', tr("顶部总览卡片")],
  ['services', tr("服务探测区")],
  ['incidents', tr("事件时间线")],
  ['history', tr("N 天可用率日柱")],
  ['map', tr("地区分布（需开启「国家/地区」）")],
  ['activity', tr("最近活动流")],
  ['nodeDetail', tr("允许访客点进节点详情")],
];

const INC_UPDATE_LABELS = {
  investigating: tr("调查中"),
  identified: tr("已定位"),
  monitoring: tr("观察中"),
  resolved: tr("已恢复"),
};

// collectStatusPageForm 从表单读取一份状态页配置（主页面表单与附加页弹窗共用同一套字段）：
// 可见字段、区块开关、逐台隐藏（勾选=公开 → 取反成 hiddenNodes）、公开备注、公告、域名、令牌。
function collectStatusPageForm(f) {
  const q = (name) => f.querySelector(`[name="${name}"]`);
  const vis = {};
  STATUS_VIS_ITEMS.forEach(([k]) => { vis[k] = q('vis_' + k).checked; });
  const blocks = {};
  STATUS_BLOCK_ITEMS.forEach(([k]) => { blocks[k] = q('blk_' + k).checked; });
  const hiddenNodes = [];
  f.querySelectorAll('[data-hide-node]').forEach((el) => {
    if (!el.checked) hiddenNodes.push(el.dataset.hideNode);
  });
  const publicNotes = {};
  f.querySelectorAll('[data-note-node]').forEach((el) => {
    const v = el.value.trim();
    if (v) publicNotes[el.dataset.noteNode] = v;
  });
  return {
    enabled: q('spEnabled').checked,
    token: q('spToken').value.trim(),
    hiddenNodes,
    publicNotes,
    title: q('title').value.trim(),
    domains: String(q('spDomains').value || '').split(/\r?\n/).map((x) => x.trim()).filter(Boolean),
    historyDays: parseInt(q('historyDays').value, 10) || 90,
    announcement: {
      enabled: q('annEnabled').checked,
      level: q('annLevel').value,
      text: q('annText').value.trim(),
    },
    visibility: vis,
    blocks,
  };
}

// randomStatusToken 在浏览器端生成 48 位十六进制随机令牌（与主页面「生成」按钮的结果形态一致）。
function randomStatusToken() {
  const a = new Uint8Array(24);
  window.crypto.getRandomValues(a); 
  let out = '';
  for (let i = 0; i < a.length; i++) out += a[i].toString(16).padStart(2, '0');
  return out;
}

// statusExtraFormHTML 渲染附加页新建/编辑弹窗里的表单（字段名与主页面表单一致，复用 collectStatusPageForm）。
function statusExtraFormHTML(nodes, cfg, isEdit) {
  const vis = cfg.visibility || {};
  const blocks = cfg.blocks || {};
  const ann = cfg.announcement || {};
  const hiddenSet = {};
  (cfg.hiddenNodes || []).forEach((id) => { hiddenSet[id] = true; });
  const noteMap = cfg.publicNotes || {};
  const nodeRows = nodes.length
    ? nodes.map((n) => `<tr>
        <td class="strong">${esc(n.name)}</td>
        <td><input type="checkbox" data-hide-node="${esc(n.id)}${tr("\" aria-label=\"在本页显示节点 ")}${esc(n.name)}" ${hiddenSet[n.id] ? '' : 'checked'}${tr("></td>\n        <td><input type=\"text\" maxlength=\"120\" placeholder=\"可选，公开可见\" aria-label=\"")}${esc(n.name)}${tr(" 的公开备注\" data-note-node=\"")}${esc(n.id)}" value="${esc(noteMap[n.id] || '')}"></td>
      </tr>`).join('')
    : tr("<tr><td colspan=\"3\"><div class=\"empty\">还没有节点</div></td></tr>");
  const visBoxes = STATUS_VIS_ITEMS.map(([k, label]) => checkbox(label, 'vis_' + k, !!vis[k])).join('');
  const blockBoxes = STATUS_BLOCK_ITEMS.map(([k, label]) => checkbox(label, 'blk_' + k, !!blocks[k])).join('');
  return `${tr("<form id=\"xpForm\" class=\"form-stack\">\n    <div class=\"grid-2\">\n      <label class=\"field\">\n        <span class=\"field-label\">URL 段（slug）")}${isEdit ? '' : ' *'}</span>
        <input type="text" name="xpSlug" value="${esc(cfg.slug || '')}" maxlength="32" ${isEdit ? 'readonly' : 'required'}${tr(" placeholder=\"group-a\" autocomplete=\"off\">\n        <span class=\"field-hint\">访问路径 ")}${esc('/status/')}${tr("&lt;slug&gt;；小写字母、数字与连字符，创建后不可修改</span>\n      </label>\n      ")}${field(tr("页面标题"), 'title', cfg.title || '', { required: true, hint: tr("该页浏览器标签页与页面主标题") })}
    </div>
    <div class="grid-2">
      ${selectField(tr("可用率日柱天数"), 'historyDays', String(cfg.historyDays || 90),
        [{ v: '30', t: tr("30 天") }, { v: '60', t: tr("60 天") }, { v: '90', t: tr("90 天") }])}${tr("\n      <div class=\"field\">\n        <span class=\"field-label\">访问令牌（可选）</span>\n        <div class=\"row-actions\" data-s=\"gap:8px\">\n          <input name=\"spToken\" type=\"text\" maxlength=\"64\" value=\"")}${esc(cfg.token || '')}${tr("\" placeholder=\"16–64 位字母 / 数字 / - / _\" autocomplete=\"off\">\n          <button type=\"button\" class=\"btn sm\" id=\"xpTokenGen\">生成</button>\n        </div>\n        <p class=\"field-hint\">本页独立门槛（Cookie 与主页面互不覆盖）；留空表示知道链接即可访问。</p>\n      </div>\n    </div>\n    <div>")}${checkbox(tr("启用该状态页（关闭后该页全部路径一律 404）"), 'spEnabled', !!cfg.enabled)}${tr("</div>\n    <div class=\"field\">\n      <span class=\"field-label\">自定义域名（可选，每行一个）</span>\n      <textarea name=\"spDomains\" rows=\"2\" placeholder=\"a.example.com\">")}${esc((cfg.domains || []).join('\n'))}${tr("</textarea>\n      <p class=\"field-hint\">访问该域名根路径直接显示本页；同一域名不能同时被两个状态页占用。仅写主机名，每页最多 10 个。</p>\n    </div>\n    <div class=\"field\">\n      <span class=\"field-label\">置顶公告</span>\n      <textarea name=\"annText\" rows=\"2\" placeholder=\"本页专属公告（可留空）\">")}${esc(ann.text || '')}</textarea>
    </div>
    <div class="grid-2">
      ${checkbox(tr("启用公告"), 'annEnabled', !!ann.enabled)}
      ${selectField(tr("公告级别"), 'annLevel', ann.level || 'info',
        [{ v: 'info', t: tr("信息") }, { v: 'warn', t: tr("警告") }, { v: 'critical', t: tr("严重") }])}${tr("\n    </div>\n    <div>\n      <div class=\"field-label\">逐台可见性</div>\n      <p class=\"field-hint\">取消「对外公开」即在本页隐藏（连详情页一起 404）；公开备注只在本页显示。</p>\n      <div class=\"table-wrap\" data-s=\"max-height:220px;overflow:auto\"><table class=\"maint-table\">\n        <thead><tr><th>节点</th><th data-s=\"width:84px\">对外公开</th><th>公开备注</th></tr></thead>\n        <tbody>")}${nodeRows}${tr("</tbody>\n      </table></div>\n    </div>\n    <div>\n      <div class=\"field-label\">公开字段（未勾选的字段不会出现在本页）</div>\n      <div class=\"check-grid\">")}${visBoxes}${tr("</div>\n    </div>\n    <div>\n      <div class=\"field-label\">显示区块</div>\n      <div class=\"check-grid\">")}${blockBoxes}${tr("</div>\n    </div>\n    <div class=\"form-actions\">\n      <button class=\"btn\" type=\"button\" data-close>取消</button>\n      <button class=\"btn primary\" type=\"submit\">")}${isEdit ? tr("保存修改") : tr("创建附加页")}</button>
    </div>
  </form>`;
}

// openStatusExtraDialog 新建或编辑一份附加状态页：走 /api/admin/status-pages*，
// 保存成功后重新渲染整个状态页视图以刷新列表。
function openStatusExtraDialog({ nodes, defaults, page }) {
  const isEdit = !!page;
  const base = isEdit
    ? Object.assign({}, page.config || {}, { slug: page.slug || '' })
    : Object.assign({}, defaults || {}, { slug: '', title: '', token: '', domains: [], hiddenNodes: [], publicNotes: {}, announcement: {} });
  const dlg = openDialog(isEdit ? `${tr("编辑附加状态页 /status/")}${base.slug}` : tr("新建附加状态页"), statusExtraFormHTML(nodes, base, isEdit));
  const form = dlg.querySelector('#xpForm');
  const gen = dlg.querySelector('#xpTokenGen');
  if (gen) gen.onclick = () => { form.querySelector('[name="spToken"]').value = randomStatusToken(); };
  form.onsubmit = async (ev) => {
    ev.preventDefault();
    const q = (name) => form.querySelector(`[name="${name}"]`);
    const slug = String(q('xpSlug').value || '').trim().toLowerCase();
    if (!isEdit && !/^[a-z0-9](?:[a-z0-9-]{0,30}[a-z0-9])?$/.test(slug)) {
      toast(tr("slug 只能用小写字母、数字与连字符（1–32 位），首尾不能是连字符"), 'err');
      q('xpSlug').focus();
      return;
    }
    if (!String(q('title').value || '').trim()) { toast(tr("请填写页面标题"), 'err'); q('title').focus(); return; }
    const body = collectStatusPageForm(form);
    const btn = form.querySelector('button[type=submit]');
    try {
      if (isEdit) {
        await withBusy(btn, () => adminApi('/api/admin/status-pages/' + encodeURIComponent(slug), { method: 'PUT', body: JSON.stringify(body) }));
        toast(tr("附加状态页已更新"));
      } else {
        body.slug = slug;
        await withBusy(btn, () => adminApi('/api/admin/status-pages', { method: 'POST', body: JSON.stringify(body) }));
        toast(tr("附加状态页已创建：/status/") + slug);
      }
      dlg.close();
      viewStatusPage();
    } catch (err) {
      toast(tr("保存失败：") + err.message, 'err');
    }
  };
}

export async function viewStatusPage() {
  const [cfgRes, nodes, mtRes, incRes, xpRes] = await Promise.all([
    adminApi('/api/admin/status-page'),
    api('/api/nodes'),
    adminApi('/api/admin/maintenance'),
    adminApi('/api/admin/incidents'),
    adminApi('/api/admin/status-pages'),
  ]);
  const cfg = cfgRes.config || {};
  const xpPages = (xpRes && xpRes.pages) || [];
  const xpMax = (xpRes && xpRes.max) || 10;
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
        <td><input type="checkbox" data-hide-node="${esc(n.id)}${tr("\" aria-label=\"在公开页显示节点 ")}${esc(n.name)}" ${hiddenSet[n.id] ? '' : 'checked'}${tr("></td>\n        <td><input type=\"text\" maxlength=\"120\" placeholder=\"可选，公开可见\" aria-label=\"")}${esc(n.name)}${tr(" 的公开备注\" data-note-node=\"")}${esc(n.id)}" value="${esc(noteMap[n.id] || '')}"></td>
      </tr>`).join('')
    : tr("<tr><td colspan=\"3\"><div class=\"empty\">还没有节点</div></td></tr>");

  const visBoxes = STATUS_VIS_ITEMS.map(([k, label]) =>
    checkbox(label, 'vis_' + k, !!vis[k])).join('');
  const blockBoxes = STATUS_BLOCK_ITEMS.map(([k, label]) =>
    checkbox(label, 'blk_' + k, !!blocks[k])).join('');

  const nowSec = Date.now() / 1000;
  const mts = mtRes.items || [];
  const incs = incRes.items || [];
  const sevText = { info: tr("信息"), warn: tr("警告"), critical: tr("严重") };

  const repeatText = (r) => ({ daily: tr("每天"), weekly: tr("每周"), monthly: tr("每月") }[String(r || '').toLowerCase()] || '');
  const mtActive = (m, ts) => {
    const rep = String(m.repeat || '').toLowerCase();
    if (!rep || rep === 'none') return ts >= m.startAt && ts < m.endAt;
    if (ts < m.startAt) return false;
    const dur = m.endAt - m.startAt;
    if (dur <= 0) return false;
    const base = new Date(m.startAt * 1000);
    const t = new Date(ts * 1000);
    const hit = (d) => { const st = Math.floor(d.getTime() / 1000); return ts >= st && ts < st + dur; };
    const cand = (k, kind) => { const d = new Date(base.getTime()); if (kind === 'd') d.setDate(d.getDate() + k); else d.setMonth(d.getMonth() + k); return d; };
    if (rep === 'daily') { const k = Math.floor((ts - m.startAt) / 86400); return [k - 1, k, k + 1].some((x) => x >= 0 && hit(cand(x, 'd'))); }
    if (rep === 'weekly') { const k = Math.floor((ts - m.startAt) / (7 * 86400)); return [k - 1, k, k + 1].some((x) => x >= 0 && hit(cand(x * 7, 'd'))); }
    if (rep === 'monthly') { const k = (t.getFullYear() - base.getFullYear()) * 12 + (t.getMonth() - base.getMonth()); return [k - 2, k - 1, k, k + 1].some((x) => x >= 0 && hit(cand(x, 'm'))); }
    return ts >= m.startAt && ts < m.endAt;
  };
  const mtRows = mts.map((m) => {
    const scope = (m.nodeIds && m.nodeIds.length)
      ? m.nodeIds.map((id) => { const n = nodes.find((x) => x.id === id); return n ? n.name : id; }).join('、')
      : tr("全部节点");
    const active = mtActive(m, nowSec);
    const repeating = !!(m.repeat && m.repeat !== 'none');
    const status = active
      ? tr("<span class=\"badge ok\">进行中</span>")
      : nowSec < m.startAt ? tr("<span class=\"badge mute\">未开始</span>")
        : repeating ? tr("<span class=\"badge mute\">周期重复</span>") : tr("<span class=\"badge mute\">已结束</span>");
    const repTxt = repeatText(m.repeat);
    return `<tr>
      <td class="strong">${esc(m.title)}${m.reason ? `<div class="cell-sub">${esc(m.reason)}</div>` : ''}</td>
      <td>${esc(scope)}</td>
      <td class="mono cell-compact">${esc(fullTs(m.startAt))}<br>${esc(fullTs(m.endAt))}${repTxt ? `<br>${tr("重复：")}${esc(repTxt)}` : ''}</td>
      <td>${status}</td>
      <td class="num"><div class="row-actions">
        ${active ? `<button class="btn tiny" data-end-mt="${esc(m.id)}${tr("\">结束</button>")}` : ''}
        <button class="btn tiny" data-edit-mt="${esc(m.id)}${tr("\">编辑</button>\n        <button class=\"btn tiny danger\" data-del-mt=\"")}${esc(m.id)}${tr("\">删除</button>\n      </div></td>\n    </tr>")}`;
  }).join('');

  const incRows = incs.map((it) => {
    const scope = (it.nodeIds && it.nodeIds.length)
      ? it.nodeIds.map((id) => { const n = nodes.find((x) => x.id === id); return n ? n.name : id; }).join('、')
      : tr("全局");
    const ongoing = !it.endAt;
    const updates = it.updates || [];
    const latest = updates.length ? updates[updates.length - 1] : null;
    return `<tr>
      <td class="strong">${esc(it.title)}${it.body ? `<div class="cell-sub">${esc(it.body.slice(0, 60))}</div>` : ''}
        ${latest ? `${tr("<div class=\"cell-sub\">最新：")}${esc(INC_UPDATE_LABELS[latest.status] || latest.status)} · ${esc(latest.text.slice(0, 40))}</div>` : ''}</td>
      <td><span class="badge ${it.level === 'critical' ? 'crit' : it.level === 'warn' ? 'warn' : 'mute'}">${sevText[it.level] || esc(it.level)}</span></td>
      <td>${esc(scope)}</td>
      <td class="mono cell-compact">${esc(fullTs(it.startAt))}${it.endAt ? '<br>→ ' + esc(fullTs(it.endAt)) : tr("<br><span class=\"text-warn\">进行中</span>")}</td>
      <td class="num"><div class="row-actions">
        <button class="btn tiny" data-update-inc="${esc(it.id)}${tr("\">进展")}${updates.length ? ` (${updates.length})` : ''}</button>
        ${ongoing && nowSec >= it.startAt ? `<button class="btn tiny" data-end-inc="${esc(it.id)}${tr("\">结束</button>")}` : ''}
        <button class="btn tiny" data-edit-inc="${esc(it.id)}${tr("\">编辑</button>\n        <button class=\"btn tiny danger\" data-del-inc=\"")}${esc(it.id)}${tr("\">删除</button>\n      </div></td>\n    </tr>")}`;
  }).join('');

  const xpRows = xpPages.map((p) => {
    const c = p.config || {};
    const slug = p.slug || '';
    const tokSet = !!(c.token || '').trim();
    return `<tr>
      <td class="strong"><a href="/status/${encodeURIComponent(slug)}" target="_blank" rel="noopener">/status/${esc(slug)} ↗</a></td>
      <td>${esc(c.title || tr("服务状态"))}</td>
      <td>${c.enabled ? tr("<span class=\"badge ok\">启用</span>") : tr("<span class=\"badge mute\">关闭</span>")}</td>
      <td>${tokSet ? tr("<span class=\"badge warn\">需令牌</span>") : tr("<span class=\"badge mute\">公开</span>")}</td>
      <td class="mono cell-compact">${esc((c.domains || []).join(', ') || '—')}</td>
      <td class="num"><div class="row-actions">
        <button class="btn tiny" data-xp-edit="${esc(slug)}${tr("\">编辑</button>\n        <button class=\"btn tiny\" data-xp-token=\"")}${esc(slug)}${tr("\">轮换令牌</button>\n        <button class=\"btn tiny danger\" data-xp-del=\"")}${esc(slug)}${tr("\">删除</button>\n      </div></td>\n    </tr>")}`;
  }).join('');

  $('#view').innerHTML = `${tr("\n    <section class=\"section\">\n      <div class=\"section-head\">\n        <h2 class=\"section-title\">展示配置</h2>\n        ")}${sectionActions(tr("公开页 /status"), tr("<a class=\"btn sm\" href=\"/status\" target=\"_blank\" rel=\"noopener\">打开公开页 ↗</a>"))}${tr("\n      </div>\n      <form id=\"spForm\" class=\"panel panel-pad form-stack\">\n        <div class=\"field\">\n          <span class=\"field-label\">访问门槛</span>\n          <div class=\"grid-2\">\n            ")}${checkbox(tr("启用公开页（关闭后 /status 与 /api/status* 一律 404）"), 'spEnabled', !!cfg.enabled)}${tr("\n            <div>\n              <span class=\"field-label\">访问令牌（可选；留空表示知道地址即可访问）</span>\n              <div class=\"row-actions\" data-s=\"gap:8px\">\n                <input id=\"spToken\" name=\"spToken\" type=\"text\" maxlength=\"64\" value=\"")}${esc(cfg.token || '')}${tr("\"\n                  placeholder=\"16–64 位字母 / 数字 / - / _\">\n                <button type=\"button\" class=\"btn sm\" id=\"spTokenGen\">生成</button>\n              </div>\n              <p class=\"field-hint\">令牌会出现在链接里（?t=…）；怀疑外泄点「生成」即立刻换链，旧链接立即失效。</p>\n            </div>\n          </div>\n        </div>\n        <div class=\"field\">\n          <span class=\"field-label\">逐台可见性</span>\n          <p class=\"field-hint\">取消「对外公开」即从公开页隐藏（连详情页一起 404）；备注只在公开页显示，与台账里的内部备注互不影响。</p>\n          <div class=\"table-wrap\"><table class=\"maint-table\" data-page-size=\"10\">\n            <thead><tr><th>节点</th><th data-s=\"width:96px\">对外公开</th><th>公开备注</th></tr></thead>\n            <tbody>")}${spNodeRows}</tbody>
          </table></div>
        </div>
        <div class="grid-2">
          ${field(tr("站点标题"), 'title', cfg.title || '', { required: true, hint: tr("浏览器标签页与页面主标题") })}
          ${selectField(tr("可用率日柱天数"), 'historyDays', String(cfg.historyDays || 90),
            [{ v: '30', t: tr("30 天") }, { v: '60', t: tr("60 天") }, { v: '90', t: tr("90 天") }])}${tr("\n        </div>\n        <div class=\"field\">\n          <span class=\"field-label\">自定义域名（可选，每行一个）</span>\n          <textarea name=\"spDomains\" rows=\"2\" placeholder=\"status.example.com\">")}${esc((cfg.domains || []).join('\n'))}${tr("</textarea>\n          <p class=\"field-hint\">把域名解析到本实例并在反向代理里指向同一后端（如 Caddy：<code>status.example.com { reverse_proxy 127.0.0.1:19080 }</code>）后，访问该域名根路径会直接显示公开状态页；主域名根路径仍是管理台，<code>/status</code> 始终可用。只写主机名（不含协议、端口与路径），最多 10 个；配置访问令牌后自定义域名同样受令牌保护。</p>\n        </div>\n        <div class=\"field\">\n          <span class=\"field-label\">置顶公告</span>\n          <textarea name=\"annText\" rows=\"2\" placeholder=\"例如：今晚 23:00 主控迁移，期间可能短暂不可用。\">")}${esc(ann.text || '')}</textarea>
        </div>
        <div class="grid-2">
          ${checkbox(tr("启用公告"), 'annEnabled', !!ann.enabled)}
          ${selectField(tr("公告级别"), 'annLevel', ann.level || 'info',
            [{ v: 'info', t: tr("信息") }, { v: 'warn', t: tr("警告") }, { v: 'critical', t: tr("严重") }])}${tr("\n        </div>\n        <div>\n          <div class=\"field-label\">公开字段（未勾选的字段不会出现在公开页，关闭是安全的默认值）</div>\n          <div class=\"check-grid\">")}${visBoxes}${tr("</div>\n        </div>\n        <div>\n          <div class=\"field-label\">显示区块</div>\n          <div class=\"check-grid\">")}${blockBoxes}${tr("</div>\n        </div>\n        <div class=\"form-footer\">\n          <button class=\"btn primary\" type=\"submit\">保存配置</button>\n          <span id=\"spSaved\" class=\"form-note\"></span>\n        </div>\n      </form>\n    </section>\n\n    <section class=\"section\" id=\"xpSection\">\n      <div class=\"section-head\">\n        <h2 class=\"section-title\">附加状态页</h2>\n        ")}${sectionActions(`${tr("按客户 / 分组公开不同子集：每页独立令牌、标题、域名与可见节点（")}${xpPages.length}/${xpMax}）`, tr("<button class=\"btn sm primary\" id=\"xpAdd\" type=\"button\">＋ 新建附加页</button>"))}${tr("\n      </div>\n      <div class=\"table-wrap\"><table class=\"maint-table\" data-page-size=\"10\">\n        <thead><tr><th>访问路径</th><th>标题</th><th>状态</th><th>令牌</th><th>自定义域名</th><th class=\"num\">操作</th></tr></thead>\n        <tbody>")}${xpRows || `<tr><td colspan="6" class="cell-empty">${emptyStateHTML(tr("还没有附加状态页"), { hint: tr("新建后可通过 /status/<slug> 访问，与主页面 /status 共用同一套数据与外观，但可见节点、令牌与标题各自独立。") })}</td></tr>`}${tr("</tbody>\n      </table></div>\n    </section>\n\n    <section class=\"section\">\n      <div class=\"section-head\">\n        <h2 class=\"section-title\">维护窗口</h2>\n        ")}${sectionActions(tr("窗口内不产生新告警，公开页显示「维护中」"), tr("<button class=\"btn sm primary\" id=\"mtAdd\">＋ 新建维护窗口</button>"))}${tr("\n      </div>\n      <div class=\"table-wrap\"><table class=\"maint-table\" data-page-size=\"10\">\n        <thead><tr><th>标题</th><th>范围</th><th>起止</th><th>状态</th><th class=\"num\">操作</th></tr></thead>\n        <tbody>")}${mtRows || `<tr><td colspan="5" class="cell-empty">${emptyStateHTML(tr("没有维护窗口"), { hint: tr("维护窗口内节点不产生新告警，公开页会显示「维护中」。") })}</td></tr>`}${tr("</tbody>\n      </table></div>\n    </section>\n\n    <section class=\"section\">\n      <div class=\"section-head\">\n        <h2 class=\"section-title\">人工事件</h2>\n        ")}${sectionActions(tr("与告警一起出现在公开页时间线"), tr("<button class=\"btn sm primary\" id=\"incAdd\">＋ 登记事件</button>"))}${tr("\n      </div>\n      <div class=\"table-wrap\"><table class=\"maint-table\" data-page-size=\"10\">\n        <thead><tr><th>标题</th><th>级别</th><th>影响范围</th><th>时间</th><th class=\"num\">操作</th></tr></thead>\n        <tbody>")}${incRows || `<tr><td colspan="5" class="cell-empty">${emptyStateHTML(tr("没有人工事件"), { hint: tr("登记故障 / 升级说明后，会与告警一起出现在公开页时间线。") })}</td></tr>`}</tbody>
      </table></div>
    </section>`;

  // ---- 生成访问令牌（立即保存并生效）----
  const genBtn = $('#spTokenGen');
  if (genBtn) {
    genBtn.onclick = async () => {
      try {
        const r = await adminApi('/api/admin/status-page/token', { method: 'POST' });
        $('#spToken').value = r.token || '';
        toast(tr("已生成新令牌，旧链接立即失效"));
      } catch (err) {
        toast(tr("生成失败：") + err.message, 'err');
      }
    };
  }

  // ---- 保存展示配置 ----
  $('#spForm').onsubmit = async (ev) => {
    ev.preventDefault();
    const f = ev.target;
    const body = collectStatusPageForm(f);
    const btn = f.querySelector('button[type=submit]');
    try {
      await withBusy(btn, () => adminApi('/api/admin/status-page', { method: 'PUT', body: JSON.stringify(body) }));
      $('#spSaved').textContent = tr("已保存 ✓");
      setTimeout(() => { const el = $('#spSaved'); if (el) el.textContent = ''; }, 2500);
      toast(tr("公开页配置已更新"));
    } catch (err) {
      toast(tr("保存失败：") + err.message, 'err');
    }
  };

  // ---- 附加状态页 ----
  $('#xpAdd').onclick = () => openStatusExtraDialog({ nodes, defaults: cfgRes.defaults || {}, page: null });
  $$('[data-xp-edit]').forEach((b) => {
    b.onclick = () => {
      const p = xpPages.find((x) => x.slug === b.dataset.xpEdit);
      if (p) openStatusExtraDialog({ nodes, defaults: cfgRes.defaults || {}, page: p });
    };
  });
  $$('[data-xp-token]').forEach((b) => {
    b.onclick = async () => {
      const slug = b.dataset.xpToken;
      if (!(await modalConfirm(tr("轮换访问令牌"), `${tr("为附加页 /status/")}${slug}${tr(" 生成新的访问令牌？旧链接会立即失效。")}`, { okText: tr("轮换") }))) return;
      try {
        const r = await adminApi('/api/admin/status-pages/' + encodeURIComponent(slug) + '/token', { method: 'POST' });
        toast(tr("已生成新令牌：") + (r.token || ''));
        viewStatusPage();
      } catch (err) { toast(tr("轮换失败：") + err.message, 'err'); }
    };
  });
  $$('[data-xp-del]').forEach((b) => {
    b.onclick = async () => {
      const slug = b.dataset.xpDel;
      if (!(await modalConfirm(tr("删除附加状态页"), `${tr("删除附加页 /status/")}${slug}${tr("？删除后该路径与它的数据接口立即 404，自定义域名映射一并移除。")}`, { danger: true, okText: tr("删除") }))) return;
      try {
        await adminApi('/api/admin/status-pages/' + encodeURIComponent(slug), { method: 'DELETE' });
        toast(tr("附加状态页已删除"));
        viewStatusPage();
      } catch (err) { toast(tr("删除失败：") + err.message, 'err'); }
    };
  });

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
      if (!(await modalConfirm(tr("结束维护窗口"), `${tr("立即结束维护窗口「")}${m.title}」？`, { okText: tr("结束") }))) return;
      try {
        await adminApi('/api/admin/maintenance', {
          method: 'POST',
          body: JSON.stringify({
            id: m.id, title: m.title, reason: m.reason, nodeIds: m.nodeIds || [],
            startAt: m.startAt, endAt: Math.max(m.startAt + 1, Math.floor(Date.now() / 1000)), repeat: 'none',
          }),
        });
        toast(tr("维护窗口已结束"));
        viewStatusPage();
      } catch (err) { toast(tr("结束失败：") + err.message, 'err'); }
    };
  });
  $$('[data-del-mt]').forEach((b) => {
    b.onclick = async () => {
      if (!(await modalConfirm(tr("删除维护窗口"), tr("删除该维护窗口？窗口内正在进行的维护不会再显示。"),
        { danger: true, okText: tr("删除") }))) return;
      try {
        await adminApi('/api/admin/maintenance/' + encodeURIComponent(b.dataset.delMt), { method: 'DELETE' });
        toast(tr("已删除"));
        viewStatusPage();
      } catch (err) { toast(tr("删除失败：") + err.message, 'err'); }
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
      if (!(await modalConfirm(tr("结束事件"), `${tr("将事件「")}${it.title}${tr("」标记为已结束？")}`, { okText: tr("标记结束") }))) return;
      try {
        await adminApi('/api/admin/incidents', {
          method: 'POST',
          body: JSON.stringify({
            id: it.id, title: it.title, body: it.body, level: it.level,
            nodeIds: it.nodeIds || [], startAt: it.startAt,
            endAt: Math.max(it.startAt + 1, Math.floor(Date.now() / 1000)),
          }),
        });
        toast(tr("事件已结束"));
        viewStatusPage();
      } catch (err) { toast(tr("结束失败：") + err.message, 'err'); }
    };
  });
  $$('[data-del-inc]').forEach((b) => {
    b.onclick = async () => {
      if (!(await modalConfirm(tr("删除事件"), tr("删除该事件？它会同时从公开页时间线消失。"),
        { danger: true, okText: tr("删除") }))) return;
      try {
        await adminApi('/api/admin/incidents/' + encodeURIComponent(b.dataset.delInc), { method: 'DELETE' });
        toast(tr("已删除"));
        viewStatusPage();
      } catch (err) { toast(tr("删除失败：") + err.message, 'err'); }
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
  if (!nodes.length) return tr("<div class=\"empty\">暂无节点</div>");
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
  const dlg = openDialog(editing ? tr("编辑维护窗口") : tr("新建维护窗口"), `
    <form id="mtForm" class="form-stack">
      ${field(tr("标题"), 'title', mt?.title || '', { required: true, placeholder: tr("例如：主控迁移") })}
      ${field(tr("说明（可选）"), 'reason', mt?.reason || '', { placeholder: tr("访客会在公开页看到这段说明") })}${tr("\n      <div class=\"field\"><span class=\"field-label\">影响范围（不选 = 全部节点）</span>")}${nodePicker(nodes, 'mtNode', mt?.nodeIds || [])}</div>
      <div class="grid-2">
        ${field(tr("开始（留空 = 立即）"), 'startAt', editing ? dtLocal(mt.startAt) : '', { type: 'datetime-local' })}
        ${field(tr("持续（分钟，默认 60）"), 'minutes', editing ? String(Math.max(1, Math.round((mt.endAt - mt.startAt) / 60))) : '', { type: 'number', placeholder: '60' })}
      </div>
      ${selectField(tr("重复"), 'repeat', (mt && mt.repeat) || 'none', [{ v: 'none', t: tr("不重复") }, { v: 'daily', t: tr("每天") }, { v: 'weekly', t: tr("每周") }, { v: 'monthly', t: tr("每月") }])}${tr("\n      <div class=\"form-actions\">\n        <button class=\"btn\" type=\"button\" data-close>取消</button>\n        <button class=\"btn primary\" type=\"submit\">")}${editing ? tr("保存修改") : tr("创建")}</button>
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
          repeat: f.repeat ? f.repeat.value : 'none',
        }),
      });
      dlg.close();
      toast(editing ? tr("维护窗口已更新") : tr("维护窗口已创建"));
      viewStatusPage();
    } catch (err) { toast((editing ? tr("保存失败：") : tr("创建失败：")) + err.message, 'err'); }
  };
}

function openIncidentDialog(nodes, inc) {
  const editing = !!inc;
  const dlg = openDialog(editing ? tr("编辑事件") : tr("登记事件"), `
    <form id="incForm" class="form-stack">
      ${field(tr("标题"), 'title', inc?.title || '', { required: true, placeholder: tr("例如：上游出口抖动") })}${tr("\n      <div class=\"field\"><span class=\"field-label\">详情（可选）</span>\n        <textarea name=\"body\" rows=\"3\" placeholder=\"发生了什么、影响什么、怎么处理\">")}${esc(inc?.body || '')}</textarea></div>
      <div class="grid-2">
        ${selectField(tr("级别"), 'level', inc?.level || 'info',
          [{ v: 'info', t: tr("信息") }, { v: 'warn', t: tr("警告") }, { v: 'critical', t: tr("严重") }])}
        ${field(tr("结束时间（留空 = 进行中）"), 'endAt', inc?.endAt ? dtLocal(inc.endAt) : '', { type: 'datetime-local' })}${tr("\n      </div>\n      <div class=\"field\"><span class=\"field-label\">受影响节点（不选 = 全局）</span>")}${nodePicker(nodes, 'incNode', inc?.nodeIds || [])}${tr("</div>\n      <div class=\"form-actions\">\n        <button class=\"btn\" type=\"button\" data-close>取消</button>\n        <button class=\"btn primary\" type=\"submit\">")}${editing ? tr("保存修改") : tr("登记")}</button>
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
      toast(editing ? tr("事件已更新") : tr("事件已登记"));
      viewStatusPage();
    } catch (err) { toast((editing ? tr("保存失败：") : tr("登记失败：")) + err.message, 'err'); }
  };
}

// openIncidentUpdateDialog 给已有事件追加一条公开进展。
// 与"编辑事件"分开：编辑改的是标题/级别等元数据，进展是追加记录，
// 后者会保留时间线，访客能看到事件的处理过程。
function openIncidentUpdateDialog(inc) {
  const updates = inc.updates || [];
  const history = updates.length
    ? `<div class="info-list" data-s="margin-bottom:4px">${updates.slice().reverse().map((u) => `
        <div class="kv-row"><span class="kv-key mono">${esc(fullTs(u.ts))}</span>
        <span class="kv-val"><b>${esc(INC_UPDATE_LABELS[u.status] || u.status)}</b> · ${esc(u.text)}</span></div>`).join('')}</div>`
    : tr("<div class=\"field-hint\">还没有进展记录。</div>");
  const dlg = openDialog(tr("事件进展 · ") + inc.title, `${tr("\n    <form id=\"incUpdForm\" class=\"form-stack\">\n      <div class=\"field-hint\">已发布记录（")}${updates.length}）</div>
      ${history}
      <div class="grid-2">
        ${selectField(tr("状态"), 'status', updates.length ? 'monitoring' : 'investigating',
          Object.entries(INC_UPDATE_LABELS).map(([v, t]) => ({ v, t })))}${tr("\n      </div>\n      <div class=\"field\"><span class=\"field-label\">进展说明</span>\n        <textarea name=\"text\" rows=\"3\" required maxlength=\"500\"\n          placeholder=\"例如：已定位上游线路问题，正在切换备用出口。\">")}${esc('')}${tr("</textarea></div>\n      <div class=\"field-hint\">发布后立即出现在公开事件时间线；状态选择「已恢复」时会同时把事件标记为结束。</div>\n      <div class=\"form-actions\">\n        <button class=\"btn\" type=\"button\" data-close>取消</button>\n        <button class=\"btn primary\" type=\"submit\">发布进展</button>\n      </div>\n    </form>")}`);
  const f = dlg.querySelector('#incUpdForm');
  f.onsubmit = async (ev) => {
    ev.preventDefault();
    const text = f.text.value.trim();
    if (!text) { toast(tr("请填写进展说明"), 'err'); return; }
    try {
      await adminApi('/api/admin/incidents/' + encodeURIComponent(inc.id) + '/updates', {
        method: 'POST',
        body: JSON.stringify({ status: f.status.value, text }),
      });
      dlg.close();
      toast(tr("进展已发布"));
      viewStatusPage();
    } catch (err) { toast(tr("发布失败：") + err.message, 'err'); }
  };
}

// openUpgradeBatchDialog 创建 Agent 升级清单。
// 服务端不远程执行升级，清单只记录"升级前的版本"用于推导进度；
// 目标版本默认填控制端版本，便于统一升级到同一版本。
export function openUpgradeBatchDialog(nodes, presetIDs, after) {
  if (!nodes.length) { toast(tr("还没有节点可以加入清单"), 'err'); return; }
  const picked = new Set(presetIDs || []);
  const current = state.serverVersion || '';
  const rows = nodes.map((n) => `<label class="check">
      <input type="checkbox" name="upNode" value="${esc(n.id)}"${picked.has(n.id) ? ' checked' : ''}>
      <span>${esc(n.name)} <span class="mono" data-s="color:var(--fg-3);font-size:11px">${esc(n.agentVersion || tr("未上报"))}</span></span>
    </label>`).join('');
  const dlg = openDialog(tr("新建 Agent 升级清单"), `
    <form id="upBatchForm" class="form-stack">
      <div class="grid-2">
        ${field(tr("目标版本"), 'targetVersion', current, { placeholder: current || tr("例如 v1.14.0"), hint: tr("留空则使用控制端版本") })}
        ${field(tr("备注"), 'note', '', { placeholder: tr("例如：周末维护窗口内升级") })}${tr("\n      </div>\n      <div class=\"field\">\n        <span class=\"field-label\">选择节点（")}${nodes.length}${tr(" 台）</span>\n        <div class=\"row-actions\" data-s=\"margin-bottom:8px\">\n          <button class=\"btn tiny\" type=\"button\" id=\"upPickOutdated\">仅选可升级</button>\n          <button class=\"btn tiny\" type=\"button\" id=\"upPickAll\">全选</button>\n          <button class=\"btn tiny\" type=\"button\" id=\"upPickNone\">清空</button>\n        </div>\n        <div class=\"check-grid\">")}${rows}${tr("</div>\n      </div>\n      <div class=\"field-hint\">清单创建后按「节点当前 Agent 版本 ≠ 创建时版本」自动计算完成数；节点删除后标记为「已删除」。</div>\n      <div class=\"form-actions\">\n        <button class=\"btn\" type=\"button\" data-close>取消</button>\n        <button class=\"btn primary\" type=\"submit\">创建清单</button>\n      </div>\n    </form>")}`);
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
    if (!ids.length) { toast(tr("至少选择一个节点"), 'err'); return; }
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
      const done = openDialog(tr("升级清单已创建"), `${tr("\n        <p class=\"modal-sub\">已为 <b>")}${ids.length}${tr("</b> 台节点建立升级清单，目标版本 <b class=\"mono\">")}${esc(target)}${tr("</b>。</p>\n        <p class=\"modal-sub\">清单是<b>进度跟踪器</b>：到各节点执行接入命令升级 Agent，节点上报新版本后这里会自动标记完成。\n          清单与进度在 <b>设置 → Agent 升级批次</b> 查看。</p>\n        <div class=\"form-actions\">\n          <button class=\"btn\" type=\"button\" data-close>留在本页</button>\n          <button class=\"btn primary\" type=\"button\" id=\"gotoUpgrades\">前往升级批次</button>\n        </div>")}`);
      done.querySelector('#gotoUpgrades').onclick = () => {
        done.close();
        state.scrollToAgentUpgrades = true;
        location.hash = '#/settings';
      };
      if (after) after();
    } catch (err) { toast(tr("创建失败：") + err.message, 'err'); }
  };
}

// showNodeEdit 编辑节点台账，避免为了改名/改价删除节点、丢失历史。
// editNodeById 拉取完整节点台账后打开编辑弹窗，完成后刷新调用方页面。
export async function editNodeById(id, after) {
  const n = await adminApi('/api/admin/nodes/' + encodeURIComponent(id));
  showNodeEdit(n, after);
}

// splitTags 解析逗号分隔的标签输入（中英文逗号都接受）。
export function splitTags(s) {
  return String(s || '').split(/[,，]/).map((t) => t.trim()).filter(Boolean).slice(0, 8);
}

export function showNodeEdit(n, after) {
  const dlg = document.createElement('div');
  dlg.className = 'modal-mask';
  dlg.innerHTML = `${tr("<div class=\"modal\">\n    <div class=\"modal-title\">编辑节点</div>\n    <p class=\"modal-sub\">节点名称会显示在公开状态页，请勿填写主机名、IP 或可识别信息。</p>\n    <form id=\"editNodeForm\" class=\"form-grid\">\n      ")}${field(tr("名称"), 'name', n.name, { required: true, placeholder: tr("例如 prod-01") })}
      ${field(tr("服务商"), 'provider', n.provider, { placeholder: tr("棉花云 / 腾讯云 …") })}
      ${field(tr("位置"), 'region', n.region, { placeholder: tr("美国 / 香港 …") })}
      ${field(tr("国家代码"), 'country', n.country, { placeholder: 'US / JP / DE', hint: tr("两位 ISO 代码，公开页分布图使用") })}
      ${field(tr("分组"), 'group', n.group, { placeholder: 'prod / test' })}
      ${field(tr("到期日"), 'expireAt', n.expireAt, { placeholder: '2027-06-01' })}
      ${field(tr("年付价"), 'price', n.price, { type: 'number', placeholder: '11.00' })}
      ${selectField(tr("币种"), 'currency', n.currency || 'USD', [{ v: 'USD', t: 'USD ($)' }, { v: 'CNY', t: 'CNY (¥)' }])}
      ${field(tr("月度流量配额（GB）"), 'trafficQuotaGb', n.trafficQuotaGb || '', { type: 'number', placeholder: tr("0 = 不限制") })}
      ${field(tr("流量重置日"), 'trafficResetDay', n.trafficResetDay == null ? 1 : n.trafficResetDay, { type: 'number', hint: tr("每月 1–28 日") })}
      ${selectField(tr("流量计费口径"), 'trafficMode', n.trafficMode || 'sum', TRAFFIC_MODES.map((x) => ({ v: x.v, t: x.t })))}${tr("\n      <div class=\"field-hint\" data-s=\"grid-column:1/-1;margin-top:-6px\">按商家计费方式选择：双边计费用「收发合计」，只算单向用对应单边口径。切换后本周期已用量会立即按新口径重算。</div>\n      ")}${field(tr("备注"), 'note', n.note, { placeholder: tr("可选") })}
      ${field(tr("标签"), 'tags', (n.tags || []).join(', '), { placeholder: tr("例如：cn2, 高防, 备机"), hint: tr("逗号分隔，最多 8 个；公开页开启「节点标签」后可见") })}
      ${field(tr("排序权重"), 'weight', n.weight, { type: 'number', placeholder: '0' })}
      ${checkbox(tr("收藏（对比页优先展示）"), 'favorite', !!n.favorite)}
      ${checkbox(tr("告警豁免（不再评估该节点的任何指标规则）"), 'alertExempt', !!n.alertExempt)}${tr("\n      <div class=\"form-actions\">\n        <button class=\"btn\" type=\"button\" id=\"editCancel\">取消</button>\n        <button class=\"btn primary\" type=\"submit\">保存</button>\n      </div>\n    </form>\n  </div>")}`;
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
      toast(tr("节点已更新"));
      (after || viewSettings)();
    } catch (err) {
      toast(tr("保存失败：") + err.message, 'err');
    }
  };
}
