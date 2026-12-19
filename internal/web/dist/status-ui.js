/* Rollcall 公开状态页轻量渲染运行时（v1.52.0 起替代 Vue 3 runtime）
 *
 * 只实现 status.js 与 ep-shim.js 实际用到的能力，零外部依赖：
 *   - 响应式：reactive（Proxy 深层追踪）、computed（按需求值）、watchEffect
 *   - 视图：h(type, props, children) 生成轻量 vnode；组件为纯函数，渲染时立即求值
 *   - 挂载：createApp(renderFn).mount(sel) —— 状态变化后微任务合并重绘，
 *           通过就地 patch 复用 DOM（保留输入框焦点与选区），不是整棵替换
 *
 * 为什么不用 Vue：公开页仅十几个组件，Vue runtime 111KB（gzip 42KB）；
 * 本文件 < 12KB。CSP 仍是 script-src 'self'，样式一律走 CSSOM（style 对象/字符串）
 * 或外部 CSS，不使用内联 style 属性。
 */
(function () {
  'use strict';

  /* ---------------- 响应式 ---------------- */

  var activeEffect = null;
  var effectStack = [];
  var targetMap = new WeakMap();
  var proxyMap = new WeakMap();

  function track(target, key) {
    if (!activeEffect) return;
    var depsMap = targetMap.get(target);
    if (!depsMap) targetMap.set(target, (depsMap = new Map()));
    var dep = depsMap.get(key);
    if (!dep) depsMap.set(key, (dep = new Set()));
    dep.add(activeEffect);
    activeEffect.deps.push(dep);
  }

  function trigger(target, key) {
    var depsMap = targetMap.get(target);
    if (!depsMap) return;
    var dep = depsMap.get(key);
    if (!dep) return;
    Array.from(dep).forEach(function (eff) {
      if (eff.scheduler) eff.scheduler();
      else queueJob(eff);
    });
  }

  var errorHandler = null;
  function reportError(err) {
    if (errorHandler) {
      try { errorHandler(err); return; } catch (e) { /* fallthrough */ }
    }
    setTimeout(function () { throw err; }, 0);
  }

  var queue = [];
  var queued = false;
  function queueJob(effect) {
    if (queue.indexOf(effect) < 0) queue.push(effect);
    if (!queued) {
      queued = true;
      Promise.resolve().then(flushJobs);
    }
  }
  function flushJobs() {
    queued = false;
    var jobs = queue.slice();
    queue.length = 0;
    for (var i = 0; i < jobs.length; i++) {
      try { jobs[i].run(); } catch (err) { reportError(err); }
    }
  }

  function cleanupEffect(effect) {
    for (var i = 0; i < effect.deps.length; i++) effect.deps[i].delete(effect);
    effect.deps.length = 0;
  }

  function createEffect(fn) {
    var effect = { deps: [], fn: fn, scheduler: null };
    effect.run = function () {
      cleanupEffect(effect);
      var prev = activeEffect;
      activeEffect = effect;
      effectStack.push(effect);
      try { return fn(); }
      finally { effectStack.pop(); activeEffect = prev; }
    };
    return effect;
  }

  function reactive(target) {
    if (!target || typeof target !== 'object') return target;
    if (proxyMap.has(target)) return proxyMap.get(target);
    var proxy = new Proxy(target, {
      get: function (t, k, receiver) {
        if (k === '__isReactive') return true;
        track(t, k);
        var v = Reflect.get(t, k, receiver);
        if (v && typeof v === 'object') return reactive(v);
        return v;
      },
      set: function (t, k, v, receiver) {
        var old = t[k];
        var ok = Reflect.set(t, k, v, receiver);
        if (old !== v) trigger(t, k);
        return ok;
      },
      deleteProperty: function (t, k) {
        var ok = Reflect.deleteProperty(t, k);
        trigger(t, k);
        return ok;
      }
    });
    proxyMap.set(target, proxy);
    return proxy;
  }

  // 公开页数据量小，computed 不做缓存：每次读取按需重算，依赖追踪仍经 activeEffect
  function computed(getter) {
    return {
      get value() { return getter(); }
    };
  }

  function watchEffect(fn) {
    var effect = createEffect(fn);
    effect.scheduler = function () { queueJob(effect); };
    effect.run();
    return function () { cleanupEffect(effect); };
  }

  /* ---------------- vnode 与组件 ---------------- */

  var SVG_NS = 'http://www.w3.org/2000/svg';

  function normalizeSlots(children) {
    if (children && typeof children === 'object' && !Array.isArray(children) &&
        !children.__vnode && children.kind === undefined) {
      var slots = {};
      for (var k in children) {
        if (typeof children[k] === 'function') slots[k] = children[k];
      }
      if (!slots.default) slots.default = function () { return null; };
      return slots;
    }
    return { default: function () { return children; } };
  }

  function normalizeChildren(c) {
    var out = [];
    if (c === undefined || c === null) return out;
    function walk(x) {
      if (x === null || x === undefined || x === false || x === true) {
        out.push({ kind: 'comment' });
        return;
      }
      if (Array.isArray(x)) {
        for (var i = 0; i < x.length; i++) walk(x[i]);
        return;
      }
      if (typeof x === 'string' || typeof x === 'number') {
        out.push({ kind: 'text', text: String(x) });
        return;
      }
      if (typeof x === 'function') {
        walk(x());
        return;
      }
      if (x && (x.__vnode || x.kind === 'text' || x.kind === 'comment' || x.kind === 'elem')) {
        out.push(x);
      }
    }
    if (Array.isArray(c)) {
      for (var i = 0; i < c.length; i++) walk(c[i]);
    } else {
      walk(c);
    }
    return out;
  }

  function h(type, props, children) {
    props = props || {};
    if (typeof type === 'function') {
      var res = type(props, { attrs: props, slots: normalizeSlots(children) });
      return res === undefined || res === null ? { kind: 'comment' } : res;
    }
    return {
      __vnode: 1,
      kind: 'elem',
      tag: String(type),
      props: props,
      children: props.innerHTML !== undefined ? [] : normalizeChildren(children)
    };
  }

  /* ---------------- 属性 ---------------- */

  function isEvent(k) {
    return k.length > 2 && k.charAt(0) === 'o' && k.charAt(1) === 'n' && /[A-Z]/.test(k.charAt(2));
  }

  function isBoolProp(k) {
    return k === 'checked' || k === 'disabled' || k === 'selected' || k === 'readOnly' ||
      k === 'required' || k === 'autofocus' || k === 'multiple';
  }

  function classStr(v) {
    if (v === null || v === undefined || v === false) return '';
    if (Array.isArray(v)) {
      return v.map(classStr).filter(Boolean).join(' ');
    }
    if (typeof v === 'object') {
      return Object.keys(v).filter(function (k) { return v[k]; }).join(' ');
    }
    return String(v);
  }

  function applyStyle(el, v) {
    if (v === null || v === undefined || v === '') {
      el.removeAttribute('style');
      return;
    }
    if (typeof v === 'string') {
      el.style.cssText = v;
      return;
    }
    el.removeAttribute('style');
    for (var k in v) {
      var val = v[k];
      if (val === null || val === undefined) continue;
      var cssKey = k.indexOf('-') >= 0 ? k : k.replace(/[A-Z]/g, function (m) { return '-' + m.toLowerCase(); });
      el.style.setProperty(cssKey, String(val));
    }
  }

  function setEvent(el, k, v) {
    var name = k.slice(2).toLowerCase();
    var cache = el.__rcEv || (el.__rcEv = {});
    var old = cache[name];
    if (old === v) return;
    if (old) el.removeEventListener(name, old);
    if (typeof v === 'function') {
      el.addEventListener(name, v);
      cache[name] = v;
    } else {
      delete cache[name];
    }
  }

  function setProp(el, k, v) {
    if (k === 'class') {
      var c = classStr(v);
      if (c) el.setAttribute('class', c); else el.removeAttribute('class');
      return;
    }
    if (k === 'style') { applyStyle(el, v); return; }
    if (k === 'value') {
      var sv = v === null || v === undefined ? '' : String(v);
      if ('value' in el) {
        if (el.value !== sv) el.value = sv;
      } else {
        el.setAttribute('value', sv);
      }
      return;
    }
    if (isBoolProp(k)) {
      var prop = k === 'readOnly' ? 'readOnly' : k.toLowerCase();
      var on = !!v;
      try { el[prop] = on; } catch (e) { /* ignore */ }
      if (on) el.setAttribute(k.toLowerCase(), '');
      else el.removeAttribute(k.toLowerCase());
      return;
    }
    if (v === null || v === undefined || v === false) {
      el.removeAttribute(k);
      return;
    }
    if (v === true) {
      el.setAttribute(k, '');
      return;
    }
    el.setAttribute(k, String(v));
  }

  function applyProps(el, oldProps, newProps) {
    oldProps = oldProps || {};
    newProps = newProps || {};
    var k;
    for (k in oldProps) {
      if (k in newProps) continue;
      if (isEvent(k)) { setEvent(el, k, null); continue; }
      if (k === 'key' || k === 'innerHTML') continue;
      if (k === 'class') { el.removeAttribute('class'); continue; }
      if (k === 'style') { el.removeAttribute('style'); continue; }
      if (isBoolProp(k)) { setProp(el, k, false); continue; }
      if (k === 'value') { setProp(el, k, ''); continue; }
      el.removeAttribute(k);
    }
    for (k in newProps) {
      if (k === 'key' || k === 'innerHTML') continue;
      var nv = newProps[k];
      if (isEvent(k)) {
        if (oldProps[k] !== nv) setEvent(el, k, nv);
        continue;
      }
      if (oldProps[k] === nv) continue;
      setProp(el, k, nv);
    }
  }

  /* ---------------- DOM 创建 / 就地 patch ---------------- */

  // 组件以 innerHTML 输出片段（如 SVG 曲线、坐标标签）时，片段里的样式统一写 data-s：
  // CSP style-src 'self' 会拦截 HTML 字符串里的 style 属性，这里在插入后经 CSSOM 赋值。
  function applyDataStyles(root) {
    if (!root || !root.querySelectorAll) return;
    var list = root.querySelectorAll('[data-s]');
    for (var i = 0; i < list.length; i++) {
      var el = list[i];
      el.style.cssText = el.getAttribute('data-s');
      el.removeAttribute('data-s');
    }
  }

  function createNode(v, parentNs) {
    if (!v) return document.createComment('');
    if (v.kind === 'text') {
      var t = document.createTextNode(v.text);
      v.el = t;
      return t;
    }
    if (v.kind === 'comment') {
      var cm = document.createComment('');
      v.el = cm;
      return cm;
    }
    var ns = v.tag === 'svg' ? SVG_NS : (parentNs || null);
    v.ns = ns;
    var el = ns ? document.createElementNS(ns, v.tag) : document.createElement(v.tag);
    v.el = el;
    applyProps(el, {}, v.props || {});
    var html = v.props ? v.props.innerHTML : undefined;
    if (html !== undefined) {
      el.innerHTML = html === null || html === undefined ? '' : String(html);
      applyDataStyles(el);
      return el;
    }
    for (var i = 0; i < v.children.length; i++) {
      el.appendChild(createNode(v.children[i], ns));
    }
    return el;
  }

  function patchChildren(parentEl, oldCh, newCh, ns) {
    var min = Math.min(oldCh.length, newCh.length);
    for (var i = 0; i < min; i++) patchVNode(oldCh[i], newCh[i], parentEl, ns);
    for (i = min; i < oldCh.length; i++) {
      var oldEl = oldCh[i].el;
      if (oldEl && oldEl.parentNode === parentEl) parentEl.removeChild(oldEl);
    }
    for (i = min; i < newCh.length; i++) {
      parentEl.appendChild(createNode(newCh[i], ns));
    }
  }

  function patchVNode(oldV, newV, parentEl, ns) {
    if (oldV.kind !== newV.kind || oldV.tag !== newV.tag) {
      var fresh = createNode(newV, ns);
      if (parentEl && oldV.el && oldV.el.parentNode === parentEl) {
        parentEl.replaceChild(fresh, oldV.el);
      }
      newV.el = fresh;
      return newV;
    }
    if (newV.kind === 'text') {
      if (oldV.text !== newV.text) oldV.el.nodeValue = newV.text;
      newV.el = oldV.el;
      return newV;
    }
    if (newV.kind === 'comment') {
      newV.el = oldV.el;
      return newV;
    }
    var el = oldV.el;
    newV.el = el;
    var pns = oldV.ns || ns;
    newV.ns = pns;
    applyProps(el, oldV.props || {}, newV.props || {});
    var oldHtml = oldV.props ? oldV.props.innerHTML : undefined;
    var newHtml = newV.props ? newV.props.innerHTML : undefined;
    if (newHtml !== undefined) {
      if (oldHtml !== newHtml) {
        el.innerHTML = newHtml === null || newHtml === undefined ? '' : String(newHtml);
        applyDataStyles(el);
      }
      return newV;
    }
    if (oldHtml !== undefined) {
      el.innerHTML = '';
      for (var j = 0; j < newV.children.length; j++) el.appendChild(createNode(newV.children[j], pns));
      return newV;
    }
    patchChildren(el, oldV.children || [], newV.children || [], pns);
    return newV;
  }

  function createApp(renderFn, options) {
    options = options || {};
    if (typeof options.onError === 'function') errorHandler = options.onError;
    var container = null;
    var rootNodes = [];
    var mounted = false;
    var renderEffect = createEffect(function () {
      var out = renderFn();
      var next = normalizeChildren(out);
      if (!container) return;
      if (!mounted) {
        container.textContent = '';
        for (var i = 0; i < next.length; i++) container.appendChild(createNode(next[i], null));
        mounted = true;
      } else {
        patchChildren(container, rootNodes, next, null);
      }
      rootNodes = next;
    });
    renderEffect.scheduler = function () { queueJob(renderEffect); };
    return {
      mount: function (sel) {
        container = typeof sel === 'string' ? document.querySelector(sel) : sel;
        if (!container) throw new Error('挂载容器不存在: ' + sel);
        try { renderEffect.run(); } catch (err) { reportError(err); }
      },
      unmount: function () {
        cleanupEffect(renderEffect);
        if (container) container.textContent = '';
        mounted = false;
        rootNodes = [];
      }
    };
  }

  window.RollcallUI = {
    h: h,
    reactive: reactive,
    computed: computed,
    watchEffect: watchEffect,
    createApp: createApp
  };
})();
