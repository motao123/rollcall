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
  // v1.81.2：复选框统一自绘（appearance:none + 透明边框命中区 + CSSOM 背景），
  // 表头全选与行复选框必须同尺寸同轴，且全选框随行状态显示半选/勾选。
  const ckBox = await sess.eval(`JSON.stringify((()=>{
    const all = document.getElementById('selAll');
    const row = document.querySelector('.row-sel');
    if (!all || !row) return { missing: true };
    const ra = all.getBoundingClientRect(), rr = row.getBoundingClientRect();
    const cs = getComputedStyle(all);
    const bar = document.getElementById('batchBar');
    const before = { checked: all.checked, ind: all.indeterminate };
    row.click();
    const mid = { checked: all.checked, ind: all.indeterminate, barHidden: bar.hidden };
    row.click();
    const after = { checked: all.checked, ind: all.indeterminate, barHidden: bar.hidden };
    return { missing: false,
      sameSize: Math.round(ra.width) === Math.round(rr.width) && Math.round(ra.height) === Math.round(rr.height),
      aligned: Math.abs(ra.x - rr.x) <= 1,
      w: Math.round(ra.width), h: Math.round(ra.height),
      custom: cs.appearance === 'none' && cs.boxShadow.includes('inset'),
      before, mid, after };
  })())`);
  await sess.ok('表头全选与行复选框同尺寸同轴（自绘方框生效）',
    !ckBox.missing && ckBox.sameSize && ckBox.aligned && ckBox.w >= 24 && ckBox.custom,
    `${ckBox.w}×${ckBox.h} aligned=${ckBox.aligned} custom=${ckBox.custom}`);
  await sess.ok('全选框随行状态显示半选并可复位',
    !ckBox.missing && ckBox.before.checked === false && ckBox.before.ind === false &&
    ckBox.mid.checked === false && ckBox.mid.ind === true && ckBox.mid.barHidden === false &&
    ckBox.after.checked === false && ckBox.after.ind === false && ckBox.after.barHidden === true,
    JSON.stringify([ckBox.before, ckBox.mid, ckBox.after]));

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
  await sess.waitStableView({ selector: '#notifyJobsLink' });
  const alertsPage = await sess.eval(`JSON.stringify((()=>{
    const meta = Array.from(document.querySelectorAll('.section-actions .section-meta'))
      .map(m => m.textContent.trim());
    const kpis = Array.from(document.querySelectorAll('.kpi')).map(k => k.textContent.trim().replace(/\\s+/g,' '));
    const link = document.querySelector('#notifyJobsLink');
    return { meta, kpis, items: document.querySelectorAll('.alert-item').length,
             hasAllJobsBtn: !!link && link.getAttribute('href') === '#/settings?tab=notify' && /全部投递记录/.test(link.textContent || '') };
  })())`);
  const totalText = (alertsPage.meta.find((m) => /共 \d+ 条|检索命中 \d+ 条/.test(m)) || '');
  const totalNum = Number((totalText.match(/(\d+) 条/) || [])[1] || 0);
  await sess.ok('告警页显示服务端总数', totalNum > 0, totalText || '未找到总数文案');
  await sess.ok('单页不超过 10 条', alertsPage.items <= 10, `本页 ${alertsPage.items} 条（总数 ${totalNum}）`);
  await sess.ok('存在「查看全部投递记录」文字链（指向设置通知队列）', alertsPage.hasAllJobsBtn, '');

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
  // 三端共享设计令牌（v1.59.0）：tokens.css 可访问，公开页实测用到同一底色。
  const tok = await sess.eval(`fetch('/tokens.css').then((r) => r.ok ? r.text() : '').then((t) => JSON.stringify({
    hasAccent: t.includes('--rc-accent: #2f5d8a'), hasFont: t.includes('--rc-font-sans'),
    bodyBg: getComputedStyle(document.body).backgroundColor,
  }))`);
  await sess.ok('三端共享令牌 tokens.css 生效且公开页底色一致', tok.hasAccent && tok.hasFont && tok.bodyBg === 'rgb(245, 246, 248)', JSON.stringify(tok));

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
  // 旧深链 ?tab=account 现在落到「成员与权限」页签；页签语义在设置页验证。
  await sess.goto('#/settings?tab=account', 1500);
  await sess.waitStableView({ selector: '#settingsTabs .settings-tab' });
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

  // 我的账号与设置分离：账号编辑入口只在 #/account（主账号）。
  await sess.goto('#/account', 1500);
  await sess.waitStableView({ selector: '#myEditAccountBtn' });
  // 打开账号编辑弹窗：role=dialog、aria-modal、标题关联、焦点进入弹窗
  await sess.eval(`(()=>{const b=document.querySelector('#myEditAccountBtn'); b.focus(); b.click();})()`);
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
      locked: document.body.classList.contains('modal-open'),
    };
  })())`);
  await sess.ok('弹窗具备 dialog 语义且焦点进入', dlg.open && dlg.role === 'dialog' && dlg.modal === 'true' && dlg.labelled && dlg.focusInside && dlg.locked,
    JSON.stringify(dlg));

  // Esc 关闭最上层弹窗，并把焦点还给打开它的按钮；同时解除背景滚动锁定
  await sess.eval(`document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))`);
  await new Promise((r) => setTimeout(r, 300));
  const esc = await sess.eval(`JSON.stringify({ masks: document.querySelectorAll('.modal-mask').length, activeId: document.activeElement && document.activeElement.id || '', bodyLocked: document.body.classList.contains('modal-open') })`);
  await sess.ok('Esc 关闭弹窗并归还焦点', esc.masks === 0 && esc.activeId === 'myEditAccountBtn' && esc.bodyLocked === false, JSON.stringify(esc));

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

  /* ---------- 8. 心跳监控 / 多视角探测 / 更新提示（v1.56.0） ---------- */
  const waitExpr = async (expr, ms = 9000) => {
    let last = null;
    for (let i = 0; i < Math.ceil(ms / 200); i++) {
      last = await sess.eval(expr);
      if (last) return last;
      await new Promise((r) => setTimeout(r, 200));
    }
    return last;
  };
  await sess.goto('#/settings?tab=monitor', 1800);
  await sess.waitStableView({ selector: '#hbPanel' });
  const hbVgReady = await waitExpr(`(document.querySelector('#hbAddBtn') && document.querySelector('#vgAddBtn')) ? 'ready' : ''`);
  await sess.ok('设置页含心跳监控与多视角探测入口', hbVgReady === 'ready',
    `hbAddBtn/vgAddBtn=${hbVgReady || 'missing'}`);

  // 新增心跳项 → 行内出现 /api/ping/<48hex> → 公开 ping → 回来显示「正常」且备注回显 → 删除
  await sess.eval(`document.querySelector('#hbAddBtn').click()`);
  const hbFormOk = await waitExpr(`document.querySelector('#hbForm') ? 'open' : ''`);
  if (hbFormOk === 'open') {
    await sess.eval(`(()=>{const f=document.querySelector('#hbForm');
      f.querySelector('[name=name]').value='ui-check 备份心跳';
      f.querySelector('[name=note]').value='浏览器校验';
      f.querySelector('[name=intervalSec]').value='120';
      f.querySelector('[name=graceSec]').value='30';
      f.querySelector('button[type=submit]').click();})()`);
  }
  const hbRow = await waitExpr(`(()=>{const tr=Array.from(document.querySelectorAll('#hbPanel table tbody tr')).find(r=>(r.textContent||'').includes('ui-check 备份心跳')); if(!tr) return '';
    const inp=tr.querySelector('input[readonly]'); return inp ? inp.value : 'noinput';})()`);
  const hbToken = typeof hbRow === 'string' && hbRow.includes('/api/ping/') ? hbRow.split('/api/ping/')[1] : '';
  await sess.ok('心跳项可创建并生成本地上报地址', hbToken.length === 48 && hbRow.startsWith('http'),
    `url=${typeof hbRow === 'string' ? hbRow.slice(0, 60) : hbRow}`);
  let pingOk = false;
  let hbAfter = '';
  if (hbToken) {
    const pingRes = await sess.eval(`fetch(${JSON.stringify(hbRow)} + '?msg=browser-check', { method: 'POST' }).then(r => r.json()).then(j => JSON.stringify(j))`);
    pingOk = !!pingRes && pingRes.ok === true && pingRes.lastAt > 0;
    await sess.goto('#/settings?tab=monitor', 1500);
    hbAfter = await waitExpr(`(()=>{const tr=Array.from(document.querySelectorAll('#hbPanel table tbody tr')).find(r=>(r.textContent||'').includes('ui-check 备份心跳')); if(!tr) return '';
      const txt=tr.textContent||''; return (txt.includes('正常') && txt.includes('browser-check')) ? 'ok' : '';})()`);
    // 删除（确认弹窗 → 行消失）
    const delClicked = await sess.eval(`(()=>{const tr=Array.from(document.querySelectorAll('#hbPanel table tbody tr')).find(r=>(r.textContent||'').includes('ui-check 备份心跳')); if(!tr) return 'notr'; const b=tr.querySelector('[data-hb-del]'); if(!b) return 'nobtn'; b.click(); return 'clicked';})()`);
    const confirmReady = await waitExpr(`document.querySelector('.modal-mask [data-ok]') ? 'btn' : ''`);
    if (confirmReady === 'btn') await sess.eval(`document.querySelector('.modal-mask [data-ok]').click()`);
    else hbAfter = 'del=' + delClicked + ',confirm-missing';
    await new Promise((r) => setTimeout(r, 500));
    await sess.goto('#/settings?tab=monitor', 1200);
    const gone = await waitExpr(`(!Array.from(document.querySelectorAll('#hbPanel table tbody tr')).some(r=>(r.textContent||'').includes('ui-check 备份心跳'))) ? 'gone' : ''`);
    hbAfter = hbAfter === 'ok' && gone === 'gone' ? 'ok' : (hbAfter || gone);
  }
  await sess.ok('心跳公开 ping 生效后显示正常并可删除', hbToken.length === 48 && pingOk && hbAfter === 'ok',
    `ping=${pingOk} after=${hbAfter}`);

  // 多视角探测 worker：创建 → 接入命令含 -token → 行出现 → 删除
  await waitExpr(`document.querySelector('#vgAddBtn') ? 'btn' : ''`);
  await sess.eval(`document.querySelector('#vgAddBtn').click()`);
  const vgFormOk = await waitExpr(`document.querySelector('#vgForm') ? 'open' : ''`);
  if (vgFormOk === 'open') {
    await sess.eval(`(()=>{const f=document.querySelector('#vgForm');
      f.querySelector('[name=name]').value='ui-check 探针';
      f.querySelector('[name=region]').value='lab';
      f.querySelector('button[type=submit]').click();})()`);
  }
  const vgCmd = await waitExpr(`(()=>{const t=document.querySelector('#vgCmdText'); return t && t.value.includes('-token ') ? t.value : '';})()`);
  await sess.eval(`(()=>{const d=Array.from(document.querySelectorAll('.modal-mask')).pop(); if(d){const b=d.querySelector('[data-close]'); if(b) b.click();}})()`);
  const vgRow = await waitExpr(`(()=>{const tr=Array.from(document.querySelectorAll('#vgPanel table tbody tr')).find(r=>(r.textContent||'').includes('ui-check 探针')); if(!tr) return '';
    const inp=tr.querySelector('input[readonly]'); return inp ? inp.value : '';})()`);
  await sess.ok('多视角探测节点可创建并返回 worker 接入命令',
    typeof vgCmd === 'string' && vgCmd.includes('rollcall-vantage -server ') && vgCmd.includes('-token ') &&
    typeof vgRow === 'string' && vgRow.includes('rollcall-vantage -server ') && vgRow.includes('-token '),
    `cmd=${typeof vgCmd === 'string' ? vgCmd.slice(0, 70) : vgCmd}`);
  await sess.eval(`(()=>{const tr=Array.from(document.querySelectorAll('#vgPanel table tbody tr')).find(r=>(r.textContent||'').includes('ui-check 探针')); if(tr) tr.querySelector('[data-vg-del]').click();})()`);
  await waitExpr(`document.querySelector('.modal-mask [data-ok]') ? 'btn' : ''`);
  await sess.eval(`document.querySelector('.modal-mask [data-ok]').click()`);
  await new Promise((r) => setTimeout(r, 500));
  await sess.goto('#/settings?tab=monitor', 1200);
  await waitExpr(`(document.querySelector('#vgAddBtn') && document.querySelector('#vgPanel')) ? 'ready' : ''`);
  // 删掉最后一个 worker 后 #vgPanel 渲染为 .empty（没有 table），不能用「table 存在」当前提。
  const vgGone = await waitExpr(`(()=>{const p=document.querySelector('#vgPanel'); if(!p) return ''; const rows=Array.from(p.querySelectorAll('tbody tr')); if(rows.some(r=>(r.textContent||'').includes('ui-check 探针'))) return ''; return (p.querySelector('.empty') || rows.length===0) ? 'gone' : '';})()`);
  await sess.ok('多视角探测节点可删除', vgGone === 'gone', `gone=${vgGone || 'still-there'}`);

  // 服务探测页出现「外部视角」列
  await sess.goto('#/services', 1600);
  await sess.waitStableView({ selector: '#view .services-table' });
  const svcExt = await sess.eval(`JSON.stringify((()=>{
    // #view 里还有「同目标对比」表格也可能带同一 class：只看主表第一行表头。
    const tbl = document.querySelector('#view .services-table');
    const ths = tbl ? Array.from(tbl.querySelectorAll('thead tr:first-child th')) : [];
    const tr = tbl ? tbl.querySelector('tbody tr') : null;
    return { head: ths.map((t) => (t.textContent || '').trim()), cols: ths.length, rowCells: tr ? tr.children.length : 0 };
  })())`);
  await sess.ok('服务探测页含「外部视角」列', svcExt.head.includes('外部视角') && svcExt.rowCells === svcExt.cols,
    `cols=${svcExt.cols} cells=${svcExt.rowCells}`);

  // 实例状态页含更新提示槽位；更新检查默认关闭（未用 -update-check 启动时不外呼）
  await sess.goto('#/settings?tab=health', 1500);
  const slotSeen = await waitExpr(`document.querySelector('#ucSlot') ? 'slot' : ''`);
  const uc = await sess.eval(`fetch('/api/admin/update-check', { credentials: 'include' }).then(r => r.json()).then(j => JSON.stringify({
    enabled: j.enabled, current: j.current, hasSlot: !!document.querySelector('#ucSlot'),
    hash: location.hash, active: (document.querySelector('.settings-tab.active')||{}).textContent || '',
  }))`);
  await sess.ok('更新检查默认关闭且实例状态页含提示槽位', slotSeen === 'slot' && uc.hasSlot === true && uc.enabled === false && typeof uc.current === 'string' && uc.current.length > 0,
    JSON.stringify(uc));

  /* ---------- 9. 组件规范与交互反馈（v1.57.0） ---------- */

  // 服务表：1366 桌面宽度下不再横向溢出，且 4 个行内操作控件（检测 / 编辑 / 启停开关 / 删除）全部可见
  await sess.goto('#/services', 1800);
  await sess.waitStableView({ selector: '#view .services-table' });
  const svcFit = await sess.eval(`JSON.stringify((()=>{
    const wrap = document.querySelector('#view .table-wrap');
    const table = wrap.querySelector('.services-table:not(.svc-compare-table)');
    const row = table.querySelector('tbody tr') || { querySelectorAll: () => [] };
    const acts = Array.from(row.querySelectorAll('.row-actions button, .row-actions .switch'));
    const switches = row.querySelectorAll('.row-actions .switch input[type=checkbox]').length;
    const wr = wrap.getBoundingClientRect();
    const allVisible = acts.length === 4 && switches === 1 && acts.every((b) => { const r = b.getBoundingClientRect(); return r.width > 20 && r.right <= wr.right + 1; });
    return { over: wrap.scrollWidth - wrap.clientWidth, buttons: acts.length, switches, allVisible };
  })())`);
  await sess.ok('服务表桌面宽度下无横向溢出且操作按钮齐全', svcFit.over === 0 && svcFit.buttons === 4 && svcFit.switches === 1 && svcFit.allVisible, JSON.stringify(svcFit));

  // 对比页：筛选条并入「节点对比」区，不再单独占一个大面板；表格无横向溢出
  await sess.goto('#/compare', 1800);
  await sess.waitStableView({ selector: '#compareGroup' });
  const cmpFit = await sess.eval(`JSON.stringify((()=>{
    const wrap = document.querySelector('#view .table-wrap');
    const sel = document.querySelector('#compareGroup');
    const titles = Array.from(document.querySelectorAll('#view .section-title')).map((e) => e.textContent.trim());
    return { over: wrap ? wrap.scrollWidth - wrap.clientWidth : -1, inFilter: !!(sel && sel.closest('.filter-bar')), titles };
  })())`);
  await sess.ok('对比页筛选条并入节点对比区且表格无溢出', cmpFit.over === 0 && cmpFit.inFilter && !cmpFit.titles.includes('对比范围'), JSON.stringify(cmpFit));

  // 节点页：检索清空按钮、无结果空状态一键恢复、排序表头保留原说明、分页焦点保持
  await sess.goto('#/nodes', 1800);
  await sess.waitStableView({ selector: '#view .nodes-table' });
  const searchFlow = await sess.eval(`(async () => {
    const inp = document.querySelector('#searchInput');
    const clear = document.querySelector('#searchClear');
    const rowsOf = () => Array.from(document.querySelectorAll('#view .nodes-table tbody tr[data-node]')).filter((tr) => tr.offsetParent !== null).length;
    const before = rowsOf();
    inp.value = 'demo-de';
    inp.dispatchEvent(new Event('input', { bubbles: true }));
    await new Promise((r) => setTimeout(r, 700));
    const filtered = rowsOf();
    const clearShown = !clear.hidden;
    clear.click();
    await new Promise((r) => setTimeout(r, 700));
    const restored = rowsOf();
    inp.value = 'zzz-no-such-node';
    inp.dispatchEvent(new Event('input', { bubbles: true }));
    await new Promise((r) => setTimeout(r, 700));
    const emptyTitle = (document.querySelector('#view .empty-title') || {}).textContent || '';
    const clearAction = document.querySelector('#view [data-clear-search]');
    const hasAction = !!clearAction;
    if (clearAction) clearAction.click();
    await new Promise((r) => setTimeout(r, 700));
    const afterAction = rowsOf();
    const th = document.querySelector('#view .nodes-table thead th:nth-child(2)');
    return JSON.stringify({ before, filtered, clearShown, restored, emptyTitle, hasAction, afterAction,
      thTitle: th ? th.title : '', clearHidden: clear.hidden, inp: inp.value });
  })()`);
  await sess.ok('检索支持清空与无结果一键恢复', searchFlow.clearShown && searchFlow.filtered > 0 && searchFlow.filtered < searchFlow.before &&
    searchFlow.restored === searchFlow.before && searchFlow.emptyTitle.includes('没有匹配') && searchFlow.hasAction &&
    searchFlow.afterAction === searchFlow.before && searchFlow.clearHidden && searchFlow.inp === '', JSON.stringify(searchFlow));
  await sess.ok('排序表头保留原字段说明', /点击排序/.test(searchFlow.thTitle) && /在线|离线/.test(searchFlow.thTitle), searchFlow.thTitle);

  const pagerFocus = await sess.eval(`(async () => {
    const next = document.querySelector('#view .table-pager button[data-page="1"]');
    if (!next) return JSON.stringify({ missing: true });
    const aria = !!next.getAttribute('aria-label') && next.type === 'button';
    next.focus();
    next.click();
    await new Promise((r) => setTimeout(r, 250));
    const pager = document.querySelector('#view .table-pager');
    const ae = document.activeElement;
    return JSON.stringify({ missing: false, aria, kept: !!ae && !!pager && pager.contains(ae) });
  })()`);
  await sess.ok('分页按钮带 aria-label 且翻页后焦点留在分页器', !pagerFocus.missing && pagerFocus.aria && pagerFocus.kept, JSON.stringify(pagerFocus));

  // 表单行内校验：必填为空显示中文错误，输入后自动清除
  const inlineErr = await sess.eval(`(async () => {
    const open = document.querySelector('#wizBtn2');
    if (!open) return JSON.stringify({ missing: true });
    open.click();
    await new Promise((r) => setTimeout(r, 200));
    const form = document.querySelector('#wizardForm');
    form.requestSubmit();
    await new Promise((r) => setTimeout(r, 150));
    const inp = form.querySelector('[name=name]');
    const field = inp.closest('.field');
    const errEl = field.querySelector('.field-err');
    const first = { invalid: field.classList.contains('invalid'), aria: inp.getAttribute('aria-invalid'), err: errEl ? errEl.textContent : '', role: errEl ? errEl.getAttribute('role') : '', noValidate: form.noValidate === true };
    inp.value = 'ui-check 临时节点';
    inp.dispatchEvent(new Event('input', { bubbles: true }));
    const second = { invalid: field.classList.contains('invalid'), err: !!field.querySelector('.field-err') };
    const cancel = form.querySelector('#wizCancel');
    if (cancel) cancel.click();
    return JSON.stringify({ missing: false, first, second });
  })()`);
  await sess.ok('必填校验显示行内中文错误且修正后清除', !inlineErr.missing && inlineErr.first.invalid &&
    inlineErr.first.aria === 'true' && /请填写此项/.test(inlineErr.first.err) && inlineErr.first.role === 'alert' &&
    inlineErr.first.noValidate && !inlineErr.second.invalid && !inlineErr.second.err, JSON.stringify(inlineErr));

  // 快捷键弹窗 + 修饰键不误触发 + 错误 Toast 层级高于弹窗
  await sess.goto('#/overview', 1800);
  await sess.waitStableView({ selector: '.kpis' });
  const kbd = await sess.eval(`(async () => {
    let refreshClicks = 0;
    document.querySelector('#refreshBtn').addEventListener('click', () => refreshClicks++, true);
    const themeBefore = document.documentElement.dataset.theme;
    const fire = (key, opts = {}) => document.body.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true, ...opts }));
    fire('r', { ctrlKey: true });
    fire('t', { ctrlKey: true });
    await new Promise((r) => setTimeout(r, 120));
    const afterCtrl = { refreshClicks, themeSame: document.documentElement.dataset.theme === themeBefore };
    fire('?');
    await new Promise((r) => setTimeout(r, 80));
    const dlg = document.querySelector('.modal-mask .modal');
    const dlgTitle = dlg ? (dlg.querySelector('.modal-title') || {}).textContent : '';
    const kbds = dlg ? dlg.querySelectorAll('.kbd').length : 0;
    window.__rcTestHooks.toast('ui-check 错误提示', 'err');
    await new Promise((r) => setTimeout(r, 240));
    const t = document.querySelector('#toast');
    const tz = t ? Number(getComputedStyle(t).zIndex) : 0;
    const mz = Number(getComputedStyle(document.querySelector('.modal-mask')).zIndex);
    const tr = t ? t.getBoundingClientRect() : null;
    const visible = !!t && t.classList.contains('show') && !!tr && tr.width > 0 && tr.top >= 0 && tr.bottom <= innerHeight;
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }));
    await new Promise((r) => setTimeout(r, 100));
    const closed = !document.querySelector('.modal-mask');
    const reqBar = document.querySelector('#reqBar');
    return JSON.stringify({ afterCtrl, dlgTitle, kbds, tz, mz, visible, closed,
      reqBar: !!reqBar && Number(getComputedStyle(reqBar).zIndex) >= 400 });
  })()`);
  await sess.ok('快捷键弹窗可用且 Ctrl 组合键不误触发', kbd.dlgTitle === '键盘快捷键' && kbd.kbds >= 5 && kbd.closed &&
    kbd.afterCtrl.refreshClicks === 0 && kbd.afterCtrl.themeSame, JSON.stringify(kbd));
  await sess.ok('错误 Toast 层级高于弹窗且出现在视口内', kbd.tz > kbd.mz && kbd.visible && kbd.reqBar, `toast z=${kbd.tz} modal z=${kbd.mz} visible=${kbd.visible} reqBar=${kbd.reqBar}`);

  /* ---------- 9.1 Toast 队列 / 命令面板 / 运行诊断 / 忙碌态（v1.59.0） ---------- */
  const toastQ = await sess.eval(`(async () => {
    const stack = document.querySelector('#toast');
    window.__rcTestHooks.toast('ui-check 队列一');
    window.__rcTestHooks.toast('ui-check 队列二', 'info');
    window.__rcTestHooks.toast('ui-check 队列三', 'err');
    window.__rcTestHooks.toast('ui-check 队列四');
    await new Promise((r) => setTimeout(r, 280));
    const items = [...stack.querySelectorAll('.toast:not(.out)')].map((x) => x.textContent);
    window.__rcTestHooks.openToastHistory();
    await new Promise((r) => setTimeout(r, 150));
    const hist = document.querySelector('.modal-mask .modal');
    const rows = hist ? hist.querySelectorAll('.toast-log-item').length : 0;
    const hasNewest = hist ? hist.textContent.includes('ui-check 队列四') : false;
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }));
    await new Promise((r) => setTimeout(r, 100));
    return JSON.stringify({ count: items.length, newest: items.includes('ui-check 队列四'), oldestGone: !items.includes('ui-check 队列一'), rows, hasNewest });
  })()`);
  await sess.ok('Toast 队列最多同时 3 条并可在消息记录中回看', toastQ.count === 3 && toastQ.newest && toastQ.oldestGone && toastQ.rows >= 4 && toastQ.hasNewest, JSON.stringify(toastQ));

  const cmd = await sess.eval(`(async () => {
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'k', ctrlKey: true, bubbles: true, cancelable: true }));
    await new Promise((r) => setTimeout(r, 180));
    const input = document.querySelector('#cmdInput');
    const opened = !!input && document.activeElement === input;
    const total = document.querySelectorAll('.cmd-item').length;
    if (input) { input.value = '诊断'; input.dispatchEvent(new Event('input', { bubbles: true })); }
    await new Promise((r) => setTimeout(r, 100));
    const filtered = [...document.querySelectorAll('.cmd-item')].map((b) => b.textContent.replace(/\s+/g, ' ').trim());
    const probeErr = 'ui-check 诊断 ' + Date.now();
    setTimeout(() => { throw new Error(probeErr); }, 0);
    await new Promise((r) => setTimeout(r, 120));
    if (input) input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }));
    await new Promise((r) => setTimeout(r, 200));
    const pre = document.querySelector('#diagText');
    const txt = pre ? pre.textContent : '';
    const res = { opened, total, onlyDiag: filtered.length >= 1 && filtered.every((x) => /诊断/.test(x)),
      diagOpen: !!pre, hasVersion: /服务端版本/.test(txt), hasProbe: txt.includes(probeErr), hasToasts: /最近操作通知/.test(txt) };
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }));
    await new Promise((r) => setTimeout(r, 100));
    res.closed = !document.querySelector('.modal-mask');
    return JSON.stringify(res);
  })()`);
  await sess.ok('命令面板可筛选并执行操作（运行诊断）', cmd.opened && cmd.total >= 12 && cmd.onlyDiag && cmd.diagOpen && cmd.hasVersion && cmd.closed, JSON.stringify(cmd));
  await sess.ok('前端脚本错误被采集并随诊断信息展示', cmd.hasProbe && cmd.hasToasts, JSON.stringify(cmd));

  const busyState = await sess.eval(`JSON.stringify((() => {
    const b = document.createElement('button');
    b.className = 'btn'; b.type = 'button'; b.textContent = '临时';
    document.body.appendChild(b);
    window.__rcTestHooks.setBusy(b, true);
    const on = { busy: b.classList.contains('busy'), disabled: b.disabled, aria: b.getAttribute('aria-busy') };
    window.__rcTestHooks.setBusy(b, false);
    const off = { busy: b.classList.contains('busy'), disabled: b.disabled, aria: b.getAttribute('aria-busy') };
    b.remove();
    return { on, off };
  })())`);
  await sess.ok('异步按钮忙碌态统一由 setBusy 控制（旋转/禁用/aria-busy）', busyState.on.busy && busyState.on.disabled && busyState.on.aria === 'true' && !busyState.off.busy && !busyState.off.disabled && !busyState.off.aria, JSON.stringify(busyState));

  /* ---------- 10. 窄屏细节：横向滚动提示 / 边缘渐隐 / 卡片分块 / 公开页折叠 ---------- */
  // 先验证 1366 桌面端的表头吸顶（.table-wrap 限高滚动 + thead sticky）
  await sess.goto('#/nodes', 1800);
  await sess.waitStableView({ selector: '#view .table-wrap' });
  const stickyHead = await sess.eval(`JSON.stringify((() => {
    const wrap = document.querySelector('#view .table-wrap');
    const th = wrap ? wrap.querySelector('thead th') : null;
    return { pos: th ? getComputedStyle(th).position : '', maxH: wrap ? getComputedStyle(wrap).maxHeight : '',
      overflowY: wrap ? getComputedStyle(wrap).overflowY : '' };
  })())`);
  await sess.ok('桌面端表头吸顶（容器限高滚动 + thead sticky）', stickyHead.pos === 'sticky' && stickyHead.maxH !== 'none' && stickyHead.overflowY === 'auto', JSON.stringify(stickyHead));

  await sess.setViewport({ width: 390, height: 844, mobile: false });
  await sess.eval(`(()=>{ try { localStorage.setItem('rollcall-nodes-view','table'); } catch (e) {} return 1; })()`).catch(() => {});
  await sess.goto('#/nodes', 1800);
  await sess.waitStableView({ selector: '#view .nodes-table' });
  const narrowHint = await sess.eval(`JSON.stringify((()=>{
    const wrap = document.querySelector('#view .table-wrap');
    const hint = wrap ? wrap.__scrollHint || wrap.nextElementSibling : null;
    const over = wrap ? wrap.scrollWidth - wrap.clientWidth : 0;
    return { over, scrollableClass: !!(wrap && wrap.classList.contains('is-scrollable-x')),
      hintText: hint && hint.classList.contains('scroll-hint') ? hint.textContent : '', hintVisible: !!(hint && getComputedStyle(hint).display !== 'none') };
  })())`);
  await sess.ok('窄屏宽表出现横向滚动提示', narrowHint.over > 50 && narrowHint.scrollableClass && /左右滑动/.test(narrowHint.hintText) && narrowHint.hintVisible, JSON.stringify(narrowHint));
  const fade = await sess.eval(`(async () => {
    const wrap = document.querySelector('#view .table-wrap');
    const before = { r: wrap.classList.contains('fade-r'), l: wrap.classList.contains('fade-l') };
    wrap.scrollLeft = wrap.scrollWidth;
    await new Promise((r) => setTimeout(r, 180));
    const after = { r: wrap.classList.contains('fade-r'), l: wrap.classList.contains('fade-l') };
    wrap.scrollLeft = 0;
    await new Promise((r) => setTimeout(r, 100));
    return JSON.stringify({ before, after });
  })()`);
  await sess.ok('宽表边缘渐隐随横向滚动位置切换', fade.before.r && !fade.before.l && fade.after.l && !fade.after.r, JSON.stringify(fade));

  await sess.eval(`(()=>{ try { localStorage.setItem('rollcall-nodes-view','cards'); } catch (e) {} return 1; })()`);
  await sess.goto('#/nodes', 1800);
  await sess.waitStableView({ selector: '#view .node-card' });
  const cardsChunk = await sess.eval(`(async () => {
    const count = () => document.querySelectorAll('#view .node-card').length;
    const first = count();
    const more = document.querySelector('#nodeCardsMore');
    const moreText = more ? more.textContent.trim() : '';
    if (more) { more.click(); await new Promise((r) => setTimeout(r, 700)); }
    const after = document.querySelectorAll('#view .node-card').length;
    const btnGone = !document.querySelector('#nodeCardsMore');
    return JSON.stringify({ first, moreText, after, btnGone });
  })()`);
  await sess.ok('节点卡片视图分块渲染并可加载更多', cardsChunk.first === 12 && /显示更多/.test(cardsChunk.moreText) && cardsChunk.after > cardsChunk.first && cardsChunk.btnGone, JSON.stringify(cardsChunk));

  // 公开状态页窄屏折叠：390px 下默认 6 张，点「显示更多节点」追加
  await sess.goto('/status', 2200);
  await sess.waitStableView({ selector: '.node-card' });
  const fold = await sess.eval(`(async () => {
    const first = document.querySelectorAll('.node-card').length;
    const more = document.querySelector('.node-more-wrap');
    const beforeText = more ? more.textContent.trim() : '';
    if (more) { more.querySelector('button').click(); await new Promise((r) => setTimeout(r, 600)); }
    const after = document.querySelectorAll('.node-card').length;
    const moreAfter = document.querySelector('.node-more-wrap');
    return JSON.stringify({ first, beforeText, after, moreAfter: moreAfter ? moreAfter.textContent.trim() : '',
      docW: document.documentElement.scrollWidth, vw: innerWidth });
  })()`);
  await sess.ok('公开页窄屏节点默认只展示 6 张并可显示更多', fold.first === 6 && /显示更多节点/.test(fold.beforeText) && fold.after > fold.first && fold.docW <= fold.vw + 2, JSON.stringify(fold));
  // 还原视口与视图偏好，避免影响后续步骤/截图
  await sess.eval(`(()=>{ try { localStorage.removeItem('rollcall-nodes-view'); } catch (e) {} return 1; })()`);
  await sess.setViewport({ width: 1366, height: 900, mobile: false });

  await sess.goto('/', 2000);
  await sess.shot('ui-check-final');
} finally {
  await sess.close();
}
