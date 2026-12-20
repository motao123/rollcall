/* Rollcall API 参考页渲染器：零依赖，仅用 DOM API 构建节点（不使用 innerHTML 拼接规范文本）。
 * 数据来源：assets/openapi.js 中的 window.__ROLLCALL_OPENAPI__（构建文档站时由 /api/v1/openapi.json 固化）。
 */
(function () {
  'use strict';

  var spec = window.__ROLLCALL_OPENAPI__;
  var statusBox = document.getElementById('apiStatus');
  var endpointsNav = document.getElementById('apiEndpoints');

  function el(tag, attrs) {
    var node = document.createElement(tag);
    if (attrs) {
      Object.keys(attrs).forEach(function (k) {
        var v = attrs[k];
        if (v === null || v === undefined || v === false) return;
        if (k === 'class') node.className = v;
        else if (k === 'text') node.textContent = v;
        else node.setAttribute(k, v === true ? '' : String(v));
      });
    }
    for (var i = 2; i < arguments.length; i++) {
      var child = arguments[i];
      if (child === null || child === undefined) continue;
      if (Array.isArray(child)) {
        child.forEach(function (c) { if (c) node.appendChild(typeof c === 'string' ? document.createTextNode(c) : c); });
      } else {
        node.appendChild(typeof child === 'string' ? document.createTextNode(child) : child);
      }
    }
    return node;
  }

  function refName(ref) {
    if (typeof ref !== 'string') return '';
    var i = ref.lastIndexOf('/');
    return i >= 0 ? ref.slice(i + 1) : ref;
  }

  function resolve(schema) {
    if (schema && schema.$ref) {
      var name = refName(schema.$ref);
      var schemas = (spec.components && spec.components.schemas) || {};
      return { name: name, schema: schemas[name] || null };
    }
    return { name: '', schema: schema || null };
  }

  function typeLabel(schema) {
    if (!schema) return 'any';
    if (schema.$ref) return refName(schema.$ref);
    var t = schema.type || (schema.properties ? 'object' : (schema.items ? 'array' : 'any'));
    if (t === 'array') {
      var items = schema.items || {};
      if (items.$ref) return 'array<' + refName(items.$ref) + '>';
      if (items.type === 'array') return 'array<array<' + ((items.items && items.items.type) || 'any') + '>>';
      return 'array<' + (items.type || 'any') + '>';
    }
    if (t === 'object' && schema.additionalProperties) {
      var ap = schema.additionalProperties;
      if (ap && ap.type) return 'map<' + ap.type + '>';
    }
    return t;
  }

  function refLink(name) {
    if (!name) return null;
    var known = spec.components && spec.components.schemas && spec.components.schemas[name];
    if (!known) return el('span', { class: 'schema-ref', text: name });
    return el('a', { class: 'schema-ref', href: '#schema-' + encodeURIComponent(name), text: name });
  }

  function typeCell(schema) {
    var td = el('td');
    if (schema && schema.$ref) {
      td.appendChild(refLink(refName(schema.$ref)));
    } else if (schema && schema.type === 'array' && schema.items && schema.items.$ref) {
      td.appendChild(document.createTextNode('array<'));
      td.appendChild(refLink(refName(schema.items.$ref)));
      td.appendChild(document.createTextNode('>'));
    } else {
      td.textContent = typeLabel(schema);
    }
    if (schema && Array.isArray(schema.enum)) {
      td.appendChild(el('div', { class: 'api-enum', text: '枚举：' + schema.enum.join(' | ') }));
    }
    return td;
  }

  // schemaTable 渲染一个对象的属性表；requiredList 用于标注必填项。
  function schemaTable(name, schema, requiredList, depth, stack) {
    var props = schema && schema.properties;
    if (!props || !Object.keys(props).length) return null;
    var required = {};
    (requiredList || schema.required || []).forEach(function (k) { required[k] = true; });
    var tbody = el('tbody');
    Object.keys(props).forEach(function (key) {
      var p = props[key] || {};
      var desc = p.description || '';
      var descCell = el('td');
      if (desc) descCell.appendChild(el('span', { text: desc }));
      // 嵌套对象/数组展开为可折叠的二级表
      var nested = null;
      var target = p;
      var targetName = '';
      var targetStack = stack;
      if (p.$ref) {
        var r = resolve(p);
        if (depth < 4 && r.schema && stack.indexOf(r.name) < 0) {
          nested = r.schema; targetName = r.name; targetStack = stack.concat([r.name]);
        }
      } else if (p.type === 'object' && p.properties) {
        if (depth < 4) { nested = p; targetName = name + '.' + key; targetStack = stack.concat([key]); }
      } else if (p.type === 'array' && p.items) {
        var it = p.items;
        if (it.$ref) {
          var ir = resolve(it);
          if (depth < 4 && ir.schema && stack.indexOf(ir.name) < 0) {
            nested = ir.schema; targetName = ir.name + '[]'; targetStack = stack.concat([ir.name]);
          }
        } else if (it.type === 'object' && it.properties && depth < 4) {
          nested = it; targetName = key + '[]'; targetStack = stack.concat([key]);
        }
      }
      var row = el('tr', null,
        el('td', null,
          el('code', { text: key }),
          required[key] ? el('span', { class: 'api-required', text: ' 必填' }) : null),
        typeCell(p),
        descCell
      );
      tbody.appendChild(row);
      if (nested) {
        var sub = schemaTable(targetName, nested, nested.required, depth + 1, targetStack);
        if (sub) {
          var cell = el('td', { colspan: '3' },
            el('details', { class: 'nested' },
              el('summary', { text: '展开子字段' }),
              el('div', { class: 'api-schema' }, sub)));
          tbody.appendChild(el('tr', null, cell));
        }
      }
    });
    var table = el('table', null, tbody);
    return table;
  }

  function schemaBlock(title, schema, depth, stack) {
    var r = resolve(schema);
    var s = r.schema;
    var box = el('div', { class: 'api-schema' });
    if (title) box.appendChild(el('div', { class: 'api-schema-title', text: title }));
    if (!s) { box.appendChild(el('div', { class: 'api-schema-empty', text: '（无架构描述）' })); return box; }
    var table = schemaTable(r.name || title || 'schema', s, s.required, depth || 0, stack || []);
    if (table) box.appendChild(table);
    else box.appendChild(el('div', { class: 'api-schema-empty', text: typeLabel(s) + (s.description ? ' · ' + s.description : '') }));
    return box;
  }

  function renderOverview() {
    var info = spec.info || {};
    var box = document.getElementById('apiOverview');
    box.appendChild(el('h2', { id: 'overviewTitle', text: '概览与鉴权' }));
    if (info.description) box.appendChild(el('p', { text: info.description }));

    var metaRows = [
      ['标题', info.title || '—'],
      ['版本', info.version || '—'],
      ['OpenAPI', spec.openapi || '—']
    ];
    var servers = (spec.servers || []).map(function (s) { return s.url || ''; }).filter(Boolean);
    if (servers.length) metaRows.push(['服务地址', servers.join('、') + '（相对当前面板地址）']);
    var tbody = el('tbody');
    metaRows.forEach(function (r) {
      tbody.appendChild(el('tr', null, el('th', { text: r[0] }), el('td', { text: r[1] })));
    });
    box.appendChild(el('div', { class: 'table-wrap' }, el('table', null, tbody)));

    var schemes = (spec.components && spec.components.securitySchemes) || {};
    var keys = Object.keys(schemes);
    if (keys.length) {
      box.appendChild(el('h3', { text: '鉴权方式' }));
      var sb = el('tbody');
      keys.forEach(function (k) {
        var sc = schemes[k] || {};
        var desc = sc.type === 'http' ? (sc.scheme || '') : [sc.type, sc.in, sc.name].filter(Boolean).join(' · ');
        sb.appendChild(el('tr', null,
          el('td', null, el('code', { text: k })),
          el('td', { text: sc.description || desc || '—' })));
      });
      box.appendChild(el('div', { class: 'table-wrap' }, el('table', null, sb)));
    }

    box.appendChild(el('h3', { text: '调用示例' }));
    var curl = [
      '# 只读接口：使用只读或管理 API 令牌（Bearer）',
      'curl -H "Authorization: Bearer <API_TOKEN>" \\',
      '  "https://your-panel.example.com/api/v1/nodes?limit=20"',
      '',
      '# 也可以使用管理令牌（X-Admin-Token）；/api/v1/admin/* 必须为管理令牌或管理会话',
      'curl -H "X-Admin-Token: <ADMIN_TOKEN>" \\',
      '  "https://your-panel.example.com/api/v1/admin/audit?limit=50"'
    ].join('\n');
    box.appendChild(el('pre', null, el('code', { text: curl })));
    box.appendChild(el('p', { class: 'aside-note', text: '分页参数：limit 默认 20、上限 200；offset 越界返回空 items 但 total 不变；hasMore 等价于 offset + 返回条数 < total。接口不会返回任何上报令牌。' }));
  }

  function renderOperations() {
    var root = document.getElementById('apiOperations');
    root.appendChild(el('h2', { id: 'operationsTitle', text: '接口' }));
    var paths = spec.paths || {};
    var names = Object.keys(paths).sort();
    var idx = 0;
    // 清掉静态占位「加载中…」
    endpointsNav.textContent = '';
    names.forEach(function (path) {
      var item = paths[path] || {};
      ['get', 'post', 'put', 'patch', 'delete'].forEach(function (method) {
        if (!item[method]) return;
        var op = item[method];
        var id = 'op-' + (idx++);
        var navLink = el('a', { href: '#' + id, text: method.toUpperCase() + ' ' + path });
        endpointsNav.appendChild(el('li', null, navLink));

        var article = el('article', { class: 'api-op anchor-target', id: id });
        var head = el('div', { class: 'api-op-head' },
          el('span', { class: 'method method-' + method, text: method.toUpperCase() }),
          el('span', { class: 'path', text: path }));
        article.appendChild(head);
        var body = el('div', { class: 'api-op-body' });
        if (op.summary) body.appendChild(el('p', { text: op.summary }));
        if (op.description) body.appendChild(el('p', { text: op.description }));

        var params = op.parameters || [];
        if (params.length) {
          body.appendChild(el('h3', { class: 'api-sub', text: '参数' }));
          var pt = el('tbody');
          params.forEach(function (p) {
            pt.appendChild(el('tr', null,
              el('td', null, el('code', { text: p.name || '' })),
              el('td', { text: p.in || '' }),
              el('td', { text: (p.schema && (p.schema.type || (p.schema.$ref ? refName(p.schema.$ref) : 'any'))) || 'any' }),
              el('td', { text: p.required ? '是' : '否' }),
              el('td', { text: p.description || '' })));
          });
          body.appendChild(el('div', { class: 'api-schema' }, el('table', null,
            el('thead', null, el('tr', null,
              el('th', { text: '名称' }), el('th', { text: '位置' }), el('th', { text: '类型' }),
              el('th', { text: '必填' }), el('th', { text: '说明' }))),
            pt)));
        }

        var responses = op.responses || {};
        var codes = Object.keys(responses).sort();
        if (codes.length) {
          body.appendChild(el('h3', { class: 'api-sub', text: '响应' }));
          codes.forEach(function (code) {
            var resp = responses[code] || {};
            var tone = String(code).charAt(0) === '2' ? 'ok' : 'err';
            body.appendChild(el('div', { class: 'resp-row' },
              el('span', { class: 'resp-code ' + tone, text: String(code) }),
              el('span', { text: resp.description || '' })));
            var json = resp.content && resp.content['application/json'] && resp.content['application/json'].schema;
            if (json) body.appendChild(schemaBlock('响应体（application/json）', json, 0, []));
          });
        }
        article.appendChild(body);
        root.appendChild(article);
      });
    });
    if (!idx) {
      root.appendChild(el('p', { class: 'api-loading', text: '规范中没有登记任何接口。' }));
    }
  }

  function renderSchemas() {
    var root = document.getElementById('apiSchemas');
    var schemas = (spec.components && spec.components.schemas) || {};
    var names = Object.keys(schemas).sort();
    root.appendChild(el('h2', { id: 'schemasTitle', text: '数据模型' }));
    if (!names.length) return;
    names.forEach(function (name) {
      var s = schemas[name] || {};
      var card = el('article', { class: 'api-op anchor-target', id: 'schema-' + encodeURIComponent(name) });
      card.appendChild(el('div', { class: 'api-op-head' }, el('span', { class: 'path', text: name })));
      var body = el('div', { class: 'api-op-body' });
      var table = schemaTable(name, s, s.required, 0, [name]);
      if (table) body.appendChild(el('div', { class: 'api-schema' }, table));
      else body.appendChild(el('p', { text: '类型：' + typeLabel(s) }));
      card.appendChild(body);
      root.appendChild(card);
    });
  }

  function highlightNav() {
    var links = Array.prototype.slice.call(document.querySelectorAll('#apiNav a'));
    function update() {
      var hash = location.hash;
      links.forEach(function (a) {
        a.classList.toggle('active', a.getAttribute('href') === hash);
      });
    }
    window.addEventListener('hashchange', update);
    update();
  }

  if (!spec || typeof spec !== 'object') {
    statusBox.textContent = 'OpenAPI 描述尚未生成：请在构建文档站时传入 --spec（见 site/build.mjs 与 Pages 工作流），或直接访问运行中实例的 /api/v1/openapi.json。';
    endpointsNav.textContent = '';
    endpointsNav.appendChild(el('li', null, el('a', { href: '#overview', text: '概览与鉴权' })));
    return;
  }

  statusBox.hidden = true;
  try {
    renderOverview();
    renderOperations();
    renderSchemas();
    highlightNav();
  } catch (err) {
    statusBox.hidden = false;
    statusBox.textContent = '渲染 OpenAPI 描述失败：' + (err && err.message ? err.message : String(err));
  }
})();
