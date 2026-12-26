# Rollcall — Lightweight Fleet Monitoring

[![CI](https://github.com/motao123/rollcall/actions/workflows/ci.yml/badge.svg)](https://github.com/motao123/rollcall/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/motao123/rollcall?color=2f5d8a)](https://github.com/motao123/rollcall/releases/latest)
[![License: MIT](https://img.shields.io/github/license/motao123/rollcall)](LICENSE)
[![Go Version](https://img.shields.io/github/go-mod/go-version/motao123/rollcall)](go.mod)
[![GHCR](https://img.shields.io/badge/ghcr.io-motao123%2Frollcall-2f5d8a?logo=docker&logoColor=white)](https://github.com/motao123/rollcall/pkgs/container/rollcall)

**English** | [简体中文](README.md) · [Manual（中文）](docs/manual.md) · [Docs site](https://motao123.github.io/rollcall/en/) · [API Reference](https://motao123.github.io/rollcall/api.html)

> A zero-dependency, self-hosted server monitoring platform with a **read-only agent**: host metrics, service probes, alerts, an asset ledger and public status pages — shipped as a single binary.

**Live demo** (read-only seeded data — 15 sample nodes, 24 h history, sample alerts — reset daily): [console view](https://demo.163.227.192.54.nip.io/monitor) · [public status page](https://demo.163.227.192.54.nip.io/status). The deployment recipe (isolated systemd unit + reverse proxy) is in [`docs/operations.md`](docs/operations.md) (Chinese).

![Rollcall admin overview](docs/screenshots/overview.png)

| Dark theme | Node detail | Console monitor |
|---|---|---|
| ![Dark theme](docs/screenshots/dark.png) | ![Node detail](docs/screenshots/detail.png) | ![Console monitor](docs/screenshots/monitor.png) |

## Why Rollcall

Rollcall combines the **service probing and alerting** of Nezha with the **single-binary simplicity** of Komari, then removes the largest attack surface: the agent can only report.

- **The agent cannot execute anything.** `cmd/agent` does not import `os/exec`, never calls `net.Listen`, and the server never pushes commands to nodes. A compromised panel can at most forge metrics — it cannot run code on your fleet. The only code-replacement path is an optional, locally configured, Ed25519-signed self-update that the panel cannot trigger.
- **Zero third-party dependencies.** Built purely on the Go standard library, with the frontend embedded via `go:embed`. `go build` works offline; the whole UI is audited by hand-written tests and CI gates.
- **Batteries included for a small fleet.** Alert de-duplication (silences, digests, escalation, ACKs), renewal calendar and asset ledger, encrypted local + offsite (WebDAV/S3) backups, encrypted admin backup, Prometheus `/metrics`, a public status page, a REST API with OpenAPI, and a read-only MCP server.

| | Rollcall | Nezha | Komari | Beszel | Uptime Kuma |
|---|---|---|---|---|---|
| Host metrics | ✅ | ✅ | ✅ | ✅ | ✗ |
| Service probes (HTTP/TCP/DNS/ICMP) | ✅ | ✅ | ◐ | ◐ | ✅ (many types) |
| Web terminal / remote commands | — (by design) | ✅ | ✅ | ✗ | ✗ |
| Asset ledger, renewals, cost, traffic quota | ✅ | ✗ | ✗ | ✗ | ✗ |
| Public status page + themes | ✅ | ◐ | ◐ | ✗ | ✅ |
| Multi-user / OAuth | ✅ (team accounts, built-in & custom roles, OIDC + SAML SSO, member TOTP/Passkeys) | ✅ | ✅ | ✅ | ✅ |
| Third-party runtime dependencies | **none** | many | several | several | many |

## Features

- **Host monitoring** — CPU, memory, swap, load, disk (every mount point), network (every NIC, plus cumulative disk I/O), TCP connections, process count, uptime, and temperature sensors where available (each hwmon sensor is reported by name — chip plus label, up to 12, hottest kept as the alerting `tempC`). On Linux cgroup v2 hosts the agent also reports a Docker container summary (name, image, CPU % on the `docker stats` scale, working-set memory vs limit, PIDs, cumulative OOM kills; up to 12 containers, read-only from cgroup files with no `docker` commands). Linux agents collect the full set, including PSI pressure (`/proc/pressure`), disk busy/await (from `/proc/diskstats` deltas), per-core peak CPU and mdadm RAID status; Windows agents collect the core set plus disk I/O and disk health (NVMe/ATA SMART); macOS and FreeBSD agents report core host metrics (CPU, memory, root filesystem, load, uptime) without network, process, PSI, disk I/O or SMART data. Historical data is tiered (1m / 5m / 1h) with 1h–365d ranges.
- **Service probes from the server** — HTTP(S), TCP, DNS, ICMP (IPv4 and IPv6). Tracks availability, latency, jitter, packet loss, HTTP status and TLS certificate days remaining (on-demand test results also include the leaf certificate issuer and expiry timestamp). HTTP probes support a custom method (`GET` / `HEAD` / `POST`), custom headers, a POST body up to 4 KB, and response assertions: substring match, or JSON dot-path existence/equality such as `data.ok == "true"` or `items.0.status` existing (first 64 KB of the response). A healthy status code with a failing assertion marks the probe as failed with a specific reason in `detail`. Targets are checked against an SSRF guard (loopback / RFC1918 / link-local / metadata denied by default, redirects re-validated per hop). Every probe type accepts `ipVersion` (`4` / `6`, empty = auto) to pin the address family across HTTP redirect chains, TCP, TLS, NTP, DNS and ICMP; TLS probes also support STARTTLS upgrade (`tlsStartTls`: smtp / imap / pop3) before the handshake, a minimum TLS version (`tlsMinVersion`: 1.2 / 1.3) and report the negotiated protocol/cipher in `detail`; `domain` probes read domain expiry and registrar via RDAP (alert metric `domain_days`, default template at 30 days); `snmp` probes run SNMPv2c GET requests for a single OID with a dependency-free BER codec and an optional expected-value assertion.
- **Alerts and notifications** — threshold rules with sustained-duration suppression, per-service targeting, traffic quotas, certificate expiry, trend predictions (`pred_disk_days`, `pred_traffic_days`), and control-plane self-checks. 21 built-in channels (Telegram, Slack, Discord, Microsoft Teams, Matrix, PagerDuty, WxPusher, PushDeer, Mattermost, Email, Gotify, ntfy, Pushover, WeCom, webhook, …), plus local plugins. A persistent outbox retries with backoff; global/rule silences, quiet hours, digests and escalation are built in.
- **Public status pages** — `/status` and `/monitor` with a self-hosted lightweight runtime, dark/light themes, theme packs, drag-and-drop layout, manual incidents and maintenance, all served with a strict CSP. A shields-style SVG badge is available at `/badge.svg` (`?metric=status|uptime`, `?label=`), behind the same public gate and exposing only aggregate status. Both public pages (`/status` and the `/monitor` console view) are bilingual: Simplified Chinese by default, English via `?lang=en` or the language button in the top bar (the choice is remembered in `localStorage` and shared across both pages); the admin UI is bilingual as well (2,000+ entry English dictionary covering every UI string, with language buttons on the login page and header; API errors and notification messages follow the same cookie). Up to 10 custom hostnames can be whitelisted (`domains` in the status-page config) so that visiting `/` on those hosts renders the public status page instead of the admin shell; the enabled/token gates apply the same way. Besides the primary `/status` page, up to 10 extra status pages can be created at `/status/<slug>` (admin UI: Status page → Extra status pages; API: `/api/admin/status-pages*`). Each has its own enabled flag, access token, hidden nodes and public notes, visible fields, blocks, title, announcement and custom hostnames while sharing the same shell and assets; their data endpoints (`/api/status/<slug>` plus `/node/<hid>`, `/incidents`, `/stream`) are filtered by that page's configuration, token cookies are per page (`rollcall_st_<slug>`) and a hostname can only belong to one page. Theme packs can be scaffolded, validated and listed with the bundled `rollcall-theme` CLI (`init` / `validate` / `list`); a starter theme lives under `examples/themes/aurora-minimal/` and the developer guide is [`docs/themes.md`](docs/themes.md).
- **Passive heartbeat monitoring** — a push URL per heartbeat item (`GET/POST /api/ping/<token>`), alerting when reports go missing; items use a fixed interval + grace or a 5-field **Cron schedule** (`@daily` presets supported, judged by "next scheduled time + grace", server local time).
- **Multi-vantage probes** — a separate `rollcall-vantage` worker pulls probe targets with its own token and reports results from another network, so you can distinguish "the target is down" from "the control plane's network is down".
- **Event webhooks** — subscribe external endpoints (Settings → Event Subscriptions) to `node.status`, `service.status`, `cert.expiring` and `backup.failed`. Each event is a JSON POST of `{id,type,ts,data}`, signed with HMAC-SHA256 over `timestamp + "." + body` in `X-Rollcall-Signature` / `X-Rollcall-Timestamp`; the same `X-Rollcall-Delivery` event ID is reused across retries so receivers can de-duplicate. Deliveries require a 2xx response (no redirects, 10 s timeout) and retry with backoff (10 s / 1 m / 5 m / 15 m, up to 5 attempts); the panel keeps the latest 60 attempts and offers a synchronous test button. Outbound targets share the notification SSRF policy (`-allow-private-notify` permits loopback/private networks).
- **Team accounts and roles** — besides the owner account (`admin-user.json`, with TOTP and Passkey), up to 50 team members (`data/team-users.json`, mode 0600) can be created under Settings → Account → Team members. Roles: `admin` (everything except owner security and team management), `operator` (read-only plus alert acknowledge/silence, notify retry, maintenance windows and manual incidents) and `viewer` (read-only dashboard). Members sign in with their own password (PBKDF2) and can self-enable TOTP two-factor authentication under My Account (no Passkey); changing a role, disabling, resetting a password or deleting the member invalidates their sessions immediately. Permissions are enforced by the router (`403` on insufficient role, never `401`), the audit log records the acting username, and admin-scoped API tokens cannot reach owner-only endpoints.
- **Single sign-on (OIDC)** — connect any OpenID Connect provider (Keycloak, Authentik, Dex, Okta, …) under Settings → Account → Single sign-on. The login page then shows an SSO button (label configurable). Login uses the authorization code flow with PKCE (S256) plus state and nonce checks; ID Tokens are verified for RS*/PS*/ES* signatures (none and HS* are rejected) with iss/aud/exp/nonce validation. Accounts map from a bound subject (sub) to a verified e-mail / username to the owner e-mail, and can optionally auto-provision team members with a default role (they have no usable password and sign in via SSO only). An optional verified e-mail domain allowlist is supported; `/api/admin/oidc*` is owner-only and the client secret is never returned to the browser.
- **v1.77.0 broader monitoring coverage** — ① new **domain expiry probe** (`domain`): RDAP lookup of expiry date and registrar, shown in the services "cert / domain" column, plus alert metric `domain_days` (default template: expiring within 30 days); ② new **SNMP v2c probe** (`snmp`): dependency-free BER codec, GetRequest for a single OID, optional expected-value assertion, formatting for INTEGER / OCTET STRING / OID / IpAddress / Counter32 / Gauge32 / TimeTicks / Counter64; ③ **TLS minimum version** (`tlsMinVersion`: 1.2 / 1.3) enforced during the handshake, with negotiated protocol and cipher reported in `detail`; ④ **Cron-scheduled heartbeats** (5-field expressions, Vixie OR semantics for day/day-of-week, judged by next scheduled time + grace).
- **v1.76.0 pressure diagnostics & probe depth** — ① Linux collection adds **PSI pressure** (`/proc/pressure/{cpu,memory,io}` some/full avg10/60/300, capability `psi`), **disk busy / await** (`/proc/diskstats` deltas: io_ticks busy ratio, average await, read/write throughput for up to 4 whole disks) and **per-core peak CPU** (`cpuMaxCore`), all shown on the node detail page; ② six new alert metrics: `psi_cpu`, `psi_mem`, `psi_io`, `disk_io`, `disk_await`, `cpu_core` (absent data never triggers); ③ probes add **IP family** `ipVersion` (`4` / `6` / auto, enforced across HTTP redirects, TCP, TLS, NTP, DNS and ICMP) and **TLS STARTTLS** `tlsStartTls` (smtp / imap / pop3 negotiation before the TLS handshake and certificate checks); ④ three new notification channels: **WxPusher**, **PushDeer** and **Mattermost** (21 built in); ⑤ the read-only MCP server adds `get_overview_trend`, `list_rules`, `list_renewals` and `get_compare` (11 tools total).
- **v1.75.0 probes, collection & operations** — ① new **TLS probe** (`tls`): completes a TLS handshake on any port and records certificate days/issuer/expiry (feeding the existing `cert_days` alert and certificate display), with `tlsServerName` (SNI/verification hostname) and `tlsMinDays`; ② HTTP additions: `noRedirects` (assert 301/302 without following), `hostHeader` (custom Host header without changing the probe target), `assertHeader` (`Name: value`, empty value only requires presence); ③ Linux collection adds **inode usage** (root and mounts) and **mdadm software RAID status** (`raids`: name/level/state/active-total/degraded from `/proc/mdstat`), shown on the node detail page; ④ new alert metrics `inode` and `raid_degraded`; ⑤ maintenance windows support **recurrence** (none/daily/weekly/monthly, anchored to the start time in local time); ⑥ new **shields.io endpoint badge** `/badge.json` (per-page `/status/<slug>/badge.json`, custom domain root `/badge.json`).
- **v1.74.0 probe & collection depth** — ① probe engine v2: HTTP methods PUT/PATCH/DELETE/OPTIONS, status-code assertion (`assertStatus`), slow-response assertion (`assertMaxMs`), failure retries (`retries` 0–3, all probe types), DNS record type/expected value (`dnsRecord`/`dnsExpect`), TCP send/banner check (`tcpSend`/`tcpExpect`), and a new **NTP probe** (clock offset + stratum + max-offset failure threshold); ② Linux collection adds **top 5 processes** (PID/name/CPU%/RSS, read-only /proc diffing) and the **conntrack table usage** (`nf_conntrack_count/max`), shown on the node detail page; ③ four new alert metrics: `steal`, `iowait`, `conntrack`, `disk_health` (0=ok / 1=warning / 2=critical); ④ public status pages now expose an **Atom feed** at `/status/feed.xml` and `/status/<slug>/feed.xml` (custom domain root `/feed.xml`), respecting page gating, incident visibility and history days, with an alternate link in the HTML head and hash-based entry IDs that never expose internal IDs.
- **v1.73.0 completion release** — SAML 2.0 SSO, multi-tenant OIDC providers, custom roles (operate/manage/users), member-level Passkeys, English admin UI plus English API errors and notifications, disk health via SMART/NVMe read-only ioctls, append-only series log with optional SQLite backend (build tag `sqlite`, `-sqlite`), macOS/FreeBSD agents, admin panel theme presets with allow-listed custom color tokens, the official theme marketplace (`rollcall-theme search/install`), and per-page `/monitor/<slug>` and `/status/<slug>/badge.svg`.
- **v1.73.1 fixes & completion** — ① the English admin UI is now template-safe: `tr()` only translates text nodes and `placeholder` / `title` / `aria-label` values via the shared fragment splitter (`app-i18n-html.js`), so `id`/`class`/`data-*` attributes are preserved byte-for-byte; the dictionary was rebuilt from 2,000 pure-text keys (100% coverage of all `tr()` text, verified by a frontend unit guard) and the module initialisation now runs after the dictionary is defined; ② Windows agents report disk health (NVMe SMART/Health Log via `IOCTL_STORAGE_QUERY_PROPERTY` — works without elevation — and ATA SMART READ DATA; model/temperature/wear/power-on hours/media errors); ③ prebuilt SQLite server variants (`rollcall-server-sqlite-linux-<arch>`, signed; `make sqlite` for local builds) plus CI `-tags sqlite` tests with a 40-node × 2880-point (full 24 h ring) scale/reopen regression; ④ CI now runs real macOS (`macos-latest`) and FreeBSD (VM) jobs executing `TestCollectLiveBSD` and the agent binary, and the release job depends on both; ⑤ `TestCollectLiveWindows` runs on the real Windows runner.
- **Member two-factor authentication and role-aware UI (v1.72.0)** — team members (admin / operator / viewer) can enable or disable TOTP under the user menu → My Account (`#/account`) by confirming their current password and a 6-digit code; once enabled, password sign-in requires the code (single-use time step, replays rejected) while OIDC SSO sign-in is unaffected. `POST /api/admin/me/totp` uses the new session-only `authSelf` level (panel session + same-origin header; admin tokens and API tokens are rejected). In the main views (overview, nodes, node detail, services, alerts, assets, compare) read-only and operator roles no longer see management controls such as add-node, Nezha import, batch operations, edit/delete, agent tokens, traffic adjustment, renewal entry, rule toggles/editing or favoriting; operators keep alert acknowledge and silence.
- **Asset ledger** — provider, region, price, renewal date, traffic quota and billing cycle for each node, with rollups across the fleet.
- **Backups** — optional encrypted automatic backups, offsite sync to WebDAV or S3-compatible storage (SigV4 implemented with the standard library), and one-click download/restore from the panel.
- **Automation** — scoped API tokens (read-only / admin, path prefixes, expiry), a versioned `/api/v1` with server-side pagination that covers every read-only resource (alerts, alert archive, nodes, node detail & series, services, rules, overview, trends, live state, assets, renewals, node/service comparison, notify jobs and audit), a public OpenAPI 3.0.3 document (`/api/v1/openapi.json`) kept in sync with the router by tests, Prometheus `/metrics`, CSV exports, and a read-only MCP stdio server for AI tooling.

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

Storage is a memory ring buffer plus JSON snapshots (`state.json`, `history.json`, per-node `series/<id>.json.gz`), written atomically and guarded by a single-instance lock.

## Quick start

### Docker (recommended)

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

### Binary install

Prebuilt binaries for amd64 / arm64 / arm / 386 (server, agent, mcp, vantage, rollsign) are attached to every GitHub release together with `SHA256SUMS`; server releases are also signed with Ed25519 (`.sig`). See the [Chinese manual](docs/manual.md#五快速开始) for the 5-step binary walkthrough and the hardened systemd unit in `deploy/rollcall-server.service`.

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
| `ROLLCALL_ADMIN_USER` / `ROLLCALL_ADMIN_EMAIL` / `ROLLCALL_ADMIN_PASSWORD` | `-admin-user` etc. | `admin` / — / random | Admin account creation or reset only |
| `ROLLCALL_BACKUP_PASSWORD` | — | — | Passphrase for automatic encrypted backups |

Run `rollcall-server -h` for the full flag list (flags such as `-save-interval`, `-probe-interval`, `-cny-rate` and `-admin-token` are flag-only).

## Adding a node

The panel's **Add node** flow generates a one-line install command. If you prefer scripting:

```bash
# On the server: create a node (returns id + token)
TOKEN=$(cat /opt/rollcall/data/admin.token)
curl -s -X POST http://127.0.0.1:19080/api/admin/nodes \
  -H "X-Admin-Token: $TOKEN" -H "Content-Type: application/json" \
  -d '{"name":"edge-01","provider":"Hetzner","region":"Falkenstein","group":"prod"}'
```

Install the agent on the node with the generated command, then verify the node shows up as online. Host metrics need no extra privileges: the Linux agent reads `/proc` and `/sys` only.

## Operations, security and limits

- **Upgrades** — server upgrades use the release binaries with the one-click `deploy/rollcall-server-upgrade.sh` (SHA-256 check, health probe, automatic rollback, optional Ed25519 release signature verification); the agent supports signed self-update with rollback on Linux. See [`docs/operations.md`](docs/operations.md) (Chinese).
- **Security** — see [`SECURITY.md`](SECURITY.md) for the vulnerability reporting process and design boundaries. Highlights: strict CSP without `unsafe-inline`, HttpOnly + SameSite=Strict sessions with TOTP and Passkey (WebAuthn ES256 implemented with the standard library), scoped API tokens, SSRF guards for probes/notifications/offsite, signed updates.
- **Known limitations**
  - One owner account plus up to 50 team accounts with built-in roles (admin / operator / viewer) and custom roles (operate/manage/users); members can sign in with a password (optionally TOTP), Passkeys, OIDC SSO or SAML 2.0 SSO, and up to 8 extra tenant OIDC providers can be configured. The data plane stays single-tenant and single-instance (multi-tenant SaaS is explicitly out of scope).
  - Single process, single instance, JSON snapshot storage (an optional SQLite backend is available in the signed `rollcall-server-sqlite` variants; the default build has zero third-party dependencies); tested capacity is up to ~40 nodes on 1 vCPU / 1.5–2 GB RAM, ~100 nodes around 1.25 GB RSS.
  - No web terminal, remote command execution, scheduled tasks or remote-triggered upgrades — these are excluded by design.
  - Both public pages (`/status` and `/monitor`), the admin UI, API error messages and notification texts support Simplified Chinese and English; user-entered data (node names, notes) is shown as entered.
  - Container metrics cover Docker on Linux cgroup v2 only (systemd or cgroupfs driver; no Podman / containerd / Kubernetes), are kept on the latest snapshot only (no per-container history), and require upgrading the server before agents.

## FAQ

- **Where is the first-login password?** Set `ROLLCALL_ADMIN_PASSWORD` at startup, or read `data/initial-admin-password.txt` / the startup log (removed after the first successful login).
- **How do I expose it over HTTPS?** It listens on loopback by default — terminate TLS with a reverse proxy (Caddy / nginx) or use the built-in `ROLLCALL_TLS_CERT` / `ROLLCALL_TLS_KEY`. All three options are described in the manual (Chinese).
- **Does the agent need root or open any port?** No root; read-only `/proc` and `/sys`, outbound-only HTTPS reports, no listening sockets, and no `os/exec` import.
- **How much RAM for ~40 nodes?** About 1 vCPU / 1.5–2 GB; under 10 nodes starts at 512 MB.

## Documentation

Detailed documentation is currently written in Chinese:

| Document | Contents |
|---|---|
| [`README.md`](README.md) | Quick start, capability overview and documentation map (Chinese) |
| [`docs/manual.md`](docs/manual.md) | Complete manual (Chinese): features, data collection, UI design, installation, upgrade, HTTP API, capacity baseline, known limitations |
| [`docs/architecture.md`](docs/architecture.md) | Process boundaries, data flow, storage layout, route auth levels, embedded frontend, test matrix |
| [`docs/operations.md`](docs/operations.md) | Deployment layout, upgrades and rollback, backup/restore, tokens and accounts |
| [`docs/release-checklist.md`](docs/release-checklist.md) | Release definition of done |
| [`CHANGELOG.md`](CHANGELOG.md) | Per-release change log with root-cause notes |
| [`docs/comparison-2026-12-20.md`](docs/comparison-2026-12-20.md) | Comparison against Nezha / Komari / Beszel / Uptime Kuma and roadmap |

## Contributing

Contributions are welcome — bug reports, documentation, translations and code. Please read [`CONTRIBUTING.md`](CONTRIBUTING.md) and [`CODE_OF_CONDUCT.md`](CODE_OF_CONDUCT.md) first. For security issues, do not open a public issue; use the process in [`SECURITY.md`](SECURITY.md).

## License

[MIT](LICENSE)
