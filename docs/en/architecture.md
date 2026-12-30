# Rollcall Architecture (v1.81.0)

This document describes the v1.81.0 architecture for maintainers, reviewers and operators troubleshooting the system: process boundaries, data flow, persistence, the HTTP route/authorization model, the new v1.81 subsystems, startup, capacity, compatibility, and how the implementation is verified. It complements the [English feature manual](manual.md), [operations manual](operations.md), [security notes](security.md), and [release checklist](release-checklist.md); the Chinese reference architecture (with the full historical change log) is [`docs/architecture.md`](../architecture.md).

The scope is the single-instance Rollcall control plane and its helpers. Rollcall is not a multi-tenant or horizontally scaled system; that is an explicit design choice.

## 1. Binaries

| Binary | Responsibility | Key constraints |
|---|---|---|
| `rollcall-server` | Receives Agent reports; stores state/history; evaluates alerts; runs probes; serves UI/API/status pages; handles backups, audit, SLA, GitOps, theme packs, optional HTTP MCP. | The only process that listens or persists data. Single process, single instance (data-directory lock). |
| `rollcall-agent` | Read-only metric collection and one-way POST reporting (Linux, Windows amd64, macOS, FreeBSD). | Does not import `os/exec`, does not listen, accepts no commands. Self-update and `-rollback` on Linux and Windows; macOS/FreeBSD manual only. Windows uses a same-directory helper for self-update. |
| `rollcall-vantage` | Optional multi-viewpoint probe worker. | Pulls enabled services from `/api/vantage/targets`; reports results with `X-Vantage-Token`; not the Agent channel; no management commands; no inbound listener. |
| `rollcall-mcp` | Local stdio MCP client. | Uses a read-scope token; shares the 11 read-only tools; no node access. |
| `rollcall-theme` | Theme pack CLI (`init`, `validate`, `list`, `search`, `install`). | Local files/registry; validation reuses `internal/themepack`; `search`/`install` use the registry URL or a local file. |
| `rollsign` | Ed25519 signing tool. | Signs server release artifacts (8 server `.sig` files) and Agent update manifests. Private keys stay on the signing machine. |

Release binaries: 32 (server ×4, server-sqlite ×4, agent Linux ×4 + macOS ×2 + FreeBSD ×1 + Windows ×1, mcp ×4, vantage ×4, theme ×4, rollsign ×4). Agents and tools are not release-signed; all are covered by `SHA256SUMS` (32 lines).

## 2. Data flow

```
                  ┌──────────────────────────────────────────────────────────────┐
 Linux/Windows/   │  rollcall-server                                             │
 macOS/FreeBSD ──▶│  POST /api/report (X-Node-Token, optional HMAC signature,    │
 Agent (read-only)│  X-Agent-Caps, X-Agent-Version)                              │
                  │      │                                                      │
                  │      ├─▶ store: state.json / history.json / series / SLA     │
                  │      │   ├─ container lifecycle diff (per report)            │
                  │      │   ├─ service availability samples + hourly SLA map    │
                  │      │   └─ in-memory ring + 1m/5m/1h aggregation             │
                  │      ├─▶ alert engine (15 s loop) ─▶ persistent outbox ─▶ notify│
                  │      │      └─ self-checks, heartbeats, container events      │
                  │      ├─▶ probe runner (9 types) ─▶ store; multi-step flows   │
                  │      ├─▶ backupjob / offsite (WebDAV, S3)                    │
                  │      └─▶ web/API ─▶ /api/*, /api/v1/*, SSE, /metrics, CSV,  │
                  │                    /status, /monitor, /mcp (optional)         │
                  └──────────────────────────────────────────────────────────────┘
```

- **Collection:** `internal/collect` (Linux `/proc`, `/sys`, Docker cgroup/config, hwmon fans, ZFS procfs/statfs; Windows Win32 APIs + SMART; macOS/FreeBSD sysctl/statfs). Non-Linux core metrics are compile-time specific and never fabricated. v1.81 adds fans/ZFS and container lifecycle fields.
- **Reporting:** `REPORT` is a single JSON body decoded with unknown fields rejected; the body cap is 64 KiB. New v1.81 fields are forwarded by `X-Agent-Caps` and added to the JSON body, so the server must be upgraded first.
- **Storage:** `*store.Store` is the single production implementation. `web`, `alert` and `backupjob` declare minimal consumer-side interfaces (e.g. `web.storeAPI`, `alert.storeAPI`) so tests can inject fakes; `*store.Store` satisfies them. Serialization and writes use `internal/atomicfile` (temp → fsync → rename → best-effort dir fsync); `internal/instancelock` takes `-data/.instance.lock`.
- **Alerts/notifications:** `alert` evaluates and enqueues; `outbox` persists retries; `notify` delivers through channels or trusted local plugins. Event subscriptions (`internal/eventsub`) publish signed webhooks; notification/OIDC/SSO/webhook outbound traffic uses `netguard`, while `-allow-private-notify` expands it explicitly.
- **Probes:** `internal/probe` validates targets and runs them through `netguard`; legacy single-request fields and new assertions/steps share the same runner. Results are recorded via `store.AddServiceResult`, which also feeds the v1.81 service hourly SLA summaries. Heartbeats use a public token URL; vantage workers are separate.
- **Control-plane self-checks:** `alert` also evaluates `self_*` rules (`__control__` virtual node, not in Nodes/public pages): data-disk free, last save age, backup failures, notification queue failures.
- **Theme packs:** `<data>/themes/<name>/` static files validated by `internal/themepack`; `web/theme.go` injects `status.css`/`status.js` into the public page; the v1.81 official gallery embeds five themes and installs them via `/api/admin/theme-packs` without network access.
- **MCP (optional):** `web/mcp_http.go` exposes `POST /mcp` (and GET/DELETE with `-mcp-sse`), reusing `mcpserver.HandleJSONRPC` and 11 read-only tools. Tools call the real `s.Handler()` in-process over a test transport; tokens, path allowlists, IP allowlists, roles and `api.read`/`mcp.call` auditing still apply.
- **GitOps:** `web/gitops.go` uses existing store/admin validation primitives (no store redesign) to validate a complete JSON document, diff resources, and apply in dependency order. Export reads the same store view; secrets are redacted to `${KEEP}`.
- **SLA:** `web/sla.go` computes reports from retained 1h node history and the persistent per-service UTC hourly summary; `web/sla.go` + `routes_sla.go` serve JSON/CSV/HTML. No writes, no public exposure.

## 3. Persistence and storage layout

```
<data>/
├── .instance.lock                 single-instance lock (not storage-stat/backup-enumerated)
├── state.json                     main snapshot (gzip JSON, schema 5)
├── history.json                   aggregate history (schema 4; 1m/5m/1h tiers)
├── series/<id>.json.gz + <id>.log per-node 24h raw ring base + append log (gzip/compact)
├── audit.jsonl                    audit log (0600; 10k memory, 90d/50k file retention)
├── alerts-archive.jsonl(+ rotations) resolved-alert rolling archive
├── heartbeats.json                heartbeat items and recent run summaries
├── vantage/                       workers.json + results.json
├── admin-user.json                owner credentials (hash/TOTP/Passkey metadata only)
├── team-users.json                team members
├── session.key, admin.token       session signing key, fixed management token (0600)
├── themes/                        public status-page theme packs
├── backups/                       encrypted automatic backups
├── backup-status.json, backups/offsite-status.json
```

### 3.1 v1.81 snapshot additions

`state.json` remains **schema 5**; v1.81 adds two optional maps and does not bump the schema:

| Snapshot field | Go type / shape | Semantics | Bounds |
|---|---|---|---|
| `serviceSla` | `map[serviceID]map["YYYY-MM-DD"][24][2]int` | Per-service UTC hourly SLA counters: `[0]` successful samples, `[1]` total samples. Updated on each `AddServiceResult`; loaded with old snapshots as empty; orphan entries for deleted services dropped on load; dates pruned on a rolling last-N-days basis. | `ServiceSLARetentionDays = 400` UTC dates; malformed/negative entries cleaned; all-zero dates dropped. |
| `containerLifecycles` | `map[nodeID]ContainerLifecycle` | Per-node last container snapshot (`≤12` containers: ID/name/startedAt/restartCount/oomKills, `total`, `newAgent`), last reported host uptime, last report timestamp, and recent events. Built by diffing consecutive reports. | 12 containers/node; 50 events/node; 2,000 events global; events types limited to `container_missing`, `container_restart`, `container_oom`, `host_reboot`; ingress values clamped. |

Both are serialized inside `state.json` when non-empty (`omitempty`), so:
- They are included in a **full-directory/state.json backup** and in Docker volume backups.
- They are **not** in the encrypted configuration backup v3 (that format exports config + aggregated history only).
- On a configuration-backup restore, `ImportConfig` clears `containerLifecycles` (baselines/events) and drops `serviceSla` entries for services no longer in the restored configuration; summaries for services that still exist are retained from the local instance. The backup never imports SLA/lifecycle data. See §3.2.
- Older binaries can load a schema-5 snapshot while ignoring unknown fields, but their next save drops these fields; restoring a pre-upgrade `state.json` is required to preserve them on rollback.
- Snapshot schema errors remain fatal: corrupt or higher-schema snapshots are quarantined; the server never bootstraps an empty store from a reduced state.

Other v1.81 state (SLA inputs) is derived from existing structures: node SLA uses `HistorySeries(..., "1h")`, raw `Series` for exact coverage start, and `Latest`; maintenance is stored in the `maintenance` settings entry and read by SLA. GitOps and theme gallery add no new on-disk formats; MCP uses in-memory sessions/rate buckets only.

### 3.2 Backup format

The encrypted panel backup format remains **v3**: config (nodes, services, rules, silences, renewals, settings, node tokens) plus aggregated history (`HistoryGz`). It excludes the raw 24h ring, alert records/outbox, audit, admin/team credentials, admin token, API tokens, `session.key`, themes, and the v1.81 SLA/lifecycle maps. The full data directory covers those. On restore, container lifecycle state is reset and orphan service-SLA entries are removed; node 1h history is restored from `HistoryGz`, while service SLA summaries are not backfilled and resume from new samples. See [operations §4](operations.md) for the operational procedure.

## 4. Subsystems and code map (v1.81 focus)

### 4.1 Assertions v2 and HTTP-only multi-step probes

- Model: `internal/model/feature_types.go` — `ProbeAssertion`, `ServiceStep`, `StepResult`; `Service.Assertions`/`Steps` and `ServiceResult.Steps` in `model.go`.
- Validation/execution: `internal/probe/assertions.go`, `internal/probe/steps.go`, wired into `internal/probe/probe.go` (`ValidateHTTPOptions`, `Runner.ValidateService`, `Runner.Do`, `doHTTP`).
- Limits: ≤20 assertions/list; types `status`/`maxMs`/`keyword`/`json`/`header`; RE2 regex ≤256 chars; JSON/keyword body read ≤64 KiB; ≤10 steps; ≤10 extracted vars/step; body ≤4 KiB; headers ≤8 KB; 10s/step and 30s total; status assertions gate before others; legacy fields remain ANDed in single-request mode; in step mode only steps are validated and executed — top-level fields/assertions are ignored and not cross-validated.
- SSRF: every step's expanded URL passes `CheckURL`; redirects are re-checked per hop; dialing passes `netguard.DialContext`; userinfo is rejected; config-time checks cover literal hosts, runtime checks cover variable-derived hosts. Variables can only reference earlier steps; extracted values are private to the run and absent from `StepResult`/detail/history.
- Result shape: `StepResult{name, ok, status, latencyMs, detail, skipped}`; flow failure identifies step `N/M` and skipped count; TLS observation uses the first successful HTTPS first-hop leaf cert.
- Failure `detail` is diagnostic and may echo response content: an assertion/extraction failure includes a truncated actual header value, JSON scalar or text snippet (about 60 characters). That detail is stored with alerts and delivered to notifications and event-subscription webhooks; keep high-sensitivity values out of assertion/extraction targets and restrict webhook receivers accordingly.
- Usage UI: services form (`app-views-services.js`) collects assertions and step definitions; old fields remain alongside; step run summaries show in test-result dialogs.

### 4.2 Container lifecycle and host reboot events

- Model: `internal/model/container_lifecycle.go` — event constants (also alert metric names), `ContainerState`, `ContainerSnapshot`, `ContainerEvent`, `ContainerLifecycle`; window 900s; retention 50/node, 2,000 global; detail API cap 30.
- Collection: `internal/collect/containers.go` reads Docker `config.v2.json` `State.StartedAt`/`RestartCount` and the running total (`ContainerTotal`, previously truncated at 12). `report.go` clamps values and stores containers (max 12).
- Diff engine: `internal/store/container_lifecycle.go` — runs in `AddMetrics` under the store write lock; baseline per node; handles new vs legacy Agents, top-12 truncation, empty-list reset, rename-free held fields (`ID`), OOM counter decreases, Uptime reboot threshold 60s. Event storage is bounded and pruned globally.
- Alerting: `internal/alert/alert.go` evaluates four metrics as "count of matching events in the last 900s"; value weighted by `Count` for aggregate missing events; alert text is generated by `describeContainerEvent` (max 3 names) and localized via `notify/i18n.go`; templates in `templates.go`. Engine events expire → count zero → automatic recovery (no explicit recovery report needed). Four default rules are seeded through `internal/alert` constants and `ensureDefaultRules` markers; `admin_rules.go` exposes them as `noVal` event metrics (threshold normalized to 0, op `gt`, node-scoped).
- API: `GET /api/admin/nodes/{id}` adds `containerEvents` (newest first, ≤30 in-window) plus `containerEventCount`, `containerEventWindow`, `containerLifecycleCapable`; no new route.
- UI: `app-views-detail.js` shows the 15-minute event list and “needs new Agent” state.

### 4.3 Sensors (fans, ZFS)

- Collection: `internal/collect/sensors.go` (platform-independent parsing) + `sensors_linux.go` (sysfs/procfs/statfs entry points); wired in `collect_linux.go`; `DetectCaps` adds `fans`/`zfs` only when valid data was actually read.
- Fans: hwmon `fan*_input`, chip/label naming, positive 1–100,000 RPM, sort desc, top 12. ZFS: state from `/proc/spl/kstat/zfs/<pool>/state` (fixed known states), capacity from `/proc/spl/kstat/zfs` + `/proc/[self/]mounts` + `statfs` on mounted datasets; one representative dataset per pool (largest total, tie smallest mount point); `Used = Total − Bavail`; unmounted/unreadable pools get health only or are omitted; max 16 pools.
- Server: `report.go` clamps fans (≤12, name ≤96, RPM 0–100000) and pools (≤16, name ≤64, state ≤16, bytes ≤1 PiB, `Used ≤ Total`, `Healthy` re-derived from `State == "ONLINE"`). No alert metrics, no status-page exposure. Node detail shows them; UI in `app-views-detail.js`.
- Upgrade order: server first (new report body fields).

### 4.4 Theme gallery

- `internal/web/theme_gallery.go` + embedded `theme_gallery.json` (schema 1, five themes, canonical SHA-256 digests, sorted file contents) — byte-synced with `themes/index.json` and `examples/themes/*` as enforced by `theme_gallery_test.go` and `cmd/theme/registry_sync_test.go`.
- Uses the existing `/api/admin/theme-packs` route: `GET` list/gallery; `GET ?preview=<name>&mode=light|dark` renders a style-only preview (inline CSS, no script, CSP `default-src 'none'; style-src 'unsafe-inline'`); `PUT`/`POST` selects a pack, installs (`install`, `apply`, `force`), or both.
- Install pipeline: re-validate gallery entry → create 0700 staging dir under the data dir → write 0600 files → atomic rename into `<data>/themes/<name>` → re-run `themepack.Load`; rollback/restore on failure; `force` required to overwrite. Rejects symlinks, non-directory targets, path escapes, unknown files, oversize files, manifest/gallery mismatches and `</style` in CSS.
- Theme injection/asset serving remains `theme.go`; custom paper packs still supported; themes are not in encrypted backups.
- UI: `app-settings-view.js`/`app-settings-bind.js` gallery cards, preview iframe, install/apply buttons.

### 4.5 MCP hardening and audit export

- `internal/web/mcp_http.go`: rate limit (per-token fixed 1-minute window, default 120, configurable `-mcp-rate-limit` 0–10000, in-memory capped 4,096 keys, 429 + `Retry-After`); CORS exact-origin allowlist (max 20, normalized, no wildcard/path/credentials; OPTIONS preflight when enabled; no `Allow-Credentials`; `Vary: Origin`); optional SSE/session subset (`-mcp-sse`): in-memory 64-hex sessions bound to tokens, 30-min idle TTL, max 1,024 (LRU), 256 concurrent GET keepalive streams, GET/DELETE require sessions, POST remains stateless by default, no reverse requests/replay/batching. All controls are validated at startup (`main.go`, `initMCP`) and fail closed on invalid values; `-mcp-sse` without `-mcp-http` logs a warning and leaves `/mcp` 404.
- `/mcp` route is unchanged (`routes_mcp.go`), `authMCP`; `requireMCP` performs method check, token lookup/scope, rate limit, session validation and CORS handling.
- Audit: `internal/web/audit.go` adds `GET /api/admin/audit/export` (registered in `routes_admin.go`), `audit.export`; `internal/web/audit_export_test.go`. CSV/JSONL filters, pagination through `QueryAudit` (`AuditQueryPageSize`), max 50k, BOM/formula-safe CSV, JSONL, no-store, attachment, `X-Audit-Export-Count`; export record written after the query. The audit UI (`app-audit.js`) links CSV/JSONL with current filters.
- Routes count: `/mcp` remains one route; audit export adds one.

### 4.6 Windows Agent join and self-update

- Server: `internal/web/agent_install_ps.go` embeds `agent_install.ps1` (BOM-prefixed response) behind the public `GET /agent/install.ps1` route; `agentWindowsInstallCommand` generates panel commands that download the script to a random name under the administrator's per-user temp directory, verify it exists, run it with `-SelfDelete`, and use `-EncodedCommand` when values contain shell-expandable characters; `agentInstallCommand` for Linux; `/agent/download` and `/agent/download.sha256` accept `?os=windows&arch=amd64`; node install-command API returns `{os, command}`; node imports include `windowsCommand`. `-agent-dir` must contain `rollcall-agent-windows-amd64.exe`.
- Client: `cmd/agent/main.go` supports `-rollback`, `-update-now`, `-log-file`, helper invocation detection before flag parsing; Windows single-instance mutex (`instance_windows.go`); re-exec semantics (`reexec_windows.go`: helper takes over for updates; direct start for rollback); `internal/selfupdate` gains `pe.go` (PE header/arch check), `apply_windows.go` (stage `.new`, swap via helper, cleanup), `helper_windows.go` (watchdog, restricted restart args, path derivation, no network/no os/exec), while `manifest.go` remains shared.
- Install flow: normal mode (Administrator) is **fail-closed before any download or secret write**. An **existing target** is never taken over, reset, repaired or deleted; it proceeds only when the owner is SYSTEM/Administrators/TrustedInstaller/current elevated admin, the DACL is already protected with only Allow entries for those trusted principals (no inheritance/Deny/other), the directory has only Rollcall-managed files and **no subdirectories** (including `.staging-*`), the tree has no reparse points (junctions/symlinks rejected, never followed/modified), and each managed file's owner/ACL is trusted; otherwise exit code 2 asks the administrator to rename/delete the directory or pick a new `-InstallDir`. A **new target** is created without `-Force` (concurrent pre-creation fails), owner-checked, then hardened with `takeown /A`, non-recursive `/reset`, `/inheritance:r` and grants only for SYSTEM/Administrators, ACL-verified and checked for injected entries before tokens. System/shared target directories are rejected; the parent must already exist and be trusted; all `/T` recursive ACL operations are removed. The installer then downloads the exe into a protected staging directory, verifies SHA-256/MZ/`-version`, writes/reuses `agent.json` (same-directory temp file → protected → replace → re-verify), cleans stale update residue (failing if `.prev` cannot be removed), regenerates `.prev` only when a current exe exists, replaces the exe, and registers/starts a SYSTEM startup task. `-NoStart` skips trust validation, takeover, ACL hardening and task/start and warns (drill only). TLS: default HTTPS writes `tlsSkipVerify=false` (pin only when `/agent/tls-pin` returns one); `-AllowInsecure`+HTTPS with a pin writes `tlsSkipVerify=false`+pin, without a pin writes `true` with warning; rerunning identical server/nodeId/token refreshes pin/TLS policy.
- Self-update: same signed manifest model as Linux; asset key `windows-amd64`; update helper restarts outside Task Scheduler for a 60 s watchdog; 3 startup attempts → rollback `.prev` + 7-day failed-version block; manual `-rollback`/`-update-now` require stopping the task. Details and limitations: [`deploy/windows/README.md`](../../deploy/windows/README.md).

### 4.7 SLA reports

- Store: `internal/store/sla.go` — per-service UTC hourly `[ok,total]` counters persisted in `state.json`, 400-day pruning; maintenance interval helpers (`MaintenanceIntervals`, `NodeMaintenanceIntervals`, `IntervalOverlapSeconds`). `store.AddServiceResult` calls `recordServiceSLALocked`; `DeleteService`/load discard orphan summaries.
- Domain: `internal/web/sla.go` — `SLAReport`, `SLANode`, `SLASummary`, `parseSLAQuery`, `buildSLAReport`, `computeNodeSLA`, `computeServiceSLA`, `summarizeSLA`, UTC half-open month/quarter windows, coverage start, maintenance deduction, weighted/simple averages.
- HTTP/rendering: `internal/web/routes_sla.go` — `/api/sla` and `/api/v1/sla` JSON, `/api/sla.csv`, `/api/sla.html`; route helper `slaRoutes()` wired in `routes.go`; `authReadonly`, GET-only, no audit writes; HTML built with `html/template`, no script, restrictive CSP; CSV fixed 27 columns + BOM + formula-safe cells; query validation (periods, year 1970–2100).
- OpenAPI: `/api/v1/sla` added in `openapi.go` (18 paths). v1/legacy parity test maps CSV/HTML to the JSON v1 endpoint.
- UI: `app-sla.js` read-only view `#/sla` (all signed-in roles) with period picker, tables, coverage notes, CSV/HTML links.

### 4.8 GitOps

- `internal/web/gitops.go` — document schema (`apiVersion: rollcall/v1`, `kind: Config`), strict decoding/unknown-field aggregation, canonical export (`buildGitopsExport`, `gitopsRedactService`), secret resolution (`gitopsResolveServiceSecrets`, URL/body/header/SNMP/status-page tokens, `${KEEP}`, `env:VAR`), field-level diff (`gitopsDiffFields`), plan (`gitopsPlan`), apply (`applyGitopsPlan`), handlers (`handleGitopsExport/Plan/Apply`), audit (`gitops.export/plan/apply`).
- `internal/web/routes_gitops.go` registers three `authAdmin` routes; wired in `routes.go`; excluded from v1/OpenAPI.
- Semantics: nodes updated only (never created/deleted); services/rules/status pages can be created/updated; prune is opt-in (`prune:true` plus explicit category); cross-resource/domain validation before writes; writes in dependency order then `Save()`; partial/save-failure states disclosed in 500 responses; export deterministic, redacted, diffable. Redaction is limited to header values, bodies, SNMP community, URLs with userinfo and status-page tokens; URL query-string credentials, `tcpSend`/`tcpExpect`, and ordinary names/notes are exported verbatim, so exports remain sensitive configuration and should stay in private repositories.
- UI: `app-gitops.js` (admin-only `#/gitops`), `app.js`/`index.html` navigation and permissions.
- No new store, settings or file formats; uses existing store/admin validation helpers (`normalizeService`, `validateGitopsRule`, status-page decode/validation, `validateNodeMeta`).

### 4.9 Verification and CI

- New Go tests: `internal/probe/assertions_test.go`, `steps_test.go`; `internal/web/service_assertions_test.go`; `internal/collect/sensors_test.go`, `sensors_linux_test.go`; `internal/alert/container_lifecycle_test.go`; `internal/store/container_lifecycle_test.go`; `internal/web/container_lifecycle_test.go`; `internal/web/sensors_test.go`; `internal/web/theme_gallery_test.go`; `cmd/theme/registry_sync_test.go`; `internal/web/mcp_security_test.go`; `internal/web/audit_export_test.go`; `internal/web/agent_install_ps_test.go`; `internal/selfupdate/apply_windows_test.go`, `helper_windows_test.go`, `pe_test.go`; `cmd/agent/update_e2e_windows_test.go` (opt-in `ROLLCALL_UPDATE_E2E=1`); `internal/web/sla_test.go`; `internal/web/gitops_test.go`.
- New workflows: `codeql.yml` (Go + JS/TS, `security-extended`), `scorecard.yml` (OpenSSF Scorecard + SARIF), `sbom.yml` (CycloneDX from Go modules; tag + manual; artifact only). Existing CI remains the release gate with 32-binary builds, checksums, Windows/macOS/FreeBSD jobs, race/SQLite tests, UI checks.
- Frontend guard suite (`tools/frontend-unit.mjs`) includes new modules and i18n coverage; `tools/ui-check.mjs` is the browser invariant suite.

## 5. HTTP routes and authorization

### 5.1 Counts and table

The single route table in `internal/web/routes*.go` is validated at startup by `validateRoutes` (non-empty pattern, valid level, non-nil handler, no duplicate, exists `/` catch-all). **162 routes** total at v1.81.0: **160 explicitly registered** across domain files plus `/metrics` and the static `/` fallback appended in `routes.go`. **9 routes are new since v1.80.0.**

| Domain file | Explicit routes |
|---|---|
| `routes_public.go` | 31 |
| `routes_auth.go` | 11 |
| `routes_report.go` | 1 |
| `routes_readonly.go` | 29 |
| `routes_admin.go` | 80 |
| `routes_sla.go` | 4 (`/api/sla`, `/api/sla.csv`, `/api/sla.html`, `/api/v1/sla`) |
| `routes_gitops.go` | 3 |
| `routes_mcp.go` | 1 (`/mcp`) |
| appended in `routes.go` | 2 (`/metrics`, `/` fallback) |

| Authorization level | Routes | Meaning |
|---|---|---|
| `public` | 36 (35 explicit + `/` fallback) | No credentials: health, public status/monitor assets, agent download/install scripts, theme display assets, `/api/theme`, auth login entry points are `login` not public. |
| `login` | 11 | Login/session/OIDC/SAML entry points; failure rate-limiting is separate. |
| `node-token` | 1 | `/api/report`; handler checks `X-Node-Token`, optional signature. |
| `readonly` | 29 (includes 4 SLA routes) | Admin token, read/admin scoped API token, panel Basic, or any role session. |
| `operator` | 8 | Admin token, admin-scope API token or operator/admin/owner session + same-origin for writes (ACK, silences, notification retry, maintenance, incidents). |
| `admin` | 55 (includes 3 GitOps routes and audit export) | Admin token, admin-scope API token, or admin/owner session + same-origin writes. |
| `owner` | 14 | Owner session or admin token only; API tokens are rejected (account security, team, custom roles, OIDC/SAML). |
| `self` | 6 | Panel session only (any role) + same-origin; no admin token, Basic or API token (own TOTP/Passkeys). |
| `metrics` | 1 | `/metrics`, admin token or panel credentials. |
| `mcp` | 1 | `/mcp`: only a read-scope token without admin scope; admin token/session/Basic rejected. |

(Sum = 162: 36 + 11 + 1 + 29 + 8 + 55 + 14 + 6 + 1 + 1, including the `/` fallback and `/metrics`. Counts were taken from the v1.81.0 working tree at review time.)

> Route-count verification: `go test ./internal/web -run TestGitopsRouteRegistration -v` logs the final total; the test currently prints 162. `TestAuditExportAuthBoundaries` also logs 162 in this tree.

### 5.2 New v1.81 routes

| Route | Level | Purpose |
|---|---|---|
| `GET /api/admin/gitops/export` | admin | Deterministic redacted config export (attachment, no-store, audit `gitops.export`). |
| `POST /api/admin/gitops/plan` | admin | Validate + diff, no writes (audit `gitops.plan`). |
| `POST /api/admin/gitops/apply` | admin | Validate all, then apply in dependency order and save; `dryRun=1` → plan semantics; audit `gitops.apply`. |
| `GET /api/admin/audit/export` | admin | CSV/JSONL audit export with filters; audit `audit.export` after query. |
| `GET /agent/install.ps1` | public | Windows install script (embedded, UTF-8 BOM, no secrets). |
| `GET /api/sla`, `/api/sla.csv`, `/api/sla.html` | readonly | SLA JSON/CSV/HTML reports; GET only; no-store. |
| `GET /api/v1/sla` | readonly | v1 JSON SLA report; OpenAPI path. |

Non-route API additions: `/api/admin/nodes/{id}/install-command?os=windows|linux` (existing route handler extended); node import responses gain `windowsCommand`; node detail payload gains container lifecycle fields; `/api/admin/theme-packs` gains gallery/install/preview semantics without a new route.

### 5.3 v1 API and OpenAPI

OpenAPI 3.0.3 is published at `/api/v1/openapi.json` and tested bidirectionally against the route table and v1 handlers. v1.81 adds `/api/v1/sla` → **18 paths** (up from 17). `/api/v1/sla` returns the same JSON as `/api/sla`; the CSV/HTML legacy exports have no separate v1 routes. GitOps (`authAdmin`), audit export (`authAdmin`) and `/agent/install.ps1` (public) are intentionally outside v1/OpenAPI. All legacy read-only dashboard routes retain v1 counterparts. Legacy shapes and "latest N" semantics remain for old clients; pagination semantics (`limit` default 20, max 200, `offset`, `q` before pagination) are unchanged.

### 5.4 Route register notes

- Public theme assets (`/themes/<name>/status.css|js`) are served only when the pack validates; each request revalidates. New public resources must be explicitly registered or they fall behind `/` when auth is enabled.
- `/api/stream` is an admin-level SSE stream; MCP SSE `GET /mcp` is a separate, token-only stream with its own cap.
- Config file (`-config` / `ROLLCALL_CONFIG`) maps long-lived flags by name (flat `key = value`, no sections/arrays, one-shot flags forbidden); precedence is explicit flag > environment > config > default. MCP keys are `mcp-http`, `mcp-rate-limit`, `mcp-cors-origins`, `mcp-sse`. There are **40 server flags** and **27 `ROLLCALL_*` environment variables** (21 of the flags have env mappings; `ROLLCALL_ADMIN_*`, `ROLLCALL_CONFIG`, `ROLLCALL_BACKUP_PASSWORD` and `ROLLCALL_SQLITE` are env-only or mapped separately).

## 6. Embedded front end

`internal/web/dist/` is embedded with `go:embed`; there is no build chain or bundler. Admin is a native ES-module SPA: `index.html` loads only `app.js`; dependencies are explicit `import` statements across **25 `app*.js` files** (`app.js` + 24 `app-*.js` modules), including the v1.81 additions `app-gitops.js` and `app-sla.js`. V1.81 updates existing modules: `app-views-services.js` (assertions/steps UI), `app-views-detail.js` (container events, fans/ZFS), `app-settings-view.js`/`app-settings-bind.js` (official theme gallery and preview), `app-audit.js` (CSV/JSONL export links), `app-settings-agent.js` (Windows command display/copy, import results, upgrade hints), `app.js`/`index.html` (routes/nav: `#/gitops` admin-only, `#/sla` visible to all roles), `app-i18n.js` (new strings, full EN coverage; the guard suite reports 44/44 at review). Existing `app-gitops.js`/`app-sla.js` modules are loaded by `app.js` only.

- Public status page: `status.js`, `status-ui.js`, `ep-shim.js`, `i18n.js`; console monitor: `monitor.js` built from `monitor-panel/`; shared `tokens.css`; CSP `script-src 'self'` (no inline scripts/styles; static styles applied through CSSOM via `data-s` attributes).
- Admin UI security: values are escaped (`esc`) before insertion; GitOps and SLA views use text APIs rather than raw HTML for server data; preview is a same-origin iframe served under a stricter CSP.
- New theme gallery UI renders gallery metadata (from GET theme-packs) and an iframe preview; theme install/selection requests are admin writes from session-authenticated UI (with `X-Requested-With`).

## 7. Startup, runtime loops, and readiness

Rough startup order (`cmd/server/main.go`):

1. Parse flags/environment, apply configuration file, validate MCP rate/CORS (fail startup), warn for SSE without MCP HTTP, determine timezone, validate probe interval/retention/SQLite settings.
2. Print version or exit for `-version`; in demo mode use a temporary data directory and seed data.
3. Acquire the data-directory instance lock; open the file store or SQLite store and load snapshots (fatal on load error; higher-schema/corrupt snapshots handled per store rules); load/create admin token and session key; initialize sessions.
4. Ensure default rules (markers for core/self/pred/heartbeat/heartbeatFailed/container/hostReboot), load notification plugins, initialize probe runner, alert engine, event subscriptions, outbox, backup manager/offsite, heartbeats, vantage, scheduler; build the web Server (MCP initialization validates rate/CORS); log active MCP mode; start event subscriptions, alert engine (15 s cycle), autosave loops, probe loop, backup/schedule workers, outbox.
5. Bind the TCP listener and serve HTTP (TLS if cert/key provided; non-loopback plaintext requires explicit `-allow-insecure`). `/healthz` is liveness; `/readyz` reflects storage health and writable data directory.
6. On SIGTERM/SIGINT, stop probes first, save state/history, stop background workers (graceful shutdown). If an upgrade fails, the installer/upgrade script restores `.prev` and restarts the previous build.

`-demo` uses a temporary data directory, seeds 15 nodes/24h history/7 probes/sample alerts, creates the fixed viewer `demo` account, sends no real probes, and deletes its data on exit. See [operations §13](operations.md).

## 8. Capacity and performance

The detailed historical benchmark is in [manual §17](manual.md#17-capacity-and-performance) and [Chinese manual §10](../manual.md#十容量基线). Summary of the **historical measurements** (Linux VPS + Windows 11 development machine, before the v1.81 fields):

| Scale | Planning guide | Historical RSS / state.json |
|---|---|---|
| 20 nodes | — | Linux VPS ~195 MB / 3.3 MB; Windows dev ~143 MB / 3.3 MB |
| 40 nodes | 1 vCPU / 1.5–2 GB / 5 GB disk | Linux VPS ~361 MB / 6.7 MB; Windows dev ~287 MB / 6.7 MB |
| 100 nodes | 2 vCPU / 4 GB+ (4 GB safer) | Windows dev ~1,252 MB / 16.7 MB |

Numbers scale with the full 24 h ring (2,880 samples/node); an empty ring underestimates memory by up to an order of magnitude. Snapshot taking is the main periodic CPU cost. The 1m/5m/1h aggregates at 40 nodes and full retention cost ~70 MB. v1.81 adds bounded state: up to 400 days × 24 hourly counters per service in `state.json`; up to 12 container records/node, 50 events/node and 2,000 events globally; MCP sessions (1,024) and rate keys (4,096); SSE streams (256). GitOps and audit export load bounded request/response data (1 MiB request cap; ≤50,000 audit rows for export). These figures have **not** been re-benchmarked for v1.81.0; treat them as planning data and rerun `bench/` on your build/data. Use `GOMEMLIMIT` to trade some snapshot CPU for lower steady memory if needed.

## 9. Compatibility and rollout constraints

| Change | Compatibility / required order |
|---|---|
| New Agent report body fields (`fans`, `zfsPools`, `containerTotal`, `startedAt`, `restartCount`) | Server must be upgraded to v1.81 **before** Agents (`DisallowUnknownFields` would reject new fields on an old server). Old Agents continue to work against the new server; capabilities missing until upgrade. |
| Report HMAC signing rollout | Agent first → server → enable `requireSignature`; unchanged. |
| Snapshots `serviceSla` / `containerLifecycles` | Additive within schema 5; old binary loads schema 5 but drops unknown fields on next save; preserve pre-upgrade state backup for rollback. `history.json` schema remains 4. |
| Encrypted config backup | Format remains v3; does not contain the new snapshot fields; use full-directory backup to carry them. |
| MCP JSON behavior | Unchanged when `-mcp-sse` off and CORS unset; default rate limit remains 120/min; admin-scope tokens/session/admin token rejected as before; new flags are opt-in and fail closed on invalid values. |
| MCP session/rate state | In-memory single instance; lost on restart; no persistence or cross-instance sharing. |
| `/api/v1` | Backward compatible; adds `/api/v1/sla`; OpenAPI 18 paths. Legacy read endpoints unchanged. GitOps/audit export stay admin-only and outside v1. |
| Release artifacts | Unchanged 32 binaries + `SHA256SUMS` + 8 `.sig`; CI publishes 33 then signing machine adds 8; new CI workflows do not alter Release assets. |
| Windows Agent | New one-line install and self-update; existing manual installation still works; release `.exe` remains unsigned and requires `-agent-dir` for one-line install. |
| `-agent-dir` content | Linux one-line needs four Linux Agents; Windows one-line needs `rollcall-agent-windows-amd64.exe`; directory is not auto-refreshed. |
| One-command installer | Still Linux+systemd only, still does not verify Ed25519, still refuses legacy layouts. |

## 10. Design decisions and security boundaries

- **Read-only Agents:** no `os/exec`, no inbound listener, no command channel; the only code replacement paths are signed, locally configured self-update on Linux/Windows or an explicit local reinstall. The server is trusted; panel compromise is bounded on nodes but still exposes data/config. See [security.md §2–4](security.md).
- **Zero-dependency default build:** standard library + embedded frontend; SQLite is opt-in. This keeps the supply chain simple and offline builds possible.
- **JSON-only declarative config:** GitOps deliberately avoids YAML/parser dependencies. Strict decoding, `${KEEP}`/`env:` secret rules, atomic validation-before-write, opt-in prune, and explicit partial/save failure reporting are the trade-offs.
- **SLA at UTC, 1-hour granularity:** simple, reproducible, auditable reports; node coverage comes from retained 1h aggregates, service availability from per-service hourly counters accumulated only from v1.81. This avoids fabricating historical service availability. Maintenance deduction follows maintenance rules and overlaps are unioned.
- **Conservative container event detection:** top-12 truncation and empty lists are treated as ambiguous; only when the data supports an inference does the server attribute changes. Events auto-expire after 15 minutes, giving automatic recovery without extra recovery reports.
- **Sensors are read-only and bounded:** only hwmon/procfs/sysfs/statfs; no `zpool`/`nvidia-smi` or other commands; representative ZFS capacity instead of summing datasets; unknown states omitted.
- **Theme trust:** scripts run same-origin; installing themes is admin trust. The official gallery is embedded for offline installation; preview is style-only under a restrictive CSP.
- **MCP:** stateless single JSON-RPC by default; opt-in SSE/session compatibility, exact-origin CORS (no credentials/wildcards), per-token in-memory rate limiting, admin-only audit export. Read-only never means "data stays in your network".
- **Operations data is plaintext at rest:** state snapshots, tokens, session key and audit are protected by file permissions and host security, not application-level encryption. Backup exports are encrypted; `state.json` is not.
- **Disclosure over silent rollback:** snapshot errors, failed saves, GitOps write-stage failures, and MCP invalid configs are explicit (refuse startup, 500 with `partial`/`saved:false`, or startup failure). Silent degradation is avoided.
- **Known limits:** single instance only; no remote server self-update; no multi-tenant; no external audit; no runtime sandbox for themes/plugins; no HSM; SQLite is optional. See [security §16–17](security.md) and [manual §18](manual.md#18-known-limitations-and-explicit-non-goals).

## 11. Verification system

| Layer | Where | Coverage |
|---|---|---|
| Go tests | `go test ./...`, CI `test`/`race`, SQLite `-tags sqlite ./internal/store/` | Store, auth, probes (assertions/steps), containers lifecycle, sensors, alerts, backup, self-update, MCP, audit export, theme gallery, SLA, GitOps, Windows install scripts. |
| Route/auth matrix | `internal/web/web_test.go`, `gitops_test.go`, `audit_export_test.go`, `sla_test.go`, `mcp_security_test.go` | Every route has a level; auth boundaries for new endpoints (GitOps admin-only, audit export admin-only, SLA readonly, MCP authMCP); route count logged (162). |
| Windows | CI `windows` job and Windows-specific tests | Build/run `rollcall-agent-windows-amd64.exe`; MZ/version; `agent_install_ps_test.go` (safe quoting, encoded command); PE/helper/apply tests; opt-in `ROLLCALL_UPDATE_E2E=1 go test ./cmd/agent -run TestWindowsUpdate` real update/rollback E2E. |
| macOS/FreeBSD | CI `macos-agent` / `freebsd-agent` jobs | Real collect/build/run agents on those platforms (time-gated to PR/tag where applicable); release depends on them. |
| Windows/Unix `install-test` | `tools/install-test.sh` (24 offline cases) | Stubbed root/systemd/network installer logic. |
| Frontend | `node --check`, ESLint, `tools/frontend-unit.mjs` (44 checks at review), `tools/ui-check.mjs` (browser invariants) | Module graph, i18n coverage, CSP/style conventions, UI regression incl. new views (depending on the browser suite's coverage). |
| Security workflows | `codeql.yml`, `scorecard.yml`, `sbom.yml`, CI `govulncheck`/`staticcheck` | Static analysis, repository-practice scoring, Go-module SBOM artifact; **not** independent audit or release attestation. |
| Release gate | CI `release` job + signing machine | 32 binaries, checksum lines, asset counts (33/41), Windows `.exe`; release notes mirrored from `CHANGELOG.md`; server `.sig` manually uploaded and verified. |

Testing is engineering evidence, not a claim of external validation. Production verification evidence for a release must be recorded in the release's `CHANGELOG.md` entry as described in [release-checklist.md](release-checklist.md). The external-validation status is stated in [security §16](security.md).

## 12. v1.81.0 change map (appendix)

| Change | Primary files | New APIs/fields | Notes |
|---|---|---|---|
| Assertions v2 / multi-step | `internal/model/feature_types.go`; `internal/probe/{assertions,steps}.go`; `probe.go`; `web/services` UI; tests | `Service.Assertions`, `Service.Steps`, `ServiceResult.Steps`; `ProbeAssertion`, `ServiceStep`, `StepResult` | ≤20 assertions, ≤10 steps, extract vars; every step netguard; 30s total/10s step; server-side only. |
| Container lifecycle | `model/container_lifecycle.go`; `collect/containers.go`; `store/container_lifecycle.go`; `alert/alert.go`, `templates.go`, `notify/i18n.go`; `web/views.go`, `admin_rules.go`; `app-views-detail.js`; tests | Alert metrics `container_missing`, `container_restart`, `container_oom`, `host_reboot`; default rules `r_container_missing`, `r_container_restart`, `r_container_oom`, `r_host_reboot`; node detail fields `containerEvents`, `containerEventCount`, `containerEventWindow`, `containerLifecycleCapable`; Agent `ContainerTotal`, `StartedAt`, `RestartCount`; snapshot `containerLifecycles` | 15-min window; 50/node, 2,000 global; 12 containers; seed markers; server-first upgrade. |
| Sensors | `collect/sensors.go`, `sensors_linux.go`, `collect_linux.go`, `web/report.go`, `app-views-detail.js`; tests | Metrics `fans`, `zfsPools`; capability bits `fans`, `zfs` | Read-only; display only; no alert metric. |
| Theme gallery | `web/theme_gallery.go`, `theme_gallery.json`, `theme.go`; `themes`, `examples/themes`; `app-settings-view.js`/`bind`; tests | `/api/admin/theme-packs` GET gallery/preview, PUT/POST install/apply/force; 5 official themes | Embedded/offline; preview style-only; same-origin trust warning. |
| MCP security | `web/mcp_http.go`, `routes_mcp.go`, `cmd/server/main.go`, `configfile.go`; `web/mcp_security_test.go` | Flags/env/config `-mcp-rate-limit`, `-mcp-cors-origins`, `-mcp-sse`; 429; CORS preflight; SSE sessions; 40 flags/27 envs | Off by default; memory state; no reverse/replay/batch. |
| Audit export | `web/audit.go`, `routes_admin.go`, `app-audit.js`; `audit_export_test.go` | `GET /api/admin/audit/export`; action `audit.export` | CSV/JSONL; admin-only; filters/limit 50k; formula-safe; export record after query. |
| Windows Agent | `web/agent_install.ps1`, `agent_install_ps.go`, `agent_install.go`; `cmd/agent/{main,instance_windows,reexec_windows}.go`; `selfupdate/{apply_windows,helper_windows,pe}.go`; `deploy/windows/`; tests | Public `GET /agent/install.ps1`; `/agent/download?os=windows&arch=amd64`; node detail install-command `?os=windows`; import `windowsCommand`; self-update asset `windows-amd64` | amd64-only, Task Scheduler SYSTEM, ACL, `.exe` unsigned; helper restarts/rollback. |
| SLA | `store/sla.go`, `store.go` hooks; `web/sla.go`, `routes_sla.go`; `openapi.go`; `app-sla.js`; tests | Routes `/api/sla`, `/api/sla.csv`, `/api/sla.html`, `/api/v1/sla`; snapshot `serviceSla`; 18 OpenAPI paths | UTC; maintenance deduction; service summary from v1.81; 400-day retention; CSV/HTML security. |
| GitOps | `web/gitops.go`, `routes_gitops.go`; `app-gitops.js`; `app.js`/`index.html`; tests | Routes `/api/admin/gitops/{export,plan,apply}`; audit `gitops.*`; JSON document | Nodes metadata only; services/rules/status pages; prune opt-in; `${KEEP}`/`env:`; atomic validation; partial disclosure. |
| CI security | `.github/workflows/{codeql,scorecard,sbom}.yml` | — | Not Release assets; SBOM artifact only; no attestation. |
| State/rollback changes | `store/store.go` snapshot fields; `docs` | `serviceSla`, `containerLifecycles` in `state.json` | Schema 5 unchanged; not in encrypted v3 backup; old binary drops on save. |

For the complete historical architecture record (v1.56–v1.80 feature details), see the [Chinese architecture document](../architecture.md).
