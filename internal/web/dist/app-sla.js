import { tr } from './app-i18n.js';
/* Rollcall 管理台模块：可用率报表（SLA）
 * 零构建链（go:embed 直接分发）。原生 ES 模块：index.html 仅加载入口 /app.js，其余模块通过显式 import 声明依赖。
 *
 * 只读视图：调用 GET /api/sla 展示 UTC 月度/季度节点与服务可用率、维护扣除与数据覆盖；
 * CSV / 可打印 HTML 直接链接到 /api/sla.csv、/api/sla.html（同源 Cookie/Basic 自动携带）。
 * 所有服务端返回的文本（名称、ID、状态、错误）都经 esc() 转义；不使用 innerHTML 拼未转义数据。
 */

import { $, api, dur, emptyStateHTML, esc, state, withBusy } from './app-core.js';
import { kpi } from './app-ui.js';
import { showLoginGate } from './app.js';

// 筛选状态（模块级，切页返回后保留）。所有时间均为 UTC。
const slaState = {
  period: 'month',
  month: '',
  year: 0,
  quarter: 1,
};

let slaLoadSeq = 0;

const SLA_STATE = {
  completed: { text: tr("已完成"), cls: 'ok' },
  in_progress: { text: tr("统计中"), cls: 'warn' },
  future: { text: tr("未开始"), cls: 'mute' },
};

const SLA_NODE_STATUS = {
  online: { text: tr("在线"), cls: 'ok' },
  stale: { text: tr("数据延迟"), cls: 'warn' },
  offline: { text: tr("离线"), cls: 'crit' },
  no_data: { text: tr("待接入"), cls: 'mute' },
};

function slaEnsureState() {
  if (slaState.month) return;
  const d = new Date();
  const m = String(d.getUTCMonth() + 1).padStart(2, '0');
  slaState.month = `${d.getUTCFullYear()}-${m}`;
  slaState.year = d.getUTCFullYear();
  slaState.quarter = Math.floor(d.getUTCMonth() / 3) + 1;
}

function slaMonthParts(value) {
  const m = /^(\d{4})-(\d{2})$/.exec(String(value || ''));
  if (!m) return null;
  const mon = Number(m[2]);
  if (mon < 1 || mon > 12) return null;
  return { year: Number(m[1]), month: mon };
}

function slaSyncFromMonth() {
  const p = slaMonthParts(slaState.month);
  if (!p) return;
  slaState.year = p.year;
  slaState.quarter = Math.floor((p.month - 1) / 3) + 1;
}

function slaSyncMonthFromQuarter() {
  const startMonth = (Number(slaState.quarter) - 1) * 3 + 1;
  slaState.month = `${slaState.year}-${String(startMonth).padStart(2, '0')}`;
}

function slaActiveParams() {
  if (slaState.period === 'quarter') {
    return { period: 'quarter', date: `${slaState.year}-Q${slaState.quarter}` };
  }
  return { period: 'month', date: slaState.month };
}

function slaUTC(ts) {
  const n = Number(ts);
  if (!Number.isFinite(n) || n <= 0) return '—';
  const d = new Date(n * 1000);
  if (Number.isNaN(d.getTime())) return '—';
  const p = (v) => String(v).padStart(2, '0');
  return `${d.getUTCFullYear()}-${p(d.getUTCMonth() + 1)}-${p(d.getUTCDate())} ${p(d.getUTCHours())}:${p(d.getUTCMinutes())} UTC`;
}

function slaNum(v, digits = 2) {
  if (v == null || !Number.isFinite(Number(v))) return '—';
  return Number(v).toFixed(digits);
}

function slaPct(v, digits = 3) {
  if (v == null || !Number.isFinite(Number(v))) return '—';
  return `${Number(v).toFixed(digits)}%`;
}

function slaDur(seconds) {
  const n = Number(seconds);
  if (!Number.isFinite(n) || n < 0) return '—';
  return dur(Math.round(n));
}

function slaAvailClass(v) {
  const n = Number(v);
  if (!Number.isFinite(n)) return 'mute';
  if (n >= 99.9) return 'ok';
  if (n >= 99) return 'warn';
  return 'crit';
}

function slaAvailCell(row) {
  if (!row || !row.hasData || row.availability == null) {
    return `<span class="badge mute">${esc(tr("暂无数据"))}</span>`;
  }
  return `<span class="badge ${slaAvailClass(row.availability)}">${esc(slaPct(row.availability))}</span>`;
}

function slaNodeStatusCell(status) {
  const s = SLA_NODE_STATUS[status] || { text: status || '—', cls: 'mute' };
  return `<span class="badge ${s.cls}">${esc(s.text)}</span>`;
}

function slaServiceEnabledCell(enabled) {
  return enabled
    ? `<span class="badge ok">${esc(tr("启用"))}</span>`
    : `<span class="badge mute">${esc(tr("停用"))}</span>`;
}

function slaYearOptions() {
  const nowY = new Date().getUTCFullYear();
  const years = new Set();
  for (let y = nowY - 2; y <= nowY + 1; y++) years.add(y);
  if (slaState.year) years.add(slaState.year);
  return Array.from(years).sort((a, b) => a - b);
}

// slaRenderDateField 只重建「月份/季度」选择区，不动指标与导出链接。
function slaRenderDateField() {
  const host = $('#slaDateField');
  if (!host) return;
  if (slaState.period === 'quarter') {
    const years = slaYearOptions().map((y) => `<option value="${y}"${y === slaState.year ? ' selected' : ''}>${y}</option>`).join('');
    const quarters = [1, 2, 3, 4].map((q) => `<option value="${q}"${q === slaState.quarter ? ' selected' : ''}>Q${q}</option>`).join('');
    host.innerHTML = `<label class="field-label" for="slaYear">${esc(tr("年份"))}</label>
      <select id="slaYear" aria-label="${esc(tr("年份"))}">${years}</select>
      <label class="field-label" for="slaQuarter">${esc(tr("季度"))}</label>
      <select id="slaQuarter" aria-label="${esc(tr("季度"))}">${quarters}</select>`;
    $('#slaYear').onchange = (e) => {
      slaState.year = Number(e.target.value) || slaState.year;
      slaSyncMonthFromQuarter();
      slaLoad();
    };
    $('#slaQuarter').onchange = (e) => {
      slaState.quarter = Number(e.target.value) || slaState.quarter;
      slaSyncMonthFromQuarter();
      slaLoad();
    };
  } else {
    host.innerHTML = `<label class="field-label" for="slaMonth">${esc(tr("月份（UTC）"))}</label>
      <input type="month" id="slaMonth" min="1970-01" max="2100-12" value="${esc(slaState.month)}" aria-label="${esc(tr("月份（UTC）"))}" required>`;
    $('#slaMonth').onchange = (e) => {
      if (!slaMonthParts(e.target.value)) return;
      slaState.month = e.target.value;
      slaSyncFromMonth();
      slaLoad();
    };
  }
}

function slaSetExportLinks(report) {
  const host = $('#slaExportLinks');
  if (!host) return;
  const qs = new URLSearchParams({ period: report.period, date: report.date }).toString();
  host.innerHTML = `<a class="btn tiny" href="/api/sla.csv?${esc(qs)}" download>${esc(tr("导出 CSV"))}</a>
    <a class="btn tiny" href="/api/sla.html?${esc(qs)}" target="_blank" rel="noopener">${esc(tr("可打印 HTML"))}</a>`;
}

function slaNotesHTML() {
  return `<section class="section">
    <div class="section-head"><h2 class="section-title">${esc(tr("口径说明"))}</h2></div>
    <div class="panel panel-pad">
      <p class="section-hint">${esc(tr("统计口径：所有时间均为 UTC；月度/季度边界左闭右开；进行中的周期只统计到当前时刻，未来时间不计入应观测时长；覆盖起点之前同样不计入。"))}</p>
      <p class="section-hint">${esc(tr("节点：可用率 = 扣除维护后的观测 1h 桶时长 / 有效应观测时长；停机 = 有效应观测时长 − 观测时长。"))}</p>
      <p class="section-hint">${esc(tr("服务：可用率 = 有效成功样本 / 有效样本；覆盖时长按探测间隔与样本数估算；停机为覆盖时长 × 失败比例的估算值；维护按小时交集比例扣除样本；无有效样本时显示「暂无数据」。"))}</p>
      <p class="section-hint">${esc(tr("汇总：加权可用率按可评估时长加权（节点按应观测时长、服务按覆盖时长）；简单平均不含暂无数据的资源；同一维护窗口会在节点与服务行各扣一次。"))}</p>
      <p class="section-hint">${esc(tr("数据保留：节点 1h 历史 365 天；服务小时汇总自 v1.81.0 起最多保留 400 天；更早周期的覆盖可能不足。"))}</p>
      <p class="section-hint">${esc(tr("打印：打开「可打印 HTML」后用浏览器打印（Ctrl+P / ⌘P）可保存为 PDF；CSV 可直接用表格软件打开。"))}</p>
    </div>
  </section>`;
}

function slaRenderReport(report) {
  const body = $('#slaBody');
  if (!body) return;
  const nodes = Array.isArray(report.nodes) ? report.nodes : [];
  const services = Array.isArray(report.services) ? report.services : [];
  const sum = report.summary || {};
  const st = SLA_STATE[report.state] || { text: report.state || '—', cls: 'mute' };

  slaSetExportLinks(report);

  const weighted = sum.weightedAvailability == null ? tr("暂无数据") : slaPct(sum.weightedAvailability);
  const avg = sum.avgAvailability == null ? '—' : slaPct(sum.avgAvailability);
  const hasAny = Number(sum.resourceHasData) > 0;
  const downtime = hasAny ? slaDur(sum.totalDowntimeSeconds) : '—';
  const maintenance = hasAny ? slaDur(sum.totalMaintenanceSeconds) : '—';

  const kpis = `<div class="kpis">
    ${kpi(esc(tr("总体加权可用率")), esc(weighted), '', `${esc(tr("按时长加权"))} · ${esc(tr("资源平均"))} ${esc(avg)}`)}
    ${kpi(esc(tr("总停机时长")), esc(downtime), '', `${esc(tr("节点"))} ${esc(slaDur(sum.nodeDowntimeSeconds))} · ${esc(tr("服务估算"))} ${esc(slaDur(sum.serviceDowntimeSeconds))}`)}
    ${kpi(esc(tr("维护扣除")), esc(maintenance), '', esc(tr("已从应观测时长与样本中扣除")))}
    ${kpi(esc(tr("资源覆盖")), `${esc(String(sum.resourceHasData ?? 0))} / ${esc(String(sum.resourceCount ?? 0))}`, '', `${esc(tr("节点"))} ${esc(`${sum.nodeHasData ?? 0}/${sum.nodeCount ?? 0}`)} · ${esc(tr("服务"))} ${esc(`${sum.serviceHasData ?? 0}/${sum.serviceCount ?? 0}`)}`)}
  </div>`;

  const meta = `<div class="panel panel-pad" data-s="margin-bottom:12px">
    <div class="toolbar">
      <span class="badge ${st.cls}">${esc(st.text)}</span>
      <span class="section-meta">${esc(tr("统计周期"))} <b class="mono">${esc(report.date || '—')}</b> · ${esc(tr("时区"))} UTC</span>
    </div>
    <p class="section-hint">${esc(tr("生成时间"))} <span class="mono">${esc(slaUTC(report.generatedAt))}</span> · ${esc(tr("数据截至"))} <span class="mono">${esc(slaUTC(report.to))}</span> · ${esc(tr("统计窗口"))} <span class="mono">${esc(slaUTC(report.from))}</span> — <span class="mono">${esc(slaUTC(report.to))}</span></p>
  </div>`;

  const noDataHint = nodes.length + services.length > 0 && !hasAny
    ? `<p class="section-hint">${esc(tr("当前周期内所有资源都暂无可用数据；新接入资源需要采集一段时间后才会出现在报表中。"))}</p>`
    : '';

  const nodeRows = nodes.map((n) => {
    const has = !!n.hasData;
    return `<tr>
      <td><div class="strong">${esc(n.name || n.id || '—')}</div><div class="field-hint mono">${esc(n.id || '—')}</div></td>
      <td>${slaNodeStatusCell(n.status)}</td>
      <td>${slaAvailCell(n)}</td>
      <td class="num">${has ? `${esc(slaNum(n.observedHours))} / ${esc(slaNum(n.expectedHours))}` : '—'}</td>
      <td class="num">${has ? esc(String(n.observedBuckets ?? 0)) : '—'}</td>
      <td class="num">${has ? esc(slaDur(n.downtimeSeconds)) : '—'}</td>
      <td class="num">${has ? esc(slaDur(n.maintenanceSeconds)) : '—'}</td>
      <td class="mono">${esc(slaUTC(n.coverageStart))}</td>
    </tr>`;
  }).join('');

  const serviceRows = services.map((s) => {
    const has = !!s.hasData;
    return `<tr>
      <td><div class="strong">${esc(s.name || s.id || '—')}</div><div class="field-hint mono">${esc(s.id || '—')}</div></td>
      <td>${s.nodeName ? esc(s.nodeName) : '—'}</td>
      <td>${slaServiceEnabledCell(s.enabled)}</td>
      <td>${slaAvailCell(s)}</td>
      <td class="num">${has ? `${esc(slaNum(s.okSamples))} / ${esc(slaNum(s.observedSamples))}` : '—'}</td>
      <td class="num">${has ? `${esc(slaNum(s.observedHours))} / ${esc(slaNum(s.expectedHours))}` : '—'}</td>
      <td class="num">${has ? esc(slaDur(s.estimatedDowntimeSeconds)) : '—'}</td>
      <td class="num">${has ? `${esc(slaDur(s.maintenanceSeconds))} / ${esc(slaNum(s.maintenanceDeducted))}` : '—'}</td>
      <td class="mono">${esc(slaUTC(s.coverageStart))}</td>
    </tr>`;
  }).join('');

  const nodesHTML = nodes.length
    ? `<div class="panel table-wrap"><table>
        <thead><tr>
          <th>${esc(tr("节点"))}</th><th>${esc(tr("状态"))}</th><th>${esc(tr("可用率"))}</th>
          <th class="num">${esc(tr("观测 / 应观测（小时）"))}</th><th class="num">${esc(tr("观测桶"))}</th>
          <th class="num">${esc(tr("停机时长"))}</th><th class="num">${esc(tr("维护扣除"))}</th>
          <th>${esc(tr("覆盖起点（UTC）"))}</th>
        </tr></thead>
        <tbody>${nodeRows}</tbody>
      </table></div>`
    : `<div class="panel panel-pad">${emptyStateHTML(tr("暂无节点"), { hint: tr("在「节点」页面接入服务器后，这里会展示节点可用率。") })}</div>`;

  const servicesHTML = services.length
    ? `<div class="panel table-wrap"><table>
        <thead><tr>
          <th>${esc(tr("服务"))}</th><th>${esc(tr("所属节点"))}</th><th>${esc(tr("状态"))}</th><th>${esc(tr("可用率"))}</th>
          <th class="num">${esc(tr("成功 / 观测样本"))}</th><th class="num">${esc(tr("覆盖 / 应监测（小时）"))}</th>
          <th class="num">${esc(tr("停机估算"))}</th><th class="num">${esc(tr("维护扣除 / 样本"))}</th>
          <th>${esc(tr("覆盖起点（UTC）"))}</th>
        </tr></thead>
        <tbody>${serviceRows}</tbody>
      </table></div>`
    : `<div class="panel panel-pad">${emptyStateHTML(tr("暂无服务"), { hint: tr("在「服务」页面添加探测目标后，这里会展示服务可用率。") })}</div>`;

  body.innerHTML = `${meta}${kpis}${noDataHint}
    <section class="section">
      <div class="section-head">
        <h2 class="section-title">${esc(tr("节点可用率"))}</h2>
        <div class="section-actions"><span class="section-meta">${esc(tr("有数据"))} ${esc(`${sum.nodeHasData ?? 0}/${sum.nodeCount ?? 0}`)}</span></div>
      </div>
      ${nodesHTML}
    </section>
    <section class="section">
      <div class="section-head">
        <h2 class="section-title">${esc(tr("服务可用率"))}</h2>
        <div class="section-actions"><span class="section-meta">${esc(tr("有数据"))} ${esc(`${sum.serviceHasData ?? 0}/${sum.serviceCount ?? 0}`)}</span></div>
      </div>
      ${servicesHTML}
    </section>
    ${slaNotesHTML()}`;
}

function slaRenderError(e) {
  const links = $('#slaExportLinks');
  if (links) links.innerHTML = '';
  const body = $('#slaBody');
  if (!body) return;
  const detail = e && e.message ? `<div class="err-detail">${esc(e.message)}</div>` : '';
  body.innerHTML = `<div class="panel error-state" role="alert">
    <div class="err-title">${esc(tr("数据加载失败"))}</div>
    <div class="err-hint">${esc(tr("请稍后重试"))}</div>
    ${detail}
    <div class="err-actions"><button class="btn sm primary" id="slaRetry" type="button">${esc(tr("重新加载"))}</button></div>
  </div>`;
  const retry = $('#slaRetry');
  if (retry) retry.onclick = () => { withBusy(retry, () => slaLoad()); };
}

async function slaLoad() {
  const seq = ++slaLoadSeq;
  const params = slaActiveParams();
  const body = $('#slaBody');
  if (body) body.setAttribute('aria-busy', 'true');
  try {
    const qs = new URLSearchParams(params).toString();
    const report = await api(`/api/sla?${qs}`);
    if (seq !== slaLoadSeq) return;
    slaRenderReport(report);
  } catch (e) {
    if (seq !== slaLoadSeq) return;
    if (e && e.status === 401) return; // api() 已触发登录层
    slaRenderError(e);
  } finally {
    if (seq === slaLoadSeq && body) body.removeAttribute('aria-busy');
  }
}

export async function viewSLA() {
  if (!state.authenticated) {
    state.authRequired = true;
    showLoginGate();
    return;
  }
  slaEnsureState();
  const periodOptions = [['month', tr("月度")], ['quarter', tr("季度")]]
    .map(([v, t]) => `<option value="${v}"${slaState.period === v ? ' selected' : ''}>${esc(t)}</option>`).join('');

  $('#view').innerHTML = `
    <section class="section">
      <div class="section-head">
        <h2 class="section-title">${esc(tr("统计与导出"))}</h2>
        <div class="section-actions" id="slaExportLinks"></div>
      </div>
      <form class="panel panel-pad" id="slaForm">
        <div class="toolbar">
          <label class="field-label" for="slaPeriod">${esc(tr("统计周期"))}</label>
          <select id="slaPeriod" aria-label="${esc(tr("统计周期"))}">${periodOptions}</select>
          <span id="slaDateField" class="toolbar"></span>
          <button class="btn sm primary" id="slaQueryBtn" type="submit">${esc(tr("查询"))}</button>
        </div>
        <p class="section-hint">${esc(tr("按 UTC 统计月度/季度可用率；进行中的周期只统计到当前时刻。切换周期或日期后会自动查询。"))}</p>
      </form>
    </section>
    <div id="slaBody" aria-live="polite">
      <div class="panel panel-pad"><div class="empty"><div class="empty-title">${esc(tr("加载中"))}</div></div></div>
    </div>`;

  slaRenderDateField();
  $('#slaPeriod').onchange = (e) => {
    slaState.period = e.target.value === 'quarter' ? 'quarter' : 'month';
    slaRenderDateField();
    slaLoad();
  };
  $('#slaForm').onsubmit = (e) => {
    e.preventDefault();
    const btn = $('#slaQueryBtn');
    if (!slaMonthParts(slaState.month)) return;
    withBusy(btn, () => slaLoad());
  };
  await slaLoad();
}
