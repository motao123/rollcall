import { tr } from './app-i18n.js';
/* Rollcall 管理台模块：节点详情
 * 零构建链（go:embed 直接分发）。原生 ES 模块：index.html 仅加载入口 /app.js，其余模块通过显式 import 声明依赖。
 */

import { $, $$, ago, api, areaChart, bytes, clock, copyText, dur, esc, isAdminRole, nodeState, pct, rate, state, trafficModeLabel } from './app-core.js';
import { adminApi, toast } from './app-admin.js';
import { loginStateHtml, openTrafficAdjustDialog } from './app-views-overview.js';
import { showAgentConfig } from './app-settings-agent.js';
import { showNodeEdit } from './app-statuspage.js';
import { render } from './app.js';

export async function viewNodeDetail(id) {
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
  // 角色分层：编辑资产 / 接入令牌 / 流量校正与配额设置均为管理动作（管理员 / 主账号）。
  const canManage = isAdminRole();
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
      ? tr("温度：Agent 报告本机有 hwmon 传感器，但该区间内没有读数（检查传感器是否可读）")
      : capsKnown
        ? tr("温度：本机没有可读的 hwmon 传感器（大多数 VPS 如此，属正常）")
        : tr("温度：Agent 未上报采集能力（v1.40.0 起支持），暂无法区分「无传感器」与「读取失败」"))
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
    let out = `<div class="chart-foot mono"${p95 ? tr(" title=\"p95 取区间内最差时段的桶内 95% 分位（直方图近似，误差 ≤ 档宽一半）\"") : ''}${tr(">均值 ")}${fmt(vals.reduce((a, b) => a + b, 0) / vals.length)}${tr(" · 峰值 ")}${fmt(Math.max(...vals))}`;
    if (p95) out += ` · <span data-s="color:var(--fg-2)">p95 ${fmt(p95)}</span>`;
    // 机群均值（窗口内有数据的部分）：回答"是不是只有这台异常"。
    if (Array.isArray(fleetVals)) {
      const fv = fleetVals.filter((v) => typeof v === 'number' && isFinite(v));
      if (fv.length) out += `${tr(" · <span data-s=\"color:var(--fg-2)\">机群均值 ")}${fmt(fv.reduce((a, b) => a + b, 0) / fv.length)}</span>`;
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
  // 温度传感器明细（按温度降序，服务端已截到 12 个）；旧 Agent 不报该字段。
  // 最高温曲线仍来自历史点上的 tempC，两者互不影响。
  const temps = Array.isArray(last.temps)
    ? last.temps.filter((x) => x && typeof x.c === 'number' && isFinite(x.c))
    : [];
  // 容器摘要（Docker，cgroup v2 只读采集）：只在最新快照上，按内存倒序。
  // 空列表时要区分三种情况，与温度口径一致：能采但没容器 / 本机不支持 / 旧 Agent。
  const containers = last.containers || [];
  const hasContainersCap = capsKnown && caps.split(',').indexOf('containers') >= 0;
  // 磁盘健康（SMART / NVMe，只读 ioctl 采集，最多 8 块）；空列表按能力头区分原因。
  const disks = Array.isArray(last.disks) ? last.disks : [];
  const topProcs = Array.isArray(last.topProcs) ? last.topProcs : [];
  const conntrackMax = last.conntrackMax || 0;
  const conntrackUsed = last.conntrackUsed || 0;
  const raids = Array.isArray(last.raids) ? last.raids : [];
  // v1.81.0 传感器补齐：hwmon 风扇（按 RPM 降序，最多 12 个）与 ZFS 池（最多 16 个）。
  // 只展示最新快照；空列表时按能力头区分「没有硬件 / 未启用 / 旧 Agent」。
  const fans = (Array.isArray(last.fans) ? last.fans : [])
    .filter((f) => f && typeof f.rpm === 'number' && isFinite(f.rpm) && f.rpm > 0)
    .slice(0, 12);
  const zfsPools = (Array.isArray(last.zfsPools) ? last.zfsPools : [])
    .filter((z) => z && typeof z.name === 'string' && z.name)
    .slice(0, 16);
  const hasFansCap = capsKnown && caps.split(',').indexOf('fans') >= 0;
  const hasZFSCap = capsKnown && caps.split(',').indexOf('zfs') >= 0;
  const fanEmptyNote = hasFansCap
    ? tr("Agent 报告本机有可读的风扇传感器，但本次快照没有有效转速（可能瞬时停转或读取失败）")
    : capsKnown
      ? tr("本机未检测到可读的 hwmon 风扇传感器（大多数 VPS 没有风扇，属正常）")
      : tr("Agent 未上报风扇转速（需新版 Agent）");
  const zfsEmptyNote = hasZFSCap
    ? tr("Agent 报告本机有 ZFS 存储池，但本次快照未读到池状态")
    : capsKnown
      ? tr("本机未检测到 ZFS 存储池（未使用 ZFS 或状态文件不可读）")
      : tr("Agent 未上报 ZFS 存储池（需新版 Agent）");
  // ZFS 状态徽标：ONLINE 正常 / DEGRADED 警告 / 其余状态一律严重（后端只上报已知状态）。
  const zfsBadge = (state) => {
    const s = String(state || '').toUpperCase();
    if (s === 'ONLINE') return { tone: 'ok', label: s };
    if (s === 'DEGRADED') return { tone: 'warn', label: s };
    return { tone: 'crit', label: s || tr("未知") };
  };
  const zfsStateTitle = (state) => {
    const s = String(state || '').toUpperCase();
    if (s === 'ONLINE') return tr("池状态正常（ONLINE）");
    if (s === 'DEGRADED') return tr("降级（DEGRADED）：池仍可用但冗余受损，请尽快检查设备");
    return tr("异常状态：池不可用或存在数据风险，请立即检查");
  };
  const zfsCapTitle = tr("容量取该池容量最大的已挂载数据集（不是池内所有数据集之和）；未挂载或 statfs 失败时显示 —");
  const fansHtml = fans.length ? fans.map((f) => `
            <div data-s="display:flex;justify-content:space-between;gap:8px;align-items:baseline;padding:5px 0;border-bottom:1px solid var(--line)">
              <span class="mono" data-s="font-size:12px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap" title="${esc(f.name || '')}">${esc(f.name || '—')}</span>
              <span class="mono" data-s="font-size:12px;flex:none">${Math.round(f.rpm)} RPM</span>
            </div>`).join('') : `<div class="field-hint">${esc(fanEmptyNote)}</div>`;
  const zfsHtml = zfsPools.length ? zfsPools.map((z) => {
    const badge = zfsBadge(z.state);
    const total = Math.max(0, Number(z.totalBytes) || 0);
    const used = Math.min(total, Math.max(0, Number(z.usedBytes) || 0));
    const hasCap = total > 0;
    const usedPct = hasCap ? pct(used, total) : 0;
    const barColor = usedPct >= 90 ? 'var(--crit)' : usedPct >= 80 ? 'var(--warn)' : 'var(--ok)';
    return `
            <div data-s="padding:7px 0;border-bottom:1px solid var(--line)">
              <div data-s="display:flex;justify-content:space-between;gap:8px;align-items:baseline">
                <span class="mono" data-s="font-size:12px;font-weight:600;overflow:hidden;text-overflow:ellipsis;white-space:nowrap" title="${esc(z.name)}">${esc(z.name)}</span>
                <span class="badge ${badge.tone}" data-s="flex:none" title="${esc(zfsStateTitle(z.state))}">${esc(badge.label)}</span>
              </div>
              <div data-s="display:flex;justify-content:space-between;gap:8px;align-items:center;margin-top:2px">
                <span class="mono" data-s="font-size:11px;color:var(--fg-3);overflow:hidden;text-overflow:ellipsis;white-space:nowrap" title="${esc(zfsCapTitle)}">${tr("已用")} ${hasCap ? `${bytes(used)} / ${bytes(total)}` : '—'}</span>
                <span class="mono" data-s="font-size:11px;flex:none;color:${hasCap ? barColor : 'var(--fg-3)'}">${hasCap ? usedPct.toFixed(1) + '%' : '—'}</span>
              </div>${hasCap ? `
              <div class="meter" data-s="margin-top:5px"><i data-s="width:${Math.min(100, usedPct).toFixed(1)}%;background:${barColor}"></i></div>` : ''}
            </div>`;
  }).join('') : `<div class="field-hint">${esc(zfsEmptyNote)}</div>`;
  const inodeTotal = last.inodeTotal || 0;
  const inodeUsed = last.inodeUsed || 0;
  // v1.76.0：PSI 压力、磁盘繁忙度/等待与单核峰值（新版 Agent 上报；缺席时不渲染）。
  const pctText = (v) => (typeof v === 'number' && isFinite(v) ? v.toFixed(1) : '0.0');
  const psi = last.psi && typeof last.psi === 'object' ? last.psi : null;
  const psiBlock = psi ? `
            <div class="info-row"><span class="info-k">${tr("压力（PSI）")}</span><span class="info-v mono" title="${esc(tr("Linux PSI：近 10 秒内至少一个任务因等待 CPU、内存或磁盘 I/O 而停顿的时间占比（some）"))}">CPU ${pctText(psi.cpu && psi.cpu.some10)}% · ${tr("内存")} ${pctText(psi.mem && psi.mem.some10)}% · I/O ${pctText(psi.io && psi.io.some10)}%</span></div>
            <div class="info-row"><span class="info-k">${tr("内存 / I/O full")}</span><span class="info-v mono" title="${esc(tr("所有任务同时因等待该资源而停顿的时间占比（full）；数值升高说明整机已明显卡顿"))}">${pctText(psi.mem && psi.mem.full10)}% · ${pctText(psi.io && psi.io.full10)}%</span></div>` : '';
  const diskio = last.diskio && typeof last.diskio === 'object' ? last.diskio : null;
  const diskioBlock = diskio ? `
            <div class="info-row"><span class="info-k">${tr("磁盘繁忙度")}</span><span class="info-v mono" title="${esc(tr("所有整盘中最高的繁忙度（io_ticks 增量占墙钟比例，同 iostat %util）与平均单次 IO 等待"))}">${pctText(diskio.utilPct)}% · ${tr("等待")} ${(Number(diskio.awaitMs) || 0).toFixed(2)}ms</span></div>${(Array.isArray(diskio.devices) ? diskio.devices : []).map((dv) => `
            <div class="info-row"><span class="info-k mono">${esc(dv.name || '—')}</span><span class="info-v mono" data-s="font-size:11.5px">${pctText(dv.utilPct)}% · ${(Number(dv.awaitMs) || 0).toFixed(2)}ms · ${tr("读")} ${rate(dv.readBps || 0)}/s · ${tr("写")} ${rate(dv.writeBps || 0)}/s</span></div>`).join('')}` : '';
  const cpuMaxCore = typeof last.cpuMaxCore === 'number' && isFinite(last.cpuMaxCore) ? last.cpuMaxCore : null;
  const cpuCoreBlock = cpuMaxCore != null ? `
            <div class="info-row"><span class="info-k">${tr("最高单核 CPU")}</span><span class="info-v mono" title="${esc(tr("所有核心中使用率最高的那一个；多核机器总 CPU 不高时单核跑满同样会卡"))}">${cpuMaxCore.toFixed(1)}%</span></div>` : '';
  const hasSmartCap = capsKnown && caps.split(',').indexOf('smart') >= 0;
  const diskEmptyNote = hasSmartCap
    ? tr("本机磁盘未返回 SMART 数据（可能不支持或驱动拒绝）")
    : capsKnown
      ? tr("本机未启用磁盘健康采集（虚拟盘、无权限或非 Linux）")
      : tr("Agent 未上报磁盘健康（需新版 Agent）");
  const diskHealthLabel = (h) => (h === 'ok' ? tr("正常") : h === 'warning' ? tr("警告") : h === 'critical' ? tr("严重") : tr("未知"));
  const containerEmptyNote = hasContainersCap
    ? tr("本机没有运行中的 Docker 容器（或容器未使用 cgroup v2）")
    : capsKnown
      ? tr("本机未启用容器采集（仅 Linux cgroup v2 + Docker）")
      : tr("Agent 未上报容器明细（需新版 Agent）");
  // 容器生命周期（v1.81.0）：运行总数 = 截断前实际容器数（旧 Agent 缺字段时回退为列表长度）；
  // 生命周期事件由服务端按节点差分产生（最近 15 分钟窗口、新→旧、最多 30 条），旧服务端缺字段时为空。
  const containerTotal = Math.max(Number(last.containerTotal) || 0, containers.length);
  const containerCountText = containerTotal > containers.length
    ? tr("运行中 {n} 个，仅显示前 {m} 个").replace('{n}', String(containerTotal)).replace('{m}', String(containers.length))
    : String(containers.length);
  const containerEvents = Array.isArray(detail.containerEvents) ? detail.containerEvents : [];
  const containerEventWindow = Number(detail.containerEventWindow) || 900;
  const containerEventCount = Math.max(Number(detail.containerEventCount) || 0, containerEvents.length);
  const containerEventWindowMin = Math.max(1, Math.round(containerEventWindow / 60));
  const containerEventSummary = containerEventCount
    ? `（${tr("最近 {m} 分钟 {n} 次事件").replace('{m}', String(containerEventWindowMin)).replace('{n}', String(containerEventCount))}）`
    : `（${tr("最近 {m} 分钟").replace('{m}', String(containerEventWindowMin))}）`;
  const containerEventTypes = {
    container_missing: { label: tr("容器消失"), badge: 'crit' },
    container_restart: { label: tr("容器重启"), badge: 'warn' },
    container_oom: { label: tr("容器 OOM"), badge: 'crit' },
    host_reboot: { label: tr("主机重启"), badge: 'warn' },
  };
  const containerEventLabel = (t) => containerEventTypes[t] || { label: t || tr("未知事件"), badge: 'mute' };
  // 服务端能力标记：最近一次上报带 ContainerTotal/StartedAt/RestartCount 时为 true；
  // 旧 Agent 为 false，空态要提示升级而不是误报「最近没有事件」。
  const containerLifecycleCapable = detail.containerLifecycleCapable === true;
  const containerEventEmptyNote = containerLifecycleCapable
    ? tr("最近 {m} 分钟内没有容器生命周期事件").replace('{m}', String(containerEventWindowMin))
    : capsKnown && !hasContainersCap
      ? tr("本机未启用容器采集，无法产生容器生命周期事件")
      : tr("Agent 未上报容器生命周期事件（需新版 Agent）");
  const containerEventsHtml = containerEvents.length ? containerEvents.map((ev) => {
    const meta = containerEventLabel(ev.type);
    const who = ev.name || ev.containerId || '';
    return `
            <div data-s="padding:7px 0;border-bottom:1px solid var(--line)">
              <div data-s="display:flex;justify-content:space-between;gap:8px;align-items:baseline;flex-wrap:wrap">
                <span data-s="display:flex;gap:6px;align-items:center;min-width:0">
                  <span class="badge ${meta.badge}" data-s="flex:none">${esc(meta.label)}</span>
                  ${who ? `<span class="mono" data-s="font-size:12px;font-weight:600;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;max-width:220px" title="ID ${esc(ev.containerId || '—')}">${esc(who)}</span>` : ''}
                </span>
                <span class="mono" data-s="font-size:11px;color:var(--fg-3);flex:none">${clock(ev.ts)}</span>
              </div>
              <div data-s="font-size:11.5px;color:var(--fg-3);margin-top:2px;word-break:break-word">${esc(ev.summary || '')}</div>
            </div>`;
  }).join('') : `<div class="field-hint">${esc(containerEventEmptyNote)}</div>`;
  const navList = state.data.nodes || [];
  const navIdx = navList.findIndex((x) => x.id === id);
  const prevNode = navIdx > 0 ? navList[navIdx - 1] : null;
  const nextNode = navIdx >= 0 && navIdx < navList.length - 1 ? navList[navIdx + 1] : null;

  const memUsed = last.memUsed || 0, memTotal = last.memTotal || 1;
  const diskUsed = last.diskUsed || 0, diskTotal = last.diskTotal || 1;

  $('#view').innerHTML = `${tr("\n    <div class=\"detail-head\">\n      <button class=\"back-btn\" id=\"backToNodes\">\n        <svg viewBox=\"0 0 24 24\" width=\"13\" height=\"13\" fill=\"none\" stroke=\"currentColor\" stroke-width=\"2.2\" stroke-linecap=\"round\" stroke-linejoin=\"round\"><path d=\"M15 18l-6-6 6-6\"/></svg>\n        返回\n      </button>\n      <div data-s=\"flex:1\">\n        <div data-s=\"display:flex;align-items:center;gap:9px;flex-wrap:wrap\">\n          <span class=\"dot ")}${st.tone}"></span>
          <h2 data-s="font-size:17px;font-weight:700;margin:0;letter-spacing:0">${esc(n.name)}</h2>
          <span class="nc-tag">${esc(n.provider || '—')}</span>
          <span class="nc-tag">${esc(n.group || '—')}</span>
          <span class="badge ${st.tone === 'off' ? 'mute' : st.tone}">${st.text}</span>
        </div>
        <p data-s="font-size:12px;color:var(--fg-3);margin:3px 0 0">
          ${esc(host.hostname || '—')} · ${esc(host.os || '—')} · ${esc(host.kernel || '')} · ${host.cores || '?'}${tr(" 核\n        </p>\n      </div>\n      <div class=\"detail-actions\">\n        ")}${navList.length > 1 ? `<div class="detail-nav">
          <button class="btn sm" id="prevNode" type="button" ${prevNode ? '' : 'disabled'} title="${prevNode ? esc(prevNode.name) : ''}${tr("\" aria-label=\"上一台节点\">←</button>\n          <span class=\"field-hint\" data-s=\"white-space:nowrap\">")}${navIdx + 1} / ${navList.length}</span>
          <button class="btn sm" id="nextNode" type="button" ${nextNode ? '' : 'disabled'} title="${nextNode ? esc(nextNode.name) : ''}${tr("\" aria-label=\"下一台节点\">→</button>\n        </div>")}` : ''}
        <div class="range-tabs">
          ${[['1h', tr("1 小时")], ['6h', tr("6 小时")], ['24h', tr("24 小时")], ['7d', tr("7 天")], ['30d', tr("30 天")], ['365d', tr("365 天")]]
            .map(([r, label]) => `<button class="${state.range === r ? 'on' : ''}" data-range="${r}">${label}</button>`).join('')}
        </div>
        ${resolution !== 'raw' ? `${tr("<span class=\"section-meta\" title=\"长范围不返回全部原始点\">")}${({ '1m': tr("已按 1 分钟桶聚合，每点为桶内均值（网络为增量）"), '5m': tr("已按 5 分钟桶聚合，每点为桶内均值（网络为增量）"), '1h': tr("已按 1 小时桶聚合，每点为桶内均值（网络为增量）") })[resolution] || ''}</span>` : ''}${tr("\n        <button class=\"btn sm\" id=\"nodeCopyBtn\" type=\"button\">复制摘要</button>\n        ")}${canManage ? tr("<button class=\"btn sm\" id=\"nodeEditBtn\" type=\"button\">编辑节点</button>\n        <button class=\"btn sm\" id=\"nodeAgentBtn\" type=\"button\">接入/令牌</button>") : ''}${tr("\n      </div>\n    </div>\n\n    <div class=\"detail-grid\">\n      <div>\n        <div class=\"chart-card\">\n          <div class=\"chart-head\"><span class=\"chart-title\">CPU 使用率</span>\n            ")}${cpuBand ? tr("<span class=\"chart-legend\" title=\"阴影区间是该时段每个桶内 p50–p95 的范围：线是均值，阴影上沿是较差的 5% 样本，两者间距就是被均值抹掉的容量风险\">阴影 = 桶内 p50–p95</span>") : ''}
            <span class="chart-val mono" data-s="color:${hasData && (last.cpuPct || 0) > 85 ? 'var(--crit)' : 'var(--fg)'}">${hasData ? (last.cpuPct || 0).toFixed(1) + '%' : '—'}</span></div>
          ${areaChart(cpuVals, 'var(--accent)', { times, label: 'CPU', fmt: (v) => v.toFixed(1) + '%', band: cpuBand, ref: fleetCPU })}
          ${winStat(cpuVals, (v) => v.toFixed(1) + '%', p95FromBuckets(pts) || p95Of(cpuVals), fleetCPU)}${tr("\n        </div>\n        <div class=\"chart-card\">\n          <div class=\"chart-head\"><span class=\"chart-title\">内存使用率</span>\n            <span class=\"chart-val mono\">")}${hasData ? `${pct(memUsed, memTotal).toFixed(1)}%<span data-s="font-size:11px;color:var(--fg-3);font-weight:400"> · ${bytes(memUsed)} / ${bytes(memTotal)}</span>` : '—'}</span></div>
          ${areaChart(memVals, 'var(--accent-2)', { times, label: tr("内存"), fmt: (v) => v.toFixed(1) + '%', ref: fleetMem })}
          ${winStat(memVals, (v) => v.toFixed(1) + '%', null, fleetMem)}${tr("\n        </div>\n        <div class=\"chart-card\">\n          <div class=\"chart-head\"><span class=\"chart-title\">磁盘使用率</span>\n            <span class=\"chart-val mono\">")}${hasData ? `${pct(diskUsed, diskTotal).toFixed(1)}%<span data-s="font-size:11px;color:var(--fg-3);font-weight:400"> · ${bytes(diskUsed)} / ${bytes(diskTotal)}</span>` : '—'}</span></div>
          ${areaChart(diskVals, 'var(--warn)', { times, label: tr("磁盘"), fmt: (v) => v.toFixed(1) + '%', ref: fleetDisk })}
          ${winStat(diskVals, (v) => v.toFixed(1) + '%', null, fleetDisk)}
        </div>
        ${hasTemp ? `${tr("<div class=\"chart-card\">\n          <div class=\"chart-head\"><span class=\"chart-title\">温度（hwmon 最高）</span>\n            <span class=\"chart-val mono\" data-s=\"color:")}${lastTemp > 85 ? 'var(--crit)' : 'var(--fg)'}">${lastTemp.toFixed(1)}℃</span></div>
          ${areaChart(tempVals, 'var(--warn)', { times, label: tr("温度"), fmt: (v) => v.toFixed(0) + '℃' })}
          ${winStat(tempVals, (v) => v.toFixed(1) + '℃')}
          ${temps.length ? `<div class="chart-foot mono" data-s="display:flex;flex-wrap:wrap;gap:4px 12px;justify-content:flex-start">${temps.map((x) => `<span data-s="white-space:nowrap">${esc(x.name || '—')} <span data-s="color:${x.c >= 85 ? 'var(--crit)' : 'var(--fg)'}">${x.c.toFixed(1)}℃</span></span>`).join('')}</div>` : ''}
        </div>` : (tempNote ? `${tr("<div class=\"chart-note\" title=\"能力由 Agent 上报（X-Agent-Caps 请求头），服务端不做推断\">")}${esc(tempNote)}</div>` : '')}${tr("\n        <div class=\"chart-card\">\n          <div class=\"chart-head\"><span class=\"chart-title\">网络吞吐速率</span>\n            <span class=\"chart-val\" data-s=\"font-size:13px\">")}${hasData ? `<span class="mono">↓${bytes(last.netRx)} ↑${bytes(last.netTx)}${tr("</span> <span data-s=\"color:var(--fg-3);font-weight:400;letter-spacing:0\">累计</span>")}` : '—'}</span></div>
          ${areaChart(netVals, 'var(--ok)', { height: 110, times: netTimes, label: tr("速率"), fmt: (v) => rate(v) + '/s' })}
          ${winStat(netVals, (v) => rate(v) + '/s')}${tr("\n        </div>\n        <div class=\"chart-card\">\n          <div class=\"chart-head\"><span class=\"chart-title\">磁盘 I/O 速率</span>\n            <span class=\"chart-val\" data-s=\"font-size:13px\">")}${hasData && (last.diskReadBytes || last.diskWriteBytes) ? `${tr("<span class=\"mono\">读 ")}${bytes(last.diskReadBytes || 0)}${tr(" · 写 ")}${bytes(last.diskWriteBytes || 0)}${tr("</span> <span data-s=\"color:var(--fg-3);font-weight:400;letter-spacing:0\">累计</span>")}` : '—'}</span></div>
          ${bucketSec === 0
            ? areaChart(diskIoVals, 'var(--accent)', { height: 110, times: netTimes, label: tr("磁盘 I/O"), fmt: (v) => rate(v) + '/s' }) + winStat(diskIoVals, (v) => rate(v) + '/s')
            : tr("<div class=\"empty\" data-s=\"padding:34px 0\">磁盘 I/O 只保留 1 小时原始数据，长范围未聚合；切换到「1 小时」查看</div>")}${tr("\n        </div>\n        <div class=\"chart-card\">\n          <div class=\"chart-head\"><span class=\"chart-title\">1 分钟负载</span>\n            <span class=\"chart-val mono\">")}${hasData ? (last.load1 || 0).toFixed(2) : '—'}</span></div>
          ${areaChart(loadVals, 'var(--fg-2)', { height: 100, times, label: tr("负载"), fmt: (v) => v.toFixed(2) })}
          ${winStat(loadVals, (v) => v.toFixed(2))}${tr("\n        </div>\n      </div>\n\n      <div class=\"panel-stack\">\n        <div class=\"panel panel-pad\">\n          <div class=\"panel-head\"><span class=\"panel-title\">系统信息</span></div>\n          <div class=\"info-list\">\n            <div class=\"info-row\"><span class=\"info-k\">主机名</span><span class=\"info-v mono\">")}${esc(host.hostname || '—')}${tr("</span></div>\n            <div class=\"info-row\"><span class=\"info-k\">操作系统</span><span class=\"info-v\">")}${esc(host.os || '—')}${tr("</span></div>\n            <div class=\"info-row\"><span class=\"info-k\">内核</span><span class=\"info-v mono\">")}${esc(host.kernel || '—')}${tr("</span></div>\n            <div class=\"info-row\"><span class=\"info-k\">架构</span><span class=\"info-v mono\">")}${esc(host.arch || '—')}</span></div>
            <div class="info-row"><span class="info-k">CPU</span><span class="info-v" title="${esc(host.cpuModel || '')}">${esc((host.cpuModel || '—').slice(0, 22))}${tr("</span></div>\n            <div class=\"info-row\"><span class=\"info-k\">虚拟化</span><span class=\"info-v mono\">")}${esc(host.virt || '—')}${tr("</span></div>\n            <div class=\"info-row\"><span class=\"info-k\">负载 1/5/15</span><span class=\"info-v mono\">")}${hasData ? `${(last.load1 || 0).toFixed(2)} / ${(last.load5 || 0).toFixed(2)} / ${(last.load15 || 0).toFixed(2)}` : '—'}${tr("</span></div>\n            <div class=\"info-row\"><span class=\"info-k\">运行时长</span><span class=\"info-v\">")}${hasData ? dur(last.uptime) : '—'}${tr("</span></div>\n            <div class=\"info-row\"><span class=\"info-k\">TCP 连接</span><span class=\"info-v mono\">")}${hasData ? last.tcpConn || 0 : '—'}</span></div>
            ${conntrackMax > 0 ? `<div class="info-row"><span class="info-k">${tr("连接跟踪")}</span><span class="info-v mono" title="${tr("nf_conntrack 表用量；高占用可能导致新连接被丢弃")}">${conntrackUsed} / ${conntrackMax}（${pct(conntrackUsed, conntrackMax).toFixed(0)}%）</span></div>` : ''}
            ${inodeTotal > 0 ? `<div class="info-row"><span class="info-k">inode</span><span class="info-v mono" title="${tr("根分区 inode 使用率；inode 耗尽时同样无法写入")}">${inodeUsed} / ${inodeTotal}（${pct(inodeUsed, inodeTotal).toFixed(0)}%）</span></div>` : ''}
            ${hasData && (last.stealPct > 0 || last.iowaitPct > 0) ? `${tr("<div class=\"info-row\"><span class=\"info-k\">CPU steal / iowait</span><span class=\"info-v mono\" title=\"steal 高通常意味着宿主机超售把 CPU 时间片偷走了\">")}${(last.stealPct || 0).toFixed(1)}% / ${(last.iowaitPct || 0).toFixed(1)}%</span></div>` : ''}${tr("\n            <div class=\"info-row\"><span class=\"info-k\">进程数</span><span class=\"info-v mono\">")}${hasData ? last.procs || 0 : '—'}${tr("</span></div>\n            <div class=\"info-row\"><span class=\"info-k\">Agent 版本</span><span class=\"info-v mono\">")}${esc(n.agentVersion || '—')}${detail.agentOutdated ? tr(" <span class=\"badge warn\">可升级</span>") : ''}${tr("</span></div>\n            <div class=\"info-row\"><span class=\"info-k\">上报来源</span><span class=\"info-v mono\">")}${esc(n.lastIP || '—')}${tr("</span></div>\n            <div class=\"info-row\"><span class=\"info-k\">上报签名</span><span class=\"info-v\">")}${n.signed
              ? `${tr("已签名")}${n.clockSkew ? ` <span class="badge ${Math.abs(n.clockSkew) > 30 ? 'warn' : 'mute'}${tr("\">时钟偏差 ")}${n.clockSkew > 0 ? '+' : ''}${n.clockSkew}s</span>` : ''}`
              : tr("<span class=\"badge mute\">未签名</span>")}${tr("</span></div>\n            <div class=\"info-row\"><span class=\"info-k\">最后上报</span><span class=\"info-v\">")}${ago(detail.lastSeen)}${tr("</span></div>\n            <div class=\"info-row\"><span class=\"info-k\">登录采集</span><span class=\"info-v\">")}${loginStateHtml(n)}${tr("</span></div>\n            <div class=\"info-row\"><span class=\"info-k\">最近登录</span><span class=\"info-v\">")}${n.lastLogin
              ? `${esc(n.lastLogin.user)} @ <span class="mono">${esc(n.lastLogin.host || tr("本地控制台"))}</span>
                 <span class="badge mute">${esc(n.lastLogin.line || tr("未知终端"))}</span> ${ago(n.lastLogin.ts)}`
              : '—'}${tr("</span></div>\n          </div>\n        </div>\n\n        <div class=\"panel panel-pad\">\n          <div class=\"panel-head\">\n            <span class=\"panel-title\">资产</span>\n            ")}${canManage ? tr("<button class=\"btn tiny\" id=\"assetEditBtn\" type=\"button\">编辑</button>") : ''}${tr("\n          </div>\n          <div class=\"info-list\">\n            <div class=\"info-row\"><span class=\"info-k\">服务商</span><span class=\"info-v\">")}${esc(n.provider || '—')}${tr("</span></div>\n            <div class=\"info-row\"><span class=\"info-k\">位置</span><span class=\"info-v\">")}${esc(n.region || '—')}${tr("</span></div>\n            <div class=\"info-row\"><span class=\"info-k\">分组</span><span class=\"info-v\">")}${esc(n.group || '—')}${tr("</span></div>\n            <div class=\"info-row\"><span class=\"info-k\">到期日</span><span class=\"info-v mono\">")}${esc(n.expireAt || '—')}${tr("</span></div>\n            <div class=\"info-row\"><span class=\"info-k\">年付价</span><span class=\"info-v mono\">")}${n.price ? (n.currency === 'CNY' ? '¥' : '$') + n.price : '—'}${tr("</span></div>\n          </div>\n        </div>\n\n        <div class=\"panel panel-pad\">\n          <div class=\"panel-head\">\n            <span class=\"panel-title\">流量配额</span>\n            ")}${canManage ? `${tr("<div class=\"row-actions\">\n              <button class=\"btn tiny\" id=\"quotaAdjustBtn\" type=\"button\" title=\"把本周期已用量直接改成服务商面板上的数字\">校正本期</button>\n              <button class=\"btn tiny\" id=\"quotaEditBtn\" type=\"button\">设置</button>\n            </div>")}` : ''}
          </div>
          ${quotaBytes > 0 ? `
            <div data-s="display:flex;justify-content:space-between;font-size:12px;margin-bottom:6px">
              <span class="mono">${bytes(trafficUsed)}${tr("</span>\n              <span class=\"field-hint\">配额 ")}${traffic.quotaGb}${tr(" GB · 每月 ")}${traffic.resetDay || 1}${tr(" 日重置</span>\n            </div>\n            <div class=\"meter\"><i data-s=\"width:")}${Math.min(100, quotaPctVal).toFixed(1)}%;background:${quotaPctVal >= 100 ? 'var(--crit)' : quotaPctVal >= 90 ? 'var(--warn)' : 'var(--ok)'}${tr("\"></i></div>\n            <div class=\"field-hint\" data-s=\"margin-top:6px\">已用 ")}${quotaPctVal.toFixed(1)}${tr("% · 口径 ")}${esc(trafficMode)}${traffic.cycleStart ? tr(" · 周期起点 ") + clock(traffic.cycleStart) : ''}</div>
            ${traffic.incomplete ? tr("<div class=\"field-hint\" data-s=\"color:var(--warn);margin-top:4px\">⚠ 本周期经历过网卡集合变更（如 WARP/多 WAN 切换），计数可能不准——用「校正本期」按服务商面板数字修正。</div>") : ''}
          ` : `
            <div class="field-hint">${canManage ? tr("未设置月度配额。可在 <a href=\"#/settings\">设置 → 节点管理 → 编辑</a> 中填写，超过阈值时由「流量配额使用率」规则告警。") : tr("未设置月度配额。")}</div>
          `}${tr("\n        </div>\n\n        <div class=\"panel panel-pad\">\n          <div class=\"panel-head\"><span class=\"panel-title\">采集明细</span></div>\n          <div class=\"info-list\">\n            <div class=\"info-row\"><span class=\"info-k\">磁盘 I/O（累计）</span><span class=\"info-v\" data-s=\"font-size:11.5px\">读 <span class=\"mono\">")}${bytes(last.diskReadBytes || 0)}${tr("</span><br>写 <span class=\"mono\">")}${bytes(last.diskWriteBytes || 0)}${tr("</span></span></div>")}${psiBlock}${diskioBlock}${cpuCoreBlock}${tr("\n          </div>\n          <div class=\"sub-title\" data-s=\"margin:12px 0 6px\">挂载点</div>\n          ")}${mounts.length ? mounts.map((m) => `
            <div class="mount-row">
              <span class="mount-path mono" title="${esc(m.path)}">${esc(m.path)}</span>
              <div class="meter" data-s="flex:1"><i data-s="width:${Math.min(100, pct(m.used, m.total)).toFixed(1)}%;background:${pct(m.used, m.total) >= 90 ? 'var(--crit)' : pct(m.used, m.total) >= 80 ? 'var(--warn)' : 'var(--ok)'}"></i></div>
              <span class="mount-val mono">${pct(m.used, m.total).toFixed(0)}%</span>
            </div>`).join('') : tr("<div class=\"field-hint\">Agent 尚未上报挂载点（需 v1.10+）</div>")}${tr("\n          <div class=\"sub-title\" data-s=\"margin:12px 0 6px\">网卡</div>\n          ")}${nics.length ? nics.map((x) => `
            <div class="info-row"><span class="info-k mono">${esc(x.name)}</span><span class="info-v mono" data-s="font-size:11.5px">↓ ${bytes(x.rx)} / ↑ ${bytes(x.tx)}</span></div>`).join('') : tr("<div class=\"field-hint\">Agent 尚未上报网卡明细</div>")}${tr("\n          <div class=\"sub-title\" data-s=\"margin:12px 0 6px\">容器")}${containerTotal ? '（' + containerCountText + '）' : ''}</div>
          ${containers.length ? containers.map((ct) => `
            <div data-s="padding:7px 0;border-bottom:1px solid var(--line)">
              <div data-s="display:flex;justify-content:space-between;gap:8px;align-items:baseline">
                <span class="mono" data-s="font-size:12px;font-weight:600;overflow:hidden;text-overflow:ellipsis;white-space:nowrap" title="${esc(ct.image || '')}${ct.image ? ' · ' : ''}ID ${esc(ct.id || '—')}">${esc(ct.name || ct.id || '—')}</span>
                <span class="mono" data-s="font-size:12px;flex:none">${(ct.cpuPct || 0).toFixed(1)}%</span>
              </div>
              <div data-s="display:flex;justify-content:space-between;gap:8px;align-items:center;margin-top:2px">
                <span class="mono" data-s="font-size:11px;color:var(--fg-3);overflow:hidden;text-overflow:ellipsis;white-space:nowrap">${bytes(ct.memUsed || 0)}${ct.memLimit ? ' / ' + bytes(ct.memLimit) : ''}</span>
                ${ct.oomKills ? `${tr("<span class=\"badge crit\" data-s=\"flex:none\" title=\"累计 OOM kill 次数\">OOM ×")}${ct.oomKills}</span>` : ''}
              </div>
              ${(ct.startedAt || ct.restartCount || ct.oomKills) ? `<div data-s="font-size:11px;color:var(--fg-3);margin-top:2px;overflow-wrap:anywhere">${[
                ct.startedAt ? tr("最近启动 {t}").replace('{t}', clock(ct.startedAt)) : '',
                ct.restartCount ? tr("重启 {n} 次").replace('{n}', String(ct.restartCount)) : '',
                ct.oomKills ? tr("OOM 累计 {n} 次").replace('{n}', String(ct.oomKills)) : '',
              ].filter(Boolean).join(' · ')}</div>` : ''}
            </div>`).join('') : `<div class="field-hint">${esc(containerEmptyNote)}</div>`}${tr("\n          <div class=\"sub-title\" data-s=\"margin:12px 0 6px\">生命周期事件")}${containerEventSummary}</div>
          ${containerEventsHtml}${tr("\n          <div class=\"sub-title\" data-s=\"margin:12px 0 6px\">磁盘健康")}${disks.length ? '（' + disks.length + '）' : ''}</div>
          ${disks.length ? disks.map((dk) => `
            <div data-s="padding:7px 0;border-bottom:1px solid var(--line)">
              <div data-s="display:flex;justify-content:space-between;gap:8px;align-items:baseline">
                <span class="mono" data-s="font-size:12px;font-weight:600;overflow:hidden;text-overflow:ellipsis;white-space:nowrap" title="${esc(dk.model || '')}">${esc(dk.name || '—')}${dk.model ? ' · ' + esc(dk.model) : ''}</span>
                <span class="badge ${dk.health === 'critical' ? 'crit' : dk.health === 'warning' ? 'warn' : dk.health === 'ok' ? 'ok' : ''}" data-s="flex:none">${esc(diskHealthLabel(dk.health))}</span>
              </div>
              <div data-s="display:flex;justify-content:space-between;gap:8px;align-items:center;margin-top:2px">
                <span class="mono" data-s="font-size:11px;color:var(--fg-3);overflow:hidden;text-overflow:ellipsis;white-space:nowrap">${dk.tempC ? dk.tempC.toFixed(0) + '℃' : '—'}${dk.powerOnHours ? ' · ' + Math.round(dk.powerOnHours).toLocaleString() + ' h' : ''}${dk.wearPct ? tr(" · 寿命消耗 ") + dk.wearPct + '%' : ''}${dk.reallocated ? tr(" · 重映射 ") + dk.reallocated : ''}${dk.pendingSectors ? tr(" · 待映射 ") + dk.pendingSectors : ''}${dk.mediaErrors ? tr(" · 媒体错误 ") + dk.mediaErrors : ''}</span>
              </div>
            </div>`).join('') : `<div class="field-hint">${esc(diskEmptyNote)}</div>`}${tr("\n          <div class=\"sub-title\" data-s=\"margin:12px 0 6px\">TOP 进程（按 CPU）</div>")}
          ${topProcs.length ? topProcs.map((p) => `
            <div data-s="display:flex;justify-content:space-between;gap:8px;align-items:baseline;padding:4px 0">
              <span class="mono" data-s="font-size:12px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap" title="${esc(p.name || '')} · PID ${p.pid}">${esc(p.name || '—')} <span data-s="color:var(--fg-3)">PID ${p.pid}</span></span>
              <span class="mono" data-s="font-size:12px;flex:none">${(p.cpuPct || 0).toFixed(1)}% <span data-s="color:var(--fg-3)">${bytes(p.memBytes || 0)}</span></span>
            </div>`).join('') : tr("<div class=\"field-hint\">Agent 尚未上报进程明细（需新版 Agent；启动后首轮采集建立基线，下一轮显示）</div>")}
          ${raids.length ? `${tr("\n          <div class=\"sub-title\" data-s=\"margin:12px 0 6px\">RAID 阵列</div>")}
          ${raids.map((r) => `
            <div data-s="padding:7px 0;border-bottom:1px solid var(--line)">
              <div data-s="display:flex;justify-content:space-between;gap:8px;align-items:baseline">
                <span class="mono" data-s="font-size:12px;font-weight:600">${esc(r.name || 'md')}${r.level ? ' · ' + esc(r.level) : ''}</span>
                <span class="badge ${r.degraded || r.state !== 'active' ? 'crit' : 'ok'}" data-s="flex:none">${r.degraded || r.state !== 'active' ? tr("降级 / 异常") : tr("正常")}</span>
              </div>
              <div data-s="display:flex;justify-content:space-between;gap:8px;margin-top:2px">
                <span class="mono" data-s="font-size:11px;color:var(--fg-3)">${tr("在线 / 应有设备：")}${r.active || 0} / ${r.total || 0}${r.state && r.state !== 'active' ? ' · ' + esc(r.state) : ''}</span>
              </div>
            </div>`).join('')}` : ''}
          <div class="sub-title" data-s="margin:12px 0 6px">${tr("风扇")}${fans.length ? '（' + fans.length + '）' : ''}</div>
          ${fansHtml}
          <div class="sub-title" data-s="margin:12px 0 6px">${tr("ZFS 存储池")}${zfsPools.length ? '（' + zfsPools.length + '）' : ''}</div>
          ${zfsHtml}
        </div>
      </div>
    </div>`;

  $('#backToNodes').onclick = () => { location.hash = '#/nodes'; };
  const openDetailEdit = async () => {
    try {
      const an = await adminApi('/api/admin/nodes/' + encodeURIComponent(id));
      showNodeEdit(an, render);
    } catch (e) { toast(tr("读取资产信息失败：") + e.message, 'err'); }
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
    } catch (e) { toast(tr("读取接入信息失败：") + e.message, 'err'); }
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
      `【${n.name}】${st.text}${tr(" · 24h 可用率 ")}${detail.uptime24 != null ? detail.uptime24.toFixed(1) + '%' : '—'}`,
      `${tr("主机：")}${host.hostname || '—'} · ${host.os || '—'} · ${host.arch || '—'} · ${host.cores || '?'}${tr(" 核")}`,
      `CPU ${cpuVal}${tr(" · 内存 ")}${memVal}${tr(" · 磁盘 ")}${diskVal}`,
      `${tr("负载 ")}${loadVal}${tr(" · 运行 ")}${hasData ? dur(last.uptime) : '—'}`,
      `${tr("网络 ↓ ")}${rate(last.netRx)}/s ↑ ${rate(last.netTx)}/s`,
      `Agent ${n.agentVersion || '—'}${tr(" · 最后上报 ")}${ago(detail.lastSeen)}`,
      `${tr("服务商 ")}${n.provider || '—'}${tr(" · 位置 ")}${n.region || '—'}${tr(" · 分组 ")}${n.group || '—'}`,
      `${tr("到期 ")}${n.expireAt || '—'}${tr(" · 年付 ")}${n.price ? (n.currency === 'CNY' ? '¥' : '$') + n.price : '—'}`,
    ];
    const ok = await copyText(lines.join('\n'));
    if (ok) toast(tr("节点摘要已复制"));
    else toast(tr("复制失败，请手动选择文本"), 'err');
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
