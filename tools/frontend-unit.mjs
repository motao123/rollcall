#!/usr/bin/env node
// 前端纯逻辑单测 + 文档一致性护栏（零依赖，node tools/frontend-unit.mjs）。
//
// 为什么需要：
//   - status-ui.js（公开页自研运行时）与 ep-shim.js 是纯 JS，没有构建链，
//     行为一直只靠真实浏览器 ui-check 间接覆盖；本脚本用 node:vm 直接加载
//     两个文件，锁住响应式、vnode、组件属性转发与按钮 link 语义等纯逻辑。
//   - 文档里的数字（断言条数、版本号、Go 版本）曾多次与代码脱节
//     （architecture 写 31 条断言实际 34、README 仍写 Go >= 1.24）。
//     这里把「文档数字 == 代码事实」做成机器校验。
import vm from 'node:vm';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));
const root = path.resolve(here, '..');
const dist = path.join(root, 'internal', 'web', 'dist');

let pass = 0;
let fail = 0;
function ok(name, cond, detail = '') {
  if (cond) {
    pass++;
    console.log('  ✓ ' + name);
  } else {
    fail++;
    console.error('  ✗ ' + name + (detail ? ' — ' + detail : ''));
  }
}

/* ---------------- 1. 加载公开页运行时与组件垫片 ---------------- */

function loadRuntime() {
  const sandbox = { console, setTimeout, clearTimeout, Promise, queueMicrotask };
  sandbox.window = sandbox;
  sandbox.globalThis = sandbox;
  vm.createContext(sandbox);
  for (const name of ['status-ui.js', 'ep-shim.js']) {
    const src = fs.readFileSync(path.join(dist, name), 'utf8');
    vm.runInContext(src, sandbox, { filename: name });
  }
  return {
    UI: vm.runInContext('window.RollcallUI', sandbox),
    EP: vm.runInContext('window.ElementPlus', sandbox),
    run: (code) => vm.runInContext(code, sandbox),
  };
}

const tick = () => new Promise((resolve) => setTimeout(resolve, 0));

async function testRuntime() {
  const { UI, EP } = loadRuntime();
  ok('status-ui 导出 RollcallUI 五个 API', !!UI && typeof UI.h === 'function' && typeof UI.reactive === 'function' &&
    typeof UI.computed === 'function' && typeof UI.watchEffect === 'function' && typeof UI.createApp === 'function');
  ok('ep-shim 导出 ElementPlus 组件表', !!EP && typeof EP.ElCard === 'function' && typeof EP.ElButton === 'function' &&
    typeof EP.ElTag === 'function' && typeof EP.ElInput === 'function' && typeof EP.ElRadioGroup === 'function');

  // reactive 深层追踪 + computed 按需 + watchEffect 微任务合并
  const state = UI.reactive({ n: 1, nested: { v: 2 }, tags: ['a'], flag: false });
  let runs = 0;
  let seen = '';
  const sum = UI.computed(() => state.n + state.nested.v);
  const stop = UI.watchEffect(() => {
    runs++;
    seen = sum.value + ':' + state.tags.join(',');
  });
  ok('watchEffect 首次同步执行', runs === 1 && seen === '3:a', `runs=${runs} seen=${seen}`);

  state.n = 10;
  state.nested.v = 20;
  state.tags.push('b');
  await tick();
  await tick();
  ok('多个同步变更合并为一次微任务重跑', runs === 2, `runs=${runs}`);
  ok('computed 依赖更新后读到新值', seen === '30:a,b', `seen=${seen}`);

  delete state.nested.v;
  await tick();
  await tick();
  // 删除嵌套属性后 computed 读到 undefined（10 + undefined = NaN），但依赖确实被触发重跑
  ok('deleteProperty 触发依赖更新', runs === 3 && seen === 'NaN:a,b', `runs=${runs} seen=${seen}`);

  stop();
  state.n = 99;
  await tick();
  await tick();
  ok('stop() 之后不再重跑', runs === 3, `runs=${runs}`);

  // h()：原生元素 vnode 规整
  const v = UI.h('div', { class: 'box', 'data-x': '1' }, ['a', 2, null, false, UI.h('span', {}, 'inner')]);
  ok('h() 生成元素 vnode 并规整子节点', v.__vnode === 1 && v.kind === 'elem' && v.tag === 'div' &&
    v.children.map((c) => c.kind).join(',') === 'text,text,comment,comment,elem' &&
    v.children[0].text === 'a' && v.children[1].text === '2' && v.children[4].tag === 'span');

  // h()：innerHTML 模式忽略 children
  const hh = UI.h('div', { innerHTML: '<b>x</b>' }, 'ignored');
  ok('h() 带 innerHTML 时 children 为空', hh.props.innerHTML === '<b>x</b>' && hh.children.length === 0);

  // h()：组件为纯函数并接收 slots
  let captured = null;
  const comp = (props, ctx) => {
    captured = { props, keys: Object.keys(ctx.slots), hasAttrs: ctx.attrs === props };
    return UI.h('em', {}, ctx.slots.default());
  };
  UI.h(comp, { a: 1 }, { default: () => ['hi', UI.h('i', {}, '!')], header: () => 'H' });
  ok('h() 组件纯函数：slots 包装为非函数时不误当 slots', !!captured && !captured.keys.includes('__vnode'));
  // 刚才 children 不是纯 slots 对象（数组），应只有 default；再测对象 slots：
  const cv2 = UI.h(comp, {}, { default: () => ['x'], header: () => 'H' });
  ok('h() 对象形式的具名 slots 被识别', captured.keys.sort().join(',') === 'default,header' && cv2.tag === 'em');
  ok('h() 组件返回 null 时得到注释占位', UI.h(() => null, {}).kind === 'comment');

  // ep-shim：ElTag 样式类与默认插槽
  const tag = UI.h(EP.ElTag, { type: 'success', round: true }, { default: () => '正常' });
  ok('ElTag 生成 ep-tag--success 圆角标签', tag.tag === 'span' && /ep-tag ep-tag--success ep-tag--round/.test(tag.props.class) &&
    tag.children[0].text === '正常');

  // ep-shim：ElButton link 形态必须是 href="#" + preventDefault（禁止 javascript:）
  let clicked = 0;
  let prevented = 0;
  const btnV = UI.h(EP.ElButton, { link: true, onClick: () => { clicked++; } }, { default: () => '查看' });
  ok('ElButton link 用 href="#" 而非 javascript:', btnV.tag === 'a' && btnV.props.href === '#' &&
    btnV.props.type === null && !/javascript:/i.test(JSON.stringify(btnV.props)));
  btnV.props.onClick({ preventDefault() { prevented++; } });
  ok('ElButton link 点击时调用回调并阻止默认跳转', clicked === 1 && prevented === 1,
    `clicked=${clicked} prevented=${prevented}`);

  // ep-shim：ElCard 必须转发交互与无障碍属性（节点卡片依赖）
  const card = UI.h(EP.ElCard, {
    role: 'button', tabindex: 0, 'aria-label': '节点 香港', onClick: () => {}, onKeydown: () => {}, class: 'node-card',
  }, { default: () => 'body', header: () => 'head' });
  ok('ElCard 透传 role/tabindex/aria-label/onClick/onKeydown 与 header', card.tag === 'div' &&
    /ep-card node-card/.test(card.props.class) && card.props.role === 'button' && card.props.tabindex === 0 &&
    card.props['aria-label'] === '节点 香港' && typeof card.props.onClick === 'function' &&
    typeof card.props.onKeydown === 'function' && card.children.length === 2 &&
    card.children[0].props.class === 'ep-card__header');

  // ep-shim：ElAlert role=alert
  const alert = UI.h(EP.ElAlert, { type: 'warning', title: '注意' }, {});
  ok('ElAlert 带 role=alert 与类型类名', alert.props.role === 'alert' && /ep-alert--warning/.test(alert.props.class));
}

/* ---------------- 2. 跨界面主题一致性（管理台 / 公开状态页 / 监控面板） ---------------- */

function testThemeConsistency() {
  const tokens = fs.readFileSync(path.join(dist, 'tokens.css'), 'utf8');
  const css = fs.readFileSync(path.join(dist, 'style.css'), 'utf8');
  const statusCss = fs.readFileSync(path.join(dist, 'status.css'), 'utf8');
  const statusJs = fs.readFileSync(path.join(dist, 'status.js'), 'utf8');
  const statusBoot = fs.readFileSync(path.join(dist, 'status-boot.css'), 'utf8');
  const indexHtml = fs.readFileSync(path.join(dist, 'index.html'), 'utf8');
  const monitorSrc = fs.readFileSync(path.join(root, 'monitor-panel', 'index.html'), 'utf8');
  const monitorHtml = fs.readFileSync(path.join(dist, 'monitor.html'), 'utf8');
  const statusGo = fs.readFileSync(path.join(root, 'internal', 'web', 'statuspage.go'), 'utf8');

  // ---- 单一令牌源：tokens.css 定义唯一的色板与字体栈 ----
  const rootBlock = (tokens.match(/:root\s*\{([\s\S]*?)\n\}/) || [])[1] || '';
  const darkBlock = (tokens.match(/html\[data-theme="dark"\][^{]*\{([\s\S]*?)\n\}/) || [])[1] || '';
  const hexIn = (text, name) => {
    const m = text.match(new RegExp('--' + name + ':\\s*(#[0-9a-fA-F]{6})\\s*;'));
    return m ? m[1].toLowerCase() : '';
  };
  ok('tokens.css 定义浅色钢蓝强调色与三档中性底色',
    hexIn(rootBlock, 'rc-accent') === '#2f5d8a' && hexIn(rootBlock, 'rc-bg') === '#f5f6f8' &&
    hexIn(rootBlock, 'rc-panel') === '#ffffff' && /--rc-font-sans:/.test(rootBlock),
    `accent=${hexIn(rootBlock, 'rc-accent')} bg=${hexIn(rootBlock, 'rc-bg')}`);
  ok('tokens.css 定义深色强调色与管理台/公开页/监控页一致',
    hexIn(darkBlock, 'rc-accent') === '#6ea8d8' && hexIn(darkBlock, 'rc-bg') === '#0d1117' &&
    hexIn(darkBlock, 'rc-panel') === '#141a22',
    `accent=${hexIn(darkBlock, 'rc-accent')} bg=${hexIn(darkBlock, 'rc-bg')}`);

  // ---- 三端样式都引用令牌，不再各自硬编码色板 ----
  const uses = (text, alias, token) => new RegExp('--' + alias + ':\\s*var\\(--' + token + '\\)').test(text);
  ok('管理台 style.css 的中性色与强调色全部引用 --rc-* 令牌',
    uses(css, 'bg', 'rc-bg') && uses(css, 'panel', 'rc-panel') && uses(css, 'fg', 'rc-fg') &&
    uses(css, 'accent', 'rc-accent') && uses(css, 'warn', 'rc-warn') && uses(css, 'crit', 'rc-crit') &&
    !/:root\s*\{[\s\S]*?--bg:\s*#/.test(css),
    'style.css 根块仍存在硬编码色值');
  ok('公开页 status.css 引用 --rc-* 令牌',
    uses(statusCss, 'app-bg', 'rc-bg') && uses(statusCss, 'app-panel', 'rc-panel') &&
    uses(statusCss, 'app-fg', 'rc-fg') && uses(statusCss, 'app-accent', 'rc-accent') &&
    !/--app-bg:\s*#/.test(statusCss),
    'status.css 仍硬编码 --app-bg');
  ok('监控页 monitor-panel 源引用 --rc-* 令牌',
    uses(monitorSrc, 'bg', 'rc-bg') && uses(monitorSrc, 'accent', 'rc-accent') &&
    uses(monitorSrc, 'ok', 'rc-ok') && !/\n\s*--accent:\s*#/.test(monitorSrc),
    'monitor-panel/index.html 仍硬编码色板');

  // ---- 三端页面外壳都加载 tokens.css ----
  ok('三端 HTML 外壳都引入 tokens.css',
    indexHtml.includes('href="/tokens.css"') && statusGo.includes('href="/tokens.css"') &&
    monitorSrc.includes('tokens.css') && monitorHtml.includes('href="tokens.css"'),
    'index/status/monitor 未全部引入 tokens.css');

  // ---- 公开页脚本默认色与兜底色保持一致，不残留旧亮蓝 ----
  ok('公开页脚本默认色与令牌一致，且三端不再残留亮蓝 #2563eb',
    statusJs.includes("accent: '#2f5d8a'") && statusJs.includes("accentDark: '#6ea8d8'") &&
    statusJs.includes("'#8bbce5' : '#3d76ab'") &&
    !statusJs.includes('#2563eb') && !statusCss.includes('#2563eb') &&
    !monitorSrc.includes('#2563eb') && !tokens.includes('#2563eb') && !css.includes('#2563eb') &&
    statusBoot.includes('#f5f6f8'),
    '存在不一致的默认强调色或旧亮蓝');
}

/* ---------------- 2b. CSP 兼容的内联样式护栏 ----------------
   管理台 CSP 是 style-src 'self'，HTML 模板里的 style="..." 会被浏览器静默丢弃
   （不影响元素挂载，只丢样式，极易在评审外漏掉）。模板必须用 data-s="..."，
   由 app-core.js 的 applyDataStyles() 通过 CSSOM 写入；这里静态拦住回退。 */

function testCspSafeStyles() {
  const stripComments = (text) => text
    .replace(/\/\*[\s\S]*?\*\//g, '')
    .replace(/(^|[^:])\/\/.*$/gm, '$1');
  const files = [];
  for (const name of fs.readdirSync(dist)) {
    if (/\.(js|html)$/.test(name)) files.push({ label: name, text: fs.readFileSync(path.join(dist, name), 'utf8') });
  }
  for (const name of fs.readdirSync(path.join(root, 'internal', 'web'))) {
    // theme_gallery.go 的官方主题预览页使用独立 CSP（明确允许 inline style）；
    // 其余 Go 输出页面仍按 style-src 'self' 检查。
    if (name.endsWith('.go') && !name.endsWith('_test.go') && name !== 'theme_gallery.go') {
      files.push({ label: 'go/' + name, text: fs.readFileSync(path.join(root, 'internal', 'web', name), 'utf8') });
    }
  }
  const raw = [];
  for (const { label, text } of files) {
    const hits = [...stripComments(text).matchAll(/(?<![\w-])style\s*=\s*["']/g)];
    if (hits.length) raw.push(`${label}×${hits.length}`);
  }
  ok('模板不使用会被 CSP 拦截的内联 style 属性（统一 data-s + CSSOM）',
    raw.length === 0, raw.slice(0, 8).join(', '));
  const middleware = fs.readFileSync(path.join(root, 'internal', 'web', 'middleware.go'), 'utf8');
  ok('管理台 CSP 保持 style-src self（未用 unsafe-inline 掩盖内联样式问题）',
    /style-src 'self'/.test(middleware) && !/style-src 'self' 'unsafe-inline'/.test(middleware),
    'middleware.go 的 style-src 被放宽或移除');
}

/* ---------------- 3. 文档数字与代码事实保持一致 ---------------- */

function testDocsGuard() {
  const read = (rel) => fs.readFileSync(path.join(root, rel), 'utf8');

  // 断言条数：ui-check.mjs 中 sess.ok( 调用数 == 两处文档记载
  const uiCheck = read('tools/ui-check.mjs');
  const okCount = (uiCheck.match(/\bsess\.ok\(/g) || []).length;
  const arch = read('docs/architecture.md');
  const archM = arch.match(/共\s*(\d+)\s*条断言/);
  ok('architecture.md 断言条数与 ui-check.mjs 一致', !!archM && Number(archM[1]) === okCount,
    `文档=${archM ? archM[1] : '未记载'} 实际=${okCount}`);
  const checklist = read('docs/release-checklist.md');
  const clM = checklist.match(/共\s*(\d+)\s*条断言/);
  ok('release-checklist.md 断言条数与 ui-check.mjs 一致', !!clM && Number(clM[1]) === okCount,
    `文档=${clM ? clM[1] : '未记载'} 实际=${okCount}`);

  // 版本号：README 顶部 == CHANGELOG 最新条目标题
  const readme = read('README.md');
  const rm = readme.match(/当前版本\s*\*\*(v[\d.]+)\*\*/);
  const changelog = read('CHANGELOG.md');
  const cm = changelog.match(/^###\s+(v[\d.]+)/m);
  ok('README 版本号与 CHANGELOG 最新条目一致', !!rm && !!cm && rm[1] === cm[1],
    `README=${rm ? rm[1] : '未找到'} CHANGELOG=${cm ? cm[1] : '未找到'}`);

  // Go 版本：README 快速开始注释 == go.mod
  const goMod = read('go.mod');
  const gm = goMod.match(/^go\s+([\d.]+)/m);
  const rv = readme.match(/go version\s+#\s*确认\s*>=\s*([\d.]+)/);
  ok('README 的 Go 版本要求与 go.mod 一致', !!gm && !!rv && gm[1] === rv[1],
    `go.mod=${gm ? gm[1] : '?'} README=${rv ? rv[1] : '?'}`);
  const stale = readme.match(/Go\s*>=?\s*1\.24|go 1\.24\+/);
  ok('README 不再残留过时的 Go 1.24 要求', !stale, stale ? stale[0] : '');

  // 管理台为原生 ES 模块：index.html 只以 type="module" 加载入口 /app.js，
  // 其余 app-*.js 必须通过显式 import 接入（目录内不允许有孤儿模块），
  // 且所有相对 import 的目标文件真实存在（避免重命名后运行时 404）。
  const html = read('internal/web/dist/index.html');
  const moduleEntry = html.includes('<script type="module" src="/app.js"></script>');
  const classicLeft = /<script src="\/app[^"]*"><\/script>/.test(html);
  const onDisk = fs.readdirSync(dist).filter((f) => /^app.*\.js$/.test(f)).sort();
  const imported = new Set(['app.js']);
  const badImports = [];
  for (const f of onDisk) {
    const src = read('internal/web/dist/' + f);
    for (const m of src.matchAll(/from '\.\/(app[a-z0-9-]*\.js)'/g)) {
      imported.add(m[1]);
      if (!onDisk.includes(m[1])) badImports.push(f + ' -> ' + m[1]);
    }
    if (!src.includes('export ')) badImports.push(f + ' 缺少 export');
  }
  const orphans = onDisk.filter((f) => !imported.has(f));
  ok('index.html 仅以 type=module 加载入口 /app.js 且无经典脚本标签', moduleEntry && !classicLeft,
    `moduleEntry=${moduleEntry} classicLeft=${classicLeft}`);
  ok('管理台模块全部被 import 接入且导入目标存在', onDisk.length >= 13 && orphans.length === 0 && badImports.length === 0,
    `orphans=${orphans.join(',')} bad=${badImports.join(',')}`);

  // 模块契约：每条具名 import 都必须由目标模块 export（曾因顶层 const $$ 未被导出/导入而在首屏报 ReferenceError）；
  // 同时顶层声明跨模块不能重名（ES 模块各有作用域，重名说明模块职责重叠或文件被复制粘贴）。
  const exportsOf = {};
  const topDecls = new Map();
  const dupDecls = [];
  for (const f of onDisk) {
    const src = read('internal/web/dist/' + f);
    const ex = new Set();
    for (const m of src.matchAll(/^export (?:async )?function ([A-Za-z0-9_$]+)\s*\(/gm)) ex.add(m[1]);
    for (const m of src.matchAll(/^export (?:const|let|var) ([A-Za-z0-9_$]+)(?![A-Za-z0-9_$])/gm)) ex.add(m[1]);
    for (const m of src.matchAll(/^export class ([A-Za-z0-9_$]+)(?![A-Za-z0-9_$])/gm)) ex.add(m[1]);
    exportsOf[f] = ex;
    for (const m of src.matchAll(/^(?:export\s+)?(?:(?:async\s+)?function\s+([A-Za-z0-9_$]+)\s*\(|(?:const|let|var)\s+([A-Za-z0-9_$]+)(?![A-Za-z0-9_$])|class\s+([A-Za-z0-9_$]+)(?![A-Za-z0-9_$]))/gm)) {
      const nm = m[1] || m[2] || m[3];
      if (topDecls.has(nm)) dupDecls.push(`${nm}(${topDecls.get(nm)}+${f})`);
      else topDecls.set(nm, f);
    }
  }
  const badNames = [];
  for (const f of onDisk) {
    const src = read('internal/web/dist/' + f);
    for (const m of src.matchAll(/^import \{ ([^}]+) \} from '\.\/(app[a-z0-9-]*\.js)';$/gm)) {
      const tgt = m[2];
      if (!exportsOf[tgt]) { badNames.push(`${f} -> ${tgt} 模块不存在`); continue; }
      for (const nm of m[1].split(',').map((x) => x.trim())) {
        if (!exportsOf[tgt].has(nm)) badNames.push(`${f} 导入 ${nm} 未由 ${tgt} 导出`);
      }
    }
  }
  ok('所有具名 import 都由目标模块 export（无悬空符号）', badNames.length === 0, badNames.slice(0, 5).join('; '));
  ok('管理台顶层声明跨模块无重名', topDecls.size >= 200 && dupDecls.length === 0,
    `decls=${topDecls.size} dups=${dupDecls.slice(0, 5).join(',')}`);
  // 符号卫生：导入的每个名字都要在本模块体内被引用（去掉 import 行后按词边界匹配），
  // 导出的每个名字都要被某个模块 import —— 拆分后的空导入 / 僵尸导出是纯噪声，
  // 运行期也不会报错，只能在静态护栏里拦。
  const importedSymbols = new Set();
  const unusedImports = [];
  const deadExports = [];
  for (const f of onDisk) {
    const src = read('internal/web/dist/' + f);
    const lines = src.split('\n');
    const body = lines.filter((l) => !/^import \{ .* \} from '\.\/app[a-z0-9-]*\.js';$/.test(l)).join('\n');
    for (const m of src.matchAll(/^import \{ ([^}]+) \} from '\.\/(app[a-z0-9-]*\.js)';$/gm)) {
      const tgt = m[2];
      for (const nm of m[1].split(',').map((x) => x.trim())) {
        importedSymbols.add(tgt + '#' + nm);
        const re = new RegExp('(^|[^A-Za-z0-9_$.])' + nm.replace(/\$/g, '\\$') + '([^A-Za-z0-9_$]|$)', 'm');
        if (!re.test(body)) unusedImports.push(`${f}:${nm}<-${tgt}`);
      }
    }
  }
  for (const f of onDisk) {
    for (const nm of exportsOf[f]) if (!importedSymbols.has(f + '#' + nm)) deadExports.push(`${f}:${nm}`);
  }
  ok('管理台没有未使用的 import（每个导入都在模块体内被引用）', unusedImports.length === 0, unusedImports.slice(0, 6).join(', '));
  ok('管理台没有被引用不到的死 export', deadExports.length === 0, deadExports.slice(0, 6).join(', '));
}

/* ---------------- 公开页多语言词典护栏 ---------------- */

// 公开状态页（status.js）与监控页（monitor.js）的英文翻译都靠 i18n.js 的 EN 词典按中文原文查表：
// 漏一条只会静默回退成中文（不会报错），所以必须静态核对
// 「页面里出现的每个 tr()/trf() key 都有非空英文译文」与模板占位符一致。
function testStatusI18n() {
  const statusSrc = fs.readFileSync(path.join(dist, 'status.js'), 'utf8');
  const monitorSrc = fs.readFileSync(path.join(dist, 'monitor.js'), 'utf8');
  const i18nSrc = fs.readFileSync(path.join(dist, 'i18n.js'), 'utf8');
  const dict = {};
  for (const line of i18nSrc.split('\n')) {
    const m = /^\s*("(?:\\.|[^"\\])*")\s*:\s*("(?:\\.|[^"\\])*")\s*,?\s*$/.exec(line);
    if (m) dict[JSON.parse(m[1])] = JSON.parse(m[2]);
  }
  const keys = new Set();
  for (const m of statusSrc.matchAll(/(?<![A-Za-z0-9_$])tr\('((?:\\.|[^'\\])*)'\)/g)) keys.add(m[1]);
  for (const m of statusSrc.matchAll(/(?<![A-Za-z0-9_$])trf\('((?:\\.|[^'\\])*)'/g)) keys.add(m[1]);
  const monKeys = new Set();
  for (const m of monitorSrc.matchAll(/(?<![A-Za-z0-9_$])tr\("((?:\\.|[^"\\])*)"\)/g)) monKeys.add(JSON.parse('"' + m[1] + '"'));
  for (const m of monitorSrc.matchAll(/(?<![A-Za-z0-9_$])tr\('((?:\\.|[^'\\])*)'\)/g)) monKeys.add(m[1]);
  for (const k of monKeys) keys.add(k);
  const missing = [...keys].filter((k) => typeof dict[k] !== 'string' || dict[k] === '');
  ok('公开页（/status 与 /monitor）全部 tr()/trf() 文案都在英文词典中且译文非空',
    keys.size >= 350 && monKeys.size >= 140 && missing.length === 0,
    `keys=${keys.size} monitor=${monKeys.size} missing=${missing.slice(0, 5).join(' | ')}`);
  const badTpl = [];
  const cjkEn = [];
  for (const [k, v] of Object.entries(dict)) {
    if (/[\u4e00-\u9fff]/.test(v)) cjkEn.push(k);
    const sig = (t) => [...new Set([...t.matchAll(/\{(\w+)\}/g)].map((m) => m[1]))].sort().join(',');
    if (sig(k) !== sig(v)) badTpl.push(`${k}→${v}`);
  }
  ok('英文词典无中文残留且模板占位符与原文一致', Object.keys(dict).length >= 350 && cjkEn.length === 0 && badTpl.length === 0,
    `entries=${Object.keys(dict).length} cjk=${cjkEn.slice(0, 3).join(' | ')} tpl=${badTpl.slice(0, 3).join(' | ')}`);
}


/* ---------------- 管理台多语言词典与 HTML 片段安全护栏 ---------------- */

// v1.73.0 的英文词典由整段模板片段合成，曾把 id="restoreFile" 拆成
// id="restore File"、生成器还把词典放在初始化之后（英文模式 ReferenceError）。
// 这里锁定三条不变量：词典只收纯文本 key 且译文无中文/无属性片段；所有 tr()
// 的含标签片段经切分再拼接必须逐字节一致；所有文本节点 key 都有译文。
async function testAdminI18n() {
  const i18nPath = path.join(dist, 'app-i18n.js');
  const i18nSrc = fs.readFileSync(i18nPath, 'utf8');
  const m = i18nSrc.match(/const EN = \{\r?\n([\s\S]*?)\r?\n\};\r?\n/);
  const dict = {};
  let badLines = 0;
  if (m) {
    for (const line of m[1].split(/\r?\n/)) {
      const t = line.trim();
      if (!t) continue;
      let i = 1;
      while (i < t.length) {
        if (t[i] === '\\') { i += 2; continue; }
        if (t[i] === '"') break;
        i++;
      }
      try {
        const k = JSON.parse(t.slice(0, i + 1));
        const v = JSON.parse(t.slice(i + 1).replace(/^:\s*/, '').replace(/,$/, ''));
        dict[k] = v;
      } catch (_) { badLines++; }
    }
  }
  const n = Object.keys(dict).length;
  ok('管理台英文词典可完整解析', !!m && badLines === 0 && n >= 1900, `entries=${n} bad=${badLines}`);

  const CJK = /[\u4e00-\u9fff]/;
  const CJK_PUNCT = /[\u3000-\u303f\uff01-\uff5e]/;
  let htmlKeys = 0;
  let badVals = 0;
  for (const [k, v] of Object.entries(dict)) {
    if (/<\/?[A-Za-z]|="/.test(k)) htmlKeys++;
    if (!v || CJK.test(v) || CJK_PUNCT.test(v) || /(?:id|class|data-[\w-]+|placeholder|aria-label)="/.test(v) || /<\/?[A-Za-z][^>]*\s+[A-Za-z-]+="/.test(v)) badVals++;
  }
  ok('词典只含纯文本 key，译文无中文/无属性或标签改写',
    n >= 1900 && htmlKeys === 0 && badVals === 0, `htmlKeys=${htmlKeys} badVals=${badVals}`);

  const htmlMod = await import(pathToFileURL(path.join(dist, 'app-i18n-html.js')).href);
  const adminFiles = fs.readdirSync(dist).filter((f) => /^app.*\.js$/.test(f) && f !== 'app-i18n.js' && f !== 'app-i18n-html.js');
  let trCalls = 0;
  let htmlCalls = 0;
  let rtFail = 0;
  const missing = new Set();
  for (const f of adminFiles) {
    const src = fs.readFileSync(path.join(dist, f), 'utf8');
    for (const mm of src.matchAll(/(?<![A-Za-z0-9_$])tr\("((?:\\.|[^"\\])*)"\)/g)) {
      const val = JSON.parse('"' + mm[1] + '"');
      trCalls++;
      if (/[<>"]/.test(val)) {
        htmlCalls++;
        if (htmlMod.htmlTranslateParts(val).map(([, p]) => p).join('') !== val) rtFail++;
        for (const [kind, part] of htmlMod.htmlTranslateParts(val)) {
          if (kind !== 'text') continue;
          const t = part.trim();
          if (CJK.test(t) && !dict[t]) missing.add(t);
        }
      } else if (CJK.test(val) && !dict[val]) {
        missing.add(val);
      }
    }
  }
  ok('全部 tr() 含标签片段往返一致（标签与属性逐字节保留）',
    trCalls >= 1500 && htmlCalls >= 500 && rtFail === 0, `calls=${trCalls} html=${htmlCalls} fail=${rtFail}`);
  ok('全部 tr() 文本节点与纯文本 key 都有英文译文（100% 覆盖）',
    missing.size === 0, `missing=${missing.size} ${[...missing].slice(0, 5).join(' | ')}`);

  // 真实运行时行为：用 ?lang=en 导入 app-i18n.js（Node 下无 document，不触发外壳翻译）。
  globalThis.location = { search: '?lang=en' };
  globalThis.localStorage = { _v: {}, getItem(k) { return this._v[k] ?? null; }, setItem(k, v) { this._v[k] = String(v); } };
  const mod = await import(pathToFileURL(i18nPath).href + '?t=' + Date.now());
  const a = mod.tr('<div class="x" id="restoreFile">备份文件（.rcbk）</div>');
  const b = mod.tr('" aria-label="在本页显示节点 ');
  const c = mod.tr('未知文案XYZ');
  ok('tr() 只翻译文本节点，id/class 等属性原样保留',
    a === '<div class="x" id="restoreFile">Backup file (.rcbk)</div>', a);
  ok('tr() 翻译属性值片段且不破坏引号', b === '" aria-label="Show node on this page ', b);
  ok('tr() 未收录文案原样回退（不丢内容）', c === '未知文案XYZ', c);
}

/* ---------------- 主流程 ---------------- */

console.log('前端纯逻辑单测：');
await testRuntime();
console.log('跨界面主题一致性：');
testThemeConsistency();
console.log('CSP 内联样式护栏：');
testCspSafeStyles();
console.log('公开状态页多语言词典护栏：');
testStatusI18n();
console.log('管理台多语言词典与 HTML 片段安全护栏：');
await testAdminI18n();
console.log('文档一致性护栏：');
testDocsGuard();
console.log(`\n结果：${pass} 通过，${fail} 失败`);
if (fail > 0) process.exit(1);
