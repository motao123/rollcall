/* Rollcall 管理台模块（按原 app.js 分区行号切分，浏览器按加载顺序执行）
 * 零构建链：这些文件由 go:embed 直接分发，无打包/转译步骤。
 * 加载顺序见 index.html：app-core → app-tables → app-ui → app-views → app-settings → app.js
 */
'use strict';
/* ---------------- 视图 ---------------- */

function setAlertBadge(n) {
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
    const p = n.provider || '未分类';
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
  const countParts = [`在线 ${ov.online}`];
  if (ov.stale) countParts.push(`数据延迟 ${ov.stale}`);
  if (ov.offline) countParts.push(`离线 ${ov.offline}`);
  if (ov.noData) countParts.push(`待接入 ${ov.noData}`);
  return `
      ${kpi('节点总数', ov.nodes, '', countParts.join(' · '))}
      ${kpi('活跃告警', ov.activeAlert, '', ov.activeAlert > 0 ? '需关注' : '全部正常')}
      ${kpi('平均 CPU', ov.avgCpu.toFixed(1), '%', '在线节点均值')}
      ${kpi('平均内存', ov.avgMem.toFixed(1), '%', '在线节点均值')}
      ${kpi('服务探测', `${ov.services - ov.svcDown}/${ov.services}`, '', ov.svcDown > 0 ? `${ov.svcDown} 个不可用` : '全部可用')}
      ${kpi('实时速率', '↓' + rate(ov.rateIn || 0) + '/s', '', '↑ ' + rate(ov.rateOut || 0) + '/s')}
      ${kpi('本周期流量', bytes(ov.periodUsed || 0), '', (ov.periodQuota || 0) > 0 ? `${((ov.periodUsed || 0) / ov.periodQuota * 100).toFixed(1)}% / ${bytes(ov.periodQuota)}` : '未设配额')}
      ${kpi('月度成本', '$' + ov.monthlyCost.toFixed(1), '', `${expiring.length} 台 30 天内到期`)}
      ${kpi('剩余价值', '$' + (ov.remainingValue || 0).toFixed(0), '', '未到期资产按剩余天数折算')}`;
}

function alertItemInner(n) {
  const sev = n.state === 'offline' || n.state === 'no_data' ? 'critical' : 'warn';
  const detail = n.state === 'stale'
    ? `数据延迟 · 最后上报 ${ago(n.lastSeen)}`
    : !n.online
      ? `已失联 · 最后上报 ${ago(n.lastSeen)}`
      : `CPU ${(n.latest.cpuPct || 0).toFixed(0)}% · 内存 ${pct(n.latest.memUsed, n.latest.memTotal).toFixed(0)}% · 磁盘 ${pct(n.latest.diskUsed, n.latest.diskTotal).toFixed(0)}%`;
  return `<div class="alert-bar ${sev}"></div>
            <div class="alert-main">
              <div class="alert-title">${esc(n.name)}<span class="badge ${sev === 'critical' ? 'crit' : 'warn'}">${n.alerts} 条</span></div>
              <div class="alert-msg">${detail}</div>
            </div>`;
}

function provChipsHTML(rows) {
  return rows.map((r) => `
          <button class="prov-chip" data-prov="${esc(r.p)}" title="CPU 均值 ${r.cpu.toFixed(0)}%">
            <span class="prov-name">${esc(r.p)}</span>
            <span class="prov-cnt">${r.online}/${r.ns.length}</span>
          </button>`).join('');
}

function provRowInner(r) {
  return `<span class="prov-title">${esc(r.p)}</span>
              <span class="prov-meta">${r.ns.length} 台 · 在线 ${r.online} · CPU 均值 ${r.cpu.toFixed(0)}%</span>`;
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
  const days = n.expireAt ? Math.ceil((new Date(n.expireAt) - Date.now()) / 86400000) : null;
  return `<td data-cell="state"><span class="dot ${st.tone}"></span> <span class="state-text">${st.text}</span></td>
            <td class="strong" data-cell="name">${esc(n.name)}${days != null && days <= 30 ? ` <span class="badge ${days < 0 ? 'crit' : days <= 7 ? 'crit' : 'warn'}" title="到期 ${esc(n.expireAt)}">${days < 0 ? '已过期' : days + ' 天'}</span>` : ''}${n.agentOutdated ? ` <span class="badge warn" title="Agent ${esc(n.agentVersion || '')} 低于控制端">可升级</span>` : ''}</td>
            <td data-cell="region">${esc(n.region || '—')}</td>
            <td style="font-size:11.5px" data-cell="os">${esc(n.host?.os || '—')}</td>
            <td class="num" data-cell="cpu">${tbar(cpu)}</td>
            <td class="num" data-cell="mem">${tbar(mem, 80, 92)}</td>
            <td class="num" data-cell="disk">${tbar(disk, 80, 90)}</td>
            <td class="num mono" data-cell="load">${hasData ? (n.latest.load1 || 0).toFixed(2) : '—'}</td>
            <td class="num mono" style="font-size:11px" data-cell="traffic">${hasData ? bytes(n.latest.netRx) + ' / ' + bytes(n.latest.netTx) : '—'}</td>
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
            <td class="strong" data-cell="name">${esc(n.name)}${n.agentOutdated ? ` <span class="badge warn badge-click" data-node-upgrade="${esc(n.id)}" title="Agent ${esc(n.agentVersion || '')} 低于控制端 ${esc(state.serverVersion || '')} —— 点击获取该机器的升级命令">可升级</span>` : ''}</td>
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
function patchLive(ov, nodes) {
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
    if (countMeta) countMeta.textContent = `${list.length}/${nodes.length} 台`;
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
  if (alertMeta) alertMeta.textContent = `${alerting.length} 台节点异常${alertPages > 1 ? ` · 第 ${state.alertPage}/${alertPages} 页` : ''}`;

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
  ['mem', '内存', (v) => fixed(v, 1) + '%'],
  ['disk', '磁盘', (v) => fixed(v, 1) + '%'],
  ['net', '网速', (v) => bytes(v) + '/s'],
];

function topListHTML(trend, metric) {
  const list = (trend && trend.top && trend.top[metric]) || [];
  if (!list.length) return '<div class="empty">暂无数据</div>';
  const fmt = (TOP_METRICS.find((m) => m[0] === metric) || TOP_METRICS[0])[2];
  const max = Math.max(...list.map((x) => x.value), 1);
  return list.map((n, i) => `
    <div class="top-row row-click" data-node="${esc(n.id)}">
      <span class="top-rank">${i + 1}</span>
      <span class="top-name" title="${esc(n.name)}">${esc(n.name)}</span>
      <span class="top-bar"><i style="width:${Math.max(2, (n.value / max) * 100).toFixed(1)}%"></i></span>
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
  const ranges = [['24h', '24 小时'], ['7d', '7 天']];
  const metric = state.ovTopMetric || 'cpu';
  return `
    <section class="section">
      <div class="section-head">
        <h2 class="section-title">机群趋势</h2>
        <div class="seg" role="group" aria-label="趋势时间范围">
          ${ranges.map(([k, t]) => `<button class="btn sm ${state.ovRange === k ? 'primary' : ''}" data-ov-range="${k}">${t}</button>`).join('')}
        </div>
      </div>
      <div class="fleet-grid">
        <div class="panel chart-panel">
          <div class="panel-head">
            <span>平均 CPU</span>
            <span class="mono">${fixed(last.cpu, 1)}%</span>
          </div>
          ${areaChart(cpu, 'var(--accent)', { times, label: 'CPU', height: 120, fmt: (v) => fixed(v, 1) + '%' })}
        </div>
        <div class="panel chart-panel">
          <div class="panel-head">
            <span>平均内存</span>
            <span class="mono">${fixed(last.mem, 1)}%</span>
          </div>
          ${areaChart(mem, 'var(--ok)', { times, label: '内存', height: 120, fmt: (v) => fixed(v, 1) + '%' })}
        </div>
      </div>
      <div class="panel top-panel">
        <div class="panel-head">
          <span>资源占用 Top 8</span>
          <div class="seg" role="group" aria-label="Top 指标">
            ${TOP_METRICS.map(([k, t]) => `<button class="btn sm ${metric === k ? 'primary' : ''}" data-ov-top="${k}">${t}</button>`).join('')}
          </div>
        </div>
        <div id="topList">${topListHTML(trend, metric)}</div>
      </div>
    </section>`;
}

async function viewOverview() {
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
  const alertMetaText = `${alerting.length} 台节点异常${alertPages > 1 ? ` · 第 ${state.alertPage}/${alertPages} 页` : ''}`;

  $('#view').innerHTML = `
    <div class="kpis">${overviewKpisHTML(ov)}</div>

    ${alerting.length ? `
    <section class="section">
      <div class="section-head">
        <h2 class="section-title">正在告警</h2>
        <span class="section-meta" id="alertMeta">${alertMetaText}</span>
      </div>
      <div class="panel">
        ${alertPageItems.map((n) => `
          <div class="alert-item" style="cursor:pointer" data-node="${esc(n.id)}">${alertItemInner(n)}</div>`).join('')}
        ${alertPages > 1 ? `
        <div style="display:flex;align-items:center;gap:10px;margin-top:10px">
          <button class="btn tiny" id="alertPrev" type="button"${state.alertPage <= 1 ? ' disabled' : ''}>‹ 上一页</button>
          <span class="section-meta">${state.alertPage} / ${alertPages}</span>
          <button class="btn tiny" id="alertNext" type="button"${state.alertPage >= alertPages ? ' disabled' : ''}>下一页 ›</button>
        </div>` : ''}
      </div>
    </section>` : ''}

    ${fleetTrendHTML(trend)}

    <section class="section">
      <div class="section-head">
        <h2 class="section-title">节点状态</h2>
        ${sectionActions(`${lists.length} 台 · 按服务商分组`, '<button class="btn sm primary" id="wizBtn">＋ 接入节点</button>')}
      </div>
      <div class="prov-strip">${provChipsHTML(providerRows)}</div>
      <div class="table-wrap"><table class="node-table" data-page-size="10">
        <thead><tr>
          <th>状态</th><th>节点</th><th>位置</th><th>系统</th>
          <th class="num">CPU</th><th class="num">内存</th><th class="num">磁盘</th>
          <th class="num">负载</th><th class="num">流量 ↓/↑</th><th class="num">在线</th><th>24 小时 CPU</th>
        </tr></thead>
        <tbody>
          ${providerRows.map((r) => `
            <tr class="prov-row" id="provrow-${esc(r.p)}"><td colspan="11">${provRowInner(r)}</td></tr>
            ${r.ns.map((n) => `<tr data-node="${esc(n.id)}" style="cursor:pointer">${overviewRowCells(n)}</tr>`).join('')}
          `).join('') || `<tr><td colspan="11"><div class="empty">没有匹配的节点</div></td></tr>`}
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
      $$('[data-ov-top]').forEach((x) => x.classList.toggle('primary', x === b));
      const box = $('#topList');
      if (box) box.innerHTML = topListHTML(trend, state.ovTopMetric);
      bindNodeClicks();
    };
  });
  bindProvChips();
  bindNodeClicks();
  rememberLiveNodes(nodes);
}

async function viewNodes() {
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
    ['', '全部', stateBase.length],
    ['online', '在线', stateCount('online')],
    ['stale', '数据延迟', stateCount('stale')],
    ['offline', '离线', stateCount('offline')],
    ['no_data', '待接入', stateCount('no_data')],
  ].map(([v, label, cnt]) =>
    `<button type="button" class="state-chip${f.state === v ? ' on' : ''}" data-state-chip="${v}"${cnt === 0 && v !== '' ? ' disabled' : ''}>${label} <span class="mono">${cnt}</span></button>`
  ).join('');
  // 视图模式：表格 / 卡片。首次访问按屏幕宽度给默认（移动端卡片更易读），
  // 之后记住选择。卡片模式没有复选框，批量操作条只在表格模式渲染。
  const viewMode = localStorage.getItem('rollcall-nodes-view')
    || (window.matchMedia('(max-width: 720px)').matches ? 'cards' : 'table');

  $('#view').innerHTML = `
    <section class="section">
      <div class="section-head">
        <h2 class="section-title">全部节点</h2>
        ${sectionActions(`<span id="nodesCountMeta">${list.length}/${nodes.length} 台</span>`, '<button class="btn sm" id="nezhaBtn" type="button">⇩ 从 Nezha 迁移</button><button class="btn sm primary" id="wizBtn2">＋ 接入节点</button>')}
      </div>
      <div class="filter-bar">
        <select id="filterProvider" aria-label="按服务商筛选">${opt('', '全部服务商', f.provider)}${providers.map((p) => opt(p, p, f.provider)).join('')}</select>
        <select id="filterGroup" aria-label="按分组筛选">${opt('', '全部分组', f.group)}${groups.map((g) => opt(g, g, f.group)).join('')}</select>
        <div class="state-chips" role="group" aria-label="按状态筛选">${stateChips}</div>
        <button class="btn sm" id="filterReset" type="button">重置筛选</button>
        <span class="state-chips" role="group" aria-label="视图模式">
          <button type="button" class="state-chip${viewMode === 'table' ? ' on' : ''}" data-view-mode="table" title="表格视图（支持批量操作）">表格</button>
          <button type="button" class="state-chip${viewMode === 'cards' ? ' on' : ''}" data-view-mode="cards" title="卡片视图（移动端推荐）">卡片</button>
        </span>
        ${(f.provider || f.group || f.state || state.search) ? `<span class="section-meta">已启用筛选</span>` : ''}
      </div>
      ${viewMode === 'cards'
        ? `<div class="node-grid">${list.map(nodeCard).join('') || '<div class="empty" style="grid-column:1/-1">没有匹配的节点</div>'}</div>
           <p class="field-hint" style="margin-top:8px">批量操作请切换到表格视图</p>`
        : `
      <div id="batchBar" hidden class="batch-bar">
        <span style="font-size:12px;color:var(--fg-2)">已选 <b id="batchCount" class="mono">0</b> 台</span>
        <span style="flex:1"></span>
        <button class="btn tiny" data-batch="group">改分组</button>
        <button class="btn tiny" data-batch="provider">改服务商</button>
        <button class="btn tiny" data-batch="region">改地区</button>
        <button class="btn tiny" data-batch="expire">改到期日</button>
        <button class="btn tiny" data-batch="currency">改币种</button>
        <button class="btn tiny" data-batch="weight">改权重</button>
        <button class="btn tiny" data-batch="favorite">改收藏</button>
        <button class="btn tiny" data-batch="exempt">告警豁免</button>
        <button class="btn tiny" data-batch="traffic">改流量</button>
        <button class="btn tiny" data-batch="tags">改标签</button>
        <button class="btn tiny" data-batch="upgrade">加入升级清单</button>
        <button class="btn tiny danger" data-batch="delete">删除</button>
      </div>
      <div class="table-wrap"><table class="nodes-table" data-page-size="10">
        <thead><tr>
          <th class="col-check"><input type="checkbox" id="selAll" aria-label="全选"></th>
          <th title="在线 / 离线：15 分钟无上报判为离线">状态</th><th>节点</th><th>服务商</th><th title="机房所在地区">位置</th><th title="操作系统与内核">系统</th>
          <th class="num" title="当前 CPU 使用率">CPU</th><th class="num" title="当前内存使用率">内存</th><th class="num" title="磁盘空间使用率">磁盘</th>
          <th class="num" title="1 / 5 / 15 分钟平均负载">负载</th><th class="num" title="自上次开机起的运行时长">运行时长</th><th class="num" title="实时网速与计费周期用量">流量</th><th class="num">操作</th>
        </tr></thead>
        <tbody>${list.map((n) => `<tr class="row-click" data-node="${esc(n.id)}">
            <td><input type="checkbox" class="row-sel" data-id="${esc(n.id)}" aria-label="选择 ${esc(n.name)}"></td>
            ${nodesRowCells(n)}
            <td class="num"><div class="row-actions">
              ${n.agentOutdated ? `<button class="btn tiny primary" data-node-upgrade="${esc(n.id)}" title="获取该机器的 Agent 升级命令">升级</button>` : ''}
              <button class="btn tiny" data-node-edit="${esc(n.id)}">编辑</button>
              <button class="btn tiny" data-node-agent="${esc(n.id)}">接入</button>
            </div></td>
          </tr>`).join('') || `<tr><td colspan="13"><div class="empty">没有匹配的节点</div></td></tr>`}</tbody>
      </table></div>`}
    </section>`;
  bindNodeClicks();
  const wiz2 = document.getElementById('wizBtn2');
  if (wiz2) wiz2.onclick = showAgentWizard;
  const nzBtn = document.getElementById('nezhaBtn');
  if (nzBtn) nzBtn.onclick = showNezhaImport;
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
    if (el) el.onchange = () => { state.nodeFilter[key] = el.value; syncNodesHash(); viewNodes(); };
  };
  bindFilter('filterProvider', 'provider');
  bindFilter('filterGroup', 'group');
  $$('[data-state-chip]').forEach((b) => {
    b.onclick = () => { state.nodeFilter.state = b.dataset.stateChip || ''; syncNodesHash(); viewNodes(); };
  });
  $$('[data-view-mode]').forEach((b) => {
    b.onclick = () => {
      localStorage.setItem('rollcall-nodes-view', b.dataset.viewMode);
      viewNodes();
    };
  });
  const reset = document.getElementById('filterReset');
  if (reset) reset.onclick = () => {
    state.nodeFilter = { provider: '', group: '', state: '' };
    syncNodesHash();
    viewNodes();
  };
  $$('[data-node-upgrade]').forEach((b) => {
    b.onclick = (e) => {
      e.stopPropagation();
      const id = b.dataset.nodeUpgrade;
      const n = (state.data.nodes || []).find((x) => x.id === id);
      if (n) showNodeUpgrade(n).catch((err) => toast('打开升级指引失败：' + err.message, 'err'));
    };
  });
  $$('[data-node-edit]').forEach((b) => {
    b.onclick = async (e) => {
      e.stopPropagation();
      try {
        await editNodeById(b.dataset.nodeEdit, viewNodes);
      } catch (err) { toast('读取节点失败：' + err.message, 'err'); }
    };
  });
  $$('[data-node-agent]').forEach((b) => {
    b.onclick = async (e) => {
      e.stopPropagation();
      try {
        const n = await adminApi('/api/admin/nodes/' + encodeURIComponent(b.dataset.nodeAgent));
        showAgentConfig(n);
      } catch (err) { toast('读取接入信息失败：' + err.message, 'err'); }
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
  const checked = () => $$('.row-sel').filter((c) => c.checked).map((c) => c.dataset.id);
  const sync = () => {
    const ids = checked();
    bar.hidden = ids.length === 0;
    if (count) count.textContent = String(ids.length);
  };
  $$('.row-sel').forEach((c) => {
    c.onclick = (e) => { e.stopPropagation(); sync(); };
  });
  const selAll = document.getElementById('selAll');
  if (selAll) {
    selAll.onclick = (e) => {
      e.stopPropagation();
      $$('.row-sel').forEach((c) => { c.checked = selAll.checked; });
      sync();
    };
  }
  const reload = () => { state.data.nodes = null; viewNodes(); };
  const PROMPTS = {
    group: { label: '新分组名', ph: '例如：prod', def: '' },
    provider: { label: '服务商', ph: '例如：棉花云', def: '' },
    region: { label: '地区', ph: '例如：香港', def: '' },
    expire: { label: '到期日（YYYY-MM-DD，留空清除）', ph: '2027-01-31', def: '' },
    currency: { label: '币种（USD / CNY）', ph: 'USD', def: 'USD' },
  };
  $$('[data-batch]').forEach((b) => {
    b.onclick = async (e) => {
      e.stopPropagation();
      const ids = checked();
      if (!ids.length) { toast('请先勾选节点', 'err'); return; }
      const action = b.dataset.batch;
      if (action === 'delete') {
        const names = ids.map((id) => { const n = list.find((x) => x.id === id); return n ? n.name : id; });
        if (!(await modalConfirm('批量删除节点',
          `确认删除 ${ids.length} 台节点？\n\n${names.join('、')}\n\n历史数据会一并删除，且无法恢复。`,
          { danger: true, okText: '删除' }))) return;
        try {
          const res = await adminApi('/api/admin/nodes/batch', {
            method: 'POST',
            body: JSON.stringify({ ids, action: 'delete' }),
          });
          toast(`已删除 ${res.changed} 台节点`);
          reload();
        } catch (err) { toast('删除失败：' + err.message, 'err'); }
        return;
      }
      if (action === 'upgrade') { openUpgradeBatchDialog(list, ids, reload); return; }
      if (action === 'traffic') { openBatchTrafficDialog(ids, reload); return; }
      if (action === 'tags') { openBatchTagsDialog(ids, reload); return; }
      if (action === 'favorite') { openBatchFavoriteDialog(ids, reload); return; }
      if (action === 'exempt') { openBatchExemptDialog(ids, reload); return; }
      if (action === 'weight') {
        const v = await modalPrompt('修改排序权重', '排序权重（-1000–1000，数字越小越靠前）', {
          type: 'number', value: '0', min: -1000, max: 1000,
          hint: `将应用到 ${ids.length} 台节点`,
        });
        if (v === null) return;
        const weight = Number(v);
        if (!Number.isInteger(weight) || weight < -1000 || weight > 1000) {
          toast('请输入 -1000 到 1000 之间的整数', 'err'); return;
        }
        try {
          await adminApi('/api/admin/nodes/batch', {
            method: 'POST',
            body: JSON.stringify({ ids, action: 'weight', weight }),
          });
          toast(`已更新 ${ids.length} 台节点`);
          reload();
        } catch (err) { toast('批量操作失败：' + err.message, 'err'); }
        return;
      }
      const p = PROMPTS[action];
      if (!p) return;
      const v = await modalPrompt('批量修改', p.label, {
        value: p.def, placeholder: p.ph, hint: `将应用到 ${ids.length} 台节点`,
      });
      if (v === null) return;
      try {
        await adminApi('/api/admin/nodes/batch', {
          method: 'POST',
          body: JSON.stringify({ ids, action, value: v }),
        });
        toast(`已更新 ${ids.length} 台节点`);
        reload();
      } catch (err) { toast('批量操作失败：' + err.message, 'err'); }
    };
  });
}

// 批量对话框共用提交逻辑：成功后关闭并刷新节点列表。
function batchDialog(ids, title, bodyHTML, after, buildBody) {
  const dlg = openDialog(title + '（' + ids.length + ' 台）', `
    <form id="batchForm" class="form-stack">
      ${bodyHTML}
      <div class="form-actions">
        <button class="btn" type="button" data-close>取消</button>
        <button class="btn primary" type="submit">应用到 ${ids.length} 台</button>
      </div>
    </form>`);
  const f = dlg.querySelector('#batchForm');
  f.onsubmit = async (ev) => {
    ev.preventDefault();
    try {
      await adminApi('/api/admin/nodes/batch', {
        method: 'POST',
        body: JSON.stringify(Object.assign({ ids }, buildBody(f))),
      });
      dlg.close();
      toast('已更新 ' + ids.length + ' 台节点');
      (after || (() => {}))();
    } catch (err) { toast('批量操作失败：' + err.message, 'err'); }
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
function loginStateHtml(n) {
  const st = n.loginState || '';
  if (!st) {
    return '<span class="badge mute">未上报</span> Agent 较旧（v1.19.1+ 才报状态）';
  }
  if (st === 'unavailable') {
    return '<span class="badge crit">不可用</span> 读不到 /var/log/wtmp，本机不会有登录告警';
  }
  const age = Number(n.loginAge == null ? -1 : n.loginAge);
  const last = Number(n.loginLastTs || 0);
  const now = Math.floor(Date.now() / 1000);
  const wrote = age >= 0 ? `最后写入 ${ago(now - age)}前` : '写入时间未知';
  const seen = last > 0
    ? `最后一条登录记录 ${ago(last)}前`
    : '窗口内没有登录记录';
  // 登录记录超过一天没更新、或压根没有：给出自查提示（不判定为故障）
  const suspicious = last === 0 || (now - last) > 86400;
  const badge = suspicious ? '<span class="badge warn">待确认</span>' : '<span class="badge ok">有记录</span>';
  const hint = suspicious
    ? '若你刚登录过这台机器而这里没更新，说明本机 sshd 没把登录写进 wtmp'
    : '';
  return `${badge} ${wrote} · ${seen}${hint ? ` <span class="muted">${hint}</span>` : ''}`;
}

function openTrafficAdjustDialog(nodeId, currentUsed, after) {
  const gb = (currentUsed / (1024 ** 3)).toFixed(2);
  const d = openDialog('校正本周期已用流量', `
    <p class="modal-text">按服务商面板上的数字填一次即可；写入后 Agent 的增量会继续在它之上累加。</p>
    <div class="field">
      <span class="field-label">本期已用（GB）</span>
      <input id="adjGb" type="number" step="0.01" min="0" value="${gb}">
      <p class="field-hint">当前记录 ${bytes(currentUsed)} · 填 0 表示本周期归零重算</p>
    </div>
    <div class="form-actions">
      <button class="btn" type="button" data-close>取消</button>
      <button class="btn primary" type="button" id="adjOk">写入</button>
    </div>`);
  d.querySelector('#adjOk').onclick = async () => {
    const val = Number(d.querySelector('#adjGb').value);
    if (!Number.isFinite(val) || val < 0) { toast('请填写非负数字', 'err'); return; }
    try {
      const r = await adminApi(`/api/admin/nodes/${encodeURIComponent(nodeId)}/traffic-adjust`, {
        method: 'POST', body: JSON.stringify({ usedGb: val }),
      });
      d.close();
      toast(`已校正为 ${bytes(r.after)}`);
      if (after) after();
    } catch (err) {
      toast('校正失败：' + err.message, 'err');
    }
  };
}

function openBatchTrafficDialog(ids, after) {
  batchDialog(ids, '批量设置流量配额', `
    <div class="grid-2">
      ${field('月度配额（GB，0 = 不限制）', 'trafficQuotaGb', '', { type: 'number', placeholder: '0' })}
      ${field('重置日', 'trafficResetDay', '1', { type: 'number', hint: '每月 1–28 日' })}
    </div>
    ${selectField('计费口径', 'trafficMode', 'sum', TRAFFIC_MODES.map((x) => ({ v: x.v, t: x.t })))}
    <div class="field-hint">按商家计费方式选择：双边计费用「收发合计」，只算单向用对应单边口径。配额归零表示不限制。</div>`,
  after, (f) => ({
    trafficQuotaGb: Number(f.trafficQuotaGb.value) || 0,
    trafficResetDay: Number(f.trafficResetDay.value) || 0,
    trafficMode: f.trafficMode.value || 'sum',
  }));
}

function openBatchTagsDialog(ids, after) {
  batchDialog(ids, '批量修改标签', `
    ${selectField('操作', 'tagMode', 'add', [
      { v: 'add', t: '追加标签' }, { v: 'remove', t: '移除标签' }, { v: 'replace', t: '替换全部标签' },
    ])}
    ${field('标签', 'tags', '', { placeholder: 'cn2, 高防', hint: '逗号分隔，最多 8 个；移除时不存在的标签会被忽略' })}`,
  after, (f) => ({
    tagMode: f.tagMode.value,
    tags: splitTags(f.tags.value),
  }));
}

function openBatchFavoriteDialog(ids, after) {
  batchDialog(ids, '批量设置收藏', `
    ${selectField('收藏状态', 'favorite', '1', [
      { v: '1', t: '设为收藏（对比页优先展示）' }, { v: '0', t: '取消收藏' },
    ])}`,
  after, (f) => ({ favorite: f.favorite.value === '1' }));
}

function openBatchExemptDialog(ids, after) {
  batchDialog(ids, '批量设置告警豁免', `
    ${selectField('豁免状态', 'exempt', '1', [
      { v: '1', t: '开启豁免（不再评估任何指标规则，既有告警关闭）' }, { v: '0', t: '关闭豁免（恢复正常评估）' },
    ])}`,
  after, (f) => ({ alertExempt: f.exempt.value === '1' }));
}

async function viewNodeDetail(id) {
  const key = id + '|' + state.range;
  let detail, series;
  // 轮询已经拉到的新数据直接复用，避免"比对一次、渲染再拉一次"。
  // 超过 5 秒的缓存不再使用：可能期间用户切换过节点/区间，重新拉更稳。
  const cached = state.detailCache;
  if (cached && cached.key === key && Date.now() - cached.at < 5000) {
    detail = cached.detail;
    series = cached.series;
    state.detailCache = null;
  } else {
    const pair = await Promise.all([
      api('/api/nodes/' + id),
      api(`/api/nodes/${id}/series?range=${state.range}`),
      // 详情页的上一台/下一台需要完整节点顺序；首次直接打开详情时补拉一次。
      state.data.nodes ? Promise.resolve(null) : api('/api/nodes').catch(() => []),
    ]);
    detail = pair[0];
    series = pair[1];
    if (pair[2]) state.data.nodes = pair[2];
  }
  state.detailSig = JSON.stringify([detail, series]);
  const n = detail.node, host = detail.host || {};
  const pts = series.points || [];
  const resolution = series.resolution || 'raw';
  const hasData = (detail.state || (detail.online ? 'online' : 'offline')) !== 'no_data';
  const st = nodeState({ state: detail.state, online: detail.online, alerts: 0 });
  // 聚合区间返回桶内平均值与增量；原始区间仍是累计计数器。
  const bucketSec = { '1m': 60, '5m': 300, '1h': 3600 }[resolution] || 0;
  const cpuVals = pts.map((p) => p.cpuPct);
  // CPU 分位带：只有 5m/1h 层的桶带直方图摘要（服务端 cpuP50/cpuP95），
  // 原始与 1m 层没有 —— 那时 samples 少，图上直接看真实曲线即可。
  // 缺值的点留 null，由 areaChart 按连续区段分段绘制，不补 0。
  const cpuBandLo = pts.map((p) => (typeof p.cpuP50 === 'number' && p.cpuP50 > 0 ? p.cpuP50 : null));
  const cpuBandHi = pts.map((p) => (typeof p.cpuP95 === 'number' && p.cpuP95 > 0 ? p.cpuP95 : null));
  const cpuBand = cpuBandHi.some((v) => v !== null) ? { lo: cpuBandLo, hi: cpuBandHi } : null;
  const memVals = pts.map((p) => (typeof p.memPct === 'number' ? p.memPct : pct(p.memUsed, p.memTotal)));
  const diskVals = pts.map((p) => (typeof p.diskPct === 'number' ? p.diskPct : pct(p.diskUsed, p.diskTotal)));
  // 网络用「速率」而非累计值：累计曲线在长时间窗口里几乎是一条直线，看不出波动
  const netVals = [];
  if (bucketSec > 0) {
    for (const p of pts) netVals.push((p.netRxDelta + p.netTxDelta) / bucketSec);
  } else {
    for (let i = 1; i < pts.length; i++) {
      const dt = (pts[i].ts - pts[i - 1].ts) || 1;
      const d = (pts[i].netRx + pts[i].netTx) - (pts[i - 1].netRx + pts[i - 1].netTx);
      netVals.push(Math.max(0, d / dt));
    }
  }
  // 温度：hwmon 传感器的最高温。节点没有传感器时全程无值，整块不渲染。
  // 过渡期（Agent 刚升级）前几个点可能缺温度：用第一个有效值补齐起点、
  // 缺失点沿用上一个已知值 —— 温度是缓变量，这样画不会出现"跌到 0"的假象。
  let tempVals = null;
  const firstTempPt = pts.find((p) => typeof p.tempC === 'number' && p.tempC > 0);
  if (firstTempPt) {
    let cur = firstTempPt.tempC;
    tempVals = pts.map((p) => {
      if (typeof p.tempC === 'number' && p.tempC > 0) cur = p.tempC;
      return cur;
    });
  }
  const hasTemp = !!(tempVals && tempVals.filter((v) => v > 0).length >= 2);
  // 温度缺失时必须说清是哪种缺失。三种情况在界面上原本都是"什么都没有"：
  //   caps 含 temp  → 有传感器，但这段区间没有读数（采集或权限问题，值得排查）
  //   caps = none   → 已确认本机没有 hwmon 传感器（属于正常，不必管）
  //   caps 为空     → 旧 Agent 没上报能力，无法判断（升级即可获得结论）
  // 产品口径是"只陈述事实、不做判定"，所以这里只描述状态。
  const caps = (n && n.caps) || '';
  const capsKnown = caps !== '';
  const hasTempCap = capsKnown && caps.split(',').indexOf('temp') >= 0;
  const tempNote = !hasTemp
    ? (hasTempCap
      ? '温度：Agent 报告本机有 hwmon 传感器，但该区间内没有读数（检查传感器是否可读）'
      : capsKnown
        ? '温度：本机没有可读的 hwmon 传感器（大多数 VPS 如此，属正常）'
        : '温度：Agent 未上报采集能力（v1.40.0 起支持），暂无法区分「无传感器」与「读取失败」')
    : '';
  const lastTemp = hasTemp ? tempVals[tempVals.length - 1] : 0;

  // 磁盘 I/O 速率与网络同理，但聚合桶只落了网络增量、没有磁盘 I/O 增量，
  // 因此只在原始区间（1h）可算；长范围明确说明而不是画一条假曲线。
  const diskIoVals = [];
  if (bucketSec === 0) {
    for (let i = 1; i < pts.length; i++) {
      const dt = (pts[i].ts - pts[i - 1].ts) || 1;
      const d = ((pts[i].diskReadBytes || 0) + (pts[i].diskWriteBytes || 0))
        - ((pts[i - 1].diskReadBytes || 0) + (pts[i - 1].diskWriteBytes || 0));
      diskIoVals.push(Math.max(0, d / dt));
    }
  }
  const times = pts.map((p) => p.ts);
  const netTimes = bucketSec > 0 ? times : times.slice(1);
  const loadVals = pts.map((p) => p.load1);
  // 机群均值参考线：服务端按同粒度返回全节点平均（fleet.ts 与本机点对齐——
  // 聚合区间精确同桶；原始区间取所属 1 分钟桶）。缺桶 → null → 虚线分段。
  const fleet = series.fleet || [];
  const fleetMap = new Map(fleet.map((f) => [f.ts, f]));
  const fleetAt = (ts, metric) => {
    const f = fleetMap.get(ts) || (bucketSec === 0 ? fleetMap.get(ts - ts % 60) : null);
    return f ? f[metric] : null;
  };
  const fleetCPU = pts.map((p) => fleetAt(p.ts, 'cpu'));
  const fleetMem = pts.map((p) => fleetAt(p.ts, 'mem'));
  const fleetDisk = pts.map((p) => fleetAt(p.ts, 'disk'));
  // 图表脚注：窗口内均值与峰值。点太少不算，避免 1 个样本冒充"均值"。
  // p95Of：对原始样本做精确分位（线性插值），与后端 cpuhist 的语义一致。
  // raw/1m 区间样本量小（≤2880），排序成本可忽略。
  const p95Of = (vals) => {
    if (!vals || !vals.length) return 0;
    const a = vals.filter((v) => typeof v === 'number' && isFinite(v)).slice().sort((x, y) => x - y);
    if (!a.length) return 0;
    const pos = 0.95 * (a.length - 1);
    const lo = Math.floor(pos), hi = Math.ceil(pos);
    return a[lo] + (a[hi] - a[lo]) * (pos - lo);
  };
  // 区间 p95：聚合区间（5m/1h）用服务端桶内分位数，取各桶最大值 ——
  // 关心的是"最差时段的尾部水位"，而不是全区间的平均尾部（会被空闲期拉低）。
  // 老桶（升级前落盘）没有直方图，cpuP95 为 0，自动回退到自算。
  const p95FromBuckets = (list) => {
    const vs = (list || []).map((p) => p && p.cpuP95).filter((v) => typeof v === 'number' && v > 0);
    return vs.length ? Math.max(...vs) : 0;
  };
  const winStat = (vals, fmt, p95, fleetVals) => {
    if (!vals || vals.length < 2) return '';
    let out = `<div class="chart-foot mono"${p95 ? ' title="p95 取区间内最差时段的桶内 95% 分位（直方图近似，误差 ≤ 档宽一半）"' : ''}>均值 ${fmt(vals.reduce((a, b) => a + b, 0) / vals.length)} · 峰值 ${fmt(Math.max(...vals))}`;
    if (p95) out += ` · <span style="color:var(--fg-2)">p95 ${fmt(p95)}</span>`;
    // 机群均值（窗口内有数据的部分）：回答"是不是只有这台异常"。
    if (Array.isArray(fleetVals)) {
      const fv = fleetVals.filter((v) => typeof v === 'number' && isFinite(v));
      if (fv.length) out += ` · <span style="color:var(--fg-2)">机群均值 ${fmt(fv.reduce((a, b) => a + b, 0) / fv.length)}</span>`;
    }
    return out + '</div>';
  };
  const last = detail.latest || {};
  const traffic = detail.traffic || {};
  // 服务端已按节点配置的计费口径合成了 used（收发合计 / 只计单边 / 取较大者），
  // 这里不能再自己把收发相加——单边计费的节点会显示成双倍用量。
  // 保留 rx+tx 兜底：升级瞬间浏览器可能还连着旧版服务端。
  const trafficUsed = traffic.used != null ? traffic.used : (traffic.usedRx || 0) + (traffic.usedTx || 0);
  const trafficMode = trafficModeLabel(traffic.mode);
  const quotaBytes = (traffic.quotaGb || 0) * 1024 * 1024 * 1024;
  const quotaPctVal = quotaBytes > 0 ? (trafficUsed / quotaBytes) * 100 : 0;
  const mounts = last.mounts || [];
  const nics = last.nics || [];
  const navList = state.data.nodes || [];
  const navIdx = navList.findIndex((x) => x.id === id);
  const prevNode = navIdx > 0 ? navList[navIdx - 1] : null;
  const nextNode = navIdx >= 0 && navIdx < navList.length - 1 ? navList[navIdx + 1] : null;

  const memUsed = last.memUsed || 0, memTotal = last.memTotal || 1;
  const diskUsed = last.diskUsed || 0, diskTotal = last.diskTotal || 1;

  $('#view').innerHTML = `
    <div class="detail-head">
      <button class="back-btn" id="backToNodes">
        <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"><path d="M15 18l-6-6 6-6"/></svg>
        返回
      </button>
      <div style="flex:1">
        <div style="display:flex;align-items:center;gap:9px;flex-wrap:wrap">
          <span class="dot ${st.tone}"></span>
          <h2 style="font-size:17px;font-weight:700;margin:0;letter-spacing:0">${esc(n.name)}</h2>
          <span class="nc-tag">${esc(n.provider || '—')}</span>
          <span class="nc-tag">${esc(n.group || '—')}</span>
          <span class="badge ${st.tone === 'off' ? 'mute' : st.tone}">${st.text}</span>
        </div>
        <p style="font-size:12px;color:var(--fg-3);margin:3px 0 0">
          ${esc(host.hostname || '—')} · ${esc(host.os || '—')} · ${esc(host.kernel || '')} · ${host.cores || '?'} 核
        </p>
      </div>
      <div class="detail-actions">
        ${navList.length > 1 ? `<div class="detail-nav">
          <button class="btn sm" id="prevNode" type="button" ${prevNode ? '' : 'disabled'} title="${prevNode ? esc(prevNode.name) : ''}" aria-label="上一台节点">←</button>
          <span class="field-hint" style="white-space:nowrap">${navIdx + 1} / ${navList.length}</span>
          <button class="btn sm" id="nextNode" type="button" ${nextNode ? '' : 'disabled'} title="${nextNode ? esc(nextNode.name) : ''}" aria-label="下一台节点">→</button>
        </div>` : ''}
        <div class="range-tabs">
          ${[['1h', '1 小时'], ['6h', '6 小时'], ['24h', '24 小时'], ['7d', '7 天'], ['30d', '30 天'], ['365d', '365 天']]
            .map(([r, label]) => `<button class="${state.range === r ? 'on' : ''}" data-range="${r}">${label}</button>`).join('')}
        </div>
        ${resolution !== 'raw' ? `<span class="section-meta" title="长范围不返回全部原始点">${({ '1m': '已按 1 分钟桶聚合，每点为桶内均值（网络为增量）', '5m': '已按 5 分钟桶聚合，每点为桶内均值（网络为增量）', '1h': '已按 1 小时桶聚合，每点为桶内均值（网络为增量）' })[resolution] || ''}</span>` : ''}
        <button class="btn sm" id="nodeCopyBtn" type="button">复制摘要</button>
        <button class="btn sm" id="nodeEditBtn" type="button">编辑资产</button>
        <button class="btn sm" id="nodeAgentBtn" type="button">接入/令牌</button>
      </div>
    </div>

    <div class="detail-grid">
      <div>
        <div class="chart-card">
          <div class="chart-head"><span class="chart-title">CPU 使用率</span>
            ${cpuBand ? '<span class="chart-legend" title="阴影区间是该时段每个桶内 p50–p95 的范围：线是均值，阴影上沿是较差的 5% 样本，两者间距就是被均值抹掉的容量风险">阴影 = 桶内 p50–p95</span>' : ''}
            <span class="chart-val mono" style="color:${hasData && (last.cpuPct || 0) > 85 ? 'var(--crit)' : 'var(--fg)'}">${hasData ? (last.cpuPct || 0).toFixed(1) + '%' : '—'}</span></div>
          ${areaChart(cpuVals, 'var(--accent)', { times, label: 'CPU', fmt: (v) => v.toFixed(1) + '%', band: cpuBand, ref: fleetCPU })}
          ${winStat(cpuVals, (v) => v.toFixed(1) + '%', p95FromBuckets(pts) || p95Of(cpuVals), fleetCPU)}
        </div>
        <div class="chart-card">
          <div class="chart-head"><span class="chart-title">内存使用率</span>
            <span class="chart-val mono">${hasData ? `${pct(memUsed, memTotal).toFixed(1)}%<span style="font-size:11px;color:var(--fg-3);font-weight:400"> · ${bytes(memUsed)} / ${bytes(memTotal)}</span>` : '—'}</span></div>
          ${areaChart(memVals, 'var(--accent-2)', { times, label: '内存', fmt: (v) => v.toFixed(1) + '%', ref: fleetMem })}
          ${winStat(memVals, (v) => v.toFixed(1) + '%', null, fleetMem)}
        </div>
        <div class="chart-card">
          <div class="chart-head"><span class="chart-title">磁盘使用率</span>
            <span class="chart-val mono">${hasData ? `${pct(diskUsed, diskTotal).toFixed(1)}%<span style="font-size:11px;color:var(--fg-3);font-weight:400"> · ${bytes(diskUsed)} / ${bytes(diskTotal)}</span>` : '—'}</span></div>
          ${areaChart(diskVals, 'var(--warn)', { times, label: '磁盘', fmt: (v) => v.toFixed(1) + '%', ref: fleetDisk })}
          ${winStat(diskVals, (v) => v.toFixed(1) + '%', null, fleetDisk)}
        </div>
        ${hasTemp ? `<div class="chart-card">
          <div class="chart-head"><span class="chart-title">温度（hwmon 最高）</span>
            <span class="chart-val mono" style="color:${lastTemp > 85 ? 'var(--crit)' : 'var(--fg)'}">${lastTemp.toFixed(1)}℃</span></div>
          ${areaChart(tempVals, 'var(--warn)', { times, label: '温度', fmt: (v) => v.toFixed(0) + '℃' })}
          ${winStat(tempVals, (v) => v.toFixed(1) + '℃')}
        </div>` : (tempNote ? `<div class="chart-note" title="能力由 Agent 上报（X-Agent-Caps 请求头），服务端不做推断">${esc(tempNote)}</div>` : '')}
        <div class="chart-card">
          <div class="chart-head"><span class="chart-title">网络吞吐速率</span>
            <span class="chart-val" style="font-size:13px">${hasData ? `<span class="mono">↓${bytes(last.netRx)} ↑${bytes(last.netTx)}</span> <span style="color:var(--fg-3);font-weight:400;letter-spacing:0">累计</span>` : '—'}</span></div>
          ${areaChart(netVals, 'var(--ok)', { height: 110, times: netTimes, label: '速率', fmt: (v) => rate(v) + '/s' })}
          ${winStat(netVals, (v) => rate(v) + '/s')}
        </div>
        <div class="chart-card">
          <div class="chart-head"><span class="chart-title">磁盘 I/O 速率</span>
            <span class="chart-val" style="font-size:13px">${hasData && (last.diskReadBytes || last.diskWriteBytes) ? `<span class="mono">读 ${bytes(last.diskReadBytes || 0)} · 写 ${bytes(last.diskWriteBytes || 0)}</span> <span style="color:var(--fg-3);font-weight:400;letter-spacing:0">累计</span>` : '—'}</span></div>
          ${bucketSec === 0
            ? areaChart(diskIoVals, 'var(--accent)', { height: 110, times: netTimes, label: '磁盘 I/O', fmt: (v) => rate(v) + '/s' }) + winStat(diskIoVals, (v) => rate(v) + '/s')
            : '<div class="empty" style="padding:34px 0">磁盘 I/O 只保留 1 小时原始数据，长范围未聚合；切换到「1 小时」查看</div>'}
        </div>
        <div class="chart-card">
          <div class="chart-head"><span class="chart-title">1 分钟负载</span>
            <span class="chart-val mono">${hasData ? (last.load1 || 0).toFixed(2) : '—'}</span></div>
          ${areaChart(loadVals, 'var(--fg-2)', { height: 100, times, label: '负载', fmt: (v) => v.toFixed(2) })}
          ${winStat(loadVals, (v) => v.toFixed(2))}
        </div>
      </div>

      <div class="panel-stack">
        <div class="panel panel-pad">
          <div class="panel-head"><span class="panel-title">系统信息</span></div>
          <div class="info-list">
            <div class="info-row"><span class="info-k">主机名</span><span class="info-v mono">${esc(host.hostname || '—')}</span></div>
            <div class="info-row"><span class="info-k">操作系统</span><span class="info-v">${esc(host.os || '—')}</span></div>
            <div class="info-row"><span class="info-k">内核</span><span class="info-v mono">${esc(host.kernel || '—')}</span></div>
            <div class="info-row"><span class="info-k">架构</span><span class="info-v mono">${esc(host.arch || '—')}</span></div>
            <div class="info-row"><span class="info-k">CPU</span><span class="info-v" title="${esc(host.cpuModel || '')}">${esc((host.cpuModel || '—').slice(0, 22))}</span></div>
            <div class="info-row"><span class="info-k">虚拟化</span><span class="info-v mono">${esc(host.virt || '—')}</span></div>
            <div class="info-row"><span class="info-k">负载 1/5/15</span><span class="info-v mono">${hasData ? `${(last.load1 || 0).toFixed(2)} / ${(last.load5 || 0).toFixed(2)} / ${(last.load15 || 0).toFixed(2)}` : '—'}</span></div>
            <div class="info-row"><span class="info-k">运行时长</span><span class="info-v">${hasData ? dur(last.uptime) : '—'}</span></div>
            <div class="info-row"><span class="info-k">TCP 连接</span><span class="info-v mono">${hasData ? last.tcpConn || 0 : '—'}</span></div>
            ${hasData && (last.stealPct > 0 || last.iowaitPct > 0) ? `<div class="info-row"><span class="info-k">CPU steal / iowait</span><span class="info-v mono" title="steal 高通常意味着宿主机超售把 CPU 时间片偷走了">${(last.stealPct || 0).toFixed(1)}% / ${(last.iowaitPct || 0).toFixed(1)}%</span></div>` : ''}
            <div class="info-row"><span class="info-k">进程数</span><span class="info-v mono">${hasData ? last.procs || 0 : '—'}</span></div>
            <div class="info-row"><span class="info-k">Agent 版本</span><span class="info-v mono">${esc(n.agentVersion || '—')}${detail.agentOutdated ? ' <span class="badge warn">可升级</span>' : ''}</span></div>
            <div class="info-row"><span class="info-k">上报来源</span><span class="info-v mono">${esc(n.lastIP || '—')}</span></div>
            <div class="info-row"><span class="info-k">上报签名</span><span class="info-v">${n.signed
              ? `已签名${n.clockSkew ? ` <span class="badge ${Math.abs(n.clockSkew) > 30 ? 'warn' : 'mute'}">时钟偏差 ${n.clockSkew > 0 ? '+' : ''}${n.clockSkew}s</span>` : ''}`
              : '<span class="badge mute">未签名</span>'}</span></div>
            <div class="info-row"><span class="info-k">最后上报</span><span class="info-v">${ago(detail.lastSeen)}</span></div>
            <div class="info-row"><span class="info-k">登录采集</span><span class="info-v">${loginStateHtml(n)}</span></div>
            <div class="info-row"><span class="info-k">最近登录</span><span class="info-v">${n.lastLogin
              ? `${esc(n.lastLogin.user)} @ <span class="mono">${esc(n.lastLogin.host || '本地控制台')}</span>
                 <span class="badge mute">${esc(n.lastLogin.line || '未知终端')}</span> ${ago(n.lastLogin.ts)}`
              : '—'}</span></div>
          </div>
        </div>

        <div class="panel panel-pad">
          <div class="panel-head">
            <span class="panel-title">资产</span>
            <button class="btn tiny" id="assetEditBtn" type="button">编辑</button>
          </div>
          <div class="info-list">
            <div class="info-row"><span class="info-k">服务商</span><span class="info-v">${esc(n.provider || '—')}</span></div>
            <div class="info-row"><span class="info-k">位置</span><span class="info-v">${esc(n.region || '—')}</span></div>
            <div class="info-row"><span class="info-k">分组</span><span class="info-v">${esc(n.group || '—')}</span></div>
            <div class="info-row"><span class="info-k">到期日</span><span class="info-v mono">${esc(n.expireAt || '—')}</span></div>
            <div class="info-row"><span class="info-k">年付价</span><span class="info-v mono">${n.price ? (n.currency === 'CNY' ? '¥' : '$') + n.price : '—'}</span></div>
          </div>
        </div>

        <div class="panel panel-pad">
          <div class="panel-head">
            <span class="panel-title">流量配额</span>
            <div class="row-actions">
              <button class="btn tiny" id="quotaAdjustBtn" type="button" title="把本周期已用量直接改成服务商面板上的数字">校正本期</button>
              <button class="btn tiny" id="quotaEditBtn" type="button">设置</button>
            </div>
          </div>
          ${quotaBytes > 0 ? `
            <div style="display:flex;justify-content:space-between;font-size:12px;margin-bottom:6px">
              <span class="mono">${bytes(trafficUsed)}</span>
              <span class="field-hint">配额 ${traffic.quotaGb} GB · 每月 ${traffic.resetDay || 1} 日重置</span>
            </div>
            <div class="meter"><i style="width:${Math.min(100, quotaPctVal).toFixed(1)}%;background:${quotaPctVal >= 100 ? 'var(--crit)' : quotaPctVal >= 90 ? 'var(--warn)' : 'var(--ok)'}"></i></div>
            <div class="field-hint" style="margin-top:6px">已用 ${quotaPctVal.toFixed(1)}% · 口径 ${esc(trafficMode)}${traffic.cycleStart ? ' · 周期起点 ' + clock(traffic.cycleStart) : ''}</div>
            ${traffic.incomplete ? '<div class="field-hint" style="color:var(--warn);margin-top:4px">⚠ 本周期经历过网卡集合变更（如 WARP/多 WAN 切换），计数可能不准——用「校正本期」按服务商面板数字修正。</div>' : ''}
          ` : `
            <div class="field-hint">未设置月度配额。可在 <a href="#/settings">设置 → 节点管理 → 编辑</a> 中填写，超过阈值时由「流量配额使用率」规则告警。</div>
          `}
        </div>

        <div class="panel panel-pad">
          <div class="panel-head"><span class="panel-title">采集明细</span></div>
          <div class="info-list">
            <div class="info-row"><span class="info-k">磁盘 I/O（累计）</span><span class="info-v" style="font-size:11.5px">读 <span class="mono">${bytes(last.diskReadBytes || 0)}</span><br>写 <span class="mono">${bytes(last.diskWriteBytes || 0)}</span></span></div>
          </div>
          <div class="sub-title" style="margin:12px 0 6px">挂载点</div>
          ${mounts.length ? mounts.map((m) => `
            <div class="mount-row">
              <span class="mount-path mono" title="${esc(m.path)}">${esc(m.path)}</span>
              <div class="meter" style="flex:1"><i style="width:${Math.min(100, pct(m.used, m.total)).toFixed(1)}%;background:${pct(m.used, m.total) >= 90 ? 'var(--crit)' : pct(m.used, m.total) >= 80 ? 'var(--warn)' : 'var(--ok)'}"></i></div>
              <span class="mount-val mono">${pct(m.used, m.total).toFixed(0)}%</span>
            </div>`).join('') : '<div class="field-hint">Agent 尚未上报挂载点（需 v1.10+）</div>'}
          <div class="sub-title" style="margin:12px 0 6px">网卡</div>
          ${nics.length ? nics.map((x) => `
            <div class="info-row"><span class="info-k mono">${esc(x.name)}</span><span class="info-v mono" style="font-size:11.5px">↓ ${bytes(x.rx)} / ↑ ${bytes(x.tx)}</span></div>`).join('') : '<div class="field-hint">Agent 尚未上报网卡明细</div>'}
        </div>
      </div>
    </div>`;

  $('#backToNodes').onclick = () => { location.hash = '#/nodes'; };
  const openDetailEdit = async () => {
    try {
      const an = await adminApi('/api/admin/nodes/' + encodeURIComponent(id));
      showNodeEdit(an, render);
    } catch (e) { toast('读取资产信息失败：' + e.message, 'err'); }
  };
  const nodeEditBtn = $('#nodeEditBtn');
  const assetEditBtn = $('#assetEditBtn');
  const quotaAdjustBtn = $('#quotaAdjustBtn');
  if (quotaAdjustBtn) {
    quotaAdjustBtn.onclick = () => openTrafficAdjustDialog(n.id, trafficUsed, () => viewNodeDetail(id));
  }
  const quotaEditBtn = $('#quotaEditBtn');
  if (nodeEditBtn) nodeEditBtn.onclick = openDetailEdit;
  if (assetEditBtn) assetEditBtn.onclick = openDetailEdit;
  if (quotaEditBtn) quotaEditBtn.onclick = openDetailEdit;
  const nodeAgentBtn = $('#nodeAgentBtn');
  if (nodeAgentBtn) nodeAgentBtn.onclick = async () => {
    try {
      const an = await adminApi('/api/admin/nodes/' + encodeURIComponent(id));
      showAgentConfig(an);
    } catch (e) { toast('读取接入信息失败：' + e.message, 'err'); }
  };
  const prevBtn = $('#prevNode');
  if (prevBtn) prevBtn.onclick = () => { if (prevNode) location.hash = '#/nodes/' + prevNode.id + '?range=' + state.range; };
  const nextBtn = $('#nextNode');
  if (nextBtn) nextBtn.onclick = () => { if (nextNode) location.hash = '#/nodes/' + nextNode.id + '?range=' + state.range; };
  const copyBtn = $('#nodeCopyBtn');
  if (copyBtn) copyBtn.onclick = async () => {
    const cpuVal = hasData ? (last.cpuPct || 0).toFixed(1) + '%' : '—';
    const memVal = hasData ? pct(memUsed, memTotal).toFixed(1) + '%' : '—';
    const diskVal = hasData ? pct(diskUsed, diskTotal).toFixed(1) + '%' : '—';
    const loadVal = hasData ? `${(last.load1 || 0).toFixed(2)} / ${(last.load5 || 0).toFixed(2)} / ${(last.load15 || 0).toFixed(2)}` : '—';
    const lines = [
      `【${n.name}】${st.text} · 24h 可用率 ${detail.uptime24 != null ? detail.uptime24.toFixed(1) + '%' : '—'}`,
      `主机：${host.hostname || '—'} · ${host.os || '—'} · ${host.arch || '—'} · ${host.cores || '?'} 核`,
      `CPU ${cpuVal} · 内存 ${memVal} · 磁盘 ${diskVal}`,
      `负载 ${loadVal} · 运行 ${hasData ? dur(last.uptime) : '—'}`,
      `网络 ↓ ${rate(last.netRx)}/s ↑ ${rate(last.netTx)}/s`,
      `Agent ${n.agentVersion || '—'} · 最后上报 ${ago(detail.lastSeen)}`,
      `服务商 ${n.provider || '—'} · 位置 ${n.region || '—'} · 分组 ${n.group || '—'}`,
      `到期 ${n.expireAt || '—'} · 年付 ${n.price ? (n.currency === 'CNY' ? '¥' : '$') + n.price : '—'}`,
    ];
    const ok = await copyText(lines.join('\n'));
    if (ok) toast('节点摘要已复制');
    else toast('复制失败，请手动选择文本', 'err');
  };
  $$('.range-tabs button', $('#view')).forEach((b) => {
    b.onclick = () => {
      state.range = b.dataset.range;
      state.detailCache = null;
      // replaceState 不触发 hashchange，手动重渲染，避免整页闪回概览。
      // 走 render() 而不是直接 viewNodeDetail()：render 会按 URL 重新解析
      // 路由与区间参数，与「刷新页面 / 分享链接」走同一条路径，
      // 不会出现"地址栏是 30d、界面是 1h"这种两套状态并存的情况。
      history.replaceState(null, '', '#/nodes/' + encodeURIComponent(id) + '?range=' + state.range);
      render();
    };
  });
}

// 同目标并排：把同一主机的多条探测放在一起，便于判断是目标整体异常，
// 还是某一条协议/路径的探测单独失败。探测统一由控制服务器发起，
// “归属节点”只是展示归组，不能当成该节点的本地网络视角。
function serviceCompareSection(data) {
  if (!data) return '';
  const groups = data.groups || [];
  const note = data.note || '所有探测均由控制服务器发起。';
  let body;
  if (!groups.length) {
    const singles = Number(data.singles || 0);
    const hint = singles > 0
      ? `当前 ${singles} 个目标只有一条探测。为同一主机配置多条探测（例如 HTTPS + TCP）后，这里会并排展示。`
      : '为同一主机配置多条探测（例如 HTTPS + TCP）后，这里会并排展示。';
    body = `<div class="empty" style="padding:28px 20px">${esc(hint)}</div>`;
  } else {
    body = `<div class="table-wrap"><table class="services-table svc-compare-table">
      <thead><tr><th>探测</th><th>归属节点</th><th>类型</th><th>目标</th><th>状态</th>
        <th class="num" title="最近一次探测的往返延迟">延迟</th><th class="num" title="ICMP 探测的丢包率与延迟抖动">丢包 / 抖动</th><th class="num" title="HTTPS 目标的证书剩余天数">证书</th><th class="num" title="最近 24 小时探测成功率">24 小时可用率</th></tr></thead>
      <tbody>${groups.map(serviceCompareGroupHTML).join('')}</tbody>
    </table></div>`;
  }
  return `<section class="section">
    <div class="section-head">
      <h2 class="section-title">同目标并排</h2>
      ${sectionActions(`${groups.length} 组 · 同一主机的多条探测`)}
    </div>
    <p class="section-note">${esc(note)}</p>
    ${body}
  </section>`;
}

function serviceCompareGroupHTML(g) {
  const verdicts = {
    up: ['ok', '全部正常'],
    partial: ['warn', '部分异常'],
    down: ['crit', '全部失败'],
    unknown: ['mute', '暂无数据'],
    disabled: ['mute', '全部停用'],
  };
  const [tone, label] = verdicts[g.verdict] || ['mute', g.verdict];
  const counts = !g.enabled
    ? `共 ${g.total} 条探测`
    : g.probed
      ? `${g.failing}/${g.probed} 条失败 · 共 ${g.total} 条探测`
      : `等待首次探测 · 共 ${g.total} 条探测`;
  const head = `<tr class="svc-group-row"><td colspan="9">
    <span class="mono strong">${esc(g.host)}</span>
    <span class="badge ${tone}">${esc(label)}</span>
    <span class="svc-group-meta">${counts}</span>
  </td></tr>`;
  return head + (g.services || []).map((s) => {
    const enabled = s.enabled !== false;
    let status;
    if (!enabled) status = '<span class="badge mute">已停用</span>';
    else if (!s.has) status = '<span class="badge mute">无数据</span>';
    else status = `<span class="dot ${s.ok ? 'ok' : 'crit'}"></span>${s.ok ? '正常' : '失败'}`;
    const cert = s.certDays === 0
      ? '<span class="badge crit">已过期</span>'
      : s.certDays > 0
        ? `<span class="badge ${s.certDays <= 14 ? 'crit' : s.certDays <= 30 ? 'warn' : 'mute'}">${s.certDays} 天</span>`
        : '—';
    const loss = Number(s.lossPct || 0);
    const jitter = Number(s.jitterMs || 0);
    const up = Number(s.uptime || 0);
    const node = s.nodeId ? esc(s.nodeName || s.nodeId) : '<span class="text-faint">未关联</span>';
    const upCell = s.has || up > 0
      ? `<span class="badge ${up >= 99 ? 'ok' : up >= 95 ? 'warn' : 'crit'}">${up.toFixed(1)}%</span>`
      : '—';
    return `<tr>
      <td class="strong">${esc(s.name)}</td>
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

async function viewServices() {
  const [svcs, nodes, svcCompare] = await Promise.all([
    api('/api/services'),
    api('/api/nodes').catch(() => []),
    api('/api/services/compare').catch(() => null),
  ]);
  state.data.nodes = nodes;
  const list = svcs.filter((s) => matchesSearch([s.name, s.target, s.type, s.enabled === false ? '已停用' : '']));
  $('#view').innerHTML = `
    <section class="section">
      <div class="section-head">
        <h2 class="section-title">服务探测</h2>
        ${sectionActions(`${list.length}/${svcs.length} 个目标 · 由服务端主动探测`, '<button class="btn sm primary" id="svcAdd">＋ 新增探测</button>')}
      </div>
      <div class="table-wrap"><table class="services-table" data-page-size="10">
        <thead><tr><th>状态</th><th>名称</th><th>类型</th><th>目标</th>
          <th class="num" title="最近一次探测的往返延迟">延迟</th><th class="num" title="ICMP 探测的丢包率与延迟抖动">丢包 / 抖动</th><th class="num" title="HTTPS 目标的证书剩余天数">证书</th><th class="num" title="最近 24 小时探测成功率">24 小时可用率</th><th>最近 2 小时</th><th class="num">操作</th></tr></thead>
        <tbody>${list.map((s) => {
          const spark = (s.spark || []).slice(-120).map((p) => p[1]);
          const up = s.uptime || 0;
          const cd = s.certDays;
          const enabled = s.enabled !== false;
          const certCell = cd === 0
            ? '<span class="badge crit">已过期</span>'
            : cd > 0
              ? `<span class="badge ${cd <= 14 ? 'crit' : cd <= 30 ? 'warn' : 'mute'}">${cd} 天</span>`
              : '—';
          const loss = Number(s.lossPct || 0);
          const jitter = Number(s.jitterMs || 0);
          return `<tr>
            <td><span class="dot ${!enabled ? 'off' : s.ok ? 'ok' : 'crit'}"></span>${enabled ? '' : ' <span class="badge mute">已停用</span>'}</td>
            <td class="strong">${esc(s.name)}</td>
            <td><span class="badge mute">${esc(s.type.toUpperCase())}</span></td>
            <td class="mono target-cell" title="${esc(s.target)}">${esc(s.target)}</td>
            <td class="num mono">${s.latencyMs ? s.latencyMs + 'ms' : '—'}</td>
            <td class="num mono cell-compact">${loss > 0 ? `<span class="${loss >= 10 ? 'text-crit' : 'text-warn'}">${loss.toFixed(1)}%</span>` : '0%'} / ${jitter ? jitter.toFixed(0) + 'ms' : '—'}</td>
            <td class="num">${certCell}</td>
            <td class="num"><span class="badge ${up >= 99 ? 'ok' : up >= 95 ? 'warn' : 'crit'}">${up.toFixed(1)}%</span></td>
            <td class="spark-cell"><div class="spark-box">${sparkline(spark, s.ok ? 'var(--ok)' : 'var(--crit)', 22)}</div></td>
            <td class="num"><div class="row-actions">
              <button class="btn tiny" data-svc-test="${esc(s.id)}">检测</button>
              <button class="btn tiny" data-svc-edit="${esc(s.id)}">编辑</button>
              <button class="btn tiny" data-svc-toggle="${esc(s.id)}">${enabled ? '停用' : '启用'}</button>
              <button class="btn tiny danger" data-svc-del="${esc(s.id)}">删除</button>
            </div></td>
          </tr>`;
        }).join('') || `<tr><td colspan="10"><div class="empty">尚未配置服务探测目标</div></td></tr>`}</tbody>
      </table></div>
    </section>
    ${serviceCompareSection(svcCompare)}`;

  $('#svcAdd').onclick = () => openServiceDialog(null, nodes);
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
    b.onclick = async () => {
      const svc = svcs.find((x) => x.id === b.dataset.svcToggle);
      if (!svc) return;
      b.disabled = true;
      try {
        await adminApi('/api/admin/services/' + encodeURIComponent(svc.id), {
          method: 'PUT',
          body: JSON.stringify({
            name: svc.name, type: svc.type, target: svc.target,
            interval: svc.interval, nodeId: svc.nodeId || '', enabled: svc.enabled === false,
          }),
        });
        toast(svc.enabled === false ? '探测已启用' : '探测已停用');
        viewServices();
      } catch (e) {
        toast('操作失败：' + e.message, 'err');
        b.disabled = false;
      }
    };
  });
  $$('[data-svc-del]').forEach((b) => {
    b.onclick = async () => {
      if (!(await modalConfirm('删除探测目标', '确认删除该探测目标？其历史探测数据会一并删除。',
        { danger: true, okText: '删除' }))) return;
      b.disabled = true;
      try {
        await adminApi('/api/admin/services/' + encodeURIComponent(b.dataset.svcDel), { method: 'DELETE' });
        toast('探测目标已删除');
        viewServices();
      } catch (e) {
        toast('删除失败：' + e.message, 'err');
        b.disabled = false;
      }
    };
  });
}

// openServiceDialog 新增或编辑探测目标。后端用 PUT 更新，保留探测历史。
async function testServiceNow(svc, btn) {
  const label = btn.textContent;
  btn.disabled = true;
  btn.textContent = '检测中…';
  try {
    const r = await adminApi('/api/admin/services/' + encodeURIComponent(svc.id) + '/test', { method: 'POST' });
    if (!r.ok) {
      toast(`${svc.name} 检测失败：${r.detail || '目标不可达'}`, 'err');
      return;
    }
    const bits = ['连通正常'];
    if (r.latencyMs) bits.push(r.latencyMs + ' ms');
    if (r.status) bits.push('HTTP ' + r.status);
    if (r.certDays >= 0) bits.push(r.certDays === 0 ? '证书已过期' : '证书 ' + r.certDays + ' 天');
    toast(`${svc.name}：${bits.join(' · ')}`);
  } catch (e) {
    toast('检测失败：' + e.message, 'err');
  } finally {
    btn.disabled = false;
    btn.textContent = label;
  }
}

function openServiceDialog(svc, nodes, after) {
  const editing = !!svc;
  const dlg = openDialog(editing ? '编辑探测目标' : '新增探测目标', `
    <p class="modal-sub">HTTP/HTTPS 会同时校验证书；TCP/DNS 只判断连通性；ICMP 测的是「机器在不在线 + 往返延迟」（仅 IPv4，需控制端内核允许非特权 ping）。间隔最小 10 秒。</p>
    <form id="svcDialogForm" class="form-grid">
      ${field('名称', 'name', svc?.name || '', { required: true, placeholder: '例如 example.com' })}
      ${selectField('类型', 'type', svc?.type || 'https', [{ v: 'https', t: 'HTTPS' }, { v: 'http', t: 'HTTP' }, { v: 'tcp', t: 'TCP' }, { v: 'dns', t: 'DNS' }, { v: 'icmp', t: 'ICMP（ping）' }])}
      ${field('目标', 'target', svc?.target || '', { required: true, placeholder: 'https://example.com / 1.2.3.4:3306 / 1.1.1.1（ICMP 只填主机）' })}
      ${field('间隔（秒）', 'interval', String(svc?.interval || 60), { type: 'number', hint: '10–86400 秒' })}
      ${selectField('归属节点', 'nodeId', svc?.nodeId || '', [{ v: '', t: '不关联' }].concat(nodes.map((n) => ({ v: n.id, t: n.name }))))}
      ${checkbox('启用探测', 'enabled', editing ? svc.enabled !== false : true)}
      <div class="form-actions">
        <button class="btn" type="button" data-close>取消</button>
        <button class="btn primary" type="submit">${editing ? '保存修改' : '添加'}</button>
      </div>
    </form>`);
  const form = dlg.querySelector('#svcDialogForm');
  form.onsubmit = async (e) => {
    e.preventDefault();
    const d = formData(form);
    const body = JSON.stringify({
      name: d.name, type: d.type, target: d.target,
      interval: Number(d.interval) || 60, nodeId: d.nodeId || '', enabled: !!d.enabled,
    });
    const btn = form.querySelector('button[type=submit]');
    btn.disabled = true;
    try {
      if (editing) {
        await adminApi('/api/admin/services/' + encodeURIComponent(svc.id), { method: 'PUT', body });
        toast('探测目标已更新');
      } else {
        await adminApi('/api/admin/services', { method: 'POST', body });
        toast('探测目标已添加');
      }
      dlg.close();
      (after || viewServices)();
    } catch (err) {
      toast('保存失败：' + err.message, 'err');
      btn.disabled = false;
    }
  };
  form.querySelector('input[name=name]').focus();
}

async function viewAlerts() {
  const canManage = state.authenticated;
  // 告警历史改为服务端分页（/api/v1/alerts）：存储保留 500 条，而老接口
  // /api/alerts 只给最近 200 条，更早的记录在界面上完全不可达。
  // 检索词一并交给服务端，这样 total 与翻页在"全量"上计算，
  // 而不是"先取 200 条再在本地筛"——后者会让用户以为只有几十条历史。
  const pageSize = 10;
  const wantPage = Math.max(1, state.alertRecPage || 1);
  const qs = new URLSearchParams({
    limit: String(pageSize),
    offset: String((wantPage - 1) * pageSize),
  });
  if (state.search) qs.set('q', state.search);
  const [d, rules, meta, nodes] = await Promise.all([
    api('/api/v1/alerts?' + qs.toString()),
    api('/api/rules').catch(() => []),
    adminApi('/api/admin/rule-meta').catch(() => ({ metrics: [], severities: [], durations: [] })),
    canManage ? adminApi('/api/admin/nodes').catch(() => []) : Promise.resolve([]),
  ]);
  const items = d.items || [];
  const totalRecords = d.total || 0;
  setAlertBadge(d.active || 0);
  const rulesAll = rules || [];
  const filteredRules = rulesAll.filter((r) => matchesSearch([r.name, r.metric, r.severity, ...(r.groups || [])]));

  const metricMap = {};
  (meta.metrics || []).forEach((m) => { metricMap[m.value] = m; });
  const sevLabel = { critical: '严重', warn: '警告', info: '信息' };

  const silences = d.silences || [];
  const silenceMap = {};
  silences.forEach((s) => { silenceMap[s.scope] = s; });
  const globalSil = silenceMap.global;
  const nq = d.notify || {};
  const silLabel = (s) => `至 ${clock(s.until)}${s.reason ? ' · ' + s.reason : ''}`;

  // 告警记录是卡片列表而不是表格，通用表格分页覆盖不到，单独分页。
  // 分页由服务端完成：本页 items 就是这一页的 10 条，不再本地切片。
  const alertPageSize = pageSize;
  const alertPages = Math.max(1, Math.ceil(totalRecords / alertPageSize));
  const alertPage = Math.max(1, Math.min(alertPages, wantPage));
  state.alertRecPage = alertPage;
  // 页码越界（例如记录过期后总量变少）时夹回最后一页重新取，
  // 否则用户会停在一个空页上，误以为记录被删了。
  // 检索词变化不走这条路径 —— 那种情况应该回到第 1 页（见搜索框处理）。
  if (alertPage !== wantPage) {
    state.alertRecPage = alertPage;
    return viewAlerts();
  }
  const pageItems = items;

  $('#view').innerHTML = `
    <div class="kpis" style="margin-bottom:20px">
      ${kpi('活跃告警', d.active, '', d.active ? '需要处理' : '全部恢复')}
      ${kpi('启用规则', (rules || []).filter((r) => r.enabled).length, '', `共 ${(rules || []).length} 条`)}
      ${kpi('历史记录', totalRecords, '', '可翻页至最早记录')}
      ${kpi('待投递通知', nq.pending || 0, '条', `失败 ${nq.failed || 0} · 静默拦截 ${nq.suppressed || 0}`)}
    </div>

    <section class="section">
      <div class="section-head">
        <h2 class="section-title">告警规则</h2>
        ${sectionActions(`${filteredRules.length}/${rulesAll.length} 条 · 阈值、持续时间与级别均可调整`, '<button class="btn sm" id="ruleTplBtn">规则模板</button> <button class="btn sm primary" id="addRuleBtn">＋ 新增规则</button>')}
      </div>
      <div class="table-wrap"><table class="alerts-table" data-page-size="10">
        <thead><tr><th>规则</th><th>条件</th><th class="num">持续</th><th>级别</th><th class="num">启用</th><th class="num">操作</th></tr></thead>
        <tbody>${filteredRules.map((r) => {
          const m = metricMap[r.metric];
          const unit = m ? m.unit : '';
          const cond = r.metric === 'offline'
            ? `超过 ${r.duration > 0 ? durText(r.duration) : '即刻'} 未上报`
            : `${esc(m ? m.label : r.metric)} ${r.op === 'lt' ? '低于' : '高于'} ${r.threshold}${unit}`;
          const scope = ruleScopeText(r, nodes, meta.services);
          const sil = silenceMap[r.id];
          return `<tr>
            <td class="strong">${esc(r.name)}${sil ? ` <span class="badge warn" title="${esc(silLabel(sil))}">通知静默中</span>` : ''}</td>
            <td style="font-size:12px">${cond}${scope ? `<div class="field-hint">${esc(scope)}</div>` : ''}</td>
            <td class="num">${durText(r.duration)}</td>
            <td><span class="badge ${r.severity === 'critical' ? 'crit' : r.severity === 'warn' ? 'warn' : 'mute'}">${sevLabel[r.severity] || r.severity}</span></td>
            <td class="num">
              <label class="switch"><input type="checkbox" data-rule-toggle="${esc(r.id)}"${r.enabled ? ' checked' : ''}><span></span></label>
            </td>
            <td class="num" style="white-space:nowrap">
              <button class="btn tiny" data-rule-silence="${esc(r.id)}">${sil ? '静默设置' : '静默'}</button>
              <button class="btn tiny" data-rule-edit="${esc(r.id)}">编辑</button>
              <button class="btn tiny danger" data-rule-del="${esc(r.id)}">删除</button>
            </td>
          </tr>`;
        }).join('') || `<tr><td colspan="6"><div class="empty">暂无规则</div></td></tr>`}</tbody>
      </table></div>
    </section>

    <section class="section">
      <div class="section-head">
        <h2 class="section-title">告警记录</h2>
        ${sectionActions(`${state.search ? `检索命中 ${totalRecords} 条` : `共 ${totalRecords} 条`}`)}
      </div>
      <div class="panel">
        ${pageItems.map((a) => {
          const active = !a.resolvedAt;
          return `<div class="alert-item">
            <div class="alert-bar ${a.severity}"></div>
            <div class="alert-main">
              <div class="alert-title">
                ${esc(a.ruleName)}
                <span class="badge ${active ? (a.severity === 'critical' ? 'crit' : 'warn') : 'mute'}">${active ? '进行中' : '已恢复'}</span>
                ${a.nodeId
                  ? `<a class="alert-link" href="#/nodes/${encodeURIComponent(a.nodeId)}">${esc(a.nodeName)}</a>`
                  : `<span class="alert-node">${esc(a.nodeName)}</span>`}
                ${a.serviceName ? `<span class="alert-node">· ${esc(a.serviceName)}</span>` : ''}
              </div>
              <div class="alert-msg">${esc(a.message)}</div>
              <div class="alert-time">${clock(a.startedAt)} 开始${a.resolvedAt ? ` · ${clock(a.resolvedAt)} 恢复` : ''}</div>
            </div>
          </div>`;
        }).join('') || `<div class="empty">${state.search ? '没有匹配的告警记录' : '暂无告警记录'}</div>`}
        ${alertPages > 1 ? `<div class="table-pager" style="padding:0 14px 14px">
          <button class="btn tiny" data-alert-page="-1" ${alertPage <= 1 ? 'disabled' : ''}>上一页</button>
          <span class="pager-info">第 <b class="mono">${alertPage}</b> / ${alertPages} 页 · 共 ${totalRecords} 条</span>
          <button class="btn tiny" data-alert-page="1" ${alertPage >= alertPages ? 'disabled' : ''}>下一页</button>
        </div>` : ''}
      </div>
    </section>

    <section class="section">
      <div class="section-head">
        <h2 class="section-title">通知投递</h2>
        <span class="section-meta">告警始终记录；静默仅拦截通知</span>
      </div>
      <div class="panel panel-pad" style="display:flex;gap:14px;align-items:center;flex-wrap:wrap">
        <span class="badge ${globalSil ? 'warn' : 'ok'}">${globalSil ? '全局静默 ' + esc(silLabel(globalSil)) : '全局通知正常'}</span>
        <span class="section-meta">队列：待投递 ${nq.pending || 0} · 已送达 ${nq.sent || 0} · 失败 ${nq.failed || 0} · 重试 ${nq.retries || 0}</span>
        <span class="section-meta">${nq.lastSuccess ? '最近成功 ' + clock(nq.lastSuccess) : '尚无成功记录'}</span>
        ${canManage ? `<div style="margin-left:auto;display:flex;gap:8px">
          <button class="btn tiny" id="notifyJobsAllBtn" title="分页查看全部投递记录（队列最多保留 2000 条）">全部投递记录</button>
          <button class="btn tiny" id="globalSilenceBtn">${globalSil ? '调整全局静默' : '全局静默'}</button>
          ${globalSil ? '<button class="btn tiny danger" id="globalUnsilenceBtn">取消静默</button>' : ''}
        </div>` : ''}
      </div>
    </section>`;

  // ---- 事件绑定 ----
  $$('[data-rule-toggle]').forEach((el) => {
    el.onchange = async () => {
      if (!canManage) { toast('当前会话没有管理权限', 'err'); el.checked = !el.checked; return; }
      try {
        await adminApi('/api/admin/rules/' + el.dataset.ruleToggle, {
          method: 'PUT', body: JSON.stringify({ enabled: el.checked }),
        });
        toast(el.checked ? '规则已启用' : '规则已停用');
      } catch (e) {
        el.checked = !el.checked;
        toast('操作失败：' + e.message, 'err');
      }
    };
  });

  $$('[data-rule-del]').forEach((b) => {
    b.onclick = async () => {
      if (!canManage) { toast('当前会话没有管理权限', 'err'); return; }
      if (!(await modalConfirm('删除告警规则', '确认删除该规则？其进行中的告警会一并关闭。',
        { danger: true, okText: '删除' }))) return;
      try {
        await adminApi('/api/admin/rules/' + b.dataset.ruleDel, { method: 'DELETE' });
        toast('规则已删除'); viewAlerts();
      } catch (e) { toast('删除失败：' + e.message, 'err'); }
    };
  });

  $$('[data-rule-edit]').forEach((b) => {
    b.onclick = () => {
      if (!canManage) { toast('当前会话没有管理权限', 'err'); return; }
      const r = (rules || []).find((x) => x.id === b.dataset.ruleEdit);
      if (r) openRuleDialog(r, meta, nodes);
    };
  });

  $('#addRuleBtn').onclick = () => {
    if (!canManage) { toast('请先在「设置」页配置管理令牌', 'err'); return; }
    openRuleDialog(null, meta, nodes);
  };

  const ruleTplBtn = $('#ruleTplBtn');
  if (ruleTplBtn) {
    ruleTplBtn.onclick = () => {
      if (!canManage) { toast('请先在「设置」页配置管理令牌', 'err'); return; }
      openRuleTemplateDialog(meta, rules);
    };
  }

  const notifyJobsBtn = $('#notifyJobsAllBtn');
  if (notifyJobsBtn) notifyJobsBtn.onclick = () => openNotifyJobsDialog();
  const globalSilenceBtn = $('#globalSilenceBtn');
  if (globalSilenceBtn) {
    globalSilenceBtn.onclick = () => {
      if (!canManage) { toast('当前会话没有管理权限', 'err'); return; }
      openSilenceDialog('global', '全局通知', globalSil);
    };
  }
  const globalUnsilenceBtn = $('#globalUnsilenceBtn');
  if (globalUnsilenceBtn) {
    globalUnsilenceBtn.onclick = async () => {
      if (!canManage) { toast('当前会话没有管理权限', 'err'); return; }
      try {
        await adminApi('/api/admin/silences/global', { method: 'DELETE' });
        toast('全局静默已取消');
        viewAlerts();
      } catch (e) { toast('取消失败：' + e.message, 'err'); }
    };
  }
  $$('[data-rule-silence]').forEach((b) => {
    b.onclick = () => {
      if (!canManage) { toast('当前会话没有管理权限', 'err'); return; }
      const r = (rules || []).find((x) => x.id === b.dataset.ruleSilence);
      if (r) openSilenceDialog(r.id, r.name, silenceMap[r.id]);
    };
  });
  $$('[data-alert-page]').forEach((b) => {
    b.onclick = () => {
      state.alertRecPage = alertPage + Number(b.dataset.alertPage);
      viewAlerts();
    };
  });
}

// openSilenceDialog 设置或取消某个范围（global / 规则）的通知静默。
function openSilenceDialog(scope, label, current) {
  const presets = [
    { v: '60', t: '1 小时' },
    { v: '360', t: '6 小时' },
    { v: '1440', t: '24 小时' },
    { v: '10080', t: '7 天' },
  ];
  const dlg = document.createElement('div');
  dlg.className = 'modal-mask';
  dlg.innerHTML = `<div class="modal">
    <div class="modal-title">${current ? '调整通知静默' : '通知静默'} · ${esc(label)}</div>
    <p class="modal-sub">静默期间告警仍会正常记录与恢复，只是不再外发通知；到期后自动恢复投递。</p>
    ${current ? `<p class="modal-sub" style="color:var(--warn)">当前静默至 ${clock(current.until)}${current.reason ? ' · ' + esc(current.reason) : ''}</p>` : ''}
    <form id="silenceForm" class="form-grid">
      ${selectField('静默时长', 'minutes', '60', presets)}
      ${field('备注', 'reason', '', { placeholder: '例如：机房维护、迁移窗口' })}
      <div class="form-actions">
        <button class="btn primary" type="submit">${current ? '重新静默' : '开始静默'}</button>
        ${current ? '<button class="btn danger" type="button" id="silenceRemove">取消静默</button>' : ''}
        <button class="btn" type="button" id="silenceCancel">关闭</button>
      </div>
    </form>
  </div>`;
  document.body.appendChild(dlg);

  const close = () => dlg.remove();
  dlg.onclick = (e) => { if (e.target === dlg) close(); };
  $('#silenceCancel', dlg).onclick = close;

  const path = '/api/admin/silences/' + encodeURIComponent(scope);
  const removeBtn = $('#silenceRemove', dlg);
  if (removeBtn) {
    removeBtn.onclick = async () => {
      removeBtn.disabled = true;
      try {
        await adminApi(path, { method: 'DELETE' });
        toast('静默已取消');
        close();
        viewAlerts();
      } catch (e) {
        toast('取消失败：' + e.message, 'err');
        removeBtn.disabled = false;
      }
    };
  }

  $('#silenceForm', dlg).onsubmit = async (e) => {
    e.preventDefault();
    const d = formData(e.target);
    const btn = e.target.querySelector('button[type=submit]');
    btn.disabled = true;
    try {
      await adminApi(path, {
        method: 'PUT',
        body: JSON.stringify({ minutes: Number(d.minutes) || 60, reason: d.reason || '' }),
      });
      toast('静默已生效');
      close();
      viewAlerts();
    } catch (err) {
      toast('设置失败：' + err.message, 'err');
      btn.disabled = false;
    }
  };
}

// ruleScopeText 把规则的定向范围转成可读文案。
function ruleScopeText(r, nodes, services) {
  const ids = r.nodeIds || [], groups = r.groups || [], svcIDs = r.serviceIds || [];
  const parts = [];
  if (ids.length || groups.length) {
    const nameOf = {};
    (nodes || []).forEach((n) => { nameOf[n.id] = n.name; });
    const sub = [];
    if (ids.length) sub.push('节点：' + ids.map((id) => nameOf[id] || id).join('、'));
    if (groups.length) sub.push('分组：' + groups.join('、'));
    parts.push(sub.join('；'));
  }
  if (svcIDs.length) {
    const svcName = {};
    (services || []).forEach((s) => { svcName[s.id] = s.name; });
    parts.push('服务：' + svcIDs.map((id) => svcName[id] || id).join('、'));
  }
  return parts.join('；');
}

function durText(sec) {
  if (!sec || sec <= 0) return '—';
  if (sec < 60) return sec + ' 秒';
  if (sec < 3600) return (sec / 60) + ' 分钟';
  return (sec / 3600) + ' 小时';
}

// openRuleDialog 打开规则新建/编辑弹窗
function openRuleDialog(rule, meta, nodes) {
  const editing = !!rule;
  const metrics = meta.metrics || [];
  const severities = meta.severities || [];
  const r = rule || { name: '', metric: 'cpu', op: 'gt', threshold: 90, duration: 300, severity: 'warn', enabled: true, nodeIds: [], groups: [], serviceIds: [] };
  const scopedIDs = r.nodeIds || [];
  const knownIDs = new Set((nodes || []).map((n) => n.id));
  const nodeOptions = (nodes || []).map((n) =>
    `<option value="${esc(n.id)}"${scopedIDs.includes(n.id) ? ' selected' : ''}>${esc(n.name)}</option>`)
    .concat(scopedIDs.filter((id) => !knownIDs.has(id)).map((id) =>
      `<option value="${esc(id)}" selected>${esc(id)}（节点已不存在）</option>`)).join('');
  const services = meta.services || [];
  const scopedSvc = r.serviceIds || [];
  const svcOptions = services.map((s) =>
    `<option value="${esc(s.id)}"${scopedSvc.includes(s.id) ? ' selected' : ''}>${esc(s.name)}</option>`).join('');
  // 通知渠道：按 ID 选。留空=全部启用渠道，与旧行为一致。
  const chanList = meta.channelList || [];
  const scopedChan = r.channels || [];
  const knownChan = new Set(chanList.map((c) => c.id));
  const chanOptions = chanList.map((c) =>
    `<option value="${esc(c.id)}"${scopedChan.includes(c.id) ? ' selected' : ''}>${esc(c.name)}（${esc(c.type)}${c.enabled ? '' : '，已停用'}）</option>`)
    .concat(scopedChan.filter((id) => !knownChan.has(id)).map((id) =>
      `<option value="${esc(id)}" selected>${esc(id)}（渠道已不存在）</option>`)).join('');
  const chanField = chanList.length
    ? `<label class="field" id="chanScope">
        <span class="field-label">通知渠道（可多选，留空=全部）</span>
        <select name="channels" multiple size="4">${chanOptions}</select>
        <span class="field-hint">只发到选中的渠道；渠道在「设置 → 通知」里配置</span>
      </label>`
    : `<label class="field" id="chanScope">
        <span class="field-label">通知渠道</span>
        <span class="field-hint">还没有配置通知渠道，规则将发送到全部渠道（当前为空）。
          先到「设置 → 通知」添加 Telegram / 企业微信 / Webhook 等渠道。</span>
      </label>`;

  const dlg = document.createElement('div');
  dlg.className = 'modal-mask';
  dlg.innerHTML = `<div class="modal">
    <div class="modal-title">${editing ? '编辑规则' : '新增规则'}</div>
    <p class="modal-sub">阈值需持续满足指定时长才会触发，避免瞬时抖动误报。</p>
    <form id="ruleForm" class="form-grid">
      ${field('规则名称', 'name', r.name, { required: true, placeholder: '例如 CPU 持续高负载' })}
      ${selectField('监控指标', 'metric', r.metric, metrics.map((m) => ({ v: m.value, t: m.label + (m.unit ? '（' + m.unit + '）' : '') })))}
      <label class="field" id="opWrap">
        <span class="field-label">比较方式</span>
        <select name="op">
          <option value="gt"${r.op === 'gt' ? ' selected' : ''}>高于阈值时触发</option>
          <option value="lt"${r.op === 'lt' ? ' selected' : ''}>低于阈值时触发</option>
        </select>
      </label>
      <label class="field" id="thWrap">
        <span class="field-label">阈值 <span id="thUnit"></span></span>
        <input type="number" name="threshold" value="${r.threshold}" step="any" min="0">
        <span class="field-hint" id="thHint"></span>
      </label>
      ${selectField('持续时间', 'duration', String(r.duration), (meta.durations || []).map((x) => ({ v: String(x.value), t: x.label })))}
      ${selectField('告警级别', 'severity', r.severity, severities.map((x) => ({ v: x.value, t: x.label })))}
      <label class="field" id="nodeScope">
        <span class="field-label">定向节点（可多选，留空=全部）</span>
        <select name="nodeIds" multiple size="4">${nodeOptions}</select>
        <span class="field-hint">按住 Ctrl / Cmd 多选</span>
      </label>
      <label class="field" id="groupScope">
        <span class="field-label">定向分组（逗号分隔，留空=全部）</span>
        <input name="groups" value="${esc((r.groups || []).join(', '))}" placeholder="prod, test">
        <span class="field-hint">节点与分组建「或」关系；两者都留空表示全部节点</span>
      </label>
      <label class="field" id="svcScope" style="display:none">
        <span class="field-label">定向服务（可多选，留空=全部服务）</span>
        <select name="serviceIds" multiple size="4">${svcOptions}</select>
        <span class="field-hint">仅服务类指标生效；服务未配置时保持为空</span>
      </label>
      ${chanField}
      ${checkbox('启用该规则', 'enabled', r.enabled)}
      <div class="form-actions">
        <button class="btn primary" type="submit">${editing ? '保存修改' : '创建规则'}</button>
        <button class="btn" type="button" id="ruleCancel">取消</button>
      </div>
    </form>
  </div>`;
  document.body.appendChild(dlg);

  const close = () => dlg.remove();
  dlg.onclick = (e) => { if (e.target === dlg) close(); };
  $('#ruleCancel', dlg).onclick = close;

  const metricSel = dlg.querySelector('[name=metric]');
  const opSel = dlg.querySelector('[name=op]');
  const thWrap = $('#thWrap', dlg);
  const opWrap = $('#opWrap', dlg);
  const thUnit = $('#thUnit', dlg);
  const thHint = $('#thHint', dlg);
  const thInput = dlg.querySelector('[name=threshold]');
  const svcWrap = $('#svcScope', dlg);
  const nodeWrap = $('#nodeScope', dlg);
  const groupWrap = $('#groupScope', dlg);
  const serviceMetrics = new Set(['service_down', 'latency', 'loss', 'jitter', 'cert_days']);

  // offline / service_down 规则没有阈值与比较符，需隐藏；
  // 服务类指标只显示服务定向，节点/分组定向只对节点指标有意义。
  let firstSync = true;
  function syncMetricFields() {
    const m = (meta.metrics || []).find((x) => x.value === metricSel.value);
    const noVal = !!(m && m.noVal);
    const isSvc = serviceMetrics.has(metricSel.value);
    thWrap.style.display = noVal ? 'none' : '';
    opWrap.style.display = noVal ? 'none' : '';
    svcWrap.style.display = isSvc ? '' : 'none';
    nodeWrap.style.display = isSvc ? 'none' : '';
    groupWrap.style.display = isSvc ? 'none' : '';
    if (m) {
      thUnit.textContent = m.unit ? '(' + m.unit + ')' : '';
      thHint.textContent = m.hint || '';
      if (m.min !== undefined) thInput.min = m.min;
      if (m.max !== undefined) thInput.max = m.max;
      if (m.step !== undefined) thInput.step = m.step;
      if (!firstSync && !noVal && m.op) opSel.value = m.op;
    }
    thInput.disabled = noVal;
    firstSync = false;
  }
  metricSel.onchange = syncMetricFields;
  syncMetricFields();

  $('#ruleForm', dlg).onsubmit = async (e) => {
    e.preventDefault();
    const d = formData(e.target);
    const isOffline = d.metric === 'offline';
    const isSvcDown = d.metric === 'service_down';
    const noVal = isOffline || isSvcDown;
    const nodeSel = e.target.querySelector('[name=nodeIds]');
    const svcSel = e.target.querySelector('[name=serviceIds]');
    const payload = {
      name: d.name,
      metric: d.metric,
      op: isOffline ? 'gt' : d.op,
      duration: Number(d.duration) || 0,
      severity: d.severity,
      enabled: d.enabled,
      nodeIds: nodeSel ? Array.from(nodeSel.selectedOptions).map((o) => o.value) : [],
      groups: String(d.groups || '').split(',').map((s) => s.trim()).filter(Boolean),
      serviceIds: svcSel ? Array.from(svcSel.selectedOptions).map((o) => o.value) : [],
    };
    const chanSel = e.target.querySelector('[name=channels]');
    if (chanSel) payload.channels = Array.from(chanSel.selectedOptions).map((o) => o.value);
    if (!noVal) payload.threshold = Number(d.threshold) || 0;

    const btn = e.target.querySelector('button[type=submit]');
    btn.disabled = true;
    try {
      if (editing) {
        await adminApi('/api/admin/rules/' + rule.id, { method: 'PUT', body: JSON.stringify(payload) });
        toast('规则已更新');
      } else {
        await adminApi('/api/admin/rules', { method: 'POST', body: JSON.stringify(payload) });
        toast('规则已创建');
      }
      close();
      viewAlerts();
    } catch (err) {
      toast('保存失败：' + err.message, 'err');
      btn.disabled = false;
    }
  };
}

// ruleCondText 把一条规则/模板的条件写成一行可读文案，模板列表与规则表共用同一口径。
function ruleCondText(r, metricMap) {
  const m = metricMap ? metricMap[r.metric] : null;
  const unit = m ? m.unit : '';
  if (r.metric === 'offline') return `超过 ${r.duration > 0 ? durText(r.duration) : '即刻'} 未上报`;
  const op = r.op === 'lt' ? '低于' : '高于';
  return `${m ? m.label : r.metric} ${op} ${r.threshold}${unit}`;
}

// openRuleTemplateDialog 规则模板：内置一组常见故障的预设，一键建成正式规则。
// 模板带固定 ID，因此"补齐缺失"是幂等的；已存在的会显示为「已启用」。
function openRuleTemplateDialog(meta, rules) {
  const tpls = (meta && meta.templates) || [];
  const existing = new Set((rules || []).map((r) => r.id));
  const metricMap = {};
  (meta.metrics || []).forEach((m) => { metricMap[m.value] = m; });
  const sevLabel = { critical: '严重', warn: '警告', info: '信息' };
  const missing = tpls.filter((t) => !existing.has(t.id)).length;

  const rows = tpls.map((t) => {
    const on = existing.has(t.id);
    return `<div style="display:flex;gap:12px;align-items:flex-start;padding:11px 0;border-top:1px solid var(--line)">
      <div style="flex:1;min-width:0">
        <div style="display:flex;gap:8px;align-items:center;flex-wrap:wrap">
          <span class="strong">${esc(t.name)}</span>
          <span class="badge ${t.severity === 'critical' ? 'crit' : t.severity === 'warn' ? 'warn' : 'mute'}">${sevLabel[t.severity] || esc(t.severity)}</span>
          <span style="font-size:11.5px;color:var(--fg-3)">${esc(ruleCondText(t, metricMap))}${t.duration > 0 ? ' · 持续 ' + durText(t.duration) : ''}</span>
        </div>
        <div class="field-hint" style="margin-top:3px">${esc(t.desc || '')}</div>
      </div>
      ${on
        ? '<span class="badge ok" style="flex-shrink:0">已启用</span>'
        : `<button class="btn tiny primary" type="button" data-tpl-create="${esc(t.id)}" style="flex-shrink:0">创建</button>`}
    </div>`;
  }).join('');

  const dlg = openDialog('规则模板', `
    <p class="modal-sub">这些是最常见的故障场景，阈值与持续时长都按经验设好；创建后仍可照常编辑阈值、级别与定向范围。模板使用固定 ID，重复套用不会产生同名规则。</p>
    <div style="max-height:52vh;overflow:auto">${rows || '<div class="empty">服务端未下发模板（可能是旧版本）</div>'}</div>
    <div class="form-actions" style="margin-top:12px">
      <button class="btn" type="button" data-close>关闭</button>
      ${missing > 0 ? `<button class="btn primary" type="button" id="tplCreateAll">一键补齐缺失的 ${missing} 条</button>` : ''}
    </div>`);

  // createOne 建一条模板规则；返回 'ok' | 'exists' | 'fail'。
  async function createOne(t) {
    const payload = {
      id: t.id, name: t.name, metric: t.metric, op: t.op,
      duration: t.duration, severity: t.severity, enabled: true,
    };
    // offline / service_down 没有阈值，后端也会忽略；其余必须带上。
    if (t.metric !== 'offline' && t.metric !== 'service_down') payload.threshold = t.threshold;
    try {
      await adminApi('/api/admin/rules', { method: 'POST', body: JSON.stringify(payload) });
      return 'ok';
    } catch (err) {
      // 409 = 同 ID 已存在（例如另一个浏览器刚刚建过），按"已存在"处理即可。
      return /已存在|409/.test(err.message || '') ? 'exists' : 'fail';
    }
  }

  dlg.querySelectorAll('[data-tpl-create]').forEach((b) => {
    b.onclick = async () => {
      if (!state.authenticated) { toast('当前会话没有管理权限', 'err'); return; }
      const t = tpls.find((x) => x.id === b.dataset.tplCreate);
      if (!t) return;
      b.disabled = true;
      const r = await createOne(t);
      if (r === 'fail') { b.disabled = false; toast('创建失败：' + t.name, 'err'); return; }
      toast(r === 'exists' ? '该规则已存在' : '已创建：' + t.name);
      dlg.close();
      viewAlerts();
    };
  });

  const all = dlg.querySelector('#tplCreateAll');
  if (all) {
    all.onclick = async () => {
      if (!state.authenticated) { toast('当前会话没有管理权限', 'err'); return; }
      all.disabled = true;
      let ok = 0, skip = 0, fail = 0;
      for (const t of tpls) {
        if (existing.has(t.id)) { skip++; continue; }
        const r = await createOne(t);
        if (r === 'ok') ok++;
        else if (r === 'exists') skip++;
        else fail++;
      }
      dlg.close();
      viewAlerts();
      const head = ok ? `已创建 ${ok} 条规则` : '没有新建规则';
      toast(fail ? `${head}，${fail} 条失败` : `${head}${skip ? `（${skip} 条已存在）` : ''}`, fail ? 'err' : '');
    };
  }
}

async function viewAssets() {
  const [d, renewals] = await Promise.all([
    api('/api/assets'),
    api('/api/renewals').catch(() => []),
  ]);
  const rowsAll = d.rows || [];
  const rows = rowsAll.filter((r) => matchesSearch([r.name, r.provider, r.region, r.os, r.expireAt]));
  const renewRows = Array.isArray(renewals) ? renewals : [];
  const total = d.monthlyTotal || 0;
  const remainingTotal = d.remainingTotal || 0;

  // 续费日历：资产到期日与人工登记的续费记录合并到同一条时间线。
  const events = [];
  rows.forEach((r) => {
    if (r.expireAt) events.push({ date: r.expireAt, node: r.name, kind: 'expire' });
  });
  renewRows.forEach((x) => {
    events.push({
      date: x.at, node: x.nodeName || x.nodeId, kind: 'renew',
      id: x.id, amount: x.amount, currency: x.currency, note: x.note,
    });
  });
  events.sort((a, b) => a.date.localeCompare(b.date));

  const now = new Date();
  const months = [];
  for (let i = 0; i < 12; i++) {
    const dt = new Date(now.getFullYear(), now.getMonth() + i, 1);
    const key = dt.getFullYear() + '-' + String(dt.getMonth() + 1).padStart(2, '0');
    months.push({
      key,
      label: dt.getFullYear() + ' 年 ' + (dt.getMonth() + 1) + ' 月',
      items: events.filter((e) => e.date.slice(0, 7) === key),
    });
  }
  const upcoming = events.filter((e) => {
    const days = Math.ceil((new Date(e.date + 'T00:00:00') - new Date(now.getFullYear(), now.getMonth(), now.getDate())) / 86400000);
    return days >= 0 && days <= 90;
  });

  const monthHTML = months.map((m) => `
    <div class="renew-month">
      <div class="renew-month-h">${esc(m.label)}<span>${m.items.length || ''}</span></div>
      <div class="renew-items">
        ${m.items.map((e) => e.kind === 'renew'
          ? `<div class="renew-item renew-paid">
              <span class="renew-date mono">${esc(e.date.slice(8))}</span>
              <span class="renew-name">${esc(e.node)}<span class="renew-note">续费 ${e.currency === 'CNY' ? '¥' : '$'}${e.amount}</span></span>
              <button class="icon-btn renew-del" data-del-renew="${esc(e.id)}" title="删除续费记录">×</button>
            </div>`
          : `<div class="renew-item">
              <span class="renew-date mono">${esc(e.date.slice(8))}</span>
              <span class="renew-name">${esc(e.node)}<span class="renew-note">到期</span></span>
            </div>`).join('') || '<div class="renew-empty">—</div>'}
      </div>
    </div>`).join('');

  $('#view').innerHTML = `
    <div class="kpis" style="margin-bottom:20px">
      ${kpi('资产总数', rows.length, '台', '含监控与未监控')}
      ${kpi('月度成本', '$' + total.toFixed(1), '', '按年付折算')}
      ${kpi('剩余价值', '$' + remainingTotal.toFixed(0), '', '未到期资产按剩余天数折算')}
      ${kpi('30 天内到期', rows.filter((r) => r.days > 0 && r.days <= 30).length, '台', '需续费')}
      ${kpi('未来 90 天事项', upcoming.length, '条', '到期与续费')}
    </div>
    <section class="section">
      <div class="section-head">
        <h2 class="section-title">资产台账</h2>
        ${sectionActions(`${rows.length}/${rowsAll.length} 台 · 按到期时间排序`)}
      </div>
      <div class="table-wrap"><table class="assets-table" data-page-size="10">
        <thead><tr><th>节点</th><th>服务商</th><th>位置</th><th>系统</th>
          <th>到期日</th><th class="num" title="距到期剩余天数">剩余</th><th class="num" title="年付折算的续费价格">续费</th><th class="num" title="周期价格按月摊销">月摊</th><th class="num" title="按剩余天数折算的未消耗价值">剩余价值</th><th class="num">操作</th></tr></thead>
        <tbody>${rows.map((r) => {
          const d2 = r.days;
          const cls = !d2 ? 'mute' : d2 <= 7 ? 'crit' : d2 <= 30 ? 'warn' : 'ok';
          return `<tr>
            <td class="strong"><a class="row-link" href="#/nodes/${encodeURIComponent(r.id)}">${esc(r.name)}</a></td>
            <td>${esc(r.provider || '—')}</td>
            <td>${esc(r.region || '—')}</td>
            <td class="os-cell">${esc(r.os || '—')}</td>
            <td>${esc(r.expireAt || '未登记')}</td>
            <td class="num"><span class="badge ${cls}">${d2 ? d2 + ' 天' : '—'}</span></td>
            <td class="num mono">${r.price ? (r.currency === 'CNY' ? '¥' : '$') + r.price : '—'}</td>
            <td class="num mono">$${(r.monthly || 0).toFixed(1)}</td>
            <td class="num mono">${r.remaining ? '$' + r.remaining.toFixed(1) : '—'}</td>
            <td class="num row-actions">
              <button class="btn tiny" data-asset-renew="${esc(r.id)}">续费</button>
              <button class="btn tiny" data-asset-edit="${esc(r.id)}">编辑</button>
            </td>
          </tr>`;
        }).join('') || `<tr><td colspan="10"><div class="empty">${rowsAll.length ? '没有匹配的资产' : '台账为空'}</div></td></tr>`}</tbody>
      </table></div>
    </section>
    <section class="section">
      <div class="section-head">
        <h2 class="section-title">续费日历</h2>
        ${sectionActions('未来 12 个月 · 到期日与续费记录', '<button class="btn sm primary" id="addRenewBtn">＋ 登记续费</button>')}
      </div>
      <div class="renew-grid">${monthHTML}</div>
    </section>`;

  const openRenew = (preselect) => {
    const opts = rowsAll.map((r) => `<option value="${esc(r.id)}"${r.id === preselect ? ' selected' : ''}>${esc(r.name)}</option>`).join('');
    const dlg = openDialog('登记续费', `
      <p class="modal-sub">续费记录只用于日历与成本回溯，不会自动修改节点的到期日。</p>
      <form id="renewForm" class="form-grid">
        <label class="field"><span class="field-label">节点 *</span>
          <select name="nodeId" required>${opts}</select></label>
        ${field('续费日期', 'at', localDate(), { type: 'date', required: true })}
        ${field('金额', 'amount', '', { type: 'number', placeholder: '11.00' })}
        ${selectField('币种', 'currency', 'USD', [{ v: 'USD', t: 'USD ($)' }, { v: 'CNY', t: 'CNY (¥)' }])}
        ${field('备注', 'note', '', { placeholder: '例如：年付续费、优惠码' })}
        <div class="form-actions">
          <button class="btn" type="button" data-close>取消</button>
          <button class="btn primary" type="submit">保存</button>
        </div>
      </form>`);
    const f = dlg.querySelector('#renewForm');
    f.onsubmit = async (e) => {
      e.preventDefault();
      const v = formData(f);
      try {
        await adminApi('/api/admin/renewals', { method: 'POST', body: JSON.stringify({
          nodeId: v.nodeId, at: v.at, amount: Number(v.amount) || 0,
          currency: v.currency, note: v.note,
        }) });
        dlg.close();
        toast('续费记录已登记');
        viewAssets();
      } catch (err) { toast('登记失败：' + err.message, 'err'); }
    };
  };

  $('#addRenewBtn').onclick = () => openRenew('');
  $$('[data-asset-renew]').forEach((b) => {
    b.onclick = () => openRenew(b.dataset.assetRenew);
  });
  $$('[data-asset-edit]').forEach((b) => {
    b.onclick = async () => {
      try {
        await editNodeById(b.dataset.assetEdit, viewAssets);
      } catch (err) { toast('读取资产信息失败：' + err.message, 'err'); }
    };
  });

  $$('[data-del-renew]').forEach((b) => {
    b.onclick = async (e) => {
      e.stopPropagation();
      if (!(await modalConfirm('删除续费记录', '删除这条续费记录？', { danger: true, okText: '删除' }))) return;
      try {
        await adminApi('/api/admin/renewals/' + encodeURIComponent(b.dataset.delRenew), { method: 'DELETE' });
        toast('续费记录已删除');
        viewAssets();
      } catch (err) { toast('删除失败：' + err.message, 'err'); }
    };
  });
}


/* ---------------- 节点对比 ---------------- */

async function viewCompare() {
  if (state.compareGroup == null) state.compareGroup = '';
  if (state.compareFav == null) state.compareFav = false;
  const qs = new URLSearchParams();
  if (state.compareGroup) qs.set('group', state.compareGroup);
  if (state.compareFav) qs.set('favorite', '1');
  const [d, nodes] = await Promise.all([
    api('/api/compare' + (qs.toString() ? '?' + qs.toString() : '')),
    api('/api/nodes'),
  ]);
  const rowsAll = d.nodes || [];
  const rows = rowsAll.filter((n) => matchesSearch([n.name, n.group, n.region, n.country, n.state]));
  const sum = d.summary || {};
  const groups = [...new Set(nodes.map((n) => n.group).filter(Boolean))].sort();

  const groupRows = (sum.groups || []).map((g) => `<tr>
    <td class="strong">${esc(g.group)}</td>
    <td class="num mono">${g.online}/${g.nodes}</td>
    <td class="num">${g.avgCpu.toFixed(1)}%</td>
    <td class="num">${g.avgMem.toFixed(1)}%</td>
    <td class="num mono">$${g.cost.toFixed(1)}</td>
    <td class="num mono">${g.remaining ? '$' + g.remaining.toFixed(1) : '—'}</td>
    <td class="num mono">${rate(g.trafficIn)}/s</td>
  </tr>`).join('') || `<tr><td colspan="7"><div class="empty">没有可聚合的节点</div></td></tr>`;

  const nodeRows = rows.map((n) => {
    const quota = n.traffic ? n.traffic.quotaGb || 0 : 0;
    // 与详情页一致：用量取服务端按口径合好的 used，旧版服务端才回退相加。
    const used = n.traffic ? (n.traffic.used != null ? n.traffic.used : (n.traffic.usedRx || 0) + (n.traffic.usedTx || 0)) : 0;
    const qp = quota > 0 ? (used / (quota * 1024 * 1024 * 1024)) * 100 : 0;
    const st = nodeState({ state: n.state, online: n.state === 'online', alerts: 0 });
    const days = n.expireAt ? Math.ceil((new Date(n.expireAt + 'T00:00:00') - Date.now()) / 86400000) : null;
    return `<tr class="row-click" data-node="${esc(n.id)}">
      <td><button class="fav-btn ${n.favorite ? 'on' : ''}" data-fav-node="${esc(n.id)}" data-fav="${n.favorite ? '1' : '0'}" title="${n.favorite ? '取消收藏' : '收藏'}">${n.favorite ? '★' : '☆'}</button></td>
      <td class="strong">${esc(n.name)}${days != null && days <= 30 ? ` <span class="badge ${days <= 7 ? 'crit' : 'warn'}">${days < 0 ? '已过期' : days + ' 天'}</span>` : ''}</td>
      <td><span class="dot ${st.tone}"></span> ${esc(st.text)}</td>
      <td>${esc(n.group || '—')}</td>
      <td class="num">${n.state === 'no_data' ? '—' : tbar(n.cpuPct, 80, 90)}</td>
      <td class="num">${n.state === 'no_data' ? '—' : tbar(n.memPct, 80, 92)}</td>
      <td class="num">${n.state === 'no_data' ? '—' : tbar(n.diskPct, 80, 90)}</td>
      <td class="num mono">${n.state === 'no_data' ? '—' : n.load1.toFixed(2)}</td>
      <td class="num mono cell-compact">${n.state === 'no_data' ? '—' : '↓' + rate(n.netRx) + ' ↑' + rate(n.netTx)}</td>
      <td class="num mono cell-compact">${bytes(used)}${quota > 0 ? `<div class="field-hint">${qp.toFixed(0)}% / ${quota} GB</div>` : ''}</td>
      <td class="num mono">${n.price ? (n.currency === 'CNY' ? '¥' : '$') + n.price : '—'}</td>
    </tr>`;
  }).join('') || `<tr><td colspan="11"><div class="empty">没有匹配的节点</div></td></tr>`;

  $('#view').innerHTML = `
    <div class="kpis" style="margin-bottom:20px">
      ${kpi('参与对比', sum.nodes || 0, '台', `在线 ${sum.online || 0} · 不可用 ${sum.unavailable || 0}`)}
      ${kpi('平均 CPU', (sum.avgCpu || 0).toFixed(1), '%', `峰值 ${(sum.maxCpu || 0).toFixed(1)}%`)}
      ${kpi('平均内存', (sum.avgMem || 0).toFixed(1), '%', `峰值 ${(sum.maxMem || 0).toFixed(1)}%`)}
      ${kpi('收藏节点', sum.favorites || 0, '台', '收藏优先展示')}
      ${kpi('月度成本', '$' + (sum.cost || 0).toFixed(1), '', '全部节点合计')}
      ${kpi('剩余价值', '$' + (sum.remaining || 0).toFixed(0), '', '未到期资产按剩余天数折算')}
    </div>
    <section class="section">
      <div class="section-head">
        <h2 class="section-title">对比范围</h2>
        ${sectionActions(`${rows.length}/${rowsAll.length} 台节点`)}
      </div>
      <div class="panel panel-pad compare-filter">
        <label class="field" style="margin:0">
          <span class="field-label">分组</span>
          <select id="compareGroup">
            <option value="">全部分组</option>
            ${groups.map((g) => `<option value="${esc(g)}"${state.compareGroup === g ? ' selected' : ''}>${esc(g)}</option>`).join('')}
          </select>
        </label>
        <label class="check inline"><input type="checkbox" id="compareFav"${state.compareFav ? ' checked' : ''}><span>只看收藏</span></label>
      </div>
    </section>
    <section class="section">
      <div class="section-head">
        <h2 class="section-title">节点对比</h2>
        <span class="section-meta">点击星标收藏，点击行查看详情</span>
      </div>
      <div class="table-wrap"><table class="node-table" data-page-size="10">
        <thead><tr><th></th><th>节点</th><th>状态</th><th>分组</th>
          <th class="num">CPU</th><th class="num">内存</th><th class="num">磁盘</th><th class="num">负载</th>
          <th class="num">实时流量</th><th class="num">周期用量</th><th class="num">年付价</th></tr></thead>
        <tbody>${nodeRows}</tbody>
      </table></div>
    </section>
    <section class="section">
      <div class="section-head">
        <h2 class="section-title">分组聚合</h2>
        <span class="section-meta">仅在线节点参与均值</span>
      </div>
      <div class="table-wrap"><table class="assets-table">
        <thead><tr><th>分组</th><th class="num">在线 / 总数</th><th class="num">平均 CPU</th><th class="num">平均内存</th><th class="num">月度成本</th><th class="num">剩余价值</th><th class="num">实时下行</th></tr></thead>
        <tbody>${groupRows}</tbody>
      </table></div>
    </section>`;

  $('#compareGroup').onchange = (e) => { state.compareGroup = e.target.value; viewCompare(); };
  $('#compareFav').onchange = (e) => { state.compareFav = e.target.checked; viewCompare(); };

  $$('[data-fav-node]').forEach((b) => {
    b.onclick = async (e) => {
      e.stopPropagation();
      const id = b.dataset.favNode;
      const next = b.dataset.fav !== '1';
      try {
        const n = await adminApi('/api/admin/nodes/' + encodeURIComponent(id));
        await adminApi('/api/admin/nodes/' + encodeURIComponent(id), {
          method: 'PUT',
          body: JSON.stringify({
            name: n.name, provider: n.provider, region: n.region, group: n.group,
            country: n.country || '', expireAt: n.expireAt, price: n.price, currency: n.currency,
            note: n.note, weight: n.weight, favorite: next,
            trafficQuotaGb: n.trafficQuotaGb || 0, trafficResetDay: n.trafficResetDay || 0,
            // PUT 是整表替换：这里漏掉 trafficMode 会把用户配置的计费口径
            // 悄悄打回默认值，收藏一次就"用量翻倍/减半"。
            trafficMode: n.trafficMode || '',
          }),
        });
        toast(next ? '已收藏' : '已取消收藏');
        viewCompare();
      } catch (err) { toast('操作失败：' + err.message, 'err'); }
    };
  });

  $$('[data-node]').forEach((tr) => {
    tr.onclick = () => { location.hash = '#/nodes/' + tr.dataset.node; };
  });
}
