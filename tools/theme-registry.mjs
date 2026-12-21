// 生成官方主题市场注册表 themes/index.json（v1.73.0）。
// 源：examples/themes/<name>/（theme.json + status.css/status.js + README.md）。
// 摘要规范（与 cmd/theme/market.go 的 themeDigest 一致）：
//   sha256 = SHA256( Σ 按路径排序的 (path + "\n" + content + "\n") )
// 用法：node tools/theme-registry.mjs [--check]
import fs from 'fs';
import path from 'path';
import crypto from 'crypto';
import { fileURLToPath } from 'url';

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const SRC = path.join(ROOT, 'examples', 'themes');
const OUT = path.join(ROOT, 'themes', 'index.json');
const ALLOWED = ['theme.json', 'status.css', 'status.js', 'README.md'];
const checkOnly = process.argv.includes('--check');

function digest(files) {
  const h = crypto.createHash('sha256');
  for (const n of Object.keys(files).sort()) {
    h.update(n + '\n');
    h.update(files[n]);
    h.update('\n');
  }
  return h.digest('hex');
}

const themes = [];
if (fs.existsSync(SRC)) {
  for (const name of fs.readdirSync(SRC).sort()) {
    const dir = path.join(SRC, name);
    if (!fs.statSync(dir).isDirectory()) continue;
    const manifestPath = path.join(dir, 'theme.json');
    if (!fs.existsSync(manifestPath)) continue;
    const manifest = JSON.parse(fs.readFileSync(manifestPath, 'utf8'));
    const files = {};
    for (const fn of ALLOWED) {
      const p = path.join(dir, fn);
      if (fs.existsSync(p) && fs.statSync(p).isFile()) files[fn] = fs.readFileSync(p, 'utf8');
    }
    themes.push({
      name: manifest.name || name,
      title: manifest.title || name,
      description: manifest.description || '',
      version: manifest.version || '1.0.0',
      author: manifest.author || '',
      homepage: manifest.homepage || '',
      sha256: digest(files),
      files,
    });
  }
}
const registry = { schema: 1, updatedAt: new Date().toISOString().slice(0, 10), themes };
const text = JSON.stringify(registry, null, 2) + '\n';
if (checkOnly) {
  const cur = fs.existsSync(OUT) ? fs.readFileSync(OUT, 'utf8') : '';
  // 忽略 updatedAt 差异（日期变化不算漂移）
  const norm = (s) => s.replace(/"updatedAt": "[^"]*"/, '');
  if (norm(cur) !== norm(text)) {
    console.error('themes/index.json 已过期：请运行 node tools/theme-registry.mjs');
    process.exit(1);
  }
  console.log('theme registry ok:', themes.length, 'themes');
  process.exit(0);
}
fs.mkdirSync(path.dirname(OUT), { recursive: true });
fs.writeFileSync(OUT, text, 'utf8');
console.log('wrote themes/index.json:', themes.length, 'themes');
