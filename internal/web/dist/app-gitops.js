import { tr } from './app-i18n.js';
/* Rollcall 管理台模块：声明式配置 / GitOps
 * 零构建链（go:embed 直接分发）。原生 ES 模块：index.html 仅加载入口 /app.js，其余模块通过显式 import 声明依赖。
 *
 * 只负责「导出 → 编辑 → 预演 → 应用」的界面编排：
 *   - 导出直接取 /api/admin/gitops/export 的原始 JSON 文本（保留服务端格式，便于 diff）；
 *   - 预演调用 POST /api/admin/gitops/plan；应用前先预演一次，再用 modalConfirm 展示摘要，
 *     确认后才调用 POST /api/admin/gitops/apply；
 *   - 所有服务端返回的文本（错误、ID、字段名）都经 esc() 转义；不使用 innerHTML 拼用户输入。
 * 写接口只对管理员开放，路由权限与导航显隐由 app.js 的 ADMIN_ONLY_ROUTES 控制。
 */

import { $, authLost, esc, reqEnd, reqStart, withBusy } from './app-core.js';
import { toast } from './app-admin.js';
import { modalConfirm } from './app-statuspage.js';

const MAX_DOC_BYTES = 1024 * 1024;

// 草稿在路由切换间保留（模块级），首次进入时自动载入服务端当前配置。
let draft = '';
let baseline = '';
let loadedOnce = false;
// 最近一次成功预演对应的文本：只有当前文本与它一致时「应用配置」才可用。
let plannedText = '';

function setDocState(text) {
  const el = $('#gitopsDocState');
  if (el) el.textContent = text;
}

function currentText() {
  const ta = $('#gitopsDoc');
  return ta ? String(ta.value || '') : draft;
}

function setDraft(text, stateText) {
  draft = String(text == null ? '' : text);
  plannedText = '';
  const ta = $('#gitopsDoc');
  if (ta) ta.value = draft;
  if (stateText) setDocState(stateText);
  syncApplyGate();
}

// 应用配置属于高危动作（覆盖线上配置）：只有对当前文本成功预演过才允许点击，
// 编辑区再次改动或重新载入后立即回到禁用态，并在按钮旁写明原因。
function syncApplyGate() {
  const bt = $('#gitopsApplyBtn');
  const hint = $('#gitopsApplyHint');
  const ready = plannedText !== '' && currentText() === plannedText;
  const reason = ready ? '' : tr("先预演变更（Dry Run），通过后才能应用");
  if (bt) {
    bt.disabled = !ready;
    bt.title = reason;
  }
  if (hint) {
    hint.textContent = reason;
    hint.hidden = ready;
  }
}

// triggerDownload 用 Blob + 临时 <a download> 触发下载；导出文本来自服务端，不经过页面渲染。
function triggerDownload(text, filename) {
  const blob = new Blob([text], { type: 'application/json' });
  const url = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = url;
  a.download = filename;
  a.rel = 'noopener';
  document.body.appendChild(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

// gitopsRequest 统一处理 GitOps 请求：保留 JSON 错误体（plan/apply 的 400/500 也带 errors 数组）、
// 30 秒超时、401 时触发登录层、全局请求进度条。返回 {ok, status, data, text}。
async function gitopsRequest(path, opts = {}) {
  reqStart();
  const ctl = new AbortController();
  const timer = setTimeout(() => ctl.abort(), opts.timeoutMs || 30000);
  try {
    const method = (opts.method || 'GET').toUpperCase();
    const headers = { Accept: 'application/json' };
    if (opts.body != null) headers['Content-Type'] = 'application/json';
    if (method !== 'GET' && method !== 'HEAD') headers['X-Requested-With'] = 'XMLHttpRequest';
    let r;
    try {
      r = await fetch(path, {
        method,
        headers,
        credentials: 'same-origin',
        body: opts.body,
        signal: ctl.signal,
      });
    } catch (e) {
      const timedOut = !!(e && e.name === 'AbortError');
      return {
        ok: false,
        status: 0,
        text: '',
        data: { valid: false, errors: [timedOut ? tr("请求超时（30 秒），请稍后重试") : tr("网络请求失败，请检查与服务端的连接")] },
      };
    }
    const text = await r.text();
    let data = null;
    try { data = text ? JSON.parse(text) : null; } catch (_) { data = null; }
    if (r.status === 401) authLost();
    const structured = !!data && typeof data === 'object' && !Array.isArray(data);
    if (!r.ok || !structured) {
      const fallback = (structured && (data.error || data.message)) || ('HTTP ' + r.status);
      if (!structured) {
        data = { valid: false, errors: [fallback] };
      } else if (!Array.isArray(data.errors) || !data.errors.length) {
        if (data.error || data.message || data.valid === undefined) {
          data = { valid: false, errors: [fallback] };
        }
      }
      return { ok: false, status: r.status, data, text };
    }
    return { ok: true, status: r.status, data, text };
  } finally {
    clearTimeout(timer);
    reqEnd();
  }
}

/* ---------------- 结果渲染 ---------------- */

function kindLabel(kind) {
  switch (kind) {
    case 'node': return tr("节点");
    case 'service': return tr("服务");
    case 'rule': return tr("告警规则");
    case 'statusPage': return tr("状态页");
    default: return String(kind || '—');
  }
}

function actionLabel(action) {
  switch (action) {
    case 'create': return tr("新建");
    case 'update': return tr("更新");
    case 'noop': return tr("无变更");
    case 'delete': return tr("删除");
    default: return String(action || '—');
  }
}

function actionBadgeClass(action) {
  switch (action) {
    case 'create': return 'ok';
    case 'update': return 'warn';
    case 'delete': return 'crit';
    default: return 'mute';
  }
}

function summaryCounts(summary) {
  const sm = summary && typeof summary === 'object' ? summary : {};
  const n = (v) => {
    const x = Number(v);
    return Number.isFinite(x) && x > 0 ? x : 0;
  };
  const create = n(sm.create);
  const update = n(sm.update);
  const noop = n(sm.noop);
  const del = n(sm.delete);
  return { create, update, noop, delete: del, changes: create + update + del };
}

// buildResultHTML 渲染校验错误列表、摘要徽标与资源级变更表。所有动态内容均经 esc()。
function buildResultHTML(data, heading) {
  const d = data && typeof data === 'object' ? data : {};
  const errors = Array.isArray(d.errors) ? d.errors : [];
  const changes = Array.isArray(d.changes) ? d.changes : [];
  const sm = summaryCounts(d.summary);
  const parts = [];
  parts.push(`<div class="section-head">
      <h2 class="section-title">${esc(heading)}</h2>
      <div class="section-actions"><span class="section-meta">${tr("变更字段仅列出字段名，不显示敏感值")}</span></div>
    </div>`);
  if (errors.length) {
    parts.push(`<div class="panel panel-pad" data-s="margin-bottom:12px;border-color:var(--crit)">
        <div class="strong" data-s="color:var(--crit);margin-bottom:8px">${esc(tr("配置校验失败"))}（${errors.length}）</div>
        <ul data-s="margin:0;padding-left:20px;display:flex;flex-direction:column;gap:6px;font-size:12px;line-height:1.65;word-break:break-word">
          ${errors.map((e) => `<li>${esc(String(e))}</li>`).join('')}
        </ul>
      </div>`);
  }
  if (d.valid === false && !changes.length) {
    return parts.join('');
  }
  parts.push(`<div class="panel panel-pad">
      <div data-s="display:flex;flex-wrap:wrap;gap:8px;align-items:center;margin-bottom:10px">
        <span class="badge ok">${esc(tr("新建"))} ${sm.create}</span>
        <span class="badge warn">${esc(tr("更新"))} ${sm.update}</span>
        <span class="badge crit">${esc(tr("删除"))} ${sm.delete}</span>
        <span class="badge mute">${esc(tr("无变更"))} ${sm.noop}</span>
      </div>`);
  if (sm.changes === 0) {
    parts.push(`<div class="strong" data-s="margin-bottom:10px">${esc(tr("当前配置与声明一致，无待应用的变更。"))}</div>`);
  }
  if (changes.length) {
    parts.push(`<div class="table-wrap">
        <table class="gitops-table" data-s="min-width:640px">
          <thead><tr>
            <th>${esc(tr("资源类型"))}</th>
            <th>${esc(tr("资源 ID"))}</th>
            <th>${esc(tr("动作"))}</th>
            <th>${esc(tr("变更字段 / 说明"))}</th>
          </tr></thead>
          <tbody>
            ${changes.map((c) => {
              // 变更列只展示字段名（服务端 summary 字段保留给 API 调用方，界面按动作本地化，
              // 避免英文界面里混入服务端中文摘要）。
              let fields = Array.isArray(c.fields) && c.fields.length ? c.fields.join(', ') : '';
              if (!fields) fields = c.action === 'delete' ? tr("未在声明中（prune）") : '—';
              return `<tr>
                <td>${esc(kindLabel(c.kind))}</td>
                <td class="mono" data-s="font-size:11.5px;word-break:break-all">${esc(String(c.id == null ? '' : c.id))}</td>
                <td><span class="badge ${actionBadgeClass(c.action)}">${esc(actionLabel(c.action))}</span></td>
                <td data-s="font-size:12px;word-break:break-word">${esc(String(fields))}</td>
              </tr>`;
            }).join('')}
          </tbody>
        </table>
      </div>`);
  }
  parts.push('</div>');
  return parts.join('');
}

function renderEmptyResult() {
  const box = $('#gitopsResult');
  if (!box) return;
  box.innerHTML = `<div class="panel panel-pad"><div class="empty">${esc(tr("预演或应用后，这里会显示校验结果与资源级变更。"))}</div></div>`;
}

function showResult(data, mode) {
  const box = $('#gitopsResult');
  if (!box) return;
  const d = data && typeof data === 'object' ? data : {};
  const valid = d.valid === true;
  let heading = tr("预演结果");
  if (mode === 'plan-invalid') heading = tr("校验失败");
  if (mode === 'apply') heading = valid ? tr("应用结果") : tr("应用失败");
  box.innerHTML = buildResultHTML(d, heading);
}

/* ---------------- 导出 / 载入 ---------------- */

async function loadCurrent({ download = false, silent = false } = {}) {
  setDocState(tr("正在载入当前配置…"));
  const res = await gitopsRequest('/api/admin/gitops/export');
  if (!res.ok || typeof res.text !== 'string' || !res.text) {
    setDocState(tr("未载入：可粘贴或上传 JSON"));
    if (!silent) toast(tr("导出失败，请稍后重试"), 'err');
    return false;
  }
  baseline = res.text;
  loadedOnce = true;
  setDraft(res.text, download ? tr("已导出当前配置") : tr("已载入当前配置"));
  renderEmptyResult();
  if (download) {
    triggerDownload(res.text, 'rollcall-config.json');
    toast(tr("已导出当前配置"));
  }
  return true;
}

/* ---------------- 视图 ---------------- */

export async function viewGitops() {
  if (!document.querySelector('#gitopsDoc')) {
    // 首次进入（或从其他页面切回）：渲染完整页面；draft 保留上次编辑内容。
    document.querySelector('#view').innerHTML = `
      <section class="section">
        <div class="section-head">
          <h2 class="section-title">${esc(tr("声明式配置（GitOps）"))}</h2>
          <div class="section-actions"><span class="section-meta">${esc(tr("导出当前配置 → 编辑 JSON → 预演 → 应用"))}</span></div>
        </div>
        <div class="panel panel-pad">
          <p class="modal-sub" data-s="margin-top:0">${esc(tr("以导出为模板：先导出当前配置，再编辑或接入版本库；配置是单文件 JSON，不使用 YAML。"))}</p>
          <ul data-s="margin:0;padding-left:20px;display:flex;flex-direction:column;gap:6px;font-size:12px;line-height:1.7;color:var(--fg-2)">
            <li>${esc(tr("预演（Plan）只比对差异、不写入；应用（Apply）先完整校验全部资源，任一错误都不会产生任何变更。"))}</li>
            <li>${esc(tr("敏感字段（请求头值、请求体、SNMP 团体字、含用户名的 URL、状态页令牌）导出时统一显示为 ${KEEP}；应用时可用 ${KEEP} 保留现值，或用 env:变量名 从服务端环境变量读取，其他字面量会被拒绝。"))}</li>
            <li>${esc(tr("节点只更新已有记录，GitOps 不会创建或删除节点；新增机器请先在节点页完成接入。"))}</li>
            <li>${esc(tr("默认不删除未声明的资源；只有文档声明 prune:true 且显式列出 resources.services / resources.rules / resources.statusPages.extra 时，才会删除其中未列出的项（节点与主状态页永不被删除）。"))}</li>
            <li>${esc(tr("写接口仅管理员可用，不纳入公开 v1 API 与 OpenAPI。"))}</li>
          </ul>
          <details data-s="margin-top:10px">
            <summary data-s="cursor:pointer;font-size:12px;color:var(--fg-2)">${esc(tr("JSON 结构与接口"))}</summary>
            <ul data-s="margin:8px 0 0;padding-left:20px;display:flex;flex-direction:column;gap:5px;font-size:11.5px;line-height:1.65;color:var(--fg-3)">
              <li>${esc(tr("GET /api/admin/gitops/export：导出当前配置（attachment，已脱敏）。"))}</li>
              <li>${esc(tr("POST /api/admin/gitops/plan：预演差异；POST /api/admin/gitops/apply：应用（?dryRun=1 等价预演）。"))}</li>
              <li>${esc(tr("顶层字段：apiVersion（rollcall/v1）、kind（Config）、resources、prune；resources 支持 nodes / services / rules / statusPages（main 与 extra）。"))}</li>
              <li>${esc(tr("nodes 只接受台账元数据；services 是完整 Service（含 assertions / steps）；rules 是完整 AlertRule；statusPages.extra 元素是顶层 slug + StatusPage 字段。"))}</li>
              <li>${esc(tr("statusPages 是完整声明：未写字段回落产品默认值（enabled 默认 true、token 省略等于清空）；services / rules 省略 enabled 视为启用；announcement.updatedAt 由服务端维护、不参与导出。"))}</li>
              <li>${esc(tr("未知字段一律拒绝，请求体上限 1 MiB。"))}</li>
            </ul>
          </details>
        </div>
      </section>
      <section class="section">
        <div class="section-head">
          <h2 class="section-title">${esc(tr("配置文档"))}</h2>
          <div class="section-actions"><span class="section-meta" id="gitopsDocState" aria-live="polite"></span></div>
        </div>
        <div class="panel panel-pad">
          <div class="toolbar" data-s="margin-bottom:10px">
            <button class="btn" type="button" id="gitopsExportBtn">${esc(tr("导出当前配置"))}</button>
            <button class="btn" type="button" id="gitopsReloadBtn">${esc(tr("重新载入当前配置"))}</button>
          </div>
          <div class="field" data-s="margin-bottom:10px">
            <label class="field-label" for="gitopsFile">${esc(tr("上传 JSON 文件"))}</label>
            <input type="file" id="gitopsFile" accept=".json,application/json">
            <span class="field-hint">${esc(tr("选择本地 JSON 文件会替换下方文本域内容；文件大小上限 1 MiB。"))}</span>
          </div>
          <div class="field">
            <label class="field-label" for="gitopsDoc">${esc(tr("配置 JSON（apiVersion: rollcall/v1，kind: Config）"))}</label>
            <textarea id="gitopsDoc" class="mono" rows="18" spellcheck="false" autocomplete="off" autocapitalize="off" wrap="off" aria-describedby="gitopsHint" data-s="min-height:380px;font-size:12px;line-height:1.55;white-space:pre;tab-size:2"></textarea>
            <span class="field-hint" id="gitopsHint">${esc(tr("文本域内容即请求体。以导出为模板编辑；保存到 Git 前请确认敏感字段只使用 ${KEEP} 或 env: 引用。"))}</span>
          </div>
          <div class="form-actions" data-s="justify-content:flex-start;margin-top:12px">
            <button class="btn primary" type="button" id="gitopsPlanBtn">${esc(tr("预演变更（Dry Run）"))}</button>
            <button class="btn danger" type="button" id="gitopsApplyBtn" disabled>${esc(tr("应用配置"))}</button>
            <span class="field-hint" id="gitopsApplyHint"></span>
          </div>
        </div>
      </section>
      <section class="section" aria-live="polite">
        <div id="gitopsResult"></div>
      </section>`;

    const ta = $('#gitopsDoc');
    if (ta) ta.value = draft;
    renderEmptyResult();

    if (ta) {
      ta.addEventListener('input', () => { draft = String(ta.value || ''); syncApplyGate(); });
    }

    const exportBtn = $('#gitopsExportBtn');
    if (exportBtn) exportBtn.onclick = () => withBusy(exportBtn, async () => {
      await loadCurrent({ download: true });
    });

    const reloadBtn = $('#gitopsReloadBtn');
    if (reloadBtn) reloadBtn.onclick = () => withBusy(reloadBtn, async () => {
      const cur = currentText();
      if (cur && cur !== baseline) {
        const ok = await modalConfirm(tr("重新载入当前配置"), tr("将丢弃文本域中尚未应用的修改，并重新载入服务端当前配置。"), { okText: tr("重新载入") });
        if (!ok) return;
      }
      await loadCurrent({});
    });

    const fileInput = $('#gitopsFile');
    if (fileInput) fileInput.onchange = async () => {
      const file = fileInput.files && fileInput.files[0];
      if (!file) return;
      if (file.size > MAX_DOC_BYTES) {
        toast(tr("文件超过 1 MiB 上限"), 'err');
        fileInput.value = '';
        return;
      }
      try {
        const text = await file.text();
        baseline = text;
        loadedOnce = true;
        setDraft(text, `${tr("已载入文件：")}${file.name}`);
        renderEmptyResult();
        toast(tr("已载入文件"));
      } catch (_) {
        toast(tr("无法读取文件"), 'err');
      }
      fileInput.value = '';
    };

    const planBtn = $('#gitopsPlanBtn');
    if (planBtn) planBtn.onclick = () => withBusy(planBtn, async () => {
      const text = currentText();
      if (!String(text).trim()) { toast(tr("请先粘贴或上传配置 JSON"), 'err'); return; }
      const res = await gitopsRequest('/api/admin/gitops/plan', { method: 'POST', body: text });
      const d = res.data || {};
      const sm = summaryCounts(d.summary);
      const ok = res.ok && d.valid === true;
      plannedText = ok ? text : '';
      syncApplyGate();
      showResult(d, ok ? 'plan' : 'plan-invalid');
      if (!ok) {
        toast(tr("配置校验失败，请修正错误"), 'err');
      } else if (sm.changes === 0) {
        toast(tr("预演完成：当前配置已一致"));
      } else {
        toast(tr("预演完成，发现待应用变更"));
      }
    });

    const applyBtn = $('#gitopsApplyBtn');
    if (applyBtn) applyBtn.onclick = () => withBusy(applyBtn, async () => {
      try {
      const text = currentText();
      if (!String(text).trim()) { toast(tr("请先粘贴或上传配置 JSON"), 'err'); return; }
      // 先预演拿到最新差异，再用确认弹窗展示摘要（避免拿过期/未校验的文档直接应用）。
      const pre = await gitopsRequest('/api/admin/gitops/plan', { method: 'POST', body: text });
      const preData = pre.data || {};
      if (!pre.ok || preData.valid !== true) {
        showResult(preData, 'apply');
        toast(tr("配置校验失败，未应用任何变更"), 'err');
        return;
      }
      const sm = summaryCounts(preData.summary);
      if (sm.changes === 0) {
        showResult(preData, 'apply');
        toast(tr("当前配置与声明一致，无需应用"));
        return;
      }
      const lines = [
        tr("将应用以下变更："),
        `${tr("新建")} ${sm.create} · ${tr("更新")} ${sm.update} · ${tr("删除")} ${sm.delete} · ${tr("无变更")} ${sm.noop}`,
      ];
      if (sm.delete > 0) lines.push(tr("注意：prune 已开启，未在文档中声明的资源将被删除，此操作不可撤销。"));
      lines.push(tr("确认继续？"));
      const confirmed = await modalConfirm(tr("应用声明式配置"), lines.join('\n'), { danger: true, okText: tr("应用配置") });
      if (!confirmed) return;
      const res = await gitopsRequest('/api/admin/gitops/apply', { method: 'POST', body: text });
      const d = res.data || {};
      showResult(d, 'apply');
      const errs = Array.isArray(d.errors) ? d.errors : [];
      if (d.applied === true) {
        if (errs.length) toast(tr("配置已写入内存，但保存快照失败"), 'err');
        else toast(tr("配置已应用"));
        // 应用成功后同步一次基线（不覆盖文本域），供「重新载入」判断是否有未应用的修改。
        const fresh = await gitopsRequest('/api/admin/gitops/export');
        if (fresh.ok && typeof fresh.text === 'string') baseline = fresh.text;
      } else if (d.valid === false) {
        toast(tr("配置校验失败，未应用任何变更"), 'err');
      } else {
        toast(tr("应用失败，请查看错误信息"), 'err');
      }
      } finally {
        plannedText = '';
        syncApplyGate();
      }
    });

    // 首次进入自动载入服务端配置作为编辑起点；之后路由切换保留草稿。
    if (!draft && !loadedOnce) {
      loadCurrent({ silent: true });
    } else if (draft) {
      setDocState(tr("已恢复上次编辑的内容"));
    } else {
      setDocState(tr("未载入：可粘贴或上传 JSON"));
    }
    syncApplyGate();
  } else {
    // 同页面重复调用（例如 render 重入）：只刷新状态提示，避免重建 DOM 丢失输入。
    renderEmptyResult();
    if (draft) setDocState(tr("已恢复上次编辑的内容"));
  }
}
