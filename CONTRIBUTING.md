# Contributing to Rollcall

Thanks for considering a contribution! Rollcall is a zero-dependency Go project with an embedded, build-less frontend. Bug reports, documentation fixes, translations, tests and code are all welcome.

中文贡献者请直接看文末的「中文速览」；其余章节为英文完整说明。

## Ground rules

- **Be respectful** — see [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md).
- **Security first** — never open a public issue for vulnerabilities. Follow [SECURITY.md](SECURITY.md).
- **Zero runtime dependencies** — the server, agent and tools must build with the Go standard library only; `go.mod` has no `require` entries. Prefer stdlib solutions; if a dependency seems unavoidable, open an issue to discuss it first (the default answer is no).
- **The agent stays read-only** — `cmd/agent` must never import `os/exec` or call `net.Listen`, and the server must never push commands to nodes. Changes that need code execution on monitored hosts are out of scope by design.
- **Strict CSP** — the embedded frontend has no inline `style="..."` or inline `<script>`; dynamic styles go through `data-s="..."` attributes and are applied by the shared helper.
- **Chinese documentation** — most docs and code comments are in Simplified Chinese. Bilingual or English improvements are welcome; keep version numbers and assertion counts consistent with the automated doc guards.

## Development setup

Requirements:

- Go **1.27.5+** (matches `go.mod` and CI)
- Node.js **22+** (only for `tools/` and `monitor-panel/`; there is no `npm install` step)
- `git`, `make`; `gcc` only if you want to run `go test -race`
- A Chromium/Chrome binary only if you want to run the browser UI checks

```bash
git clone https://github.com/motao123/rollcall.git
cd rollcall

# Build
make server          # ./rollcall-server
make agent           # ./rollcall-agent
make linux           # all cross-compiled release artifacts into dist/

# Run a demo instance (temporary data directory, seeded sample data)
ROLLCALL_ADMIN_PASSWORD='demo-password-1234' \
  ./rollcall-server -demo -addr 127.0.0.1:19080
```

Open <http://127.0.0.1:19080>, sign in as `admin` / `demo-password-1234`.

## Tests and checks

Run these before opening a pull request — they mirror CI:

```bash
make fmt                                # gofmt -s -w .
make vet                                # go vet ./...
go test ./...                           # unit tests (612+ test functions)
go test -race ./...                     # concurrency regressions (needs gcc)

# Frontend / documentation guards (runtime has no build step; ESLint is a devDependency only)
npm ci && npm run lint:js               # ESLint on admin ES modules + Node tool scripts (0 problems)
node tools/check-contrast.mjs           # WCAG 2.1 contrast gate on design tokens
node tools/frontend-unit.mjs            # runtime unit checks + docs/version guards
for f in internal/web/dist/*.js monitor-panel/build.mjs tools/*.mjs; do node --check "$f"; done
node monitor-panel/build.mjs --check    # generated monitor.* matches monitor-panel/index.html

# Optional: browser invariants against a running demo server (native CDP, needs Chrome/Chromium)
RCP_PASSWORD=demo-password-1234 node tools/ui-check.mjs http://127.0.0.1:19080

# Optional: build the static docs site into site/dist/ (pass an OpenAPI spec dumped from a running server)
curl -fsS http://127.0.0.1:19080/api/v1/openapi.json -o /tmp/openapi.json
node site/build.mjs --spec /tmp/openapi.json
```

CI additionally runs `go test -coverprofile`, `govulncheck`, staticcheck (advisory), a Windows test job and a multi-arch Docker build. See [`.github/workflows/ci.yml`](.github/workflows/ci.yml).

## Where things live

| Path | What it contains |
|---|---|
| `cmd/{server,agent,mcp,vantage,rollsign}` | Executable entry points |
| `internal/web` | HTTP routes, auth levels, API handlers, status pages, acting as the single registration point for routes (`routes()` in `web.go`) |
| `internal/web/dist` | Embedded admin SPA, status page and monitor page (classic scripts loaded in a fixed order by `index.html`) |
| `internal/store` | In-memory state plus atomic JSON snapshot persistence |
| `internal/alert`, `notify`, `outbox` | Rule evaluation, notification channels/plugins, persistent delivery queue |
| `internal/probe`, `collect`, `heartbeat`, `vantage` | Server-side probes, agent collection, push heartbeats, multi-vantage workers |
| `internal/auth`, `webauthn` | Sessions, PBKDF2 admin credentials, TOTP, Passkey (ES256) |
| `docs/` | Architecture, operations, release checklist, comparison reports |
| `tools/` | Re-runnable verification tools used by CI and maintainers |

Read [`docs/architecture.md`](docs/architecture.md) before changing routes, persistence, the embedded frontend or the verification matrix.

## Adding features — the usual checklists

- **New HTTP route**: register it in the `routes()` table with an explicit auth level (`authPublic`, `authLogin`, `authNodeToken`, `authReadonly`, `authAdmin`). Startup validates the table; new public assets must be registered explicitly or they will be swallowed by the protected root when `-auth` is enabled. Update `internal/web/openapi.go` if it is part of `/api/v1`.
- **New frontend script**: keep the load order in `index.html` (shared global lexical scope); add the file to the `appBundle()` list in `internal/web/frontend_src_test.go`; avoid `style="..."` attributes (use `data-s="..."` helpers).
- **New server flag**: prefer an explicit `flag` with a clear Chinese description; for container-friendly flags, also wire a `ROLLCALL_*` env default in `cmd/server/main.go` (explicit flags always win) and document it in `deploy/rollcall.env.example` and `README_EN.md`.
- **New design token / color**: edit `internal/web/dist/tokens.css` only, then run `node tools/check-contrast.mjs` and `node tools/frontend-unit.mjs` (three surfaces share the tokens).
- **Changing tests or UI assertions**: update the assertion counts in `docs/architecture.md` / `docs/release-checklist.md` if you add or remove `sess.ok(` checks — `frontend-unit.mjs` enforces that docs match code.
- **Persistence schema changes**: bump/migrate within `internal/store` and keep backward compatibility for old snapshots; add a regression test that loads the previous format. `state.json` corruption must never silently start with an empty database.
- **New notification channel**: follow `internal/notify/channels_extra.go`; never log secrets or response bodies (status codes / platform error codes only); add an `httptest` unit test.

## Commit messages and pull requests

Commit subjects follow the existing `type(scope): summary` style (`feat`, `fix`, `docs`, `ci`, `test`, `refactor`, `build`), in Chinese or English. Keep each PR focused; describe the problem, the approach and the verification commands you ran. Fill in the pull request template.

## 中文速览

1. **环境**：Go 1.27.5+、Node 22+、git、make；只有 `go test -race` 需要 gcc。项目没有 `npm install`，也没有第三方 Go 依赖。
2. **本地起演示**：`make server && ROLLCALL_ADMIN_PASSWORD='demo-password-1234' ./rollcall-server -demo -addr 127.0.0.1:19080`，浏览器打开 `http://127.0.0.1:19080`。
3. **提交前自检**：`make fmt && make vet && go test ./...`，再跑
   `node tools/check-contrast.mjs`、`node tools/frontend-unit.mjs`、`node monitor-panel/build.mjs --check`
   和 `for f in internal/web/dist/*.js tools/*.mjs; do node --check "$f"; done`。有 Chrome 时可再跑 `tools/ui-check.mjs`。
4. **硬约束**：Agent 不引入 `os/exec`、不 `net.Listen`、服务端不下发命令；运行期零第三方依赖；前端禁止内联 `style=`/内联脚本（用 `data-s="..."` 辅助函数）；新路由必须在 `routes()` 表登记鉴权级别；新公开静态资源要显式登记；管理台为原生 ES 模块（`index.html` 仅以 `type="module"` 加载入口 `/app.js`），模块间必须显式 `import`/`export`，禁止回退到经典脚本的全局词法共享；新增模块须被某模块 `import`，导入/导出须被实际引用（`frontend-unit` 校验无空导入与死 export），并同步 `frontend_src_test.go` 的清单。
5. **改测试断言数**要同步更新 `docs/architecture.md` / `docs/release-checklist.md` 中的「共 N 条断言」，否则 `tools/frontend-unit.mjs` 的文档护栏会失败。
6. **改存储 schema** 必须兼容旧快照并补一条读取旧格式的回归测试；快照损坏时绝不能静默以空库启动。
7. 提交信息沿用 `feat(scope): 摘要` / `fix(scope): 摘要` 风格；PR 请说明问题、方案与已跑过的验证命令。安全问题请走私密渠道（见 [SECURITY.md](SECURITY.md)），不要开公开 Issue。
