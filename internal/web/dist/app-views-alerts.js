import { tr } from './app-i18n.js';
/* Rollcall 管理台模块：告警、静默与规则编辑
 * 零构建链（go:embed 直接分发）。原生 ES 模块：index.html 仅加载入口 /app.js，其余模块通过显式 import 声明依赖。
 */

import { $, $$, api, clock, emptyForSearch, emptyStateHTML, esc, isAdminRole, isOperatorRole, matchesSearch, sectionActions, setBusy, state, withBusy } from './app-core.js';
import { kpi } from './app-ui.js';
import { adminApi, checkbox, field, formData, selectField, toast } from './app-admin.js';
import { setAlertBadge } from './app-views-overview.js';
import { modalConfirm, openDialog } from './app-statuspage.js';

export async function viewAlerts() {
  // 角色分层：规则编辑 / 删除与「查看全部投递记录」链接是管理动作（管理员 / 主账号）；
  // 告警确认、静默（含全局静默开关）是运维动作（运维 / 管理员 / 主账号）；只读角色只能查看。
  const canManage = isAdminRole();
  const canOperate = isOperatorRole();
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
  // 推荐规则模板中尚未启用的项：仅在缺失时于规则区块顶部给出内联补齐提醒。
  const tplMissing = ((meta && meta.templates) || []).filter((t) => !rulesAll.some((r) => r.id === t.id));

  const metricMap = {};
  (meta.metrics || []).forEach((m) => { metricMap[m.value] = m; });
  const sevLabel = { critical: tr("严重"), warn: tr("警告"), info: tr("信息") };

  const silences = d.silences || [];
  const silenceMap = {};
  silences.forEach((s) => { silenceMap[s.scope] = s; });
  const globalSil = silenceMap.global;
  const nq = d.notify || {};
  const silLabel = (s) => `${tr("至 ")}${clock(s.until)}${s.reason ? ' · ' + s.reason : ''}`;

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
    <div class="kpis" data-s="margin-bottom:20px">
      ${kpi(tr("活跃告警"), d.active, '', d.active ? tr("需要处理") : tr("全部恢复"))}
      ${kpi(tr("启用规则"), (rules || []).filter((r) => r.enabled).length, '', `${tr("共 ")}${(rules || []).length}${tr(" 条")}`)}
      ${kpi(tr("历史记录"), totalRecords, '', tr("可翻页至最早记录"))}
      ${kpi(tr("待投递通知"), nq.pending || 0, tr("条"), `${tr("失败 ")}${nq.failed || 0}${tr(" · 静默拦截 ")}${nq.suppressed || 0}`)}${tr("\n    </div>\n\n    <section class=\"section\">\n      <div class=\"section-head\">\n        <h2 class=\"section-title\">告警规则</h2>\n        ")}${sectionActions(`${filteredRules.length}/${rulesAll.length}${tr(" 条 · 阈值、持续时间与级别均可调整")}`, `${canOperate ? `<label class="switch" title="${esc(tr("全局静默"))}"><input type="checkbox" id="globalSilenceToggle" aria-label="${esc(tr("全局静默"))}"${globalSil ? ' checked' : ''}><span></span></label><span class="section-meta">${esc(tr("全局静默"))}</span>` : (globalSil ? `<span class="badge warn">${esc(tr("全局静默中"))}</span>` : '')}${canManage ? `${tr("<button class=\"btn sm\" id=\"ruleTplBtn\" type=\"button\">规则模板</button> ")}${rulesAll.length ? tr("<button class=\"btn sm primary\" id=\"addRuleBtn\" type=\"button\">＋ 新增规则</button>") : ''}` : ''}`)}${tr("\n      </div>\n      ")}${canManage && tplMissing.length ? `<div class="notice-bar" data-missing-templates>
        <span class="badge warn">${tplMissing.length}${esc(tr(" 条常用规则缺失"))}</span>
        <span>${esc(tr("以下推荐规则尚未启用："))}${esc(tplMissing.map((t) => t.name).join('、'))}</span>
        <button class="btn sm" type="button" id="tplFillMissing">${esc(tr("一键补齐"))}</button>
      </div>` : ''}${tr("<div class=\"table-wrap\"><table class=\"alerts-table\" data-page-size=\"10\">\n        <thead><tr><th>规则</th><th>条件</th><th class=\"num\">持续</th><th>级别</th><th class=\"num\">启用</th>")}${(canManage || canOperate) ? tr("<th class=\"num\">操作</th>") : ''}</tr></thead>
        <tbody>${filteredRules.map((r) => {
          const m = metricMap[r.metric];
          const unit = m ? m.unit : '';
          const cond = r.metric === 'offline'
            ? `${tr("超过 ")}${r.duration > 0 ? durText(r.duration) : tr("即刻")}${tr(" 未上报")}`
            : (m && m.noVal)
              ? esc(m.label)
              : `${esc(m ? m.label : r.metric)} ${r.op === 'lt' ? tr("低于") : tr("高于")} ${r.threshold}${unit}`;
          const scope = ruleScopeText(r, nodes, meta.services);
          const sil = silenceMap[r.id];
          return `<tr>
            <td class="strong">${esc(r.name)}${sil ? ` <span class="badge warn" title="${esc(silLabel(sil))}${tr("\">通知静默中</span>")}` : ''}</td>
            <td data-s="font-size:12px">${cond}${scope ? `<div class="field-hint">${esc(scope)}</div>` : ''}</td>
            <td class="num">${durText(r.duration)}</td>
            <td><span class="badge ${r.severity === 'critical' ? 'crit' : r.severity === 'warn' ? 'warn' : 'mute'}">${sevLabel[r.severity] || r.severity}</span></td>
            <td class="num">
              ${canManage
                ? `<label class="switch"><input type="checkbox" data-rule-toggle="${esc(r.id)}"${r.enabled ? ' checked' : ''}><span></span></label>`
                : `<span class="badge ${r.enabled ? 'ok' : 'mute'}">${r.enabled ? tr("启用") : tr("停用")}</span>`}
            </td>
            ${(canManage || canOperate) ? `<td class="num" data-s="white-space:nowrap">
              ${canOperate ? `<button class="btn tiny" data-rule-silence="${esc(r.id)}">${sil ? tr("静默设置") : tr("静默")}</button>` : ''}
              ${canManage ? `<button class="btn tiny" data-rule-edit="${esc(r.id)}${tr("\">编辑</button>\n              <button class=\"btn tiny\" data-rule-del=\"")}${esc(r.id)}${tr("\">删除</button>")}` : ''}
            </td>` : ''}
          </tr>`;
        }).join('') || `<tr><td colspan="${(canManage || canOperate) ? 6 : 5}" class="cell-empty">${state.search ? emptyForSearch(tr("规则")) : emptyStateHTML(tr("还没有告警规则"), {
            hint: canManage ? tr("从上方「规则模板」选择常用规则，或点击下方按钮新增一条自定义阈值与级别的规则。") : tr("尚未配置告警规则，请联系管理员配置。"),
            action: canManage ? tr("<button class=\"btn sm\" type=\"button\" id=\"emptyAddRule\">＋ 新增规则</button>") : '',
          })}</td></tr>`}${tr("</tbody>\n      </table></div>\n    </section>\n\n    <section class=\"section\">\n      <div class=\"section-head\">\n        <h2 class=\"section-title\">告警记录</h2>\n        ")}${sectionActions(`${state.search ? `${tr("检索命中 ")}${totalRecords}${tr(" 条")}` : `${tr("共 ")}${totalRecords}${tr(" 条")}`}`)}
      </div>
      <div class="panel">
        ${pageItems.map((a) => {
          const active = !a.resolvedAt;
          const acked = !!a.ackedAt;
          // 控制面自检告警（__control__）与心跳项（hb_*）是虚拟节点，
          // 没有节点详情页可跳，也不能生成 #/nodes/hb_xxx 这类死链。
          const isSelf = a.nodeId === '__control__' || String(a.nodeId || '').indexOf('hb_') === 0;
          return `<div class="alert-item">
            <div class="alert-bar ${a.severity}"></div>
            <div class="alert-main">
              <div class="alert-title">
                ${esc(a.ruleName)}
                <span class="badge ${active ? (acked ? 'ok' : (a.severity === 'critical' ? 'crit' : 'warn')) : 'mute'}">${active ? (acked ? tr("已确认") : tr("进行中")) : tr("已恢复")}</span>
                ${a.nodeId && !isSelf
                  ? `<a class="alert-link" href="#/nodes/${encodeURIComponent(a.nodeId)}">${esc(a.nodeName)}</a>`
                  : `<span class="alert-node">${esc(a.nodeName)}</span>`}
                ${a.serviceName ? `<span class="alert-node">· ${esc(a.serviceName)}</span>` : ''}
              </div>
              <div class="alert-msg">${esc(a.message)}</div>
              <div class="alert-time">${clock(a.startedAt)}${tr(" 开始")}${a.resolvedAt ? ` · ${clock(a.resolvedAt)}${tr(" 恢复")}` : ''}${acked ? ` · ${clock(a.ackedAt)}${tr(" 已确认")}${a.ackNote ? '（' + esc(a.ackNote) + '）' : ''}` : ''}</div>
            </div>
            ${active && !acked && canOperate
              ? `<div class="alert-act"><button class="btn tiny" type="button" data-ack-alert="${esc(a.id)}${tr("\" title=\"确认后不再重复提醒与未确认升级\">确认</button></div>")}`
              : ''}
          </div>`;
        }).join('') || (state.search
          ? emptyForSearch(tr("告警记录"))
          : emptyStateHTML(tr("暂无告警记录"), { hint: tr("规则触发后会在这里留下记录；恢复后的记录同样保留，可翻页查看。") }))}
        ${alertPages > 1 ? `${tr("<div class=\"table-pager\" role=\"navigation\" aria-label=\"告警记录分页\" data-s=\"padding:0 14px 14px\">\n          <button class=\"btn tiny\" type=\"button\" data-alert-page=\"-1\" aria-label=\"上一页\" ")}${alertPage <= 1 ? 'disabled' : ''}${tr(">上一页</button>\n          <span class=\"pager-info\" aria-live=\"polite\">第 <b class=\"mono\">")}${alertPage}</b> / ${alertPages}${tr(" 页 · 共 ")}${totalRecords}${tr(" 条</span>\n          <button class=\"btn tiny\" type=\"button\" data-alert-page=\"1\" aria-label=\"下一页\" ")}${alertPage >= alertPages ? 'disabled' : ''}${tr(">下一页</button>\n        </div>")}` : ''}${tr("\n      </div>\n    </section>\n\n    <section class=\"section\">\n      <div class=\"section-head\">\n        <h2 class=\"section-title\">通知投递</h2>\n        <span class=\"section-meta\">告警始终记录；静默仅拦截通知</span>\n      </div>\n      <div class=\"panel panel-pad\" data-s=\"display:flex;gap:14px;align-items:center;flex-wrap:wrap\">\n        <span class=\"badge ")}${globalSil ? 'warn' : 'ok'}">${globalSil ? tr("全局静默 ") + esc(silLabel(globalSil)) : tr("全局通知正常")}${tr("</span>\n        <span class=\"section-meta\">队列：待投递 ")}${nq.pending || 0}${tr(" · 已送达 ")}${nq.sent || 0}${tr(" · 失败 ")}${nq.failed || 0}${tr(" · 重试 ")}${nq.retries || 0}</span>
        <span class="section-meta">${nq.lastSuccess ? tr("最近成功 ") + clock(nq.lastSuccess) : tr("尚无成功记录")}</span>
        ${canManage ? `<span data-s="margin-left:auto"><a class="row-link" id="notifyJobsLink" href="#/settings?tab=notify">${esc(tr("查看全部投递记录 →"))}</a></span>` : ''}
      </div>
    </section>`;

  // ---- 事件绑定 ----
  $$('[data-rule-toggle]').forEach((el) => {
    el.onchange = async () => {
      if (!canManage) { toast(tr("当前角色无权修改告警规则（需要管理员或主账号）"), 'err'); el.checked = !el.checked; return; }
      try {
        await adminApi('/api/admin/rules/' + el.dataset.ruleToggle, {
          method: 'PUT', body: JSON.stringify({ enabled: el.checked }),
        });
        toast(el.checked ? tr("规则已启用") : tr("规则已停用"));
      } catch (e) {
        el.checked = !el.checked;
        toast(tr("操作失败：") + e.message, 'err');
      }
    };
  });

  $$('[data-rule-del]').forEach((b) => {
    b.onclick = async () => {
      if (!canManage) { toast(tr("当前角色无权修改告警规则（需要管理员或主账号）"), 'err'); return; }
      if (!(await modalConfirm(tr("删除告警规则"), tr("确认删除该规则？其进行中的告警会一并关闭。"),
        { okText: tr("删除") }))) return;
      try {
        await adminApi('/api/admin/rules/' + b.dataset.ruleDel, { method: 'DELETE' });
        toast(tr("规则已删除")); viewAlerts();
      } catch (e) { toast(tr("删除失败：") + e.message, 'err'); }
    };
  });

  $$('[data-rule-edit]').forEach((b) => {
    b.onclick = () => {
      if (!canManage) { toast(tr("当前角色无权修改告警规则（需要管理员或主账号）"), 'err'); return; }
      const r = (rules || []).find((x) => x.id === b.dataset.ruleEdit);
      if (r) openRuleDialog(r, meta, nodes);
    };
  });

  const addRuleBtn = $('#addRuleBtn');
  if (addRuleBtn) {
    addRuleBtn.onclick = () => {
      if (!canManage) { toast(tr("当前角色无权创建 / 编辑告警规则（需要管理员或主账号）"), 'err'); return; }
      openRuleDialog(null, meta, nodes);
    };
  }
  const emptyAddRule = $('#emptyAddRule');
  if (emptyAddRule) {
    emptyAddRule.onclick = () => {
      if (!canManage) { toast(tr("当前角色无权创建 / 编辑告警规则（需要管理员或主账号）"), 'err'); return; }
      openRuleDialog(null, meta, nodes);
    };
  }

  const ruleTplBtn = $('#ruleTplBtn');
  if (ruleTplBtn) {
    ruleTplBtn.onclick = () => {
      if (!canManage) { toast(tr("当前角色无权创建 / 编辑告警规则（需要管理员或主账号）"), 'err'); return; }
      openRuleTemplateDialog(meta, rules);
    };
  }

  // 全局静默开关：视觉状态只由服务端数据决定（重绘同步），点击本身不改勾选态。
  // 未静默 → 打开时长/备注弹窗；静默中 → 确认后取消。失败或取消时开关保持原状。
  const globalToggle = $('#globalSilenceToggle');
  if (globalToggle) {
    globalToggle.onclick = async (e) => {
      e.preventDefault();
      if (!canOperate) { toast(tr("当前角色无权设置静默（需要运维或管理员）"), 'err'); return; }
      if (globalSil) {
        if (!(await modalConfirm(tr("取消全局静默"), tr("取消后告警通知会立即恢复投递。"), { okText: tr("取消静默") }))) return;
        try {
          await adminApi('/api/admin/silences/global', { method: 'DELETE' });
          toast(tr("全局静默已取消"));
          viewAlerts();
        } catch (err) { toast(tr("取消失败：") + err.message, 'err'); }
        return;
      }
      openSilenceDialog('global', tr("全局通知"), globalSil);
    };
  }
  const fillBtn = $('#tplFillMissing');
  if (fillBtn) {
    fillBtn.onclick = async () => {
      if (!canManage) { toast(tr("当前角色无权创建 / 编辑告警规则（需要管理员或主账号）"), 'err'); return; }
      setBusy(fillBtn, true);
      let ok = 0, skip = 0, fail = 0;
      for (const t of tplMissing) {
        const r = await createRuleFromTemplate(t);
        if (r === 'ok') ok++;
        else if (r === 'exists') skip++;
        else fail++;
      }
      const head = ok ? `${tr("已创建 ")}${ok}${tr(" 条规则")}` : tr("没有新建规则");
      toast(fail ? `${head}，${fail}${tr(" 条失败")}` : `${head}${skip ? `（${skip}${tr(" 条已存在）")}` : ''}`, fail ? 'err' : '');
      viewAlerts();
    };
  }
  $$('[data-rule-silence]').forEach((b) => {
    b.onclick = () => {
      if (!canOperate) { toast(tr("当前角色无权设置静默（需要运维或管理员）"), 'err'); return; }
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
  $$('[data-ack-alert]').forEach((b) => {
    b.onclick = () => openAckDialog(b.dataset.ackAlert);
  });
}

// openAckDialog 确认一条持续中的告警：可填备注。
// 确认只停止重复提醒与升级，不关闭告警；指标恢复后仍会自动恢复并发恢复通知。
function openAckDialog(alertId) {
  const dlg = openDialog(tr("确认告警"), `${tr("\n    <p class=\"modal-sub\">确认表示「已有人跟进」：该告警不再按间隔重复提醒，也不会触发未确认升级；告警本身继续跟踪，指标恢复时自动关闭并发送恢复通知。</p>\n    <form id=\"ackForm\" class=\"form-grid\">\n      <label class=\"field\">\n        <span class=\"field-label\">处理备注（可选，最多 200 字）</span>\n        <input name=\"note\" maxlength=\"200\" placeholder=\"例如：已登录排查 / 已知的备份任务导致\">\n      </label>\n      <div class=\"form-actions\">\n        <button class=\"btn primary\" type=\"submit\">确认告警</button>\n        <button class=\"btn\" type=\"button\" data-close>取消</button>\n      </div>\n    </form>")}`);
  dlg.querySelector('#ackForm').onsubmit = async (e) => {
    e.preventDefault();
    const btn = e.target.querySelector('button[type=submit]');
    const d = formData(e.target);
    try {
      await withBusy(btn, () => adminApi('/api/admin/alerts/' + encodeURIComponent(alertId) + '/ack', {
        method: 'POST', body: JSON.stringify({ note: String(d.note || '').trim() }),
      }));
      toast(tr("告警已确认"));
      dlg.close();
      viewAlerts();
    } catch (err) {
      toast(tr("确认失败：") + err.message, 'err');
    }
  };
}

// openSilenceDialog 设置或取消某个范围（global / 规则）的通知静默。
function openSilenceDialog(scope, label, current) {
  const presets = [
    { v: '60', t: tr("1 小时") },
    { v: '360', t: tr("6 小时") },
    { v: '1440', t: tr("24 小时") },
    { v: '10080', t: tr("7 天") },
  ];
  const dlg = document.createElement('div');
  dlg.className = 'modal-mask';
  dlg.innerHTML = `<div class="modal">
    <div class="modal-title">${current ? tr("调整通知静默") : tr("通知静默")} · ${esc(label)}${tr("</div>\n    <p class=\"modal-sub\">静默期间告警仍会正常记录与恢复，只是不再外发通知；到期后自动恢复投递。</p>\n    ")}${current ? `${tr("<p class=\"modal-sub\" data-s=\"color:var(--warn)\">当前静默至 ")}${clock(current.until)}${current.reason ? ' · ' + esc(current.reason) : ''}</p>` : ''}
    <form id="silenceForm" class="form-grid">
      ${selectField(tr("静默时长"), 'minutes', '60', presets)}
      ${field(tr("备注"), 'reason', '', { placeholder: tr("例如：机房维护、迁移窗口") })}
      <div class="form-actions">
        <button class="btn primary" type="submit">${current ? tr("重新静默") : tr("开始静默")}</button>
        ${current ? tr("<button class=\"btn\" type=\"button\" id=\"silenceRemove\">取消静默</button>") : ''}${tr("\n        <button class=\"btn\" type=\"button\" id=\"silenceCancel\">关闭</button>\n      </div>\n    </form>\n  </div>")}`;
  document.body.appendChild(dlg);

  const close = () => dlg.remove();
  dlg.onclick = (e) => { if (e.target === dlg) close(); };
  $('#silenceCancel', dlg).onclick = close;

  const path = '/api/admin/silences/' + encodeURIComponent(scope);
  const removeBtn = $('#silenceRemove', dlg);
  if (removeBtn) {
    removeBtn.onclick = async () => {
      setBusy(removeBtn, true);
      try {
        await adminApi(path, { method: 'DELETE' });
        toast(tr("静默已取消"));
        close();
        viewAlerts();
      } catch (e) {
        toast(tr("取消失败：") + e.message, 'err');
        setBusy(removeBtn, false);
      }
    };
  }

  $('#silenceForm', dlg).onsubmit = async (e) => {
    e.preventDefault();
    const d = formData(e.target);
    const btn = e.target.querySelector('button[type=submit]');
    setBusy(btn, true);
    try {
      await adminApi(path, {
        method: 'PUT',
        body: JSON.stringify({ minutes: Number(d.minutes) || 60, reason: d.reason || '' }),
      });
      toast(tr("静默已生效"));
      close();
      viewAlerts();
    } catch (err) {
      toast(tr("设置失败：") + err.message, 'err');
      setBusy(btn, false);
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
    if (ids.length) sub.push(tr("节点：") + ids.map((id) => nameOf[id] || id).join('、'));
    if (groups.length) sub.push(tr("分组：") + groups.join('、'));
    parts.push(sub.join('；'));
  }
  if (svcIDs.length) {
    const svcName = {};
    (services || []).forEach((s) => { svcName[s.id] = s.name; });
    parts.push(tr("服务：") + svcIDs.map((id) => svcName[id] || id).join('、'));
  }
  return parts.join('；');
}

function durText(sec) {
  if (!sec || sec <= 0) return '—';
  if (sec < 60) return sec + tr(" 秒");
  if (sec < 3600) return (sec / 60) + tr(" 分钟");
  return (sec / 3600) + tr(" 小时");
}

// openRuleDialog 打开规则新建/编辑弹窗
function openRuleDialog(rule, meta, nodes) {
  const editing = !!rule;
  const metrics = meta.metrics || [];
  const severities = meta.severities || [];
  const r = rule || { name: '', metric: 'cpu', op: 'gt', threshold: 90, duration: 300, severity: 'warn', enabled: true, nodeIds: [], groups: [], serviceIds: [] };
  // 预设下拉只有 0/60–1800 秒；编辑带自定义持续时间的规则时必须保留当前值，
  // 否则 <select> 会静默落到首项而改掉告警时序。
  const durationOpts = (meta.durations || []).slice();
  if (!durationOpts.some((x) => Number(x.value) === Number(r.duration))) {
    durationOpts.push({ value: r.duration, label: r.duration + tr(" 秒") });
    durationOpts.sort((a, b) => Number(a.value) - Number(b.value));
  }
  const scopedIDs = r.nodeIds || [];
  const knownIDs = new Set((nodes || []).map((n) => n.id));
  const nodeOptions = (nodes || []).map((n) =>
    `<option value="${esc(n.id)}"${scopedIDs.includes(n.id) ? ' selected' : ''}>${esc(n.name)}</option>`)
    .concat(scopedIDs.filter((id) => !knownIDs.has(id)).map((id) =>
      `<option value="${esc(id)}" selected>${esc(id)}${tr("（节点已不存在）</option>")}`)).join('');
  const services = meta.services || [];
  const scopedSvc = r.serviceIds || [];
  const svcOptions = services.map((s) =>
    `<option value="${esc(s.id)}"${scopedSvc.includes(s.id) ? ' selected' : ''}>${esc(s.name)}</option>`).join('');
  // 通知渠道：按 ID 选。留空=全部启用渠道，与旧行为一致。
  const chanList = meta.channelList || [];
  const scopedChan = r.channels || [];
  const knownChan = new Set(chanList.map((c) => c.id));
  const chanOptions = chanList.map((c) =>
    `<option value="${esc(c.id)}"${scopedChan.includes(c.id) ? ' selected' : ''}>${esc(c.name)}（${esc(c.type)}${c.enabled ? '' : tr("，已停用")}）</option>`)
    .concat(scopedChan.filter((id) => !knownChan.has(id)).map((id) =>
      `<option value="${esc(id)}" selected>${esc(id)}${tr("（渠道已不存在）</option>")}`)).join('');
  const chanField = chanList.length
    ? `${tr("<label class=\"field\" id=\"chanScope\">\n        <span class=\"field-label\">通知渠道（可多选，留空=全部）</span>\n        <select name=\"channels\" multiple size=\"4\">")}${chanOptions}${tr("</select>\n        <span class=\"field-hint\">只发到选中的渠道；渠道在「设置 → 通知」里配置</span>\n      </label>")}`
    : `${tr("<label class=\"field\" id=\"chanScope\">\n        <span class=\"field-label\">通知渠道</span>\n        <span class=\"field-hint\">还没有配置通知渠道，规则将发送到全部渠道（当前为空）。\n          先到「设置 → 通知」添加 Telegram / 企业微信 / Webhook 等渠道。</span>\n      </label>")}`;

  const dlg = document.createElement('div');
  dlg.className = 'modal-mask';
  dlg.innerHTML = `<div class="modal">
    <div class="modal-title">${editing ? tr("编辑规则") : tr("新增规则")}${tr("</div>\n    <p class=\"modal-sub\">阈值需持续满足指定时长才会触发，避免瞬时抖动误报。</p>\n    <form id=\"ruleForm\" class=\"form-grid\">\n      ")}${field(tr("规则名称"), 'name', r.name, { required: true, placeholder: tr("例如 CPU 持续高负载") })}
      ${selectField(tr("监控指标"), 'metric', r.metric, metrics.map((m) => ({ v: m.value, t: m.label + (m.unit ? '（' + m.unit + '）' : '') })))}${tr("\n      <label class=\"field\" id=\"opWrap\">\n        <span class=\"field-label\">比较方式</span>\n        <select name=\"op\">\n          <option value=\"gt\"")}${r.op === 'gt' ? ' selected' : ''}${tr(">高于阈值时触发</option>\n          <option value=\"lt\"")}${r.op === 'lt' ? ' selected' : ''}${tr(">低于阈值时触发</option>\n        </select>\n      </label>\n      <label class=\"field\" id=\"thWrap\">\n        <span class=\"field-label\">阈值 <span id=\"thUnit\"></span></span>\n        <input type=\"number\" name=\"threshold\" value=\"")}${r.threshold}" step="any" min="0">
        <span class="field-hint" id="thHint"></span>
      </label>
      ${selectField(tr("持续时间"), 'duration', String(r.duration), durationOpts.map((x) => ({ v: String(x.value), t: x.label })))}
      ${selectField(tr("告警级别"), 'severity', r.severity, severities.map((x) => ({ v: x.value, t: x.label })))}${tr("\n      <label class=\"field\" id=\"nodeScope\">\n        <span class=\"field-label\">定向节点（可多选，留空=全部）</span>\n        <select name=\"nodeIds\" multiple size=\"4\">")}${nodeOptions}${tr("</select>\n        <span class=\"field-hint\">按住 Ctrl / Cmd 多选</span>\n      </label>\n      <label class=\"field\" id=\"groupScope\">\n        <span class=\"field-label\">定向分组（逗号分隔，留空=全部）</span>\n        <input name=\"groups\" value=\"")}${esc((r.groups || []).join(', '))}${tr("\" placeholder=\"prod, test\">\n        <span class=\"field-hint\">节点与分组建「或」关系；两者都留空表示全部节点</span>\n      </label>\n      <label class=\"field\" id=\"svcScope\">\n        <span class=\"field-label\">定向服务（可多选，留空=全部服务）</span>\n        <select name=\"serviceIds\" multiple size=\"4\">")}${svcOptions}${tr("</select>\n        <span class=\"field-hint\">仅服务类指标生效；服务未配置时保持为空</span>\n      </label>\n      ")}${chanField}
      ${checkbox(tr("启用该规则"), 'enabled', r.enabled)}
      <div class="form-actions">
        <button class="btn primary" type="submit">${editing ? tr("保存修改") : tr("创建规则")}${tr("</button>\n        <button class=\"btn\" type=\"button\" id=\"ruleCancel\">取消</button>\n      </div>\n    </form>\n  </div>")}`;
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
  const serviceMetrics = new Set(['service_down', 'latency', 'loss', 'jitter', 'cert_days', 'domain_days']);
  const heartbeatMetrics = new Set(['heartbeat_missed', 'heartbeat_failed']);

  // offline / service_down 规则没有阈值与比较符，需隐藏；
  // 服务类指标只显示服务定向，节点/分组定向只对节点指标有意义。
  let firstSync = true;
  function syncMetricFields() {
    const m = (meta.metrics || []).find((x) => x.value === metricSel.value);
    const noVal = !!(m && m.noVal);
    const isSvc = serviceMetrics.has(metricSel.value);
    // 控制面自检指标（self_*）不作用于任何节点/服务：隐藏全部定向项，
    // 避免用户选了"定向节点"却发现自检规则根本不看节点。
    const isCtrl = String(metricSel.value || '').indexOf('self_') === 0;
    const isHeartbeat = heartbeatMetrics.has(metricSel.value);
    const isScopeless = isCtrl || isHeartbeat;
    thWrap.style.display = noVal ? 'none' : '';
    opWrap.style.display = noVal ? 'none' : '';
    svcWrap.style.display = isSvc ? '' : 'none';
    nodeWrap.style.display = isSvc || isScopeless ? 'none' : '';
    groupWrap.style.display = isSvc || isScopeless ? 'none' : '';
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
    const isHeartbeat = heartbeatMetrics.has(d.metric);
    const noVal = isOffline || isSvcDown || isHeartbeat;
    const nodeSel = e.target.querySelector('[name=nodeIds]');
    const svcSel = e.target.querySelector('[name=serviceIds]');
    const isCtrl = String(d.metric || '').indexOf('self_') === 0;
    const isScopeless = isCtrl || isHeartbeat;
    const payload = {
      name: d.name,
      metric: d.metric,
      op: isOffline ? 'gt' : d.op,
      duration: Number(d.duration) || 0,
      severity: d.severity,
      enabled: d.enabled,
      nodeIds: isScopeless || !nodeSel ? [] : Array.from(nodeSel.selectedOptions).map((o) => o.value),
      groups: isScopeless ? [] : String(d.groups || '').split(',').map((s) => s.trim()).filter(Boolean),
      serviceIds: isScopeless || !svcSel ? [] : Array.from(svcSel.selectedOptions).map((o) => o.value),
    };
    const chanSel = e.target.querySelector('[name=channels]');
    if (chanSel) payload.channels = Array.from(chanSel.selectedOptions).map((o) => o.value);
    if (!noVal) payload.threshold = Number(d.threshold) || 0;

    const btn = e.target.querySelector('button[type=submit]');
    setBusy(btn, true);
    try {
      if (editing) {
        await adminApi('/api/admin/rules/' + rule.id, { method: 'PUT', body: JSON.stringify(payload) });
        toast(tr("规则已更新"));
      } else {
        await adminApi('/api/admin/rules', { method: 'POST', body: JSON.stringify(payload) });
        toast(tr("规则已创建"));
      }
      close();
      viewAlerts();
    } catch (err) {
      toast(tr("保存失败：") + err.message, 'err');
      setBusy(btn, false);
    }
  };
}

// ruleCondText 把一条规则/模板的条件写成一行可读文案，模板列表与规则表共用同一口径。
function ruleCondText(r, metricMap) {
  const m = metricMap ? metricMap[r.metric] : null;
  const unit = m ? m.unit : '';
  if (r.metric === 'offline') return `${tr("超过 ")}${r.duration > 0 ? durText(r.duration) : tr("即刻")}${tr(" 未上报")}`;
  if (m && m.noVal) return m.label;
  const op = r.op === 'lt' ? tr("低于") : tr("高于");
  return `${m ? m.label : r.metric} ${op} ${r.threshold}${unit}`;
}

// ruleTemplatePayload 由模板项构造创建规则的请求体：offline / service_down / 心跳类没有阈值，其余带 threshold。
function ruleTemplatePayload(t) {
  const payload = {
    id: t.id, name: t.name, metric: t.metric, op: t.op,
    duration: t.duration, severity: t.severity, enabled: true,
  };
  if (!['offline', 'service_down', 'heartbeat_missed', 'heartbeat_failed'].includes(t.metric)) payload.threshold = t.threshold;
  return payload;
}

// createRuleFromTemplate 按模板创建一条规则；返回 'ok' | 'exists'（409 已存在）| 'fail'。
async function createRuleFromTemplate(t) {
  try {
    await adminApi('/api/admin/rules', { method: 'POST', body: JSON.stringify(ruleTemplatePayload(t)) });
    return 'ok';
  } catch (err) {
    return /已存在|409/.test(err.message || '') ? 'exists' : 'fail';
  }
}

// openRuleTemplateDialog 规则模板：内置一组常见故障的预设，一键建成正式规则。
// 模板带固定 ID，因此"补齐缺失"是幂等的；已存在的会显示为「已启用」。
function openRuleTemplateDialog(meta, rules) {
  const tpls = (meta && meta.templates) || [];
  const existing = new Set((rules || []).map((r) => r.id));
  const metricMap = {};
  (meta.metrics || []).forEach((m) => { metricMap[m.value] = m; });
  const sevLabel = { critical: tr("严重"), warn: tr("警告"), info: tr("信息") };

  const rows = tpls.map((t) => {
    const on = existing.has(t.id);
    return `<div data-s="display:flex;gap:12px;align-items:flex-start;padding:11px 0;border-top:1px solid var(--line)">
      <div data-s="flex:1;min-width:0">
        <div data-s="display:flex;gap:8px;align-items:center;flex-wrap:wrap">
          <span class="strong">${esc(t.name)}</span>
          <span class="badge ${t.severity === 'critical' ? 'crit' : t.severity === 'warn' ? 'warn' : 'mute'}">${sevLabel[t.severity] || esc(t.severity)}</span>
          <span data-s="font-size:11.5px;color:var(--fg-3)">${esc(ruleCondText(t, metricMap))}${t.duration > 0 ? tr(" · 持续 ") + durText(t.duration) : ''}</span>
        </div>
        <div class="field-hint" data-s="margin-top:3px">${esc(t.desc || '')}</div>
      </div>
      ${on
        ? tr("<span class=\"badge ok\" data-s=\"flex-shrink:0\">已启用</span>")
        : `<button class="btn tiny" type="button" data-tpl-create="${esc(t.id)}${tr("\" data-s=\"flex-shrink:0\">创建</button>")}`}
    </div>`;
  }).join('');

  const dlg = openDialog(tr("规则模板"), `${tr("\n    <p class=\"modal-sub\">这些是最常见的故障场景，阈值与持续时长都按经验设好；创建后仍可照常编辑阈值、级别与定向范围。模板使用固定 ID，重复套用不会产生同名规则。</p>\n    <div data-s=\"max-height:52vh;overflow:auto\">")}${rows || tr("<div class=\"empty\">服务端未下发模板（可能是旧版本）</div>")}${tr("</div>\n    <div class=\"form-actions\" data-s=\"margin-top:12px\">\n      <button class=\"btn\" type=\"button\" data-close>关闭</button>\n    </div>")}`);

  dlg.querySelectorAll('[data-tpl-create]').forEach((b) => {
    b.onclick = async () => {
      if (!state.authenticated) { toast(tr("当前会话没有管理权限"), 'err'); return; }
      const t = tpls.find((x) => x.id === b.dataset.tplCreate);
      if (!t) return;
      setBusy(b, true);
      const r = await createRuleFromTemplate(t);
      if (r === 'fail') { setBusy(b, false); toast(tr("创建失败：") + t.name, 'err'); return; }
      toast(r === 'exists' ? tr("该规则已存在") : tr("已创建：") + t.name);
      dlg.close();
      viewAlerts();
    };
  });

}
