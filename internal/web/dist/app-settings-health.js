import { tr } from './app-i18n.js';
/* Rollcall 管理台模块：实例健康卡片、能力矩阵与设置页标签激活/定位
 * 零构建链（go:embed 直接分发）。原生 ES 模块：index.html 仅加载入口 /app.js，其余模块通过显式 import 声明依赖。
 */

import { $$, bytes, esc, state } from './app-core.js';
import { adminApi } from './app-admin.js';

/* ---------------- 实例健康 ---------------- */

// 设置页健康轮询定时器由本模块持有；ES 模块的导入绑定只读，因此视图模块
// 通过 startHealthTimer() 重置轮询，而不是直接给 healthTimer 赋值。
export function startHealthTimer() {
  if (healthTimer) clearInterval(healthTimer);
  healthTimer = setInterval(refreshHealthCard, 5000);
}

let healthTimer = null;

// SSE 连接（见 tickLive 附近的 __ensureStream）

// healthBody 渲染卡片主体。所有数值都可缺省：老服务端没有该接口时
// 前端不应整页报错，只是不显示这块。
export function healthBody(h) {
  if (!h || !h.nodes) return `${tr("<div class=\"empty\">实例状态暂时不可用</div>")}`;
  const s = h.save || {}, mem = h.memory || {}, rep = h.reports || {};
  const nodes = h.nodes || {}, nt = h.notify || {};

  const up = Number(h.uptimeSeconds) || 0;
  const upText = up >= 86400
    ? `${Math.floor(up / 86400)}${tr(" 天 ")}${Math.floor((up % 86400) / 3600)}${tr(" 小时")}`
    : up >= 3600 ? `${Math.floor(up / 3600)}${tr(" 小时 ")}${Math.floor((up % 3600) / 60)}${tr(" 分")}`
      : up >= 60 ? `${Math.floor(up / 60)}${tr(" 分钟")}` : `${Math.round(up)}${tr(" 秒")}`;

  const expected = Number(rep.expected) || 0;
  const got = Number(rep.last60s) || 0;
  // 低于预期的 60% 才算"掉队"：上报本来就有抖动，卡太严会长期显示黄色。
  const reportOk = expected === 0 || got >= expected * 0.6;

  const total = Math.max(1, (s.copyMs || 0) + (s.marshalMs || 0) + (s.encodeMs || 0) + (s.writeMs || 0));
  // 亚毫秒的段显示 <0.1 而不是 0.0：后者会被误读成"没花时间"
  const msText = (v) => {
    const n = Number(v) || 0;
    if (n <= 0) return '0 ms';
    return n < 0.05 ? '<0.1 ms' : n.toFixed(1) + ' ms';
  };
  const seg = (label, ms, color) => `
    <div data-s="display:flex;align-items:center;gap:8px;margin:5px 0">
      <span data-s="width:56px;color:var(--fg-3);font-size:11.5px">${label}</span>
      <span data-s="flex:1;height:6px;background:var(--panel-2);border-radius:3px;overflow:hidden">
        <span data-s="display:block;height:100%;width:${Math.max(1, (Number(ms) || 0) / total * 100).toFixed(1)}%;background:${color}"></span>
      </span>
      <span class="mono" data-s="width:62px;text-align:right;font-size:11.5px">${msText(ms)}</span>
    </div>`;

  return `
    <div class="health-grid">
      <div>
        <div data-s="display:flex;gap:8px;flex-wrap:wrap;margin-bottom:10px">
          <span class="badge mute">${esc(h.version || 'dev')}${tr("</span>\n          <span class=\"badge mute\">运行 ")}${upText}</span>
          <span class="badge ${nodes.online === nodes.total ? 'ok' : 'warn'}${tr("\">在线 ")}${nodes.online}/${nodes.total}${tr("</span>\n          <span class=\"badge mute\">限速条目 ")}${Number(h.limiterEntries) || 0}${tr("</span>\n        </div>\n        <div class=\"field-hint\" data-s=\"display:grid;grid-template-columns:repeat(auto-fit,minmax(150px,1fr));gap:6px 14px\">\n          <span class=\"health-stat\">内存（堆）：<b class=\"mono\">")}${bytes(mem.heapAllocBytes)}${tr("</b></span>\n          <span class=\"health-stat\">协程：<b class=\"mono\">")}${Number(h.goroutines) || 0}${tr("</b></span>\n          <span class=\"health-stat\">上报（60s）：<b class=\"mono\">")}${got}${tr("</b> / 预期 <b class=\"mono\">")}${expected}${tr("</b></span>\n          <span class=\"health-stat\">速率：<b class=\"mono\">")}${(Number(rep.perSecond) || 0).toFixed(2)}${tr("</b> 次/秒</span>\n          <span class=\"health-stat\">通知队列：<b class=\"mono\">")}${Number(nt.pending) || 0}${tr("</b> 待投递</span>\n          <span class=\"health-stat\">已送达：<b class=\"mono\">")}${Number(nt.sent) || 0}</b></span>
        </div>
        <div data-s="margin-top:10px">
          <span class="badge ${reportOk ? 'ok' : 'warn'}">${reportOk ? tr("采集正常") : tr("采集可能掉队")}</span>
          <span class="badge ${(Number(s.failures) || 0) === 0 ? 'ok' : 'crit'}${tr("\">快照失败 ")}${Number(s.failures) || 0}${tr("</span>\n        </div>\n      </div>\n      <div>\n        <div data-s=\"display:flex;justify-content:space-between;align-items:baseline;margin-bottom:6px\">\n          <span class=\"sub-title\">最近一次快照</span>\n          <span class=\"mono\" data-s=\"font-size:11.5px;color:var(--fg-3)\">\n            ")}${(Number(s.lastDurationMs) || 0).toFixed(0)} ms · ${bytes(s.bytes)}
          </span>
        </div>
        ${seg(tr("深拷贝"), s.copyMs, 'var(--accent)')}
        ${seg('JSON', s.marshalMs, 'var(--accent-2)')}
        ${seg('gzip', s.encodeMs, 'var(--ok)')}
        ${seg(tr("写盘"), s.writeMs, 'var(--fg-3)')}
        ${Number(s.seriesMs) > 0 ? seg(tr("历史分片"), s.seriesMs, 'var(--crit)') : ''}${tr("\n        <div class=\"field-hint\" data-s=\"margin-top:8px\">\n          配置与当前态每 60 秒一次，历史分片每 5 分钟一次（各自独立计费）；\n          编码与压缩都在锁外。上次成功：")}${Number(s.lastSuccessAgoSeconds) || 0}${tr(" 秒前。\n        </div>\n      </div>\n    </div>")}`;
}

async function refreshHealthCard() {
  const el = document.getElementById('healthBody');
  // 切走页面后定时器还在跑，这里必须自检，否则会往不存在的节点写。
  if (!el || state.route !== 'settings') return;
  try {
    const h = await adminApi('/api/admin/health');
    el.innerHTML = healthBody(h);
  } catch (e) {
    // 轮询失败不覆盖页面：卡片保留上一次的数据，避免闪成错误态。
  }
}

// 能力矩阵：设置页尾部的静态自述。只陈述事实、与 README 功能清单同步维护，
// 不从接口取数——它是文档，不是状态面板；口径与竞品对照页一致（● ◐ ○ –）。
const CAP_MATRIX = [
  [tr("采集与指标"), [
    [tr("基础资源指标（CPU / 内存 / Swap / 磁盘 / 负载 / TCP / 进程 / 运行时长 / 网络）"), 'yes', '#/nodes', tr("节点详情 1h–365d 时序图")],
    [tr("多挂载点 / 每网卡 / 磁盘 I/O 分项采集"), 'yes', '#/nodes', tr("节点详情可展开")],
    [tr("平台范围：仅 Linux 有指标采集"), 'part', '', tr("Windows/macOS 可接入但无数据（占位实现）")],
    [tr("SSH 登录记录（Agent 读 wtmp，只报增量）"), 'part', '#/nodes', tr("依赖节点 sshd 实际写入 wtmp")],
    [tr("GPU / 温度 / 容器级指标"), 'no', '', tr("未采集")],
    [tr("统计网卡自动过滤（bond 从属 / veth / docker / cni）"), 'yes', '', tr("网卡集合不可手动指定")],
  ]],
  [tr("服务探测"), [
    [tr("HTTP(S) / TCP / DNS / ICMP 四种探测"), 'yes', '#/services', tr("异常自动置顶，同目标并排对比")],
    [tr("证书到期 / 丢包率 / 抖动指标与阈值告警"), 'yes', '#/alerts', tr("规则模板一键套用")],
    [tr("探测由控制端统一发起"), 'yes', '#/services', tr("节点侧探测刻意不做（Agent 单向边界）")],
  ]],
  [tr("告警与通知"), [
    [tr("资源 / 离线 / 流量配额 / 到期 / 延迟 / 丢包 / 抖动规则"), 'yes', '#/alerts', tr("逐规则静默与全局免打扰")],
    [tr("10 通知通道 + 本地插件"), 'yes', '#/settings', tr("Outbox 持久化重试，逐通道测试")],
    [tr("IP 变更 / 后台登录 / 多台离线合并通知"), 'yes', '#/settings', ''],
  ]],
  [tr("历史与容量"), [
    [tr("分层保留：24h 原始 / 7d 1m / 30d 5m / 365d 1h"), 'yes', '#/nodes', tr("长范围自动聚合，不拉全量原始点")],
    [tr("加密配置备份 + 自动调度"), 'yes', '#/settings', 'AES-256-GCM'],
  ]],
  [tr("公开状态页"), [
    [tr("总开关 + 访问令牌 + 逐台隐藏 + 公开备注"), 'yes', '#/statuspage', tr("默认开启；显式关闭时匿名一律 404")],
    [tr("24h 色块 / 历史趋势 / 地图 / 活动流 / 维护窗口 / 事件"), 'yes', '#/statuspage', tr("板块可拖拽排序")],
    [tr("主题包（公开页皮肤）"), 'part', '#/settings', tr("脚本与面板同源执行，安装等同授予管理员权限")],
  ]],
  [tr("安全"), [
    [tr("Agent 只读（无 os/exec、无监听端口）"), 'yes', '', tr("go list -deps 可验证")],
    [tr("上报签名（时间戳 + nonce + HMAC-SHA256，可强制）"), 'yes', '#/settings', tr("强制开启后未签名节点被拒绝")],
    [tr("Ed25519 发行验签 + Agent 签名自更新 + 自动回滚"), 'yes', '#/settings', ''],
    [tr("TOTP / 登录失败限速 / 管理操作审计"), 'yes', '#/audit', ''],
    [tr("Passkey / 安全入口 / 多用户"), 'no', '', tr("未提供；多用户为刻意不做")],
  ]],
  [tr("接口与集成"), [
    [tr("作用域 API 令牌 / Prometheus /metrics / CSV 导出"), 'yes', '#/settings', ''],
    [tr("只读 MCP 服务器（rollcall-mcp，stdio）"), 'yes', '#/settings', tr("7 个只读工具，scopes=read 令牌")],
  ]],
  [tr("部署"), [
    [tr("单二进制零外部依赖 / Linux 四架构"), 'yes', '', 'amd64 / arm64 / arm / 386'],
    [tr("Docker（Dockerfile 自行构建）"), 'yes', '', 'docker build --build-arg VERSION=vX.Y.Z'],
    [tr("一键升级 / 回滚（验签 + 健康检查 + 失败自动回滚）"), 'yes', '', 'deploy/rollcall-server-upgrade.sh'],
  ]],
];

export function capMatrixHTML() {
  const sym = { yes: ['●', 'cap-yes'], part: ['◐', 'cap-part'], no: ['○', 'cap-no'], na: ['–', 'cap-na'] };
  const body = CAP_MATRIX.map(([group, rows]) => {
    const trs = rows.map(([name, st, link, desc]) => {
      const s = sym[st] || sym.no;
      const label = link ? `<a class="row-link" href="${esc(link)}">${esc(name)}</a>` : esc(name);
      return `<tr><td class="strong">${label}</td>
        <td class="num"><span class="cap-dot ${s[1]}" title="${st === 'yes' ? tr("具备") : st === 'part' ? tr("部分或有前提") : tr("未提供")}">${s[0]}</span></td>
        <td class="cap-desc">${esc(desc || '—')}</td></tr>`;
    }).join('');
    return `<tr class="cap-group"><td colspan="3">${esc(group)}</td></tr>${trs}`;
  }).join('');
  return `${tr("\n    <section class=\"section\">\n      <div class=\"section-head\">\n        <h2 class=\"section-title\">能力矩阵</h2>\n        <span class=\"section-meta\">静态自述 · 与 README 功能清单同步维护</span>\n      </div>\n      <div class=\"panel panel-pad\">\n        <div class=\"cap-legend\">\n          <span><span class=\"cap-dot cap-yes\">●</span> 具备</span>\n          <span><span class=\"cap-dot cap-part\">◐</span> 部分或有前提</span>\n          <span><span class=\"cap-dot cap-no\">○</span> 未提供</span>\n        </div>\n        <div class=\"table-wrap\"><table class=\"assets-table\">\n          <thead><tr><th>能力</th><th class=\"num\">状态</th><th>说明 / 去哪看</th></tr></thead>\n          <tbody>")}${body}</tbody>
        </table></div>
      </div>
    </section>`;
}

// 设置页 7 个页签：按「诊断 → 采集 → 通知 → 权限 → 数据 → 外观」排列。
// 页签 id 与提示文案供视图模板与激活逻辑共用（v1.81.4 页签重组）。
export const SETTINGS_TABS = ['instance', 'nodes', 'probe', 'notify', 'access', 'backup', 'appearance'];
export const SETTINGS_TAB_LABELS = {
  instance: '实例状态', nodes: '节点与 Agent', probe: '探测与采集', notify: '通知与集成',
  access: '成员与权限', backup: '备份与数据', appearance: '外观主题',
};
// 旧版页签 id 与 ?tab= 深链映射到新页签：health→instance、monitor→probe、webhooks→notify、account→access、storage→backup。
export const SETTINGS_TAB_ALIAS = {
  health: 'instance', nodes: 'nodes', monitor: 'probe', webhooks: 'notify', account: 'access',
  storage: 'backup', appearance: 'appearance',
  instance: 'instance', probe: 'probe', notify: 'notify', access: 'access', backup: 'backup',
};

// 切换设置页分类页签：只切换可见性，不重新拉数据（DOM 全量在册，绑定不受影响）。
// 用 replaceState 写回 ?tab= 便于刷新/分享定位——它不触发 hashchange，不会整页重渲染。
export function activateSettingsTab(id) {
  id = SETTINGS_TAB_ALIAS[id] || 'instance';
  if (!SETTINGS_TABS.includes(id)) id = 'instance';
  $$('#settingsTabs .settings-tab').forEach((b) => {
    const on = b.dataset.tab === id;
    b.classList.toggle('active', on);
    b.setAttribute('aria-selected', on ? 'true' : 'false');
    b.tabIndex = on ? 0 : -1;
  });
  $$('#view .tab-page').forEach((p) => p.classList.toggle('active', p.dataset.tp === id));
  try { localStorage.setItem('rollcall.settings.tab', id); } catch (_) { /* 隐私模式忽略 */ }
  history.replaceState(null, '', '#/settings?tab=' + id);
}

// 页签吸顶位置 = 顶栏实际高度（顶栏 sticky 在窗口滚动之上，页签紧贴其下）。
// CSS 里给了 58px 兜底，这里按真实布局校正；窄屏顶栏换行变高也跟得上。
export function positionSettingsTabs() {
  const bar = document.getElementById('settingsTabs');
  const tb = document.querySelector('.topbar');
  if (!bar || !tb) return;
  bar.style.top = tb.offsetHeight + 'px';
}
window.addEventListener('resize', positionSettingsTabs);
