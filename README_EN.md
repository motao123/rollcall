# Rollcall — Lightweight Fleet Monitoring

[![CI](https://github.com/motao123/rollcall/actions/workflows/ci.yml/badge.svg)](https://github.com/motao123/rollcall/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/motao123/rollcall?color=2f5d8a)](https://github.com/motao123/rollcall/releases/latest)
[![License: MIT](https://img.shields.io/github/license/motao123/rollcall)](LICENSE)
[![Go Version](https://img.shields.io/github/go-mod/go-version/motao123/rollcall)](go.mod)
[![GHCR](https://img.shields.io/badge/ghcr.io-motao123%2Frollcall-2f5d8a?logo=docker&logoColor=white)](https://github.com/motao123/rollcall/pkgs/container/rollcall)

**English** | [简体中文](README.md) · [Manual（中文）](docs/manual.md) · [Docs site](https://motao123.github.io/rollcall/en/) · [API Reference](https://motao123.github.io/rollcall/api.html)

Current version **v1.79.0** (`./rollcall-server -version`).

> A self-hosted server monitoring platform with a **read-only agent** and a **zero-third-party-dependency default build**: host metrics, service probes, alerts, an asset ledger and public status pages — shipped as a single binary.

**Live demo** (read-only seeded data — 15 sample nodes, 24 h history, sample alerts — reset daily): [console view](https://demo.163.227.192.54.nip.io/monitor) · [public status page](https://demo.163.227.192.54.nip.io/status). The deployment recipe (isolated systemd unit + reverse proxy) is in [`docs/operations.md`](docs/operations.md) (Chinese).

![Rollcall admin overview](docs/screenshots/overview.png)

| Dark theme | Node detail | Console monitor |
|---|---|---|
| ![Dark theme](docs/screenshots/dark.png) | ![Node detail](docs/screenshots/detail.png) | ![Console monitor](docs/screenshots/monitor.png) |

## Why Rollcall

Rollcall brings **service probing and alerting** together with **single-binary simplicity**, and keeps the agent **read-only**: it can only report.

- **The agent cannot execute anything.** `cmd/agent` does not import `os/exec`, never calls `net.Listen`, and the server never pushes commands to nodes. A compromised panel can at most forge metrics — it cannot run code on your fleet. The only code-replacement path is an optional, locally configured, Ed25519-signed self-update that the panel cannot trigger.
- **Zero third-party dependencies in the default build.** Built purely on the Go standard library, with the frontend embedded via `go:embed`; `go build` works offline and the whole UI is audited by hand-written tests and CI gates. The optional SQLite variant (`-tags sqlite`, prebuilt as `rollcall-server-sqlite-linux-<arch>`) is the only component that compiles third-party modules — pure-Go `modernc.org/sqlite`, the source of the 19 indirect requirements in `go.mod`.
- **Batteries included for a small fleet.** Alert de-duplication (silences, digests, escalation, ACKs), renewal calendar and asset ledger, encrypted local + offsite (WebDAV/S3) backups, encrypted admin backup, Prometheus `/metrics`, a public status page, a REST API with OpenAPI, and a read-only MCP server (local stdio plus an optional remote HTTP endpoint).

| | Rollcall | Nezha | Komari | Beszel | Uptime Kuma |
|---|---|---|---|---|---|
| Host metrics | ✅ | ✅ | ✅ | ✅ | ✗ |
| Service probes (9 types: HTTP/HTTPS, TCP, DNS, ICMP, NTP, TLS, domain expiry, SNMP) | ✅ | ✅ | ◐ | ◐ | ✅ (many types) |
| Web terminal / remote commands | — (by design) | ✅ | ✅ | ✗ | ✗ |
| Asset ledger, renewals, cost, traffic quota | ✅ | ✗ | ✗ | ✗ | ✗ |
| Public status page + themes | ✅ | ◐ | ◐ | ✗ | ✅ |
| Multi-user / OAuth | ✅ (team accounts, built-in & custom roles, OIDC + SAML SSO, member TOTP/Passkeys) | ✅ | ✅ | ✅ | ✅ |
| Third-party runtime dependencies | **none** (default build) | many | several | several | many |

> "None" applies to the default build, which compiles only the Go standard library. The optional SQLite server variants are built with `-tags sqlite` and include `modernc.org/sqlite` (pure Go, no CGO).

## Features

- **Host monitoring** — CPU, memory, swap, load, disk (every mount point), network (every NIC, plus cumulative disk I/O), TCP connections, process count, uptime, and temperature sensors where available (each hwmon sensor is reported by name — chip plus label, up to 12, hottest kept as the alerting `tempC`). On Linux cgroup v2 hosts the agent also reports a Docker container summary (name, image, CPU % on the `docker stats` scale, working-set memory vs limit, PIDs, cumulative OOM kills; up to 12 containers, read-only from cgroup files with no `docker` commands). Linux agents collect the full set, including PSI pressure (`/proc/pressure`), disk busy/await (from `/proc/diskstats` deltas), per-core peak CPU and mdadm RAID status; Windows agents collect the core set plus disk I/O and disk health (NVMe/ATA SMART) and ship as a prebuilt `rollcall-agent-windows-amd64.exe` since v1.79.0 (manual install; no self-update or one-line installer); macOS and FreeBSD agents report core host metrics (CPU, memory, root filesystem, load, uptime) without network, process, PSI, disk I/O or SMART data. Historical data is tiered (1m / 5m / 1h) with 1h–365d ranges.
- **Service probes from the server** — 9 types: HTTP, HTTPS, TCP, DNS, ICMP (IPv4 and IPv6), NTP, TLS, domain expiry (RDAP) and SNMP v2c. Tracks availability, latency, jitter, packet loss, HTTP status and TLS certificate days remaining (on-demand test results also include the leaf certificate issuer and expiry timestamp). HTTP probes support a custom method (`GET` / `HEAD` / `POST`), custom headers, a POST body up to 4 KB, and response assertions: substring match, or JSON dot-path existence/equality such as `data.ok == "true"` or `items.0.status` existing (first 64 KB of the response). A healthy status code with a failing assertion marks the probe as failed with a specific reason in `detail`. Targets are checked against an SSRF guard (loopback / RFC1918 / link-local / metadata denied by default, redirects re-validated per hop). Every probe type accepts `ipVersion` (`4` / `6`, empty = auto) to pin the address family across HTTP redirect chains, TCP, TLS, NTP, DNS and ICMP; TLS probes also support STARTTLS upgrade (`tlsStartTls`: smtp / imap / pop3) before the handshake, a minimum TLS version (`tlsMinVersion`: 1.2 / 1.3) and report the negotiated protocol/cipher in `detail`; `domain` probes read domain expiry and registrar via RDAP (alert metric `domain_days`, default template at 30 days); `snmp` probes run SNMPv2c GET requests for a single OID with a dependency-free BER codec and an optional expected-value assertion.
- **Alerts and notifications** — threshold rules with sustained-duration suppression, per-service targeting, traffic quotas, certificate expiry, trend predictions (`pred_disk_days`, `pred_traffic_days`), and control-plane self-checks. 21 built-in channels (Telegram, Slack, Discord, Microsoft Teams, Matrix, PagerDuty, WxPusher, PushDeer, Mattermost, Email, Gotify, ntfy, Pushover, WeCom, webhook, …), plus local plugins. A persistent outbox retries with backoff; global/rule silences, quiet hours, digests and escalation are built in.
- **Public status pages** — `/status` and `/monitor` with a self-hosted lightweight runtime, dark/light themes, theme packs, drag-and-drop layout, manual incidents and maintenance, all served with a strict CSP. A shields-style SVG badge is available at `/badge.svg` (`?metric=status|uptime`, `?label=`), behind the same public gate and exposing only aggregate status. Both public pages (`/status` and the `/monitor` console view) are bilingual: Simplified Chinese by default, English via `?lang=en` or the language button in the top bar (the choice is remembered in `localStorage` and shared across both pages); the admin UI is bilingual as well (2,086-entry English dictionary covering every UI string, with language buttons on the login page and header; API errors and notification messages follow the same cookie). Up to 10 custom hostnames can be whitelisted (`domains` in the status-page config) so that visiting `/` on those hosts renders the public status page instead of the admin shell; the enabled/token gates apply the same way. Besides the primary `/status` page, up to 10 extra status pages can be created at `/status/<slug>` (admin UI: Status page → Extra status pages; API: `/api/admin/status-pages*`). Each has its own enabled flag, access token, hidden nodes and public notes, visible fields, blocks, title, announcement and custom hostnames while sharing the same shell and assets; their data endpoints (`/api/status/<slug>` plus `/node/<hid>`, `/incidents`, `/stream`) are filtered by that page's configuration, token cookies are per page (`rollcall_st_<slug>`) and a hostname can only belong to one page. Theme packs can be scaffolded, validated, listed, searched and installed with the bundled `rollcall-theme` CLI (`init` / `validate` / `list` / `search` / `install`); `search` / `install` read the registry [`themes/index.json`](themes/index.json), which currently indexes only the example theme `aurora-minimal` — no hosted marketplace is operated. The developer guide is [`docs/themes.md`](docs/themes.md).
- **Passive heartbeat monitoring** — a push URL per heartbeat item (`GET/POST /api/ping/<token>`), alerting when reports go missing; items use a fixed interval + grace or a 5-field **Cron schedule** (`@daily` presets supported, judged by "next scheduled time + grace", server local time).
- **Multi-vantage probes** — a separate `rollcall-vantage` worker pulls probe targets with its own token and reports results from another network, so you can distinguish "the target is down" from "the control plane's network is down".
- **Event webhooks** — subscribe external endpoints (Settings → Event Subscriptions) to `node.status`, `service.status`, `cert.expiring` and `backup.failed`. Each event is a JSON POST of `{id,type,ts,data}`, signed with HMAC-SHA256 over `timestamp + "." + body` in `X-Rollcall-Signature` / `X-Rollcall-Timestamp`; the same `X-Rollcall-Delivery` event ID is reused across retries so receivers can de-duplicate. Deliveries require a 2xx response (no redirects, 10 s timeout) and retry with backoff (10 s / 1 m / 5 m / 15 m, up to 5 attempts); the panel keeps the latest 60 attempts and offers a synchronous test button. Outbound targets share the notification SSRF policy (`-allow-private-notify` permits loopback/private networks).
- **Team accounts and roles** — besides the owner account (`admin-user.json`, with TOTP and Passkey), up to 50 team members (`data/team-users.json`, mode 0600) can be created under Settings → Account → Team members. Roles: `admin` (everything except owner security and team management), `operator` (read-only plus alert acknowledge/silence, notify retry, maintenance windows and manual incidents) and `viewer` (read-only dashboard). Members sign in with their own password (PBKDF2, at least 12 characters) and can self-enable TOTP two-factor authentication and register/revoke their own Passkeys (up to 20 per account) under My Account; adding or removing a Passkey requires the current password and, when TOTP is enabled, a current code. Changing a role, disabling, resetting a password or deleting the member invalidates their sessions immediately. Permissions are enforced by the router (`403` on insufficient role, never `401`), the audit log records the acting username, and admin-scoped API tokens cannot reach owner-only endpoints.
- **Single sign-on (OIDC)** — connect any OpenID Connect provider (Keycloak, Authentik, Dex, Okta, …) under Settings → Account → Single sign-on. The login page then shows an SSO button (label configurable). Login uses the authorization code flow with PKCE (S256) plus state and nonce checks; ID Tokens are verified for RS*/PS*/ES* signatures (none and HS* are rejected) with iss/aud/exp/nonce validation. Accounts map from a bound subject (sub) to a verified e-mail / username to the owner e-mail, and can optionally auto-provision team members with a default role (they have no usable password and sign in via SSO only). An optional verified e-mail domain allowlist is supported; `/api/admin/oidc*` is owner-only and the client secret is never returned to the browser.
- **v1.77.0 broader monitoring coverage** — ① new **domain expiry probe** (`domain`): RDAP lookup of expiry date and registrar, shown in the services "cert / domain" column, plus alert metric `domain_days` (default template: expiring within 30 days); ② new **SNMP v2c probe** (`snmp`): dependency-free BER codec, GetRequest for a single OID, optional expected-value assertion, formatting for INTEGER / OCTET STRING / OID / IpAddress / Counter32 / Gauge32 / TimeTicks / Counter64; ③ **TLS minimum version** (`tlsMinVersion`: 1.2 / 1.3) enforced during the handshake, with negotiated protocol and cipher reported in `detail`; ④ **Cron-scheduled heartbeats** (5-field expressions, Vixie OR semantics for day/day-of-week, judged by next scheduled time + grace).
- **v1.76.0 pressure diagnostics & probe depth** — ① Linux collection adds **PSI pressure** (`/proc/pressure/{cpu,memory,io}` some/full avg10/60/300, capability `psi`), **disk busy / await** (`/proc/diskstats` deltas: io_ticks busy ratio, average await, read/write throughput for up to 4 whole disks) and **per-core peak CPU** (`cpuMaxCore`), all shown on the node detail page; ② six new alert metrics: `psi_cpu`, `psi_mem`, `psi_io`, `disk_io`, `disk_await`, `cpu_core` (absent data never triggers); ③ probes add **IP family** `ipVersion` (`4` / `6` / auto, enforced across HTTP redirects, TCP, TLS, NTP, DNS and ICMP) and **TLS STARTTLS** `tlsStartTls` (smtp / imap / pop3 negotiation before the TLS handshake and certificate checks); ④ three new notification channels: **WxPusher**, **PushDeer** and **Mattermost** (21 built in); ⑤ the read-only MCP server adds `get_overview_trend`, `list_rules`, `list_renewals` and `get_compare` (11 tools total).
- **v1.75.0 probes, collection & operations** — ① new **TLS probe** (`tls`): completes a TLS handshake on any port and records certificate days/issuer/expiry (feeding the existing `cert_days` alert and certificate display), with `tlsServerName` (SNI/verification hostname) and `tlsMinDays`; ② HTTP additions: `noRedirects` (assert 301/302 without following), `hostHeader` (custom Host header without changing the probe target), `assertHeader` (`Name: value`, empty value only requires presence); ③ Linux collection adds **inode usage** (root and mounts) and **mdadm software RAID status** (`raids`: name/level/state/active-total/degraded from `/proc/mdstat`), shown on the node detail page; ④ new alert metrics `inode` and `raid_degraded`; ⑤ maintenance windows support **recurrence** (none/daily/weekly/monthly, anchored to the start time in local time); ⑥ new **shields.io endpoint badge** `/badge.json` (per-page `/status/<slug>/badge.json`, custom domain root `/badge.json`).
- **v1.74.0 probe & collection depth** — ① probe engine v2: HTTP methods PUT/PATCH/DELETE/OPTIONS, status-code assertion (`assertStatus`), slow-response assertion (`assertMaxMs`), failure retries (`retries` 0–3, all probe types), DNS record type/expected value (`dnsRecord`/`dnsExpect`), TCP send/banner check (`tcpSend`/`tcpExpect`), and a new **NTP probe** (clock offset + stratum + max-offset failure threshold); ② Linux collection adds **top 5 processes** (PID/name/CPU%/RSS, read-only /proc diffing) and the **conntrack table usage** (`nf_conntrack_count/max`), shown on the node detail page; ③ four new alert metrics: `steal`, `iowait`, `conntrack`, `disk_health` (0=ok / 1=warning / 2=critical); ④ public status pages now expose an **Atom feed** at `/status/feed.xml` and `/status/<slug>/feed.xml` (custom domain root `/feed.xml`), respecting page gating, incident visibility and history days, with an alternate link in the HTML head and hash-based entry IDs that never expose internal IDs.
- **v1.73.0 completion release** — SAML 2.0 SSO, multi-tenant OIDC providers, custom roles (operate/manage/users), member-level Passkeys, English admin UI plus English API errors and notifications, disk health via SMART/NVMe read-only ioctls, append-only series log with optional SQLite backend (build tag `sqlite`, `-sqlite`), macOS/FreeBSD agents, admin panel theme presets with allow-listed custom color tokens, the theme registry and CLI (`rollcall-theme search/install`; currently only the example theme `aurora-minimal` is indexed — no hosted marketplace is operated), and per-page `/monitor/<slug>` and `/status/<slug>/badge.svg`.
- **v1.73.1 fixes & completion** — ① the English admin UI is now template-safe: `tr()` only translates text nodes and `placeholder` / `title` / `aria-label` values via the shared fragment splitter (`app-i18n-html.js`), so `id`/`class`/`data-*` attributes are preserved byte-for-byte; the dictionary was rebuilt from 2,000 pure-text keys (100% coverage of all `tr()` text, verified by a frontend unit guard) and the module initialisation now runs after the dictionary is defined; ② Windows agents report disk health (NVMe SMART/Health Log via `IOCTL_STORAGE_QUERY_PROPERTY` — works without elevation — and ATA SMART READ DATA; model/temperature/wear/power-on hours/media errors); ③ prebuilt SQLite server variants (`rollcall-server-sqlite-linux-<arch>`, signed; `make sqlite` for local builds) plus CI `-tags sqlite` tests with a 40-node × 2880-point (full 24 h ring) scale/reopen regression; ④ CI now runs real macOS (`macos-latest`) and FreeBSD (VM) jobs executing `TestCollectLiveBSD` and the agent binary, and the release job depends on both; ⑤ `TestCollectLiveWindows` runs on the real Windows runner.
- **Member two-factor authentication and role-aware UI (v1.72.0)** — team members (admin / operator / viewer) can enable or disable TOTP under the user menu → My Account (`#/account`) by confirming their current password and a 6-digit code; once enabled, password sign-in requires the code (single-use time step, replays rejected) while OIDC SSO sign-in is unaffected. `POST /api/admin/me/totp` uses the new session-only `authSelf` level (panel session + same-origin header; admin tokens and API tokens are rejected). In the main views (overview, nodes, node detail, services, alerts, assets, compare) read-only and operator roles no longer see management controls such as add-node, Nezha import, batch operations, edit/delete, agent tokens, traffic adjustment, renewal entry, rule toggles/editing or favoriting; operators keep alert acknowledge and silence.
- **Asset ledger** — provider, region, price, renewal date, traffic quota and billing cycle for each node, with rollups across the fleet.
- **Backups** — optional encrypted automatic backups (format v3: configuration, node tokens and aggregated monitoring history; PBKDF2-SHA256 + AES-256-GCM), offsite sync to WebDAV or S3-compatible storage (SigV4 implemented with the standard library), and one-click download/restore from the panel. The raw 24 h ring, alert records, notification queue, audit log, admin/team credentials, session key and theme files are not included.
- **Automation** — scoped API tokens (read-only / admin, path prefixes, expiry), a versioned `/api/v1` with server-side pagination that covers every read-only resource (alerts, alert archive, nodes, node detail & series, services, rules, overview, trends, live state, assets, renewals, node/service comparison, notify jobs and audit), a public OpenAPI 3.0.3 document (`/api/v1/openapi.json`) kept in sync with the router by tests, Prometheus `/metrics`, CSV exports, and a read-only MCP server for AI tooling (local stdio via `rollcall-mcp`; optional remote HTTP `POST /mcp`).
- **Optional remote read-only MCP (v1.79.0)** — `-mcp-http` / `ROLLCALL_MCP_HTTP` enables `POST /mcp` (disabled by default) and reuses the same 11 read-only tools over MCP Streamable HTTP in stateless JSON mode. Only `rct_` API tokens with the `read` scope and no `admin` scope are accepted; admin tokens, panel sessions and Basic auth are rejected. Tool calls still go through the token's `paths` allowlist, every token is limited to 120 requests/minute, and `tools/call` requests with an id are audited as `mcp.call` (tool name only). There is no token-level source-IP allowlist — restrict access with a reverse proxy or network policy. Read-only does not mean data cannot leave your network; see the [Chinese manual](docs/manual.md#十二http-apiv1-分页约定) for semantics, limits and client examples.

## Architecture

```
┌────────────────┐                          ┌──────────────────────────────┐
│ rollcall-agent │  ── one-way POST ─────▶  │  rollcall-server             │
│ read-only      │     (node token +        │  store · alerts · notify     │
│ no os/exec     │      HMAC signature)     │  probe · status page · API   │
└────────────────┘                          └──────────────┬───────────────┘
                                                           │ embedded UI (go:embed)
                                     ┌─────────────────────┴───────────────────┐
                                     │ Web UI · /status · /monitor · /metrics  │
                                     └─────────────────────────────────────────┘
```

| Binary | Role |
|---|---|
| `rollcall-server` | Receives reports, stores history, evaluates alerts, runs probes, serves the UI/API and status pages, handles backups. The only process that listens on a port or persists data. |
| `rollcall-agent` | Read-only metric collection and one-way POST reporting. |
| `rollcall-vantage` | Optional multi-vantage probe worker with its own token. |
| `rollcall-mcp` | Read-only MCP stdio client for querying the API. |
| `rollsign` | Release/update manifest signing tool (private key stays on the signing machine). |

Storage is a memory ring buffer plus JSON snapshots (`state.json`, `history.json`, per-node `series/<id>.json.gz` base snapshots with append-only `series/<id>.log` files that are compacted back into the base file), written atomically and guarded by a single-instance lock. An optional SQLite backend (`-sqlite` / `ROLLCALL_SQLITE`, prebuilt `rollcall-server-sqlite-linux-<arch>`) keeps state, history and series points in one database.

## Quick start

### Docker (fastest trial)

Published images are built by CI on every tag to `ghcr.io/motao123/rollcall` for `linux/amd64`, `linux/arm64` and `linux/arm/v7`:

```bash
docker run -d --name rollcall -p 127.0.0.1:19080:19080 -v rollcall-data:/data \
  -e ROLLCALL_ADMIN_PASSWORD='change-me-to-12+chars' \
  ghcr.io/motao123/rollcall:latest
```

1. Open <http://127.0.0.1:19080> and sign in as `admin` with the password you passed above (omit it to have a random password printed once in the container logs).
2. In the panel, open **Overview → ＋ Add node** and copy the one-line install command to a Linux node.
3. Wait a few seconds — the node comes online and metrics start moving.

The image sets `ROLLCALL_ADDR=0.0.0.0:19080`, `ROLLCALL_DATA=/data` and `ROLLCALL_ALLOW_INSECURE=1` so that the container can bind and store data; the port is bound to host loopback only. For public exposure, terminate TLS in a reverse proxy (see `deploy/docker-compose.yml` and `deploy/nginx.conf`) or pass `ROLLCALL_TLS_CERT` / `ROLLCALL_TLS_KEY` and set `ROLLCALL_ALLOW_INSECURE=0`.

A Compose sample with volume, timezone and trusted-proxy presets lives in [`deploy/docker-compose.yml`](deploy/docker-compose.yml):

```bash
export ROLLCALL_ADMIN_PASSWORD='change-me-to-12+chars'
docker compose -f deploy/docker-compose.yml up -d
```

### One-command production install (Linux + systemd, recommended)

Requires root, Linux + systemd and curl. The script downloads the requested or latest release, enforces the `SHA256SUMS` entry, ELF magic and `-version`, creates a `rollcall` system user, writes the new layout and waits for `/readyz`; upgrades preserve data and env and roll back automatically on failure. See `deploy/rollcall-install.sh --help` for all options.

```bash
# Latest release
curl -fsSL https://raw.githubusercontent.com/motao123/rollcall/main/deploy/rollcall-install.sh | sudo sh
# Pin a version (v1.79.0 shown)
curl -fsSL https://raw.githubusercontent.com/motao123/rollcall/main/deploy/rollcall-install.sh | sudo sh -s -- --version v1.79.0
```

New layout: binary `/opt/rollcall/rollcall-server`, config `/etc/rollcall/rollcall.env` (0600, never overwritten once present), data `/var/lib/rollcall`, systemd unit `/etc/systemd/system/rollcall-server.service`. On first install a random 48-character admin password is generated and **printed once** — sign in and change it under Settings → Admin account.

> Boundary: `rollcall-install.sh` enforces SHA-256/ELF/version checks but **does not verify the Ed25519 release signature**. Verify `.sig` yourself with `release.pub` (commands below) or use `deploy/rollcall-server-upgrade.sh` for signature-enforced upgrades (it requires a signature once `/etc/rollcall/release.pub` exists). The installer supports Linux + systemd only and **does not take over** the legacy manual layout (`/opt/rollcall/data` + `/etc/rollcall/server.env` + `deploy/rollcall-server.service`); see the [Chinese manual](docs/manual.md#五快速开始) and [`docs/operations.md`](docs/operations.md) for zero-copy migration and keeping the legacy layout.

### Manual / prebuilt binaries (legacy or custom layout)

Prebuilt binaries for amd64 / arm64 / arm / 386 (standard and SQLite servers, agent, mcp, vantage, theme, rollsign) are attached to every GitHub release together with `SHA256SUMS` (32 binaries in v1.79.0: Linux agents, macOS amd64/arm64, FreeBSD amd64 and Windows amd64 `rollcall-agent-windows-amd64.exe`). Only the 8 server binaries — `rollcall-server-linux-<arch>` and `rollcall-server-sqlite-linux-<arch>` for four architectures — carry Ed25519 release signatures (`.sig`); agents (including the Windows `.exe`) and the other tools are not signed with a release signature. The release public key is [`release.pub`](release.pub) in the repository root (`Kio4NqDhZtaBmIeOsopAG1s7G315DVhR3AkGhXaZYmQ=`). Release assets total 41: 32 binaries + `SHA256SUMS` + 8 `.sig` (CI publishes 33 first; the signing machine uploads the 8 signatures). Download the matching `.sig` and `rollsign` from the same release, then verify:

```bash
sha256sum -c --ignore-missing SHA256SUMS
rollsign verify-release -pubkey release.pub \
  -signature rollcall-server-linux-amd64.sig -file rollcall-server-linux-amd64
# prints the signed version (e.g. v1.79.0); the signature binds version, SHA-256 and file size
```

The one-command installer above is the recommended production path. The manual/legacy systemd layout (`/opt/rollcall/data`, `/etc/rollcall/server.env`, `deploy/rollcall-server.service`) remains supported for existing deployments and custom setups; see the [Chinese manual](docs/manual.md#五快速开始) for the 5-step walkthrough and Windows Agent manual steps.

### Windows Agent (manual install, v1.79.0+)

The release ships `rollcall-agent-windows-amd64.exe` (Windows core metrics + SMART). It carries **no release signature** and does **not** support self-update/rollback or the panel's `/agent/install.sh` one-line installer; download, verify and configure it manually:

```powershell
$V="v1.79.0"; $Base="https://github.com/motao123/rollcall/releases/download/$V"
Invoke-WebRequest "$Base/rollcall-agent-windows-amd64.exe" -OutFile rollcall-agent-windows-amd64.exe
Invoke-WebRequest "$Base/SHA256SUMS" -OutFile SHA256SUMS
(Get-FileHash .\rollcall-agent-windows-amd64.exe -Algorithm SHA256).Hash.ToLower()
Select-String -Path .\SHA256SUMS -Pattern 'rollcall-agent-windows-amd64.exe'
.\rollcall-agent-windows-amd64.exe -version
```

After the two hashes match, put `server` / `nodeId` / `token` into `agent.json`, verify one report with `-config .\agent.json -once`, then run it from Task Scheduler or in the foreground (there is no Windows service installer). See the [Chinese manual](docs/manual.md#五快速开始) for the full steps and privilege notes.

### Local demo

```bash
ROLLCALL_ADMIN_PASSWORD='demo-password-1234' \
  ./rollcall-server -addr 127.0.0.1:9188 -demo
```

`-demo` uses a temporary data directory with seeded sample data and removes it on exit.

## Configuration

High-value server flags can be supplied as `ROLLCALL_*` environment variables. For long-lived settings you can also use a TOML-subset config file via `-config <path>` (or `ROLLCALL_CONFIG`). Template with comments: [`deploy/rollcall.env.example`](deploy/rollcall.env.example) and [`deploy/rollcall.toml.example`](deploy/rollcall.toml.example).

**Precedence:** explicit CLI flag > `ROLLCALL_*` environment variable > config file > built-in default. The config file accepts only flat `key = value` lines (double-quoted strings with `\\ \" \n \t \r` escapes, single-quoted literal strings, `true`/`false`, integers/decimals, `#` comments); `[section]` headers, arrays and inline tables are rejected, as are the one-shot switches `-config`, `-demo`, `-version` and `-reset-admin-password`.

```toml
# /etc/rollcall/rollcall.toml (chmod 0600)
addr = "127.0.0.1:19080"
data = "/opt/rollcall/data"
timezone = "Asia/Shanghai"
trusted-proxies = "127.0.0.1/32"
backup-dir = "/opt/rollcall/backups"
backup-interval = "24h"
backup-keep = 14
cny-rate = 7.2
```

| Environment variable | Flag | Default | Notes |
|---|---|---|---|
| `ROLLCALL_ADDR` | `-addr` | `127.0.0.1:19080` | Listen address; non-loopback requires TLS or explicit `ROLLCALL_ALLOW_INSECURE=1` |
| `ROLLCALL_DATA` | `-data` | `./data` | Data directory |
| `ROLLCALL_TIMEZONE` | `-timezone` | system `TZ` | IANA name, e.g. `Asia/Shanghai` |
| `ROLLCALL_PANEL_LINK` | `-panel-link` | — | Public base URL used in alert links and install commands |
| `ROLLCALL_TRUSTED_PROXIES` | `-trusted-proxies` | loopback only | Comma-separated CIDRs of reverse proxies (required for correct `Secure` cookies and client IPs) |
| `ROLLCALL_TLS_CERT` / `ROLLCALL_TLS_KEY` | `-tls-cert` / `-tls-key` | — | Enable built-in HTTPS when both are set |
| `ROLLCALL_ALLOW_INSECURE` | `-allow-insecure` | `false` | Allow plaintext HTTP on non-loopback addresses |
| `ROLLCALL_ALLOW_PRIVATE_PROBES` | `-allow-private-probes` | `false` | Permit probing private targets |
| `ROLLCALL_ALLOW_PRIVATE_NOTIFY` | `-allow-private-notify` | `false` | Permit notifications to private targets |
| `ROLLCALL_ALLOW_PRIVATE_OFFSITE` | `-allow-private-offsite` | `false` | Permit offsite backups to private targets |
| `ROLLCALL_INSECURE_PROBE_TLS` | `-insecure-probe-tls` | `false` | Skip certificate verification for probes |
| `ROLLCALL_BACKUP_DIR` | `-backup-dir` | `<data>/backups` | Automatic encrypted backup directory |
| `ROLLCALL_BACKUP_INTERVAL` | `-backup-interval` | `24h` | Backup interval (`1m`–`30d`) |
| `ROLLCALL_BACKUP_KEEP` | `-backup-keep` | `14` | Backups to retain (`1`–`365`) |
| `ROLLCALL_AGENT_DIR` | `-agent-dir` | — | Directory with agent binaries for the one-line install command |
| `ROLLCALL_UPDATE_CHECK` | `-update-check` | `false` | Show an in-panel notice when a newer release exists (no auto-upgrade, no outbound call unless enabled) |
| `ROLLCALL_MCP_HTTP` | `-mcp-http` | `false` | Enable the optional read-only HTTP MCP endpoint `POST /mcp` (read-scope `rct_` tokens without admin scope only; no IP allowlist) |
| `ROLLCALL_ADMIN_USER` / `ROLLCALL_ADMIN_EMAIL` / `ROLLCALL_ADMIN_PASSWORD` | `-admin-user` etc. | `admin` / — / random | Admin account creation or reset only |
| `ROLLCALL_BACKUP_PASSWORD` | — | — | Passphrase for automatic encrypted backups |
| `ROLLCALL_SQLITE` | `-sqlite` | — | Optional SQLite database path (`-tags sqlite` build required; use the prebuilt `rollcall-server-sqlite-linux-<arch>`). Empty = default file backend |

Run `rollcall-server -h` for the full flag list (flags such as `-save-interval`, `-probe-interval`, `-cny-rate` and `-admin-token` are flag-only).

## Adding a node

The panel's **Add node** flow generates a one-line install command. If you prefer scripting:

```bash
# On the server: create a node (returns id + token; use /var/lib/rollcall/admin.token for the one-command layout)
TOKEN=$(cat /opt/rollcall/data/admin.token)
curl -s -X POST http://127.0.0.1:19080/api/admin/nodes \
  -H "X-Admin-Token: $TOKEN" -H "Content-Type: application/json" \
  -d '{"name":"edge-01","provider":"Hetzner","region":"Falkenstein","group":"prod"}'
```

Install the agent on the node with the generated command, then verify the node shows up as online. Host metrics need no extra privileges: the Linux agent reads `/proc` and `/sys` only.

## Operations, security and limits

- **Upgrades** — the one-command installer re-run (or `--version vX.Y.Z`) upgrades the new layout, preserves data/env and rolls back `.prev` automatically; legacy/manual layouts use `deploy/rollcall-server-upgrade.sh` (SHA-256, health probe, automatic rollback, Ed25519 release-signature verification once `release.pub` is installed). The agent supports signed self-update with rollback on Linux only. See [`docs/operations.md`](docs/operations.md) (Chinese).
- **Security** — see [`SECURITY.md`](SECURITY.md) for the vulnerability reporting process and design boundaries. Highlights: strict CSP without `unsafe-inline`, HttpOnly + SameSite=Strict sessions with TOTP and Passkey (WebAuthn ES256 implemented with the standard library), scoped API tokens, SSRF guards for probes/notifications/offsite, 32 release binaries with `SHA256SUMS` (41 assets after the 8 server `.sig`; agents, including the Windows `.exe`, are not release-signed) and separately signed agent self-updates with rollback. The one-command installer enforces SHA-256/ELF/version but not Ed25519; the optional HTTP MCP endpoint is disabled by default and accepts only read-scope `rct_` tokens without admin scope (no token-level IP allowlist).
- **Known limitations**
  - One owner account plus up to 50 team accounts with built-in roles (admin / operator / viewer) and custom roles (operate/manage/users); members can sign in with a password (optionally TOTP), Passkeys, OIDC SSO or SAML 2.0 SSO, and up to 8 extra tenant OIDC providers can be configured. The data plane stays single-tenant and single-instance (multi-tenant SaaS is explicitly out of scope).
  - Single process, single instance, file-based JSON snapshot + series append-log storage (an optional SQLite backend is available in the signed `rollcall-server-sqlite` variants; the default build has zero third-party dependencies); tested capacity is up to ~40 nodes on 1 vCPU / 1.5–2 GB RAM, ~100 nodes around 1.25 GB RSS.
  - No web terminal, remote command execution, scheduled tasks or remote-triggered upgrades — these are excluded by design.
  - Both public pages (`/status` and `/monitor`), the admin UI, API error messages and notification texts support Simplified Chinese and English; user-entered data (node names, notes) is shown as entered.
  - Container metrics cover Docker on Linux cgroup v2 only (systemd or cgroupfs driver; no Podman / containerd / Kubernetes), are kept on the latest snapshot only (no per-container history), and require upgrading the server before agents.
  - Windows Agent has a prebuilt `.exe` since v1.79.0, but only manual installation is supported: no self-update/rollback, no panel one-line installer and no Windows service installer. It collects the Windows core set + SMART, not the full Linux metric set.
  - The one-command installer requires Linux + systemd and root; it verifies SHA-256, ELF and `-version` but not Ed25519, and refuses to take over the legacy layout automatically (migration is manual; retaining the legacy layout is supported).
  - Remote read-only MCP is off by default, implements stateless JSON mode only (no SSE, sessions or batching), has no token-level source-IP allowlist, and uses an in-memory per-instance per-token rate limit (120 req/min); read-only means no write tools, not that data cannot leave your network.

## FAQ

- **Where is the first-login password?** The one-command installer prints a random 48-character password once and writes it to `/etc/rollcall/rollcall.env` (`ROLLCALL_ADMIN_PASSWORD`, mode 0600). For manual layouts set `ROLLCALL_ADMIN_PASSWORD` at startup, or read `data/initial-admin-password.txt` / the startup log (removed after the first successful login).
- **How do I expose it over HTTPS?** It listens on loopback by default — terminate TLS with a reverse proxy (Caddy / nginx) or use the built-in `ROLLCALL_TLS_CERT` / `ROLLCALL_TLS_KEY`. All three options are described in the manual (Chinese).
- **Does the agent need root or open any port?** No root; read-only `/proc` and `/sys`, outbound-only HTTPS reports, no listening sockets, and no `os/exec` import.
- **How much RAM for ~40 nodes?** About 1 vCPU / 1.5–2 GB; under 10 nodes starts at 512 MB.
- **How do I upgrade?** Re-run the one-command installer for the new layout (data and env are preserved, failed upgrades roll back `.prev`); legacy layouts use `deploy/rollcall-server-upgrade.sh` or replace the binary. See the [Chinese manual](docs/manual.md#六更新与升级).
- **Can the Windows Agent use one-line install or self-update?** No. Download and verify `rollcall-agent-windows-amd64.exe` manually and configure `agent.json`; `/agent/install.sh` and self-update/rollback are Linux-only.
- **How do AI clients connect remotely?** Enable `-mcp-http` or `ROLLCALL_MCP_HTTP=true`, create a read-scope `rct_` token without admin scope, and point the client at `POST /mcp`; `rollcall-mcp` remains the local stdio option. Both expose the same 11 read-only tools — see the [Chinese manual](docs/manual.md#十二http-apiv1-分页约定).

## Documentation

Detailed documentation is currently written in Chinese:

| Document | Contents |
|---|---|
| [`README.md`](README.md) | Quick start, capability overview and documentation map (Chinese) |
| [`docs/manual.md`](docs/manual.md) | Complete manual (Chinese): features, data collection, UI design, one-command/manual install and Windows Agent, upgrade, HTTP API and MCP, capacity baseline, known limitations |
| [`docs/architecture.md`](docs/architecture.md) | Process boundaries, data flow, storage layout, route auth levels, embedded frontend, test matrix |
| [`docs/operations.md`](docs/operations.md) | Deployment layout, upgrades and rollback, backup/restore, tokens and accounts |
| [`docs/release-checklist.md`](docs/release-checklist.md) | Release definition of done |
| [`CHANGELOG.md`](CHANGELOG.md) | Per-release change log with root-cause notes |
| [`docs/comparison-2026-12-30.md`](docs/comparison-2026-12-30.md) | Latest (2026-12-30) comparison against 8 high-star projects, gap analysis and prioritized roadmap (previous: [2026-12-20](docs/comparison-2026-12-20.md)) |
| [`ROADMAP.md`](ROADMAP.md) | Public roadmap, ICP, decision gates and explicit non-goals |

## Contributing

Contributions are welcome — bug reports, documentation, translations and code. Please read [`CONTRIBUTING.md`](CONTRIBUTING.md) and [`CODE_OF_CONDUCT.md`](CODE_OF_CONDUCT.md) first. For security issues, do not open a public issue; use the process in [`SECURITY.md`](SECURITY.md).

## License

[MIT](LICENSE)
