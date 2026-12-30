<p align="center">
  <img src="docs/assets/rollcall-mark.svg" width="88" alt="Rollcall">
</p>

<h1 align="center">Rollcall</h1>

<p align="center"><strong>Self-hosted fleet monitoring with read-only agents — a monitoring console that cannot be used to run commands</strong><br>
Host metrics · Assertion v2 & multi-step probes · Container lifecycle alerts · SLA / GitOps · Public status pages · Read-only MCP — in one binary</p>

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

Current version **v1.81.0** (`./rollcall-server -version`) · [Release](https://github.com/motao123/rollcall/releases/latest) · [CHANGELOG](CHANGELOG.md)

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
2. Go to **Overview → ＋ Add node** and copy the one-line installer to a Linux or Windows node (a shell command on Linux; an Administrator PowerShell command on Windows).
3. Return to the panel — the node comes online and metrics start moving.

> Secure defaults: the container port is bound to host loopback only, and the image sets `ROLLCALL_ALLOW_INSECURE=1` because it listens on the container bridge. Put HTTPS in front (reverse proxy or built-in TLS) before exposing it publicly; see [manual §8](docs/manual.md#八安全设计要点). Pin a release with `ghcr.io/motao123/rollcall:1.81.0`.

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
# Pin a version (v1.81.0 shown)
curl -fsSL https://raw.githubusercontent.com/motao123/rollcall/main/deploy/rollcall-install.sh | sudo sh -s -- --version v1.81.0
```

The installer downloads the requested or latest release, verifies `SHA256SUMS`, the ELF header and `-version`, creates the `rollcall` system user, installs `/opt/rollcall/rollcall-server`, `/etc/rollcall/rollcall.env` and a systemd unit, stores data in `/var/lib/rollcall`, starts the service and waits for `/readyz`. A failed upgrade rolls back to `.prev` automatically. On first install it generates a 48-character admin password and **prints it once** — sign in and change it under Settings → Admin account.

> Boundaries: the installer enforces SHA-256/ELF/version checks but **not** the Ed25519 release signature. Verify `.sig` yourself as shown under [Security & verification](#security--verification), or use `deploy/rollcall-server-upgrade.sh` for signature-enforced upgrades once `/etc/rollcall/release.pub` exists. The installer is Linux + systemd only and **will not take over** the legacy manual layout (`/opt/rollcall/data` + `/etc/rollcall/server.env`); see [`docs/operations.md`](docs/operations.md) for migration.

<details>
<summary><b>More install options</b>: manual binaries, Windows Agent one-line/manual install, local demo (click to expand)</summary>

#### Manual binaries (custom or legacy systemd layout)

```bash
V=v1.81.0
BASE="https://github.com/motao123/rollcall/releases/download/$V"
curl -fsSLO "$BASE/rollcall-server-linux-amd64" "$BASE/SHA256SUMS"
sha256sum -c --ignore-missing SHA256SUMS
sudo install -m 0755 rollcall-server-linux-amd64 /opt/rollcall/rollcall-server
# legacy systemd layout: /opt/rollcall/data + /etc/rollcall/server.env + deploy/rollcall-server.service
```

See the [manual §5](docs/manual.md#五快速开始) (Chinese) for the 5-step walkthrough, legacy migration and agent setup.

#### Windows Agent (one-line install + signed self-update, v1.81.0+)

The release ships `rollcall-agent-windows-amd64.exe` (Windows core metrics + SMART). The panel's **Connect / bulk import** generates an Administrator PowerShell 5.1+ command that calls the server-provided `/agent/install.ps1`; the script is downloaded to a random filename (`rollcall-install-<32-hex>.ps1`) under the current administrator's per-user temp directory, executed there and removes itself on exit (`-SelfDelete`) — no fixed filename is written to the working directory:

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -Command "Invoke-WebRequest -UseBasicParsing -Uri 'https://panel.example.com/agent/install.ps1' -OutFile (Join-Path ([System.IO.Path]::GetTempPath()) 'rollcall-install-<32-hex>.ps1'); if (-not (Test-Path -LiteralPath (Join-Path ([System.IO.Path]::GetTempPath()) 'rollcall-install-<32-hex>.ps1'))) { exit 1 }; & (Join-Path ([System.IO.Path]::GetTempPath()) 'rollcall-install-<32-hex>.ps1') -BaseUrl 'https://panel.example.com' -NodeId '<node-id>' -Token '<token>' -SelfDelete"
```

The `<32-hex>` placeholder is a server-generated random value; use the actual command from the panel (values containing characters a host shell could expand switch the whole command to `-EncodedCommand`). The script enforces HTTPS and certificate validation by default: **default HTTPS always writes `tlsSkipVerify=false`**, and `serverCertPin` is written only when `/agent/tls-pin` returns a valid pin (built-in TLS); behind a TLS-terminating reverse proxy the normal system CA verification applies. **Before downloading or writing any secret or binary**, it handles the install directory fail-closed: a new directory is created safely and immediately hardened to owner=Administrators with a protected DACL granting only SYSTEM/Administrators; an existing directory is **never taken over or modified** and is accepted only if its owner/ACL are already trusted and protected, it contains only managed files and no subdirectories or reparse points; otherwise installation is refused with instructions to rename/remove it. Recursive `/T` ACL operations (which can follow junctions) are never used, and a fresh install does not keep a pre-existing `.prev`. It then downloads the exe from `/agent/download?os=windows&arch=amd64`, verifies its SHA-256 against `/agent/download.sha256`, checks the PE header and `-version`, writes `agent.json`, registers a SYSTEM startup scheduled task `RollcallAgent` and starts it; the token is never echoed. Plain HTTP to a non-loopback host requires an explicit `-AllowInsecure` (which also skips certificate verification — trusted links/self-signed certs only); `-NoStart` writes files/config only, registers no task, starts nothing, **does not validate or harden the ACL and warns explicitly (sandbox drills only, never production)**; `-Force` overwrites a mismatched config; `-UpdateManifestUrl` / `-UpdatePublicKey` enable signed self-update/rollback (`.prev`/`.new`, a helper waiting for the parent process to exit, automatic rollback after 3 failed startups and a 7-day block of that version). **There is still no Windows service installer (Task Scheduler, not a service), no arm64 build, and the exe carries no release signature**; real administrator scheduled-task registration has not been verified on a standalone Windows machine (only `-NoStart`/E2E, argument construction and script/helper unit tests), while the local self-update/rollback E2E passed.

Manual install still works: verify the exe against `SHA256SUMS`, run `-version`, put `server` / `nodeId` / `token` into `agent.json`, verify one report with `-config .\agent.json -once`, then run it from Task Scheduler or in the foreground. Full steps and limits: [manual §5](docs/manual.md#五快速开始) (Chinese); English: [docs/en/manual.md](docs/en/manual.md).

#### Local demo

```bash
go build -o rollcall-server ./cmd/server
ROLLCALL_ADMIN_PASSWORD='demo-password-1234' \
  ./rollcall-server -addr 127.0.0.1:9188 -demo
```

`-demo` uses a temporary data directory with 15 seeded nodes and removes it on exit; no real probes are sent. Demo mode also creates a fixed read-only viewer account `demo` / `rollcall-demo-viewer` (role=viewer; cannot change settings), while the admin password remains random and is only written to the startup log.

</details>

## Features

- **Host monitoring** — CPU, memory/swap, load, disk usage and inodes across mount points, network, temperature sensors. Linux also collects PSI pressure, disk busy/await, per-core peak CPU, SMART, mdadm RAID, top 5 processes, conntrack, a Docker container summary (with lifecycle fields), and hwmon **fan RPM (≤12)** plus **ZFS pool health/capacity (≤16 pools, read-only procfs/sysfs/statfs)**. Windows collects the core set plus SMART; macOS and FreeBSD report core host metrics.
- **Service probes and assertions** — 9 types: HTTP, HTTPS, TCP, DNS, ICMP (IPv4/IPv6), NTP, TLS, domain expiry and SNMP v2c. HTTP supports custom methods/headers/bodies, redirects and Host control; **assertion arrays v2** (`status`/`maxMs`/`keyword`/`json`/`header`, rich operators and `ignoreCase`, up to 20 entries; legacy fields remain active and are ANDed with the new array); **HTTP-only multi-step** (1–10 steps with per-step request/assertions/extracts/`alwaysRun`, `json:`/`header:`/`regex:`/`status`/`body` extraction, 30 s total / 10 s per step, later ordinary steps skipped on failure while `alwaysRun` continues, SSRF checks per step/redirect and after variable expansion). Also TCP banner checks, DNS record expectations, TLS STARTTLS and minimum versions, IP-family pinning and retries; a separate `rollcall-vantage` worker can probe from other networks. Boundaries: no JS/browser/loops or arbitrary scripting; response bodies are not stored.
- **Heartbeat task monitoring** — heartbeat items support fixed intervals or Cron schedules; the public URL accepts `/start`, `/fail` and `/<exit code>` (0 = success, non-zero = failure), records run duration, the latest 50 reports and optional success/failure keywords. Overdue runs trigger the Heartbeat overdue rule and failed runs trigger the Heartbeat task failed rule (with exit code, duration and reason). Reports are inbound-only; full request bodies are not stored.
- **Alerts and notifications** — **42 alert metrics** (host, service, certificate, domain, heartbeat, container lifecycle/host reboot, self-checks) and **20 default rules**, sustained-duration rules, silences/quiet hours, digests, ACKs, escalation, recurring maintenance windows; 21 built-in channels plus local plugins and event-subscription webhooks; persistent outbox with retries and scheduled reports. **Container lifecycle alerts** are diffed from Docker snapshots into container-missing/restart/OOM and host-reboot events (15-minute window, auto-recovery when events age out; top-12 truncation reports counts only, an empty list is a baseline reset, old Agents lack some capabilities).
- **SLA availability reports** — UTC month/quarter reports: nodes use the 365-day 1-hour history, services use persisted hourly samples since v1.81.0 (400 days); maintenance deducted by the second, coverage and outage estimation, weighted summary; `/api/sla` (JSON), `/api/sla.csv`, `/api/sla.html` (script-free, printable), `/api/v1/sla`; console **Availability report** page. Bounds: service history starts at v1.81.0, outages are estimates, no public page/auto-archival/native PDF.
- **Declarative configuration (GitOps)** — JSON (`apiVersion: rollcall/v1`, `kind: Config`): `export` / `plan` / `apply` (`?dryRun=1` equals plan) for node metadata (existing nodes only; no create/delete), complete services (including assertions/steps), complete rules and complete status pages (`main` + `extra`); secrets export as `${KEEP}` and apply accepts only `${KEEP}`/`env:VAR`/empty; `prune` is off by default and only touches explicitly listed services/rules/extra; nothing is written unless all validation passes, and snapshots/SSE fire only on real changes; `gitops.*` audit; admin console page. Bounds: not part of v1/OpenAPI, no YAML, no implicit deletion, no arbitrary scripts.
- **Assets and backups** — provider, region, price, currency, renewal date, traffic quota, monthly cost and remaining value. Encrypted v3 backups (config + aggregated monitoring history, AES-256-GCM) with scheduled local, WebDAV and S3-compatible offsite copies and in-panel restore.
- **Public status pages and theme gallery** — `/status` and `/monitor`; up to 10 extra pages, custom domains, theme packs, Atom feed, `badge.svg` / `badge.json`, announcements and manual incidents under a strict CSP. The **offline official gallery** ships 5 themes (`aurora-minimal`, `dracula`, `nord-frost`, `solarized-light`, `tokyo-night`) with CSS-only iframe previews (theme JS never runs during preview), one-click install/apply, digest verification and rollback on failure; theme scripts run same-origin and are admin-equivalent, so only install trusted themes; the gallery is a curated built-in set, not a marketplace.
- **Teams and security** — owner plus up to 50 members, built-in and custom roles, OIDC, SAML 2.0 SP, TOTP, Passkeys, audit log (90 days / 50,000 records; **CSV/JSONL export** with formula-injection protection and an `audit.export` record) and scoped API tokens (optional IP/CIDR source allowlist shared by REST and MCP). The agent is read-only with no command channel; the Windows one-liner registers a SYSTEM scheduled task and the exe has no release signature.
- **Automation and AI** — read-only `/api/v1` with OpenAPI 3.0.3 (**18 paths**, including `/api/v1/sla`), Prometheus `/metrics`, CSV exports, event webhooks and 11 read-only MCP tools: local stdio via `rollcall-mcp`, or an optional remote HTTP `POST /mcp` (disabled by default; accepts only `rct_` read tokens without the `admin` scope, plus optional `paths` and IP/CIDR source allowlist); **configurable per-token rate limit** (default 120/min, 0 disables), **exact-origin CORS allowlist** (off by default), an optional **SSE/session compatibility subset** (off by default; no server-initiated requests, replay, batching or resumable streams) and audit export.
- **Distribution and delivery** — single binary with embedded frontend; 32 release binaries (including Windows/macOS/FreeBSD agents), 41 Release assets (32 binaries + `SHA256SUMS` + 8 server `.sig` files; SBOM is a CI artifact), multi-arch GHCR images, a Linux one-command installer and a Windows amd64 one-liner plus signed self-update/rollback (macOS/FreeBSD remain manual); Chinese/English admin and public pages; CI runs race, SQLite, real-browser and real macOS/FreeBSD/Windows jobs, plus CodeQL, OpenSSF Scorecard and CycloneDX SBOM workflows.

Full field lists, assertion options, API semantics and capacity numbers are in the [manual](docs/manual.md) (Chinese) and the [English manual](docs/en/manual.md).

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

- **A read-only agent by construction.** `cmd/agent` does not import `os/exec` and never listens on a port; the server never pushes commands. Agent self-update is available on Linux and Windows only, triggered only by a local signed manifest configured on the node (the Windows helper only swaps files locally); the panel cannot trigger it. macOS/FreeBSD are replaced manually. The Windows one-liner installs a SYSTEM scheduled task, so write access to its install directory is admin-equivalent.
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
| Probe assertions / multi-step | ✅ assertion arrays v2 + HTTP-only multi-step (1–10 steps) | ◐ keyword/JSON | ◐ thresholds/loss | ◐ alert rules, not probe assertions | ✗ |
| Asset / renewal / cost ledger | ✅ | ✗ | ✗ | ✗ | ✗ |
| Public status pages / themes | ✅ multi-page/domains/5-theme official gallery/Atom/badges | ✅ multi-page/domains/RSS | ✗ | ◐ user frontend/themes | ◐ public board/themes |
| Multi-user / SSO / 2FA | ✅ roles + custom roles, OIDC/SAML, TOTP/Passkey | ◐ single admin; 2FA | ✅ multi-user/OIDC | ◐ admin/user; OAuth binding | ◐ single admin/OAuth/2FA (teams unconfirmed) |
| Web terminal / commands / tasks | — read-only boundary, by design | ✗ | ✗ | ✅ | ✅ |
| Default third-party runtime deps | **none** | yes | yes | yes | yes |

> Based on official READMEs/docs as of 2026-12-30; see the [comparison report](docs/comparison-2026-12-30.md) for the full 8-project matrix (also Gatus, Healthchecks, Netdata and ServerStatus) and sources. Gatus is the config-as-code specialist for HTTP conditions/suites; Healthchecks is the cron dead-man's-switch specialist. This table compares fit, not overall quality.

## Security & verification

**Verify the read-only boundary**:

```bash
go list -deps ./cmd/agent | grep -x 'os/exec'   # expected: no output
```

The agent does not listen; the server has no command channel to nodes; self-update is Linux/Windows only and driven by a locally configured signed manifest (the Windows helper only swaps files locally). The Windows one-liner installs a SYSTEM scheduled task, so write access to the install directory is admin-equivalent; before downloading/writing any secret or binary the script safely creates and hardens a new directory or performs a fail-closed trust check on an existing one (untrusted pre-created directories are refused, never taken over), default HTTPS always verifies certificates, and `-NoStart` neither validates nor hardens the ACL and warns explicitly. See [SECURITY.md](SECURITY.md) and the [English security guide](docs/en/security.md) for reporting and all boundaries.

**Verify a release** (v1.81.0 amd64 shown):

```bash
BASE="https://github.com/motao123/rollcall/releases/download/v1.81.0"
curl -fsSLO "$BASE/SHA256SUMS" "$BASE/rollcall-server-linux-amd64" \
  "$BASE/rollcall-server-linux-amd64.sig" "$BASE/rollsign-linux-amd64" \
  "https://raw.githubusercontent.com/motao123/rollcall/main/release.pub"
chmod +x rollsign-linux-amd64
sha256sum -c --ignore-missing SHA256SUMS
./rollsign-linux-amd64 verify-release -pubkey release.pub \
  -signature rollcall-server-linux-amd64.sig -file rollcall-server-linux-amd64
# prints the signed version (v1.81.0); signatures bind version, SHA-256 and file size
```

A release contains **41 assets**: 32 binaries + `SHA256SUMS` + 8 server `.sig` files. Only the 8 server binaries (standard and SQLite, four architectures) carry Ed25519 release signatures; agents (including the Windows `.exe`) and tools are not release-signed. The public key is [`release.pub`](release.pub) (`Kio4NqDhZtaBmIeOsopAG1s7G315DVhR3AkGhXaZYmQ=`). The one-command installer enforces SHA-256/ELF/version but not Ed25519; `deploy/rollcall-server-upgrade.sh` enforces the signature once `/etc/rollcall/release.pub` is installed. The Windows `/agent/install.ps1` similarly verifies the download checksum, PE header and `-version` but not the release `.sig`; its self-update trusts the update public key configured locally. **The CycloneDX SBOM is a CI workflow artifact and is not added to Release assets**; CodeQL and OpenSSF Scorecard results live in GitHub Security/Scorecard. **Third-party security audit, external co-maintainers and real external deployment cases are still outstanding** — these workflows are provenance/supply-chain hygiene, not a substitute for independent audit.

## Platforms & limitations

| Platform | Prebuilt Agent | Collected metrics | Self-update / one-line install |
|---|---|---|---|
| Linux amd64 / arm64 / arm / 386 | ✅ | full (PSI when kernel ≥4.20 and `CONFIG_PSI` is enabled; Docker, fans and ZFS when readable) | ✅ (signed self-update; `/agent/install.sh` one-liner) |
| Windows amd64 | ✅ | core set + SMART (no CPU temperature, fans, ZFS or PSI; some disk I/O and ATA SMART require elevation) | ✅ (signed self-update/rollback; `/agent/install.ps1` one-liner; SYSTEM scheduled task, not a service) |
| macOS amd64 / arm64 | ✅ | core host metrics | ✗ (manual replace) |
| FreeBSD amd64 | ✅ | core host metrics | ✗ (manual replace) |

The control plane is published as Linux binaries and container images (GHCR: amd64 / arm64 / armv7); Windows, macOS and FreeBSD get Agent releases only. Windows is amd64-only; there is no Windows arm64, no Windows service installer (Task Scheduler only), and no macOS/FreeBSD self-update. Real administrator scheduled-task registration has not been verified on a standalone Windows machine (only `-NoStart`/E2E and argument-construction tests); the local Windows self-update/rollback E2E passed.

**Known limitations (summary)**:

- Single process, single instance; multi-tenant data planes are explicitly out of scope; baseline capacity is ~40 nodes at 1 vCPU / 1.5–2 GB, ~100 nodes around 1.25 GB RSS.
- Default storage is JSON snapshots plus sharded append logs; the optional SQLite backend is a `-tags sqlite` build and the default build contains no SQLite driver.
- Platform differences: Windows lacks CPU temperature, fans, ZFS and PSI; some disk I/O and ATA SMART require elevation; macOS/FreeBSD collect only core host metrics; PSI requires kernel ≥4.20 with `CONFIG_PSI`.
- Containers: Docker on Linux cgroup v2 only, latest snapshot (up to 12 containers by memory; no Podman/K8s or history curves). Lifecycle events (`container_missing`/`container_restart`/`container_oom`/`host_reboot`) cover a 15-minute window, retain at most 50 events per node / 2,000 globally, report counts only when more than 12 containers run, treat an empty list as a baseline reset, cannot trigger rules with `Duration ≥ 900`, and are partly unavailable with old Agents (OOM and host reboot still work).
- Sensors: fan RPM (≤12) and ZFS pool health/capacity (≤16 pools) are Linux-only read-only collection with **no alert metrics**, no history and no public-page exposure; ZFS capacity is one representative mounted dataset's `statfs` total (not a sum), showing `—` when unmounted or unreadable; no external commands (`zpool`/`nvidia-smi`); upgrade the server before Agents.
- The one-command installer is Linux + systemd only and does not migrate the legacy manual layout. The Windows one-liner is amd64-only, uses a SYSTEM scheduled task (not a service), ships an unsigned-for-release exe and has not had real administrator task registration verified on standalone Windows hardware; macOS/FreeBSD have no self-update/`-rollback`.
- Remote read-only MCP is off by default and stateless JSON by default (batching is rejected). The optional SSE/session support is a **compatibility subset** (off by default; no server-initiated requests, `Last-Event-ID` replay, batching or resumable streams). Rate limiting is per token (default 120/min, 0 disables), in-memory and per-instance (cleared on restart); CORS is an exact-origin allowlist (off by default, ≤20, no wildcards/credentials). API/MCP tokens can optionally restrict source IPs with an IP/CIDR allowlist, but this depends on correctly configured reverse proxies and trusted forwarding headers (loopback proxies are trusted by default). Audit export is CSV/JSONL (≤50,000 rows) and is neither a consistent snapshot nor a SIEM.
- SLA: UTC months/quarters only; nodes at 1-hour granularity; service hourly samples start at v1.81.0 (400-day retention, pre-upgrade service history is unavailable); outages and coverage are estimates; no public SLA page, automatic archival or native PDF (the HTML report is printable); CSV/HTML are legacy routes not in OpenAPI.
- GitOps: JSON only and full-document (not a merge); nodes are updated but never created/deleted; `prune` is off by default and only applies to explicitly listed services/rules/extra status pages; secrets only accept `${KEEP}`/`env:VAR`/empty; IDs are `[A-Za-z0-9_-]{1,64}`; historical dangling references fail; a service `nodeId` is not checked for existence; not part of v1/OpenAPI.
- Theme scripts and notify plugins are admin-level trust: theme JS runs same-origin with the public page, so installing a theme equals admin access; previews show CSS only and never execute theme JS; the gallery is 5 curated built-in themes, not a submission/review marketplace; theme files are excluded from encrypted backups.
- No web terminal, remote commands, scheduled tasks or remote-triggered upgrades — a security boundary, not a gap. Full list: [manual §9](docs/manual.md#九已知限制) (Chinese) and [English manual §18](docs/en/manual.md#18-known-limitations-and-explicit-non-goals).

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

# Optional read-only HTTP MCP (off by default)
mcp-http = true
mcp-rate-limit = 120          # calls per token per minute; 0 disables (with a startup warning)
mcp-cors-origins = "https://assistant.example.com"  # exact origins, comma-separated, max 20
mcp-sse = false               # optional SSE/session compatibility subset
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
| `ROLLCALL_MCP_RATE_LIMIT` | `-mcp-rate-limit` | `120` | Per-token MCP calls/minute, 0–10000; `0` disables with a startup warning; invalid values fail startup; in-memory per instance |
| `ROLLCALL_MCP_CORS_ORIGINS` | `-mcp-cors-origins` | empty | Comma-separated exact origins (max 20, no wildcards/paths/credentials); off by default; invalid values fail startup |
| `ROLLCALL_MCP_SSE` | `-mcp-sse` | `false` | Optional SSE/session compatibility subset (no server-initiated requests, replay, batching or resumable streams); requires `-mcp-http` |
| `ROLLCALL_SQLITE` | `-sqlite` | — | SQLite file path (only in `-tags sqlite` builds; use the prebuilt `rollcall-server-sqlite` variants) |
| `ROLLCALL_BACKUP_PASSWORD` | — | — | Passphrase for automatic encrypted backups |

Run `rollcall-server -h` for the full flag list (**40 flags**, **27 environment variables**; the [English manual §16.3](docs/en/manual.md#163-server-flags-40-and-environment-variables-27) has the complete table). The config file accepts flat `key = value` lines, quoted strings, booleans and numbers with `#` comments; sections, arrays and inline tables are rejected, as are one-shot flags (`-config`, `-demo`, `-version`, `-reset-admin-password`). All three MCP switches above are also config-file keys.

## Documentation

Full English documentation is available under [`docs/en/`](docs/en/README.md) (v1.81.0); the Chinese documents remain the most exhaustive reference for UI fields and version history.

| Document | Contents |
|---|---|
| [English docs index](docs/en/README.md) | Index of the English set: [manual](docs/en/manual.md), [operations](docs/en/operations.md), [security](docs/en/security.md), [architecture](docs/en/architecture.md), [release checklist](docs/en/release-checklist.md) |
| [`docs/manual.md`](docs/manual.md) | Complete manual: features, collection sources, UI, installation, upgrades, HTTP API and MCP, capacity baseline, known limitations |
| [`docs/architecture.md`](docs/architecture.md) | Process boundaries, data flow, storage layout, route auth levels, embedded frontend, test matrix |
| [`docs/operations.md`](docs/operations.md) | Deployment layouts, upgrades/rollback, backup/restore, tokens/accounts, online demo hosting |
| [`docs/themes.md`](docs/themes.md) | Status-page theme pack spec and `rollcall-theme` CLI (5 official themes + local registry/gallery) |
| [`SECURITY.md`](SECURITY.md) · [`CONTRIBUTING.md`](CONTRIBUTING.md) · [`CODE_OF_CONDUCT.md`](CODE_OF_CONDUCT.md) | Vulnerability reporting, contribution guide and community code |
| [`docs/comparison-2026-12-30.md`](docs/comparison-2026-12-30.md) | 2026-12-30 comparison against 8 high-star projects, gaps and prioritized roadmap ([previous](docs/comparison-2026-12-20.md)) |
| [`ROADMAP.md`](ROADMAP.md) · [`CHANGELOG.md`](CHANGELOG.md) | Public roadmap/decision gates and per-release changes plus validation records |

Docs site: <https://motao123.github.io/rollcall/en/> · API reference: <https://motao123.github.io/rollcall/api.html>

## FAQ

- **Where is the first-login password?** The one-command installer prints a random 48-character password once and writes it to `/etc/rollcall/rollcall.env` (mode 0600). For manual layouts set `ROLLCALL_ADMIN_PASSWORD`, or read `data/initial-admin-password.txt` / the startup log (removed after first login). Change it under Settings → Admin account.
- **How do I expose it over HTTPS?** It listens on loopback by default — terminate TLS in a reverse proxy (Caddy/nginx) or use built-in `ROLLCALL_TLS_CERT` / `ROLLCALL_TLS_KEY`. See [manual §8](docs/manual.md#八安全设计要点) (Chinese).
- **How much memory for ~40 nodes?** About 1 vCPU / 1.5–2 GB; under 10 nodes starts at 512 MB. See [capacity baseline](docs/manual.md#十容量基线).
- **Does the agent need root or open a port?** The Linux agent needs no root (the Windows one-liner runs as a SYSTEM scheduled task); read-only collection and outbound HTTPS reports only, no listening sockets and no `os/exec` import.
- **How do I upgrade?** Re-run `deploy/rollcall-install.sh` for the new layout (data/env preserved; failed upgrades roll back `.prev`); legacy layouts use `deploy/rollcall-server-upgrade.sh` or replace the binary. Linux and Windows agents self-update with signature verification and rollback (on Windows, stop the `RollcallAgent` scheduled task before `-rollback`); macOS/FreeBSD still require manual replacement. See [manual §6](docs/manual.md#六更新与升级) (Chinese) and [English manual §4](docs/en/manual.md#4-upgrades-rollback-and-uninstall).
- **Can the Windows Agent use one-line install or self-update?** Yes (v1.81.0+, amd64 only). The panel generates an Administrator PowerShell command: the script downloads to a random filename in the administrator's temp directory and self-deletes (`-SelfDelete`); default HTTPS always verifies certificates and adds a pin only when `/agent/tls-pin` returns one; before downloading/writing any secret or binary it handles the install directory safely: a new directory is created and hardened (owner=Administrators, protected DACL with only SYSTEM/Administrators), while an existing directory is accepted only if already trusted and protected, with only managed files and no subdirectories/reparse points — untrusted pre-created directories are refused, never taken over; it then downloads and verifies the exe, writes `agent.json`, registers the SYSTEM startup scheduled task `RollcallAgent` and starts it. Plain HTTP to non-loopback hosts needs `-AllowInsecure` (which skips certificate verification); `-NoStart` is a drill only — it registers no task, neither validates nor hardens the ACL and warns explicitly. Windows agents support signed self-update/rollback (`.prev`/`.new`, a local helper, automatic rollback after 3 failed startups and a 7-day block of that version). There is still **no** Windows service installer (Task Scheduler only), no Windows arm64 and no macOS/FreeBSD self-update; the exe carries no release signature; real administrator task registration has not been verified on standalone Windows hardware (only `-NoStart`/E2E, argument construction and script/helper unit tests), while the local self-update/rollback E2E passed.
- **How do AI clients connect remotely?** Enable `-mcp-http` or `ROLLCALL_MCP_HTTP=true`, create a read-scope `rct_` token without admin scope (optionally limited by `paths` and `ipAllowlist`), and point the client at `POST /mcp`; `rollcall-mcp` remains the local stdio option. Both expose the same 11 read-only tools. v1.81.0 adds `-mcp-rate-limit` (default 120/min per token, 0 disables), `-mcp-cors-origins` (exact-origin allowlist, off by default), `-mcp-sse` (optional SSE/session compatibility subset, off by default; no server-initiated requests/replay/batching) and `GET /api/admin/audit/export` (admin CSV/JSONL audit export). See [manual §12](docs/manual.md#十二http-apiv1-分页约定) (Chinese) and [English manual §15](docs/en/manual.md#15-read-only-mcp).
- **How far back do SLA reports go?** Nodes use the default 365-day 1-hour history starting at the first data point; services use persisted hourly samples introduced in v1.81.0 (up to 400 days), so pre-upgrade service history is unavailable. Maintenance is deducted by the second and outages are estimates at probe-interval/hour granularity; reports are not archived automatically and there is no public SLA page or native PDF (the HTML report is printable). See [English manual §11](docs/en/manual.md#11-sla-and-availability-reports-v1810).
- **Does GitOps delete undeclared resources?** Not by default. Only when the document sets `prune: true` **and** explicitly lists `services`, `rules` or `statusPages.extra` (even as an empty array) are unlisted items of that category removed; nodes and the main status page are never deleted, and rules referencing a service block its deletion. Secrets export as `${KEEP}` and apply accepts only `${KEEP}`/`env:VAR`/empty; writes are not in v1/OpenAPI. See [English manual §12](docs/en/manual.md#12-declarative-configuration-gitops-v1810).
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

v1.81.0 adds test suites for assertions v2/multi-step, container lifecycle, sensors, SLA, GitOps, theme gallery, MCP security/audit export and Windows install/self-update. CI adds CodeQL (Go + JS/TS), OpenSSF Scorecard and CycloneDX SBOM (artifact; not a Release asset) workflows; the Windows local self-update/rollback E2E runs explicitly with `ROLLCALL_UPDATE_E2E=1 go test ./cmd/agent -run TestWindows -v` (update, manual rollback and startup-failure crash-loop rollback). See [manual §13](docs/manual.md#十三开发与验证工具) and [English manual §19](docs/en/manual.md#19-development-and-verification) for staticcheck, frontend checks, browser UI regression and capacity benchmarks.

## Contributing

Bug reports, documentation, translations and pull requests are welcome. Please read [`CONTRIBUTING.md`](CONTRIBUTING.md) and [`CODE_OF_CONDUCT.md`](CODE_OF_CONDUCT.md) first; for security issues do **not** open a public issue — follow [`SECURITY.md`](SECURITY.md).

- Usage questions, deployment notes and ideas: [GitHub Discussions](https://github.com/motao123/rollcall/discussions)
- Starter tasks: [good first issues](https://github.com/motao123/rollcall/issues?q=is%3Aissue+is%3Aopen+label%3A%22good+first+issue%22)
- Direction and decision gates: [ROADMAP.md](ROADMAP.md)

Hard constraints: **read-only agent, zero third-party dependencies in the default build, strict CSP**. PRs must pass `make test`, `go vet`, ESLint and the frontend unit checks in CI. If Rollcall helps you, a Star, a share with someone who needs it, or a note in Discussions is always appreciated.

## License

[MIT](LICENSE)
