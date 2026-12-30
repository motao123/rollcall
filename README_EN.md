<p align="center">
  <img src="docs/assets/rollcall-mark.svg" width="88" alt="Rollcall">
</p>

<h1 align="center">Rollcall</h1>

<p align="center"><strong>Self-hosted fleet monitoring with read-only agents — a monitoring console that cannot be used to run commands</strong><br>
Host metrics · Service probes · Alert orchestration · Asset ledger · Public status pages · Read-only MCP — in one binary</p>

<p align="center">
  <a href="https://github.com/motao123/rollcall/actions/workflows/ci.yml"><img src="https://github.com/motao123/rollcall/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="https://github.com/motao123/rollcall/releases/latest"><img src="https://img.shields.io/github/v/release/motao123/rollcall?color=2f5d8a" alt="Release"></a>
  <a href="https://motao123.github.io/rollcall/en/"><img src="https://img.shields.io/badge/docs-motao123.github.io-2f5d8a" alt="Docs"></a>
  <a href="https://demo.163.227.192.54.nip.io/monitor"><img src="https://img.shields.io/badge/demo-online-2ea44f" alt="Live demo"></a>
  <a href="LICENSE"><img src="https://img.shields.io/github/license/motao123/rollcall" alt="License: MIT"></a>
  <a href="go.mod"><img src="https://img.shields.io/github/go-mod/go-version/motao123/rollcall" alt="Go version"></a>
  <a href="https://github.com/motao123/rollcall/pkgs/container/rollcall"><img src="https://img.shields.io/badge/ghcr.io-motao123%2Frollcall-2f5d8a?logo=docker&logoColor=white" alt="GHCR"></a>
</p>

<p align="center"><b>English</b> | <a href="README.md">简体中文</a></p>

Rollcall is a self-hosted monitoring and operations console for **5–100 VPS instances or small fleets**: host metrics, 9 probe types, alert orchestration, asset and renewal tracking, public status pages and a read-only AI interface (MCP) — shipped as a **single binary with zero third-party runtime dependencies in the default build**.

The central trade-off is simple: **the agent is read-only, never listens on a port, never imports `os/exec`, and the panel cannot push commands to nodes**. Even a compromised panel can at most forge metrics; it cannot run code on your fleet. That is a security boundary and a design premise, not a missing feature.

Current version **v1.80.0** (`./rollcall-server -version`) · [Release](https://github.com/motao123/rollcall/releases/latest) · [CHANGELOG](CHANGELOG.md)

> **Live demo** (read-only seeded data: 15 sample nodes, 24 h history, sample alerts; reset daily): [console view](https://demo.163.227.192.54.nip.io/monitor) · [public status page](https://demo.163.227.192.54.nip.io/status) · [read-only admin demo](https://demo.163.227.192.54.nip.io/admin) (username `demo`, password `rollcall-demo-viewer`, viewer role). Public pages are bilingual — add `?lang=en` to the URLs.

<p align="center">
  <a href="https://demo.163.227.192.54.nip.io/monitor"><img src="docs/screenshots/overview.png" alt="Rollcall admin overview (click to open the live demo)" width="900"></a>
</p>
<p align="center"><sub>Admin overview · click the image to open the live demo</sub></p>

**On this page:** [Quick start](#quick-start) · [Features](#features) · [Why Rollcall](#why-rollcall) · [How it compares](#how-it-compares) · [Security & verification](#security--verification) · [Platforms & limitations](#platforms--limitations) · [Configuration](#configuration) · [Docs](#documentation) · [FAQ](#faq) · [Contributing](#contributing)

## Quick start

The control plane runs on Linux (Docker or systemd). Agents are also available for Windows, macOS and FreeBSD — see [Platforms & limitations](#platforms--limitations).

### Option 1 — Docker, fastest trial

```bash
docker run -d --name rollcall -p 127.0.0.1:19080:19080 -v rollcall-data:/data \
  -e ROLLCALL_ADMIN_PASSWORD='change-me-to-12+chars' \
  ghcr.io/motao123/rollcall:latest
```

1. Open <http://127.0.0.1:19080> and sign in as `admin` with the password above.
2. Go to **Overview → ＋ Add node** and copy the one-line installer to a Linux node.
3. Return to the panel — the node comes online and metrics start moving.

> Secure defaults: the container port is bound to host loopback only, and the image sets `ROLLCALL_ALLOW_INSECURE=1` because it listens on the container bridge. Put HTTPS in front (reverse proxy or built-in TLS) before exposing it publicly; see [manual §8](docs/manual.md#八安全设计要点). Pin a release with `ghcr.io/motao123/rollcall:1.80.0`.

**Docker Compose (persistent setup)**:

```bash
curl -fsSLO https://raw.githubusercontent.com/motao123/rollcall/main/deploy/docker-compose.yml
export ROLLCALL_ADMIN_PASSWORD='change-me-to-12+chars'
docker compose up -d
docker compose logs rollcall   # prints a random initial password once if none was set
```

The template [`deploy/docker-compose.yml`](deploy/docker-compose.yml) includes a named volume, timezone, trusted-proxy and TLS notes. Images are published by CI for `linux/amd64`, `linux/arm64` and `linux/arm/v7`.

### Option 2 — one-command production install (Linux + systemd)

```bash
curl -fsSL https://raw.githubusercontent.com/motao123/rollcall/main/deploy/rollcall-install.sh | sudo sh
# Pin a version (v1.80.0 shown)
curl -fsSL https://raw.githubusercontent.com/motao123/rollcall/main/deploy/rollcall-install.sh | sudo sh -s -- --version v1.80.0
```

The installer downloads the requested or latest release, verifies `SHA256SUMS`, the ELF header and `-version`, creates the `rollcall` system user, installs `/opt/rollcall/rollcall-server`, `/etc/rollcall/rollcall.env` and a systemd unit, stores data in `/var/lib/rollcall`, starts the service and waits for `/readyz`. A failed upgrade rolls back to `.prev` automatically. On first install it generates a 48-character admin password and **prints it once** — sign in and change it under Settings → Admin account.

> Boundaries: the installer enforces SHA-256/ELF/version checks but **not** the Ed25519 release signature. Verify `.sig` yourself as shown under [Security & verification](#security--verification), or use `deploy/rollcall-server-upgrade.sh` for signature-enforced upgrades once `/etc/rollcall/release.pub` exists. The installer is Linux + systemd only and **will not take over** the legacy manual layout (`/opt/rollcall/data` + `/etc/rollcall/server.env`); see [`docs/operations.md`](docs/operations.md) for migration.

<details>
<summary><b>More install options</b>: manual binaries, Windows Agent, local demo (click to expand)</summary>

#### Manual binaries (custom or legacy systemd layout)

```bash
V=v1.80.0
BASE="https://github.com/motao123/rollcall/releases/download/$V"
curl -fsSLO "$BASE/rollcall-server-linux-amd64" "$BASE/SHA256SUMS"
sha256sum -c --ignore-missing SHA256SUMS
sudo install -m 0755 rollcall-server-linux-amd64 /opt/rollcall/rollcall-server
# legacy systemd layout: /opt/rollcall/data + /etc/rollcall/server.env + deploy/rollcall-server.service
```

See the [manual §5](docs/manual.md#五快速开始) (Chinese) for the 5-step walkthrough, legacy migration and agent setup.

#### Windows Agent (manual install, v1.79.0+)

The release ships `rollcall-agent-windows-amd64.exe` (Windows core metrics + SMART). It carries **no release signature** and does **not** support self-update/rollback or the panel's `/agent/install.sh` one-line installer:

```powershell
$V="v1.80.0"; $Base="https://github.com/motao123/rollcall/releases/download/$V"
Invoke-WebRequest "$Base/rollcall-agent-windows-amd64.exe" -OutFile rollcall-agent-windows-amd64.exe
Invoke-WebRequest "$Base/SHA256SUMS" -OutFile SHA256SUMS
(Get-FileHash .\rollcall-agent-windows-amd64.exe -Algorithm SHA256).Hash.ToLower()
Select-String -Path .\SHA256SUMS -Pattern 'rollcall-agent-windows-amd64.exe'
.\rollcall-agent-windows-amd64.exe -version
```

Once both hashes match, put `server` / `nodeId` / `token` into `agent.json`, verify one report with `-config .\agent.json -once`, then run it from Task Scheduler or in the foreground. Full steps: [manual §5](docs/manual.md#五快速开始) (Chinese).

#### Local demo

```bash
go build -o rollcall-server ./cmd/server
ROLLCALL_ADMIN_PASSWORD='demo-password-1234' \
  ./rollcall-server -addr 127.0.0.1:9188 -demo
```

`-demo` uses a temporary data directory with 15 seeded nodes and removes it on exit; no real probes are sent. Demo mode also creates a fixed read-only viewer account `demo` / `rollcall-demo-viewer` (role=viewer; cannot change settings), while the admin password remains random and is only written to the startup log.

</details>

## Features

- **Host monitoring** — CPU, memory/swap, load, disk usage and inodes across mount points, network, temperature sensors. Linux also collects PSI pressure, disk busy/await, per-core peak CPU, SMART, mdadm RAID, top 5 processes, conntrack and a Docker container summary. Windows collects the core set plus SMART; macOS and FreeBSD report core host metrics.
- **Service probes** — 9 types: HTTP, HTTPS, TCP, DNS, ICMP (IPv4/IPv6), NTP, TLS, domain expiry and SNMP v2c. HTTP supports custom methods, headers, POST bodies, status/latency assertions, keyword/JSON/response-header assertions, redirect and Host control; also TCP banner checks, DNS record expectations, TLS STARTTLS and minimum versions, IP family pinning and failure retries. A separate `rollcall-vantage` worker can probe from other networks.
- **Heartbeat task monitoring** — heartbeat items support fixed intervals or Cron schedules; the public URL accepts `/start`, `/fail` and `/<exit code>` (0 = success, non-zero = failure), records run duration, the latest 50 reports and optional success/failure keywords. Overdue runs trigger the Heartbeat overdue rule and failed runs trigger the Heartbeat task failed rule (with exit code, duration and reason). Reports are inbound-only; full request bodies are not stored.
- **Alerts and notifications** — 30+ alert metrics (host, service, certificate, domain, heartbeat task success/failure, self-checks), sustained-duration rules, silences/quiet hours, digests, ACKs, escalation, recurring maintenance windows; 21 built-in channels plus local plugins and event-subscription webhooks; persistent outbox with retries and scheduled reports.
- **Assets and backups** — provider, region, price, currency, renewal date, traffic quota, monthly cost and remaining value. Encrypted v3 backups (config + aggregated monitoring history, AES-256-GCM) with scheduled local, WebDAV and S3-compatible offsite copies and in-panel restore.
- **Public status pages** — `/status` and `/monitor`; up to 10 extra pages, custom domains, theme packs, Atom feed, `badge.svg` / `badge.json`, announcements and manual incidents under a strict CSP.
- **Teams and security** — owner plus up to 50 members, built-in and custom roles, OIDC, SAML 2.0 SP, TOTP, Passkeys, audit log and scoped API tokens (optional IP/CIDR source allowlist shared by REST and MCP). The agent is read-only with no command channel.
- **Automation and AI** — read-only `/api/v1` with OpenAPI 3.0.3 (17 paths), Prometheus `/metrics`, CSV exports, event webhooks and 11 read-only MCP tools: local stdio via `rollcall-mcp`, or an optional remote HTTP `POST /mcp` (disabled by default; accepts only `rct_` read tokens without the `admin` scope, plus optional `paths` and IP/CIDR source allowlist).
- **Distribution and delivery** — single binary with embedded frontend; 32 release binaries (including Windows/macOS/FreeBSD agents), multi-arch GHCR images and a Linux one-command installer; Chinese/English admin and public pages; CI runs race, SQLite, real-browser and real macOS/FreeBSD/Windows jobs.

Full field lists, assertion options, API semantics and capacity numbers are in the [manual](docs/manual.md) (Chinese).

<details>
<summary><b>More screenshots</b> (dark theme, node detail, console monitor, probes, alerts, assets, settings, mobile)</summary>

| Dark theme | Node detail | Console monitor |
|---|---|---|
| ![Dark theme](docs/screenshots/dark.png) | ![Node detail](docs/screenshots/detail.png) | ![Console monitor](docs/screenshots/monitor.png) |

| Service probes | Alerts | Asset ledger |
|---|---|---|
| ![Service probes](docs/screenshots/services.png) | ![Alerts](docs/screenshots/alerts.png) | ![Asset ledger](docs/screenshots/assets.png) |

| Nodes | Settings | Mobile |
|---|---|---|
| ![Nodes](docs/screenshots/nodes.png) | ![Settings](docs/screenshots/settings.png) | ![Mobile](docs/screenshots/mobile.png) |

</details>

## Why Rollcall

- **A read-only agent by construction.** `cmd/agent` does not import `os/exec` and never listens on a port; the server never pushes commands. Agent self-update is Linux-only, triggered only by a local signed manifest configured on the node, and the panel cannot trigger it.
- **Zero third-party dependencies in the default build.** The default binaries use only the Go standard library plus a `go:embed` frontend and build offline. The 19 indirect requirements in `go.mod` serve only the optional SQLite variant (`-tags sqlite`, pure-Go `modernc.org/sqlite`); the default build does not compile them.
- **The operations loop is included.** Alert orchestration, asset lifecycle, traffic quotas, encrypted/offsite backups, public status pages, team SSO, audit log, OpenAPI, Prometheus and read-only MCP all live in one binary — no external database or message queue required (except the optional SQLite variant).

**A good fit if** you run 5–100 VPS instances or a small fleet, want minimum privileges on monitored nodes, need public status pages, renewals/cost tracking, team collaboration or read-only AI queries, and prefer a single binary with low operational overhead.

**Not a good fit if** you need WebSSH, batch commands, file management or scheduled tasks; Kubernetes, logs/traces, APM or full-stack observability; or 90+ notification channels, dozens of protocol types and dozens of UI languages. Those have better-suited tools and are outside Rollcall's roadmap.

## How it compares

Legend: `✅` native/complete · `◐` partial or requires extra configuration · `✗` not offered · `—` explicitly out of scope.

| Capability | Rollcall | Uptime Kuma | Beszel | Nezha | Komari |
|---|---|---|---|---|---|
| Host resource monitoring | ✅ full on Linux; tiered on Win/macOS/BSD | ✗ | ✅ | ✅ | ✅ |
| Service probes (types) | ✅ 9 | ✅ more types | ◐ HTTP/TCP/ICMP/DNS | ◐ HTTP/ICMP/TCP | ◐ HTTP/TCP/ICMP |
| Probe assertions / multi-step | ◐ fixed fields; no multi-step | ◐ keyword/JSON | ◐ thresholds/loss | ◐ alert rules, not probe assertions | ✗ |
| Asset / renewal / cost ledger | ✅ | ✗ | ✗ | ✗ | ✗ |
| Public status pages / themes | ✅ multi-page/domains/themes/Atom/badges | ✅ multi-page/domains/RSS | ✗ | ◐ user frontend/themes | ◐ public board/themes |
| Multi-user / SSO / 2FA | ✅ roles + custom roles, OIDC/SAML, TOTP/Passkey | ◐ single admin; 2FA | ✅ multi-user/OIDC | ◐ admin/user; OAuth binding | ◐ single admin/OAuth/2FA (teams unconfirmed) |
| Web terminal / commands / tasks | — read-only boundary, by design | ✗ | ✗ | ✅ | ✅ |
| Default third-party runtime deps | **none** | yes | yes | yes | yes |

> Based on official READMEs/docs as of 2026-12-30; see the [comparison report](docs/comparison-2026-12-30.md) for the full 8-project matrix (also Gatus, Healthchecks, Netdata and ServerStatus) and sources. Gatus is the config-as-code specialist for HTTP conditions/suites; Healthchecks is the cron dead-man's-switch specialist. This table compares fit, not overall quality.

## Security & verification

**Verify the read-only boundary**:

```bash
go list -deps ./cmd/agent | grep -x 'os/exec'   # expected: no output
```

The agent does not listen; the server has no command channel to nodes; self-update is Linux-only and driven by a locally configured signed manifest. See [SECURITY.md](SECURITY.md) for reporting and all boundaries.

**Verify a release** (v1.80.0 amd64 shown):

```bash
BASE="https://github.com/motao123/rollcall/releases/download/v1.80.0"
curl -fsSLO "$BASE/SHA256SUMS" "$BASE/rollcall-server-linux-amd64" \
  "$BASE/rollcall-server-linux-amd64.sig" "$BASE/rollsign-linux-amd64" \
  "https://raw.githubusercontent.com/motao123/rollcall/main/release.pub"
chmod +x rollsign-linux-amd64
sha256sum -c --ignore-missing SHA256SUMS
./rollsign-linux-amd64 verify-release -pubkey release.pub \
  -signature rollcall-server-linux-amd64.sig -file rollcall-server-linux-amd64
# prints the signed version (v1.80.0); signatures bind version, SHA-256 and file size
```

A release contains **41 assets**: 32 binaries + `SHA256SUMS` + 8 server `.sig` files. Only the 8 server binaries (standard and SQLite, four architectures) carry Ed25519 release signatures; agents (including the Windows `.exe`) and tools are not release-signed. The public key is [`release.pub`](release.pub) (`Kio4NqDhZtaBmIeOsopAG1s7G315DVhR3AkGhXaZYmQ=`). The one-command installer enforces SHA-256/ELF/version but not Ed25519; `deploy/rollcall-server-upgrade.sh` enforces the signature once `/etc/rollcall/release.pub` is installed.

## Platforms & limitations

| Platform | Prebuilt Agent | Collected metrics | Self-update / one-line install |
|---|---|---|---|
| Linux amd64 / arm64 / arm / 386 | ✅ | full (PSI when kernel ≥4.20 and `CONFIG_PSI` is enabled) | ✅ (signed self-update; one-command install) |
| Windows amd64 | ✅ manual install | core set + SMART | ✗ |
| macOS amd64 / arm64 | ✅ | core host metrics | ✗ |
| FreeBSD amd64 | ✅ | core host metrics | ✗ |

The control plane is published as Linux binaries and container images (GHCR: amd64 / arm64 / armv7); Windows, macOS and FreeBSD get Agent releases only.

**Known limitations (summary)**:

- Single process, single instance; multi-tenant data planes are explicitly out of scope; baseline capacity is ~40 nodes at 1 vCPU / 1.5–2 GB, ~100 nodes around 1.25 GB RSS.
- Default storage is JSON snapshots plus sharded append logs; the optional SQLite backend is a `-tags sqlite` build and the default build contains no SQLite driver.
- Platform differences: Windows lacks CPU temperature, some disk I/O requires privileges; macOS/FreeBSD collect only core host metrics; PSI requires kernel ≥4.20 with `CONFIG_PSI`.
- Container metrics cover Docker on Linux cgroup v2 only, as the latest snapshot (up to 12 containers; no Podman/K8s, history or container alerts).
- The one-command installer is Linux + systemd only and does not migrate the legacy manual layout. Remote read-only MCP is off by default, supports stateless JSON only (no SSE/sessions/batching) and uses a per-instance in-memory rate limit. API/MCP tokens can optionally restrict source IPs with an IP/CIDR allowlist, but this depends on correctly configured reverse proxies and trusted forwarding headers (loopback proxies are trusted by default).
- No web terminal, remote commands, scheduled tasks or remote-triggered upgrades — a security boundary, not a gap. Full list: [manual §9](docs/manual.md#九已知限制) (Chinese).

## Architecture

`rollcall-agent` collects metrics read-only and sends one-way HTTPS reports (`POST /api/report`) with a node token and optional HMAC signature. `rollcall-server` stores state/history, runs probes and alerts, serves the embedded UI/API/status pages and handles backups. A separate `rollcall-vantage` worker pulls targets and reports results from another network; `rollsign` signs releases and agent update manifests.

| Binary | Role |
|---|---|
| `rollcall-server` | Receives reports, stores history, evaluates alerts, runs probes, serves UI/API/status pages, handles backups. The only process that listens or persists data. |
| `rollcall-agent` | Read-only metric collection and one-way reporting (Linux/Windows/macOS/FreeBSD). |
| `rollcall-vantage` | Optional multi-vantage probe worker with its own token. |
| `rollcall-mcp` | Read-only MCP stdio client for querying the API. |
| `rollsign` | Release and update-manifest signing tool (private key stays on the signing machine). |

Storage is an in-memory ring buffer plus JSON snapshots (`state.json`, `history.json`) and per-node `series/<id>.json.gz` base files with append-only `series/<id>.log`; writes are atomic and guarded by a single-instance lock. An optional SQLite backend (`-sqlite` / `ROLLCALL_SQLITE`) keeps state, history and series points in one database. Details: [`docs/architecture.md`](docs/architecture.md) (Chinese).

## Configuration

Long-lived server flags can be set through `ROLLCALL_*` environment variables or a TOML-subset file with `-config <path>` (or `ROLLCALL_CONFIG`). Templates: [`deploy/rollcall.env.example`](deploy/rollcall.env.example) and [`deploy/rollcall.toml.example`](deploy/rollcall.toml.example). Precedence: **explicit flag > environment variable > config file > default**.

```toml
# /etc/rollcall/rollcall.toml (chmod 0600)
addr = "127.0.0.1:19080"
data = "/var/lib/rollcall"
timezone = "Asia/Shanghai"
trusted-proxies = "127.0.0.1/32"
backup-dir = "/var/lib/rollcall/backups"
backup-interval = "24h"
backup-keep = 14
```

| Variable | Flag | Default | Notes |
|---|---|---|---|
| `ROLLCALL_ADDR` | `-addr` | `127.0.0.1:19080` | Non-loopback requires TLS or `ROLLCALL_ALLOW_INSECURE=1` |
| `ROLLCALL_DATA` | `-data` | `./data` | Data directory (`/var/lib/rollcall` in the one-command layout) |
| `ROLLCALL_TIMEZONE` | `-timezone` | system `TZ` | IANA name, e.g. `Asia/Shanghai` |
| `ROLLCALL_PANEL_LINK` | `-panel-link` | — | Public base URL used in alert links and install commands |
| `ROLLCALL_TRUSTED_PROXIES` | `-trusted-proxies` | loopback only | Comma-separated proxy CIDRs for client IPs and Secure cookies |
| `ROLLCALL_TLS_CERT` / `ROLLCALL_TLS_KEY` | `-tls-cert` / `-tls-key` | — | Enable built-in HTTPS when both are set |
| `ROLLCALL_ALLOW_PRIVATE_PROBES` / `_NOTIFY` / `_OFFSITE` | corresponding flags | `false` | Permit private-network targets for probes, notifications/webhooks, or offsite backups |
| `ROLLCALL_AGENT_DIR` | `-agent-dir` | — | Directory with agent binaries for the one-line install command |
| `ROLLCALL_MCP_HTTP` | `-mcp-http` | `false` | Enable optional read-only HTTP MCP at `POST /mcp` (read-scope `rct_` tokens without `admin`; optional IP/CIDR allowlist) |
| `ROLLCALL_SQLITE` | `-sqlite` | — | SQLite file path (only in `-tags sqlite` builds; use the prebuilt `rollcall-server-sqlite` variants) |
| `ROLLCALL_BACKUP_PASSWORD` | — | — | Passphrase for automatic encrypted backups |

Run `rollcall-server -h` for the full flag list (37 flags; see the Chinese manual for the complete environment table). The config file accepts flat `key = value` lines, quoted strings, booleans and numbers with `#` comments; sections, arrays and inline tables are rejected, as are one-shot flags (`-config`, `-demo`, `-version`, `-reset-admin-password`).

## Documentation

Detailed documentation is currently written in Chinese; this README covers quick start, security, configuration and limitations in English.

| Document | Contents |
|---|---|
| [`docs/manual.md`](docs/manual.md) | Complete manual: features, collection sources, UI, installation, upgrades, HTTP API and MCP, capacity baseline, known limitations |
| [`docs/architecture.md`](docs/architecture.md) | Process boundaries, data flow, storage layout, route auth levels, embedded frontend, test matrix |
| [`docs/operations.md`](docs/operations.md) | Deployment layouts, upgrades/rollback, backup/restore, tokens/accounts, online demo hosting |
| [`docs/themes.md`](docs/themes.md) | Status-page theme pack spec and `rollcall-theme` CLI (example theme + local registry) |
| [`SECURITY.md`](SECURITY.md) · [`CONTRIBUTING.md`](CONTRIBUTING.md) · [`CODE_OF_CONDUCT.md`](CODE_OF_CONDUCT.md) | Vulnerability reporting, contribution guide and community code |
| [`docs/comparison-2026-12-30.md`](docs/comparison-2026-12-30.md) | 2026-12-30 comparison against 8 high-star projects, gaps and prioritized roadmap ([previous](docs/comparison-2026-12-20.md)) |
| [`ROADMAP.md`](ROADMAP.md) · [`CHANGELOG.md`](CHANGELOG.md) | Public roadmap/decision gates and per-release changes plus validation records |

Docs site: <https://motao123.github.io/rollcall/en/> · API reference: <https://motao123.github.io/rollcall/api.html>

## FAQ

- **Where is the first-login password?** The one-command installer prints a random 48-character password once and writes it to `/etc/rollcall/rollcall.env` (mode 0600). For manual layouts set `ROLLCALL_ADMIN_PASSWORD`, or read `data/initial-admin-password.txt` / the startup log (removed after first login). Change it under Settings → Admin account.
- **How do I expose it over HTTPS?** It listens on loopback by default — terminate TLS in a reverse proxy (Caddy/nginx) or use built-in `ROLLCALL_TLS_CERT` / `ROLLCALL_TLS_KEY`. See [manual §8](docs/manual.md#八安全设计要点) (Chinese).
- **How much memory for ~40 nodes?** About 1 vCPU / 1.5–2 GB; under 10 nodes starts at 512 MB. See [capacity baseline](docs/manual.md#十容量基线).
- **Does the agent need root or open a port?** No root; read-only `/proc` and `/sys`, outbound HTTPS reporting only, no listening sockets and no `os/exec` import.
- **How do I upgrade?** Re-run `deploy/rollcall-install.sh` for the new layout (data/env preserved; failed upgrades roll back `.prev`); legacy layouts use `deploy/rollcall-server-upgrade.sh` or replace the binary. Linux agents can self-update with signature verification and rollback. See [manual §6](docs/manual.md#六更新与升级) (Chinese).
- **Can the Windows Agent use one-line install or self-update?** No. Download and verify `rollcall-agent-windows-amd64.exe` manually and configure `agent.json`; `/agent/install.sh` and self-update/rollback are Linux-only.
- **How do AI clients connect remotely?** Enable `-mcp-http` or `ROLLCALL_MCP_HTTP=true`, create a read-scope `rct_` token without admin scope (optionally limited by `paths` and `ipAllowlist`), and point the client at `POST /mcp`; `rollcall-mcp` remains the local stdio option. Both expose the same 11 read-only tools — see [manual §12](docs/manual.md#十二http-apiv1-分页约定) (Chinese).
- **Why is there no WebSSH or remote command execution?** It would turn a read-only monitoring console into an execution control plane and bring terminals, privilege escalation, auditing and misuse handling into scope. That is explicitly excluded; use SSH, Nezha or Komari when you need remote control.

## Development & verification

Requires **Go 1.27+** (`go.mod` pins `go 1.27.5`; older toolchains may try to download it and fail offline). The default build has no external dependencies; the SQLite variant needs `-tags sqlite`. Windows builds/tests work; a few tests that rely on POSIX permission bits are skipped there.

```bash
git clone https://github.com/motao123/rollcall.git && cd rollcall
go version   # confirm >= 1.27.5
go build -o rollcall-server ./cmd/server
go build -o rollcall-agent ./cmd/agent

make test       # go test ./...
make vet        # go vet ./...
make linux      # cross-build all 32 release binaries into dist/ (incl. Windows .exe + SHA256SUMS)
sh tools/install-test.sh   # offline installer tests (24 cases; stubbed root/systemd/network)
```

See [manual §13](docs/manual.md#十三开发与验证工具) for staticcheck, frontend checks, browser UI regression and capacity benchmarks.

## Contributing

Bug reports, documentation, translations and pull requests are welcome. Please read [`CONTRIBUTING.md`](CONTRIBUTING.md) and [`CODE_OF_CONDUCT.md`](CODE_OF_CONDUCT.md) first; for security issues do **not** open a public issue — follow [`SECURITY.md`](SECURITY.md).

- Usage questions, deployment notes and ideas: [GitHub Discussions](https://github.com/motao123/rollcall/discussions)
- Starter tasks: [good first issues](https://github.com/motao123/rollcall/issues?q=is%3Aissue+is%3Aopen+label%3A%22good+first+issue%22)
- Direction and decision gates: [ROADMAP.md](ROADMAP.md)

Hard constraints: **read-only agent, zero third-party dependencies in the default build, strict CSP**. PRs must pass `make test`, `go vet`, ESLint and the frontend unit checks in CI. If Rollcall helps you, a Star, a share with someone who needs it, or a note in Discussions is always appreciated.

## License

[MIT](LICENSE)
