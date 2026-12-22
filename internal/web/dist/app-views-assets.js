import { tr } from './app-i18n.js';
/* Rollcall 管理台模块：台账与节点对比
 * 零构建链（go:embed 直接分发）。原生 ES 模块：index.html 仅加载入口 /app.js，其余模块通过显式 import 声明依赖。
 */

import { $, $$, api, bytes, emptyForSearch, emptyStateHTML, esc, isAdminRole, localDate, matchesSearch, nodeState, rate, sectionActions, state, withBusy } from './app-core.js';
import { kpi, tbar } from './app-ui.js';
import { adminApi, field, formData, selectField, toast } from './app-admin.js';
import { editNodeById, modalConfirm, openDialog } from './app-statuspage.js';

export async function viewAssets() {
  // 角色分层：续费登记 / 删除与资产编辑均为管理动作（管理员 / 主账号）。
  const canManage = isAdminRole();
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
      label: dt.getFullYear() + tr(" 年 ") + (dt.getMonth() + 1) + tr(" 月"),
      items: events.filter((e) => e.date.slice(0, 7) === key),
    });
  }
  const upcoming = events.filter((e) => {
    const days = Math.ceil((new Date(e.date + 'T00:00:00').getTime() - new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime()) / 86400000);
    return days >= 0 && days <= 90;
  });

  const monthHTML = months.map((m) => `
    <div class="renew-month">
      <div class="renew-month-h">${esc(m.label)}<span>${m.items.length || ''}</span></div>
      <div class="renew-items">
        ${m.items.map((e) => e.kind === 'renew'
          ? `<div class="renew-item renew-paid">
              <span class="renew-date mono">${esc(e.date.slice(8))}</span>
              <span class="renew-name">${esc(e.node)}${tr("<span class=\"renew-note\">续费 ")}${e.currency === 'CNY' ? '¥' : '$'}${e.amount}</span></span>
              ${canManage ? `<button class="icon-btn renew-del" data-del-renew="${esc(e.id)}${tr("\" title=\"删除续费记录\">×</button>")}` : ''}
            </div>`
          : `<div class="renew-item">
              <span class="renew-date mono">${esc(e.date.slice(8))}</span>
              <span class="renew-name">${esc(e.node)}${tr("<span class=\"renew-note\">到期</span></span>\n            </div>")}`).join('') || '<div class="renew-empty">—</div>'}
      </div>
    </div>`).join('');

  $('#view').innerHTML = `
    <div class="kpis" data-s="margin-bottom:20px">
      ${kpi(tr("资产总数"), rows.length, tr("台"), tr("含监控与未监控"))}
      ${kpi(tr("月度成本"), '$' + total.toFixed(1), '', tr("按年付折算"))}
      ${kpi(tr("剩余价值"), '$' + remainingTotal.toFixed(0), '', tr("未到期资产按剩余天数折算"))}
      ${kpi(tr("30 天内到期"), rows.filter((r) => r.days > 0 && r.days <= 30).length, tr("台"), tr("需续费"))}
      ${kpi(tr("未来 90 天事项"), upcoming.length, tr("条"), tr("到期与续费"))}${tr("\n    </div>\n    <section class=\"section\">\n      <div class=\"section-head\">\n        <h2 class=\"section-title\">资产台账</h2>\n        ")}${sectionActions(`${rows.length}/${rowsAll.length}${tr(" 台 · 按到期时间排序")}`)}${tr("\n      </div>\n      <div class=\"table-wrap\"><table class=\"assets-table\" data-page-size=\"10\">\n        <thead><tr><th>节点</th><th>服务商</th><th>位置</th><th>系统</th>\n          <th>到期日</th><th class=\"num\" title=\"距到期剩余天数\">剩余</th><th class=\"num\" title=\"年付折算的续费价格\">续费</th><th class=\"num\" title=\"周期价格按月摊销\">月摊</th><th class=\"num\" title=\"按剩余天数折算的未消耗价值\">剩余价值</th>")}${canManage ? tr("<th class=\"num\">操作</th>") : ''}</tr></thead>
        <tbody>${rows.map((r) => {
          const d2 = r.days;
          const cls = !d2 ? 'mute' : d2 <= 7 ? 'crit' : d2 <= 30 ? 'warn' : 'ok';
          return `<tr>
            <td class="strong"><a class="row-link" href="#/nodes/${encodeURIComponent(r.id)}">${esc(r.name)}</a></td>
            <td>${esc(r.provider || '—')}</td>
            <td>${esc(r.region || '—')}</td>
            <td class="os-cell">${esc(r.os || '—')}</td>
            <td>${esc(r.expireAt || tr("未登记"))}</td>
            <td class="num"><span class="badge ${cls}">${d2 ? d2 + tr(" 天") : '—'}</span></td>
            <td class="num mono">${r.price ? (r.currency === 'CNY' ? '¥' : '$') + r.price : '—'}</td>
            <td class="num mono">$${(r.monthly || 0).toFixed(1)}</td>
            <td class="num mono">${r.remaining ? '$' + r.remaining.toFixed(1) : '—'}</td>
            ${canManage ? `<td class="num row-actions">
              <button class="btn tiny" data-asset-renew="${esc(r.id)}${tr("\">续费</button>\n              <button class=\"btn tiny\" data-asset-edit=\"")}${esc(r.id)}${tr("\">编辑</button>\n            </td>")}` : ''}
          </tr>`;
        }).join('') || `<tr><td colspan="${canManage ? 10 : 9}" class="cell-empty">${state.search
          ? emptyForSearch(tr("资产"))
          : rowsAll.length
            ? emptyStateHTML(tr("没有匹配的资产"), { hint: tr("检索会匹配节点名、服务商与到期日；换个关键词再试。") })
            : emptyStateHTML(tr("台账为空"), { hint: tr("在「节点」页为服务器补充服务商、到期日与价格后，这里会自动汇总成本与续费日历。") })}</td></tr>`}${tr("</tbody>\n      </table></div>\n    </section>\n    <section class=\"section\">\n      <div class=\"section-head\">\n        <h2 class=\"section-title\">续费日历</h2>\n        ")}${sectionActions(tr("未来 12 个月 · 到期日与续费记录"), canManage ? tr("<button class=\"btn sm primary\" id=\"addRenewBtn\">＋ 登记续费</button>") : '')}
      </div>
      <div class="renew-grid">${monthHTML}</div>
    </section>`;

  const openRenew = (preselect) => {
    const opts = rowsAll.map((r) => `<option value="${esc(r.id)}"${r.id === preselect ? ' selected' : ''}>${esc(r.name)}</option>`).join('');
    const dlg = openDialog(tr("登记续费"), `${tr("\n      <p class=\"modal-sub\">续费记录只用于日历与成本回溯，不会自动修改节点的到期日。</p>\n      <form id=\"renewForm\" class=\"form-grid\">\n        <label class=\"field\"><span class=\"field-label\">节点 *</span>\n          <select name=\"nodeId\" required>")}${opts}</select></label>
        ${field(tr("续费日期"), 'at', localDate(), { type: 'date', required: true })}
        ${field(tr("金额"), 'amount', '', { type: 'number', placeholder: '11.00' })}
        ${selectField(tr("币种"), 'currency', 'USD', [{ v: 'USD', t: 'USD ($)' }, { v: 'CNY', t: 'CNY (¥)' }])}
        ${field(tr("备注"), 'note', '', { placeholder: tr("例如：年付续费、优惠码") })}${tr("\n        <div class=\"form-actions\">\n          <button class=\"btn\" type=\"button\" data-close>取消</button>\n          <button class=\"btn primary\" type=\"submit\">保存</button>\n        </div>\n      </form>")}`);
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
        toast(tr("续费记录已登记"));
        viewAssets();
      } catch (err) { toast(tr("登记失败：") + err.message, 'err'); }
    };
  };

  const addRenewBtn = $('#addRenewBtn');
  if (addRenewBtn) addRenewBtn.onclick = () => openRenew('');
  $$('[data-asset-renew]').forEach((b) => {
    b.onclick = () => openRenew(b.dataset.assetRenew);
  });
  $$('[data-asset-edit]').forEach((b) => {
    b.onclick = async () => {
      try {
        await editNodeById(b.dataset.assetEdit, viewAssets);
      } catch (err) { toast(tr("读取资产信息失败：") + err.message, 'err'); }
    };
  });

  $$('[data-del-renew]').forEach((b) => {
    b.onclick = async (e) => {
      e.stopPropagation();
      if (!(await modalConfirm(tr("删除续费记录"), tr("删除这条续费记录？"), { danger: true, okText: tr("删除") }))) return;
      try {
        await adminApi('/api/admin/renewals/' + encodeURIComponent(b.dataset.delRenew), { method: 'DELETE' });
        toast(tr("续费记录已删除"));
        viewAssets();
      } catch (err) { toast(tr("删除失败：") + err.message, 'err'); }
    };
  });
}


/* ---------------- 节点对比 ---------------- */

export async function viewCompare() {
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
  const canManage = isAdminRole();
  const groups = [...new Set(nodes.map((n) => n.group).filter(Boolean))].sort();

  const groupRows = (sum.groups || []).map((g) => `<tr>
    <td class="strong">${esc(g.group)}</td>
    <td class="num mono">${g.online}/${g.nodes}</td>
    <td class="num">${g.avgCpu.toFixed(1)}%</td>
    <td class="num">${g.avgMem.toFixed(1)}%</td>
    <td class="num mono">$${g.cost.toFixed(1)}</td>
    <td class="num mono">${g.remaining ? '$' + g.remaining.toFixed(1) : '—'}</td>
    <td class="num mono">${rate(g.trafficIn)}/s</td>
  </tr>`).join('') || `<tr><td colspan="7" class="cell-empty">${emptyStateHTML(tr("没有可聚合的节点"), { hint: tr("调整分组 / 只看收藏筛选后再试。") })}</td></tr>`;

  const nodeRows = rows.map((n) => {
    const quota = n.traffic ? n.traffic.quotaGb || 0 : 0;
    // 与详情页一致：用量取服务端按口径合好的 used，旧版服务端才回退相加。
    const used = n.traffic ? (n.traffic.used != null ? n.traffic.used : (n.traffic.usedRx || 0) + (n.traffic.usedTx || 0)) : 0;
    const qp = quota > 0 ? (used / (quota * 1024 * 1024 * 1024)) * 100 : 0;
    const st = nodeState({ state: n.state, online: n.state === 'online', alerts: 0 });
    const days = n.expireAt ? Math.ceil((new Date(n.expireAt + 'T00:00:00').getTime() - Date.now()) / 86400000) : null;
    return `<tr class="row-click" data-node="${esc(n.id)}">
      <td>${canManage
        ? `<button class="fav-btn ${n.favorite ? 'on' : ''}" data-fav-node="${esc(n.id)}" data-fav="${n.favorite ? '1' : '0'}" title="${n.favorite ? tr("取消收藏") : tr("收藏")}">${n.favorite ? '★' : '☆'}</button>`
        : `<span class="fav-btn ${n.favorite ? 'on' : ''}" title="${n.favorite ? tr("已收藏") : tr("未收藏")}">${n.favorite ? '★' : '☆'}</span>`}</td>
      <td class="strong">${esc(n.name)}${days != null && days <= 30 ? ` <span class="badge ${days <= 7 ? 'crit' : 'warn'}">${days < 0 ? tr("已过期") : days + tr(" 天")}</span>` : ''}</td>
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
  }).join('') || `<tr><td colspan="11" class="cell-empty">${state.search
    ? emptyForSearch(tr("节点"))
    : emptyStateHTML(tr("没有符合条件的节点"), { hint: tr("当前分组 / 只看收藏筛选下没有节点；调整筛选条件后再试。") })}</td></tr>`;

  $('#view').innerHTML = `
    <div class="kpis" data-s="margin-bottom:20px">
      ${kpi(tr("参与对比"), sum.nodes || 0, tr("台"), `${tr("在线 ")}${sum.online || 0}${tr(" · 不可用 ")}${sum.unavailable || 0}`)}
      ${kpi(tr("平均 CPU"), (sum.avgCpu || 0).toFixed(1), '%', `${tr("峰值 ")}${(sum.maxCpu || 0).toFixed(1)}%`)}
      ${kpi(tr("平均内存"), (sum.avgMem || 0).toFixed(1), '%', `${tr("峰值 ")}${(sum.maxMem || 0).toFixed(1)}%`)}
      ${kpi(tr("收藏节点"), sum.favorites || 0, tr("台"), tr("收藏优先展示"))}
      ${kpi(tr("月度成本"), '$' + (sum.cost || 0).toFixed(1), '', tr("全部节点合计"))}
      ${kpi(tr("剩余价值"), '$' + (sum.remaining || 0).toFixed(0), '', tr("未到期资产按剩余天数折算"))}${tr("\n    </div>\n    <section class=\"section\">\n      <div class=\"section-head\">\n        <h2 class=\"section-title\">节点对比</h2>\n        <span class=\"section-meta\">共 ")}${rows.length}/${rowsAll.length}${tr(" 台 · ")}${canManage ? tr("点击星标收藏，") : ''}${tr("点击行查看详情</span>\n      </div>\n      <div class=\"filter-bar compare-filter\">\n        <label class=\"field field-inline\">\n          <span class=\"field-label\">分组</span>\n          <select id=\"compareGroup\" aria-label=\"按分组筛选对比范围\">\n            <option value=\"\">全部分组</option>\n            ")}${groups.map((g) => `<option value="${esc(g)}"${state.compareGroup === g ? ' selected' : ''}>${esc(g)}</option>`).join('')}
          </select>
        </label>
        <label class="check inline"><input type="checkbox" id="compareFav"${state.compareFav ? ' checked' : ''}${tr("><span>只看收藏</span></label>\n      </div>\n      <div class=\"table-wrap\"><table class=\"node-table\" data-page-size=\"10\">\n        <thead><tr><th></th><th>节点</th><th>状态</th><th>分组</th>\n          <th class=\"num\">CPU</th><th class=\"num\">内存</th><th class=\"num\">磁盘</th><th class=\"num\">负载</th>\n          <th class=\"num\">实时流量</th><th class=\"num\">周期用量</th><th class=\"num\">年付价</th></tr></thead>\n        <tbody>")}${nodeRows}${tr("</tbody>\n      </table></div>\n    </section>\n    <section class=\"section\">\n      <div class=\"section-head\">\n        <h2 class=\"section-title\">分组聚合</h2>\n        <span class=\"section-meta\">仅在线节点参与均值</span>\n      </div>\n      <div class=\"table-wrap\"><table class=\"assets-table\">\n        <thead><tr><th>分组</th><th class=\"num\">在线 / 总数</th><th class=\"num\">平均 CPU</th><th class=\"num\">平均内存</th><th class=\"num\">月度成本</th><th class=\"num\">剩余价值</th><th class=\"num\">实时下行</th></tr></thead>\n        <tbody>")}${groupRows}</tbody>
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
        await withBusy(b, async () => {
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
        });
        toast(next ? tr("已收藏") : tr("已取消收藏"));
        viewCompare();
      } catch (err) { toast(tr("操作失败：") + err.message, 'err'); }
    };
  });

  $$('[data-node]').forEach((tr) => {
    tr.onclick = () => { location.hash = '#/nodes/' + tr.dataset.node; };
  });
}
