// 管理台前端（零构建链原生 JS）的 TypeScript 增量类型补充（tsc --checkJs，v1.73.0）。
// 这里只声明浏览器内置类型在 JS 用法里缺失/过窄的成员，让 checkJs 能聚焦真实错误；
// 业务数据结构仍通过 JSDoc 与运行时守卫保证，不追求完整 .ts 重写。
interface Error {
  status?: number;
  code?: string;
}
interface Window {
  __rcClientErrors?: any;
  __closeStream?: () => void;
  __renderTimer?: number;
  __rcTestHooks?: any;
  __ensureStream?: any;
  __tickLive?: any;
}
interface EventTarget {
  closest?: (selector: string) => Element | null;
  tagName?: string;
  elements?: HTMLFormControlsCollection & Record<string, HTMLInputElement>;
  value?: any;
  id?: string;
  blur?: () => void;
  focus?: () => void;
  isContentEditable?: boolean;
}
interface Element {
  value?: any;
  checked?: boolean;
  disabled?: boolean;
  selected?: boolean;
  selectedOptions?: HTMLOptionsCollection;
  options?: HTMLOptionsCollection;
  files?: FileList | null;
  onclick?: ((ev: any) => any) | null;
  onsubmit?: ((ev: any) => any) | null;
  oninput?: ((ev: any) => any) | null;
  onchange?: ((ev: any) => any) | null;
  onkeydown?: ((ev: any) => any) | null;
  onblur?: ((ev: any) => any) | null;
  onfocus?: ((ev: any) => any) | null;
  onerror?: ((ev: any) => any) | null;
  offsetWidth?: number;
  offsetHeight?: number;
  scrollHeight?: number;
  scrollTop?: number;
  focus?: () => void;
  blur?: () => void;
  click?: () => void;
  select?: () => void;
  closest?: (selector: string) => Element | null;
  _chartIdx?: number;
  dataset?: DOMStringMap;
  style?: CSSStyleDeclaration;
  hidden?: boolean;
  willValidate?: boolean;
  checkValidity?: () => boolean;
  min?: string;
  max?: string;
  step?: string;
  scrollIntoView?: (opts?: any) => void;
  type?: string;
  href?: string;
  id?: string;
  placeholder?: string;
  isContentEditable?: boolean;
}
interface Credential {
  response?: any;
}
interface HTMLFormElement {
  elements?: HTMLFormControlsCollection & Record<string, HTMLInputElement>;
}
interface HTMLElement {
  showModal?: () => void;
  close?: () => void;
}
