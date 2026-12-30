import { tr } from './app-i18n.js';
/* Rollcall 管理台模块：节点接入 / 导入结果 / 升级 / 远程恢复辅助
 * 零构建链（go:embed 直接分发）。原生 ES 模块：index.html 仅加载入口 /app.js，其余模块通过显式 import 声明依赖。
 */

import { api, bytes, esc, setBusy, state } from './app-core.js';
import { adminApi, checkbox, formData, selectField, toast } from './app-admin.js';
import { modalConfirm, openDialog } from './app-statuspage.js';

import { viewSettings } from './app-settings-view.js';

function isLoopbackHost(hostname) {
  return hostname === '127.0.0.1' || hostname === 'localhost' || hostname === '::1' || hostname === '[::1]';
}

// 安装脚本对非回环明文 HTTP 强制要求 --allow-insecure（下载即 root 执行）。
export function installInsecureFlag(base) {
  let host = '';
  try { host = new URL(base).hostname; } catch (e) { return ''; }
  return base.startsWith('http://') && !isLoopbackHost(host) ? '--allow-insecure ' : '';
}

function agentServerURL() {
  const configured = (state.panelLink || '').trim().replace(/\/+$/, '');
  return configured || location.origin;
}

// showNodeUpgrade：给出一台机器的 Agent 升级命令。
//
// 为什么不是「点一下就远程升级」：本产品的硬边界是 Agent 只读、单向、
// 服务端不下发指令 —— 攻击面从任意 RCE 降为「只能伪造指标」。升级因此
// 只能给出在目标机器上执行的命令（与「接入」同理）。
// 命令走控制端自己的 install.sh --upgrade：脚本内 uname -m 自动识别架构、
// 下载后校验 SHA-256、替换二进制并重启，配置文件与令牌保持不变。
export async function showNodeUpgrade(n) {
  const base = agentServerURL();
  const cmd = `curl -fsSL ${base}/agent/install.sh | sh -s -- --upgrade`;
  const cur = n.agentVersion || tr("未上报");
  // 目标版本：列表接口不带 serverVersion（只有详情接口带），
  // state.serverVersion 也只在设置页加载过 —— 直接打开节点页时两者都可能是空。
  // 这里补一次详情请求（单台、走缓存，代价可忽略），拿不到就不写死错误文案。
  let target = n.serverVersion || state.serverVersion || '';
  if (!target) {
    try {
      const d = await api('/api/nodes/' + encodeURIComponent(n.id));
      target = (d && d.serverVersion) || '';
    } catch (err) { /* 拿不到就退化为不显示目标版本 */ }
  }
  const verLine = target
    ? `${tr("当前 <span class=\"mono\">")}${esc(cur)}${tr("</span> → 目标 <span class=\"mono\">")}${esc(target)}${tr("</span>（控制端版本）。")}`
    : `${tr("当前 <span class=\"mono\">")}${esc(cur)}${tr("</span>。升级后与控制端版本一致。")}`;
  const dlg = openDialog(tr("升级 Agent · ") + n.name, `
    <p class="modal-sub">${verLine}${tr("</p>\n    <div class=\"field\">\n      <span class=\"field-label\">在 ")}${esc(n.name)}${tr(" 上以 root 执行</span>\n      <pre class=\"code\" data-s=\"max-height:120px;overflow:auto;word-break:break-all\">")}${esc(cmd)}${tr("</pre>\n    </div>\n    <div class=\"field-hint\">脚本会：识别架构 → 从控制端下载 Agent → 校验 SHA-256 → 替换 /usr/local/bin/rollcall-agent → 重启服务。配置与上报令牌不受影响。</div>\n    <div class=\"field-hint\">多台设备建议先用「加入升级清单」建立批次（只做进度跟踪），再逐台执行命令；清单会按 Agent 版本自动计算完成数。</div>\n    <div class=\"form-actions\">\n      <button class=\"btn\" type=\"button\" data-close>关闭</button>\n      <button class=\"btn primary\" type=\"button\" id=\"upCmdCopy\">复制命令</button>\n    </div>")}`);
  const copyBtn = dlg.querySelector('#upCmdCopy');
  if (copyBtn) {
    copyBtn.onclick = async () => {
      try {
        await navigator.clipboard.writeText(cmd);
        toast(tr("已复制升级命令"));
      } catch (err) {
        toast(tr("复制失败，请手动选中命令文本"), 'err');
      }
    };
  }
}

// showAgentConfig 展示（或轮换后重新展示）节点接入指引
// showImportResult 展示批量导入结果：每台的接入命令 + 被跳过的行。
// 用弹窗而不是页面内嵌块：导入后要刷新节点列表，内嵌块会被重渲染清掉；
// 而这批命令正是用户接下来要逐台粘贴的东西，不能刷一下就没。
// timezoneLabel 把服务器时区显示成一眼能懂的形式。
// time.Local.String() 在 TZ 未设置时是 "Local"，单看它无法判断实际时区，
// 所以带上偏移："Local (UTC+0)" / "Asia/Shanghai (UTC+8)"。
export function timezoneLabel() {
  const name = state.timezone || tr("跟随系统");
  const off = state.timezoneOffsetMin;
  if (off === null || off === undefined) return name;
  const sign = off < 0 ? '-' : '+';
  const abs = Math.abs(off);
  const h = Math.floor(abs / 60);
  const m = abs % 60;
  return `${name} (UTC${sign}${h}${m ? ':' + String(m).padStart(2, '0') : ''})`;
}

export function showImportResult(r) {
  const created = r.created || [];
  const skipped = r.skipped || [];
  const cmds = created.map((c) => `# ${c.name}
${c.command}`).join('\n');
  const winCmds = created.map((c) => `# ${c.name}\n${c.windowsCommand || ''}`).filter((x) => x.split('\n').length > 1).join('\n');
  const dlg = document.createElement('div');
  dlg.className = 'modal-mask';
  dlg.innerHTML = `${tr("<div class=\"modal\" data-s=\"max-width:720px\">\n    <div class=\"modal-title\">批量导入结果</div>\n    <p class=\"modal-sub\">已创建 <b>")}${created.length}${tr("</b> 个节点")}${skipped.length ? `${tr("，跳过 <b>")}${skipped.length}${tr("</b> 行")}` : ''}${tr("。\n      把下面的命令逐条贴到对应服务器的 root shell（每台一条，已含该节点自己的令牌）。</p>\n    ")}${created.length ? `<pre class="code" data-s="max-height:240px;overflow:auto">${esc(cmds)}${tr("</pre>\n      <div class=\"form-actions\" data-s=\"justify-content:flex-start\">\n        <button class=\"btn tiny\" id=\"copyImportCmds\" type=\"button\">复制全部命令</button>\n      </div>")}` : ''}
    ${winCmds ? `<p class="modal-sub" data-s="margin:10px 0 4px">${esc(tr("Windows（PowerShell 5.1+，管理员）"))}</p>
      <pre class="code" data-s="max-height:200px;overflow:auto">${esc(winCmds)}</pre>
      <div class="form-actions" data-s="justify-content:flex-start">
        <button class="btn tiny" id="copyImportWinCmds" type="button">${esc(tr("复制 Windows 命令"))}</button>
      </div>` : ''}
    ${skipped.length ? `${tr("<p class=\"modal-sub\" data-s=\"color:var(--warn)\">跳过的行：<br>")}${skipped
      .map((x) => `${tr("第 ")}${x.index + 1}${tr(" 行 ")}${esc(x.name || tr("(空)"))} — ${esc(x.reason)}`).join('<br>')}</p>` : ''}${tr("\n    <div class=\"form-actions\"><button class=\"btn primary\" id=\"importDone\" type=\"button\">完成</button></div>\n  </div>")}`;
  document.body.appendChild(dlg);
  const close = () => { dlg.remove(); viewSettings(); };
  dlg.querySelector('#importDone').onclick = close;
  dlg.onclick = (e) => { if (e.target === dlg) close(); };
  const cb = dlg.querySelector('#copyImportCmds');
  if (cb) {
    cb.onclick = async () => {
      await navigator.clipboard.writeText(cmds);
      toast(tr("已复制 ") + created.length + tr(" 条命令"));
    };
  }
  const wcb = dlg.querySelector('#copyImportWinCmds');
  if (wcb) {
    wcb.onclick = async () => {
      await navigator.clipboard.writeText(winCmds);
      toast(tr("已复制 Windows 接入命令"));
    };
  }
}

export function showAgentConfig(node) {
  const server = agentServerURL();
  let host = '';
  try { host = new URL(server).hostname; } catch (e) { host = ''; }
  const insecure = server.startsWith('http://') && !isLoopbackHost(host);
  // 明文 HTTP 下安装脚本要求显式 --allow-insecure，否则拒绝以 root 执行下载的二进制。
  const oneCmd = `curl -fsSL ${server}/agent/install.sh | sh -s -- ${insecure ? '--allow-insecure ' : ''}${server} ${node.id} ${node.token}`;
  let winCmd = '';
  const cfg = JSON.stringify({
    server,
    nodeId: node.id,
    token: node.token,
    interval: 30,
  }, null, 2);

  const manual = `${tr("# 手动安装（脚本不可用时的备选路径）\ninstall -m 0755 rollcall-agent /usr/local/bin/rollcall-agent\ninstall -d -m 0700 /etc/rollcall\n# 将下面的 JSON 写入 /etc/rollcall/agent.json（权限 0600）\n# systemd 单元模板：curl -fsSLO https://raw.githubusercontent.com/motao123/rollcall/main/deploy/rollcall-agent.service\nsystemctl enable --now rollcall-agent")}`;

  const dlg = document.createElement('div');
  dlg.className = 'modal-mask';
  dlg.innerHTML = `${tr("<div class=\"modal\" data-s=\"max-width:640px\">\n    <div class=\"modal-title\">节点接入 · ")}${esc(node.name || node.id)}${tr("</div>\n    <p class=\"modal-sub\">在目标服务器的 root shell 里执行这一行，Agent 会自动下载、注册为 systemd 服务并开始上报：</p>\n    <div class=\"onecmd\">\n      <pre class=\"code\" id=\"oneCmdText\">")}${esc(oneCmd)}${tr("</pre>\n      <button class=\"btn primary\" id=\"copyCmd\" type=\"button\">复制命令</button>\n    </div>\n    <p class=\"modal-sub\" id=\"agentDirCheck\" hidden></p>\n    <p class=\"modal-sub\" id=\"tlsPinLine\" hidden></p>\n    <p class=\"modal-sub\" data-s=\"margin-top:10px\">脚本会自动识别架构（amd64/arm64）；明文 HTTP 场景需显式加 --allow-insecure（上方命令已按当前地址自动补上）才会继续安装。约 30 秒后面板即可看到该节点。</p>\n    ")}<div class="field" data-s="margin-top:12px">
      <span class="field-label">${esc(tr("Windows（PowerShell 5.1+，管理员）"))}</span>
      <pre class="code" id="winCmdText" data-s="max-height:120px;overflow:auto;word-break:break-all">${esc(tr("正在生成 Windows 接入命令…"))}</pre>
      <button class="btn" id="copyWinCmd" type="button">${esc(tr("复制 Windows 命令"))}</button>
    </div>
    ${insecure ? tr("<p class=\"modal-sub\" data-s=\"color:var(--warn)\">注意：控制端当前是明文 HTTP，节点令牌会在链路上明文传输。长期使用建议上 TLS 或保持隧道。</p>") : ''}${tr("\n    <details data-s=\"margin-top:12px\">\n      <summary class=\"modal-sub\" data-s=\"cursor:pointer\">手动安装（备选）</summary>\n      <pre class=\"code\" data-s=\"margin-top:8px\">")}${esc(manual)}</pre>
      <pre class="code" id="manualCfg">${esc(cfg)}${tr("</pre>\n    </details>\n    <p class=\"modal-sub\" data-s=\"color:var(--warn)\">令牌等同于该节点的上报凭据：轮换后旧令牌立即失效，需同步更新 agent.json 并重启 Agent。</p>\n    <div class=\"form-actions\">\n      <button class=\"btn danger\" id=\"rotateTok\" type=\"button\">轮换令牌</button>\n      <button class=\"btn primary\" id=\"dlgOk\">完成</button>\n    </div>\n  </div>")}`;
  document.body.appendChild(dlg);
  const close = () => dlg.remove();
  dlg.querySelector('#dlgOk').onclick = close;
  dlg.onclick = (e) => { if (e.target === dlg) close(); };
  // 异步探测 Agent 分发是否启用：未配置 -agent-dir 时，上面这条命令会在
  // 下载步失败。与其让用户跑完再读报错，弹窗直接给指引（含正确顺序）。
  // 探测用任意合法 arch 即可——未启用时与 arch 无关地 404。
  fetch(`${server}/agent/download.sha256?arch=amd64`, { cache: 'no-store' })
    .then((r) => {
      if (r.ok) return;
      const p = dlg.querySelector('#agentDirCheck');
      if (!p) return;
      p.hidden = false;
      p.style.color = 'var(--warn)';
      p.textContent = tr("⚠ 服务端未启用 Agent 分发（启动参数 -agent-dir 未配置），上面的命令会下载失败。在服务端启动参数追加 -agent-dir <目录>、把 rollcall-agent-linux-<arch> 放进该目录并重启服务端后，这条命令即可使用；此前可先用下方「手动安装」。");
    })
    .catch(() => {});
  // 控制端证书指纹：Agent 装了它就会校验服务端身份，而不是盲信任何自签证书。
  // 显示出来是为了让安装者能人工核对——首次安装时链路若已被控制，
  // 脚本取到的指纹也会被替换，那是 TOFU 的固有盲区，只能靠人看。
  fetch(`${server}/agent/tls-pin`, { cache: 'no-store' })
    .then((r) => (r.ok ? r.text() : ''))
    .then((t) => {
      const pin = (t || '').trim();
      if (!pin) return;
      const line = dlg.querySelector('#tlsPinLine');
      const pre = dlg.querySelector('#manualCfg');
      if (line) {
        line.hidden = false;
        line.innerHTML = `${tr("服务端证书指纹 <code class=\"mono\">")}${esc(pin)}</code>` +
          `${tr("<br>安装脚本会自动写进 agent.json；Agent 会拒绝指纹不符的控制端。换证书后需同步更新各节点配置。")}`;
      }
      if (pre) {
        pre.textContent = JSON.stringify({
          server, nodeId: node.id, token: node.token, interval: 30, serverCertPin: pin,
        }, null, 2);
      }
    })
    .catch(() => {});
  dlg.querySelector('#copyCmd').onclick = async (ev) => {
    try {
      await navigator.clipboard.writeText(oneCmd);
      ev.target.textContent = tr("已复制 ✓");
      setTimeout(() => { ev.target.textContent = tr("复制命令"); }, 1800);
    } catch (e) {
      // 非 https / 无剪贴板权限时退化为选中文本
      const range = document.createRange();
      range.selectNodeContents(dlg.querySelector('#oneCmdText'));
      const sel = getSelection(); sel.removeAllRanges(); sel.addRange(range);
      toast(tr("已选中命令文本，请 Ctrl+C 复制"));
    }
  };
  const winBtn = dlg.querySelector('#copyWinCmd');
  if (winBtn) {
    winBtn.onclick = async (ev) => {
      if (!winCmd) { toast(tr("Windows 接入命令尚未生成"), 'err'); return; }
      try {
        await navigator.clipboard.writeText(winCmd);
        ev.target.textContent = tr("已复制 Windows 接入命令");
        setTimeout(() => { ev.target.textContent = tr("复制 Windows 命令"); }, 1800);
      } catch (e) {
        const range = document.createRange();
        range.selectNodeContents(dlg.querySelector('#winCmdText'));
        const sel = getSelection(); sel.removeAllRanges(); sel.addRange(range);
        toast(tr("已选中命令文本，请 Ctrl+C 复制"));
      }
    };
  }
  adminApi('/api/admin/nodes/' + encodeURIComponent(node.id) + '/install-command?os=windows')
    .then((r) => {
      winCmd = (r && r.command) || '';
      const pre = dlg.querySelector('#winCmdText');
      if (pre) pre.textContent = winCmd || tr("获取 Windows 接入命令失败");
    })
    .catch(() => {
      const pre = dlg.querySelector('#winCmdText');
      if (pre) pre.textContent = tr("获取 Windows 接入命令失败");
    });
  dlg.querySelector('#rotateTok').onclick = async (ev) => {
    if (!(await modalConfirm(tr("轮换节点令牌"),
      tr("确认轮换该节点的令牌？旧令牌会立即失效，现有 Agent 将停止上报，直到更新配置。"),
      { danger: true, okText: tr("轮换") }))) return;
    setBusy(ev.target, true);
    try {
      const updated = await adminApi('/api/admin/nodes/' + encodeURIComponent(node.id) + '/rotate-token', { method: 'POST' });
      close();
      showAgentConfig(updated);
      toast(tr("令牌已轮换，请更新节点配置"));
    } catch (err) {
      setBusy(ev.target, false);
      toast(tr("轮换失败：") + err.message, 'err');
    }
  };
}

// openRemoteRestoreDialog 列出远端备份并恢复到本机（先下载、解密校验，再整体覆盖配置）。
export function openRemoteRestoreDialog() {
  (async () => {
    let items = [];
    try {
      const r = await adminApi('/api/admin/backup/remote/list');
      items = r.items || [];
    } catch (e) {
      toast(tr("读取远端备份列表失败：") + e.message, 'err');
      return;
    }
    if (!items.length) { toast(tr("远端还没有备份文件"), 'err'); return; }
    const dlg = openDialog(tr("从远端恢复备份"), `${tr("\n      <p class=\"modal-sub\">下载远端备份并用备份密码解密，然后与「导入配置备份」一样整体覆盖当前配置（节点、探测、规则、设置与聚合历史）。恢复前建议先做一次本地备份。</p>\n      <form id=\"rbRestoreForm\" class=\"form-grid\">\n        ")}${selectField(tr("远端备份文件"), 'rbName', items[0].name, items.map((o) => ({ v: o.name, t: o.name + ' · ' + bytes(o.size || 0) })))}${tr("\n        <label class=\"field\"><span class=\"field-label\">备份密码</span><input name=\"rbRestorePass\" type=\"password\" autocomplete=\"off\" required></label>\n        ")}${checkbox(tr("我确认恢复会覆盖当前配置"), 'rbRestoreConfirm', false)}${tr("\n        <div class=\"form-actions\">\n          <button class=\"btn danger\" type=\"submit\">下载并恢复</button>\n          <button class=\"btn\" type=\"button\" data-close>取消</button>\n        </div>\n      </form>")}`);
    dlg.querySelector('#rbRestoreForm').onsubmit = async (e) => {
      e.preventDefault();
      const ck = e.target.querySelector('[name=rbRestoreConfirm]');
      if (!ck || !ck.checked) { toast(tr("请先勾选确认"), 'err'); return; }
      const f = formData(e.target);
      const btn = e.target.querySelector('button[type=submit]');
      setBusy(btn, true);
      try {
        const r = await adminApi('/api/admin/backup/remote/restore', {
          method: 'POST',
          body: JSON.stringify({ name: f.rbName, password: f.rbRestorePass, confirm: true }),
        });
        dlg.close();
        toast(tr("已从远端恢复：") + (r.nodes || 0) + tr(" 节点 / ") + (r.services || 0) + tr(" 服务 / ") + (r.rules || 0) + tr(" 规则"));
        viewSettings();
      } catch (err) {
        toast(tr("恢复失败：") + err.message, 'err');
        setBusy(btn, false);
      }
    };
  })();
}
