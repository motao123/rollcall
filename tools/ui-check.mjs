#!/usr/bin/env node
/**
 * ui-check.mjs — 管理面板 UI 关键不变量（可复跑，失败自动截图）
 *
 * 这些断言对应历史上真实出过的问题，每次发版后跑一遍即可：
 *   - 分页器是否生效（v1.35.3 统一每页 10 条）
 *   - 「自定义列」按钮是否存在（v1.35.6 定名）
 *   - 节点详情「系统信息」的值是否真的可见（v1.35.4 修复：值被挤出屏幕）
 *   - 公开页 Vue 是否挂载、有无横向溢出
 *
 * 用法：RCP_PASSWORD=... node tools/ui-check.mjs [baseURL] [nodeID]
 */
import { openSession } from './ui-session.mjs';

const base = process.argv[2] || 'http://127.0.0.1:19080';
const nodeID = process.argv[3] || '';

const sess = await openSession({ base, admin: true });

try {
  /* ---------- 1. 全部节点：分页 ---------- */
  await sess.goto('#/nodes', 2000);
  await sess.waitStableView({ selector: '#view .col-picker-btn' });
  const nodesPage = await sess.eval(`JSON.stringify((()=>{
    const pager = document.querySelector('.pager-info');
    // ★ 分页靠 display:none 隐藏行，DOM 里仍是全量——必须数「可见行」，
    //   否则断言拿到 13 行会误报（首版就踩过这个口径问题）。
    const all = Array.from(document.querySelectorAll('#view tbody tr'));
    const visible = all.filter(tr => tr.offsetParent !== null && tr.getBoundingClientRect().height > 0);
    return { pager: pager ? pager.textContent.trim().replace(/\\s+/g,' ') : '',
             rows: visible.length, domRows: all.length,
             docW: document.documentElement.scrollWidth, vw: innerWidth };
  })())`);
  await sess.ok('节点页有分页器', /第 \d+ \/ \d+ 页/.test(nodesPage.pager), nodesPage.pager);
  await sess.ok('节点页可见行 ≤10', nodesPage.rows <= 10,
    `可见 ${nodesPage.rows} 行 / DOM ${nodesPage.domRows} 行`);
  await sess.ok('节点页无横向溢出', nodesPage.docW <= nodesPage.vw + 2,
    `docW=${nodesPage.docW} vw=${nodesPage.vw}`);
  const rowCb = await sess.eval(`JSON.stringify((()=>{const b=document.querySelector('.row-sel').getBoundingClientRect(); return {w:Math.round(b.width),h:Math.round(b.height)};})())`);
  await sess.ok('行选择复选框命中盒 ≥24px', rowCb.w >= 24 && rowCb.h >= 24, `${rowCb.w}×${rowCb.h}`);

  /* ---------- 1b. 「可升级」必须有可执行入口（v1.37.2） ---------- */
  const up = await sess.eval(`JSON.stringify((()=>{
    const badges = Array.from(document.querySelectorAll('.badge-click[data-node-upgrade]'));
    const btns = Array.from(document.querySelectorAll('button[data-node-upgrade]'));
    const outdated = Array.from(document.querySelectorAll('#view tbody tr'))
      .filter(tr => tr.offsetParent !== null && tr.textContent.includes('可升级')).length;
    return { badges: badges.length, btns: btns.length, outdated,
             clickable: badges.every(b => getComputedStyle(b).cursor === 'pointer') };
  })())`);
  await sess.ok('可升级徽标可点击', up.clickable && (up.outdated === 0 || up.badges >= up.outdated),
    `${up.outdated} 台可升级 / ${up.badges} 个可点徽标`);
  await sess.ok('可升级行有「升级」按钮', up.outdated === 0 || up.btns >= up.outdated,
    `按钮 ${up.btns} 个`);

  /* ---------- 2. 自定义列按钮 ---------- */
  const colBtn = await sess.eval(`JSON.stringify((()=>{
    const b = document.querySelector('.col-picker-btn');
    return b ? { text: b.textContent.trim(), title: b.title } : null;
  })())`);
  await sess.ok('「自定义列」按钮存在', !!colBtn && colBtn.text === '自定义列',
    colBtn ? `文案=${colBtn.text} title=${colBtn.title}` : '未找到按钮');
  await sess.ok('按钮带用途提示', !!colBtn && !!colBtn.title, colBtn ? colBtn.title : '');

  /* ---------- 2b. 告警历史：服务端分页（v1.39.0） ---------- */
  // 这一组断言锁住"历史记录可翻到最早"这件事：
  // 老实现只取最近 200 条再本地分页，存储里的 500 条有 300 条不可达。
  // 页面数必须以服务端 total 计算，而不是当前页条数。
  await sess.goto('/#/alerts', 2000);
  await sess.waitStableView({ selector: '#notifyJobsAllBtn' });
  const alertsPage = await sess.eval(`JSON.stringify((()=>{
    const meta = Array.from(document.querySelectorAll('.section-actions .section-meta'))
      .map(m => m.textContent.trim());
    const kpis = Array.from(document.querySelectorAll('.kpi')).map(k => k.textContent.trim().replace(/\\s+/g,' '));
    return { meta, kpis, items: document.querySelectorAll('.alert-item').length,
             hasAllJobsBtn: !!document.querySelector('#notifyJobsAllBtn') };
  })())`);
  const totalText = (alertsPage.meta.find((m) => /共 \d+ 条|检索命中 \d+ 条/.test(m)) || '');
  const totalNum = Number((totalText.match(/(\d+) 条/) || [])[1] || 0);
  await sess.ok('告警页显示服务端总数', totalNum > 0, totalText || '未找到总数文案');
  await sess.ok('单页不超过 10 条', alertsPage.items <= 10, `本页 ${alertsPage.items} 条（总数 ${totalNum}）`);
  await sess.ok('存在「全部投递记录」入口', alertsPage.hasAllJobsBtn, '');

  // 接口层：v1 信封必须完整（前端与外部脚本都依赖这五个字段）
  const env = await sess.eval(`fetch('/api/v1/alerts?limit=5',{headers:{'X-Requested-With':'XMLHttpRequest'}})
    .then(r=>r.json()).then(d=>JSON.stringify({
      has: ['items','total','limit','offset','hasMore'].filter(k => !(k in d)),
      total: d.total, len: (d.items||[]).length, limit: d.limit, hasMore: d.hasMore }))`);
  await sess.ok('v1 分页信封字段完整', env.has.length === 0, env.has.length ? `缺 ${env.has.join(',')}` : `total=${env.total} limit=${env.limit}`);
  await sess.ok('v1 单页受 limit 约束', env.len <= env.limit,
    `返回 ${env.len} 条 / limit ${env.limit}`);
  await sess.ok('v1 hasMore 与 total 一致', env.hasMore === (env.limit < env.total),
    `hasMore=${env.hasMore} limit=${env.limit} total=${env.total}`);

  /* ---------- 2b. 检索必须重置分页（v1.39.3） ---------- */
  // 曾经的缺陷：在告警页翻到第 3 页再检索，结果集变短后会被"夹到最后一页"，
  // 看到的是最旧的那几条匹配 —— 用户会以为检索结果排序错了。
  const pageBefore = await sess.eval(`(()=>{
    const b = document.querySelector('[data-alert-page="1"]');
    if (!b || b.disabled) return JSON.stringify({ skip: true });
    b.click();
    return JSON.stringify({ skip: false });
  })()`);
  if (pageBefore && !pageBefore.skip) {
    await new Promise((r) => setTimeout(r, 2500));
    const onPage2 = await sess.eval(`(()=>{const p=document.querySelector('.table-pager .pager-info'); return p ? p.textContent.replace(/\\s+/g,' ').trim() : '';})()`);
    // 输入一个只可能命中少量记录的检索词
    await sess.eval(`(()=>{const i=document.querySelector('#searchInput'); i.value='内存'; i.dispatchEvent(new Event('input',{bubbles:true})); return 'typed';})()`);
    await new Promise((r) => setTimeout(r, 3000));
    const afterSearch = await sess.eval(`(()=>{
      const p = document.querySelector('.table-pager .pager-info');
      const txt = p ? p.textContent.replace(/\\s+/g,' ').trim() : '';
      const m = txt.match(/第\\s*(\\d+)\\s*\\//);
      // 检索命中 ≤1 页时没有分页器（只剩几条记录）：这本身就是第 1 页，
      // 不能把「无分页器」判成第 0 页——20 条历史里命中 1 条时必现误红。
      const items = document.querySelectorAll('.alert-item').length;
      const page = m ? Number(m[1]) : (items > 0 ? 1 : 0);
      return JSON.stringify({ info: txt || ('单页 ' + items + ' 条'), page, items });
    })()`);
    await sess.ok('检索后回到第 1 页', afterSearch.page === 1 && afterSearch.items > 0,
      `翻页后=${onPage2} → 检索后=${afterSearch.info}`);
    // 还原检索框，避免影响后续断言
    await sess.eval(`(()=>{const i=document.querySelector('#searchInput'); i.value=''; i.dispatchEvent(new Event('input',{bubbles:true}));})()`);
    await new Promise((r) => setTimeout(r, 1500));
  }

  /* ---------- 3. 节点详情：系统信息可见性 ---------- */
  let target = nodeID;
  if (!target) {
    target = await sess.eval(
      `fetch('/api/nodes').then(r=>r.json()).then(d=>{const a=Array.isArray(d)?d:(d.nodes||[]);return a[0]?a[0].id:''})`,
    );
  }
  if (target) {
    await sess.goto('#/nodes/' + target, 2000);
    await sess.waitStableView({ selector: '.info-row' });
    const detail = await sess.eval(`JSON.stringify((()=>{
      const rows = Array.from(document.querySelectorAll('.info-row'));
      const vals = rows.slice(0, 12).map(r=>{
        const v = r.querySelector('.info-v');
        if (!v) return { txt:'', inView:false, rowW:0 };
        const rr = r.getBoundingClientRect(), vr = v.getBoundingClientRect();
        return { txt: v.textContent.trim().slice(0,20), inView: vr.right <= innerWidth + 1, rowW: Math.round(rr.width) };
      });
      const grid = document.querySelector('.detail-grid');
      return { count: rows.length, vals, gridW: grid ? Math.round(grid.getBoundingClientRect().width) : 0,
               docW: document.documentElement.scrollWidth, vw: innerWidth };
    })())`);
    await sess.ok('详情页存在系统信息行', detail.count > 0, `${detail.count} 行`);
    const withText = detail.vals.filter((v) => v.txt && v.txt !== '—').length;
    await sess.ok('系统信息有实际值', withText >= 3, `${withText} 行有值`);
    await sess.ok('系统信息值都在视口内', detail.vals.every((v) => v.inView),
      detail.vals.filter((v) => !v.inView).map((v) => v.txt).join(',') || '全部可见');
    await sess.ok('详情页无横向溢出', detail.docW <= detail.vw + 2,
      `docW=${detail.docW} vw=${detail.vw}`);
  } else {
    await sess.ok('取到节点 ID', false, '节点列表为空');
  }

  /* ---------- 2c. CPU 分位带与分位数恒等式（v1.39.1/v1.39.2） ---------- */
  // 数据层不变量：p50 ≤ p95 ≤ max。v1.39.0 曾在生产报出 p95 > max，
  // 那是任何人都能一眼判断为错的值，必须长期守住。
  const bandRes = await sess.eval(`(async()=>{
    const m = (location.hash.match(/#\\/nodes\\/([^?/]+)/) || [])[1];
    const nid = m || (window.__lastNodeId || '');
    if (!nid) return JSON.stringify({ skip: true });
    const d = await fetch('/api/nodes/' + nid + '/series?range=30d').then(r=>r.json());
    const pts = d.points || [];
    const withP95 = pts.filter(p => p.cpuP95 > 0);
    const bad = withP95.filter(p => !(p.cpuP50 <= p.cpuP95 + 1e-9 && p.cpuP95 <= p.cpuMax + 1e-9));
    return JSON.stringify({ skip: false, n: pts.length, withP95: withP95.length, bad: bad.length,
      sample: withP95.slice(0, 1).map(p => [p.cpuP50, p.cpuP95, p.cpuMax]) });
  })()`, 20000);
  if (bandRes && !bandRes.skip) {
    await sess.ok('分位数恒等式 p50≤p95≤max', bandRes.bad === 0,
      `${bandRes.withP95}/${bandRes.n} 个桶带分位，违规 ${bandRes.bad} 个`);
    if (bandRes.withP95 > 0) {
      // 有分位数据时，UI 必须把带画出来（否则用户只能看到统计行的数字）
      await sess.eval(`(()=>{const b=document.querySelector('[data-range="30d"]'); if (b) b.click();})()`);
      // 30 天要取 2000+ 点，再加一次渲染。不能用 waitStableView：切换前页面上
      // 已有旧的 .chart-legend，DOM 形状稳定会被立刻判停，读到的是尚未切换的
      // 旧区间（慢链路/低带宽 VPS 上必现，表现为「区间=1 小时、带区段=0」）。
      // 改为轮询直到「选中项切到 30 天」且「图例与分位带都已画出」。
      const readBand = () => sess.eval(`JSON.stringify((()=>{
        const vis = (el) => !!el && el.offsetParent !== null;
        const cards = Array.from(document.querySelectorAll('.chart-card')).filter(c => (c.querySelector('.chart-title')||{}).textContent?.includes('CPU'));
        const card = cards.find(vis) || cards[0];
        const bands = card ? Array.from(card.querySelectorAll('svg path')).filter(p => p.getAttribute('fill-opacity') === '0.13') : [];
        return { cards: cards.length, legend: card ? !!card.querySelector('.chart-legend') : false, bands: bands.length,
                 on: (document.querySelector('.range-tabs button.on')||{}).textContent || '' };
      })())`);
      let band = { on: '', legend: false, bands: 0 };
      for (let i = 0; i < 60; i++) {
        band = await readBand();
        if (band.on.includes('30') && band.legend && band.bands > 0) break;
        await new Promise((r) => setTimeout(r, 500));
      }
      await sess.ok('30 天区间出现 p50–p95 分位带', band.legend && band.bands > 0 && band.on.includes('30'),
        `图例=${band.legend} 带区段=${band.bands} 区间=${band.on}`);
      // 图表键盘读数：可聚焦、aria-label、← 切换数值、十字线可见
      const chartKb = await sess.eval(`JSON.stringify((()=>{
        const w = document.querySelector('.chart-wrap');
        const tip = w ? w.querySelector('.chart-tip') : null;
        if (!w || !tip) return { missing: true };
        w.focus();
        w.dispatchEvent(new KeyboardEvent('keydown', { key: 'End', bubbles: true }));
        const before = tip.textContent;
        w.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowLeft', bubbles: true }));
        const after = tip.textContent;
        const cross = (w.querySelector('.chart-cross') || {}).getAttribute ? w.querySelector('.chart-cross').getAttribute('opacity') : '';
        return { tab: w.tabIndex, aria: (w.getAttribute('aria-label') || '').slice(0, 40), role: tip.getAttribute('role'),
                 live: tip.getAttribute('aria-live'), before: before.slice(0, 24), after: after.slice(0, 24),
                 changed: before !== after && after.length > 0, visible: tip.hidden === false, cross };
      })())`);
      await sess.ok('图表支持键盘读数', !chartKb.missing && chartKb.tab === 0 && !!chartKb.aria && chartKb.role === 'status' &&
        chartKb.live === 'polite' && chartKb.changed && chartKb.visible && chartKb.cross === '1',
        JSON.stringify({ before: chartKb.before, after: chartKb.after, aria: chartKb.aria }));
    }
  }

  /* ---------- 3b. 温度缺失必须说清原因（v1.40.0） ---------- */
  // 本机群 13 台都没有 hwmon 传感器。改造前界面对"没有温度"完全沉默，
  // 用户无法区分"机器没传感器 / Agent 读不到 / Agent 太旧"。
  const tempNote = await sess.eval(`JSON.stringify((()=>{
    const notes = Array.from(document.querySelectorAll('.chart-note')).map(n => n.textContent.trim());
    const temp = notes.find(t => t.indexOf('温度') === 0) || '';
    // 节点详情里若真画出了温度曲线，本条不适用
    const hasTempCard = Array.from(document.querySelectorAll('.chart-title')).some(t => /温度/.test(t.textContent));
    return { hasTempCard, note: temp, notes: notes.length };
  })())`);
  if (!tempNote.hasTempCard) {
    await sess.ok('温度缺失有明确说明', !!tempNote.note, tempNote.note || '未找到说明文字');
    // Agent 全部升级到 v1.40.0+ 之后，能力应为已知（不再出现"未上报"）
    await sess.ok('Agent 已上报采集能力', !!tempNote.note && tempNote.note.indexOf('未上报') < 0,
      tempNote.note);
  }

  /* ---------- 4. 公开页（无需登录） ---------- */
  await sess.goto('/status', 2000);
  await sess.waitStableView({ selector: '.ep-progress, main' });
  const pub = await sess.eval(`JSON.stringify((()=>{
    return { mounted: !!document.querySelector('.ep-progress, .status-ring, .uptime-bar, main'),
             docW: document.documentElement.scrollWidth, vw: innerWidth,
             bars: document.querySelectorAll('.ep-progress').length };
  })())`);
  // 公开页不需要登录态，但同一会话的 cookie 无碍
  await sess.ok('公开页已渲染', pub.mounted, `进度条 ${pub.bars} 个`);
  await sess.ok('公开页无横向溢出', pub.docW <= pub.vw + 2, `docW=${pub.docW} vw=${pub.vw}`);

  /* ---------- 5. /monitor 控制台式视图（v1.41.0） ---------- */
  // 直接针对 v1.41.1 修过的缺陷：详情页曾被自动刷新反复重建，
  // 三个 mountDetailCharts 抢 detailToken，最后一个落在已脱离 DOM 的容器上，
  // 表现是"切区间后停在骨架屏"。这里断言切区间后仍有曲线、且没有骨架残留。
  await sess.goto('/monitor', 2500);
  await sess.waitStableView({ selector: '.card' });
  const mon = await sess.eval(`JSON.stringify((()=>{
    const cards = document.querySelectorAll('.card').length;
    const skel = document.querySelectorAll('.skel').length;
    return { cards, skel, hasFilters: !!document.querySelector('.filters') };
  })())`);
  await sess.ok('/monitor 渲染节点卡片', mon.cards > 0 && mon.skel === 0,
    `卡片 ${mon.cards} 张，骨架 ${mon.skel} 个`);
  await sess.ok('/monitor 有筛选条', mon.hasFilters);

  // 进详情（列表视图点第一行更稳，卡片也可）
  await sess.eval(`document.querySelector('.card').click()`);
  await sess.waitStableView({ selector: '.chart-wrap svg', timeoutMs: 20000 });
  const d1 = await sess.eval(`JSON.stringify({svg: document.querySelectorAll('.chart-wrap svg').length,
    info: document.querySelectorAll('.info-cell').length, hash: location.hash})`);
  await sess.ok('/monitor 详情页画出历史曲线', d1.svg > 0, `${d1.svg} 张图 · 信息格 ${d1.info}`);

  // 切到 7 天：曲线必须还在（这是缺陷复现点）
  await sess.eval(`(()=>{const b=document.querySelector('[data-range="7d"]'); if(b) b.click();})()`);
  await sess.waitStableView({ selector: '.chart-wrap svg', timeoutMs: 20000 });
  await new Promise((r) => setTimeout(r, 2500));
  const d2 = await sess.eval(`JSON.stringify({svg: document.querySelectorAll('.chart-wrap svg').length,
    skel: document.querySelectorAll('.skel').length,
    on: (document.querySelector('.range-tabs button[aria-pressed="true"]')||{}).textContent,
    meta: (document.getElementById('rangeMeta')||{}).textContent})`);
  await sess.ok('/monitor 切区间后曲线仍在', d2.svg > 0 && d2.skel === 0,
    `${d2.svg} 张图 · 骨架 ${d2.skel} · ${d2.on} · ${String(d2.meta || '').trim()}`);

  /* ---------- 6. 无障碍不变量：页签语义 / 弹窗角色与焦点 / 排序表头 ---------- */
  await sess.goto('#/settings?tab=account', 1500);
  await sess.waitStableView({ selector: '#editAccountBtn' });
  const tabs = await sess.eval(`JSON.stringify((()=>{
    const list = Array.from(document.querySelectorAll('#settingsTabs .settings-tab'));
    return {
      n: list.length,
      roles: list.every(b => b.getAttribute('role') === 'tab'),
      selected: list.filter(b => b.getAttribute('aria-selected') === 'true').map(b => b.dataset.tab),
      roving: list.filter(b => b.tabIndex === 0).length,
      panels: document.querySelectorAll('#view [role="tabpanel"]').length,
    };
  })())`);
  await sess.ok('设置页签具备 tab 语义', tabs.roles && tabs.panels === tabs.n && tabs.selected.length === 1 && tabs.roving === 1,
    `${tabs.n} 个页签 / ${tabs.panels} 个面板 / 选中 ${tabs.selected.join(',')}`);

  // 打开账号编辑弹窗：role=dialog、aria-modal、标题关联、焦点进入弹窗
  await sess.eval(`(()=>{const b=document.querySelector('#editAccountBtn'); b.focus(); b.click();})()`);
  await new Promise((r) => setTimeout(r, 300));
  const dlg = await sess.eval(`JSON.stringify((()=>{
    const m = document.querySelector('.modal-mask');
    if (!m) return { open: false };
    const a = document.activeElement;
    const t = m.querySelector('.modal-title');
    return {
      open: true, role: m.getAttribute('role'), modal: m.getAttribute('aria-modal'),
      labelled: !!(t && t.id && m.getAttribute('aria-labelledby') === t.id),
      focusInside: m.contains(a),
    };
  })())`);
  await sess.ok('弹窗具备 dialog 语义且焦点进入', dlg.open && dlg.role === 'dialog' && dlg.modal === 'true' && dlg.labelled && dlg.focusInside,
    JSON.stringify(dlg));

  // Esc 关闭最上层弹窗，并把焦点还给打开它的按钮
  await sess.eval(`document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))`);
  await new Promise((r) => setTimeout(r, 300));
  const esc = await sess.eval(`JSON.stringify({ masks: document.querySelectorAll('.modal-mask').length, activeId: document.activeElement && document.activeElement.id || '' })`);
  await sess.ok('Esc 关闭弹窗并归还焦点', esc.masks === 0 && esc.activeId === 'editAccountBtn', JSON.stringify(esc));

  // 表头排序：键盘可聚焦 + Enter 切换并写 aria-sort
  await sess.goto('#/nodes', 1500);
  await sess.waitStableView({ selector: '#view table thead th.sortable' });
  const sort = await sess.eval(`JSON.stringify((()=>{
    const th = document.querySelector('#view table thead th.sortable');
    if (!th) return { missing: true };
    const before = th.getAttribute('aria-sort');
    const focusable = th.tabIndex === 0;
    th.focus();
    th.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
    const after = th.getAttribute('aria-sort');
    return { before, after, focusable };
  })())`);
  await sess.ok('排序表头键盘可用且声明 aria-sort', !sort.missing && sort.focusable && sort.before === 'none' && /ascending|descending/.test(sort.after || ''),
    JSON.stringify(sort));

  /* ---------- 7. 控制面自检规则 / 告警归档 / 异地备份入口 ---------- */
  await sess.goto('#/alerts', 1600);
  await sess.waitStableView({ selector: '#view .alerts-table' });
  const selfRules = await sess.eval(`JSON.stringify((()=>{
    // 规则表有 data-page-size=10 的分页：第 11 行在 DOM 里但不可见，
    // innerText 读不到它；用 textContent 统计全部规则行。
    const rows = Array.from(document.querySelectorAll('#view .alerts-table tbody tr'));
    const text = rows.map((tr) => tr.textContent || '').join('\\n');
    const want = ['控制面数据盘空间不足', '控制面状态快照落盘停滞', '控制面自动备份失败', '通知队列失败积压'];
    return { hit: want.filter((w) => text.includes(w)).length, rules: rows.length };
  })())`);
  await sess.ok('告警页含 4 条控制面自检规则', selfRules.hit === 4, `命中 ${selfRules.hit}/4 · 规则行 ${selfRules.rules}`);

  // 新增规则弹窗：选择 self_disk_free 时隐藏节点/分组/服务定向，且比较方向默认 lt
  await sess.eval(`document.querySelector('#addRuleBtn').click()`);
  await new Promise((r) => setTimeout(r, 300));
  const selfDlg = await sess.eval(`JSON.stringify((()=>{
    const m = Array.from(document.querySelectorAll('.modal-mask')).pop();
    if (!m) return { open: false };
    const sel = m.querySelector('[name=metric]');
    const vis = (id) => { const el = m.querySelector('#' + id); return el ? getComputedStyle(el).display : 'missing'; };
    sel.value = 'self_disk_free'; sel.dispatchEvent(new Event('change'));
    const r = { open: true, node: vis('nodeScope'), group: vis('groupScope'), svc: vis('svcScope'), op: m.querySelector('[name=op]').value };
    sel.value = 'cpu'; sel.dispatchEvent(new Event('change'));
    r.cpuNode = vis('nodeScope');
    return r;
  })())`);
  await sess.ok('自检指标隐藏节点/服务定向', selfDlg.open && selfDlg.node === 'none' && selfDlg.group === 'none' &&
    selfDlg.svc === 'none' && selfDlg.op === 'lt' && selfDlg.cpuNode !== 'none', JSON.stringify(selfDlg));
  await sess.eval(`document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))`);
  await new Promise((r) => setTimeout(r, 250));

  // 归档接口：始终可用（可能暂无记录，但信封字段必须完整）
  const arch = await sess.eval(`fetch('/api/v1/alerts/archive?limit=5', { credentials: 'include' }).then(async (r) => JSON.stringify({ code: r.status, body: await r.json() }))`);
  await sess.ok('告警归档接口可用', arch.code === 200 && Array.isArray(arch.body.items) && typeof arch.body.total === 'number',
    `HTTP ${arch.code} · total=${arch.body && arch.body.total}`);

  // 设置 → 存储备份：异地备份面板与类型切换
  await sess.goto('#/settings?tab=storage', 1800);
  await sess.waitStableView({ selector: '#rbForm' });
  const rb = await sess.eval(`JSON.stringify((()=>{
    const f = document.querySelector('#rbForm');
    if (!f) return { missing: true };
    const kind = f.querySelector('[name=rbKind]');
    const opts = Array.from(kind.options).map((o) => o.value);
    const vis = (id) => { const el = document.querySelector('#' + id); return el ? getComputedStyle(el).display : 'missing'; };
    // 初始状态允许已配置任意类型；显式切到「关闭」应两类字段都收起。
    kind.value = ''; kind.dispatchEvent(new Event('change'));
    const init = { dav: vis('rbDavFields'), s3: vis('rbS3Fields') };
    kind.value = 'webdav'; kind.dispatchEvent(new Event('change'));
    const dav = vis('rbDavFields');
    kind.value = 's3'; kind.dispatchEvent(new Event('change'));
    const s3 = { dav: vis('rbDavFields'), s3: vis('rbS3Fields') };
    return { hasForm: true, opts, init, dav, s3, test: !!document.querySelector('#rbTestBtn') };
  })())`);
  await sess.ok('设置页含异地备份配置面板', !rb.missing && rb.opts.includes('webdav') && rb.opts.includes('s3') &&
    rb.init.dav === 'none' && rb.init.s3 === 'none' && rb.dav === 'contents' && rb.s3.dav === 'none' && rb.s3.s3 === 'contents' && rb.test,
    JSON.stringify(rb));

  await sess.goto('/', 2000);
  await sess.shot('ui-check-final');
} finally {
  await sess.close();
}
