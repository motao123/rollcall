import { tr } from './app-i18n.js';
/* Rollcall 管理台模块：概览 / 节点列表与批量操作
 * 零构建链（go:embed 直接分发）。原生 ES 模块：index.html 仅加载入口 /app.js，其余模块通过显式 import 声明依赖。
 */

import { $, $$, ALERT_PAGE_SIZE, TRAFFIC_MODES, ago, api, areaChart, bytes, dur, emptyForSearch, emptyStateHTML, esc, fixed, flagEmoji, hasNodeData, isAdminRole, matchesSearch, nodeState, osBadge, pct, rate, sectionActions, sparkline, state } from './app-core.js';
import { kpi, nodeCard, tbar } from './app-ui.js';
import { adminApi, field, selectField, toast } from './app-admin.js';
import { showAgentConfig, showNodeUpgrade } from './app-settings-agent.js';
import { editNodeById, modalConfirm, modalPrompt, openDialog, openUpgradeBatchDialog, splitTags } from './app-statuspage.js';
import { bindNodeClicks, showAgentWizard } from './app.js';

/* ---------------- 视图 ---------------- */

export function setAlertBadge(n) {
  const el = $('#navAlertCount');
  if (!el) return;
  el.hidden = !n;
  el.textContent = n;
}

/* ---------------- live 局部更新 ---------------- */

// 单节点签名：轮询拿到新数据后只重绘真正变化的行。
function nodeLiveSig(n) { return JSON.stringify(n); }

// 记录“当前 DOM 渲染的是哪份数据”，局部更新据此找出变化的节点。
// sigs 可由调用方传入，避免同一轮里对每个节点重复序列化。
function rememberLiveNodes(nodes, sigs) {
  state.liveNodeSig = sigs || new Map((nodes || []).map((n) => [n.id, nodeLiveSig(n)]));
}

function overviewGroups(nodes) {
  const lists = nodes.filter((n) => matchesSearch([n.name, n.provider, n.region, n.group]));
  const byProvider = new Map();
  for (const n of lists) {
    const p = n.provider || tr("未分类");
    if (!byProvider.has(p)) byProvider.set(p, []);
    byProvider.get(p).push(n);
  }
  return [...byProvider.entries()]
    .map(([p, ns]) => ({
      p, ns,
      online: ns.filter((n) => n.online).length,
      cpu: ns.filter((n) => hasNodeData(n)).reduce((a, n) => a + (n.latest.cpuPct || 0), 0) / Math.max(1, ns.filter((n) => hasNodeData(n)).length),
    }))
    .sort((a, b) => b.ns.length - a.ns.length);
}

function overviewKpisHTML(ov) {
  const expiring = ov.expiring || [];
  const countParts = [`${tr("在线 ")}${ov.online}`];
  if (ov.stale) countParts.push(`${tr("数据延迟 ")}${ov.stale}`);
  if (ov.offline) countParts.push(`${tr("离线 ")}${ov.offline}`);
  if (ov.noData) countParts.push(`${tr("待接入 ")}${ov.noData}`);
  return `
      ${kpi(tr("节点总数"), ov.nodes, '', countParts.join(' · '))}
      ${kpi(tr("活跃告警"), ov.activeAlert, '', ov.activeAlert > 0 ? tr("需关注") : tr("全部正常"))}
      ${kpi(tr("平均 CPU"), ov.avgCpu.toFixed(1), '%', tr("在线节点均值"))}
      ${kpi(tr("平均内存"), ov.avgMem.toFixed(1), '%', tr("在线节点均值"))}
      ${kpi(tr("服务探测"), `${ov.services - ov.svcDown}/${ov.services}`, '', ov.svcDown > 0 ? `${ov.svcDown}${tr(" 个不可用")}` : tr("全部可用"))}
      ${kpi(tr("实时速率"), '↓' + rate(ov.rateIn || 0) + '/s', '', '↑ ' + rate(ov.rateOut || 0) + '/s')}
      ${kpi(tr("本周期流量"), bytes(ov.periodUsed || 0), '', (ov.periodQuota || 0) > 0 ? `${((ov.periodUsed || 0) / ov.periodQuota * 100).toFixed(1)}% / ${bytes(ov.periodQuota)}` : tr("未设配额"))}
      ${kpi(tr("月度成本"), '$' + ov.monthlyCost.toFixed(1), '', `${expiring.length}${tr(" 台 30 天内到期")}`)}
      ${kpi(tr("剩余价值"), '$' + (ov.remainingValue || 0).toFixed(0), '', tr("未到期资产按剩余天数折算"))}`;
}

function alertItemInner(n) {
  const sev = n.state === 'offline' || n.state === 'no_data' ? 'critical' : 'warn';
  const detail = n.state === 'stale'
    ? `${tr("数据延迟 · 最后上报 ")}${ago(n.lastSeen)}`
    : !n.online
      ? `${tr("已失联 · 最后上报 ")}${ago(n.lastSeen)}`
      : `CPU ${(n.latest.cpuPct || 0).toFixed(0)}${tr("% · 内存 ")}${pct(n.latest.memUsed, n.latest.memTotal).toFixed(0)}${tr("% · 磁盘 ")}${pct(n.latest.diskUsed, n.latest.diskTotal).toFixed(0)}%`;
  return `<div class="alert-bar ${sev}"></div>
            <div class="alert-main">
              <div class="alert-title">${esc(n.name)}<span class="badge ${sev === 'critical' ? 'crit' : 'warn'}">${n.alerts}${tr(" 条</span></div>\n              <div class=\"alert-msg\">")}${detail}</div>
            </div>`;
}

function provChipsHTML(rows) {
  return rows.map((r) => `
          <button class="prov-chip" data-prov="${esc(r.p)}${tr("\" title=\"CPU 均值 ")}${r.cpu.toFixed(0)}%">
            <span class="prov-name">${esc(r.p)}</span>
            <span class="prov-cnt">${r.online}/${r.ns.length}</span>
          </button>`).join('');
}

function provRowInner(r) {
  return `<span class="prov-title">${esc(r.p)}</span>
              <span class="prov-meta">${r.ns.length}${tr(" 台 · 在线 ")}${r.online}${tr(" · CPU 均值 ")}${r.cpu.toFixed(0)}%</span>`;
}

function bindProvChips() {
  $$('.prov-chip').forEach((c) => {
    c.onclick = () => {
      const g = document.getElementById('provrow-' + c.dataset.prov);
      if (g) g.scrollIntoView({ behavior: 'smooth', block: 'center' });
    };
  });
}

// 概览表格行：单元格带 data-cell，局部更新时按单元格替换。
function overviewRowCells(n) {
  const hasData = hasNodeData(n);
  const st = nodeState(n);
  const cpu = hasData ? n.latest.cpuPct || 0 : null;
  const mem = hasData ? pct(n.latest.memUsed, n.latest.memTotal) : null;
  const disk = hasData ? pct(n.latest.diskUsed, n.latest.diskTotal) : null;
  const days = n.expireAt ? Math.ceil((new Date(n.expireAt).getTime() - Date.now()) / 86400000) : null;
  return `<td data-cell="state"><span class="dot ${st.tone}"></span> <span class="state-text">${st.text}</span></td>
            <td class="strong" data-cell="name">${esc(n.name)}${days != null && days <= 30 ? ` <span class="badge ${days < 0 ? 'crit' : days <= 7 ? 'crit' : 'warn'}${tr("\" title=\"到期 ")}${esc(n.expireAt)}">${days < 0 ? tr("已过期") : days + tr(" 天")}</span>` : ''}${n.agentOutdated ? ` <span class="badge warn" title="Agent ${esc(n.agentVersion || '')}${tr(" 低于控制端\">可升级</span>")}` : ''}</td>
            <td data-cell="region">${esc(n.region || '—')}</td>
            <td data-s="font-size:11.5px" data-cell="os">${esc(n.host?.os || '—')}</td>
            <td class="num" data-cell="cpu">${tbar(cpu)}</td>
            <td class="num" data-cell="mem">${tbar(mem, 80, 92)}</td>
            <td class="num" data-cell="disk">${tbar(disk, 80, 90)}</td>
            <td class="num mono" data-cell="load">${hasData ? (n.latest.load1 || 0).toFixed(2) : '—'}</td>
            <td class="num mono" data-s="font-size:11px" data-cell="traffic">${hasData ? bytes(n.latest.netRx) + ' / ' + bytes(n.latest.netTx) : '—'}</td>
            <td class="num" data-cell="uptime">${hasData ? dur(n.latest.uptime) : '—'}</td>
            <td data-cell="spark"><div class="tspark">${sparkline((n.spark || []).slice(-40).map((p) => p.v), st.tone === 'ok' ? 'var(--accent)' : 'var(--fg-3)', 26)}</div></td>`;
}

// 节点列表行：勾选列与操作列由外层保留，只替换数据列。
function nodesRowCells(n) {
  const hasData = hasNodeData(n);
  const st = nodeState(n);
  const cpu = hasData ? n.latest.cpuPct || 0 : null;
  const mem = hasData ? pct(n.latest.memUsed, n.latest.memTotal) : null;
  const disk = hasData ? pct(n.latest.diskUsed, n.latest.diskTotal) : null;
  const dash = '—';
  const flag = flagEmoji(n.country);
  const osLabel = osBadge(n.host?.os);
  return `<td data-cell="state"><span class="dot ${st.tone}"></span> <span class="state-text">${st.text}</span></td>
            <td class="strong" data-cell="name">${esc(n.name)}${n.agentOutdated ? (isAdminRole()
              ? ` <span class="badge warn badge-click" data-node-upgrade="${esc(n.id)}" title="Agent ${esc(n.agentVersion || '')}${tr(" 低于控制端 ")}${esc(state.serverVersion || '')}${tr(" —— 点击获取该机器的升级命令\">可升级</span>")}`
              : ` <span class="badge warn" title="Agent ${esc(n.agentVersion || '')}${tr(" 低于控制端 ")}${esc(state.serverVersion || '')}${tr("\">可升级</span>")}`) : ''}</td>
            <td data-cell="provider">${esc(n.provider || '—')}</td>
            <td data-cell="region">${flag ? `<span title="${esc(n.country)}">${flag}</span> ` : ''}${esc(n.region || '—')}</td>
            <td class="os-cell" data-cell="os">${osLabel ? `<span class="os-badge" title="${esc(n.host?.os || '')}">${osLabel}</span>` : ''}${esc(n.host?.os || '—')}</td>
            <td class="num mono${cpu > 85 ? ' text-crit' : ''}" data-cell="cpu">${cpu == null ? dash : cpu.toFixed(0) + '%'}</td>
            <td class="num mono" data-cell="mem">${mem == null ? dash : mem.toFixed(0) + '%'}</td>
            <td class="num mono${disk > 88 ? ' text-crit' : ''}" data-cell="disk">${disk == null ? dash : disk.toFixed(0) + '%'}</td>
            <td class="num mono" data-cell="load">${hasData ? (n.latest.load1 || 0).toFixed(2) : dash}</td>
            <td class="num" data-cell="uptime">${hasData ? dur(n.latest.uptime) : dash}</td>
            <td class="num mono" data-cell="traffic">${hasData ? bytes(n.latest.netRx) : dash}</td>`;
}

function filteredNodes(nodes) {
  const f = state.nodeFilter;
  return nodes.filter((n) => {
    const st = n.state || (n.online ? 'online' : 'offline');
    if (f.provider && (n.provider || '') !== f.provider) return false;
    if (f.group && (n.group || '') !== f.group) return false;
    if (f.state && st !== f.state) return false;
    return matchesSearch([n.name, n.provider, n.region, n.group, n.host?.os]);
  });
}

// 按 data-cell 原位替换行内单元格。结构对不上时返回 false，交给整页重绘兜底。
function applyLiveCells(row, html) {
  if (!row) return false;
  const tpl = document.createElement('template');
  tpl.innerHTML = '<table><tbody><tr>' + html + '</tr></tbody></table>';
  const src = tpl.content.querySelector('tr');
  if (!src) return false;
  for (const td of src.children) {
    const cell = row.querySelector('[data-cell="' + td.dataset.cell + '"]');
    if (!cell) return false;
    cell.className = td.className;
    cell.innerHTML = td.innerHTML;
  }
  return true;
}

// patchLive 只更新当前列表页的节点行与概览数字。
// 节点增删、筛选结果、分组顺序或告警集合变化时返回 false，由调用方整页重绘。
export function patchLive(ov, nodes) {
  if (!state.liveNodeSig || state.rendering) return false;
  const byId = new Map(nodes.map((n) => [n.id, n]));
  const sigs = new Map(nodes.map((n) => [n.id, nodeLiveSig(n)]));

  if (state.route === 'nodes') {
    // 服务商/分组下拉是渲染时生成的：集合变了就整页重绘，避免筛选项与实际节点脱节。
    const providers = [...new Set(nodes.map((n) => n.provider).filter(Boolean))].sort();
    const groups = [...new Set(nodes.map((n) => n.group).filter(Boolean))].sort();
    const provOpts = $$('#filterProvider option').slice(1).map((o) => o.value);
    const groupOpts = $$('#filterGroup option').slice(1).map((o) => o.value);
    if (provOpts.join('\n') !== providers.join('\n') || groupOpts.join('\n') !== groups.join('\n')) return false;

    const list = filteredNodes(nodes);
    const rows = $$('.nodes-table tbody tr[data-node]');
    if (rows.length !== list.length) return false;
    const rowById = new Map(rows.map((tr) => [tr.dataset.node, tr]));
    for (let i = 0; i < rows.length; i++) if (rows[i].dataset.node !== list[i].id) return false;
    // 筛选时增删的节点可能不改变可见行，但「x / y 台」的总数会变。
    const countMeta = document.getElementById('nodesCountMeta');
    if (countMeta) countMeta.textContent = `${list.length}/${nodes.length}${tr(" 台")}`;
    for (const n of list) {
      if (state.liveNodeSig.get(n.id) === sigs.get(n.id)) continue;
      if (!applyLiveCells(rowById.get(n.id), nodesRowCells(n))) return false;
    }
    rememberLiveNodes(nodes, sigs);
    return true;
  }

  if (state.route !== 'overview') return false;

  const groups = overviewGroups(nodes);
  const order = groups.flatMap((r) => r.ns.map((n) => n.id));
  const rows = $$('.node-table tbody tr[data-node]');
  if (rows.length !== order.length) return false;
  const rowById = new Map(rows.map((tr) => [tr.dataset.node, tr]));
  for (let i = 0; i < rows.length; i++) if (rows[i].dataset.node !== order[i]) return false;

  const alerting = nodes.filter((n) => n.alerts > 0);
  // 分页后 DOM 只呈现当前页切片：与切片比对而不是全量；
  // 总数变化但当前页仍有效时，仅刷新计数行而不是整页重绘。
  const alertPages = Math.max(1, Math.ceil(alerting.length / ALERT_PAGE_SIZE));
  if (!Number.isInteger(state.alertPage) || state.alertPage < 1 || state.alertPage > alertPages) return false;
  const pageSlice = alerting.slice((state.alertPage - 1) * ALERT_PAGE_SIZE, state.alertPage * ALERT_PAGE_SIZE);
  const alertEls = $$('.alert-item[data-node]');
  if (pageSlice.length !== alertEls.length) return false;
  for (let i = 0; i < alertEls.length; i++) if (alertEls[i].dataset.node !== pageSlice[i].id) return false;
  const alertMeta = $('#alertMeta');
  if (alertMeta) alertMeta.textContent = `${alerting.length}${tr(" 台节点异常")}${alertPages > 1 ? `${tr(" · 第 ")}${state.alertPage}/${alertPages}${tr(" 页")}` : ''}`;

  const kpis = $('.kpis');
  if (!kpis) return false;
  kpis.innerHTML = overviewKpisHTML(ov);
  setAlertBadge(ov.activeAlert || 0);

  const strip = $('.prov-strip');
  if (strip) {
    strip.innerHTML = provChipsHTML(groups);
    bindProvChips();
  }
  for (const r of groups) {
    const head = document.getElementById('provrow-' + r.p);
    if (!head || !head.firstElementChild) return false;
    head.firstElementChild.innerHTML = provRowInner(r);
  }

  const alertById = new Map(alerting.map((n) => [n.id, n]));
  for (const el of alertEls) el.innerHTML = alertItemInner(alertById.get(el.dataset.node));

  for (const id of order) {
    const n = byId.get(id);
    if (state.liveNodeSig.get(id) === sigs.get(id)) continue;
    if (!applyLiveCells(rowById.get(id), overviewRowCells(n))) return false;
  }
  rememberLiveNodes(nodes, sigs);
  return true;
}

const TOP_METRICS = [
  ['cpu', 'CPU', (v) => fixed(v, 1) + '%'],
  ['mem', tr("内存"), (v) => fixed(v, 1) + '%'],
  ['disk', tr("磁盘"), (v) => fixed(v, 1) + '%'],
  ['net', tr("网速"), (v) => bytes(v) + '/s'],
];

function topListHTML(trend, metric) {
  const list = (trend && trend.top && trend.top[metric]) || [];
  if (!list.length) return tr("<div class=\"empty\">暂无数据</div>");
  const fmt = (TOP_METRICS.find((m) => m[0] === metric) || TOP_METRICS[0])[2];
  const max = Math.max(...list.map((x) => x.value), 1);
  return list.map((n, i) => `
    <div class="top-row row-click" data-node="${esc(n.id)}">
      <span class="top-rank">${i + 1}</span>
      <span class="top-name" title="${esc(n.name)}">${esc(n.name)}</span>
      <span class="top-bar"><i data-s="width:${Math.max(2, (n.value / max) * 100).toFixed(1)}%"></i></span>
      <span class="top-val mono">${esc(fmt(n.value))}</span>
    </div>`).join('');
}

// fleetTrendHTML 计算机群级趋势与资源 Top。
// 数据来自 /api/overview/trend：服务端已按 5m/1h 桶聚合，
// 前端只负责画图与切换 Top 指标，不再自己合并各节点序列。
function fleetTrendHTML(trend) {
  if (!trend || !Array.isArray(trend.points) || trend.points.length < 2) return '';
  const times = trend.points.map((p) => p.t);
  const cpu = trend.points.map((p) => p.cpu);
  const mem = trend.points.map((p) => p.mem);
  const last = trend.points[trend.points.length - 1];
  const ranges = [['24h', tr("24 小时")], ['7d', tr("7 天")]];
  const metric = state.ovTopMetric || 'cpu';
  return `${tr("\n    <section class=\"section\">\n      <div class=\"section-head\">\n        <h2 class=\"section-title\">机群趋势</h2>\n        <div class=\"seg\" role=\"group\" aria-label=\"趋势时间范围\">\n          ")}${ranges.map(([k, t]) => `<button class="btn sm ${state.ovRange === k ? 'on' : ''}" data-ov-range="${k}" aria-pressed="${state.ovRange === k}">${t}</button>`).join('')}${tr("\n        </div>\n      </div>\n      <div class=\"fleet-grid\">\n        <div class=\"panel chart-panel\">\n          <div class=\"panel-head\">\n            <span>平均 CPU</span>\n            <span class=\"mono\">")}${fixed(last.cpu, 1)}%</span>
          </div>
          ${areaChart(cpu, 'var(--accent)', { times, label: 'CPU', height: 120, fmt: (v) => fixed(v, 1) + '%' })}${tr("\n        </div>\n        <div class=\"panel chart-panel\">\n          <div class=\"panel-head\">\n            <span>平均内存</span>\n            <span class=\"mono\">")}${fixed(last.mem, 1)}%</span>
          </div>
          ${areaChart(mem, 'var(--ok)', { times, label: tr("内存"), height: 120, fmt: (v) => fixed(v, 1) + '%' })}${tr("\n        </div>\n      </div>\n      <div class=\"panel top-panel\">\n        <div class=\"panel-head\">\n          <span>资源占用 Top 8</span>\n          <div class=\"seg\" role=\"group\" aria-label=\"Top 指标\">\n            ")}${TOP_METRICS.map(([k, t]) => `<button class="btn sm ${metric === k ? 'on' : ''}" data-ov-top="${k}" aria-pressed="${metric === k}">${t}</button>`).join('')}
          </div>
        </div>
        <div id="topList">${topListHTML(trend, metric)}</div>
      </div>
    </section>`;
}

export async function viewOverview() {
  const [ov, nodes, trend] = await Promise.all([
    api('/api/overview'), api('/api/nodes'),
    api('/api/overview/trend?range=' + encodeURIComponent(state.ovRange)).catch(() => null),
  ]);
  state.data.nodes = nodes;
  state.data.trend = trend;
  // 静默轮询用它判断"数据是否真的变了"，避免每次轮询都整体重绘：
  // 重绘会重建搜索框、打断输入，也会让 KPI 数字闪一下。
  state.liveSig = JSON.stringify([ov, nodes]);
  state.livePending = false;
  setAlertBadge(ov.activeAlert || 0);

  const providerRows = overviewGroups(nodes);
  const lists = providerRows.flatMap((r) => r.ns);
  const alerting = nodes.filter((n) => n.alerts > 0);
  // 分页：页码越界（数据变化后）回到第 1 页，保证渲染的切片始终有效。
  const alertPages = Math.max(1, Math.ceil(alerting.length / ALERT_PAGE_SIZE));
  if (!Number.isInteger(state.alertPage) || state.alertPage < 1 || state.alertPage > alertPages) state.alertPage = 1;
  const alertPageItems = alerting.slice((state.alertPage - 1) * ALERT_PAGE_SIZE, state.alertPage * ALERT_PAGE_SIZE);
  const alertMetaText = `${alerting.length}${tr(" 台节点异常")}${alertPages > 1 ? `${tr(" · 第 ")}${state.alertPage}/${alertPages}${tr(" 页")}` : ''}`;
  // 空状态统一带标题与下一步提示；检索无结果时提供「清除检索」按钮。
  const emptyNodes = state.search
    ? emptyForSearch(tr("节点"))
    : emptyStateHTML(tr("暂无节点"), {
      hint: tr("前往「节点」页接入第一台服务器后，这里会出现实时指标与状态。"),
      action: tr("<a class=\"btn sm\" href=\"#/nodes\">前往节点页接入</a>"),
    });

  $('#view').innerHTML = `
    <div class="kpis">${overviewKpisHTML(ov)}</div>

    ${alerting.length ? `${tr("\n    <section class=\"section\">\n      <div class=\"section-head\">\n        <h2 class=\"section-title\">正在告警</h2>\n        <span class=\"section-meta\" id=\"alertMeta\">")}${alertMetaText}</span>
      </div>
      <div class="panel">
        ${alertPageItems.map((n) => `
          <div class="alert-item" data-s="cursor:pointer" data-node="${esc(n.id)}">${alertItemInner(n)}</div>`).join('')}
        ${alertPages > 1 ? `${tr("\n        <div class=\"table-pager alert-pager\" role=\"navigation\" aria-label=\"正在告警分页\">\n          <button class=\"btn tiny\" id=\"alertPrev\" type=\"button\" aria-label=\"上一页\"")}${state.alertPage <= 1 ? ' disabled' : ''}${tr(">上一页</button>\n          <span class=\"pager-info\" aria-live=\"polite\">第 <b class=\"mono\">")}${state.alertPage}</b> / ${alertPages}${tr(" 页 · 共 ")}${alerting.length}${tr(" 台</span>\n          <button class=\"btn tiny\" id=\"alertNext\" type=\"button\" aria-label=\"下一页\"")}${state.alertPage >= alertPages ? ' disabled' : ''}${tr(">下一页</button>\n        </div>")}` : ''}
      </div>
    </section>` : ''}

    ${fleetTrendHTML(trend)}${tr("\n\n    <section class=\"section\">\n      <div class=\"section-head\">\n        <h2 class=\"section-title\">节点状态</h2>\n        ")}${sectionActions(`${lists.length}${tr(" 台 · 按服务商分组")}`, '')}
      </div>
      <div class="prov-strip">${provChipsHTML(providerRows)}${tr("</div>\n      <div class=\"table-wrap\"><table class=\"node-table\" data-page-size=\"10\">\n        <thead><tr>\n          <th>状态</th><th>节点</th><th>位置</th><th>系统</th>\n          <th class=\"num\">CPU</th><th class=\"num\">内存</th><th class=\"num\">磁盘</th>\n          <th class=\"num\">负载</th><th class=\"num\">流量 ↓/↑</th><th class=\"num\">在线</th><th>24 小时 CPU</th>\n        </tr></thead>\n        <tbody>\n          ")}${providerRows.map((r) => `
            <tr class="prov-row" id="provrow-${esc(r.p)}"><td colspan="11">${provRowInner(r)}</td></tr>
            ${r.ns.map((n) => `<tr data-node="${esc(n.id)}" data-s="cursor:pointer">${overviewRowCells(n)}</tr>`).join('')}
          `).join('') || `<tr><td colspan="11" class="cell-empty">${emptyNodes}</td></tr>`}
        </tbody>
      </table></div>
    </section>
  `;

  const wiz = $('#wizBtn');
  if (wiz) wiz.onclick = showAgentWizard;
  const aprev = $('#alertPrev');
  if (aprev) aprev.onclick = () => { if (state.alertPage > 1) { state.alertPage--; viewOverview(); } };
  const anext = $('#alertNext');
  if (anext) anext.onclick = () => { state.alertPage++; viewOverview(); };
  $$('[data-ov-range]').forEach((b) => {
    b.onclick = () => {
      if (state.ovRange === b.dataset.ovRange) return;
      state.ovRange = b.dataset.ovRange;
      viewOverview();
    };
  });
  $$('[data-ov-top]').forEach((b) => {
    b.onclick = () => {
      state.ovTopMetric = b.dataset.ovTop;
      $$('[data-ov-top]').forEach((x) => { x.classList.toggle('on', x === b); x.setAttribute('aria-pressed', x === b ? 'true' : 'false'); });
      const box = $('#topList');
      if (box) box.innerHTML = topListHTML(trend, state.ovTopMetric);
      bindNodeClicks();
    };
  });
  bindProvChips();
  bindNodeClicks();
  rememberLiveNodes(nodes);
}

export async function viewNodes() {
  // 筛选条件入 URL（#/nodes?provider=..&group=..&state=..）：刷新/分享可还原，
  // 也便于把「某分组当前离线的机器」这条链接发给未来的自己。
  // 路由只取 path 段，带查询串不会误入节点详情。
  const hq = location.hash.split('?')[1];
  if (hq) {
    const qp = new URLSearchParams(hq);
    if (qp.has('provider')) state.nodeFilter.provider = qp.get('provider') || '';
    if (qp.has('group')) state.nodeFilter.group = qp.get('group') || '';
    if (qp.has('state')) state.nodeFilter.state = qp.get('state') || '';
  }
  const nodes = state.data.nodes || await api('/api/nodes');
  state.data.nodes = nodes;
  // 角色分层：节点接入 / Nezha 迁移 / 批量操作 / 行内编辑与接入仅管理员 / 主账号可见。
  const canManage = isAdminRole();
  const providers = [...new Set(nodes.map((n) => n.provider).filter(Boolean))].sort();
  const groups = [...new Set(nodes.map((n) => n.group).filter(Boolean))].sort();
  const f = state.nodeFilter;
  // 台账里已不存在的选项自动失效，避免筛选后永远为空。
  if (f.provider && !providers.includes(f.provider)) f.provider = '';
  if (f.group && !groups.includes(f.group)) f.group = '';
  const list = filteredNodes(nodes);
  const opt = (v, label, cur) => `<option value="${esc(v)}"${v === cur ? ' selected' : ''}>${esc(label)}</option>`;
  // 状态 chips：计数基于「仅按服务商/分组过滤」的集合（ facet 口径，
  // 点进某个状态前就知道该状态有几台）；零数量的状态置灰不可点。
  const stateBase = nodes.filter((n) => (!f.provider || n.provider === f.provider) && (!f.group || n.group === f.group));
  const stateCount = (s) => stateBase.filter((n) => (n.state || (n.online ? 'online' : 'offline')) === s).length;
  const stateChips = [
    ['', tr("全部"), stateBase.length],
    ['online', tr("在线"), stateCount('online')],
    ['stale', tr("数据延迟"), stateCount('stale')],
    ['offline', tr("离线"), stateCount('offline')],
    ['no_data', tr("待接入"), stateCount('no_data')],
  ].map(([v, label, cnt]) =>
    `<button type="button" class="state-chip${f.state === v ? ' on' : ''}" data-state-chip="${v}"${cnt === 0 && v !== '' ? ' disabled' : ''}>${label} <span class="mono">${cnt}</span></button>`
  ).join('');
  // 视图模式：表格 / 卡片。首次访问按屏幕宽度给默认（移动端卡片更易读），
  // 之后记住选择。卡片模式没有复选框，批量操作条只在表格模式渲染。
  const viewMode = localStorage.getItem('rollcall-nodes-view')
    || (window.matchMedia('(max-width: 720px)').matches ? 'cards' : 'table');
  // 空状态分类：搜索无结果给「清除检索」；首次为空（无任何节点）由空状态承接页头主按钮；
  // 筛选后为空给「清除筛选」。首次为空时页头「＋ 接入节点」隐藏，避免同屏两个相同入口。
  const noNodesAtAll = nodes.length === 0;
  const emptyNodes = state.search
    ? emptyForSearch(tr("节点"))
    : noNodesAtAll
      ? emptyStateHTML(tr("还没有节点"), {
        hint: canManage ? tr("接入第一台服务器后，这里会出现实时指标、状态与历史曲线。") : tr("暂无数据，等待管理员接入节点。"),
        action: canManage ? tr("<button class=\"btn sm\" type=\"button\" id=\"emptyAddNode\">＋ 接入节点</button>") : '',
      })
      : emptyStateHTML(tr("没有符合条件的节点"), {
        hint: tr("当前筛选条件下没有节点；调整上方服务商 / 分组 / 状态筛选，或点击「重置筛选」。"),
        action: tr("<button class=\"btn sm\" type=\"button\" data-clear-node-filter>清除筛选</button>"),
      });
  // 卡片模式分块渲染：大机群在手机上不必一次性渲染上百张卡片
  const CARD_PAGE = 12;
  const cardLimit = state.nodeCardLimit > 0 ? state.nodeCardLimit : CARD_PAGE;
  const shownCards = list.slice(0, cardLimit);
  const hiddenCards = Math.max(0, list.length - shownCards.length);

  $('#view').innerHTML = `${tr("\n    <section class=\"section\">\n      <div class=\"section-head\">\n        <h2 class=\"section-title\">全部节点</h2>\n        ")}${sectionActions(`<span id="nodesCountMeta">${list.length}/${nodes.length}${tr(" 台</span>")}`, canManage && !noNodesAtAll ? tr("<button class=\"btn sm primary\" id=\"wizBtn2\" type=\"button\">＋ 接入节点</button>") : '')}${tr("\n      </div>\n      <div class=\"filter-bar\">\n        <select id=\"filterProvider\" aria-label=\"按服务商筛选\">")}${opt('', tr("全部服务商"), f.provider)}${providers.map((p) => opt(p, p, f.provider)).join('')}${tr("</select>\n        <select id=\"filterGroup\" aria-label=\"按分组筛选\">")}${opt('', tr("全部分组"), f.group)}${groups.map((g) => opt(g, g, f.group)).join('')}${tr("</select>\n        <div class=\"state-chips\" role=\"group\" aria-label=\"按状态筛选\">")}${stateChips}${tr("</div>\n        <button class=\"btn sm\" id=\"filterReset\" type=\"button\">重置筛选</button>\n        <span class=\"state-chips\" role=\"group\" aria-label=\"视图模式\">\n          <button type=\"button\" class=\"state-chip")}${viewMode === 'table' ? ' on' : ''}${tr("\" data-view-mode=\"table\" title=\"表格视图（支持批量操作）\">表格</button>\n          <button type=\"button\" class=\"state-chip")}${viewMode === 'cards' ? ' on' : ''}${tr("\" data-view-mode=\"cards\" title=\"卡片视图（移动端推荐）\">卡片</button>\n        </span>\n        ")}${(f.provider || f.group || f.state || state.search) ? `${tr("<span class=\"section-meta\">已启用筛选</span>")}` : ''}
      </div>
      ${viewMode === 'cards'
        ? `<div class="node-grid">${shownCards.map(nodeCard).join('') || `<div class="panel" data-s="grid-column:1/-1">${emptyNodes}</div>`}${hiddenCards ? `${tr("<div class=\"node-cards-more\" data-s=\"grid-column:1/-1\"><button class=\"btn sm\" id=\"nodeCardsMore\" type=\"button\">显示更多（剩余 ")}${hiddenCards}${tr(" 台）</button></div>")}` : ''}</div>
           ${canManage ? tr("<p class=\"field-hint\" data-s=\"margin-top:8px\">批量操作请切换到表格视图</p>") : ''}`
        : `
      ${canManage ? `<div id="batchBar" hidden class="batch-bar">
        <span data-s="font-size:12px;color:var(--fg-2)">${esc(tr("已选"))} <b id="batchCount" class="mono">0</b> ${esc(tr("台"))}<span id="batchScope" data-s="font-size:11.5px;color:var(--fg-3)"></span></span>
        <button class="btn tiny" id="batchClear" type="button">${esc(tr("取消选择"))}</button>
        <button class="btn tiny" id="batchSelectFiltered" type="button" hidden></button>
        <span data-s="flex:1"></span>
        <button class="btn tiny" data-batch="group" type="button">${esc(tr("改分组"))}</button>
        <button class="btn tiny" data-batch="provider" type="button">${esc(tr("改服务商"))}</button>
        <button class="btn tiny" data-batch="tags" type="button">${esc(tr("改标签"))}</button>
        <div class="batch-more">
          <button class="btn tiny" id="batchMoreBtn" type="button" aria-haspopup="true" aria-expanded="false" aria-controls="batchMoreMenu">${esc(tr("更多批量操作"))} ▾</button>
          <div class="batch-more-menu" id="batchMoreMenu" role="menu" hidden>
            <div class="batch-more-label" role="presentation">${esc(tr("资产与计费"))}</div>
            <button class="batch-more-item" role="menuitem" type="button" data-batch="expire">${esc(tr("改到期日"))}</button>
            <button class="batch-more-item" role="menuitem" type="button" data-batch="currency">${esc(tr("改币种"))}</button>
            <button class="batch-more-item" role="menuitem" type="button" data-batch="weight">${esc(tr("改权重"))}</button>
            <button class="batch-more-item" role="menuitem" type="button" data-batch="traffic">${esc(tr("改流量"))}</button>
            <div class="batch-more-label" role="presentation">${esc(tr("属性"))}</div>
            <button class="batch-more-item" role="menuitem" type="button" data-batch="region">${esc(tr("改地区"))}</button>
            <button class="batch-more-item" role="menuitem" type="button" data-batch="favorite">${esc(tr("改收藏"))}</button>
            <button class="batch-more-item" role="menuitem" type="button" data-batch="exempt">${esc(tr("告警豁免"))}</button>
            <div class="batch-more-label" role="presentation">${esc(tr("升级"))}</div>
            <button class="batch-more-item" role="menuitem" type="button" data-batch="upgrade">${esc(tr("加入升级清单"))}</button>
          </div>
        </div>
        <span class="batch-sep" aria-hidden="true"></span>
        <button class="btn tiny danger" data-batch="delete" type="button">${esc(tr("删除"))}</button>
      </div>` : ''}
      <div class="table-wrap"><table class="nodes-table" data-page-size="10">
        <thead><tr>
          ${canManage ? tr("<th class=\"col-check\"><input type=\"checkbox\" id=\"selAll\" aria-label=\"全选\"></th>") : ''}${tr("\n          <th title=\"在线 / 离线：15 分钟无上报判为离线\">状态</th><th>节点</th><th>服务商</th><th title=\"机房所在地区\">位置</th><th title=\"操作系统与内核\">系统</th>\n          <th class=\"num\" title=\"当前 CPU 使用率\">CPU</th><th class=\"num\" title=\"当前内存使用率\">内存</th><th class=\"num\" title=\"磁盘空间使用率\">磁盘</th>\n          <th class=\"num\" title=\"1 / 5 / 15 分钟平均负载\">负载</th><th class=\"num\" title=\"自上次开机起的运行时长\">运行时长</th><th class=\"num\" title=\"实时网速与计费周期用量\">流量</th>")}${canManage ? tr("<th class=\"num\">操作</th>") : ''}
        </tr></thead>
        <tbody>${list.map((n) => `<tr class="row-click" data-node="${esc(n.id)}">
            ${canManage ? `<td class="col-check"><input type="checkbox" class="row-sel" data-id="${esc(n.id)}${tr("\" aria-label=\"选择 ")}${esc(n.name)}"></td>` : ''}
            ${nodesRowCells(n)}
            ${canManage ? `<td class="num"><div class="row-actions">
              ${n.agentOutdated ? `<button class="btn tiny" data-node-upgrade="${esc(n.id)}${tr("\" title=\"获取该机器的 Agent 升级命令\">升级命令</button>")}` : ''}
              <button class="btn tiny" data-node-edit="${esc(n.id)}${tr("\">编辑</button>\n              <button class=\"btn tiny\" data-node-agent=\"")}${esc(n.id)}${tr("\">接入</button>\n            </div></td>")}` : ''}
          </tr>`).join('') || `<tr><td colspan="${canManage ? 13 : 11}" class="cell-empty">${emptyNodes}</td></tr>`}</tbody>
      </table></div>`}
    </section>`;
  bindNodeClicks();
  const cardsMore = document.getElementById('nodeCardsMore');
  if (cardsMore) cardsMore.onclick = () => { state.nodeCardLimit = cardLimit + CARD_PAGE; viewNodes(); };
  const wiz2 = document.getElementById('wizBtn2');
  if (wiz2) wiz2.onclick = showAgentWizard;
  const emptyAddNode = document.getElementById('emptyAddNode');
  if (emptyAddNode) emptyAddNode.onclick = showAgentWizard;
  // 筛选变化后把条件写回 URL（replaceState 不产生多余历史记录）。
  const syncNodesHash = () => {
    const ff = state.nodeFilter;
    const qp = new URLSearchParams();
    if (ff.provider) qp.set('provider', ff.provider);
    if (ff.group) qp.set('group', ff.group);
    if (ff.state) qp.set('state', ff.state);
    const q = qp.toString();
    history.replaceState(null, '', location.pathname + location.search + '#/nodes' + (q ? '?' + q : ''));
  };
  const bindFilter = (id, key) => {
    const el = document.getElementById(id);
    if (el) el.onchange = () => { state.nodeFilter[key] = el.value; state.nodeCardLimit = 0; syncNodesHash(); viewNodes(); };
  };
  bindFilter('filterProvider', 'provider');
  bindFilter('filterGroup', 'group');
  $$('[data-state-chip]').forEach((b) => {
    b.onclick = () => { state.nodeFilter.state = b.dataset.stateChip || ''; state.nodeCardLimit = 0; syncNodesHash(); viewNodes(); };
  });
  $$('[data-view-mode]').forEach((b) => {
    b.onclick = () => {
      localStorage.setItem('rollcall-nodes-view', b.dataset.viewMode);
      state.nodeCardLimit = 0;
      viewNodes();
    };
  });
  const resetFilters = () => {
    state.nodeFilter = { provider: '', group: '', state: '' };
    state.nodeCardLimit = 0;
    syncNodesHash();
    viewNodes();
  };
  const reset = document.getElementById('filterReset');
  if (reset) reset.onclick = resetFilters;
  $$('[data-clear-node-filter]').forEach((b) => { b.onclick = resetFilters; });
  $$('[data-node-upgrade]').forEach((b) => {
    b.onclick = (e) => {
      e.stopPropagation();
      const id = b.dataset.nodeUpgrade;
      const n = (state.data.nodes || []).find((x) => x.id === id);
      if (n) showNodeUpgrade(n).catch((err) => toast(tr("打开升级指引失败：") + err.message, 'err'));
    };
  });
  $$('[data-node-edit]').forEach((b) => {
    b.onclick = async (e) => {
      e.stopPropagation();
      try {
        await editNodeById(b.dataset.nodeEdit, viewNodes);
      } catch (err) { toast(tr("读取节点失败：") + err.message, 'err'); }
    };
  });
  $$('[data-node-agent]').forEach((b) => {
    b.onclick = async (e) => {
      e.stopPropagation();
      try {
        const n = await adminApi('/api/admin/nodes/' + encodeURIComponent(b.dataset.nodeAgent));
        showAgentConfig(n);
      } catch (err) { toast(tr("读取接入信息失败：") + err.message, 'err'); }
    };
  });
  bindBatchOps(list);
  rememberLiveNodes(nodes);
}

// bindBatchOps 节点多选与批量操作。
// 行点击仍是"进入详情"，勾选列单独处理 —— 复选框的 click 不再冒泡触发行跳转。
function bindBatchOps(list) {
  const bar = document.getElementById('batchBar');
  const count = document.getElementById('batchCount');
  if (!bar) return;
  const selAll = /** @type {HTMLInputElement | null} */ (document.getElementById('selAll'));
  const scopeEl = document.getElementById('batchScope');
  const moreBtn = document.getElementById('batchMoreBtn');
  const moreMenu = document.getElementById('batchMoreMenu');
  const selectFilteredBtn = document.getElementById('batchSelectFiltered');
  const table = bar.closest('#view') ? bar.closest('#view').querySelector('.nodes-table') : null;
  const pageSize = (table && Number(table.dataset.pageSize)) || 10;
  const allChecks = () => /** @type {HTMLInputElement[]} */ ($$('.row-sel'));
  const rowOf = (c) => c.closest('tr');
  const visibleOf = (c) => { const tr = rowOf(c); return !!tr && tr.style.display !== 'none'; };
  const checked = () => allChecks().filter((c) => c.checked).map((c) => c.dataset.id);
  const closeMore = () => {
    if (moreMenu) moreMenu.hidden = true;
    if (moreBtn) moreBtn.setAttribute('aria-expanded', 'false');
  };
  const sync = () => {
    const all = allChecks();
    const vis = all.filter(visibleOf);
    const ids = all.filter((c) => c.checked).map((c) => c.dataset.id);
    const visChecked = vis.filter((c) => c.checked).length;
    bar.hidden = ids.length === 0;
    if (count) count.textContent = String(ids.length);
    // 全选框只代表「当前页」：部分选中显示半选，整页选中才打勾。
    if (selAll) {
      selAll.checked = vis.length > 0 && visChecked === vis.length;
      selAll.indeterminate = visChecked > 0 && visChecked < vis.length;
    }
    // 跨页计数：选中的行分布在几个分页上。
    if (scopeEl) {
      const pages = new Set();
      all.forEach((c, i) => { if (c.checked) pages.add(Math.floor(i / pageSize)); });
      scopeEl.textContent = pages.size > 1 ? `${tr(" · 跨 ")}${pages.size}${tr(" 页")}` : '';
    }
    // 整页选中但仍有关键筛选结果未选时，给出「选择全部 N 条筛选结果」文字链式按钮。
    if (selectFilteredBtn) {
      const showAll = vis.length > 0 && visChecked === vis.length && ids.length < all.length;
      selectFilteredBtn.hidden = !showAll;
      if (showAll) selectFilteredBtn.textContent = `${tr("选择全部 ")}${all.length}${tr(" 条筛选结果")}`;
    }
  };
  allChecks().forEach((c) => {
    c.onclick = (e) => { e.stopPropagation(); sync(); };
  });
  if (selAll) {
    selAll.onclick = (e) => {
      e.stopPropagation();
      // 表头复选框 = 当前页全选（不是全量），跨页全选用「选择全部 N 条筛选结果」。
      allChecks().filter(visibleOf).forEach((c) => { c.checked = selAll.checked; });
      sync();
    };
  }
  const clearBtn = document.getElementById('batchClear');
  if (clearBtn) clearBtn.onclick = () => { allChecks().forEach((c) => { c.checked = false; }); closeMore(); sync(); };
  if (selectFilteredBtn) selectFilteredBtn.onclick = () => { allChecks().forEach((c) => { c.checked = true; }); sync(); };
  if (moreBtn && moreMenu) {
    moreBtn.onclick = (e) => {
      e.stopPropagation();
      const open = moreMenu.hidden;
      moreMenu.hidden = !open;
      moreBtn.setAttribute('aria-expanded', open ? 'true' : 'false');
    };
    document.addEventListener('click', (e) => {
      if (moreMenu.hidden) return;
      const t = /** @type {Node} */ (e.target);
      if (t === moreBtn || moreBtn.contains(t) || moreMenu.contains(t)) return;
      closeMore();
    });
    document.addEventListener('keydown', (e) => { if (e.key === 'Escape' && !moreMenu.hidden) { closeMore(); moreBtn.focus(); } });
  }
  const reload = () => { state.data.nodes = null; viewNodes(); };
  const PROMPTS = {
    group: { label: tr("新分组名"), ph: tr("例如：prod"), def: '' },
    provider: { label: tr("服务商"), ph: tr("例如：棉花云"), def: '' },
    region: { label: tr("地区"), ph: tr("例如：香港"), def: '' },
    expire: { label: tr("到期日（YYYY-MM-DD，留空清除）"), ph: '2027-01-31', def: '' },
    currency: { label: tr("币种（USD / CNY）"), ph: 'USD', def: 'USD' },
  };
  $$('[data-batch]').forEach((b) => {
    b.onclick = async (e) => {
      e.stopPropagation();
      const ids = checked();
      if (!ids.length) { toast(tr("请先勾选节点"), 'err'); return; }
      const action = b.dataset.batch;
      closeMore();
      if (action === 'delete') {
        const names = ids.map((id) => { const n = list.find((x) => x.id === id); return n ? n.name : id; });
        if (!(await modalConfirm(`${tr("删除节点 · ")}${ids.length}${tr(" 台")}`,
          `${tr("确认删除 ")}${ids.length}${tr(" 台节点？\n\n")}${names.join('、')}${tr("\n\n历史数据会一并删除，且无法恢复。")}`,
          { danger: true, okText: `${tr("删除 ")}${ids.length}${tr(" 台节点")}` }))) return;
        try {
          const res = await adminApi('/api/admin/nodes/batch', {
            method: 'POST',
            body: JSON.stringify({ ids, action: 'delete' }),
          });
          toast(`${tr("已删除 ")}${res.changed}${tr(" 台节点")}`);
          reload();
        } catch (err) { toast(tr("删除失败：") + err.message, 'err'); }
        return;
      }
      if (action === 'upgrade') { openUpgradeBatchDialog(list, ids, reload); return; }
      if (action === 'traffic') { openBatchTrafficDialog(ids, reload); return; }
      if (action === 'tags') { openBatchTagsDialog(ids, reload); return; }
      if (action === 'favorite') { openBatchFavoriteDialog(ids, reload); return; }
      if (action === 'exempt') { openBatchExemptDialog(ids, reload); return; }
      if (action === 'weight') {
        const v = await modalPrompt(tr("修改排序权重"), tr("排序权重（-1000–1000，数字越小越靠前）"), {
          type: 'number', value: '0', min: -1000, max: 1000,
          hint: `${tr("将应用到 ")}${ids.length}${tr(" 台节点")}`,
        });
        if (v === null) return;
        const weight = Number(v);
        if (!Number.isInteger(weight) || weight < -1000 || weight > 1000) {
          toast(tr("请输入 -1000 到 1000 之间的整数"), 'err'); return;
        }
        try {
          await adminApi('/api/admin/nodes/batch', {
            method: 'POST',
            body: JSON.stringify({ ids, action: 'weight', weight }),
          });
          toast(`${tr("已更新 ")}${ids.length}${tr(" 台节点")}`);
          reload();
        } catch (err) { toast(tr("批量操作失败：") + err.message, 'err'); }
        return;
      }
      const p = PROMPTS[action];
      if (!p) return;
      const v = await modalPrompt(tr("批量修改"), p.label, {
        value: p.def, placeholder: p.ph, hint: `${tr("将应用到 ")}${ids.length}${tr(" 台节点")}`,
      });
      if (v === null) return;
      try {
        await adminApi('/api/admin/nodes/batch', {
          method: 'POST',
          body: JSON.stringify({ ids, action, value: v }),
        });
        toast(`${tr("已更新 ")}${ids.length}${tr(" 台节点")}`);
        reload();
      } catch (err) { toast(tr("批量操作失败：") + err.message, 'err'); }
    };
  });
  sync();
}

// 批量对话框共用提交逻辑：成功后关闭并刷新节点列表。
function batchDialog(ids, title, bodyHTML, after, buildBody) {
  const dlg = openDialog(title + ' · ' + ids.length + tr(" 台"), `
    <form id="batchForm" class="form-stack">
      ${bodyHTML}${tr("\n      <div class=\"form-actions\">\n        <button class=\"btn\" type=\"button\" data-close>取消</button>\n        <button class=\"btn primary\" type=\"submit\">应用到 ")}${ids.length}${tr(" 台</button>\n      </div>\n    </form>")}`);
  const f = dlg.querySelector('#batchForm');
  f.onsubmit = async (ev) => {
    ev.preventDefault();
    try {
      await adminApi('/api/admin/nodes/batch', {
        method: 'POST',
        body: JSON.stringify(Object.assign({ ids }, buildBody(f))),
      });
      dlg.close();
      toast(tr("已更新 ") + ids.length + tr(" 台节点"));
      (after || (() => {}))();
    } catch (err) { toast(tr("批量操作失败：") + err.message, 'err'); }
  };
}

// openTrafficAdjustDialog 人工校正本周期已用流量。
// 场景：月中才配好重置日、或机器从别处迁移过来，服务端没见过本周期已跑掉的量，
// 不补录就永远和服务商面板对不上。填一次即可，之后的增量会继续累加。
// loginStateHtml 渲染 Agent 自报的 wtmp 采集状态。
//
// 刻意不写"正常/异常"这种判定：这批节点上实测到的两种情况（wtmp 多日未写、
// 或只写 LOGIN_PROCESS 没有登录记录）在数据上无法与"最近确实没人登录"区分。
// 摆事实 + 一句自查提示，比给一个可能是错的结论有用。
export function loginStateHtml(n) {
  const st = n.loginState || '';
  if (!st) {
    return tr("<span class=\"badge mute\">未上报</span> Agent 较旧（v1.19.1+ 才报状态）");
  }
  if (st === 'unavailable') {
    return tr("<span class=\"badge crit\">不可用</span> 读不到 /var/log/wtmp，本机不会有登录告警");
  }
  const age = Number(n.loginAge == null ? -1 : n.loginAge);
  const last = Number(n.loginLastTs || 0);
  const now = Math.floor(Date.now() / 1000);
  const wrote = age >= 0 ? `${tr("最后写入 ")}${ago(now - age)}${tr("前")}` : tr("写入时间未知");
  const seen = last > 0
    ? `${tr("最后一条登录记录 ")}${ago(last)}${tr("前")}`
    : tr("窗口内没有登录记录");
  // 登录记录超过一天没更新、或压根没有：给出自查提示（不判定为故障）
  const suspicious = last === 0 || (now - last) > 86400;
  const badge = suspicious ? tr("<span class=\"badge warn\">待确认</span>") : tr("<span class=\"badge ok\">有记录</span>");
  const hint = suspicious
    ? tr("若你刚登录过这台机器而这里没更新，说明本机 sshd 没把登录写进 wtmp")
    : '';
  return `${badge} ${wrote} · ${seen}${hint ? ` <span class="muted">${hint}</span>` : ''}`;
}

export function openTrafficAdjustDialog(nodeId, currentUsed, after) {
  const gb = (currentUsed / (1024 ** 3)).toFixed(2);
  const d = openDialog(tr("校正本周期已用流量"), `${tr("\n    <p class=\"modal-text\">按服务商面板上的数字填一次即可；写入后 Agent 的增量会继续在它之上累加。</p>\n    <div class=\"field\">\n      <span class=\"field-label\">本期已用（GB）</span>\n      <input id=\"adjGb\" type=\"number\" step=\"0.01\" min=\"0\" value=\"")}${gb}${tr("\">\n      <p class=\"field-hint\">当前记录 ")}${bytes(currentUsed)}${tr(" · 填 0 表示本周期归零重算</p>\n    </div>\n    <div class=\"form-actions\">\n      <button class=\"btn\" type=\"button\" data-close>取消</button>\n      <button class=\"btn primary\" type=\"button\" id=\"adjOk\">写入</button>\n    </div>")}`);
  d.querySelector('#adjOk').onclick = async () => {
    const val = Number(d.querySelector('#adjGb').value);
    if (!Number.isFinite(val) || val < 0) { toast(tr("请填写非负数字"), 'err'); return; }
    try {
      const r = await adminApi(`/api/admin/nodes/${encodeURIComponent(nodeId)}/traffic-adjust`, {
        method: 'POST', body: JSON.stringify({ usedGb: val }),
      });
      d.close();
      toast(`${tr("已校正为 ")}${bytes(r.after)}`);
      if (after) after();
    } catch (err) {
      toast(tr("校正失败：") + err.message, 'err');
    }
  };
}

function openBatchTrafficDialog(ids, after) {
  batchDialog(ids, tr("批量设置流量配额"), `
    <div class="grid-2">
      ${field(tr("月度配额（GB，0 = 不限制）"), 'trafficQuotaGb', '', { type: 'number', placeholder: '0' })}
      ${field(tr("重置日"), 'trafficResetDay', '1', { type: 'number', hint: tr("每月 1–28 日") })}
    </div>
    ${selectField(tr("计费口径"), 'trafficMode', 'sum', TRAFFIC_MODES.map((x) => ({ v: x.v, t: x.t })))}${tr("\n    <div class=\"field-hint\">按商家计费方式选择：双边计费用「收发合计」，只算单向用对应单边口径。配额归零表示不限制。</div>")}`,
  after, (f) => ({
    trafficQuotaGb: Number(f.trafficQuotaGb.value) || 0,
    trafficResetDay: Number(f.trafficResetDay.value) || 0,
    trafficMode: f.trafficMode.value || 'sum',
  }));
}

function openBatchTagsDialog(ids, after) {
  batchDialog(ids, tr("批量修改标签"), `
    ${selectField(tr("操作"), 'tagMode', 'add', [
      { v: 'add', t: tr("追加标签") }, { v: 'remove', t: tr("移除标签") }, { v: 'replace', t: tr("替换全部标签") },
    ])}
    ${field(tr("标签"), 'tags', '', { placeholder: tr("cn2, 高防"), hint: tr("逗号分隔，最多 8 个；移除时不存在的标签会被忽略") })}`,
  after, (f) => ({
    tagMode: f.tagMode.value,
    tags: splitTags(f.tags.value),
  }));
}

function openBatchFavoriteDialog(ids, after) {
  batchDialog(ids, tr("批量设置收藏"), `
    ${selectField(tr("收藏状态"), 'favorite', '1', [
      { v: '1', t: tr("设为收藏（对比页优先展示）") }, { v: '0', t: tr("取消收藏") },
    ])}`,
  after, (f) => ({ favorite: f.favorite.value === '1' }));
}

function openBatchExemptDialog(ids, after) {
  batchDialog(ids, tr("批量设置告警豁免"), `
    ${selectField(tr("豁免状态"), 'exempt', '1', [
      { v: '1', t: tr("开启豁免（不再评估任何指标规则，既有告警关闭）") }, { v: '0', t: tr("关闭豁免（恢复正常评估）") },
    ])}`,
  after, (f) => ({ alertExempt: f.exempt.value === '1' }));
}
