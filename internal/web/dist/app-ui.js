import { tr } from './app-i18n.js';
/* Rollcall 管理台模块（按原 app.js 分区行号切分；原生 ES 模块，依赖见文件头 import）
 * 零构建链：这些文件由 go:embed 直接分发，无打包/转译步骤。
 * 原生 ES 模块：index.html 仅加载入口 /app.js，其余模块通过显式 import 声明依赖。
 */

import { bytes, dur, esc, flagEmoji, hasNodeData, nodeState, osBadge, pct, sparkline, tone } from './app-core.js';

/* ---------------- 组件 ---------------- */

function barRow(label, pctVal, warnAt = 75, critAt = 90) {
  if (pctVal == null) {
    return `<div class="nb-row">
      <span class="nb-label">${label}</span>
      <span class="nb-track"></span>
      <span class="nb-val mono">—</span>
    </div>`;
  }
  const t = tone(pctVal, warnAt, critAt);
  const color = t === 'crit' ? 'var(--crit)' : t === 'warn' ? 'var(--warn)' : 'var(--accent)';
  return `<div class="nb-row">
    <span class="nb-label">${label}</span>
    <span class="nb-track"><span class="nb-fill" data-s="width:${Math.min(100, pctVal).toFixed(1)}%;background:${color}"></span></span>
    <span class="nb-val mono">${pctVal.toFixed(0)}%</span>
  </div>`;
}

export function kpi(label, value, unit, foot) {
  return `<div class="kpi">
    <div class="kpi-label">${label}</div>
    <div class="kpi-value"><span class="mono">${value}</span>${unit ? `<span class="kpi-unit">${unit}</span>` : ''}</div>
    ${foot ? `<div class="kpi-foot">${foot}</div>` : ''}
  </div>`;
}

// tbar 表格单元格里的迷你用量条：数值 + 底部细条，一眼可比。
export function tbar(v, warnAt = 75, critAt = 90) {
  if (v == null) return '<span class="mono" data-s="color:var(--fg-3)">—</span>';
  const tone = v >= critAt ? 'crit' : v >= warnAt ? 'warn' : 'ok';
  const color = tone === 'crit' ? 'var(--crit)' : tone === 'warn' ? 'var(--warn)' : 'var(--accent)';
  return `<span class="tbar"><span class="tbar-fill ${tone}" data-s="width:${Math.min(100, v).toFixed(1)}%;background:${color}"></span></span><span class="mono tbar-val">${v.toFixed(0)}%</span>`;
}

export function nodeCard(n) {
  const hasData = hasNodeData(n);
  const cpu = hasData ? n.latest.cpuPct || 0 : null;
  const mem = hasData ? pct(n.latest.memUsed, n.latest.memTotal) : null;
  const disk = hasData ? pct(n.latest.diskUsed, n.latest.diskTotal) : null;
  const spark = (n.spark || []).map((p) => p.v);
  const st = nodeState(n);
  const cardCls = n.state === 'offline' ? 'offline' : n.state === 'stale' ? 'stale' : '';
  const days = n.expireAt ? Math.ceil((new Date(n.expireAt).getTime() - Date.now()) / 86400000) : null;
  const expireBadge = days != null && days <= 30
    ? `<span class="badge $${days < 0 ? 'crit' : days <= 7 ? 'crit' : 'warn'}${tr("\" title=\"到期 ")}${esc(n.expireAt)}">$${days < 0 ? '已过期' : days + ' 天'}</span>` : '';
  const agentBadge = n.agentOutdated
    ? `<span class="badge warn" title="Agent $${esc(n.agentVersion || '')}${tr(" 低于控制端\">可升级</span>")}` : '';
  const flag = flagEmoji(n.country);
  const priceBadge = n.price
    ? `${tr("<span class=\"badge\" title=\"年付续费价\">")}${n.currency === 'CNY' ? '¥' : '$'}$${n.price}</span>` : '';
  const osLabel = osBadge(n.host?.os);

  return `<article class="node-card $${cardCls} $${n.alerts > 0 ? 'alerting' : ''}" data-node="$${esc(n.id)}">
    <div class="nc-head">
      <span class="dot $${st.tone}"></span>
      <span class="nc-name">$${esc(n.name)}</span>
      $${flag ? `<span class="nc-flag" title="${esc(n.country)}">${flag}</span>` : ''}
      <span class="nc-tag">$${esc(n.provider || '—')}</span>
      $${priceBadge}$${expireBadge}$${agentBadge}
      <span class="nc-status">$${st.text}</span>
    </div>
    <div class="nc-bars">
      $${barRow('CPU', cpu, 75, 90)}
      $${barRow('内存', mem, 80, 92)}
      $${barRow('磁盘', disk, 80, 90)}
    </div>
    <div class="nc-spark">$${sparkline(spark, st.tone === 'ok' ? 'var(--accent)' : 'var(--fg-3)')}</div>
    <div class="nc-foot">
      $${osLabel ? `<span title="${esc(n.host?.os || '')}">${osLabel}</span><span class="sep">·</span>` : ''}
      <span>$${esc(n.region || '—')}${tr("</span>\n      <span class=\"sep\">·</span>\n      <span class=\"mono\" title=\"累计入站\">")}${hasData ? '↓' + bytes(n.latest.netRx) : '—'}${tr("</span>\n      <span class=\"sep\">·</span>\n      <span class=\"mono\" title=\"累计出站\">")}${hasData ? '↑' + bytes(n.latest.netTx) : '—'}</span>
      <span class="sep">·</span>
      <span>$${hasData ? dur(n.latest.uptime) : '—'}</span>
    </div>
  </article>`;
}
