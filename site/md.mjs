/**
 * site/md.mjs — 面向仓库文档的最小 Markdown → HTML 渲染器（零依赖，仅用 JS 内置能力）。
 *
 * 覆盖 docs/ 与根目录文档实际用到的语法：
 *   - ATX 标题（# ~ ######，跳过一级标题，由页面模板负责文档标题）、水平线、段落（中文软换行智能拼接）
 *   - 围栏代码块（``` / ~~~，带语言 class）、引用块（可嵌套）、有序/无序列表（嵌套、续行、列表内代码块）
 *   - GFM 表格（对齐、单元格内行内代码、转义管道符 \|；表格外层包 .table-wrap 以支持横向滚动）
 *   - 行内：`code`、**粗体** / __粗体__、*斜体*、~~删除线~~、[链接](url)、![图片](url)、<https://…> 自动链接
 *
 * 有意不做：原始 HTML 透传（一律转义，避免文档成为注入入口）、脚注、定义列表、多行字符串。
 * 所有文本都先转义再拼接受控标签；链接协议白名单仅 http/https/mailto/tel/#。
 */

const CJK_IDEO = /[\u3400-\u9FFF\uF900-\uFAFF]/;
const CJK_PUNCT = /[\u3000-\u303F\uFF00-\uFF65]/;

export function escapeHtml(s) {
  return String(s).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
}

export function escapeAttr(s) {
  return escapeHtml(s).replace(/'/g, '&#39;');
}

function isBlank(line) {
  return /^\s*$/.test(line);
}

function isFenceOpen(line) {
  return /^ {0,3}(`{3,}|~{3,})/.test(line);
}

function isHr(line) {
  return /^ {0,3}([-*_])(?:\s*\1){2,}\s*$/.test(line);
}

function isHeading(line) {
  return /^ {0,3}(#{1,6})\s+/.test(line);
}

function isQuote(line) {
  return /^ {0,3}>/.test(line);
}

function listMatch(line) {
  return line.match(/^(\s*)([-*+]|\d+[.)])\s+(.*)$/);
}

function startsBlock(line, next) {
  return isFenceOpen(line) || isHr(line) || isHeading(line) || isQuote(line) || !!listMatch(line) || tableCols(line, next) > 0;
}

/** 列出标题/markdown 纯文本（用于 slug 与侧栏目录）。 */
function plainText(md) {
  return md
    .replace(/!\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/\[([^\]]+)\]\([^)]*\)/g, '$1')
    .replace(/`+/g, '')
    .replace(/[*_~]/g, '')
    .trim();
}

/** GitHub 风格标题锚点：保留 Unicode 字母数字、空格、连字符与下划线，其余去掉；空格转 -。 */
export function slugify(text) {
  return plainText(text)
    .toLowerCase()
    .replace(/[^\p{L}\p{N}\s_-]/gu, '')
    .trim()
    .replace(/\s+/g, '-');
}

function posixResolve(dir, rel) {
  const parts = dir ? dir.split('/').filter(Boolean) : [];
  for (const seg of rel.split('/')) {
    if (seg === '' || seg === '.') continue;
    if (seg === '..') parts.pop();
    else parts.push(seg);
  }
  return parts.join('/');
}

function relativeUrl(fromPage, toPath, hash) {
  const fromDir = fromPage.split('/').slice(0, -1);
  const toParts = toPath.split('/');
  let i = 0;
  while (i < fromDir.length && i < toParts.length - 1 && fromDir[i] === toParts[i]) i++;
  const up = '../'.repeat(fromDir.length - i);
  return up + toParts.slice(i).join('/') + (hash ? '#' + hash : '');
}

const GITHUB_BLOB = 'https://github.com/motao123/rollcall/blob/main/';
const GITHUB_RAW = 'https://raw.githubusercontent.com/motao123/rollcall/main/';

/** 把相对链接解析为站内页面、页内锚点或 GitHub 源文件链接；不安全的协议返回空串（渲染为纯文本）。 */
export function resolveHref(rawHref, ctx) {
  const href = String(rawHref || '').trim();
  if (!href) return '';
  if (href.startsWith('#')) return href;
  if (/^(https?:|mailto:|tel:)/i.test(href)) return href;
  // 其它协议（javascript: / data: / vbscript: 等）一律拒绝
  if (/^[a-z][a-z0-9+.-]*:/i.test(href)) return '';
  const hashIdx = href.indexOf('#');
  const hash = hashIdx >= 0 ? href.slice(hashIdx) : '';
  let pathPart = (hashIdx >= 0 ? href.slice(0, hashIdx) : href).split('?')[0];
  if (!pathPart) return hash || '#';
  const resolved = posixResolve(ctx.sourceDir, pathPart);
  if (ctx.linkMap && ctx.linkMap[resolved]) {
    return relativeUrl(ctx.pagePath, ctx.linkMap[resolved], hash);
  }
  return GITHUB_BLOB + resolved + hash;
}

function resolveImage(rawSrc, ctx) {
  const src = String(rawSrc || '').trim();
  if (!src) return '';
  if (/^(https?:)/i.test(src)) return src;
  if (/^[a-z][a-z0-9+.-]*:/i.test(src) || src.startsWith('//')) return '';
  if (ctx.imageMap && ctx.imageMap[posixResolve(ctx.sourceDir, src)]) {
    return relativeUrl(ctx.pagePath, ctx.imageMap[posixResolve(ctx.sourceDir, src)], '');
  }
  return GITHUB_RAW + posixResolve(ctx.sourceDir, src);
}

/**
 * 行内渲染。token 存储与调用方共享，允许链接/粗体内部嵌套代码片段；
 * 顶层返回前循环还原 token，直到不再含占位符。
 */
function renderInline(raw, ctx, tokens, depth) {
  let s = String(raw);
  // 1) 行内代码：先抽出，避免其中的 * [ | 等被后续规则误伤
  s = s.replace(/(`+)([^`\n]*?)\1/g, (_, _ticks, code) => {
    const i = tokens.length;
    tokens.push('<code>' + escapeHtml(code.trim()) + '</code>');
    return '\u0000T' + i + '\u0000';
  });
  // 2) 图片（必须在链接之前，否则 ![alt](src) 会被当作链接）
  s = s.replace(/!\[([^\]]*)\]\(\s*([^)\s]+)(?:\s+["'][^"']*["'])?\s*\)/g, (m, alt, src) => {
    const u = resolveImage(src, ctx);
    if (!u) return alt;
    const i = tokens.length;
    tokens.push('<img src="' + escapeAttr(u) + '" alt="' + escapeAttr(alt) + '" loading="lazy">');
    return '\u0000T' + i + '\u0000';
  });
  // 3) 链接：标签递归渲染（共享 token 表）
  s = s.replace(/\[([^\]]+)\]\(\s*([^)\s]+)(?:\s+["'][^"']*["'])?\s*\)/g, (m, label, href) => {
    const u = resolveHref(href, ctx);
    const inner = renderInline(label, ctx, tokens, depth + 1);
    if (!u) return inner;
    const i = tokens.length;
    tokens.push('<a href="' + escapeAttr(u) + '"' + (/^https?:/i.test(u) ? ' rel="noopener"' : '') + '>' + inner + '</a>');
    return '\u0000T' + i + '\u0000';
  });
  // 4) 自动链接 <https://…> / <mailto:…>
  s = s.replace(/<((?:https?:\/\/|mailto:)[^>\s]+)>/g, (m, u) => {
    const i = tokens.length;
    tokens.push('<a href="' + escapeAttr(u) + '" rel="noopener">' + escapeHtml(u.replace(/^mailto:/, '')) + '</a>');
    return '\u0000T' + i + '\u0000';
  });
  // 5) 剩余文本转义后处理强调
  s = escapeHtml(s);
  s = s
    .replace(/\*\*([^\n*]+?)\*\*/g, '<strong>$1</strong>')
    .replace(/__([^\n_]+?)__/g, '<strong>$1</strong>')
    .replace(/~~([^\n~]+?)~~/g, '<del>$1</del>')
    .replace(/(^|[^\w*])\*([^*\n]+?)\*(?!\*)/g, '$1<em>$2</em>');
  if (depth === 0) {
    // 循环还原：链接标签里可能嵌套代码 token，后者在更深层才写入共享 token 表
    for (let guard = 0; guard < 8 && s.includes('\u0000T'); guard++) {
      s = s.replace(/\u0000T(\d+)\u0000/g, (m, n) => tokens[Number(n)] ?? '');
    }
  }
  return s;
}

/** 按未转义的 | 拆分表格行；忽略行内代码中的 |，支持 \| 转义。 */
function splitRow(line) {
  let s = line.trim();
  if (s.startsWith('|')) s = s.slice(1);
  if (s.endsWith('|') && !s.endsWith('\\|')) s = s.slice(0, -1);
  const cells = [];
  let cur = '';
  let inCode = 0;
  for (let i = 0; i < s.length; i++) {
    const c = s[i];
    if (c === '\\' && i + 1 < s.length && s[i + 1] === '|') {
      cur += '|';
      i++;
      continue;
    }
    if (c === '`') {
      let run = 1;
      while (s[i + run] === '`') run++;
      if (inCode === 0) inCode = run;
      else if (inCode === run) inCode = 0;
      cur += s.slice(i, i + run);
      i += run - 1;
      continue;
    }
    if (c === '|' && inCode === 0) {
      cells.push(cur.trim());
      cur = '';
      continue;
    }
    cur += c;
  }
  cells.push(cur.trim());
  return cells;
}

function tableCols(line, next) {
  if (line === undefined || next === undefined) return 0;
  if (!line.includes('|') || !next.includes('|')) return 0;
  const sep = next.trim();
  if (!/^\|?\s*:?-{1,}:?\s*(\|\s*:?-{1,}:?\s*)*\|?$/.test(sep)) return 0;
  const cols = splitRow(line).length;
  return cols > 0 && splitRow(next).length === cols ? cols : 0;
}

function joinSoftLines(parts) {
  let out = '';
  for (const part of parts) {
    const b = part.trim();
    if (!b) continue;
    if (!out) {
      out = b;
      continue;
    }
    const last = out[out.length - 1];
    const first = b[0];
    if (CJK_PUNCT.test(last) || CJK_PUNCT.test(first) || (CJK_IDEO.test(last) && CJK_IDEO.test(first))) {
      out += b;
    } else {
      out += ' ' + b;
    }
  }
  return out;
}

function renderTable(headerLine, sepLine, lines, start, ctx, tokens) {
  const header = splitRow(headerLine);
  const aligns = splitRow(sepLine).map((c) => {
    const l = c.startsWith(':');
    const r = c.endsWith(':');
    return l && r ? 'center' : r ? 'right' : l ? 'left' : '';
  });
  const cellHtml = (tag, text, idx) => {
    const a = aligns[idx] ? ` class="align-${aligns[idx]}"` : '';
    return `<${tag}${a}>${renderInline(text, ctx, tokens, 0)}</${tag}>`;
  };
  let html = '<div class="table-wrap"><table><thead><tr>' +
    header.map((h, idx) => cellHtml('th', h, idx)).join('') +
    '</tr></thead><tbody>';
  let i = start;
  while (i < lines.length) {
    const line = lines[i];
    if (isBlank(line) || !line.includes('|')) break;
    if (isFenceOpen(line) || isHeading(line) || isQuote(line)) break;
    let cells = splitRow(line);
    if (cells.length < header.length) cells = cells.concat(Array(header.length - cells.length).fill(''));
    if (cells.length > header.length) cells = cells.slice(0, header.length);
    html += '<tr>' + cells.map((c, idx) => cellHtml('td', c, idx)).join('') + '</tr>';
    i++;
  }
  html += '</tbody></table></div>';
  return { html, next: i };
}

function renderBlocks(lines, ctx, opts) {
  const inList = !!(opts && opts.inList);
  const collectToc = !!(opts && opts.collectToc);
  let html = '';
  let i = 0;
  while (i < lines.length) {
    const line = lines[i];
    if (isBlank(line)) {
      i++;
      continue;
    }

    // 围栏代码块
    const f = line.match(/^(\s*)(`{3,}|~{3,})\s*([\w+#.-]*)\s*$/);
    if (f && f[1].length <= 3) {
      const indent = f[1].length;
      const fence = f[2];
      const ch = fence[0];
      const lang = f[3] || '';
      const buf = [];
      i++;
      while (i < lines.length) {
        const close = lines[i].match(/^(\s*)(`{3,}|~{3,})\s*$/);
        if (close && close[2][0] === ch && close[2].length >= fence.length && close[1].length <= 3) {
          i++;
          break;
        }
        // 去掉与开围栏相同的缩进（列表内代码块常见 2 空格缩进）
        let l = lines[i];
        let strip = 0;
        while (strip < indent && l[strip] === ' ') strip++;
        buf.push(l.slice(strip));
        i++;
      }
      const cls = lang ? ` class="language-${escapeAttr(lang)}"` : '';
      html += `<pre><code${cls}>${escapeHtml(buf.join('\n'))}</code></pre>`;
      continue;
    }

    // 标题：一级标题由页面模板承担，这里跳过
    const hm = line.match(/^ {0,3}(#{1,6})\s+(.*?)\s*#*\s*$/);
    if (hm) {
      const level = hm[1].length;
      i++;
      if (level === 1) continue;
      const rawText = hm[2];
      const tokens = [];
      const inner = renderInline(rawText, ctx, tokens, 0);
      const base = slugify(rawText) || 'section';
      const n = ctx.slugCounts.get(base) || 0;
      ctx.slugCounts.set(base, n + 1);
      const id = n === 0 ? base : `${base}-${n}`;
      const tag = `h${Math.min(level, 6)}`;
      if (collectToc && level <= 3) ctx.toc.push({ level, id, text: plainText(rawText) });
      html += `<${tag} id="${escapeAttr(id)}" class="anchor-target">${inner}</${tag}>`;
      continue;
    }

    if (isHr(line)) {
      html += '<hr>';
      i++;
      continue;
    }

    // 引用块（连续 > 行，递归解析内部块）
    if (isQuote(line)) {
      const buf = [];
      while (i < lines.length && isQuote(lines[i])) {
        buf.push(lines[i].replace(/^ {0,3}> ?/, ''));
        i++;
      }
      const inner = renderBlocks(buf, ctx, { inList, collectToc: false });
      html += `<blockquote>${inner}</blockquote>`;
      continue;
    }

    // 表格
    const cols = tableCols(line, lines[i + 1]);
    if (cols > 0) {
      const t = renderTable(line, lines[i + 1], lines, i + 2, ctx, []);
      html += t.html;
      i = t.next;
      continue;
    }

    // 列表
    const lm = listMatch(line);
    if (lm && lm[1].length <= 3) {
      const l = parseList(lines, i, ctx, collectToc);
      html += l.html;
      i = l.next;
      continue;
    }

    // 段落：连续非块起始行
    const para = [line];
    i++;
    while (i < lines.length) {
      const l = lines[i];
      if (isBlank(l)) break;
      if (isFenceOpen(l) || isHeading(l) || isHr(l) || isQuote(l)) break;
      const m = listMatch(l);
      if (m && m[1].length <= 3) break;
      if (tableCols(l, lines[i + 1]) > 0) break;
      para.push(l);
      i++;
    }
    const text = joinSoftLines(para);
    const rendered = renderInline(text, ctx, [], 0);
    // 紧凑列表项里的首段不加 <p> 外边距由 CSS 控制；这里统一输出 <p> 保持语义
    html += `<p>${rendered}</p>`;
  }
  return html;
}

function parseList(lines, start, ctx, collectToc) {
  const first = listMatch(lines[start]);
  const mIndent = first[1].length;
  const ordered = /^\d/.test(first[2]);
  const startNum = ordered ? parseInt(first[2], 10) : 1;
  const items = [];
  let cur = null;
  let i = start;
  while (i < lines.length) {
    const line = lines[i];
    if (isBlank(line)) {
      let j = i + 1;
      while (j < lines.length && isBlank(lines[j])) j++;
      if (j >= lines.length) break;
      const nxt = lines[j];
      const nm = listMatch(nxt);
      const nIndent = nxt.match(/^\s*/)[0].length;
      const continues = (nm && nm[1].length === mIndent && /^\d/.test(nm[2]) === ordered) || nIndent > mIndent;
      if (continues) {
        if (cur) cur.lines.push('');
        i = j;
        continue;
      }
      break;
    }
    const m = listMatch(line);
    const indent = line.match(/^\s*/)[0].length;
    if (m && m[1].length === mIndent && /^\d/.test(m[2]) === ordered) {
      if (cur) items.push(cur);
      cur = { lines: [m[3]] };
      i++;
      continue;
    }
    if (m && m[1].length < mIndent) break;
    if (indent > mIndent && cur) {
      // 续行：去掉与当前层级对应的缩进，让嵌套列表/代码块回到行首可被递归解析
      const base = mIndent + 2;
      const stripped = line.slice(Math.min(indent, base));
      cur.lines.push(stripped);
      i++;
      continue;
    }
    if (cur) {
      // 惰性续行（未缩进的同一段落）
      if (startsBlock(line, lines[i + 1])) break;
      cur.lines.push(line.trim());
      i++;
      continue;
    }
    break;
  }
  if (cur) items.push(cur);
  const tag = ordered ? 'ol' : 'ul';
  const attr = ordered && startNum !== 1 ? ` start="${startNum}"` : '';
  const inner = items
    .map((it) => `<li>${renderBlocks(it.lines, ctx, { inList: true, collectToc: false })}</li>`)
    .join('');
  return { html: `<${tag}${attr}>${inner}</${tag}>`, next: i };
}

/**
 * 渲染整篇 Markdown。
 * @param {string} src 源文本
 * @param {{sourceRel?: string, pagePath?: string, linkMap?: Record<string,string>, imageMap?: Record<string,string>}} opts
 * @returns {{html: string, toc: Array<{level:number,id:string,text:string}>}}
 */
export function renderMarkdown(src, opts = {}) {
  const sourceRel = opts.sourceRel || '';
  const sourceDir = sourceRel.includes('/') ? sourceRel.slice(0, sourceRel.lastIndexOf('/')) : '';
  const ctx = {
    sourceDir,
    pagePath: opts.pagePath || 'index.html',
    linkMap: opts.linkMap || {},
    imageMap: opts.imageMap || {},
    slugCounts: new Map(),
    toc: [],
  };
  const lines = String(src)
    .replace(/^\uFEFF/, '')
    .replace(/\r\n?/g, '\n')
    .split('\n');
  const html = renderBlocks(lines, ctx, { collectToc: true });
  return { html, toc: ctx.toc };
}
