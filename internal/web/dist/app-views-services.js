import { tr } from './app-i18n.js';
/* Rollcall 管理台模块：服务探测与同目标对比
 * 零构建链（go:embed 直接分发）。原生 ES 模块：index.html 仅加载入口 /app.js，其余模块通过显式 import 声明依赖。
 */

import { $, $$, api, emptyForSearch, emptyStateHTML, esc, isAdminRole, matchesSearch, sectionActions, setBusy, sparkline, state, withBusy } from './app-core.js';
import { adminApi, checkbox, field, formData, selectField, toast } from './app-admin.js';
import { modalConfirm, openDialog } from './app-statuspage.js';

function serviceCompareSection(data) {
  if (!data) return '';
  const groups = data.groups || [];
  const note = data.note || tr("所有探测均由控制服务器发起。");
  let body;
  if (!groups.length) {
    const singles = Number(data.singles || 0);
    const hint = singles > 0
      ? `${tr("当前 ")}${singles}${tr(" 个目标只有一条探测。为同一主机配置多条探测（例如 HTTPS + TCP）后，这里会并排展示。")}`
      : tr("为同一主机配置多条探测（例如 HTTPS + TCP）后，这里会并排展示。");
    body = emptyStateHTML(tr("还没有可并排的目标"), { hint });
  } else {
    body = `${tr("<div class=\"table-wrap\"><table class=\"services-table svc-compare-table\">\n      <thead><tr><th>探测</th><th>归属节点</th><th>类型</th><th>目标</th><th>状态</th>\n        <th class=\"num\" title=\"最近一次探测的往返延迟\">延迟</th><th class=\"num\" title=\"ICMP 探测的丢包率与延迟抖动\">丢包 / 抖动</th><th class=\"num\" title=\"HTTPS/TLS 目标的证书剩余天数，或 domain 探测的域名剩余天数\">证书 / 域名</th><th class=\"num\" title=\"最近 24 小时探测成功率\">24 小时可用率</th></tr></thead>\n      <tbody>")}${groups.map(serviceCompareGroupHTML).join('')}</tbody>
    </table></div>`;
  }
  return `${tr("<section class=\"section\">\n    <div class=\"section-head\">\n      <h2 class=\"section-title\">同目标并排</h2>\n      ")}${sectionActions(`${groups.length}${tr(" 组 · 同一主机的多条探测")}`)}
    </div>
    <p class="section-note">${esc(note)}</p>
    ${body}
  </section>`;
}

function serviceCompareGroupHTML(g) {
  const verdicts = {
    up: ['ok', tr("全部正常")],
    partial: ['warn', tr("部分异常")],
    down: ['crit', tr("全部失败")],
    unknown: ['mute', tr("暂无数据")],
    disabled: ['mute', tr("全部停用")],
  };
  const [tone, label] = verdicts[g.verdict] || ['mute', g.verdict];
  const counts = !g.enabled
    ? `${tr("共 ")}${g.total}${tr(" 条探测")}`
    : g.probed
      ? `${g.failing}/${g.probed}${tr(" 条失败 · 共 ")}${g.total}${tr(" 条探测")}`
      : `${tr("等待首次探测 · 共 ")}${g.total}${tr(" 条探测")}`;
  const head = `<tr class="svc-group-row"><td colspan="9">
    <span class="mono strong">${esc(g.host)}</span>
    <span class="badge ${tone}">${esc(label)}</span>
    <span class="svc-group-meta">${counts}</span>
  </td></tr>`;
  return head + (g.services || []).map((s) => {
    const enabled = s.enabled !== false;
    let status;
    if (!enabled) status = tr("<span class=\"badge mute\">已停用</span>");
    else if (!s.has) status = tr("<span class=\"badge mute\">无数据</span>");
    else status = `<span class="dot ${s.ok ? 'ok' : 'crit'}"></span>${s.ok ? tr("正常") : tr("失败")}`;
    const dv = s.type === 'domain' ? s.domainDays : s.certDays;
    const critAt = s.type === 'domain' ? 7 : 14;
    const cert = dv === 0
      ? tr("<span class=\"badge crit\">已过期</span>")
      : dv > 0
        ? `<span class="badge ${dv <= critAt ? 'crit' : dv <= 30 ? 'warn' : 'mute'}">${dv}${tr(" 天</span>")}`
        : '—';
    const loss = Number(s.lossPct || 0);
    const jitter = Number(s.jitterMs || 0);
    const up = Number(s.uptime || 0);
    const node = s.nodeId ? esc(s.nodeName || s.nodeId) : tr("<span class=\"text-faint\">未关联</span>");
    const upCell = s.has || up > 0
      ? `<span class="badge ${up >= 99 ? 'ok' : up >= 95 ? 'warn' : 'crit'}">${up.toFixed(1)}%</span>`
      : '—';
    return `<tr>
      <td class="strong" title="${esc(s.name)}">${esc(s.name)}</td>
      <td>${node}</td>
      <td><span class="badge mute">${esc(String(s.type || '').toUpperCase())}</span></td>
      <td class="mono target-cell" title="${esc(s.target)}">${esc(s.target)}</td>
      <td>${status}</td>
      <td class="num mono">${s.has && s.latencyMs ? s.latencyMs + 'ms' : '—'}</td>
      <td class="num mono cell-compact">${loss > 0 ? `<span class="${loss >= 10 ? 'text-crit' : 'text-warn'}">${loss.toFixed(1)}%</span>` : '0%'} / ${jitter ? jitter.toFixed(0) + 'ms' : '—'}</td>
      <td class="num">${cert}</td>
      <td class="num">${upCell}</td>
    </tr>`;
  }).join('');
}

export async function viewServices() {
  // 角色分层：新增 / 编辑 / 停用 / 删除 / 立即检测均为管理动作（管理员 / 主账号）。
  const canManage = isAdminRole();
  const [svcs, nodes, svcCompare, vantages] = await Promise.all([
    api('/api/services'),
    api('/api/nodes').catch(() => []),
    api('/api/services/compare').catch(() => null),
    adminApi('/api/admin/vantages').catch(() => null),
  ]);
  const vSummary = (vantages && vantages.summary) || {};
  state.data.nodes = nodes;
  const list = svcs.filter((s) => matchesSearch([s.name, s.target, s.type, s.enabled === false ? tr("已停用") : '']));
  $('#view').innerHTML = `${tr("\n    <section class=\"section\">\n      <div class=\"section-head\">\n        <h2 class=\"section-title\">服务探测</h2>\n        ")}${sectionActions(`${list.length}/${svcs.length}${tr(" 个目标 · 由服务端主动探测")}`, canManage && svcs.length ? tr("<button class=\"btn sm primary\" id=\"svcAdd\">＋ 新增探测</button>") : '')}${tr("\n      </div>\n      <div class=\"table-wrap\"><table class=\"services-table\" data-page-size=\"10\">\n        <thead><tr><th>状态</th><th>名称</th><th>类型</th><th>目标</th>\n          <th class=\"num\" title=\"最近一次探测的往返延迟\">延迟</th><th class=\"num\" title=\"ICMP 探测的丢包率与延迟抖动\">丢包 / 抖动</th><th class=\"num\" title=\"HTTPS/TLS 目标的证书剩余天数，或 domain 探测的域名剩余天数\">证书 / 域名</th><th class=\"num\" title=\"最近 24 小时探测成功率\">24 小时可用率</th><th>最近 2 小时</th>\n          <th title=\"由独立部署的多视角探测 worker 从其他网络位置上报的结果（与左侧「状态」列的服务端视角不同）\">外部视角</th>")}${canManage ? tr("<th class=\"num\">操作</th>") : ''}</tr></thead>
        <tbody>${list.map((s) => {
          const spark = (s.spark || []).slice(-120).map((p) => p[1]);
          const up = s.uptime || 0;
          const cd = s.type === 'domain' ? s.domainDays : s.certDays;
          const critAt = s.type === 'domain' ? 7 : 14;
          const enabled = s.enabled !== false;
          const certCell = cd === 0
            ? tr("<span class=\"badge crit\">已过期</span>")
            : cd > 0
              ? `<span class="badge ${cd <= critAt ? 'crit' : cd <= 30 ? 'warn' : 'mute'}">${cd}${tr(" 天</span>")}`
              : '—';
          const loss = Number(s.lossPct || 0);
          const jitter = Number(s.jitterMs || 0);
          const vs = vSummary[s.id];
          const vCell = vs && vs.total > 0
            ? `<span class="badge ${vs.down === 0 ? 'ok' : vs.ok > 0 ? 'warn' : 'crit'}" title="${esc((vs.results || []).map((r) => (r.workerName || r.workerId) + '：' + (r.ok ? tr("可达 ") + (r.latencyMs || 0) + 'ms' : tr("失败"))).join('；'))}">${vs.ok}/${vs.total}${vs.down === 0 ? tr(" 可达") : tr(" 异常")}</span>`
            : tr("<span class=\"state-text\" title=\"尚无外部 worker 上报该服务结果\">—</span>");
          return `<tr>
            <td><span class="dot ${!enabled ? 'off' : s.ok ? 'ok' : 'crit'}"></span>${enabled ? '' : tr(" <span class=\"badge mute\">已停用</span>")}</td>
            <td class="strong" title="${esc(s.name)}">${esc(s.name)}</td>
            <td><span class="badge mute">${esc(s.type.toUpperCase())}</span></td>
            <td class="mono target-cell" title="${esc(s.target)}">${esc(s.target)}</td>
            <td class="num mono">${s.latencyMs ? s.latencyMs + 'ms' : '—'}</td>
            <td class="num mono cell-compact">${loss > 0 ? `<span class="${loss >= 10 ? 'text-crit' : 'text-warn'}">${loss.toFixed(1)}%</span>` : '0%'} / ${jitter ? jitter.toFixed(0) + 'ms' : '—'}</td>
            <td class="num">${certCell}</td>
            <td class="num"><span class="badge ${up >= 99 ? 'ok' : up >= 95 ? 'warn' : 'crit'}">${up.toFixed(1)}%</span></td>
            <td class="spark-cell"><div class="spark-box">${sparkline(spark, s.ok ? 'var(--ok)' : 'var(--crit)', 22)}</div></td>
            <td>${vCell}</td>
            ${canManage ? `<td class="num"><div class="row-actions">
              <button class="btn tiny" data-svc-test="${esc(s.id)}${tr("\">检测</button>\n              <button class=\"btn tiny\" data-svc-edit=\"")}${esc(s.id)}${tr("\">编辑</button>\n              <label class=\"switch\"><input type=\"checkbox\" data-svc-toggle=\"")}${esc(s.id)}\"${enabled ? ' checked' : ''} aria-label=\"${enabled ? tr("停用") : tr("启用")}\"><span></span></label>
              <button class="btn tiny" data-svc-del="${esc(s.id)}${tr("\">删除</button>\n            </div></td>")}` : ''}
          </tr>`;
        }).join('') || `<tr><td colspan="${canManage ? 11 : 10}" class="cell-empty">${state.search
          ? emptyForSearch(tr("服务"))
          : emptyStateHTML(tr("还没有探测目标"), {
            hint: canManage ? tr("添加 HTTP / TCP / DNS / ICMP 目标后，系统会按间隔主动探测可用性、延迟与证书到期。") : tr("暂无数据，等待管理员添加探测目标。"),
            action: canManage ? tr("<button class=\"btn sm\" type=\"button\" id=\"emptyAddSvc\">＋ 新增探测</button>") : '',
          })}</td></tr>`}</tbody>
      </table></div>
    </section>
    ${serviceCompareSection(svcCompare)}`;

  const svcAddBtn = $('#svcAdd');
  if (svcAddBtn) svcAddBtn.onclick = () => openServiceDialog(null, nodes);
  const emptyAddSvc = $('#emptyAddSvc');
  if (emptyAddSvc) emptyAddSvc.onclick = () => openServiceDialog(null, nodes);
  $$('[data-svc-test]').forEach((b) => {
    b.onclick = () => {
      const svc = svcs.find((x) => x.id === b.dataset.svcTest);
      if (svc) testServiceNow(svc, b);
    };
  });
  $$('[data-svc-edit]').forEach((b) => {
    b.onclick = () => {
      const svc = svcs.find((x) => x.id === b.dataset.svcEdit);
      if (svc) openServiceDialog(svc, nodes);
    };
  });
  $$('[data-svc-toggle]').forEach((b) => {
    // 启停用开关表达即时状态：切换后立即提交，失败回滚到原状态。
    b.onchange = async () => {
      const svc = svcs.find((x) => x.id === b.dataset.svcToggle);
      if (!svc) return;
      const wasEnabled = svc.enabled !== false;
      setBusy(b, true);
      try {
        await adminApi('/api/admin/services/' + encodeURIComponent(svc.id), {
          method: 'PUT',
          body: JSON.stringify({
            name: svc.name, type: svc.type, target: svc.target,
            interval: svc.interval, nodeId: svc.nodeId || '', enabled: !wasEnabled,
          }),
        });
        toast(!wasEnabled ? tr("探测已启用") : tr("探测已停用"));
        viewServices();
      } catch (e) {
        b.checked = wasEnabled;
        toast(tr("操作失败：") + e.message, 'err');
        setBusy(b, false);
      }
    };
  });
  $$('[data-svc-del]').forEach((b) => {
    b.onclick = async () => {
      if (!(await modalConfirm(tr("删除探测目标"), tr("确认删除该探测目标？其历史探测数据会一并删除。"),
        { okText: tr("删除") }))) return;
      setBusy(b, true);
      try {
        await adminApi('/api/admin/services/' + encodeURIComponent(b.dataset.svcDel), { method: 'DELETE' });
        toast(tr("探测目标已删除"));
        viewServices();
      } catch (e) {
        toast(tr("删除失败：") + e.message, 'err');
        setBusy(b, false);
      }
    };
  });
}

// openServiceDialog 新增或编辑探测目标。后端用 PUT 更新，保留探测历史。
async function testServiceNow(svc, btn) {
  await withBusy(btn, async () => {
    try {
      const r = await adminApi('/api/admin/services/' + encodeURIComponent(svc.id) + '/test', { method: 'POST' });
      // 多步流程：检测结果带 steps 摘要，用弹窗展示每一步的状态/耗时/失败原因
      // （成功与失败都展示，避免长流程只显示一条 toast 看不出卡在哪一步）。
      if (Array.isArray(r.steps) && r.steps.length) {
        showServiceTestResult(svc, r);
        return;
      }
      if (!r.ok) {
        toast(`${svc.name}${tr(" 检测失败：")}${r.detail || tr("目标不可达")}`, 'err');
        return;
      }
      const bits = [tr("连通正常")];
      if (r.latencyMs) bits.push(r.latencyMs + ' ms');
      if (r.status) bits.push('HTTP ' + r.status);
      if (r.certDays >= 0) bits.push(r.certDays === 0 ? tr("证书已过期") : tr("证书 ") + r.certDays + tr(" 天"));
      if (r.certIssuer) bits.push(r.certIssuer);
      if (r.domainDays >= 0) bits.push(r.domainDays === 0 ? tr("域名已过期") : tr("域名 ") + r.domainDays + tr(" 天"));
      if (r.domainRegistrar) bits.push(r.domainRegistrar);
      toast(`${svc.name}：${bits.join(' · ')}`);
    } catch (e) {
      toast(tr("检测失败：") + e.message, 'err');
    }
  });
}

/* ---------------- 断言数组 v2 / 多步流程编辑器（v1.81.0） ----------------
   不引入构建链：行由原生 DOM 动态增删，提交时从 DOM 收集为 JSON。
   旧断言字段仍保留在表单中并与 assertions 同时生效（AND），不做隐式迁移；
   多步模式下顶层单请求字段不执行，由后端保证，界面在流程标题下方给出提示。 */

const ASSERTION_TYPE_META = {
  status: { label: tr("状态码 status"), ops: ['in'], target: false, valuePlaceholder: tr("200 或 200-299,301") },
  maxMs: { label: tr("耗时 maxMs"), ops: ['lte'], target: false, valuePlaceholder: tr("例如 2000（毫秒）") },
  keyword: { label: tr("正文关键字 keyword"), ops: ['contains', 'not_contains', 'regex', 'not_regex'], target: false, valuePlaceholder: tr("关键字或正则表达式") },
  json: { label: tr("JSON 路径 json"), ops: ['exists', 'not_exists', 'equals', 'not_equals', 'contains', 'not_contains', 'regex', 'not_regex'], target: true, targetPlaceholder: tr("data.ok 或 items.0.status"), valuePlaceholder: tr("期望值（留空只判断是否存在）") },
  header: { label: tr("响应头 header"), ops: ['exists', 'not_exists', 'equals', 'not_equals', 'contains', 'not_contains', 'regex', 'not_regex'], target: true, targetPlaceholder: tr("例如 Content-Type"), valuePlaceholder: tr("期望值（留空只判断是否存在）") },
};

const EXTRACT_KINDS = [
  { v: 'json', label: tr("JSON 路径"), placeholder: tr("例如 data.token"), needsArg: true },
  { v: 'header', label: tr("响应头"), placeholder: tr("例如 X-Session"), needsArg: true },
  { v: 'regex', label: tr("正则（取第 1 个捕获组）"), placeholder: tr("例如 token=([A-Za-z0-9-]+)"), needsArg: true },
  { v: 'status', label: tr("HTTP 状态码"), needsArg: false },
  { v: 'body', label: tr("响应体"), needsArg: false },
];

function defaultAssertOp(type, value = '') {
  if (type === 'status') return 'in';
  if (type === 'maxMs') return 'lte';
  if (type === 'keyword') return 'contains';
  if (type === 'json') return value ? 'equals' : 'exists';
  return value ? 'contains' : 'exists';
}

function assertionRowHTML(a = {}) {
  const type = ASSERTION_TYPE_META[a.type] ? a.type : 'status';
  const meta = ASSERTION_TYPE_META[type];
  const value = a.value || '';
  const target = meta.target ? (a.target || '') : '';
  const current = meta.ops.includes(a.op) ? a.op : defaultAssertOp(type, value);
  return `<div data-assert-row data-s="display:flex;flex-wrap:wrap;gap:6px;align-items:flex-end;margin-bottom:6px">
    <label class="field" data-s="flex:0 0 130px">
      <span class="field-label">${esc(tr("类型"))}</span>
      <select data-af="type">${Object.entries(ASSERTION_TYPE_META).map(([k, v]) => `<option value="${k}"${k === type ? ' selected' : ''}>${esc(v.label)}</option>`).join('')}</select>
    </label>
    <label class="field" data-s="flex:0 0 112px">
      <span class="field-label">${esc(tr("操作符"))}</span>
      <select data-af="op">${meta.ops.map((op) => `<option value="${op}"${op === current ? ' selected' : ''}>${esc(op)}</option>`).join('')}</select>
    </label>
    <label class="field" data-af-target data-s="flex:1 1 150px;${meta.target ? '' : 'display:none'}">
      <span class="field-label">${esc(tr("目标"))}</span>
      <input type="text" data-af="target" value="${esc(target)}" maxlength="256" placeholder="${esc(meta.target ? meta.targetPlaceholder : '')}" autocomplete="off">
    </label>
    <label class="field" data-s="flex:1 1 150px">
      <span class="field-label">${esc(tr("期望值"))}</span>
      <input type="text" data-af="value" value="${esc(value)}" maxlength="256" placeholder="${esc(meta.valuePlaceholder)}" autocomplete="off">
    </label>
    <label class="check inline" data-s="margin-bottom:7px" title="${esc(tr("仅影响文本比较与正则匹配"))}">
      <input type="checkbox" data-af="ignoreCase"${a.ignoreCase === true ? ' checked' : ''}><span>${esc(tr("忽略大小写"))}</span>
    </label>
    <button type="button" class="btn tiny" data-assert-remove data-s="margin-bottom:4px">${esc(tr("删除"))}</button>
  </div>`;
}

function syncAssertionRow(row, typeChanged = false) {
  const typeSel = row.querySelector('[data-af=type]');
  const opSel = row.querySelector('[data-af=op]');
  const valueInput = row.querySelector('[data-af=value]');
  const targetWrap = row.querySelector('[data-af-target]');
  const targetInput = row.querySelector('[data-af=target]');
  const type = ASSERTION_TYPE_META[typeSel.value] ? typeSel.value : 'status';
  const meta = ASSERTION_TYPE_META[type];
  const value = valueInput.value.trim();
  const current = opSel.value;
  let next = meta.ops.includes(current) ? current : defaultAssertOp(type, value);
  if (typeChanged) next = defaultAssertOp(type, value);
  opSel.innerHTML = meta.ops.map((op) => `<option value="${op}"${op === next ? ' selected' : ''}>${esc(op)}</option>`).join('');
  opSel.value = next;
  targetWrap.style.display = meta.target ? '' : 'none';
  if (!meta.target) targetInput.value = '';
  targetInput.placeholder = meta.target ? meta.targetPlaceholder : '';
  valueInput.placeholder = meta.valuePlaceholder;
}

// 期望值变化时自动在 exists 与“带值比较”之间切换默认操作符，
// 避免用户填了值却停留在 exists（后端会以“exists 不能填写 value”拒绝）。
function syncAssertionValue(row) {
  const type = row.querySelector('[data-af=type]').value;
  if (type !== 'json' && type !== 'header') return;
  const valueInput = row.querySelector('[data-af=value]');
  const opSel = row.querySelector('[data-af=op]');
  const nonEmpty = !!valueInput.value.trim();
  if (nonEmpty && opSel.value === 'exists') opSel.value = type === 'json' ? 'equals' : 'contains';
  else if (!nonEmpty && (opSel.value === 'equals' || opSel.value === 'contains')) opSel.value = 'exists';
}

function collectAssertions(container) {
  if (!container) return [];
  const out = [];
  container.querySelectorAll('[data-assert-row]').forEach((row) => {
    const type = row.querySelector('[data-af=type]').value;
    const meta = ASSERTION_TYPE_META[type] || ASSERTION_TYPE_META.status;
    const value = row.querySelector('[data-af=value]').value.trim();
    const op = row.querySelector('[data-af=op]').value || defaultAssertOp(type, value);
    const a = { type, op, value };
    if (meta.target) {
      const target = row.querySelector('[data-af=target]').value.trim();
      if (target) a.target = target;
    }
    if (row.querySelector('[data-af=ignoreCase]').checked) a.ignoreCase = true;
    out.push(a);
  });
  return out;
}

function extractRowHTML(name = '', spec = 'status') {
  const raw = String(spec || '');
  let kind = 'status';
  let arg = '';
  for (const k of ['json', 'header', 'regex']) {
    if (raw.startsWith(k + ':')) { kind = k; arg = raw.slice(k.length + 1); break; }
  }
  if (raw === 'body') kind = 'body';
  const meta = EXTRACT_KINDS.find((k) => k.v === kind) || EXTRACT_KINDS[0];
  return `<div data-extract-row data-s="display:flex;flex-wrap:wrap;gap:6px;align-items:flex-end;margin-bottom:6px">
    <label class="field" data-s="flex:0 0 128px">
      <span class="field-label">${esc(tr("变量名"))}</span>
      <input type="text" data-ef="name" value="${esc(name)}" maxlength="32" placeholder="${esc(tr("例如 token"))}" autocomplete="off">
    </label>
    <label class="field" data-s="flex:0 0 154px">
      <span class="field-label">${esc(tr("提取方式"))}</span>
      <select data-ef="kind">${EXTRACT_KINDS.map((k) => `<option value="${k.v}"${k.v === kind ? ' selected' : ''}>${esc(k.label)}</option>`).join('')}</select>
    </label>
    <label class="field" data-ef-arg data-s="flex:1 1 160px;${meta.needsArg ? '' : 'display:none'}">
      <span class="field-label">${esc(tr("路径 / 头名 / 正则"))}</span>
      <input type="text" data-ef="arg" value="${esc(arg)}" maxlength="256" placeholder="${esc(meta.placeholder || '')}" autocomplete="off">
    </label>
    <button type="button" class="btn tiny" data-extract-remove data-s="margin-bottom:4px">${esc(tr("删除"))}</button>
  </div>`;
}

function syncExtractRow(row) {
  const kind = row.querySelector('[data-ef=kind]').value;
  const meta = EXTRACT_KINDS.find((k) => k.v === kind) || EXTRACT_KINDS[0];
  const wrap = row.querySelector('[data-ef-arg]');
  const input = row.querySelector('[data-ef=arg]');
  wrap.style.display = meta.needsArg ? '' : 'none';
  input.placeholder = meta.placeholder || '';
  if (!meta.needsArg) input.value = '';
}

function collectExtracts(container) {
  const out = {};
  let error = '';
  if (!container) return { extract: out, error };
  container.querySelectorAll('[data-extract-row]').forEach((row) => {
    const name = row.querySelector('[data-ef=name]').value.trim();
    const kind = row.querySelector('[data-ef=kind]').value;
    const arg = row.querySelector('[data-ef=arg]').value.trim();
    if (!name) {
      if (arg || (kind !== 'status' && kind !== 'body')) error = tr("提取变量需要填写变量名");
      return;
    }
    out[name] = (kind === 'status' || kind === 'body') ? kind : `${kind}:${arg}`;
  });
  return { extract: out, error };
}

function stepRowHTML(step = {}) {
  const method = String(step.method || 'GET').toUpperCase();
  const methods = ['GET', 'HEAD', 'POST', 'PUT', 'PATCH', 'DELETE', 'OPTIONS'];
  const headerLines = Object.entries(step.headers || {}).map(([k, v]) => `${k}: ${v}`).join('\n');
  const extractRows = Object.entries(step.extract || {}).map(([name, spec]) => extractRowHTML(name, spec)).join('');
  const assertRows = (step.assertions || []).map((a) => assertionRowHTML(a)).join('');
  return `<div data-step-row data-s="grid-column:1/-1;border:1px solid var(--line);border-radius:10px;padding:10px 12px;display:flex;flex-direction:column;gap:8px">
    <div data-s="display:flex;align-items:center;justify-content:space-between;gap:8px">
      <strong data-s="font-size:12.5px">${esc(tr("步骤"))} <span data-step-num></span></strong>
      <button type="button" class="btn tiny" data-step-remove>${esc(tr("删除步骤"))}</button>
    </div>
    <div data-s="display:flex;flex-wrap:wrap;gap:8px">
      <label class="field" data-s="flex:1 1 120px"><span class="field-label">${esc(tr("步骤名称（可选）"))}</span><input type="text" data-sf="name" value="${esc(step.name || '')}" maxlength="64" placeholder="${esc(tr("例如 登录"))}" autocomplete="off"></label>
      <label class="field" data-s="flex:0 0 104px"><span class="field-label">${esc(tr("请求方法"))}</span><select data-sf="method">${methods.map((m) => `<option value="${m}"${m === method ? ' selected' : ''}>${m}</option>`).join('')}</select></label>
      <label class="field" data-s="flex:2 1 220px"><span class="field-label">${esc(tr("步骤 URL"))}</span><input type="text" data-sf="url" value="${esc(step.url || '')}" maxlength="2048" placeholder="${esc(tr("例如 /api/login 或 https://example.com/api（相对路径基于 Target 解析）"))}" autocomplete="off"></label>
    </div>
    <div data-s="display:flex;flex-wrap:wrap;gap:8px">
      <label class="field" data-s="flex:1 1 210px"><span class="field-label">${esc(tr("步骤请求头（可选，每行一个 Name: value）"))}</span><textarea data-sf="headers" rows="2" placeholder="${esc(tr("值支持 {{变量}}，例如 Authorization: Bearer {{token}}"))}">${esc(headerLines)}</textarea></label>
      <label class="field" data-s="flex:1 1 210px"><span class="field-label">${esc(tr("步骤请求体（可选，≤4KB）"))}</span><textarea data-sf="body" rows="2" placeholder='{"token":"{{token}}"}'>${esc(step.body || '')}</textarea></label>
    </div>
    <label class="check inline"><input type="checkbox" data-sf="alwaysRun"${step.alwaysRun === true ? ' checked' : ''}><span>${esc(tr("失败后仍执行（alwaysRun，常用于清理/登出）"))}</span></label>
    <div data-step-extracts>
      <div data-s="display:flex;align-items:center;justify-content:space-between;gap:8px;margin-bottom:4px">
        <span class="field-label">${esc(tr("提取变量（可选，供后续步骤以 {{变量}} 使用）"))}</span>
        <button type="button" class="btn tiny" data-step-add-extract>${esc(tr("＋ 添加提取"))}</button>
      </div>
      <div data-extract-rows>${extractRows}</div>
    </div>
    <div data-step-assertions>
      <div data-s="display:flex;align-items:center;justify-content:space-between;gap:8px;margin-bottom:4px">
        <span class="field-label">${esc(tr("本步断言（断言 v2；留空仅要求状态码为 2xx / 401 / 403）"))}</span>
        <button type="button" class="btn tiny" data-step-add-assert>${esc(tr("＋ 添加断言"))}</button>
      </div>
      <div data-assert-rows>${assertRows}</div>
    </div>
  </div>`;
}

function renumberSteps(container) {
  if (!container) return;
  container.querySelectorAll('[data-step-row]').forEach((row, i) => {
    const n = row.querySelector('[data-step-num]');
    if (n) n.textContent = String(i + 1);
  });
}

function collectSteps(container) {
  const steps = [];
  if (!container) return { steps, error: '' };
  let error = '';
  container.querySelectorAll('[data-step-row]').forEach((row) => {
    const headers = {};
    let badHeader = false;
    (row.querySelector('[data-sf=headers]').value || '').split('\n').forEach((line) => {
      const t = line.trim();
      if (!t || t.startsWith('#')) return;
      const i = t.indexOf(':');
      if (i <= 0) { badHeader = true; return; }
      headers[t.slice(0, i).trim()] = t.slice(i + 1).trim();
    });
    if (badHeader) {
      if (!error) error = tr("步骤请求头格式应为 Name: value（每行一个）");
      return;
    }
    const ext = collectExtracts(row.querySelector('[data-step-extracts]'));
    if (ext.error && !error) error = ext.error;
    const step = {
      name: row.querySelector('[data-sf=name]').value.trim(),
      method: row.querySelector('[data-sf=method]').value,
      url: row.querySelector('[data-sf=url]').value.trim(),
      body: row.querySelector('[data-sf=body]').value || '',
      assertions: collectAssertions(row.querySelector('[data-step-assertions]')),
      extract: ext.extract,
    };
    if (Object.keys(headers).length) step.headers = headers;
    if (row.querySelector('[data-sf=alwaysRun]').checked) step.alwaysRun = true;
    steps.push(step);
  });
  return { steps, error };
}

function serviceTestResultBody(r) {
  const steps = Array.isArray(r.steps) ? r.steps : [];
  const rows = steps.map((s, i) => {
    const skipped = s.skipped === true;
    const ok = s.ok === true;
    const tone = skipped ? 'mute' : ok ? 'ok' : 'crit';
    const stateText = skipped ? tr("已跳过") : ok ? tr("通过") : tr("失败");
    const meta = [];
    if (s.status) meta.push(`HTTP ${s.status}`);
    if (s.latencyMs) meta.push(`${s.latencyMs} ms`);
    return `<div data-s="border:1px solid var(--line);border-radius:8px;padding:8px 10px;display:flex;flex-direction:column;gap:4px">
      <div data-s="display:flex;flex-wrap:wrap;align-items:center;gap:8px">
        <span class="badge ${tone}">${esc(stateText)}</span>
        <strong data-s="font-size:12.5px">${esc(s.name || `${tr("步骤")} ${i + 1}`)}</strong>
        ${meta.length ? `<span class="mono text-faint" data-s="font-size:11.5px">${esc(meta.join(' · '))}</span>` : ''}
      </div>
      ${s.detail ? `<div data-s="font-size:12px;color:var(--fg-2);word-break:break-word">${esc(s.detail)}</div>` : ''}
    </div>`;
  }).join('');
  const bits = [r.ok ? tr("流程通过") : tr("流程未通过")];
  if (r.status) bits.push(`HTTP ${r.status}`);
  if (r.latencyMs) bits.push(`${r.latencyMs} ms`);
  if (r.certDays >= 0) bits.push(r.certDays === 0 ? tr("证书已过期") : `${tr("证书")} ${r.certDays} ${tr("天")}`);
  if (r.certIssuer) bits.push(r.certIssuer);
  return `<p class="modal-sub">${esc(bits.join(' · '))}</p>
    ${r.detail ? `<p class="modal-text" data-s="margin:6px 0 8px;white-space:pre-wrap">${esc(r.detail)}</p>` : ''}
    <div data-s="display:flex;flex-direction:column;gap:6px;margin-top:8px">${rows}</div>
    <div class="form-actions"><button class="btn primary" type="button" data-close>${esc(tr("关闭"))}</button></div>`;
}

function showServiceTestResult(svc, r) {
  openDialog(`${svc.name} · ${tr("检测结果")}`, serviceTestResultBody(r), undefined, { wide: true });
}

function openServiceDialog(svc, nodes, after) {
  const editing = !!svc;
  const headersText = Object.entries(svc?.headers || {}).map(([k, v]) => `${k}: ${v}`).join('\n');
  const dnsFields = `<div data-svc-types="dns">${selectField(tr("DNS 记录类型"), 'dnsRecord', svc?.dnsRecord || 'auto', [{ v: 'auto', t: tr("自动（A + AAAA）") }, { v: 'a', t: 'A' }, { v: 'aaaa', t: 'AAAA' }, { v: 'cname', t: 'CNAME' }, { v: 'mx', t: 'MX' }, { v: 'txt', t: 'TXT' }, { v: 'ns', t: 'NS' }])}${field(tr("DNS 期望值（可选）"), 'dnsExpect', svc?.dnsExpect || '', { maxlength: 256, placeholder: tr("例如 93.184.216 或 mail.example.com"), hint: tr("解析结果需包含该值（IP / 域名 / TXT 片段）；留空只判断能否解析") })}</div>`;
  const tcpFields = `<div data-svc-types="tcp">${field(tr("TCP 发送文本（可选）"), 'tcpSend', svc?.tcpSend || '', { maxlength: 256, placeholder: tr("例如 PING\\r\\n"), hint: tr("连接后发送的内容，支持 \\r \\n 转义（≤256 字节）") })}${field(tr("TCP 期望响应（可选）"), 'tcpExpect', svc?.tcpExpect || '', { maxlength: 256, placeholder: tr("例如 SSH-2.0 或 220 "), hint: tr("连接后读取的 banner/响应需包含该文本（≤256 字节，最多等 3 秒）") })}</div>`;
  const ntpFields = `<div data-svc-types="ntp">${field(tr("NTP 最大偏移（ms，可选）"), 'ntpMaxOffsetMs', String(svc?.ntpMaxOffsetMs || ''), { type: 'number', min: 0, max: 60000, placeholder: tr("例如 1000"), hint: tr("时钟偏移超过该值判为失败；留空或 0 表示不限") })}</div>`;
  const tlsFields = `<div data-svc-types="tls">${selectField(tr("STARTTLS 升级（可选）"), 'tlsStartTls', svc?.tlsStartTls || '', [{ v: '', t: tr("不使用（直接 TLS 握手）") }, { v: 'smtp', t: tr("SMTP（587 / 25 等明文端口）") }, { v: 'imap', t: tr("IMAP（143 等明文端口）") }, { v: 'pop3', t: tr("POP3（110 等明文端口）") }])}${selectField(tr("最低 TLS 版本"), 'tlsMinVersion', svc?.tlsMinVersion || '', [{ v: '', t: tr("不限制") }, { v: '1.2', t: 'TLS 1.2' }, { v: '1.3', t: 'TLS 1.3' }])}${field(tr("TLS SNI / 校验主机名（可选）"), 'tlsServerName', svc?.tlsServerName || '', { maxlength: 253, placeholder: tr("例如 api.example.com"), hint: tr("留空使用目标主机名；证书校验与 SNI 都使用该值") })}${field(tr("证书剩余天数下限（可选）"), 'tlsMinDays', String(svc?.tlsMinDays || ''), { type: 'number', min: 0, max: 3650, placeholder: tr("例如 30"), hint: tr("证书剩余天数低于该值判为失败；留空或 0 表示只要求握手成功") })}</div>`;
  const snmpFields = `<div data-svc-types="snmp">${field(tr("SNMP OID（必填）"), 'snmpOid', svc?.snmpOid || '', { maxlength: 128, placeholder: tr("例如 1.3.6.1.2.1.1.5.0（sysName）"), hint: tr("点分数字 OID；常用 1.3.6.1.2.1.1.5.0 设备名、1.3.6.1.2.1.1.3.0 运行时长、1.3.6.1.2.1.2.2.1.10 端口流量") })}${field(tr("团体字（Community，默认 public）"), 'snmpCommunity', svc?.snmpCommunity || '', { maxlength: 64, placeholder: 'public', hint: tr("SNMPv2c 只读团体字；以明文保存在服务定义中，请使用只读专用串") })}${field(tr("期望值包含（可选）"), 'snmpExpect', svc?.snmpExpect || '', { maxlength: 128, placeholder: tr("例如 core-switch"), hint: tr("返回值需包含该文本；留空只要求设备有响应") })}</div>`;
  const httpExtensions = `<div data-svc-types="http https" data-s="grid-column:1/-1">
    <div data-s="display:flex;flex-direction:column;gap:12px;border-top:1px dashed var(--line);padding-top:10px">
      <div>
        <div data-s="display:flex;align-items:center;justify-content:space-between;gap:8px">
          <strong data-s="font-size:12.5px">${esc(tr("断言数组 v2（可选，与旧断言字段同时生效）"))}</strong>
          <button type="button" class="btn tiny" id="svcAddAssertion">${esc(tr("＋ 添加断言"))}</button>
        </div>
        <p class="field-hint" data-s="margin:4px 0 6px">${esc(tr("支持 status / maxMs / keyword / json / header，多条断言需全部通过；旧断言字段仍同时生效，只想用新断言时请清空旧断言字段。"))}</p>
        <div id="svcAssertions">${(svc?.assertions || []).map((a) => assertionRowHTML(a)).join('')}</div>
      </div>
      <div>
        <div data-s="display:flex;align-items:center;justify-content:space-between;gap:8px">
          <strong data-s="font-size:12.5px">${esc(tr("多步流程（HTTP-only，可选）"))}</strong>
          <button type="button" class="btn tiny" id="svcAddStep">${esc(tr("＋ 添加步骤"))}</button>
        </div>
        <p class="field-hint" data-s="margin:4px 0 6px">${esc(tr("配置步骤后进入多步模式：Target 仅作基址（相对步骤 URL 基于它解析），顶层请求方法/请求头/请求体/旧断言与上方断言数组都不执行；每步可 extract 变量，后续步骤用 {{变量}} 引用。步骤失败后普通步骤跳过，alwaysRun 步骤继续；最多 10 步，单步超时 10 秒、总时限 30 秒。"))}</p>
        <div id="svcSteps">${(svc?.steps || []).map((s) => stepRowHTML(s)).join('')}</div>
      </div>
    </div>
  </div>`;
  const dlg = openDialog(editing ? tr("编辑探测目标") : tr("新增探测目标"), `${tr("\n    <p class=\"modal-sub\">HTTP/HTTPS 会同时校验证书，支持自定义方法、请求头、请求体、响应头/状态码/耗时断言与失败重试；DNS 支持记录类型与期望值；TCP 支持发送文本与 banner 校验；ICMP 测在线与往返延迟；NTP 测时钟偏移；TLS 探测校验证书链与到期时间，支持 SMTP/IMAP/POP3 的 STARTTLS 升级与最低 TLS 版本；domain 通过 RDAP 查域名到期时间；SNMP 用 v2c GET 查询 OID；所有类型可选 IP 协议族（IPv4 / IPv6）。间隔最小 10 秒。</p>\n    <form id=\"svcDialogForm\" class=\"form-grid\">\n      ")}${field(tr("名称"), 'name', svc?.name || '', { required: true, placeholder: tr("例如 example.com") })}
      ${selectField(tr("类型"), 'type', svc?.type || 'https', [{ v: 'https', t: 'HTTPS' }, { v: 'http', t: 'HTTP' }, { v: 'tcp', t: 'TCP' }, { v: 'dns', t: 'DNS' }, { v: 'domain', t: tr("域名（到期监控）") }, { v: 'icmp', t: tr("ICMP（ping 探测）") }, { v: 'ntp', t: tr("NTP（时间同步）") }, { v: 'tls', t: tr("TLS（证书）") }, { v: 'snmp', t: 'SNMP v2c' }])}
      ${field(tr("目标"), 'target', svc?.target || '', { required: true, placeholder: tr("https://example.com / 1.2.3.4:3306 / 1.1.1.1 / example.com / 10.0.0.1:161") })}
      ${field(tr("间隔（秒）"), 'interval', String(svc?.interval || 60), { type: 'number', min: 10, max: 86400, title: tr("请输入 10–86400 之间的秒数"), hint: tr("10–86400 秒") })}
      ${selectField(tr("IP 协议族"), 'ipVersion', svc?.ipVersion || '', [{ v: '', t: tr("自动（按解析顺序）") }, { v: '4', t: tr("仅 IPv4") }, { v: '6', t: tr("仅 IPv6") }])}
      ${selectField(tr("请求方法"), 'method', svc?.method || 'GET', [{ v: 'GET', t: 'GET' }, { v: 'HEAD', t: 'HEAD' }, { v: 'POST', t: 'POST' }, { v: 'PUT', t: 'PUT' }, { v: 'PATCH', t: 'PATCH' }, { v: 'DELETE', t: 'DELETE' }, { v: 'OPTIONS', t: 'OPTIONS' }])}${tr("\n      <div class=\"field\">\n        <span class=\"field-label\">请求头（仅 HTTP/HTTPS，可选）</span>\n        <textarea name=\"headers\" rows=\"2\" placeholder=\"每行一个 Name: value，例如 Authorization: Bearer ...\">")}${esc(headersText)}${tr("</textarea>\n        <span class=\"field-hint\">最多 20 个、总长 ≤8KB；以明文保存在服务端快照，勿填长期高权限凭据</span>\n      </div>\n      <div class=\"field\">\n        <span class=\"field-label\">请求体（仅 POST，可选，≤4KB）</span>\n        <textarea name=\"reqBody\" rows=\"2\" placeholder='例如 {\"ping\":true}'>")}${esc(svc?.body || '')}</textarea>
      </div>
      ${field(tr("断言：包含关键字"), 'assertKeyword', svc?.assertKeyword || '', { maxlength: 256, placeholder: tr("例如 \"status\":\"ok\""), hint: tr("响应体前 64KB 必须包含该文本；留空不校验") })}
      ${field(tr("断言：JSON 路径"), 'assertJsonPath', svc?.assertJsonPath || '', { maxlength: 256, placeholder: tr("data.ok 或 items.0.status"), hint: tr("点路径，数组用下标；留空不校验") })}
      ${field(tr("断言：JSON 期望值"), 'assertJsonEquals', svc?.assertJsonEquals || '', { maxlength: 256, placeholder: 'true', hint: tr("填写后要求路径值等于该文本；留空只判断路径存在") })}
      ${field(tr("断言：HTTP 状态码（可选）"), 'assertStatus', svc?.assertStatus || '', { maxlength: 128, placeholder: tr("200 或 200-299,301"), hint: tr("留空按默认语义（2xx / 401 / 403）；仅 HTTP/HTTPS") })}
      ${field(tr("断言：最大响应时间（ms，可选）"), 'assertMaxMs', String(svc?.assertMaxMs || ''), { type: 'number', min: 1, max: 60000, placeholder: tr("例如 2000"), hint: tr("超过该耗时判为失败；留空不校验（仅 HTTP/HTTPS）") })}
      ${selectField(tr("失败重试次数"), 'retries', String(svc?.retries || 0), [{ v: '0', t: tr("不重试") }, { v: '1', t: '1' }, { v: '2', t: '2' }, { v: '3', t: '3' }])}
      ${field(tr("响应头断言（可选）"), 'assertHeader', svc?.assertHeader || '', { maxlength: 384, placeholder: tr("Content-Type: application/json"), hint: tr("格式为 Name: value；值留空只要求该响应头存在（不区分大小写）") })}
      ${field(tr("自定义 Host 头（可选）"), 'hostHeader', svc?.hostHeader || '', { maxlength: 253, placeholder: tr("例如 vhost.example.com"), hint: tr("仅改变请求的 Host 头，不改变实际拨测目标（仅 HTTP/HTTPS）") })}
      ${checkbox(tr("不跟随重定向（便于断言 301/302）"), 'noRedirects', editing ? svc.noRedirects === true : false)}
      ${httpExtensions}
      ${dnsFields}${tcpFields}${ntpFields}${tlsFields}${snmpFields}
      ${selectField(tr("归属节点"), 'nodeId', svc?.nodeId || '', [{ v: '', t: tr("不关联") }].concat(nodes.map((n) => ({ v: n.id, t: n.name }))))}
      ${checkbox(tr("启用探测"), 'enabled', editing ? svc.enabled !== false : true)}${tr("\n      <div class=\"form-actions\">\n        <button class=\"btn\" type=\"button\" data-close>取消</button>\n        <button class=\"btn primary\" type=\"submit\">")}${editing ? tr("保存修改") : tr("添加")}</button>
      </div>
    </form>`, undefined, { wide: true });
  const form = dlg.querySelector('#svcDialogForm');
  const typeSel = form.querySelector('[name=type]');
  const syncTypeFields = () => {
    const tp = typeSel.value;
    form.querySelectorAll('[data-svc-types]').forEach((el) => {
      el.style.display = el.dataset.svcTypes.split(/\s+/).includes(tp) ? '' : 'none';
    });
  };
  typeSel.addEventListener('change', syncTypeFields);
  syncTypeFields();
  // 动态断言行 / 多步行 / 提取行：增删由事件委托处理，提交时从 DOM 收集。
  const assertionsBox = form.querySelector('#svcAssertions');
  const stepsBox = form.querySelector('#svcSteps');
  form.querySelector('#svcAddAssertion').onclick = () => {
    assertionsBox.insertAdjacentHTML('beforeend', assertionRowHTML({ type: 'status' }));
  };
  form.querySelector('#svcAddStep').onclick = () => {
    stepsBox.insertAdjacentHTML('beforeend', stepRowHTML({ method: 'GET' }));
    renumberSteps(stepsBox);
  };
  renumberSteps(stepsBox);
  form.addEventListener('click', (e) => {
    const t = e.target;
    if (!t || typeof t.closest !== 'function') return;
    if (t.closest('[data-assert-remove]')) {
      const row = t.closest('[data-assert-row]');
      if (row) row.remove();
      return;
    }
    if (t.closest('[data-step-add-assert]')) {
      const row = t.closest('[data-step-row]');
      const box = row && row.querySelector('[data-assert-rows]');
      if (box) box.insertAdjacentHTML('beforeend', assertionRowHTML({ type: 'status' }));
      return;
    }
    if (t.closest('[data-step-add-extract]')) {
      const row = t.closest('[data-step-row]');
      const box = row && row.querySelector('[data-extract-rows]');
      if (box) box.insertAdjacentHTML('beforeend', extractRowHTML());
      return;
    }
    if (t.closest('[data-extract-remove]')) {
      const row = t.closest('[data-extract-row]');
      if (row) row.remove();
      return;
    }
    if (t.closest('[data-step-remove]')) {
      const row = t.closest('[data-step-row]');
      if (row) row.remove();
      renumberSteps(stepsBox);
    }
  });
  form.addEventListener('change', (e) => {
    const t = e.target;
    if (!t || typeof t.matches !== 'function') return;
    if (t.matches('[data-af=type]')) {
      const row = t.closest('[data-assert-row]');
      if (row) syncAssertionRow(row, true);
    } else if (t.matches('[data-ef=kind]')) {
      const row = t.closest('[data-extract-row]');
      if (row) syncExtractRow(row);
    }
  });
  form.addEventListener('input', (e) => {
    const t = e.target;
    if (!t || typeof t.matches !== 'function') return;
    if (t.matches('[data-af=value]')) {
      const row = t.closest('[data-assert-row]');
      if (row) syncAssertionValue(row);
    }
  });
  form.onsubmit = async (e) => {
    e.preventDefault();
    const d = formData(form);
    // 请求头文本域按「每行一个 Name: value」解析；空行与 # 开头的行忽略。
    const headers = {};
    let badHeader = false;
    (d.headers || '').split('\n').forEach((line) => {
      const t = line.trim();
      if (!t || t.startsWith('#')) return;
      const i = t.indexOf(':');
      if (i <= 0) { badHeader = true; return; }
      headers[t.slice(0, i).trim()] = t.slice(i + 1).trim();
    });
    if (badHeader) {
      toast(tr("请求头格式应为 Name: value（每行一个）"), 'err');
      return;
    }
    const dyn = collectSteps(stepsBox);
    if (dyn.error) {
      toast(dyn.error, 'err');
      return;
    }
    const isHTTP = d.type === 'http' || d.type === 'https';
    const assertions = isHTTP ? collectAssertions(assertionsBox) : [];
    const steps = isHTTP ? dyn.steps : [];
    const rawBody = form.querySelector('[name=reqBody]').value || '';
    const body = JSON.stringify({
      name: d.name, type: d.type, target: d.target,
      interval: Number(d.interval) || 60, nodeId: d.nodeId || '', enabled: !!d.enabled,
      method: d.method || 'GET', headers, body: rawBody,
      assertKeyword: d.assertKeyword || '', assertJsonPath: d.assertJsonPath || '', assertJsonEquals: d.assertJsonEquals || '',
      assertStatus: d.assertStatus || '', assertMaxMs: Number(d.assertMaxMs) || 0, retries: Number(d.retries) || 0,
      dnsRecord: d.dnsRecord || '', dnsExpect: d.dnsExpect || '',
      tcpSend: d.tcpSend || '', tcpExpect: d.tcpExpect || '',
      ntpMaxOffsetMs: Number(d.ntpMaxOffsetMs) || 0,
      assertHeader: d.assertHeader || '', hostHeader: d.hostHeader || '', noRedirects: !!d.noRedirects,
      tlsMinDays: Number(d.tlsMinDays) || 0, tlsServerName: d.tlsServerName || '',
      ipVersion: d.ipVersion || '', tlsStartTls: d.tlsStartTls || '', tlsMinVersion: d.tlsMinVersion || '',
      snmpOid: d.snmpOid || '', snmpCommunity: d.snmpCommunity || '', snmpExpect: d.snmpExpect || '',
      assertions, steps,
    });
    const btn = form.querySelector('button[type=submit]');
    try {
      await withBusy(btn, async () => {
        if (editing) {
          await adminApi('/api/admin/services/' + encodeURIComponent(svc.id), { method: 'PUT', body });
          toast(tr("探测目标已更新"));
        } else {
          await adminApi('/api/admin/services', { method: 'POST', body });
          toast(tr("探测目标已添加"));
        }
      });
      dlg.close();
      (after || viewServices)();
    } catch (err) {
      toast(tr("保存失败：") + err.message, 'err');
    }
  };
  form.querySelector('input[name=name]').focus();
}
