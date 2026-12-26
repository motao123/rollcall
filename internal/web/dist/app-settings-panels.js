import { tr } from './app-i18n.js';
/* Rollcall 管理台模块：心跳监控、多视角探测、版本更新提示面板
 * 零构建链（go:embed 直接分发）。原生 ES 模块：index.html 仅加载入口 /app.js，其余模块通过显式 import 声明依赖。
 */

import { $, clock, esc, setBusy } from './app-core.js';
import { adminApi, formData, toast } from './app-admin.js';
import { modalConfirm, openDialog } from './app-statuspage.js';

/* ---------------- 心跳监控 / 多视角探测 / 版本更新提示（v1.56.0） ---------------- */

export function bindHeartbeatUI() {
  const panel = $('#hbPanel');
  if (!panel) return;
  let items = [];
  const copyText = async (txt) => {
    try { await navigator.clipboard.writeText(txt); toast(tr("已复制到剪贴板")); }
    catch (_) { toast(tr("复制失败，请手动选择复制"), 'err'); }
  };
  const pingUrl = (it) => location.origin + '/api/ping/' + it.token;
  const render = (data) => {
    items = data.items || [];
    const now = data.now || Math.floor(Date.now() / 1000);
    if (!items.length) {
      panel.innerHTML = tr("<div class=\"panel panel-pad\"><div class=\"empty\">尚未配置心跳项。适合监控备份脚本、定时任务或没有 Agent 的设备：脚本每次成功后访问一次心跳 URL 即可。</div></div>");
      return;
    }
    panel.innerHTML = `${tr("<div class=\"table-wrap\"><table class=\"heartbeat-table\">\n      <thead><tr><th>状态</th><th>名称</th><th class=\"num\" title=\"两次心跳的最大允许间隔\">间隔</th><th class=\"num\" title=\"超过间隔后额外等待的宽限时间\">宽限</th><th>最近上报</th><th>上报地址</th><th class=\"num\">操作</th></tr></thead>\n      <tbody>")}${items.map((it) => {
        const sched = String(it.schedule || '').trim();
        const ref = Math.max(it.lastAt || 0, it.createdAt || 0);
        const overdue = it.deadline > 0 ? now > it.deadline : now - ref > (it.intervalSec || 0) + (it.graceSec || 0);
        const state = !it.enabled ? tr("<span class=\"badge mute\">已停用</span>")
          : !it.lastAt ? tr("<span class=\"badge mute\">等待首次上报</span>")
            : overdue ? tr("<span class=\"badge crit\">超时</span>") : tr("<span class=\"badge ok\">正常</span>");
        return `<tr>
          <td>${state}</td>
          <td class="strong">${esc(it.name)}${it.note ? `<div class="field-hint">${esc(it.note)}</div>` : ''}</td>
          <td class="num mono"${sched ? ` title="${tr("Cron 计划：按计划时刻 + 宽限判定")}"` : ''}>${sched ? `<code>${esc(sched)}</code>` : esc(String(it.intervalSec)) + 's'}</td>
          <td class="num mono">${esc(String(it.graceSec))}s</td>
          <td data-s="font-size:11.5px">${it.lastAt ? esc(clock(it.lastAt)) : '—'}${it.lastMsg ? `<div class="field-hint" title="${esc(it.lastMsg)}">${esc(it.lastMsg)}</div>` : ''}</td>
          <td><div class="row-actions"><input class="mono" data-s="width:200px" readonly value="${esc(pingUrl(it))}${tr("\" aria-label=\"心跳上报地址\"><button class=\"btn tiny\" type=\"button\" data-hb-copy=\"")}${esc(it.id)}${tr("\">复制</button></div></td>\n          <td class=\"num\"><div class=\"row-actions\">\n            <button class=\"btn tiny\" type=\"button\" data-hb-edit=\"")}${esc(it.id)}${tr("\">编辑</button>\n            <button class=\"btn tiny\" type=\"button\" data-hb-toggle=\"")}${esc(it.id)}">${it.enabled ? tr("停用") : tr("启用")}</button>
            <button class="btn tiny danger" type="button" data-hb-del="${esc(it.id)}${tr("\">删除</button>\n          </div></td>\n        </tr>")}`;
      }).join('')}${tr("</tbody></table></div>\n      <p class=\"field-hint\" data-s=\"margin:8px 0 0\">把上报地址配到脚本末尾（如 <code>curl -fsS -m 5 URL</code>）；固定间隔按「间隔 + 宽限」判定，填写 Cron 计划时按「下一次计划时刻 + 宽限」判定；超时触发「心跳超时未上报」告警（可在告警页调整开关、严重度与通知渠道）。</p>")}`;
  };
  const load = async () => {
    panel.innerHTML = tr("<div class=\"panel panel-pad\"><div class=\"empty\">正在读取心跳项…</div></div>");
    try { render(await adminApi('/api/admin/heartbeats')); }
    catch (e) { panel.innerHTML = `${tr("<div class=\"panel panel-pad\"><div class=\"empty\">读取心跳项失败：")}${esc(e.message)}</div></div>`; }
  };
  const openForm = (it) => {
    const isEdit = !!it;
    const dlg = openDialog(isEdit ? tr("编辑心跳项") : tr("新增心跳项"), `${tr("\n      <form id=\"hbForm\" class=\"form-grid\">\n        <label class=\"field\"><span class=\"field-label\">名称</span><input name=\"name\" required maxlength=\"60\" value=\"")}${esc(isEdit ? it.name : '')}${tr("\" placeholder=\"例如：每晚备份脚本\"></label>\n        <label class=\"field\"><span class=\"field-label\">备注（可选，最多 200 字）</span><input name=\"note\" maxlength=\"200\" value=\"")}${esc(isEdit ? (it.note || '') : '')}${tr("\" placeholder=\"例如：每天 3 点整点备份\"></label>\n        <div class=\"grid-2\">\n          <label class=\"field\"><span class=\"field-label\">心跳间隔（秒）</span><input name=\"intervalSec\" type=\"number\" min=\"1\" max=\"604800\" required value=\"")}${esc(String(isEdit ? it.intervalSec : 3600))}${tr("\"><span class=\"field-hint\">脚本多久调用一次心跳 URL</span></label>\n          <label class=\"field\"><span class=\"field-label\">宽限（秒）</span><input name=\"graceSec\" type=\"number\" min=\"0\" max=\"86400\" required value=\"")}${esc(String(isEdit ? it.graceSec : 300))}${tr("\"><span class=\"field-hint\">间隔后再等多久仍未上报才告警；0 表示无宽限</span></label>\n        </div>\n        <label class=\"field\"><span class=\"field-label\">Cron 计划（可选）</span><input name=\"schedule\" maxlength=\"120\" value=\"")}${esc(isEdit ? (it.schedule || '') : '')}${tr("\" placeholder=\"0 3 * * *（每天 03:00）\"><span class=\"field-hint\">留空按上面的固定间隔判定；填写后按 Cron 计划的下一次应执行时刻 + 宽限判定（5 段：分 时 日 月 周，支持 @daily 等预设）</span></label>\n        <div class=\"form-actions\">\n          <button class=\"btn primary\" type=\"submit\">")}${isEdit ? tr("保存修改") : tr("创建心跳项")}${tr("</button>\n          <button class=\"btn\" type=\"button\" data-close>取消</button>\n        </div>\n      </form>")}`);
    dlg.querySelector('#hbForm').onsubmit = async (e) => {
      e.preventDefault();
      const f = formData(e.target);
      const payload = { name: String(f.name || '').trim(), note: String(f.note || '').trim(), schedule: String(f.schedule || '').trim(), intervalSec: Number(f.intervalSec), graceSec: Number(f.graceSec) };
      if (!payload.name) { toast(tr("名称不能为空"), 'err'); return; }
      if (!Number.isInteger(payload.intervalSec) || payload.intervalSec < 1) { toast(tr("间隔必须是正整数秒"), 'err'); return; }
      if (!Number.isInteger(payload.graceSec) || payload.graceSec < 0) { toast(tr("宽限必须是非负整数秒"), 'err'); return; }
      const btn = e.target.querySelector('button[type=submit]');
      setBusy(btn, true);
      try {
        if (isEdit) await adminApi('/api/admin/heartbeats/' + encodeURIComponent(it.id), { method: 'PUT', body: JSON.stringify(payload) });
        else await adminApi('/api/admin/heartbeats', { method: 'POST', body: JSON.stringify(payload) });
        dlg.close();
        toast(isEdit ? tr("心跳项已更新") : tr("心跳项已创建"));
        load();
      } catch (err) { toast((isEdit ? tr("更新") : tr("创建")) + tr("失败：") + err.message, 'err'); setBusy(btn, false); }
    };
  };
  const addBtn = $('#hbAddBtn');
  if (addBtn) addBtn.onclick = () => openForm(null);
  panel.onclick = async (e) => {
    const el = e.target.closest ? e.target.closest('button') : null;
    if (!el) return;
    if (el.dataset.hbCopy) {
      const it = items.find((x) => x.id === el.dataset.hbCopy);
      if (it) copyText(pingUrl(it));
      return;
    }
    if (el.dataset.hbEdit) {
      const it = items.find((x) => x.id === el.dataset.hbEdit);
      if (it) openForm(it);
      return;
    }
    if (el.dataset.hbToggle) {
      const it = items.find((x) => x.id === el.dataset.hbToggle);
      if (!it) return;
      setBusy(el, true);
      try {
        await adminApi('/api/admin/heartbeats/' + encodeURIComponent(it.id), { method: 'PUT', body: JSON.stringify({ enabled: !it.enabled }) });
        toast(it.enabled ? tr("已停用") : tr("已启用"));
        load();
      } catch (err) { toast(tr("操作失败：") + err.message, 'err'); setBusy(el, false); }
      return;
    }
    if (el.dataset.hbDel) {
      const it = items.find((x) => x.id === el.dataset.hbDel);
      if (!it) return;
      if (!(await modalConfirm(tr("删除心跳项"), `${tr("确认删除「")}${it.name}${tr("」？其名下活跃的超时告警会一并关闭。")}`, { danger: true, okText: tr("删除") }))) return;
      try {
        await adminApi('/api/admin/heartbeats/' + encodeURIComponent(it.id), { method: 'DELETE' });
        toast(tr("已删除"));
        load();
      } catch (err) { toast(tr("删除失败：") + err.message, 'err'); }
    }
  };
  load();
}

export function bindVantageUI() {
  const panel = $('#vgPanel');
  if (!panel) return;
  let workers = [];
  let lastCmd = '';
  const workerCmd = (wk) => `rollcall-vantage -server ${location.origin} -token ${wk.token} -interval 60`;
  const render = (data) => {
    workers = data.workers || [];
    const summary = data.summary || {};
    const covered = Object.keys(summary).filter((k) => summary[k] && summary[k].total > 0).length;
    if (!workers.length) {
      panel.innerHTML = tr("<div class=\"panel panel-pad\"><div class=\"empty\">尚未配置多视角探测节点。新增后把返回的令牌与命令配到异地 VPS 运行 <code>rollcall-vantage</code>，服务列表会显示「外部视角」可达情况。</div></div>");
      return;
    }
    panel.innerHTML = `${tr("<div class=\"table-wrap\"><table class=\"vantage-table\">\n      <thead><tr><th>状态</th><th>名称</th><th>区域</th><th>最近拉取</th><th>接入命令</th><th class=\"num\">操作</th></tr></thead>\n      <tbody>")}${workers.map((wk) => {
        const age = wk.lastSeen ? (Math.floor(Date.now() / 1000) - wk.lastSeen) : 0;
        const state = !wk.enabled ? tr("<span class=\"badge mute\">已停用</span>")
          : !wk.lastSeen ? tr("<span class=\"badge mute\">等待首次拉取</span>")
            : age > 600 ? tr("<span class=\"badge warn\">超过 10 分钟无拉取</span>") : tr("<span class=\"badge ok\">在线</span>");
        return `<tr>
          <td>${state}</td>
          <td class="strong">${esc(wk.name)}</td>
          <td>${esc(wk.region || '—')}</td>
          <td data-s="font-size:11.5px">${wk.lastSeen ? esc(clock(wk.lastSeen)) : '—'}${wk.lastIp ? `<div class="field-hint mono">${esc(wk.lastIp)}</div>` : ''}</td>
          <td><div class="row-actions"><input class="mono" data-s="width:210px" readonly value="${esc(workerCmd(wk))}${tr("\" aria-label=\"worker 接入命令\"><button class=\"btn tiny\" type=\"button\" data-vg-copy=\"")}${esc(wk.id)}${tr("\">复制</button></div></td>\n          <td class=\"num\"><div class=\"row-actions\">\n            <button class=\"btn tiny\" type=\"button\" data-vg-toggle=\"")}${esc(wk.id)}">${wk.enabled ? tr("停用") : tr("启用")}</button>
            <button class="btn tiny danger" type="button" data-vg-del="${esc(wk.id)}${tr("\">删除</button>\n          </div></td>\n        </tr>")}`;
      }).join('')}${tr("</tbody></table></div>\n      <p class=\"field-hint\" data-s=\"margin:8px 0 0\">已收到 ")}${covered}${tr(" 个服务的外部视角结果。worker 二进制在 release 的 <code>rollcall-vantage-linux-&lt;arch&gt;</code>（或 <code>go build ./cmd/vantage</code>）；它只拉取探测目标并上报结果，不接收管理指令、不复用 Agent 上报通道。</p>")}`;
  };
  const load = async () => {
    panel.innerHTML = tr("<div class=\"panel panel-pad\"><div class=\"empty\">正在读取探测节点…</div></div>");
    try { render(await adminApi('/api/admin/vantages')); }
    catch (e) { panel.innerHTML = `${tr("<div class=\"panel panel-pad\"><div class=\"empty\">读取探测节点失败：")}${esc(e.message)}</div></div>`; }
  };
  const openAdd = () => {
    const dlg = openDialog(tr("新增多视角探测节点"), `${tr("\n      <form id=\"vgForm\" class=\"form-grid\">\n        <label class=\"field\"><span class=\"field-label\">名称</span><input name=\"name\" required maxlength=\"60\" placeholder=\"例如：东京探针\"></label>\n        <label class=\"field\"><span class=\"field-label\">区域（可选）</span><input name=\"region\" maxlength=\"40\" placeholder=\"例如：jp / 香港机房\"></label>\n        <p class=\"field-hint\" data-s=\"margin:0\">创建后会生成独立令牌（X-Vantage-Token），并给出 worker 启动命令。</p>\n        <div class=\"form-actions\">\n          <button class=\"btn primary\" type=\"submit\">创建并生成令牌</button>\n          <button class=\"btn\" type=\"button\" data-close>取消</button>\n        </div>\n      </form>")}`);
    dlg.querySelector('#vgForm').onsubmit = async (e) => {
      e.preventDefault();
      const f = formData(e.target);
      const btn = e.target.querySelector('button[type=submit]');
      setBusy(btn, true);
      try {
        const wk = await adminApi('/api/admin/vantages', { method: 'POST', body: JSON.stringify({ name: String(f.name || '').trim(), region: String(f.region || '').trim() }) });
        dlg.close();
        lastCmd = workerCmd(wk);
        toast(tr("探测节点已创建"));
        const d2 = openDialog(tr("worker 接入命令"), `${tr("\n          <p class=\"modal-sub\">把下面这条命令配到异地的 VPS / 容器里长期运行（令牌只在此处完整显示一次，也可在列表中复制）：</p>\n          <label class=\"field\"><span class=\"field-label\">启动命令</span><textarea id=\"vgCmdText\" rows=\"2\" readonly>")}${esc(lastCmd)}${tr("</textarea></label>\n          <div class=\"form-actions\">\n            <button class=\"btn primary\" type=\"button\" id=\"vgCmdCopy\">复制命令</button>\n            <button class=\"btn\" type=\"button\" data-close>完成</button>\n          </div>\n          <p class=\"field-hint\" data-s=\"margin:8px 0 0\">worker 只做服务探测（http/https/tcp/dns/icmp），不采集主机指标、不接收管理指令。</p>")}`);
        d2.querySelector('#vgCmdCopy').onclick = async () => {
          try { await navigator.clipboard.writeText(lastCmd); toast(tr("已复制到剪贴板")); }
          catch (_) { toast(tr("复制失败，请手动选择复制"), 'err'); }
        };
        load();
      } catch (err) { toast(tr("创建失败：") + err.message, 'err'); setBusy(btn, false); }
    };
  };
  const addBtn = $('#vgAddBtn');
  if (addBtn) addBtn.onclick = openAdd;
  panel.onclick = async (e) => {
    const el = e.target.closest ? e.target.closest('button') : null;
    if (!el) return;
    if (el.dataset.vgCopy) {
      const wk = workers.find((x) => x.id === el.dataset.vgCopy);
      if (wk) {
        try { await navigator.clipboard.writeText(workerCmd(wk)); toast(tr("已复制到剪贴板")); }
        catch (_) { toast(tr("复制失败，请手动选择复制"), 'err'); }
      }
      return;
    }
    if (el.dataset.vgToggle) {
      const wk = workers.find((x) => x.id === el.dataset.vgToggle);
      if (!wk) return;
      setBusy(el, true);
      try {
        await adminApi('/api/admin/vantages/' + encodeURIComponent(wk.id), { method: 'PUT', body: JSON.stringify({ enabled: !wk.enabled }) });
        toast(wk.enabled ? tr("已停用") : tr("已启用"));
        load();
      } catch (err) { toast(tr("操作失败：") + err.message, 'err'); setBusy(el, false); }
      return;
    }
    if (el.dataset.vgDel) {
      const wk = workers.find((x) => x.id === el.dataset.vgDel);
      if (!wk) return;
      if (!(await modalConfirm(tr("删除探测节点"), `${tr("确认删除「")}${wk.name}${tr("」？其全部探测结果会一并清除，对应令牌立即失效。")}`, { danger: true, okText: tr("删除") }))) return;
      try {
        await adminApi('/api/admin/vantages/' + encodeURIComponent(wk.id), { method: 'DELETE' });
        toast(tr("已删除"));
        load();
      } catch (err) { toast(tr("删除失败：") + err.message, 'err'); }
    }
  };
  load();
}

// loadUpdateHint 填充实例状态页的版本更新提示（-update-check 未开启时留空）。
export function loadUpdateHint() {
  const slot = $('#ucSlot');
  if (!slot) return;
  adminApi('/api/admin/update-check').then((r) => {
    if (!r || !r.enabled) { slot.innerHTML = ''; return; }
    if (r.updateAvailable && r.latest) {
      slot.innerHTML = `${tr("<div class=\"field-hint\" data-s=\"margin:8px 0 0\">发现新版本 <span class=\"mono\">")}${esc(r.latest)}${tr("</span>（当前 <span class=\"mono\">")}${esc(r.current)}</span>）：<a href="${esc(r.url || '')}${tr("\" target=\"_blank\" rel=\"noopener noreferrer\">查看发布说明</a>。升级请用 <code>rollcall-server-upgrade.sh</code>（验签 + 失败回滚），服务端不会自动替换二进制。</div>")}`;
    } else if (r.error) {
      slot.innerHTML = `${tr("<div class=\"field-hint\" data-s=\"margin:8px 0 0\">更新检查：")}${esc(r.error)}</div>`;
    } else {
      slot.innerHTML = `${tr("<div class=\"field-hint\" data-s=\"margin:8px 0 0\">已是最新版本 <span class=\"mono\">")}${esc(r.current)}${tr("</span>（只提示，不自动升级；查询自 GitHub Releases）。</div>")}`;
    }
  }).catch(() => {});
}
