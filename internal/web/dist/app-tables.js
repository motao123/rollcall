/* Rollcall 管理台模块（按原 app.js 分区行号切分，浏览器按加载顺序执行）
 * 零构建链：这些文件由 go:embed 直接分发，无打包/转译步骤。
 * 加载顺序见 index.html：app-core → app-tables → app-ui → app-views → app-settings → app.js
 */
'use strict';
/* ---------------- 表格增强：排序 / 列显隐 / 分页 ----------------
   后台表格数量多，逐个页面改标记成本高且容易漏。
   这里对 #view 内所有表格统一增强：表头可排序，右侧「列」菜单控制显隐，
   带 data-page-size 的长表自动分页。排序偏好存内存，列显隐存 localStorage。 */
const tablePrefs = {};

function tableKey(table, idx) {
  return `${state.route}:${state.param || ''}:${idx}`;
}

function sortCellValue(td) {
  if (!td) return { s: '' };
  const dv = td.dataset.v;
  if (dv !== undefined && dv !== '') {
    const n = Number(dv);
    if (Number.isFinite(n)) return { n };
  }
  const text = (td.innerText || '').replace(/\s+/g, ' ').trim();
  const m = text.match(/^-?[\d,]+(?:\.\d+)?/);
  if (m) {
    const n = Number(m[0].replace(/,/g, ''));
    if (Number.isFinite(n)) return { n, s: text };
  }
  return { s: text };
}

function applyTableSort(table, idx, dir, resetPage = true) {
  const tbody = table.tBodies[0];
  if (!tbody) return;
  const all = Array.from(tbody.rows);
  const rows = all.filter((tr) => !tr.querySelector('.empty'));
  const emptyRows = all.filter((tr) => tr.querySelector('.empty'));
  const decorated = rows.map((tr, i) => ({ tr, v: sortCellValue(tr.children[idx]), i }));
  decorated.sort((a, b) => {
    const an = a.v.n, bn = b.v.n;
    if (an != null && bn != null && an !== bn) return dir === 'asc' ? an - bn : bn - an;
    if (an != null && bn == null) return -1;
    if (an == null && bn != null) return 1;
    const c = a.v.s.localeCompare(b.v.s, 'zh-CN', { numeric: true });
    return dir === 'asc' ? c : -c;
  });
  decorated.forEach((d) => tbody.appendChild(d.tr));
  emptyRows.forEach((tr) => tbody.appendChild(tr));
  const ths = $$('thead th', table);
  ths.forEach((th) => { delete th.dataset.sort; th.setAttribute('aria-sort', 'none'); });
  if (ths[idx]) {
    ths[idx].dataset.sort = dir;
    ths[idx].setAttribute('aria-sort', dir === 'asc' ? 'ascending' : 'descending');
  }
  table.dataset.sortIdx = String(idx);
  table.dataset.sortDir = dir;
  const key = table.dataset.tkey;
  if (key) {
    tablePrefs[key] = tablePrefs[key] || {};
    tablePrefs[key].sortIdx = idx;
    tablePrefs[key].dir = dir;
  }
  if (resetPage) table.dataset.page = '1';
  applyTablePagination(table);
}

function toggleTableSort(table, idx) {
  const same = table.dataset.sortIdx === String(idx);
  const dir = same && table.dataset.sortDir === 'asc' ? 'desc' : 'asc';
  applyTableSort(table, idx, dir, true);
}

function setColumnHidden(table, idx, hidden) {
  $$('tr', table).forEach((tr) => {
    const cell = tr.children[idx];
    if (cell) cell.style.display = hidden ? 'none' : '';
  });
}

function bindColumnPicker(table, ths, eligible, hidden) {
  const wrap = table.closest('.table-wrap');
  if (!wrap || eligible.length < 2) return;
  const details = document.createElement('details');
  details.className = 'col-picker';
  const items = eligible.map(([i, label]) => `<label class="col-item">
      <input type="checkbox" data-col="${i}" ${hidden.includes(label) ? '' : 'checked'}>
      <span>${esc(label)}</span>
    </label>`).join('');
  // 按钮文案用「自定义列」而不是单字「列」：单字过于简略，读者无法从按钮
  // 判断它是「选择显示哪些列」的入口（与腾讯云「自定义列」等主流命名一致）。
  // 齿轮图标 + title 进一步说明用途。
  details.innerHTML = `<summary class="btn tiny col-picker-btn" title="选择要显示的列"><svg width="11" height="11" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" aria-hidden="true"><path d="M4 6h16M7 12h10M10 18h4"/></svg>自定义列</summary><div class="col-menu">${items}</div>`;
  wrap.parentNode.insertBefore(details, wrap);
  details.addEventListener('change', (e) => {
    const box = e.target.closest('input[data-col]');
    if (!box) return;
    const i = Number(box.dataset.col);
    setColumnHidden(table, i, !box.checked);
    const key = table.dataset.tkey;
    const pref = tablePrefs[key] || (tablePrefs[key] = {});
    const label = (ths[i].innerText || '').trim();
    pref.hidden = (pref.hidden || []).filter((x) => x !== label);
    if (!box.checked) pref.hidden.push(label);
    try { localStorage.setItem('rollcall.cols.' + key, JSON.stringify(pref.hidden)); } catch (_) { /* 隐私模式忽略 */ }
  });
}

function applyTablePagination(table) {
  const size = Number(table.dataset.pageSize) || 0;
  const wrap = table.closest('.table-wrap');
  if (!size || !wrap) return;
  const tbody = table.tBodies[0];
  if (!tbody) return;
  const rows = Array.from(tbody.rows).filter((tr) => !tr.querySelector('.empty'));
  const pages = Math.ceil(rows.length / size);
  if (pages <= 1) {
    rows.forEach((tr) => { tr.style.display = ''; });
    if (table.__pager) { table.__pager.remove(); table.__pager = null; }
    return;
  }
  let page = Number(table.dataset.page) || 1;
  page = Math.max(1, Math.min(pages, page));
  table.dataset.page = String(page);
  rows.forEach((tr, i) => {
    tr.style.display = i >= (page - 1) * size && i < page * size ? '' : 'none';
  });
  let pager = table.__pager;
  if (!pager || !pager.isConnected) {
    pager = document.createElement('div');
    pager.className = 'table-pager';
    wrap.after(pager);
    table.__pager = pager;
    pager.addEventListener('click', (e) => {
      const btn = e.target.closest('button[data-page]');
      if (!btn) return;
      const cur = Number(table.dataset.page) || 1;
      table.dataset.page = String(cur + Number(btn.dataset.page));
      applyTablePagination(table);
    });
  }
  const sig = `${page}/${pages}/${rows.length}`;
  if (pager.dataset.sig === sig) return;
  pager.dataset.sig = sig;
  pager.innerHTML = `<button class="btn tiny" data-page="-1" ${page <= 1 ? 'disabled' : ''}>上一页</button>
    <span class="pager-info">第 <b class="mono">${page}</b> / ${pages} 页 · 共 ${rows.length} 条</span>
    <button class="btn tiny" data-page="1" ${page >= pages ? 'disabled' : ''}>下一页</button>`;
}

function enhanceTables() {
  const tables = $$('#view .table-wrap table');
  tables.forEach((table, idx) => {
    if (table.dataset.enhanced === '1') { applyTablePagination(table); return; }
    table.dataset.enhanced = '1';
    const key = tableKey(table, idx);
    table.dataset.tkey = key;
    const pref = tablePrefs[key] || (tablePrefs[key] = {});
    const ths = $$('thead th', table);
    const eligible = [];
    ths.forEach((th, i) => {
      const label = (th.innerText || '').trim();
      if (!label || label === '操作' || label === 'Actions' || th.querySelector('input')) return;
      eligible.push([i, label]);
      th.classList.add('sortable');
      th.title = '点击排序';
      th.tabIndex = 0;
      th.setAttribute('aria-sort', 'none');
      th.addEventListener('click', () => toggleTableSort(table, i));
      th.addEventListener('keydown', (e) => {
        if (e.key !== 'Enter' && e.key !== ' ') return;
        e.preventDefault();
        toggleTableSort(table, i);
      });
    });
    // 列显隐按表头文本持久化：列顺序调整后依然能命中。
    let hidden = pref.hidden || [];
    try {
      const saved = localStorage.getItem('rollcall.cols.' + key);
      if (saved) hidden = JSON.parse(saved) || [];
    } catch (_) { /* 忽略损坏的本地配置 */ }
    pref.hidden = hidden;
    eligible.forEach(([i, label]) => {
      if (hidden.includes(label)) setColumnHidden(table, i, true);
    });
    bindColumnPicker(table, ths, eligible, hidden);
    if (pref.sortIdx != null && ths[pref.sortIdx]) {
      applyTableSort(table, pref.sortIdx, pref.dir || 'asc', false);
    }
    applyTablePagination(table);
  });
}
