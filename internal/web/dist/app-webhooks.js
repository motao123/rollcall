import { tr } from './app-i18n.js';
/* Rollcall 管理台模块：事件订阅（Webhook）设置面板
 * 零构建链（go:embed 直接分发）。原生 ES 模块：index.html 仅加载入口 /app.js，其余模块通过显式 import 声明依赖。
 */

import { $, clock, esc, setBusy } from './app-core.js';
import { adminApi, formData, toast } from './app-admin.js';
import { modalConfirm, openDialog } from './app-statuspage.js';

/* ---------------- 事件订阅（Webhook） ---------------- */

export function bindWebhookUI() {
  const panel = $('#whPanel');
  if (!panel) return;
  let subs = [];
  let catalog = [];
  let deliveries = [];
  const eventLabel = (t) => {
    const d = catalog.find((x) => x.type === t);
    return d ? d.label : t;
  };
  const evSummary = (evs) => {
    if (!evs || !evs.length) return tr("<span class=\"badge mute\">全部事件</span>");
    return evs.map((e) => `<span class="badge mute">${esc(eventLabel(e))}</span>`).join(' ');
  };
  const copyText = async (txt) => {
    try { await navigator.clipboard.writeText(txt); return true; }
    catch (_) { return false; }
  };
  // 非安全上下文（http 访问局域网地址）下 clipboard API 不可用：退回弹窗展示密钥供手动复制。
  const showSecretDialog = (txt) => {
    const dlg = openDialog(tr("签名密钥"), `${tr("\n      <p class=\"modal-sub\">当前环境无法直接写入剪贴板，请手动复制下面的密钥（关闭后仍可在编辑弹窗里点「复制现有密钥」重新查看）：</p>\n      <input class=\"mono\" data-s=\"width:100%\" readonly value=\"")}${esc(txt)}${tr("\" aria-label=\"签名密钥\">\n      <div class=\"form-actions\"><button class=\"btn primary\" type=\"button\" data-close>关闭</button></div>")}`);
    const inp = dlg.querySelector('input');
    if (inp) { inp.focus(); inp.select(); }
  };
  const renderDeliveries = () => {
    const box = $('#whDeliveries');
    if (!box) return;
    if (!deliveries.length) {
      box.innerHTML = tr("<div class=\"panel panel-pad\"><div class=\"empty\">尚无投递记录。点击某条订阅的「测试」或等待事件触发后，这里会显示每次尝试的结果。</div></div>");
      return;
    }
    box.innerHTML = `${tr("<div class=\"table-wrap\"><table class=\"wh-delivery-table\">\n      <thead><tr><th>时间</th><th>订阅</th><th>事件</th><th class=\"num\">尝试</th><th>结果</th><th>详情</th></tr></thead>\n      <tbody>")}${deliveries.slice(0, 20).map((d) => `<tr>
        <td class="mono" data-s="font-size:11.5px">${esc(clock(d.ts))}</td>
        <td class="strong">${esc(d.subName || d.subId)}</td>
        <td>${esc(d.type === 'webhook.test' ? tr("测试事件") : eventLabel(d.type))}<div class="field-hint mono" data-s="font-size:11px">${esc(d.id || '')}</div></td>
        <td class="num mono">#${esc(String(d.attempt || 1))}</td>
        <td>${d.ok
          ? `${tr("<span class=\"badge ok\">成功 ")}${esc(String(d.status || 200))}</span><div class="field-hint">${esc(String(d.durationMs || 0))}ms</div>`
          : `${tr("<span class=\"badge crit\">失败")}${d.status ? ' ' + esc(String(d.status)) : ''}</span><div class="field-hint">${esc(String(d.durationMs || 0))}ms</div>`}</td>
        <td data-s="font-size:11.5px;word-break:break-word">${d.error ? esc(d.error) : '—'}</td>
      </tr>`).join('')}${tr("</tbody></table></div>\n      <p class=\"field-hint\" data-s=\"margin:8px 0 0\">失败会按 10 秒 / 1 分钟 / 5 分钟 / 15 分钟退避重试，最多 5 次；同一事件的重试共用事件 ID（<code>X-Rollcall-Delivery</code>），接收方可据此幂等去重。此处仅保留最近 60 条尝试，重启后清空。</p>")}`;
  };
  const render = () => {
    renderDeliveries();
    if (!subs.length) {
      panel.innerHTML = tr("<div class=\"panel panel-pad\"><div class=\"empty\">尚未配置事件订阅。点击右上角「新增订阅」，把节点上下线、探测可用性变化、证书临期、自动备份失败等事件推送到你的自动化服务（如工单、CMDB、续费提醒）。</div></div>");
      return;
    }
    panel.innerHTML = `${tr("<div class=\"table-wrap\"><table class=\"wh-table\">\n      <thead><tr><th>状态</th><th>名称</th><th>订阅地址</th><th>事件</th><th class=\"num\">操作</th></tr></thead>\n      <tbody>")}${subs.map((it) => `<tr>
        <td>${it.enabled ? tr("<span class=\"badge ok\">启用</span>") : tr("<span class=\"badge mute\">已停用</span>")}</td>
        <td class="strong">${esc(it.name)}</td>
        <td><span class="mono" data-s="font-size:11.5px;word-break:break-all">${esc(it.url)}</span></td>
        <td>${evSummary(it.events)}</td>
        <td class="num"><div class="row-actions">
          <button class="btn tiny" type="button" data-wh-test="${esc(it.id)}${tr("\">测试</button>\n          <button class=\"btn tiny\" type=\"button\" data-wh-edit=\"")}${esc(it.id)}${tr("\">编辑</button>\n          <label class=\"switch\"><input type=\"checkbox\" data-wh-toggle=\"")}${esc(it.id)}"${it.enabled ? ' checked' : ''} aria-label="${it.enabled ? esc(tr("停用")) : esc(tr("启用"))}"><span></span></label>
          <button class="btn tiny" type="button" data-wh-del="${esc(it.id)}${tr("\">删除</button>\n        </div></td>\n      </tr>")}`).join('')}${tr("</tbody></table></div>\n      <p class=\"field-hint\" data-s=\"margin:8px 0 0\">每个事件以 JSON POST 发送到订阅地址：请求体为 <code>{id,type,ts,data}</code>，签名头为 <code>X-Rollcall-Signature: sha256=hex(HMAC-SHA256(密钥, 时间戳 + \".\" + 请求体))</code>，时间戳在 <code>X-Rollcall-Timestamp</code>，事件类型在 <code>X-Rollcall-Event</code>。响应 2xx 视为送达，不跟随重定向。</p>")}`;
  };
  const load = async () => {
    try {
      const data = await adminApi('/api/admin/webhooks');
      subs = data.subs || [];
      catalog = data.catalog || [];
      deliveries = data.deliveries || [];
      render();
    } catch (e) {
      panel.innerHTML = `${tr("<div class=\"panel panel-pad\"><div class=\"empty\">读取事件订阅失败：")}${esc(e.message)}</div></div>`;
    }
  };
  const openForm = (it) => {
    const isEdit = !!it;
    const checked = new Set(isEdit ? (it.events || []) : []);
    const dlg = openDialog(isEdit ? tr("编辑事件订阅") : tr("新增事件订阅"), `${tr("\n      <form id=\"whForm\" class=\"form-grid\">\n        <label class=\"field\"><span class=\"field-label\">名称</span><input name=\"name\" required maxlength=\"60\" value=\"")}${esc(isEdit ? it.name : '')}${tr("\" placeholder=\"例如：工单系统 / 续费提醒\"></label>\n        <label class=\"field\"><span class=\"field-label\">订阅地址（接收 JSON POST 的 URL）</span><input name=\"url\" type=\"url\" required maxlength=\"500\" value=\"")}${esc(isEdit ? it.url : '')}${tr("\" placeholder=\"https://example.com/hooks/rollcall\"><span class=\"field-hint\">默认只允许公网地址；回环/私网目标需服务端以 -allow-private-notify 启动，云元数据地址始终禁止。</span></label>\n        <div class=\"field\"><span class=\"field-label\">订阅事件（不勾选 = 订阅全部事件）</span>\n          <div data-s=\"display:flex;flex-direction:column;gap:6px\">\n            ")}${catalog.map((d) => `<label data-s="display:flex;gap:8px;align-items:flex-start;font-size:12px;cursor:pointer">
              <input type="checkbox" name="events" value="${esc(d.type)}"${checked.has(d.type) ? ' checked' : ''} data-s="margin-top:2px">
              <span><span class="strong">${esc(d.label)}</span> <span class="mono text-faint" data-s="font-size:11px">${esc(d.type)}</span><br><span class="field-hint">${esc(d.desc)}</span></span>
            </label>`).join('')}
          </div>
        </div>
        <label class="field"><span class="field-label">${isEdit ? tr("签名密钥（留空保持不变）") : tr("签名密钥（可选，留空自动生成 48 位随机密钥）")}</span>
          <input name="secret" maxlength="128" autocomplete="off" placeholder="${isEdit ? tr("留空保持不变；需要换新密钥请点「重置密钥」") : tr("至少 8 个字符，与服务端共享的 HMAC 密钥")}${tr("\">\n          <span class=\"field-hint\">接收方用同一密钥校验签名，确认请求来自本实例且未被篡改。</span>\n        </label>\n        <div class=\"form-actions\">\n          <button class=\"btn primary\" type=\"submit\">")}${isEdit ? tr("保存修改") : tr("创建订阅")}</button>
          ${isEdit ? tr("<button class=\"btn\" type=\"button\" id=\"whCopySecretBtn\">复制现有密钥</button><button class=\"btn\" type=\"button\" id=\"whRotateBtn\">重置密钥</button>") : ''}${tr("\n          <button class=\"btn\" type=\"button\" data-close>取消</button>\n        </div>\n      </form>")}`);
    dlg.querySelector('#whForm').onsubmit = async (e) => {
      e.preventDefault();
      const form = e.target;
      const f = formData(form);
      const events = Array.from(form.querySelectorAll('input[name="events"]:checked')).map((x) => x.value);
      const payload = { name: String(f.name || '').trim(), url: String(f.url || '').trim(), events };
      const secret = String(f.secret || '').trim();
      if (secret) payload.secret = secret;
      if (!payload.name) { toast(tr("名称不能为空"), 'err'); return; }
      if (!/^https?:\/\//i.test(payload.url)) { toast(tr("订阅地址必须以 http:// 或 https:// 开头"), 'err'); return; }
      const btn = form.querySelector('button[type=submit]');
      setBusy(btn, true);
      try {
        if (isEdit) {
          await adminApi('/api/admin/webhooks/' + encodeURIComponent(it.id), { method: 'PUT', body: JSON.stringify(payload) });
          dlg.close();
          toast(tr("订阅已更新"));
        } else {
          const created = await adminApi('/api/admin/webhooks', { method: 'POST', body: JSON.stringify(payload) });
          dlg.close();
          // 新建响应带回密钥：自动复制一份，免得用户还要再点「复制现有密钥」。
          if (created && created.secret) {
            if (await copyText(created.secret)) toast(tr("订阅已创建，签名密钥已复制到剪贴板"));
            else { toast(tr("订阅已创建")); showSecretDialog(created.secret); }
          } else {
            toast(tr("订阅已创建"));
          }
        }
        load();
      } catch (err) { toast((isEdit ? tr("更新") : tr("创建")) + tr("失败：") + err.message, 'err'); setBusy(btn, false); }
    };
    if (isEdit) {
      const copyBtn = dlg.querySelector('#whCopySecretBtn');
      if (copyBtn) copyBtn.onclick = async () => {
        setBusy(copyBtn, true);
        try {
          const r = await adminApi('/api/admin/webhooks/' + encodeURIComponent(it.id) + '/secret', { method: 'POST' });
          const secret = (r && r.secret) || '';
          if (secret && await copyText(secret)) toast(tr("签名密钥已复制到剪贴板"));
          else if (secret) showSecretDialog(secret);
          else toast(tr("未读取到密钥"), 'err');
        } catch (err) { toast(tr("读取密钥失败：") + err.message, 'err'); }
        setBusy(copyBtn, false);
      };
      const rotBtn = dlg.querySelector('#whRotateBtn');
      if (rotBtn) rotBtn.onclick = async () => {
        if (!(await modalConfirm(tr("重置签名密钥"), `${tr("确认重置「")}${it.name}${tr("」的签名密钥？旧密钥立即失效，接收方需要同步更新，否则验签会失败。")}`, { danger: true, okText: tr("重置") }))) return;
        setBusy(rotBtn, true);
        try {
          const r = await adminApi('/api/admin/webhooks/' + encodeURIComponent(it.id), { method: 'PUT', body: JSON.stringify({ rotateSecret: true }) });
          const secret = (r && r.secret) || '';
          if (secret && await copyText(secret)) toast(tr("已重置密钥，新密钥已复制到剪贴板"));
          else if (secret) { toast(tr("已重置密钥")); showSecretDialog(secret); }
          else toast(tr("已重置密钥"));
          load();
        } catch (err) { toast(tr("重置密钥失败：") + err.message, 'err'); }
        setBusy(rotBtn, false);
      };
    }
  };
  const addBtn = $('#whAddBtn');
  if (addBtn) addBtn.onclick = () => openForm(null);
  const refreshBtn = $('#whRefreshBtn');
  if (refreshBtn) refreshBtn.onclick = () => load();
  panel.onchange = async (e) => {
    const el = e.target;
    if (!el || !el.dataset || !el.dataset.whToggle) return;
    const it = subs.find((x) => x.id === el.dataset.whToggle);
    if (!it) return;
    el.disabled = true;
    try {
      await adminApi('/api/admin/webhooks/' + encodeURIComponent(it.id), { method: 'PUT', body: JSON.stringify({ enabled: !it.enabled }) });
      toast(it.enabled ? tr("已停用") : tr("已启用"));
      load();
    } catch (err) { el.checked = !!it.enabled; el.disabled = false; toast(tr("操作失败：") + err.message, 'err'); }
  };
  panel.onclick = async (e) => {
    const el = e.target.closest ? e.target.closest('button') : null;
    if (!el) return;
    if (el.dataset.whEdit) {
      const it = subs.find((x) => x.id === el.dataset.whEdit);
      if (it) openForm(it);
      return;
    }
    if (el.dataset.whTest) {
      const it = subs.find((x) => x.id === el.dataset.whTest);
      if (!it) return;
      setBusy(el, true);
      try {
        const d = await adminApi('/api/admin/webhooks/test', { method: 'POST', body: JSON.stringify({ id: it.id }) });
        if (d && d.ok) toast(`${tr("测试成功：HTTP ")}${d.status}${tr("，耗时 ")}${d.durationMs}ms`);
        else toast(tr("测试失败：") + ((d && d.error) || tr("未收到响应")), 'err');
        load();
      } catch (err) { toast(tr("测试失败：") + err.message, 'err'); setBusy(el, false); }
      return;
    }
    if (el.dataset.whDel) {
      const it = subs.find((x) => x.id === el.dataset.whDel);
      if (!it) return;
      if (!(await modalConfirm(tr("删除事件订阅"), `${tr("确认删除「")}${it.name}${tr("」？待重试的投递会一并丢弃。")}`, { okText: tr("删除") }))) return;
      try {
        await adminApi('/api/admin/webhooks/' + encodeURIComponent(it.id), { method: 'DELETE' });
        toast(tr("订阅已删除"));
        load();
      } catch (err) { toast(tr("删除失败：") + err.message, 'err'); }
    }
  };
  load();
}
