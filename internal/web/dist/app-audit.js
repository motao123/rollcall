import { tr } from './app-i18n.js';
/* Rollcall 管理台模块：审计日志视图
 * 零构建链（go:embed 直接分发）。原生 ES 模块：index.html 仅加载入口 /app.js，其余模块通过显式 import 声明依赖。
 */

import { $, $$, bytes, clock, emptyForSearch, emptyStateHTML, esc, sectionActions, state } from './app-core.js';
import { kpi } from './app-ui.js';
import { adminApi } from './app-admin.js';
import { showLoginGate } from './app.js';

/* ---------------- 审计日志 ---------------- */

const AUDIT_ACTIONS = [
  ['', tr("全部动作")],
  ['auth.login', tr("登录成功")],
  ['auth.login_failed', tr("登录失败")],
  ['auth.logout', tr("退出登录")],
  ['nodes.create', tr("新增节点")],
  ['nodes.update', tr("编辑节点")],
  ['nodes.delete', tr("删除节点")],
  ['nodes.batch', tr("批量操作节点")],
  ['agent-upgrades.create', tr("创建升级清单")],
  ['agent-upgrades.delete', tr("删除升级清单")],
  ['services.create', tr("新增服务")],
  ['services.update', tr("编辑服务")],
  ['services.delete', tr("删除服务")],
  ['rules.create', tr("新增告警规则")],
  ['rules.update', tr("编辑告警规则")],
  ['rules.delete', tr("删除告警规则")],
  ['settings.update', tr("修改设置")],
  ['statuspage.update', tr("修改状态页")],
  ['incidents.create', tr("发布事件")],
  ['incidents.update', tr("更新事件进展")],
  ['maintenance.create', tr("创建维护窗口")],
  ['tokens.create', tr("创建令牌")],
  ['tokens.delete', tr("删除令牌")],
  ['backup.export', tr("导出备份")],
  ['backup.run', tr("手动自动备份")],
  ['backup.restore', tr("导入备份")],
  ['export.action', tr("导出数据")],
  ['notify.test', tr("测试通知")],
];

export async function viewAudit() {
  if (!state.authenticated) {
    state.authRequired = true;
    showLoginGate();
    return;
  }
  const f = state.auditFilters;
  const limit = 20;
  const params = new URLSearchParams({
    limit: String(limit),
    offset: String(Math.max(0, (state.auditPage - 1) * limit)),
    range: f.range,
  });
  if (f.action) params.set('action', f.action);
  if (state.search) params.set('q', state.search);
  const d = await adminApi('/api/admin/audit?' + params.toString());
  const entries = d.entries || [];
  const stats = d.stats || {};
  const total = d.total || 0;
  const pages = Math.max(1, Math.ceil(total / limit));
  const page = Math.max(1, Math.min(pages, state.auditPage));
  state.auditPage = page;

  const statusBadge = (code) => {
    const cls = code >= 500 ? 'crit' : code >= 400 ? 'warn' : 'ok';
    return `<span class="badge ${cls}">${code || '—'}</span>`;
  };
  const roleLabel = { session: tr("会话"), 'api-token': tr("API 令牌"), 'admin-token': tr("管理令牌"), basic: 'Basic' };
  const fmtTime = (ts) => new Date(ts * 1000).toLocaleString('zh-CN', { hour12: false });
  // 导出链接复用当前筛选（时间范围/动作/关键词），由服务端生成 CSV/JSONL 附件；
  // 默认最多 10000 条（服务端上限 50000），不受当前分页限制。
  const exportHref = (format) => {
    const p = new URLSearchParams({ format });
    if (f.action) p.set('action', f.action);
    if (state.search) p.set('q', state.search);
    const now = Math.floor(Date.now() / 1000);
    const rangeSecs = { '24h': 86400, '7d': 7 * 86400, '30d': 30 * 86400, '90d': 90 * 86400 };
    if (rangeSecs[f.range]) p.set('from', String(now - rangeSecs[f.range]));
    return '/api/admin/audit/export?' + p.toString();
  };

  $('#view').innerHTML = `
    <div class="kpis" data-s="margin-bottom:20px">
      ${kpi(tr("匹配记录"), total, tr("条"), `${tr("当前筛选 · 每页 ")}${limit}${tr(" 条")}`)}
      ${kpi(tr("内存保留"), stats.count || 0, tr("条"), tr("最近操作可直接检索"))}
      ${kpi(tr("保留期"), stats.retentionDays || 90, tr("天"), tr("过期自动清理"))}
      ${kpi(tr("审计文件"), bytes(stats.bytes || 0), '', stats.earliest ? tr("最早 ") + clock(stats.earliest) : tr("尚无记录"))}${tr("\n    </div>\n\n    <section class=\"section\">\n      <div class=\"section-head\">\n        <h2 class=\"section-title\">管理操作</h2>\n        ")}${sectionActions(tr("只记录元数据，不保存请求体与密码"))}
      </div>
      <div class="panel panel-pad" data-s="margin-bottom:12px">
        <div class="toolbar">
          <select id="auditRange">
            ${[['24h', tr("最近 24 小时")], ['7d', tr("最近 7 天")], ['30d', tr("最近 30 天")], ['90d', tr("最近 90 天")], ['', tr("全部时间")]]
              .map(([v, t]) => `<option value="${v}"${v === f.range ? ' selected' : ''}>${t}</option>`).join('')}
          </select>
          <select id="auditAction">
            ${AUDIT_ACTIONS.map(([v, t]) => `<option value="${esc(v)}"${v === f.action ? ' selected' : ''}>${esc(t)}</option>`).join('')}
          </select>
          <select id="auditExportFormat" aria-label="${tr("导出格式")}">
            <option value="csv">${tr("CSV（表格）")}</option>
            <option value="jsonl">${tr("JSONL（每行一条）")}</option>
          </select>
          <a class="btn tiny" id="auditExport" href="${esc(exportHref('csv'))}">${tr("导出筛选结果")}</a>
          <span class="section-meta">${state.search ? tr("关键词：") + esc(state.search) : tr("可在右上角搜索操作人、路径或 IP")}${tr("</span>\n        </div>\n      </div>\n      <div class=\"table-wrap\">\n        <table class=\"audit-table\" data-page-size=\"10\">\n          <thead><tr><th>时间</th><th>动作</th><th>操作人</th><th>方式</th><th>方法</th><th>路径</th><th class=\"num\">状态</th><th>IP</th></tr></thead>\n          <tbody>")}${entries.map((e) => `<tr>
            <td class="mono" data-s="font-size:11.5px;white-space:nowrap">${esc(fmtTime(e.ts))}</td>
            <td class="strong">${esc(e.action)}${e.detail ? `<div class="field-hint">${esc(e.detail)}</div>` : ''}</td>
            <td>${esc(e.actor || '—')}</td>
            <td>${roleLabel[e.role] ? `<span class="badge mute">${roleLabel[e.role]}</span>` : '—'}</td>
            <td class="mono" data-s="font-size:11px">${esc(e.method || '—')}</td>
            <td class="mono" data-s="font-size:11.5px">${esc(e.path || '—')}</td>
            <td class="num">${statusBadge(e.status)}</td>
            <td class="mono" data-s="font-size:11.5px">${esc(e.ip || '—')}</td>
          </tr>`).join('') || `<tr><td colspan="8" class="cell-empty">${state.search
            ? emptyForSearch(tr("审计记录"))
            : (f.action || f.range)
              ? emptyStateHTML(tr("没有匹配的审计记录"), { hint: tr("当前时间范围与动作筛选下没有记录；调整上方筛选条件后再试。") })
              : emptyStateHTML(tr("暂无审计记录"), { hint: tr("登录、配置修改、令牌增删与数据导出都会记录在这里。") })}</td></tr>`}</tbody>
        </table>
      </div>
      ${pages > 1 ? `${tr("<div class=\"table-pager\" role=\"navigation\" aria-label=\"审计记录分页\">\n        <button class=\"btn tiny\" type=\"button\" data-audit-page=\"-1\" aria-label=\"上一页\" ")}${page <= 1 ? 'disabled' : ''}${tr(">上一页</button>\n        <span class=\"pager-info\" aria-live=\"polite\">第 <b class=\"mono\">")}${page}</b> / ${pages}${tr(" 页 · 共 ")}${total}${tr(" 条</span>\n        <button class=\"btn tiny\" type=\"button\" data-audit-page=\"1\" aria-label=\"下一页\" ")}${page >= pages ? 'disabled' : ''}${tr(">下一页</button>\n      </div>")}` : ''}${tr("\n      <p class=\"field-hint section-hint\">\n        审计日志保存在数据目录的 <code>audit.jsonl</code>（权限 0600），保留 ")}${stats.retentionDays || 90}${tr(" 天。\n        登录失败、令牌增删、配置修改与数据导出都会记录；不记录请求体，避免密码与令牌泄露。\n      </p>\n    </section>")}`;

  $('#auditRange').onchange = (e) => {
    state.auditFilters.range = e.target.value;
    state.auditPage = 1;
    viewAudit();
  };
  $('#auditAction').onchange = (e) => {
    state.auditFilters.action = e.target.value;
    state.auditPage = 1;
    viewAudit();
  };
  const exportSelect = $('#auditExportFormat');
  const exportLink = $('#auditExport');
  if (exportSelect && exportLink) {
    exportSelect.onchange = () => { exportLink.href = exportHref(exportSelect.value); };
  }
  $$('[data-audit-page]').forEach((b) => {
    b.onclick = () => {
      state.auditPage = page + Number(b.dataset.auditPage);
      viewAudit();
    };
  });
}
