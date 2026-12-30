#!/usr/bin/env node
/**
 * site/build.mjs — 生成 GitHub Pages 静态文档站（零依赖，仅用 Node 内置模块）。
 *
 * 用法：
 *   node site/build.mjs --spec /tmp/openapi.json     # 推荐：把运行时 OpenAPI 固化进 API 参考页
 *   node site/build.mjs                              # 无 spec：API 页显示「尚未生成」提示
 *
 * 产物在 site/dist/（已 gitignore）：
 *   index.html、en/index.html、api.html、
 *   docs/<id>.html（由仓库 Markdown 渲染：功能手册 / 架构 / 运维 / 主题 / 发版清单 / 对比 / 贡献 / 安全）、
 *   assets/*、assets/screenshots/*、assets/openapi.js
 *
 * 为什么把规范写成 openapi.js 而不是 fetch('openapi.json')：
 * 生成的站点既部署在 GitHub Pages 子路径下，也会被本地 file:// 直接打开；
 * 脚本注入 window.__ROLLCALL_OPENAPI__ 在两种场景都能工作，不依赖 HTTP 服务或 CORS。
 */
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { renderMarkdown, escapeHtml, escapeAttr } from './md.mjs';

const HERE = path.dirname(fileURLToPath(import.meta.url));
const ROOT = path.resolve(HERE, '..');
const OUT = path.join(HERE, 'dist');
const REPO = 'https://github.com/motao123/rollcall/blob/main/';

// 由仓库 Markdown 渲染的文档页（顺序即侧栏顺序）
const DOCS = [
  { id: 'manual', src: 'docs/manual.md', out: 'docs/manual.html', title: '功能手册' },
  { id: 'architecture', src: 'docs/architecture.md', out: 'docs/architecture.html', title: '架构说明' },
  { id: 'operations', src: 'docs/operations.md', out: 'docs/operations.html', title: '运维手册' },
  { id: 'themes', src: 'docs/themes.md', out: 'docs/themes.html', title: '主题包开发' },
  { id: 'release-checklist', src: 'docs/release-checklist.md', out: 'docs/release-checklist.html', title: '发版验收清单' },
  { id: 'comparison', src: 'docs/comparison-2026-12-30.md', out: 'docs/comparison.html', title: '同类项目对比' },
  { id: 'contributing', src: 'CONTRIBUTING.md', out: 'docs/contributing.html', title: '贡献指南' },
  { id: 'security', src: 'SECURITY.md', out: 'docs/security.html', title: '安全策略' },
];
// 文档内相对链接 → 站内页面；未登记的相对路径回退到 GitHub 源文件
const LINK_MAP = Object.fromEntries(DOCS.map((d) => [d.src, d.out]));
// 文档内相对图片 → 站点截图目录
const imageMap = {};
for (const name of fs.existsSync(path.join(ROOT, 'docs', 'screenshots')) ? fs.readdirSync(path.join(ROOT, 'docs', 'screenshots')) : []) {
  if (name.endsWith('.png')) imageMap['docs/screenshots/' + name] = 'assets/screenshots/' + name;
}

function argValue(name) {
  const i = process.argv.indexOf(name);
  if (i >= 0 && i + 1 < process.argv.length) return process.argv[i + 1];
  const eq = process.argv.find((a) => a.startsWith(name + '='));
  return eq ? eq.slice(name.length + 1) : '';
}

function copyFile(from, to) {
  fs.mkdirSync(path.dirname(to), { recursive: true });
  fs.copyFileSync(from, to);
}

function copyDir(from, to, filter) {
  if (!fs.existsSync(from)) return 0;
  let n = 0;
  fs.mkdirSync(to, { recursive: true });
  for (const entry of fs.readdirSync(from, { withFileTypes: true })) {
    const src = path.join(from, entry.name);
    const dst = path.join(to, entry.name);
    if (entry.isDirectory()) {
      n += copyDir(src, dst, filter);
    } else if (!filter || filter(entry.name)) {
      fs.copyFileSync(src, dst);
      n++;
    }
  }
  return n;
}

function docShell(doc, bodyHtml, toc) {
  const navLinks = DOCS.map((d) => {
    const active = d.id === doc.id ? ' class="active"' : '';
    return `<li><a href="${d.id}.html"${active}>${escapeHtml(d.title)}</a></li>`;
  }).join('\n        ');
  const tocHtml = toc.length
    ? `<p class="side-title">本页目录</p>
      <ul class="side-toc">
        ${toc.map((t) => `<li class="lvl${t.level}"><a href="#${escapeAttr(t.id)}">${escapeHtml(t.text)}</a></li>`).join('\n        ')}
      </ul>`
    : '';
  return `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="UTF-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="color-scheme" content="light dark">
<title>${escapeHtml(doc.title)} — Rollcall 文档</title>
<meta name="description" content="Rollcall 文档：${escapeAttr(doc.title)}。Agent 只读、默认构建零第三方依赖的自托管机群监控平台。">
<link rel="canonical" href="https://motao123.github.io/rollcall/${doc.out}">
<meta property="og:type" content="article">
<meta property="og:title" content="${escapeAttr(doc.title)} — Rollcall 文档">
<meta property="og:description" content="Rollcall 文档：${escapeAttr(doc.title)}。Agent 只读、默认构建零第三方依赖的自托管机群监控平台。">
<meta property="og:url" content="https://motao123.github.io/rollcall/${doc.out}">
<meta property="og:image" content="https://motao123.github.io/rollcall/assets/screenshots/overview.png">
<meta name="twitter:card" content="summary_large_image">
<link rel="icon" href="data:image/svg+xml,<svg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 32 32'><rect width='32' height='32' rx='8' fill='%232f5d8a'/><path d='M8 20l5-7 4 5 3-4 4 6' stroke='white' stroke-width='2.2' fill='none' stroke-linecap='round' stroke-linejoin='round'/></svg>">
<link rel="stylesheet" href="../assets/site.css">
</head>
<body>

<header class="topbar">
  <div class="topbar-inner">
    <a class="brand" href="../index.html" aria-label="Rollcall 首页">
      <span class="brand-mark" aria-hidden="true">
        <svg viewBox="0 0 24 24" fill="none" stroke="#fff" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round"><path d="M3 15l4-6 3.5 4.5L14 9l7 8"/></svg>
      </span>
      Rollcall
    </a>
    <nav class="topnav" aria-label="主导航">
      <a href="../index.html">概览</a>
      <a href="../index.html#features">功能</a>
      <a href="../index.html#quickstart">快速开始</a>
      <a href="../index.html#docs" aria-current="page">文档</a>
      <a href="../api.html">API 参考</a>
      <a href="../en/index.html">English</a>
      <a class="nav-cta" href="https://github.com/motao123/rollcall">GitHub</a>
    </nav>
  </div>
</header>

<div class="docs-shell">

  <nav class="side-nav" aria-label="文档导航">
    <p class="side-title">文档</p>
    <ul>
      <li><a href="../index.html">文档首页</a></li>
      ${navLinks}
      <li><a href="../api.html">API 参考</a></li>
    </ul>
    ${tocHtml}
  </nav>

  <main class="content">
    <p class="eyebrow">文档</p>
    <h1>${escapeHtml(doc.title)}</h1>
    <p class="doc-meta">源文件：<a href="${REPO}${doc.src}" rel="noopener">${escapeHtml(doc.src)}</a> · 随仓库代码一起更新</p>
    <article class="doc-body">
${bodyHtml}
    </article>
  </main>

</div>

<footer class="footer">
  <div class="footer-inner">
    <span>Rollcall · MIT License</span>
    <nav aria-label="页脚链接">
      <a href="../index.html">文档首页</a>
      <a href="https://github.com/motao123/rollcall">GitHub</a>
      <a href="https://github.com/motao123/rollcall/issues">问题反馈</a>
    </nav>
  </div>
</footer>

</body>
</html>
`;
}

function buildDocs() {
  let n = 0;
  const stats = [];
  for (const doc of DOCS) {
    const srcPath = path.join(ROOT, doc.src);
    if (!fs.existsSync(srcPath)) continue;
    const md = fs.readFileSync(srcPath, 'utf8');
    const { html, toc } = renderMarkdown(md, { sourceRel: doc.src, pagePath: doc.out, linkMap: LINK_MAP, imageMap });
    const outPath = path.join(OUT, doc.out);
    fs.mkdirSync(path.dirname(outPath), { recursive: true });
    fs.writeFileSync(outPath, docShell(doc, html, toc), 'utf8');
    n++;
    stats.push(`${doc.id}(${toc.length} headings)`);
  }
  return { n, stats };
}

function main() {
  fs.rmSync(OUT, { recursive: true, force: true });
  fs.mkdirSync(OUT, { recursive: true });

  // 页面与静态资源
  // 官方主题市场注册表（v1.73.0）：与 rollcall-theme search/install 默认地址对应。
  const themeIndex = path.join(ROOT, 'themes', 'index.json');
  if (fs.existsSync(themeIndex)) {
    fs.mkdirSync(path.join(OUT, 'themes'), { recursive: true });
    copyFile(themeIndex, path.join(OUT, 'themes', 'index.json'));
  }
  copyFile(path.join(HERE, 'index.html'), path.join(OUT, 'index.html'));
  copyFile(path.join(HERE, 'api.html'), path.join(OUT, 'api.html'));
  copyFile(path.join(HERE, 'en', 'index.html'), path.join(OUT, 'en', 'index.html'));
  for (const name of ['robots.txt', 'sitemap.xml']) {
    const p = path.join(HERE, name);
    if (fs.existsSync(p)) copyFile(p, path.join(OUT, name));
  }
  copyDir(path.join(HERE, 'assets'), path.join(OUT, 'assets'), (name) => name !== 'openapi.js' && !name.startsWith('.'));
  const shots = copyDir(path.join(ROOT, 'docs', 'screenshots'), path.join(OUT, 'assets', 'screenshots'), (name) => name.endsWith('.png'));

  // 由 Markdown 渲染的文档页
  const docs = buildDocs();

  // OpenAPI 描述：由 CI 或本地先启动 demo 服务后 curl /api/v1/openapi.json 得到
  const specPath = argValue('--spec') || process.env.ROLLCALL_OPENAPI_SPEC || '';
  let specInfo = '未提供 --spec（API 参考页会显示提示）';
  let specJs = 'window.__ROLLCALL_OPENAPI__ = null;\n';
  if (specPath) {
    const raw = fs.readFileSync(specPath, 'utf8');
    const spec = JSON.parse(raw);
    if (!spec || typeof spec !== 'object' || !spec.openapi || !spec.paths) {
      throw new Error(`不是合法的 OpenAPI 描述：${specPath}`);
    }
    specJs = 'window.__ROLLCALL_OPENAPI__ = ' + JSON.stringify(spec) + ';\n';
    const ops = Object.values(spec.paths).reduce((n, item) => n + Object.keys(item).length, 0);
    specInfo = `OpenAPI ${spec.openapi} · ${spec.info?.title || ''} ${spec.info?.version || ''} · ${Object.keys(spec.paths).length} 个路径 / ${ops} 个操作`;
  }
  fs.writeFileSync(path.join(OUT, 'assets', 'openapi.js'), specJs, 'utf8');

  console.log('文档站构建完成 →', path.relative(ROOT, OUT));
  console.log('  截图文件:', shots);
  console.log('  Markdown 文档页:', docs.n, docs.stats.join(', '));
  console.log('  API 描述:', specInfo);
}

main();
