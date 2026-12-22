/* Rollcall 管理台多语言 HTML 片段切分器（纯函数，无 DOM 依赖）
 *
 * 管理台的模板字面量经 AST 自动包裹后，tr() 的实参可能是被 ${...} 表达式
 * 切开的 HTML 片段：一个片段可能从标签中间开始（前一个表达式位于属性值内）、
 * 在属性值中途结束，或同时包含文本与标签。本模块把片段切成 [kind, text]：
 *   - 'text'：标签之间的文本节点，或白名单属性（placeholder / title /
 *     aria-label / aria-roledescription）的值，可安全翻译；
 *   - 'raw' ：标签本身、属性名、非白名单属性值（id/class/data-* 等），
 *     逐字节保留，绝不经翻译。
 * 把这些片段按顺序拼接必须与输入逐字节相同（测试有不变量断言）。
 * 运行时（app-i18n.js）与词典提取脚本（.auth/extract_keys.mjs）共用同一实现。
 */

const TRANSLATABLE_ATTRS = new Set(['placeholder', 'title', 'aria-label', 'aria-roledescription']);

/**
 * @param {string} s
 * @returns {Array<[('text' | 'raw'), string]>}
 */
export function htmlTranslateParts(s) {
  /** @type {Array<[('text' | 'raw'), string]>} */
  const out = [];
  /** @param {('text' | 'raw')} kind @param {string} text */
  const push = (kind, text) => {
    if (text) out.push([kind, text]);
  };

  const n = s.length;
  let i = 0;
  /** @type {('text' | 'tag' | 'val' | 'valTail')} */
  let state = 'text';
  let buf = '';
  let tagBuf = '';
  let translatable = false;
  let quote = '"';

  const flushText = () => {
    if (buf) {
      push('text', buf);
      buf = '';
    }
  };
  const flushTag = () => {
    if (tagBuf) {
      push('raw', tagBuf);
      tagBuf = '';
    }
  };

  // ---- 推断片段起始状态（片段可能从标签 / 属性值中间开始）----
  const lt0 = s.indexOf('<');
  const gt0 = s.indexOf('>');
  if (n > 0 && s[0] === '>') {
    push('raw', '>');
    i = 1;
  } else if (n > 0 && s[0] === '"' && (s.indexOf('=') !== -1 || (gt0 !== -1 && (lt0 === -1 || gt0 < lt0)))) {
    // 开头的引号关闭前一个表达式所在的属性值，随后仍在标签内部
    i = 1;
    state = 'tag';
    tagBuf = '"';
  } else if (lt0 === -1 && gt0 === -1) {
    // 没有尖括号：可能是“文本 + 关闭引号 + 属性名=”，如 ` 的公开备注" data-note-node="`，
    // 或“属性片段”，如 ` title="p95 …"`（前一个表达式位于标签内）。
    const ss = s.replace(/^\s+/, '');
    const q = ss.search(/["']/);
    if (q > 0 && ss.slice(0, q).trim() !== '' && /^(?:\s*(?:>|[A-Za-z][A-Za-z0-9_-]*\s*=)|$)/.test(ss.slice(q + 1))) {
      state = 'valTail';
      translatable = true;
    } else if (/^[A-Za-z][A-Za-z0-9_-]*\s*=/.test(ss)) {
      state = 'tag';
    }
  } else if (gt0 !== -1 && (lt0 === -1 || gt0 < lt0)) {
    // 第一个 '>' 在第一个 '<' 之前：起始到 '>' 是前一个标签的尾巴
    const lead = s.slice(0, gt0);
    if (/["']/.test(lead)) {
      state = 'valTail';
      translatable = true;
    } else if (/=/.test(lead)) {
      state = 'tag';
      tagBuf = lead;
      i = gt0;
    }
  }

  for (; i < n; i++) {
    const c = s[i];
    if (state === 'text') {
      if (c === '<' && /[A-Za-z!/]/.test(s[i + 1] || '')) {
        flushText();
        state = 'tag';
        tagBuf = c;
      } else {
        buf += c;
      }
    } else if (state === 'valTail') {
      if (c === '"' || c === "'") {
        flushText();
        state = 'tag';
        tagBuf = c;
      } else {
        buf += c;
      }
    } else if (state === 'tag') {
      tagBuf += c;
      if (c === '>') {
        flushTag();
        state = 'text';
      } else if (c === '"' || c === "'") {
        const m = /([A-Za-z][A-Za-z0-9_-]*)\s*=\s*$/.exec(tagBuf.slice(0, -1));
        translatable = !!m && TRANSLATABLE_ATTRS.has(m[1].toLowerCase());
        quote = c;
        push('raw', tagBuf);
        tagBuf = '';
        state = 'val';
      }
    } else {
      // state === 'val'：属性值内部
      if (c === quote) {
        push(translatable ? 'text' : 'raw', buf);
        buf = '';
        tagBuf = c;
        state = 'tag';
      } else {
        buf += c;
      }
    }
  }
  if (state === 'val' || state === 'valTail') {
    push(state === 'val' && !translatable ? 'raw' : 'text', buf);
  } else {
    if (buf) push('text', buf);
    flushTag();
  }
  return out;
}

