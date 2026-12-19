/* 公开状态页的 Element Plus 垫片（v1.28.0 起；v1.52.0 起纯函数组件，不再依赖 Vue）。
 *
 * 为什么存在：公开页此前加载 Element Plus 全量包（JS 1MB + CSS 361KB + dark.css），
 * 而实际用到的组件只有十几个、每个只用了两三个 props。这个文件以**纯函数组件**
 * 按同名接口补齐它们（填充 window.ElementPlus），status.js 不需要任何改动。
 *
 * 设计约束：
 *   - 组件是 (props, ctx) => vnode 的纯函数，由 status-ui.js 的 h() 立即求值；
 *     slots 通过 ctx.slots.<name>() 取。没有组件实例状态，状态集中在 status.js 的 S。
 *   - 只实现 status.js 实际用到的 props/slots，未实现的显式忽略；
 *     组件全部基于 --app-* 变量取色，深浅色随 html.dark 自动切换。
 *   - ElRadioGroup 在调用 children slot 期间把选中上下文放进模块变量（纯同步渲染，
 *     ElRadioButton 读取它）；ElSelect/ElOption 直接渲染原生 <select>/<option>。
 */
(function () {
  'use strict';
  var UI = window.RollcallUI;
  if (!UI || window.ElementPlus) return; // 运行时缺失时保留 CSS 兜底提示；避免重复注入
  var h = UI.h;

  function merge(props, attrs) {
    var out = {};
    var k;
    for (k in (props || {})) out[k] = props[k];
    for (k in (attrs || {})) if (!(k in out)) out[k] = attrs[k];
    return out;
  }
  function slot(slots, name) {
    return slots && slots[name] ? slots[name]() : (slots && slots.default ? slots.default() : null);
  }

  function ElCard(props, ctx) {
    var p = merge(props, ctx.attrs);
    var head = ctx.slots && ctx.slots.header ? ctx.slots.header() : null;
    var body = slot(ctx.slots, 'default');
    // Vue 版是单根函数组件，未声明的 attrs 会透传到根元素；
    // 节点卡片依赖 onClick / onKeydown / role / tabindex / aria-label，必须显式转发。
    return h('div', {
      class: 'ep-card' + (p.class ? ' ' + p.class : ''),
      id: p.id,
      role: p.role,
      tabindex: p.tabindex,
      title: p.title,
      style: p.style,
      'aria-label': p['aria-label'],
      onClick: p.onClick,
      onKeydown: p.onKeydown
    }, [
      head ? h('div', { class: 'ep-card__header' }, head) : null,
      h('div', { class: 'ep-card__body' }, body)
    ]);
  }

  function ElTag(props, ctx) {
    var p = merge(props, ctx.attrs);
    return h('span', {
      class: 'ep-tag ep-tag--' + (p.type || 'info') + (p.round ? ' ep-tag--round' : ''),
      onClick: p.onClick
    }, slot(ctx.slots, 'default'));
  }

  function ElButton(props, ctx) {
    var p = merge(props, ctx.attrs);
    return h(p.link ? 'a' : 'button', {
      class: 'ep-btn ep-btn--' + (p.type || 'default') + (p.link ? ' ep-btn--link' : '') +
        (p.size === 'small' ? ' ep-btn--sm' : '') +
        (p.circle ? ' ep-btn--circle' : '') + (p.plain ? ' ep-btn--plain' : ''),
      disabled: p.disabled,
      type: p.link ? null : 'button',
      title: p.title,
      'aria-label': p['aria-label'] || null,
      // link 形态：href="#" + 阻止默认跳转。此前 href="javascript:void(0)" 在
      // CSP script-src 'self' 下点击会被拦截（script-src-elem 违规且不触发 onClick）。
      onClick: function (e) {
        if (p.onClick) p.onClick(e);
        if (p.link && e && e.preventDefault) e.preventDefault();
      },
      href: p.link ? '#' : null
    }, slot(ctx.slots, 'default'));
  }

  function ElAlert(props, ctx) {
    var p = merge(props, ctx.attrs);
    return h('div', { class: 'ep-alert ep-alert--' + (p.type || 'info') + (p.class ? ' ' + p.class : ''), role: 'alert' }, [
      h('span', { class: 'ep-alert__icon', 'aria-hidden': 'true' },
        p.type === 'error' ? '✕' : p.type === 'warning' ? '!' : 'i'),
      h('div', { class: 'ep-alert__body' }, [
        h('div', { class: 'ep-alert__title' }, p.title),
        p.description ? h('div', { class: 'ep-alert__desc' }, p.description) : null
      ])
    ]);
  }

  function ElProgress(props, ctx) {
    var p = merge(props, ctx.attrs);
    var pct = Math.max(0, Math.min(100, Number(p.percentage) || 0));
    var color = p.color || 'var(--app-accent)';
    if (p.type === 'circle') {
      var size = p.width || 88, sw = p.strokeWidth || 6, r = (size - sw) / 2, c = 2 * Math.PI * r;
      var text = p['show-text'] && p.format ? p.format(pct) : Math.round(pct) + '%';
      return h('div', { class: 'ep-ring', style: 'width:' + size + 'px;height:' + size + 'px' }, [
        h('svg', { width: size, height: size, viewBox: '0 0 ' + size + ' ' + size }, [
          h('circle', { cx: size / 2, cy: size / 2, r: r, fill: 'none', stroke: 'var(--app-line)', 'stroke-width': sw }),
          h('circle', {
            cx: size / 2, cy: size / 2, r: r, fill: 'none', stroke: color, 'stroke-width': sw,
            'stroke-linecap': 'round', 'stroke-dasharray': c.toFixed(1),
            'stroke-dashoffset': (c * (1 - pct / 100)).toFixed(1),
            transform: 'rotate(-90 ' + size / 2 + ' ' + size / 2 + ')'
          })
        ]),
        text ? h('div', { class: 'ep-ring__text' }, text) : null
      ]);
    }
    return h('div', { class: 'ep-progress' }, [
      h('i', { style: 'width:' + pct + '%;background:' + color })
    ]);
  }

  function ElEmpty(props, ctx) {
    var p = merge(props, ctx.attrs);
    return h('div', { class: 'ep-empty' }, [
      h('div', { class: 'ep-empty__icon', 'aria-hidden': 'true' }, '·'),
      h('div', { class: 'ep-empty__text' }, p.description || '暂无数据')
    ]);
  }

  function ElDescriptions(props, ctx) {
    return h('div', { class: 'ep-desc' + (props.class ? ' ' + props.class : '') }, slot(ctx.slots, 'default'));
  }
  function ElDescriptionsItem(props, ctx) {
    return h('div', { class: 'ep-desc-row' }, [
      h('span', { class: 'ep-desc-label' }, props.label),
      h('span', { class: 'ep-desc-value' }, slot(ctx.slots, 'default'))
    ]);
  }

  function ElTimeline(props, ctx) {
    return h('div', { class: 'ep-timeline' }, slot(ctx.slots, 'default'));
  }
  function ElTimelineItem(props, ctx) {
    var p = merge(props, ctx.attrs);
    return h('div', { class: 'ep-tl-item ep-tl--' + (p.type || 'info') + (p.hollow ? ' ep-tl--hollow' : '') }, [
      h('div', { class: 'ep-tl-side' }, [
        h('span', { class: 'ep-tl-dot' }),
        p.timestamp ? h('span', { class: 'ep-tl-time' }, p.timestamp) : null
      ]),
      h('div', { class: 'ep-tl-body' }, slot(ctx.slots, 'default'))
    ]);
  }

  function ElResult(props, ctx) {
    var p = merge(props, ctx.attrs);
    return h('div', { class: 'ep-result ep-result--' + (p.icon || 'info') }, [
      h('div', { class: 'ep-result__icon', 'aria-hidden': 'true' }, p.icon === 'success' ? '✓' : p.icon === 'warning' ? '!' : 'i'),
      h('div', { class: 'ep-result__title' }, p.title),
      p.subTitle ? h('div', { class: 'ep-result__sub' }, p.subTitle) : null,
      ctx.slots && ctx.slots.default ? h('div', { class: 'ep-result__extra' }, ctx.slots.default()) : null
    ]);
  }

  function ElPagination(props, ctx) {
    var p = merge(props, ctx.attrs);
    var pages = Math.max(1, Math.ceil((Number(p.total) || 0) / (Number(p.pageSize) || 1)));
    var cur = Number(p.currentPage) || 1;
    var change = p['onCurrentChange'];
    return h('div', { class: 'ep-pager' }, [
      h('button', { class: 'ep-pager__btn', type: 'button', disabled: cur <= 1, onClick: function () { if (change) change(cur - 1); } }, '‹'),
      h('span', { class: 'ep-pager__cur' }, cur + ' / ' + pages),
      h('button', { class: 'ep-pager__btn', type: 'button', disabled: cur >= pages, onClick: function () { if (change) change(cur + 1); } }, '›')
    ]);
  }

  // 简化版单选组：渲染期间同步传递选中态（不再需要 provide/inject）
  var radioCtx = null;
  function ElRadioGroup(props, ctx) {
    var p = merge(props, ctx.attrs);
    var prev = radioCtx;
    radioCtx = {
      value: p.modelValue,
      update: function (v) { if (p['onUpdate:modelValue']) p['onUpdate:modelValue'](v); }
    };
    var kids;
    try {
      kids = ctx.slots && ctx.slots.default ? ctx.slots.default() : null;
    } finally {
      radioCtx = prev;
    }
    return h('div', { class: 'ep-radio' + (p.class ? ' ' + p.class : ''), role: 'radiogroup' }, kids);
  }
  function ElRadioButton(props, ctx) {
    var p = merge(props, ctx.attrs);
    var group = radioCtx;
    var on = group && String(group.value) === String(p.value);
    return h('button', {
      type: 'button',
      class: 'ep-radio-btn' + (on ? ' on' : ''),
      role: 'radio',
      'aria-checked': on ? 'true' : 'false',
      onClick: function () { if (group) group.update(p.value); }
    }, slot(ctx.slots, 'default'));
  }

  function ElInput(props, ctx) {
    var p = merge(props, ctx.attrs);
    var clearable = p.clearable && p.modelValue;
    return h('span', { class: 'ep-input' + (p.class ? ' ' + p.class : '') }, [
      ctx.slots && ctx.slots.prefix ? h('span', { class: 'ep-input__prefix' }, ctx.slots.prefix()) : null,
      h('input', {
        value: p.modelValue === null || p.modelValue === undefined ? '' : p.modelValue,
        placeholder: p.placeholder || '',
        'aria-label': p['aria-label'] || null,
        onInput: function (e) { if (p['onUpdate:modelValue']) p['onUpdate:modelValue'](e.target.value); }
      }),
      clearable
        ? h('span', {
            class: 'ep-input__clear', role: 'button', 'aria-label': '清空',
            onClick: function () { if (p['onUpdate:modelValue']) p['onUpdate:modelValue'](''); }
          }, '×')
        : null
    ]);
  }

  function ElSelect(props, ctx) {
    var p = merge(props, ctx.attrs);
    return h('select', {
      class: 'ep-select' + (p.class ? ' ' + p.class : ''),
      onChange: function (e) { if (p['onUpdate:modelValue']) p['onUpdate:modelValue'](e.target.value); }
    }, slot(ctx.slots, 'default'));
  }
  function ElOption(props, ctx) {
    var p = merge(props, ctx.attrs);
    return h('option', { value: p.value }, p.label !== null && p.label !== undefined ? p.label : slot(ctx.slots, 'default'));
  }

  function ElConfigProvider(props, ctx) { return slot(ctx.slots, 'default'); }

  var messageTimer = null;
  function ElMessage(opts) {
    if (typeof opts === 'string') opts = { message: opts };
    var old = document.querySelector('.ep-toast');
    if (old) old.remove();
    if (messageTimer) clearTimeout(messageTimer);
    var el = document.createElement('div');
    el.className = 'ep-toast ep-toast--' + (opts.type || 'info');
    el.setAttribute('role', 'status');
    el.textContent = opts.message || '';
    document.body.appendChild(el);
    messageTimer = setTimeout(function () { el.remove(); }, opts.duration || 2400);
  }

  window.ElementPlus = {
    install: function () {},
    ElCard: ElCard, ElTag: ElTag, ElButton: ElButton, ElAlert: ElAlert,
    ElProgress: ElProgress, ElEmpty: ElEmpty, ElDescriptions: ElDescriptions,
    ElDescriptionsItem: ElDescriptionsItem, ElTimeline: ElTimeline,
    ElTimelineItem: ElTimelineItem, ElResult: ElResult, ElPagination: ElPagination,
    ElRadioGroup: ElRadioGroup, ElRadioButton: ElRadioButton,
    ElInput: ElInput, ElSelect: ElSelect, ElOption: ElOption,
    ElConfigProvider: ElConfigProvider, ElMessage: ElMessage
  };
})();
