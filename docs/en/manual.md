# Rollcall v1.81.0 — English Feature Manual

Rollcall is a self-hosted fleet monitoring and operations console for **5–100 VPS instances or small fleets**: host metrics, 9 probe types, alert orchestration, heartbeat task monitoring, asset and renewal tracking, public status pages, availability/SLA reports, declarative configuration, encrypted backups and a read-only AI interface (MCP) — shipped as a **single binary with zero third-party runtime dependencies in the default build**.

This manual is the English counterpart of the Chinese [功能手册](../manual.md). It is organised for compact reading rather than sentence-by-sentence translation: every capability, default, limit and operator action is covered, but the Chinese manual remains the most exhaustive reference for UI layout notes and version history. Where this manual states a number (flags, environment variables, route count, alert metrics, default rules), it was verified against the **v1.81.0 code** and its tests. [`README_EN.md`](../../README_EN.md) is the short English quick-start summary and this manual is the fuller English reference; where they differ, this manual and the v1.81.0 code are authoritative.

- **Version:** v1.81.0 (`rollcall-server -version`, `/readyz`)
- **Server surface:** 40 flags, 27 `ROLLCALL_*` environment variables, 162 registered routes (including `/metrics` and the static `/` fallback)
- **Chinese manual:** [docs/manual.md](../manual.md) · **English quick start:** [README_EN.md](../../README_EN.md) · **English docs index:** [README.md](README.md)

**Contents:** [1. Why Rollcall](#1-why-rollcall) · [2. Capabilities](#2-capabilities-at-a-glance) · [3. Quick start](#3-quick-start) ·
[4. Upgrade and rollback](#4-upgrades-rollback-and-uninstall) · [5. Agents and platforms](#5-agents-platforms-and-reporting) ·
[6. Collection and storage](#6-monitoring-data-collection-storage-and-ui) · [7. Service probes](#7-service-probes) ·
[8. Heartbeats](#8-heartbeats-and-task-monitoring) · [9. Alerts and notifications](#9-alerts-and-notifications) ·
[10. Status pages and themes](#10-public-status-pages-themes-and-gallery) · [11. SLA reports](#11-sla-and-availability-reports-v1810) ·
[12. GitOps](#12-declarative-configuration-gitops-v1810) · [13. Assets and backups](#13-assets-renewals-traffic-and-backups) ·
[14. Teams and security](#14-teams-sso-tokens-and-security) · [15. MCP](#15-read-only-mcp) ·
[16. API, CLI and configuration](#16-http-api-cli-and-configuration-reference) · [17. Capacity](#17-capacity-and-performance) ·
[18. Limitations](#18-known-limitations-and-explicit-non-goals) · [19. Development](#19-development-and-verification) · [20. Docs and community](#20-documentation-changelog-and-community)

---

## 1. Why Rollcall

Rollcall keeps the "see everything" depth of a full probe suite and the "install it in minutes" feel of a lightweight monitor, while removing the "can be made to execute code" attack surface and adding an asset ledger that most probes lack.

> **A capability you do not have is safer than code you trust.** The Agent does not import `os/exec` and never calls `net.Listen`; the server has no command channel to nodes. Even a compromised panel can at most forge metrics — it cannot run code on your fleet. The only code-replacement path is an optional, locally configured, signature-verified Agent self-update that the panel cannot trigger.

Verify the read-only boundary yourself:

```bash
# 1) Dependency check: expected no output
go list -deps ./cmd/agent | grep -x 'os/exec'

# 2) Symbol check (build an UNSTRIPPED binary; make linux strips symbols)
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o /tmp/agent-full ./cmd/agent
go tool nm /tmp/agent-full | grep -cE 'os\.exec\.|exec\.Cmd'      # expected 0
go tool nm /tmp/agent-full | grep -cE 'net\.Listen|TCPListener'   # expected 0

# 3) Control: the server must contain Listen, otherwise the grep pattern is wrong
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o /tmp/server-full ./cmd/server
go tool nm /tmp/server-full | grep -cE 'net\.Listen|TCPListener'  # expected > 0
```

A good fit: teams running 5–100 VPS instances or a small fleet that want minimum privileges on monitored nodes, public status pages, renewals/cost tracking, team SSO, auditability and read-only AI access with low operational overhead. Not a good fit: teams needing WebSSH, batch commands, a file manager or scheduled tasks on nodes; Kubernetes-native observability, logs/traces/APM; or a large notification-channel catalogue. Those are out of scope by design (see §18).

---

## 2. Capabilities at a glance

| Area | What v1.81.0 provides |
|---|---|
| Host monitoring | CPU, memory/swap, load, disks and inodes, network, TCP connections, processes, uptime, temperatures; Linux adds PSI pressure, disk busy/await, per-core peak, SMART, mdadm RAID, top 5 processes, conntrack, Docker containers with lifecycle fields, **fan RPM and ZFS pool health/capacity (v1.81.0)** |
| Service probes | 9 types — HTTP, HTTPS, TCP, DNS, ICMP, NTP, TLS, domain expiry (RDAP), SNMP v2c. HTTP-only **assertion arrays v2 and multi-step flows (v1.81.0)**; retries, IP-family pinning, STARTTLS, TLS minimum version, DNS record expectations, TCP banner send/expect, NTP offset, SNMP Get |
| Heartbeat tasks | Fixed interval or 5-field Cron schedules; `/start`, `/fail`, `/<exitcode>`; duration, exit code, last 50 reports, optional success/failure keywords; overdue and failed-task rules |
| Alerts | 42 metrics, 20 default rules, sustained-duration logic, node/group/service targeting, silences, quiet hours, digests, ACK, unacknowledged escalation, maintenance windows, recurring maintenance, incidents, **container lifecycle/host-reboot events with a 15-minute alert window (v1.81.0)** |
| Notifications | 21 built-in channels, local notify plugins, persistent outbox with retries, per-channel tests, custom templates, scheduled reports, event-subscription webhooks |
| Status pages | `/status` and `/monitor`, up to 10 extra pages, per-page tokens and custom domains, Atom feed, SVG/JSON badges, announcements, manual incidents, theme packs |
| Themes | Fixed appearance fields plus **an offline official theme gallery with 5 themes, preview, atomic install and update (v1.81.0)** |
| SLA | **Monthly/quarterly UTC availability reports from node history and persisted service samples; JSON, CSV and standalone HTML (v1.81.0)** |
| GitOps | **Declarative JSON export/plan/apply for nodes metadata, services, rules and status pages, with redaction, secret references, prune and dry-run (v1.81.0)** |
| Assets and backups | Provider/region/price/currency/renewal/traffic quota/monthly cost; renewals; encrypted v3 backups including aggregated history; scheduled local backups; WebDAV and S3-compatible offsite copies |
| Teams and security | Owner + up to 50 members; built-in and up to 20 custom roles; OIDC (up to 8 extra providers), SAML 2.0 SP, TOTP, Passkeys; audit log with CSV/JSONL export; scoped `rct_` API tokens with optional IP/CIDR allowlists |
| Automation and AI | Read-only `/api/v1` with OpenAPI 3.0.3 (18 paths), Prometheus `/metrics`, CSV exports, event webhooks, 11 read-only MCP tools (stdio + optional HTTP) with **configurable rate limit, CORS allowlist, optional SSE/session compatibility subset and audit export (v1.81.0)** |
| Distribution | Single binary with embedded UI; 32 release binaries (including Windows/macOS/FreeBSD Agents); multi-arch GHCR images; Linux one-command installer; **Windows Agent one-command PowerShell installer and signed self-update/rollback (v1.81.0)**; Chinese/English admin and public UI |

---

## 3. Quick start

The control plane runs on Linux (Docker or systemd). Agents are available for Linux, Windows, macOS and FreeBSD. Panel **sub-path deployment is not supported** (the frontend uses absolute paths); mount it at a domain root.

### 3.1 Docker

```bash
docker run -d --name rollcall -p 127.0.0.1:19080:19080 -v rollcall-data:/data \
  -e ROLLCALL_ADMIN_PASSWORD='change-me-to-12+chars' \
  ghcr.io/motao123/rollcall:latest
```

1. Open <http://127.0.0.1:19080> and sign in as `admin` with the password above.
2. Go to **Overview → ＋ Add node**, copy the one-line installer (or the Windows PowerShell command) and run it on the target.
3. Return to the panel — the node comes online and metrics start moving.

The container port is bound to host loopback only. The image sets `ROLLCALL_ALLOW_INSECURE=1` because it listens on the container bridge; put HTTPS in front before exposing it publicly. Pin a release with `ghcr.io/motao123/rollcall:1.81.0`. Images are published for `linux/amd64`, `linux/arm64` and `linux/arm/v7`.

For persistent Compose, download [`deploy/docker-compose.yml`](../../deploy/docker-compose.yml) (named volume, timezone, trusted-proxy and TLS notes), set `ROLLCALL_ADMIN_PASSWORD`, then run `docker compose up -d`; `docker compose logs rollcall` prints a random initial password once if none was set.

### 3.2 Linux one-command install (systemd)

```bash
curl -fsSL https://raw.githubusercontent.com/motao123/rollcall/main/deploy/rollcall-install.sh | sudo sh
# Pin a version (v1.81.0 shown)
curl -fsSL https://raw.githubusercontent.com/motao123/rollcall/main/deploy/rollcall-install.sh | sudo sh -s -- --version v1.81.0
# All options and install-time environment variables
sh deploy/rollcall-install.sh --help
```

The installer downloads the requested or latest release, verifies `SHA256SUMS`, the ELF header and `-version`, creates the `rollcall` system user, and installs:

- `/opt/rollcall/rollcall-server`
- `/etc/rollcall/rollcall.env` (0600; existing file is not overwritten)
- `/var/lib/rollcall` (0700, owned by `rollcall`)
- `/etc/systemd/system/rollcall-server.service` (hardened unit, `EnvironmentFile=/etc/rollcall/rollcall.env`)

It starts the service and waits for `/readyz`. On first install it generates a random 48-character admin password and **prints it once** (it is also written to `ROLLCALL_ADMIN_PASSWORD` in the 0600 env file). Upgrades keep data and the existing env file; a failed upgrade rolls back to `rollcall-server.prev` automatically.

Install-time variables include `ROLLCALL_VERSION`, `ROLLCALL_RELEASE_BASE_URL`, `ROLLCALL_ADMIN_USER` / `_EMAIL` / `_PASSWORD`, `ROLLCALL_ADDR`, `ROLLCALL_ALLOW_INSECURE`, `ROLLCALL_TRUSTED_PROXIES`, `ROLLCALL_PANEL_LINK`, `ROLLCALL_TIMEZONE`, `ROLLCALL_TLS_CERT` / `_KEY`, `ROLLCALL_AGENT_DIR`, the three `ROLLCALL_ALLOW_PRIVATE_*` switches, `ROLLCALL_INSECURE_PROBE_TLS`, `ROLLCALL_UPDATE_CHECK`, `ROLLCALL_HEALTH_TIMEOUT` (default 30s) and `ROLLCALL_DOWNLOAD_TIMEOUT` (default 600s).

> **Boundaries:** the installer enforces SHA-256, ELF and `-version`, but **not** the Ed25519 release signature. Verify `.sig` yourself or use [`deploy/rollcall-server-upgrade.sh`](../../deploy/rollcall-server-upgrade.sh) once `/etc/rollcall/release.pub` exists. It is Linux + systemd only and **will not take over** a legacy manual layout (`/opt/rollcall/data` + `/etc/rollcall/server.env`); detect-and-refuse happens before any file is changed. See [operations.md](operations.md) for migration and legacy handling.

### 3.3 Manual binaries and source builds

```bash
V=v1.81.0
BASE="https://github.com/motao123/rollcall/releases/download/$V"
curl -fsSLO "$BASE/rollcall-server-linux-amd64" "$BASE/rollcall-agent-linux-amd64" "$BASE/SHA256SUMS"
sha256sum -c --ignore-missing SHA256SUMS
chmod +x rollcall-server-linux-* rollcall-agent-linux-*
sudo install -d -m 0755 /opt/rollcall
sudo install -m 0755 rollcall-server-linux-amd64 /opt/rollcall/rollcall-server
/opt/rollcall/rollcall-server -version
```

The legacy/manual layout keeps data in `/opt/rollcall/data` and uses [`deploy/rollcall-server.service`](../../deploy/rollcall-server.service) plus `/etc/rollcall/server.env`; the full five-step walkthrough is in the [Chinese manual §5](../manual.md#五快速开始). From source (Go 1.27+, `go.mod` pins 1.27.5):

```bash
git clone https://github.com/motao123/rollcall.git && cd rollcall
go build -o rollcall-server ./cmd/server
go build -o rollcall-agent ./cmd/agent
make linux VERSION=v1.81.0        # cross-build all 32 release binaries + dist/SHA256SUMS
```

`make linux` builds with `-trimpath -buildvcs=false`; `-ldflags` injects the version. A plain `go build` reports `dev`. The default build has no external dependencies; the SQLite variant needs `-tags sqlite` (pure-Go `modernc.org/sqlite`, 19 indirect modules used only by that build) and is published as `rollcall-server-sqlite-linux-<arch>`.

Release integrity: each release has **41 assets** — 32 binaries + `SHA256SUMS` + 8 detached signatures. Only the 8 server binaries (standard and SQLite, four architectures) carry Ed25519 release signatures; Agents (including the Windows `.exe`) and tools are not release-signed. The public key is [`release.pub`](../../release.pub) (`Kio4NqDhZtaBmIeOsopAG1s7G315DVhR3AkGhXaZYmQ=`). Verify:

```bash
BASE="https://github.com/motao123/rollcall/releases/download/v1.81.0"
curl -fsSLO "$BASE/SHA256SUMS" "$BASE/rollcall-server-linux-amd64" \
  "$BASE/rollcall-server-linux-amd64.sig" "$BASE/rollsign-linux-amd64"
chmod +x rollsign-linux-amd64
sha256sum -c --ignore-missing SHA256SUMS
./rollsign-linux-amd64 verify-release -pubkey release.pub \
  -signature rollcall-server-linux-amd64.sig -file rollcall-server-linux-amd64
```

### 3.4 First login and password reset

Without `ROLLCALL_ADMIN_PASSWORD`, the server writes a random initial password to `<data>/initial-admin-password.txt` (0600) and logs only the path; the file is removed after the first successful login. To set credentials before first start, provide `ROLLCALL_ADMIN_USER`, `ROLLCALL_ADMIN_EMAIL` and `ROLLCALL_ADMIN_PASSWORD` (minimum 12 characters). Environment variables are used only when creating the account or when an explicit reset is requested; a normal restart never overwrites the saved password.

Forgot the password? Stop the service and run the binary once with `-reset-admin-password`:

```bash
read -rsp 'New password: ' PW && echo
sudo systemctl stop rollcall-server
sudo runuser -u rollcall -- env ROLLCALL_ADMIN_PASSWORD="$PW" \
  /opt/rollcall/rollcall-server -data /var/lib/rollcall -reset-admin-password
unset PW
sudo systemctl start rollcall-server
```

The new password must be at least 12 characters. A reset bumps the session version, so all old cookies become invalid. For the one-command layout the data directory is `/var/lib/rollcall`; for a legacy layout use `/opt/rollcall/data` and run as the owner of `admin-user.json` so the file does not become root-owned.

### 3.5 Local demo

```bash
go build -o rollcall-server ./cmd/server
ROLLCALL_ADMIN_PASSWORD='demo-password-1234' \
  ./rollcall-server -addr 127.0.0.1:9188 -demo
```

`-demo` uses a temporary data directory with 15 seeded nodes and 24 h of history, removes it on exit, and sends no real probes. It also creates a fixed read-only viewer account `demo` / `rollcall-demo-viewer` for the public demo; the random admin password still goes only to the startup log. The online demo is at <https://demo.163.227.192.54.nip.io/monitor> (admin entry: `/admin`, public status page: `/status`; add `?lang=en`).

### 3.6 HTTPS and reverse proxy

The server binds to `127.0.0.1:19080` by default. Binding a non-loopback address with plain HTTP refuses to start unless you pass `-allow-insecure`; prefer TLS termination in a reverse proxy or built-in TLS:

```bash
# Built-in TLS
rollcall-server -addr 0.0.0.0:19080 -tls-cert /etc/rollcall/fullchain.pem -tls-key /etc/rollcall/privkey.pem

# Caddy
monitor.example.com {
    reverse_proxy 127.0.0.1:19080
}
```

For nginx, disable proxy buffering for SSE (`proxy_buffering off`) and forward `Host`, `X-Forwarded-For` and `X-Forwarded-Proto`; see [`deploy/nginx.conf`](../../deploy/nginx.conf) and [operations.md](operations.md). For a quick one-off, use an SSH tunnel (`ssh -N -L 19080:127.0.0.1:19080 root@<control-plane>`). When the proxy runs on another host, set `-trusted-proxies` (comma-separated CIDRs) so client IPs used by audit, rate limits, token allowlists and cookie `Secure` detection are correct. With a same-host proxy, include `127.0.0.1/32`.

Admin UI writes via a session require `X-Requested-With: XMLHttpRequest`; automation may use `X-Admin-Token`. The panel always requires an account login; `-allow-public` is retained only for compatibility and no longer affects startup.

---

## 4. Upgrades, rollback and uninstall

Control plane, Agents and installers are three independent update lines.

| Object | How to update | What to preserve |
|---|---|---|
| `rollcall-server` | One-command layout: rerun `deploy/rollcall-install.sh`; legacy: replace the binary and restart (or `deploy/rollcall-server-upgrade.sh`) | Data directory (back it up first; `/var/lib/rollcall` or legacy `/opt/rollcall/data`) |
| Linux `rollcall-agent` | `install.sh --upgrade` (recommended) or manual replacement | `/etc/rollcall/agent.json`, systemd unit |
| Windows `rollcall-agent.exe` | Rerun the one-line PowerShell installer, use signed self-update, or replace manually | `agent.json`, scheduled task `RollcallAgent` |
| `/agent/install.sh`, `/agent/install.ps1` | Served from the running server — automatically current | — |
| Agent binaries in `-agent-dir` | Replace files for each release | Only affects future downloads/installs |

The server **does not self-update remotely** and never sends update commands to Agents. Agent self-update is a separate, opt-in path driven by a manifest configured on the node (§5.2).

### 4.1 Control plane

One-command layout (recommended): rerun the installer for the new version. It keeps `/var/lib/rollcall` and the existing `/etc/rollcall/rollcall.env`; the old binary is saved as `/opt/rollcall/rollcall-server.prev`; startup or `/readyz` failure rolls back automatically. Rerunning the same version downloads/replaces nothing.

Legacy layout:

```bash
# Build or download the new binary, verify SHA256SUMS, then:
sudo /opt/rollcall/rollcall-server -version        # record the old version
sudo systemctl stop rollcall-server
sudo cp -a /opt/rollcall/data /var/backups/rollcall/data-$(date +%F-%H%M)
sudo cp -p /opt/rollcall/rollcall-server /opt/rollcall/rollcall-server.prev
sudo install -m 0755 /tmp/rollcall-server.new /opt/rollcall/rollcall-server
sudo systemctl start rollcall-server
curl -fsS http://127.0.0.1:19080/readyz
```

Rollback: stop the service, restore `rollcall-server.prev` (and the data backup if the new version wrote a newer snapshot/history schema) and start again.

`deploy/rollcall-server-upgrade.sh` automates the same flow for legacy/custom layouts. Once `/etc/rollcall/release.pub` exists it **requires** a valid Ed25519 signature covering version, SHA-256 and size before touching anything; `--allow-unsigned` is needed only when no public key is installed and prints a warning. It derives the target path from the systemd unit (`--service`), checks `/readyz` and the reported version, waits up to 20 s, rolls back `.prev` on failure, and uses `/run/rollcall-upgrade.lock` to prevent concurrent upgrades (stale locks are reclaimed). It never modifies units or data directories; schema rollback still requires restoring the data backup. See [operations.md](operations.md) for the full flag list and signing workflow.

Current snapshot formats: `state.json` schema 5, `history.json` schema 4. Both are gzip JSON, written atomically (`.tmp` + rename). A newer schema is refused and quarantined rather than loaded partially. Rolling back across a schema bump therefore requires the matching data backup.

### 4.2 Linux Agent

```bash
curl -fsSL https://your-panel/agent/install.sh | sudo sh -s -- --upgrade
```

Upgrade mode reads the control-plane URL from `/etc/rollcall/agent.json` (no node token needed), finds the real binary from the systemd unit’s `ExecStart` (or accepts `--upgrade /custom/path`), downloads the matching architecture, verifies SHA-256 and identity, preserves ownership, backs up the old binary to `<binary>.prev`, restarts, and rolls back automatically if the service fails to stay up. Without systemd it restarts the background process as the same low-privilege user (log `/var/log/rollcall-agent.log`). Manual rollback: `sudo rollcall-agent -rollback` (restores `.prev` and restarts), or `install` the `.prev` back and restart.

If the panel has no `-agent-dir`, the installer returns 404; replace the binary and restart the unit manually. Agent version is reported via `X-Agent-Version` on each report; the panel marks nodes “upgradable” when the Agent is older than the server. The panel’s version hint is informational; Agents never receive push commands.

### 4.3 Windows Agent (v1.81.0+)

`rollcall-agent-windows-amd64.exe` can now be installed and upgraded with the panel’s PowerShell one-liner (see §5.2). Rerunning the installer:

- stops the `RollcallAgent` task and running Agent;
- cleans stale update residue first (`.prev`, `.new`, `.update-pending`, failed/helper copies); a pre-seeded `.prev` is removed on a fresh install and failure to remove it aborts; only when a current exe exists is it backed up as `rollcall-agent.exe.prev` (a fresh install has no `.prev`);
- verifies and replaces the binary;
- refreshes the scheduled task; a new install directory is created without `-Force` and hardened non-recursively, while an existing directory is accepted only if it already passes the fail-closed trust checks (never taken over, repaired, or containing subdirectories/reparse points);
- keeps an existing `agent.json` when `server` / `nodeId` / `token` still match and refreshes `serverCertPin` / `tlsSkipVerify` to the current control plane along with the binary and task; a mismatched existing config is refused unless `-Force` is passed, and `-Force` is required to change update settings on an already-configured node.

Rollback: stop the scheduled task (`Stop-ScheduledTask -TaskName RollcallAgent`), then run `rollcall-agent.exe -config <path> -rollback` as Administrator; it restores `.prev` and restarts. For signed self-update details, including the automatic startup-failure rollback, see §5.2. Manual replacement with a new release `.exe` and `SHA256SUMS` verification remains supported. macOS and FreeBSD Agents still have **no** self-update/rollback and are replaced manually.

### 4.4 Installers and distributed binaries

- `deploy/rollcall-install.sh` installs/upgrades the **server** (Linux + systemd); `/agent/install.sh` and `/agent/install.ps1` are generated by the running server and install/upgrade **Agents**.
- When using `-agent-dir`, replace the Agent binaries there for every release; otherwise newly installed nodes keep fetching the old version. `/agent/download.sha256` is recomputed on request, so replacement does not require a server restart.
- The Agent installer scripts (`/agent/install.sh` and `/agent/install.ps1`) are current as soon as the server is upgraded; there is no separate script package.

### 4.5 Version matching and uninstall

Version diagnostics: “upgradable” means the Agent is older than the server; `—` means no version has been reported yet (old Agent or never reported); `--upgrade` saying the config is missing means the node was not installed by the script (run a full install first); a 404 means the server has no `-agent-dir` (replace manually or configure it); a SHA-256 mismatch means a truncated download or proxy error page (check `/agent/download` against `/agent/download.sha256`).

To uninstall, back up the data directory first — deleting it is irreversible. Remove the systemd unit, binary and users; for the one-command layout also remove `/var/lib/rollcall` and `/etc/rollcall/rollcall.env`. On Linux Agents remove the `rollcall-agent.service` unit, `/usr/local/bin/rollcall-agent(.prev)`, `/etc/rollcall/agent.json` and `/var/log/rollcall-agent.log`, then delete the `rollcall-agent` user. On Windows, as Administrator: `Stop-ScheduledTask -TaskName RollcallAgent`; `Unregister-ScheduledTask -TaskName RollcallAgent -Confirm:$false`; remove the install directory (default `%ProgramData%\Rollcall`). Finally remove the reverse-proxy site/DNS record and revoke unused API tokens.

---

## 5. Agents, platforms and reporting

### 5.1 Platform support

| Platform | Prebuilt Agent | Collected metrics | Self-update | Panel one-line install |
|---|---|---|---|---|
| Linux amd64 / arm64 / arm / 386 | ✅ | Full Linux set (PSI when kernel ≥ 4.20 and `CONFIG_PSI`; SMART, RAID, containers, temps, fans, ZFS when readable) | ✅ signed manifest | ✅ `/agent/install.sh` |
| Windows amd64 | ✅ `rollcall-agent-windows-amd64.exe` | Core set + SMART (NVMe and, with elevation, ATA); no CPU temperature, fans, ZFS or PSI | ✅ signed manifest + helper rollback (v1.81.0) | ✅ `/agent/install.ps1` |
| macOS amd64 / arm64 | ✅ | Core host metrics only | ✗ manual replace | ✗ |
| FreeBSD amd64 | ✅ | Core host metrics only | ✗ manual replace | ✗ |

The control plane is published as Linux binaries and container images only. `rollcall-agent` collects read-only and reports over outbound HTTPS; it never listens on a port.

Windows details: Swap is approximated by commit charge (physical + page file); `load*` is CPU% × core count; disk I/O requires Administrator/service privileges and is otherwise zero; CPU temperature is not collected (disk temperature appears in `disks[].tempC`); NVMe SMART is readable without elevation, ATA SMART READ DATA needs elevation; NIC counters use 64-bit `GetIfTable2`. The Windows Agent is still **not release-signed** — only the 8 server binaries carry release signatures.

macOS/FreeBSD Agents report core host metrics (CPU, memory, root disk, load, uptime) and do not support `update.enabled` (enabling it fails at startup) or `-rollback`.

### 5.2 Agent configuration, one-line install and self-update

`agent.json` fields:

```json
{
  "server": "https://monitor.example.com",
  "nodeId": "n_xxxxxxxx",
  "token": "<48-hex node token>",
  "interval": 30,
  "tlsSkipVerify": false,
  "serverCertPin": "<optional SHA-256 of the server certificate>",
  "update": {
    "enabled": false,
    "manifestUrl": "https://updates.example.com/agent/manifest.json",
    "publicKey": "<base64 Ed25519 public key>",
    "checkIntervalHours": 6
  }
}
```

- `interval` defaults to 30 s (half the fixed 120 s offline TTL shared by Agent and server); allowed range is 5–60 s, capped at half the TTL. There is no separate Agent flag for the TTL.
- `server` must be HTTPS except for loopback; plain HTTP to a non-loopback server requires `-allow-insecure` on the Agent. `serverCertPin` takes precedence over `tlsSkipVerify` and pins the control-plane certificate by SHA-256; these settings apply to the reporting channel, not to self-update manifest/asset downloads. The Windows installer’s TLS/pin policy is described below; the Linux install script defines its own, and [security.md](security.md) covers the boundary.
- `-update-check` is a **server** flag (new-version hint in Settings); it does not update anything. Agent self-update is the `update` block only.

**Linux one-line install** (requires root; the server must have `-agent-dir` with the matching Agent binaries):

```bash
# Panel-generated form
curl -fsSL 'https://panel.example.com/agent/install.sh' | sudo sh -s -- \
  'https://panel.example.com' '<node-id>' '<token>'
# Upgrade binary only, keep config/unit
curl -fsSL 'https://panel.example.com/agent/install.sh' | sudo sh -s -- --upgrade
```

The script detects architecture (amd64/arm64/arm/386), verifies `/agent/download.sha256`, runs `-version` as an identity check, creates the low-privilege `rollcall-agent` user and a systemd unit with the same hardening as [`deploy/rollcall-agent.service`](../../deploy/rollcall-agent.service) (`ProtectSystem=strict`, `NoNewPrivileges`, `MemoryDenyWriteExecute`, and so on), stores config as 0640 root:`rollcall-agent` (0600 if the low-privilege user could not be created), and falls back to a background process when no systemd is running. It refuses non-loopback plain HTTP unless `--allow-insecure` is explicitly passed; only the loopback host names are exempt. It stops old processes by matching `/proc/<pid>/exe` to the target binary, not by fuzzy command matching. `RC_PREFIX=/abs/path` runs a sandboxed rehearsal without touching the system. The script contains no secrets; tokens are passed as command-line parameters and can be visible to local process listings while the command runs.

**Windows one-line install (v1.81.0)** — Administrator PowerShell 5.1+:

```powershell
# Panel "Connect" generates this; API: GET /api/admin/nodes/{id}/install-command?os=windows
powershell -NoProfile -ExecutionPolicy Bypass -Command "Invoke-WebRequest -UseBasicParsing -Uri 'https://panel.example.com/agent/install.ps1' -OutFile (Join-Path ([System.IO.Path]::GetTempPath()) 'rollcall-install-<32-hex>.ps1'); if (-not (Test-Path -LiteralPath (Join-Path ([System.IO.Path]::GetTempPath()) 'rollcall-install-<32-hex>.ps1'))) { exit 1 }; & (Join-Path ([System.IO.Path]::GetTempPath()) 'rollcall-install-<32-hex>.ps1') -BaseUrl 'https://panel.example.com' -NodeId '<node-id>' -Token '<token>' -SelfDelete"
```

The panel command downloads the script to a random `rollcall-install-<32-hex>.ps1` in the current elevated user’s temp directory (`[IO.Path]::GetTempPath()`, typically `%TEMP%`), verifies the file exists before running it and passes `-SelfDelete`, so the script removes itself on normal or exceptional exit (a force-killed process may leave the public script behind; it contains no secrets). No fixed script filename is written to the working directory. If any value contains characters that a shell could interpolate (`$`, `%`, quotes, backtick, non-ASCII), the panel emits an `-EncodedCommand` (base64 UTF-16LE) form instead. `/agent/install.ps1` is served with a UTF-8 BOM so Windows PowerShell 5.1 reads it correctly. Script parameters:

| Parameter | Meaning |
|---|---|
| `-BaseUrl` | Control-plane root URL (`http`/`https`; must be the site root) |
| `-NodeId`, `-Token` | Node credentials; the token is not echoed, but it is a command-line argument and may be visible to local process listings while the command runs |
| `-AllowInsecure` | Allow non-loopback plain HTTP / skip HTTPS download validation for trusted links; Agent runtime TLS follows the policy below |
| `-InstallDir` | Default `%ProgramData%\Rollcall` |
| `-NoStart` | Files only: no scheduled task, no start, no directory trust validation, no takeover and no ACL hardening (on a fresh directory it still clears pre-seeded update residue; an existing exe keeps `.prev`); warns that the directory and config are unprotected — drill only, not production |
| `-Force` | Overwrite an existing `agent.json` even when `server`/`nodeId`/`token` differ |
| `-SelfDelete` | Delete the running script on normal or exceptional exit; used by the one-line command’s random temp file |
| `-UpdateManifestUrl`, `-UpdatePublicKey` | Enable signed self-update in the config; both must be supplied; manifest must be HTTPS or loopback; key must be 32-byte base64 Ed25519 |

Before downloading or writing any secret or binary, a normal-mode install handles the install directory **fail-closed**. An existing install directory is **never taken over, repaired or deleted**: it is accepted only if its owner is SYSTEM, Administrators, TrustedInstaller or the current elevated administrator; its DACL is already protected and contains only Allow entries for those trusted principals (no inherited/Deny/other ACEs); it contains only Rollcall-managed files and **no subdirectories** (including `.staging-*`); the whole tree has no reparse points (junctions/symlinks are rejected, never followed/deleted/modified); and every managed file's owner/ACL is trusted. Otherwise the installer exits with code 2 and tells you to rename or delete the directory (or choose a new `-InstallDir`) and retry. A missing directory is created without `-Force` (concurrent pre-creation fails), owner-checked immediately, then hardened with `takeown /A`, a non-recursive `/reset`, `/inheritance:r` and grants only for SYSTEM and Administrators, ACL-verified and checked for entries injected during the hardening window before tokens are written. The target must be a dedicated subdirectory under an already-trusted parent; system/shared directories (`C:\ProgramData`, `C:\Windows` or anything under it, `C:\Program Files`, user directories) are rejected. All recursive `/T` ACL operations are removed. The script downloads `rollcall-agent.exe` from `/agent/download?os=windows&arch=amd64` into a protected staging directory, checks its SHA-256 against `/agent/download.sha256?os=windows&arch=amd64`, verifies the PE `MZ` header and `rollcall-agent` output from `-version`, cleans stale update residue (`.prev`/`.new`/`.update-pending`/failed/helper copies; `.prev` failure aborts), backs up the current exe as `.prev` only when one exists, replaces the binary, registers the scheduled task **`RollcallAgent`** (SYSTEM, run at startup, highest privileges, restart every minute on failure, working directory = install dir) and starts it. It exits 0 on success, 1 on download/verify/replace/task/start failure and 2 on argument/privilege errors or an existing directory failing the fail-closed trust checks. A fresh install has no `.prev` until its first upgrade/self-update (pre-seeded `.prev` is removed and cannot be restored by `-rollback`). `-NoStart` skips directory trust validation, takeover, ACL hardening, task registration and start, prints a warning, and is a file-level drill only; on a fresh directory it still clears `.prev`/`.new`/`.update-pending`, while an existing exe keeps its `.prev`. Re-running is idempotent; with matching `server`/`nodeId`/`token` it reuses `agent.json` (keeping `interval`, `update` and other fields) and refreshes the binary, task and `serverCertPin`/`tlsSkipVerify`; a mismatched config is refused unless `-Force` is passed, and `-Force` is required to change update settings. **TLS/pin policy:** default HTTPS always writes `tlsSkipVerify=false` and writes `serverCertPin` only when `/agent/tls-pin` returns a valid pin (built-in TLS); behind a TLS-terminating reverse proxy without a pin, CA verification stays on and the installer warns. With explicit `-AllowInsecure` on HTTPS, download verification is skipped; a valid pin is written together with `tlsSkipVerify=false` (the pin takes precedence at runtime); without a pin, `tlsSkipVerify=true` with a warning. Plain HTTP writes no pin and `tlsSkipVerify=false`. Because the Agent runs as SYSTEM and the install directory is protected for SYSTEM/Administrators, local write access to that directory is admin-equivalent; `-NoStart` is a file-level drill, not a protected production install. **Validation status:** PowerShell 5.1/7 syntax, helper functions, reparse-point/untrusted-directory rejection, the `-NoStart` sandbox/E2E and opt-in update E2E are test-covered; real Administrator-mode new-directory creation, ACL enforcement, scheduled-task registration and boot auto-start are **not yet verified** — see [release-checklist §5.6](release-checklist.md). See [security.md](security.md) for the full boundary.

**Signed self-update (Linux and Windows):**

- The Agent actively fetches the manifest configured locally; the server cannot trigger updates. The manifest is an Ed25519-signed envelope: version, per-platform asset URL, SHA-256 and size (`linux-amd64`, `windows-amd64`, etc.). Signature, size and SHA-256 must match; the downloaded file must be a valid ELF/PE for the current architecture. Redirects are not followed; downloads must be HTTPS except loopback or explicit test mode.
- On Linux the new binary is atomically renamed into place and the old one is kept as `<binary>.prev`; the process re-execs itself. On Windows the running exe cannot be overwritten, so the new binary is staged as `rollcall-agent.exe.new`, a helper copy (`rollcall-agent.update-helper-<pid>.exe`, started with the internal `-selfupdate-helper` flag) waits up to 60 s for the old process to exit, verifies the PE, renames `.new` over the target and starts the new version. The helper accepts only a whitelist of restart arguments (`-config`, `-log-file`, `-allow-insecure`, `-update-now`), never accepts arbitrary paths or network input and does not import `os/exec`. During its 60 s supervision window it restarts a failing new version so the normal startup counter can roll back to `.prev`; it exits once the new version is stable (or exits 0 after `-update-now`/rollback).
- A new version must complete a successful report on startup. If it fails for 3 startup attempts, the Agent restores `.prev` and **blocks that version for 7 days**. Pending state lives in `<exe>.update-pending`.
- Manual rollback: Linux `rollcall-agent -rollback`; Windows first stop the `RollcallAgent` task and any running instance, then `rollcall-agent.exe -rollback` (a running instance is detected and refused). `-update-now` performs one check/install immediately. `-log-file` appends logs, which is recommended under Task Scheduler. Windows also enforces a single instance; a second instance exits rather than racing an update.
- Linux self-update requires write access to the binary directory; with the hardened default install in `/usr/local/bin` it is off until you install to a writable directory and add `ReadWritePaths=` in a systemd drop-in (see [operations.md](operations.md)).
- To sign a manifest with `rollsign`: `rollsign sign -key update.key -version vX.Y.Z -base-url https://updates.example.com/agent/vX.Y.Z -asset linux-amd64=dist/rollcall-agent-linux-amd64 -asset windows-amd64=dist/rollcall-agent-windows-amd64.exe -out dist/manifest.json`. Use a dedicated update key, not the release key. macOS/FreeBSD remain manual.

### 5.3 Report protocol and signing

Agents send `POST /api/report` with `X-Node-Token` (per-node token, constant-time comparison), `X-Agent-Version` and optional `X-Agent-Caps`; the body is JSON (server cap 64 KB, unknown fields rejected). The server overrides Agent timestamps with its own time to prevent clock skew from corrupting series.

Since v1.16.0 Agents also send `X-Node-Ts` (Unix seconds), `X-Node-Nonce` (16 random bytes, 32 hex characters) and `X-Node-Sig` — an HMAC-SHA256 over `"v1\nts\nnonce\nsha256(body)"` keyed with the node token. The server accepts timestamps within ±90 s and remembers nonces for the window to block replay. Unsigned reports are accepted unless **require signature** is enabled in Settings (or `PUT /api/admin/report-security` with `{"requireSignature":true}`); upgrade Agents first and verify they show as signed before enabling enforcement. The signature check happens after token validation and before the node is marked alive. A node token is still the only report credential; the signature prevents replay and body tampering but does not add a separate key.

`X-Agent-Caps` is a comma-separated, normalised and sorted capability list: `temp`, `containers`, `smart`, `raid`, `psi`, `fans`, `zfs`; the sentinel `none` means “confirmed no optional capabilities”. A missing header means “old Agent / unknown”, which the UI distinguishes from “known but empty” (important for fans, ZFS, SMART and temperature empty states). Server must be upgraded before Agents for new report fields.

Node tokens are rotated per node (`POST /api/admin/nodes/{id}/rotate-token`); the old token stops working immediately, and the node’s `agent.json` must be updated and the Agent restarted. Linux Agents also report incremental login records from `/var/log/wtmp`; the server deduplicates them into the node ledger and routes node-login notifications through configured channels.

---

## 6. Monitoring data: collection, storage and UI

### 6.1 Host metrics

Linux Agent sources (read-only; no external commands):

| Metric | Source |
|---|---|
| CPU, per-core peak | `/proc/stat` deltas; `cpuMaxCore` = highest single-core % |
| Memory / swap | `/proc/meminfo` using `MemAvailable` |
| Load, process count | `/proc/loadavg` |
| Disks, inodes | `statfs` on root and every real `/proc/mounts` mount; block and inode usage |
| Disk I/O | `/proc/diskstats` cumulative bytes, plus busy %/await/throughput deltas for whole disks (up to 4) |
| PSI | `/proc/pressure/{cpu,memory,io}` `some`/`full` avg10/60/300 (kernel ≥ 4.20 with `CONFIG_PSI`) |
| Network | `/proc/net/dev` (total + physical NICs; loopback/veth/docker excluded) |
| TCP connections | `/proc/net/tcp{,6}` in ESTABLISHED state |
| Uptime, host info | `/proc/uptime`, `/etc/os-release`, `/proc/cpuinfo`, kernel release |
| Temperature | `/sys/class/hwmon` `temp*_input`: `tempC` = max; `temps` = named details, up to 12, descending |
| Fans | `/sys/class/hwmon` `fan*_input` (v1.81.0; see §6.2) |
| ZFS | `/proc/spl/kstat/zfs/<pool>/state`, `/proc/mounts` + `statfs` (v1.81.0; see §6.2) |
| Docker containers | cgroup v2 stats + `/var/lib/docker/containers/<id>/config.v2.json` (see §6.3) |
| Top processes, conntrack, mdadm RAID | `/proc/<pid>/stat`, `nf_conntrack_{count,max}`, `/proc/mdstat` |

Windows uses the same model via system APIs (`GetSystemTimes`, `GlobalMemoryStatusEx`, `GetDiskFreeSpaceExW`, `GetPerformanceInfo`, `GetTcpTable`, `GetIfTable2`, `IOCTL_DISK_PERFORMANCE`, SMART/NVMe ioctls). macOS and FreeBSD collect the core set only. New optional fields (e.g. `temps`, `containers`, `fans`, `zfsPools`) require the server to be upgraded first.

### 6.2 Fans and ZFS pools (v1.81.0)

The sensors feature extends the Linux Agent additively; new fields absent from older Agents are simply missing.

**Fans** (`fans`): scans `/sys/class/hwmon/*/fan<number>_input`, using the chip `name`, optional `fanN_label`, and the `hwmonN` directory id to build names like `nct6775 CPU Fan (hwmon0)`. Only positive integer RPM up to 100,000 count; zero (common pseudo-fans in VMs), negative, unreadable and non-numeric readings are dropped. At most 12 are reported, sorted by RPM descending (ties by name). The `fans` capability is advertised only when at least one valid RPM is readable; a host with only zero/unreadable readings does not claim it. The report entry point re-sanitises (max 12, name ≤ 96 bytes, RPM clamped to 0–100000, empty names removed). The node detail page renders a “Fans” section. **Fans have no alert metric** — they are display-only.

**ZFS pools** (`zfsPools`): reads `/proc/spl/kstat/zfs/<pool>/state` (also tolerating `state ...`, `state:`, `state=` and bare-state formats), accepts only known states `ONLINE`, `DEGRADED`, `FAULTED`, `OFFLINE`, `REMOVED`, `UNAVAIL`, `SUSPENDED`, and treats `ONLINE` as healthy (`healthy` is recomputed server-side from the state; the Agent’s field is not trusted). At most 16 pools, ordered by name. Capacity comes from `/proc/mounts` (fallback `/proc/self/mounts`): for each pool, the mounted dataset with the largest `statfs` total is used as the representative; `usedBytes = total − available`. This is the dataset capacity, not a sum of datasets; unmounted pools or failed `statfs` keep health with capacity absent, shown as `—`. Capacity is clamped to 1 PiB and `used ≤ total`. Only pools with a readable, recognised state are listed; the `zfs` capability means at least one such pool. The node detail page shows each pool with an ONLINE / DEGRADED / other-state badge and used/total. **ZFS has no alert metric** yet — no `zfs_*` rules exist; health is visible in the node detail view only. No `zpool`/`zfs` command is executed.

### 6.3 Docker containers and lifecycle baseline

Docker collection is Linux cgroup v2 only: Agent walks `/sys/fs/cgroup` for systemd `docker-<id>.scope` or cgroupfs `docker/<id>` layouts, reads `cpu.stat`, `memory.current`, `memory.stat`, `memory.max`, `pids.current`, `memory.events` and (read-only, cached) Docker config for name/image. CPU% is delta usage / wall time (100 = one core, can exceed 100); working set = `memory.current − inactive_file`; `memory.max=max` is reported as 0 (unlimited); OOM kills come from `memory.events`. At most 12 containers are reported, sorted by memory descending. From v1.81.0 the Agent also sends `containerTotal` (running count) and per-container `startedAt` and `restartCount` (on top of the existing `oomKills`), which the server diffs into lifecycle events (see §9.2). `X-Agent-Caps` contains `containers` when the host is cgroup v2 and collection is possible; an empty list is a valid “no containers running”. Containers still have **no history curves**, no Podman/Kubernetes support, and only the latest snapshot is kept.

### 6.4 Storage and history

- **Raw tier:** one fixed ring per node, 2,880 points (24 h at 30 s), backing 1h/6h/24h queries.
- **Aggregate tiers:** 1-minute × 7 days, 5-minute × 30 days, 1-hour × 365 days by default; per-bucket averages, CPU peak, network deltas and sample counts; 5m/1h carry CPU histograms for long-range p50/p95 (history schema 4). Retention is configurable with `-history-1m-retention`, `-history-5m-retention` and `-history-1h-retention`; values must be ordered and whole multiples of their windows (1m ≤ 5m ≤ 1h; each tier is capped at 10 years and 1,000,000 buckets).
- **Snapshots:** state (`state.json`, schema 5) every 60 s (`-save-interval`, 10s–1h), gzip JSON, write-tmp-then-rename; aggregate history (`history.json`, schema 4) every 5 minutes. The state snapshot also carries container lifecycle baselines/events and the per-service hourly SLA counters. Per-node raw history lives in `series/<id>.json.gz` plus an append-only `series/<id>.log` (compacted when 120 appended points or ≥60 new points arrive). A higher schema is quarantined (`state.json.newer-<time>`), a corrupt snapshot is quarantined (`state.json.corrupt-<time>`) and the server refuses to start with an empty store. Missing/corrupt history is rebuilt from the 24 h raw ring. A single-instance lock (`.instance.lock`) prevents two processes from sharing a data directory.
- **Optional SQLite:** `-tags sqlite` builds plus `-sqlite <file>` / `ROLLCALL_SQLITE` store state, history and series in one database; the first start migrates existing file data. Prebuilt `rollcall-server-sqlite-linux-<arch>` variants are released and signed. Do not alternate standard and SQLite binaries against the same data without understanding that SQLite writes only to the database; old JSON files remain for fallback. Cold backups of `rollcall.db`+`-wal`+`-shm` require stopping the service.
- **Consistency:** Agent timestamps are overridden; backward samples are dropped; Save is atomic; SIGINT/SIGTERM triggers a final save. Data layout: `state.json`, `history.json`, `series/`, `audit.jsonl`, `admin.token` / `session.key` / `admin-user.json` / `team-users.json`, `themes/`, `backups/`.

### 6.5 Node states and console refresh

| State | Condition | Display |
|---|---|---|
| `online` | Last report ≤ 120 s | Online |
| `stale` | 120–300 s | Data delayed (amber) |
| `offline` | > 300 s | Offline |
| `no_data` | Registered but never reported | Waiting for first report; metrics show `—`, not 0 |

The `offline` alert rule evaluates against the 120 s window, independent of the display’s `stale` state. The admin console updates event-driven over SSE (`/api/stream`) with a 30 s fallback poll; node details refresh every 5 s; the public page uses `/api/status/stream` (version-only events) plus 10 s polling. All charts are inline SVG (no chart library), gzip is applied to API JSON/CSV, and all front-end assets are embedded in the server binary. Console navigation: Overview, Nodes, Compare, Services, Availability report (`#/sla`), Alerts, Assets, Status page, Declarative config (`#/gitops`), Audit log, Settings and My account; on mobile the lower-frequency entries fold into “More”. Tables support search, filters and pagination, and the UI supports Chinese/English, light/dark/system themes and responsive layouts; the public page respects `prefers-reduced-motion`.

---

## 7. Service probes

Probes are issued **by the server**, not by Agents. A compromised Agent therefore cannot fabricate another node’s service status. Targets default to **blocking loopback, private, link-local, CGNAT and metadata addresses**; enable `-allow-private-probes` only when needed. Every redirect hop is re-checked, and TLS certificates are verified strictly unless `-insecure-probe-tls` is set. These probes are availability/health checks, not a general-purpose HTTP client or browser.

### 7.1 Probe types and options

| Type | Key options and behaviour |
|---|---|
| `http` / `https` | Methods GET/HEAD/POST/PUT/PATCH/DELETE/OPTIONS; up to 20 custom headers (total ≤ 8 KB, values ≤ 1024 B, CR/LF rejected, client-managed headers such as `Host`, `Content-Length`, `Transfer-Encoding` forbidden); request body ≤ 4 KB for POST/PUT/PATCH/DELETE; `hostHeader`; `noRedirects`; response body read cap 64 KB; default healthy status is 2xx, 401 or 403 (3xx is not healthy by default) |
| `tcp` | `host:port`; optional `tcpSend` (≤ 256 B, supports `\r \n \t` escapes) and `tcpExpect` (banner/response, read within 3 s, ≤ 256 B) |
| `dns` | `dnsRecord` = `auto` (A+AAAA) / `a` / `aaaa` / `cname` / `mx` / `txt` / `ns`; `dnsExpect` requires a result entry to contain the value (case-insensitive, trailing dot ignored); resolver and result are bounded by `ipVersion` |
| `icmp` | IPv4/IPv6 ping; supports `ipVersion`; prefers unprivileged datagram sockets and reports actionable errors if the kernel disallows them and raw fallback also fails |
| `ntp` | SNTP query to `host`/`host:port` (default UDP 123); verifies mode, stratum 1–15 and originate timestamp; `ntpMaxOffsetMs` fails responses whose clock offset exceeds the limit; detail shows offset and stratum |
| `tls` | Handshake + leaf certificate (`certDays`, hostname via `tlsServerName`, `tlsMinDays`, `tlsMinVersion` 1.2/1.3); `tlsStartTls` = `smtp` / `imap` / `pop3` performs plaintext negotiation first; detail records negotiated protocol and cipher |
| `domain` | RDAP lookup (default `https://rdap.org/domain/<name>`, redirects checked per hop); expiry and registrar; `domainDays` feeds the certificate/domain column and the `domain_days` alert metric |
| `snmp` | SNMP v2c single-OID GetRequest over UDP (default 161); `snmpOid` required, `snmpCommunity` (default `public`, stored in plain text — read-only community only), optional `snmpExpect`; zero-dependency BER with request-id/community checks and INTEGER / OCTET STRING / OID / IpAddress / Counter32 / Gauge32 / TimeTicks / Counter64 formatting |

Common options: `retries` 0–3 (1 s between attempts; any successful attempt wins; only the final result is recorded), `ipVersion` (`""` auto / `4` / `6`) applied uniformly to HTTP redirects, TCP, TLS, NTP, DNS resolver and ICMP, and the HTTP assertion fields below. Available status codes and metrics include availability, latency, HTTP status, certificate days to expiry (`-1` non-TLS, `0` expired), jitter and loss (derived from recent probe samples). Certificate details return `certIssuer` and `certExpiresAt`.

### 7.2 Assertion arrays v2 (v1.81.0)

Legacy fields (`assertKeyword`, `assertJsonPath`, `assertJsonEquals`, `assertStatus`, `assertMaxMs`, `assertHeader`) remain supported and are evaluated **in addition to** the new `assertions` array (AND semantics; nothing is migrated implicitly). An assertion is `{type, target?, op?, value?, ignoreCase?}`; at most **20 per list**, values ≤ 256 characters, regex is Go RE2 (≤ 256 chars, linear time), JSON paths are dot-separated field/index segments without brackets.

| `type` | `target` | `op` (default) | Notes |
|---|---|---|---|
| `status` | — | `in` only | Value is a status spec such as `200` or `200-299,301`. Takes over the status gate when no legacy `assertStatus` is set; if both are present, both must pass. |
| `maxMs` | — | `lte` only | Integer 1–60000; fails when measured latency exceeds the limit. |
| `keyword` | — | `contains` (default); `not_contains`, `regex`, `not_regex` | Matches the response body (≤ 64 KB read); `HEAD` cannot use it. |
| `json` | JSON dot path | `exists` when value is empty; `equals` when value is non-empty (default); also `not_exists`, `not_equals`, `contains`, `not_contains`, `regex`, `not_regex` | Body must be valid JSON (trailing garbage rejected); `exists`/`not_exists` take no value. `HEAD` cannot use it. |
| `header` | Header name | `exists` when value is empty; `contains` when value is non-empty (default); also `not_exists`, `not_equals`, `equals`, `not_contains`, `regex`, `not_regex` | Multiple values are joined with `, `; header name ≤ 64 bytes and HTTP-token characters. |

Rules that are easy to miss:

- All assertions are ANDed. `status` assertions are evaluated first as a status gate; other assertions run in array order and the first failure is reported with its index and type.
- Defaults are normalised at save time and shared by validation and runtime: type names are case-insensitive on input and normalised to `status` / `maxMs` / `keyword` / `json` / `header`; ops are lowercase; target/value are trimmed.
- `ignoreCase` applies only to text comparison (`equals`, `not_equals`, `contains`, `not_contains`) and regex matching (`(?i)`); it does not affect `status`, `maxMs`, `exists` or `not_exists`, and regex patterns are never lowercased.
- Body assertions read at most the first 64 KB; JSON assertions fail if the body was truncated or is invalid JSON (including trailing garbage), and keyword matching searches only that limit. `assertions` are HTTP/HTTPS-only; `HEAD` cannot use `keyword`/`json` assertions.
- Failures mark that probe run as failed and put the concrete reason in the detail shown by alerts and the “Test” action. An assertion mismatch fails the probe even when the status code is healthy.
- **Failure details may echo actual values (security note):** when an assertion or extract fails, `detail` includes the truncated actual header value, JSON scalar or text snippet (about 60 characters) for troubleshooting. That detail flows into alert records, notifications and event-subscription webhooks. Do not use high-sensitivity values as assertion/extraction targets; if a sensitive field must be monitored, restrict webhook receivers and review who can read alert history.

Example: `{"type":"https","target":"https://api.example.com/health","assertions":[{"type":"status","value":"200-299"},{"type":"maxMs","value":"1500"},{"type":"json","target":"data.status","value":"ok"},{"type":"header","target":"Content-Type","value":"json"},{"type":"keyword","op":"not_regex","value":"maintenance","ignoreCase":true}]}`.

The services editor exposes the same model (type, op, target, value, ignore case) alongside the legacy fields. When migrating, clear the legacy fields if you want only the new assertions; otherwise both sets apply. In multi-step mode, top-level `assertions` and legacy assertion fields are ignored entirely (see §7.3).

### 7.3 HTTP-only multi-step flows (v1.81.0)

Set `steps` (1–10) on an HTTP/HTTPS service to enter multi-step mode. `target` becomes only the base URL for resolving relative step URLs. Top-level `method`, `headers`, `body`, `hostHeader`, `noRedirects`, legacy assertion fields and top-level `assertions` are **ignored entirely** in multi-step mode: they are not executed and are not cross-validated as a single-request combination (for example, a legacy `HEAD` + `assertKeyword` service can add `steps` without being rejected). Switching back to single-request mode requires those top-level fields to be valid again; step definitions are still fully validated. Every step has its own request and assertions:

```json
{"type":"https","target":"https://api.example.com","retries":1,"steps":[
  {"name":"login","method":"POST","url":"/api/login","body":"{\"user\":\"monitor\",\"pass\":\"{{pass}}\"}",
   "assertions":[{"type":"status","value":"200"},{"type":"json","target":"data.token","op":"regex","value":".+"}],
   "extract":{"token":"json:data.token"}},
  {"name":"read","url":"/api/orders","headers":{"Authorization":"Bearer {{token}}"},
   "assertions":[{"type":"status","value":"200"},{"type":"keyword","value":"\"ok\":true"}]},
  {"name":"logout","method":"POST","url":"/api/logout","alwaysRun":true}]}
```

- **Per-step request:** `method` defaults to GET; supports GET/HEAD/POST/PUT/PATCH/DELETE/OPTIONS; `url` ≤ 2048 chars (absolute or relative to `target`), no whitespace/control characters, no credentials in the URL, only `http`/`https`; headers use the same limits as top-level (≤ 20, total ≤ 8 KB, values ≤ 1024 B, forbidden client-managed headers); body ≤ 4 KB and only for POST/PUT/PATCH/DELETE; up to 20 v2 assertions per step. HEAD steps cannot use body-based assertions or extracts.
- **Variables:** `{{name}}` placeholders are allowed in step URL, header values and body, and only from earlier steps’ `extract`; names match `[A-Za-z_][A-Za-z0-9_]*`, max 32 chars; at most 10 extracts per step. Extract syntaxes: `json:<dot path>` (scalar text; missing path fails the step), `header:<name>` (first value), `status` (status code), `body` (response text, ≤ 64 KB), `regex:<RE2>` (first capture group, or the whole match if there is no group). Extracted values are cleaned of control characters and bounded (4 KB for non-body values, 64 KB for body); placeholder syntax errors or references to undefined variables are rejected at save time. Step names ≤ 64 chars.
- **Execution:** up to 30 s total and 10 s per step; a failing step marks the flow failed; later steps are **skipped** unless `alwaysRun` is true. `alwaysRun` steps execute even after failure (e.g. logout/cleanup) and their failure also fails the flow. Extraction runs independently of assertions, so a failed step may still provide variables to an `alwaysRun` step. A total-timeout expiry skips all remaining steps, including `alwaysRun`. Overall success requires all executed steps to pass.
- **SSRF and redirects:** every step re-checks the resolved URL with the same private-network policy at config time and, at runtime, after variable expansion, on every redirect, and at dial time. Redirects are checked per hop; there is no way to reach a private address through a variable or redirect.
- **TLS:** `certDays` / `certIssuer` / `certExpiresAt` come from the first step (in order) whose initial request was HTTPS and received a response, regardless of later assertion/extract failures; redirects to another host or HTTP→HTTPS redirects do not supply the certificate. No successful HTTPS response means `-1` / empty.
- **Results:** the service result includes a `steps` array of sanitised summaries `{name, ok, status, latencyMs, detail, skipped}`; URLs, headers, bodies and extracted values are never stored in history or details. The overall detail names the failing step and skipped count (the server message is localized; the UI shows the step status and reason). `retries` reruns the **entire flow**; only the final result is recorded.
- **UI/API:** the service editor has a multi-step section (per-step method/URL/headers/body, assertions, extract rows, always-run) and warns that top-level request fields are ignored. `POST /api/admin/services/{id}/test` returns the step summaries without writing history; the console displays them in a dialog. Configuration accepts `assertions` and `steps` on `POST/PUT /api/admin/services` and is validated even when no probe runner is active.

### 7.4 Testing, retries, SSRF and limits

- `POST /api/admin/services/{id}/test` runs one probe immediately and returns status, latency, certificate data and step summaries; it does not write history. The next regular probe follows the service’s `interval`.
- **Fleet views and external vantage:** the services page surfaces failing targets first, shows 24 h availability/recent latency, and offers a same-target comparison grouped by hostname (latency, loss/jitter, certificate, availability) to separate a target-wide problem from a single-protocol failure. The grouping node is display-only — every probe is issued by the server. An optional `rollcall-vantage` worker (own `X-Vantage-Token`, release binary `rollcall-vantage-linux-<arch>`) pulls enabled services from `/api/vantage/targets` and posts results to `/api/vantage/report`; the services page shows an “external vantage” column with per-worker results (24 h validity, up to 20 workers).
- `retries` (0–3) retries a failed run after 1 s; any successful attempt makes the result successful. This suppresses transient blips but also delays failure detection by up to the configured retry count.
- Targets are validated when saved and re-validated at runtime and on every redirect/dial. Private/CGNAT/link-local/metadata destinations are blocked unless `-allow-private-probes`; TLS verification can be skipped only with `-insecure-probe-tls`, and that is for self-signed targets only — certificate expiry data is still shown but chain trust is not implied.
- Protocol boundaries: no browser/JS execution, no arbitrary scripts, no response body storage, no SNMP v3 or walk, no WHOIS (RDAP only; some ccTLDs have no RDAP), no JS-rendering of pages, single-OID SNMP Get. `ipVersion=6` needs an IPv6-capable server; `ipVersion=4` against an AAAA-only target fails with an explicit reason.

---

## 8. Heartbeats and task monitoring

Heartbeat items (Settings → Monitoring → Heartbeats; API `/api/admin/heartbeats*`) track scheduled jobs that push status to the panel. Each item has a 48-hex random token and a public, inbound-only URL. It supports fixed interval + grace, or a 5-field Cron schedule (`minute hour day month weekday`; `*`, lists, ranges, steps, month/weekday names, `@daily`-style presets; interpreted in the **server’s local timezone**; no seconds, no `L`/`W`/`#` extensions). With Cron, the next due time + grace drives overdue detection; a new item waits for its first scheduled time instead of alerting immediately. Invalid expressions return 400.

Public endpoints (GET or POST; everything else 405; `Cache-Control: no-store`; unknown/disabled tokens and invalid exit-code paths return 404 `{"ok":false}`):

| Endpoint | Meaning |
|---|---|
| `GET\|POST /api/ping/<token>` | One successful completion (legacy-compatible; keyword filters still apply) |
| `GET\|POST /api/ping/<token>/start` | Mark a run started (no keyword check; does not clear a previous failure) |
| `GET\|POST /api/ping/<token>/fail` | Explicit failure (no exit code) |
| `GET\|POST /api/ping/<token>/<exitcode>` | Complete with exit code 0–255 (0 = success, non-zero = failure; keyword filters apply) |

On acceptance the response is 200 JSON with `ok`, `id`, `lastAt`, `status` (`running` / `success` / `failed`), `durationMs`, and optional `startedAt`, `exitCode`, `reason`. Business failure is still HTTP 200 with `ok:true`; the response never echoes the token, keywords, configuration or logs. `msg` (or legacy `message`) is read from the query string and/or a POST body (up to 512 bytes read; a non-empty body overrides the query); remarks are displayed truncated to 200 characters, keyword matching uses the full received content, and the full request body is **not** stored. Duration is completion time minus `startedAt` (second precision; 0 without `/start`). Each accepted report is appended to `pings` (oldest→newest, max 50, with `at`, `kind`, optional `exitCode`, `durationMs`, `msg`, `reason`). `lastStatus` changes only on completion; `/start` never recovers a failed-task alert.

Optional `successKeyword` / `failureKeyword` (each ≤ 128 characters, case-sensitive literal match): a failure keyword hit makes the run fail and takes priority over a success keyword; if a success keyword is configured and the content lacks it, the run fails; `/start` and `/fail` do not participate. Failure priority: explicit fail > non-zero exit code > failure keyword hit > missing success keyword.

Alerts: **Heartbeat overdue** (`heartbeat_missed`, default rule `r_heartbeat`, critical) still fires when a task misses its expected time; **Heartbeat task failed** (`heartbeat_failed` / `r_hb_failed`, critical, default duration 0 = immediate; add duration to require the failure to persist) fires on a failed completion and carries exit code, duration and reason in the notification. Success recovers the failed rule; `/start` does not; disabling an item closes its alerts; deleting an item closes both missed and failed rules. Heartbeat rules are scopeless — they do not target nodes/groups, have no threshold to fill in, and use virtual node IDs `hb_*` (shown with the item’s name, excluded from public timelines/activity and node links). Upgrading an existing install seeds only missing `r_hb_failed` and never overwrites or resurrects existing rules (independent markers `heartbeatFailedRulesInitialized`, etc.).

The admin list shows status, duration, exit code, failure reason and recent reports; a “recent reports” dialog shows the last 50. The management API (`GET/POST /api/admin/heartbeats`, `PUT/DELETE /api/admin/heartbeats/{id}`) lists the token and report fields; the heartbeats file (`<data>/heartbeats.json`) is compatible with older data and clamped on load. Reports are written through to disk synchronously; very high-frequency heartbeats (down to a 1 s interval) increase disk writes — configure per real task cadence.

---

## 9. Alerts and notifications

### 9.1 Rules, metrics and defaults

Alert rules are created and edited in the console or via `/api/admin/rules*`; thresholds, duration (0–86400 s), severity (`info` / `warn` / `critical`), enabled state, scope (`nodeIds` / `groups`; service rules use `serviceIds`) and notification channels are configurable. `metric` is restricted to the whitelist below, and threshold ranges are validated per metric. Rules with scope changes close active alerts that fall outside the new scope, with a recovery notification. Duration 0 means immediate; positive values require the condition to persist. `gt` and `lt` comparisons are supported; several event-style metrics ignore thresholds.

**42 metrics (v1.81.0):**

- Host: `offline`, `cpu`, `mem`, `disk`, `swap`, `load`, `load5`, `load15`, `tcp_conn`, `procs`, `traffic_quota`, `temp`, `steal`, `iowait`, `conntrack`, `disk_health`, `inode`, `raid_degraded`, `psi_cpu`, `psi_mem`, `psi_io`, `disk_io`, `disk_await`, `cpu_core`, `pred_disk_days`, `pred_traffic_days`.
- Service: `service_down`, `latency`, `loss`, `jitter`, `cert_days`, `domain_days`.
- Heartbeat: `heartbeat_missed`, `heartbeat_failed`.
- Container lifecycle (v1.81.0): `container_missing`, `container_restart`, `container_oom`, `host_reboot`.
- Control-plane self-checks: `self_disk_free`, `self_save_age`, `self_backup_failed`, `self_notify_failed`.

**20 default rules** (seeded on first start; later markers seed only missing new families, never overwrite or resurrect user edits/deletions). Baseline: `r_offline` critical (offline metric > 120 s, duration 180 s); `r_cpu` warn > 90% for 300 s; `r_mem` warn > 90% for 300 s; `r_disk` critical > 85% for 600 s; `r_service_down` critical for 120 s; `r_cert_days` warn < 14 days for 1 h; `r_domain_days` warn < 30 days for 1 h; `r_traffic_quota` warn > 100% immediate. Heartbeat: `r_heartbeat` critical immediate; `r_hb_failed` critical immediate (duration configurable). Predictions: `r_pred_disk` warn < 7 days; `r_pred_traffic` warn < 3 days. Control plane: `r_self_disk` critical < 10% free for 600 s; `r_self_save` critical > 300 s; `r_self_backup` critical; `r_self_notify` warn. Containers: `r_container_missing` critical, `r_container_restart` warn, `r_container_oom` critical, `r_host_reboot` warn — all immediate when any matching event exists in the 15-minute window.

Additional behaviour: traffic-quota alerts use the node’s quota, reset day (1–28) and billing mode (sum / down / up / max); prediction metrics (`pred_*`) require sufficient history (disk: ≥ 12 one-hour points over ≥ 4 h, last point within 2 h; traffic: quota set and cycle ≥ 6 h old) and do not fire for flat/falling trends, offline nodes or early cycles. Control-plane self-checks do not attach to nodes, are not suppressed by node maintenance or exemptions, and appear as a “control plane” node on the alerts page; they do not enter public timelines. Rule templates can be applied one by one or “fill missing”; IDs are fixed so repeated application never duplicates. Heartbeat and event metrics have no threshold input and hide it in the UI; heartbeat rules hide node/group targeting.

The management API exposes `/api/admin/rules`, `/api/admin/rules/{id}` and `/api/admin/rule-meta` (metric metadata, thresholds, duration options including `{value:0}` “immediate”, and built-in templates with applied state). `GET /api/rules` is the read-only rule list.

### 9.2 Container lifecycle and host reboot alerts (v1.81.0)

The server keeps a per-node baseline of the previous container snapshot and diffs every report. Four event types are produced and persisted with the node state; the **same strings are alert metric names**:

| Event / metric | Detection | Notes |
|---|---|---|
| `container_missing` | Running container total decreased vs the previous report | Specific containers are named only when the current list is complete (≤ 12); with > 12 running, only a count of disappeared containers is reported so top-12 churn is not misidentified. An empty current list is treated as a baseline reset (no batch disappearance). With an old Agent (no total/startedAt/restartCount), missing is inferred by ID only when both lists are complete and < 12. Deleting a node clears its events; a rebuilt node starts from an empty baseline. |
| `container_restart` | Same container ID: `startedAt` increased or `restartCount` increased | Both fields missing (old Agent) or counters decreasing: not reported (baseline reset). A new container ID (delete + recreate) is a new container, not a restart. |
| `container_oom` | Same container ID: `oomKills` increased | Old Agents also report cumulative OOM kills, so OOM works for them; a decrease is treated as a reset. |
| `host_reboot` | Node `uptime` fell by more than 60 s | First sample, missing uptime (old Agent/0), or a decrease ≤ 60 s: not reported. |

Event semantics:

- **15-minute alert window:** `ContainerEventWindow = 900` s. The metric value is the number (weighted by `count` for aggregate missing events) of matching events in the last 15 minutes. Any count > 0 fires the rule (thresholds are ignored / hidden, `NoVal`); default rules use duration 0. When events age out, the count returns to 0 and the alert recovers automatically — there is no separate “recovery report”. You can raise a rule’s duration to require the event count to persist within the window.
- Events use the server-corrected report timestamp. Retention and API: up to 50 events per node and 2,000 globally (oldest evicted); the node detail API (`/api/nodes/{id}` and `/api/v1/nodes/{id}`) returns `containerEvents` (up to the 30 most recent in the window, newest first), plus `containerEventCount` (total in window), `containerEventWindow` (900) and `containerLifecycleCapable` (whether the latest report carried lifecycle fields). The event object carries `ts`, `type`, `nodeId`, `nodeName`, `containerId`, `name`, `summary`, `count`, `oomKills`, `restartCount`, `uptime`; summaries are sanitised and capped at 200 bytes, container names at 64 bytes, IDs at 32 bytes. No image, env, mount or command data is stored.
- The **node detail page** lists lifecycle events for the last 15 minutes with badges (missing/OOM critical, restart/host reboot warning); an empty state distinguishes “Agent does not report lifecycle fields” from “no events”. Public status pages never include container lifecycle data.
- **Upgrade order:** server first, then Agent. Old Agents still report containers and OOM counts, so `container_oom` can fire immediately; `container_missing` and `container_restart` are conservative or unavailable until Agents send `containerTotal`, `startedAt` and `restartCount`. `host_reboot` works with the existing `uptime` field.
- Rules are seeded independently on upgrade (`containerLifecycleRulesInitialized`, `hostRebootRulesInitialized`), only adding missing IDs, so user deletions or disabled rules are respected.

Operational limits: the baseline is a snapshot, not durable per-container history; a server restart does not create events on its own, but if the first report after a restart has a lower total the normal diff may apply. “All containers stopped”, Agent restart where the list is temporarily empty, or collection failures are deliberately treated as baseline resets rather than mass disappearance. Events only cover Docker containers on Linux cgroup v2 that the Agent reports (top 12 by memory).

### 9.3 Notification channels, outbox and controls

**21 built-in channels** (identifiers in code): `wecom`, `dingtalk`, `lark`, `telegram`, `bark`, `serverchan`, `pushplus`, `gotify`, `email`, `slack`, `discord`, `ntfy`, `pushover`, `wecomapp`, `matrix`, `teams`, `pagerduty`, `wxpusher`, `pushdeer`, `mattermost`, `webhook`. Multiple channels of the same type can be configured and independently enabled; each can be tested in isolation. SMTP requires TLS (465 implicit, 587/25 STARTTLS); outbound HTTP does not follow redirects, rejects metadata/link-local targets, limits response size and only returns status/platform error codes (never remote response bodies). Notification targets and event webhooks block loopback/private/CGNAT by default; `-allow-private-notify` allows self-hosted Gotify/Bark/webhooks/IdP. Providers that return HTTP 200 with an error code (WeCom/DingTalk/Lark etc.) are parsed.

**Outbox:** rules enqueue; delivery is asynchronous by 8 bounded workers; jobs are persisted and resume after restart. Retries back off 30 s → 2 min → 10 min → 30 min, max 5 attempts, after which jobs stay `failed` and are logged. Partial success (any channel delivered) counts as delivered to avoid duplicate spam to working channels; per-channel errors remain in `lastError`. Queue depth, delivered/failed/retry/suppressed counts, queue-full rejects and last success are visible on the alerts page and `/metrics`. Settings → Notifications lists the latest 100 jobs with status, attempts and last error; failed or suppressed jobs can be retried manually (resets attempts and wakes the dispatcher). Delivery statistics and quiet-hours behavior are persisted.

**Noise controls:** per-rule repeat interval (0 = notify once); ACK an active alert with an optional note (≤ 200 characters) to stop repeats and unacknowledged escalation while still tracking recovery; escalation threshold in minutes and optional escalation channels (one escalation per alert, independent of repeats); silences (global or per-rule, 1h/6h/24h/7d, with reason) suppress outbound notifications while alerts still record/recover; quiet hours (start/end hour, may cross midnight) defer non-critical/non-recovery deliveries; digest windows merge normal alerts (critical and recovery are not digested); custom title/body templates support `{title}`, `{detail}`, `{node}`, `{rule}`, `{value}`, `{severity}`, `{status}`, `{time}`, `{link}` across channels, including test messages; daily/weekly/monthly scheduled run reports are sent at the configured local hour. Maintenance windows (global or node-scoped, recurring `none`/`daily`/`weekly`/`monthly`, server-local calendar) suppress alerts and show “maintenance” on public pages; manual incidents (title/body/level/nodes/start/end) appear on public timelines. Recovered alerts are archived to `alerts-archive.jsonl` (rolling 4 MiB × up to 5 files) so history survives the 500-item in-memory cap; `GET /api/v1/alerts/archive` pages it by start time.

**Local notify plugins** (`-notify-plugins <dir>`): the only path that executes local programs. A top-level `*.json` manifest declares the type, display name, config fields and a relative executable in the plugin directory. Delivery writes JSON to the plugin’s stdin (no shell); the child environment is rebuilt (server secrets are not inherited); hard timeout 1–30 s; output is bounded. Plugin types cannot shadow built-ins; manifests and executables are confined to the plugin directory and symlink escapes are rejected. Plugins run as the server user — they are trusted local extensions, not a sandbox; install only audited code. Modifying manifests requires a server restart.

### 9.4 Event subscriptions (webhooks)

Settings → Event subscriptions can push four event types as JSON to external automation: `node.status` (up/down), `service.status` (probe availability flips), `cert.expiring` (crossing 14/7/3/1/0 days remaining; resets after renewal) and `backup.failed`. Payload: `{"id":"evt_…","type":"…","ts":UnixSeconds,"data":{…}}`. Headers: `X-Rollcall-Event`, `X-Rollcall-Delivery` (stable across retries for idempotency), `X-Rollcall-Timestamp`, `X-Rollcall-Attempt` and `X-Rollcall-Signature: sha256=hex(HMAC-SHA256(secret, timestamp + "." + body))`. Only 2xx is delivered; no redirects; 10 s request timeout; retries at 10 s / 1 min / 5 min / 15 min, max 5 attempts; delivery queue and last 60 attempts are in memory only. Subscriptions live in settings key `webhooks` (max 32; empty secret auto-generates 48 hex characters); list responses redact secrets; explicit read/rotate endpoints exist; `POST /api/admin/webhooks/test` sends a synchronous `webhook.test` and returns the attempt. Management API: `/api/admin/webhooks`, `/api/admin/webhooks/{id}`, `/api/admin/webhooks/{id}/secret`, `/api/admin/webhooks/test`. Outbound policy is shared with notifications (`-allow-private-notify`); metadata/link-local targets are always blocked.

---

## 10. Public status pages, themes and gallery

### 10.1 Status pages, monitor view and badges

Public status pages have been **enabled by default since v1.25.0**. `/status` shows node names (usually “provider + region”), online state and availability — no IP, price, renewal date or host fingerprint. Disable the page to make anonymous requests return 404 (not 403), or set an access token (16–64 characters) so only link holders can view it; `?t=<token>` sets an HttpOnly cookie (`rollcall_st`) so assets and SSE do not need the query string. Rotating the token via `POST /api/admin/status-page/token` immediately invalidates old links. Public pages support `?lang=en`/Chinese and a language toggle in the top bar; public pages and `/monitor` share the same configuration and gate. Page settings: title, announcement, display days, per-node visibility, public notes (separate from internal notes), field visibility, section toggles/order, availability day columns, and custom domains (up to 10 hostnames per page; root `/` on a listed Host renders the public page instead of the admin console). The main page remains `/status`; the admin console stays at `/` for every other Host.

- **Extra pages (max 10):** `/status/<slug>` with independent enabled state, token, node visibility, public notes, fields, sections, title, announcement, days and domains. Slugs are lowercase letters/digits/hyphens (1–32, no leading/trailing hyphen; `node`, `incidents`, `stream`, `index`, `default` reserved; immutable). Tokens use per-page cookies (`rollcall_st_<slug>`); data endpoints are `/api/status/<slug>` plus `.../node/<hid>`, `.../incidents`, `.../stream`; the page also offers `/monitor/<slug>`, `/status/<slug>/feed.xml`, and `/status/<slug>/badge.svg` / `badge.json`. At most 10 domains per page; a domain can belong to only one page (conflict → 400). Extra pages are stored in settings key `status_pages`; the main page retains the old `status_page` key.
- **Redaction:** node identifiers on public pages are opaque, server-salted `hid` handles; internal IDs are never returned and using an internal ID on `/api/status/node/<hid>` returns 404. Default visible: display name, group, online state, CPU/memory/disk usage, load, uptime, live traffic and 24 h availability. Hostname/OS/kernel/architecture/CPU model/cores/virtualisation/processes/TCP/swap etc. are off by default and must be enabled explicitly. Probes expose only name, status, availability, latency and failure rate — never Target. The public page never includes container lifecycle, fans/ZFS details, container events, management APIs or audit data.
- **Monitor view:** `/monitor` provides bar, donut and list presentations with the same gate and data, plus inner detail pages (`#/server/<hid>`) with 24 h / 7 d / 30 d ranges and CPU/memory/disk/network charts. The list supports sorting, search, status and group filters; columns with no data are not rendered at all. All public data comes from `/api/status*`, not admin endpoints.
- **Feeds, badges, incidents:** `GET /status/feed.xml` (extra page `/status/<slug>/feed.xml`, custom domain root `/feed.xml`) is an Atom 1.0 feed of timeline events following the page’s token, event-section switch and history days; entry IDs are content hashes, not internal event IDs. `/badge.svg` and `/badge.json` expose only aggregate status (`metric=status|uptime`, optional `label`, ≤ 24 chars); they share the page gate and token. Non-GET/HEAD → 405. Manual incidents and automatic alert events are merged newest-first on the timeline; maintenance windows show as maintenance. Announcements appear on the page.
- **Public API:** `GET /api/status`, `/api/status/node/<hid>?range=24h|7d|30d`, `/api/status/incidents`, `/api/status/stream` (version-only SSE), `/api/theme`; extra-page variants under `/api/status/<slug>/...`. All are gated by the page configuration; static assets (`status.js`, `status-ui.js`, `status.css`, `i18n.js`, `tokens.css`, `status-boot.css`, `theme-boot.js`, `/themes/*`) are served only when at least one enabled page’s gate is satisfiable. The public page uses SSE refresh (~0.3 s after a report) plus a 10 s fallback poll, and pauses polling when hidden.
- **Public state semantics:** `online` (report ≤ 120 s), `stale` (120–300 s), `offline` (> 300 s), `no_data` (never reported). Set a token before sharing a page widely; a token is a link secret, not an account system.

### 10.2 Appearance and theme packs

The built-in appearance model accepts only fixed fields (`mode`, `accent`, `accentDark`, `radius` 0–24 px, `compact`) and rejects unknown fields or invalid colours; **CSS text is never accepted**. The frontend maps values to whitelisted CSS variables. `GET /api/theme` is public and style-only; `GET/PUT /api/admin/theme` manage it. Admin-console presets/custom palettes use `/api/admin/admin-theme` (GET for any session, PUT at admin level).

Status-page **theme packs** are directories under `<data>/themes/<name>/` containing `theme.json` plus `status.css` and/or `status.js` (at least one). The pack name is lowercase letters, digits and hyphens (1–32 chars, starting with a letter/digit); `theme.json` must agree with the directory name; unknown manifest fields, symlinks and resources over 1 MiB are rejected when scanning. With a pack selected, the public page sets `<html data-theme-pack="<name>">`, loads `status.css` after the built-in stylesheet and `status.js` after the built-in script. Resources are served from `/themes/<name>/status.css|js` (`Cache-Control: no-cache`, re-validated on every request); only those two fixed filenames are served. A missing or broken pack silently falls back to the built-in appearance on the public page while the admin list shows the reason. **Theme scripts run same-origin with the public page** (CSP remains `script-src 'self'`), so installing a theme is equivalent to granting administrator privileges — only install reviewed, trusted themes. Theme files are not included in encrypted config backups; back up `themes/` separately.

`rollcall-theme` (also `go run ./cmd/theme`) supports `init [opts] <name>`, `validate [-json] <dir>`, `list [-data <dir>]`, `search [-registry <URL|file>] [-json] [keyword]`, `install [-registry <URL|file>] [-data <dir>] [-force] <name>`, `version`, `help`. Validation uses the same `internal/themepack` code as the server. The full specification, design tokens and troubleshooting are in [docs/themes.md](../themes.md) (Chinese).

### 10.3 Official theme gallery (v1.81.0)

The server embeds a curated official gallery (**5 themes**, gallery metadata updated 2026-12-30) so installation and preview work **offline**:

| Name | Style |
|---|---|
| `aurora-minimal` | Cool accent + rounder cards (the original example) |
| `dracula` | Violet accent, high-contrast night palette with a soft lavender light palette |
| `nord-frost` | Low-saturation frost blue and slate grey |
| `solarized-light` | Solarized warm sand and deep teal |
| `tokyo-night` | Deep indigo night with neon blue/purple; light daytime variant |

The embedded gallery (`internal/web/theme_gallery.json`), `themes/index.json` and `examples/themes/*` are test-locked to be identical; every theme must carry the canonical SHA-256 digest over its files from the allowed set (`theme.json`, `status.css`, optional `status.js`, `README.md`; the four new themes are pure CSS, while `aurora-minimal` keeps its example script). All five ship at least `theme.json` + `status.css`; `aurora-minimal` also demonstrates `status.js`.

API (existing `/api/admin/theme-packs`, `authAdmin`; no new route):

| Request | Behaviour |
|---|---|
| `GET /api/admin/theme-packs` | Returns `{active, dir, packs, warning?, gallery, galleryUpdatedAt, galleryWarning?}`. Each gallery entry has `name`, `title`, `description`, `version`, `author`, `homepage`, `hasCss`, `hasJs`, `installed`, `installedVersion`, `updateAvailable`, `active`, `palette`. `packs` lists installed theme directories and scan errors. |
| `GET /api/admin/theme-packs?preview=<name>&mode=light\|dark` | Returns a same-origin iframe preview HTML page. Only validated CSS is inlined; no theme JS executes. CSP is `default-src 'none'; style-src 'unsafe-inline'; img-src data:; base-uri 'none'; form-action 'none'; frame-ancestors 'self'` with `X-Frame-Options: SAMEORIGIN`; other query parameters are 400. |
| `POST/PUT /api/admin/theme-packs` `{"install":"<name>"}` | Installs from the embedded gallery into `<data>/themes/<name>/`; at most 1 KiB body, unknown/multiple/conflicting fields → 400. Existing directory → 409 unless `"force":true`; unknown theme → 404; validation failure → 422 and full rollback. Does not change the active theme. |
| `{"install":"<name>","apply":true}` | Installs and then selects the theme. `apply`/`force` are only valid with `install`. |
| `{"name":"<name>"}` | Selects an installed pack; an invalid or missing pack is rejected immediately (400) so the public page cannot silently fall back without the admin knowing. `{"name":""}` restores the built-in appearance. |

Installation re-validates the theme, writes to a temporary directory, atomically renames it into place, re-checks it with the runtime loader and rolls back on any failure (restoring the old directory when overwriting). Theme directories are 0700 and files 0600; symlinks and non-directory targets are rejected. The console card shows installed/active/update state with palette thumbnails, preview, install/apply/reinstall/update actions, and `updateAvailable` is computed by comparing installed file digests to the gallery digest. `rollcall-theme search`/`install` default to the static registry at `https://motao123.github.io/rollcall/themes/index.json` (the repo `themes/index.json`, 5 entries) and accept a local `-registry`; they verify the canonical digest and fixed file set. The project does not operate a submission/review marketplace; the gallery is a curated set shipped in the binary.

---

## 11. SLA and availability reports (v1.81.0)

SLA reports are a separate, auditable view from alert digests and scheduled run reports. They use **UTC only**, calendar months (`YYYY-MM`) and quarters (`YYYY-Q1`–`Q4`), half-open windows `[from, to)`, and never count time before a resource’s coverage start or future time as downtime. The report is read-only, does not write audit records, is **not** exposed on public status pages, and its JSON schema is included in OpenAPI as `/api/v1/sla`.

| Endpoint (all `GET`, `authReadonly`) | Output |
|---|---|
| `/api/sla?period=month\|quarter&date=YYYY-MM\|YYYY-Qn` | JSON report (`Cache-Control: no-store`) |
| `/api/sla.csv?...` | UTF-8 BOM CSV attachment `rollcall-sla-<date>.csv`; 27 columns covering core metrics plus audit detail (type/id/name/period/from/to, availability, has_data, coverage_pct, observed/expected/maintenance hours and seconds, downtime, sample counts, coverage start/effective range, interval, coverage note). Formula-injection safe (`= + - @` even after leading whitespace get a leading quote). |
| `/api/sla.html?...` | Standalone, script-free printable HTML (inline CSS, CSP `default-src 'none'; style-src 'unsafe-inline'`, `Content-Disposition: inline` with filename, printable to PDF via browser). |
| `/api/v1/sla?...` | v1 counterpart returning the same JSON report as `/api/sla`; `authReadonly`, GET only. The CSV/HTML exports remain under the legacy paths. |

Parameters are validated strictly: `period` defaults to `month`; `date` defaults to the current UTC month/quarter; years 1970–2100; a malformed or mismatched value returns 400. Authentication is the usual read-only level: any signed-in role session, admin token, read-scope API token or panel Basic credentials; anonymous requests are 401. Same-origin cookies are carried by the CSV/HTML links.

**Semantics:**

- `state` is `completed`, `in_progress` or `future`; `to` is the period end for completed periods, now for the current period, and the report is empty for future periods. `dataThrough = min(periodEnd, now)`, `from`/`to` describe the actual statistical window, and coverage notes are included in JSON.
- **Nodes** use the retained 1-hour aggregate history (default 365 days). Coverage starts at the first 1-hour bucket with data (or the first raw sample inside that hour, when present). Expected seconds = window ∩ after coverage start, minus maintenance overlap. Observed seconds = intersection of non-empty 1-hour buckets with the window and maintenance. `availability = observed / effective expected × 100` (4 decimals); downtime = effective expected − observed. A node that has connected but has no observations is 0%; a node with no data at all has `hasData=false` and `availability=null` (“no data”), never a fabricated 100%. A 1-hour bucket with any data counts as observed for its overlapping span, so short outages within an hour may be invisible.
- **Services** use UTC-hour sample summaries persisted with the snapshot **since v1.81.0** (retained for the latest 400 UTC dates; old snapshots load with an empty summary and pre-upgrade history is absent). Coverage starts at the first hourly bucket with samples. Effective samples and OK samples are reduced proportionally by the share of the hour overlapped by maintenance. `availability = effective OK samples / effective samples`; observed coverage hours = Σ min(effective hour seconds, effective samples × Interval); expected hours = coverage start to cutoff minus maintenance; coverage % = observed / expected; estimated downtime = coverage × failure ratio. Service downtime is an **estimate** at the probe-interval/1-hour granularity, not exact incident timestamps. A service with no valid samples has `hasData=false`, `availability=null`.
- **Maintenance** includes global and node-scoped windows (and recurring daily/weekly/monthly rules using the same `ActiveAt` semantics), merged by interval union so overlaps are deducted once. Service rows inherit their node’s maintenance window; the same window is therefore counted once in the node row and once in the service row — the summary intentionally sums per-resource rows. `maintenanceDeducted` on service rows is the number of samples removed.
- **Summary:** `weightedAvailability = (node observed seconds + service coverage seconds − service estimated downtime) / (node expected seconds + service coverage seconds)`; separate node/service weighted values, `avgAvailability` (simple average of `hasData` resources), counts and totals (`totalExpectedSeconds`, `totalEvaluatedSeconds`, `totalObservedSeconds`, `totalAvailableSeconds`, `totalDowntimeSeconds`, `totalMaintenanceSeconds`) are provided. Node and service rows expose `coverageStart`, `effectiveStart`, `effectiveEnd`, `coverageNote`, and status/`enabled` fields.
- **UI:** the admin console has an **Availability report** entry (`#/sla`, Chinese “可用率报表”) visible to all signed-in roles — it is not an admin-only page. It provides a month/quarter picker, KPI cards, node and service tables, maintenance/coverage details, CSV and printable-HTML links (carrying the current period/date) and the coverage notes. The view is read-only and calls `/api/sla`; the export links call `/api/sla.csv` / `/api/sla.html` directly with the session cookie.
- **Known reporting bounds:** node granularity is 1 hour; service samples begin after upgrading to v1.81.0; both node 365-day and service 400-day retention limits apply; changing a service’s `interval` causes historical coverage to be estimated with the current interval; maintenance windows are deducted per their configured rules. If maintenance covers the whole effective window (`expected = 0`), the resource shows no data (`hasData=false`, `availability=null`) rather than 0%; a service with earlier samples but none in the selected period also has no data while its expected hours are still counted. Service SLA hourly summaries are local runtime state and are not part of encrypted configuration backups: restore keeps them only for services that still exist, removes summaries for services deleted by restore, and never backfills service history (`HistoryGz` restores node aggregate history only). Use the HTML report for customer/audit evidence and keep it alongside your backups — it is not automatically archived by Rollcall.

Example:

```bash
curl -sS -H "X-Admin-Token: $(cat data/admin.token)" \
  'http://127.0.0.1:19080/api/sla?period=quarter&date=2026-Q1' | jq '.summary, .nodes[0]'
curl -sS -H "Authorization: Bearer $ROLLCALL_READ_TOKEN" \
  -o sla-2026-03.csv 'http://127.0.0.1:19080/api/sla.csv?period=month&date=2026-03'
```

---

## 12. Declarative configuration (GitOps) (v1.81.0)

GitOps provides a file-in-Git configuration loop for nodes metadata, services, rules and status pages, using a single JSON document (no YAML dependency). All three routes are `authAdmin` and are intentionally excluded from the public v1 API and OpenAPI.

| Request | Behaviour |
|---|---|
| `GET /api/admin/gitops/export` | Returns deterministic, redacted JSON as an attachment (`rollcall-config.json`). Resources are sorted, arrays stable and no timestamps are emitted, so the output is diffable. Sensitive fields are replaced with the literal `${KEEP}`. Writes audit action `gitops.export` (counts only). |
| `POST /api/admin/gitops/plan` | Validates the complete document and returns `{valid, errors, changes, summary}` without writing. Invalid documents return 400 with all errors collected. Audits `gitops.plan`. |
| `POST /api/admin/gitops/apply` | Re-validates everything; if any error exists, returns 400 and changes **nothing**. Otherwise applies in dependency order (nodes → delete unlisted rules → services → delete unlisted services → rules → status pages), then saves the snapshot and wakes SSE. `?dryRun=1` (also `true`) is equivalent to plan and returns `applied:false`. Audits `gitops.apply`. |

Document shape:

```json
{"apiVersion":"rollcall/v1","kind":"Config","prune":false,"resources":{
  "nodes":[{"id":"n_xxx","name":"Tokyo 1","provider":"Example","region":"JP","group":"prod","weight":100,"tags":["web"],"trafficQuotaGb":1000}],
  "services":[{"id":"s_xxx","name":"API health","type":"https","target":"https://api.example.com/health","interval":30,"enabled":true,"assertions":[{"type":"status","value":"200-299"}]}],
  "rules":[{"id":"r_cpu","name":"CPU high","metric":"cpu","op":"gt","threshold":90,"duration":300,"severity":"warn","enabled":true}],
  "statusPages":{"main":{"enabled":true,"title":"Service status","token":"${KEEP}"},
    "extra":[{"slug":"customer-a","enabled":true,"title":"Customer A","token":"${KEEP}"}]}}}
```

- **Resources:** `nodes` updates only metadata of **existing** nodes (GitOps never creates or deletes nodes; runtime fields like report tokens, Agent version, last IP, signed status and login data are neither exported nor accepted). `services` are complete Service objects (including `assertions` and `steps`) and may be created or updated; rules are complete AlertRule objects (create/update); `statusPages` is a complete declaration with `main` plus `extra` (each extra has a top-level `slug` and StatusPage fields; extras may be created or updated). Unknown fields are rejected everywhere; the request body is limited to 1 MiB.
- **Secrets:** exported sensitive values (HTTP header values, request bodies, SNMP community, URLs containing userinfo, status-page tokens, including multi-step equivalents) become `${KEEP}`. On apply, a secret field may be `""` (clear), `${KEEP}` (keep the current value; for a new resource without a current value this is an error), or `env:VAR` (resolved from the server process environment; a missing variable is an error), and any other non-empty literal is rejected. URL fields accept an ordinary literal as long as it contains no userinfo; a literal URL with credentials is rejected. Error messages never echo secret values; `env:` in non-sensitive fields is ordinary text.
- **Redaction boundary:** only the fields listed above are redacted. Credentials in a URL **query string** (for example `?token=...`), the existing TCP probe payload fields `tcpSend`/`tcpExpect`, and ordinary fields such as names and notes are exported verbatim. Do not put long-lived credentials in query strings or `tcpSend`; remove them before export or move them into headers / `env:`.
- **Defaults and prune:** `statusPages` follows product defaults for omitted fields (`enabled` defaults true; omitted token means clear; `announcement.updatedAt` is server-managed and excluded from export). Omitted `enabled` on services/rules means enabled. `prune` defaults to false; only when the document sets `prune: true` **and** explicitly lists a category (`resources.services`, `resources.rules` or `resources.statusPages.extra`, even as an empty array) are unlisted items of that category deleted. Nodes and the main status page are never deleted.
- **Responses:** `changes` are resource-level entries `{kind, id, action: create|update|noop|delete, fields, summary?}` listing only top-level field names, never values; `summary` is `{create, update, noop, delete}`. A successful apply returns `applied:true`; write failure returns 500 with `partial:true` and `applied:false`; save failure returns 500 with `applied:true`, `saved:false`, `partial:true` (the in-memory state changed but may not survive restart).
- **Console/API:** “Declarative config” (`#/gitops`, admin/owner only) offers export/download, file upload (≤ 1 MiB), a JSON editor, plan, and apply with a confirmation step; apply always previews first. Examples and field lists are shown in the in-page help. `apply` does not merge with the current configuration: send the full document you intend.
- **Audit:** `gitops.export`, `gitops.plan` and `gitops.apply` records contain action, actor, role, IP, method, path, status and a count summary — no configuration or secret values. Filter the audit log with `action=gitops.*` in the export.

---

## 13. Assets, renewals, traffic and backups

### 13.1 Asset ledger, cost, renewals and traffic

Nodes double as the asset ledger: provider, region, group, expiry date, annual price, currency, note, country code, favourite, tags (max 8), traffic quota, reset day (1–28), billing mode and renewal records. Items expiring within 30 days enter the “expiring” list (≤ 7 days red); monthly cost is annual/12 with CNY converted at `-cny-rate` (default 7.2). Expiry reminders use `expiryDays` (default 7; `-1` disables) and send once at the reminder day and once on the expiry day; sent records persist across restarts. The comparison page/API (`/api/compare`, `/api/v1/compare`) returns real-time side-by-side rows and a summary (favourites, online count, live download total, monthly cost total); filtering is available by group, node IDs and favourite. Traffic quotas support sum/down/up/max modes, reset per cycle, and feed `traffic_quota` and `pred_traffic_days` alerts. Renewal records (date, amount, currency, note) are stored with the snapshot and summarised by month; `GET /api/renewals` / `/api/v1/renewals` expose them. Bulk node editing/delete uses `POST /api/admin/nodes/batch` (all-or-nothing on unknown IDs); imports (`/api/admin/nodes/import`, `/api/admin/nodes/import/nezha`) return Linux **and** Windows install commands.

### 13.2 Encrypted backups and restore

Settings → Backup exports an encrypted **v3** backup containing node ledger, services, rules, silences, renewals, settings (notifications, appearance, status pages, offsite and OIDC/SAML configuration), node report tokens, and **node aggregated monitoring history** (`HistoryGz`, all three tiers). Encryption is PBKDF2-HMAC-SHA256 (600,000 iterations) + AES-256-GCM; header fields (magic, iterations, salt) are authenticated as AAD. The response contains `filename`, `data` (base64), `size` and `checksum` (first 8 bytes of the ciphertext SHA-256, 16 hex — an integrity hint, not a signature). The password must be at least 8 characters and is never stored server-side.

Restore requires `{"confirm":true, "password":"…", "data":"<base64>"}` (POST `/api/admin/restore`, body cap 32 MiB) and replaces configuration and aggregated history with the backup’s state (if `HistoryGz` is absent, history stays as-is). Node report tokens are preserved, so Agents need no reconfiguration. **Derived state on restore (v1.81.0):** container lifecycle baselines and events (`containerLifecycles`) are not in the configuration backup and are cleared on restore; the next Agent report rebuilds the baseline, so old baselines/events cannot resurface. Service SLA hourly summaries (`serviceSla`) are not in the backup either: rows for services that still exist in the restored configuration are kept from the local instance (restore does not import service SLA), while rows for services removed by the restore are deleted so a reused service ID cannot inherit old history. Node aggregate history (including the 1-hour tier) is restored from `HistoryGz`; service SLA history is **not** backfilled and starts from new samples after an upgrade or restore. A full-directory backup carries this derived state in the snapshot. **Not included:** the raw 24 h ring (self-heals within 24 h after restore), theme files (`themes/`), alert records, notification queue, audit log (`audit.jsonl`), admin/team credentials (`admin-user.json`, `team-users.json`), admin token, `rct_` API tokens and `session.key`; back up the full data directory for those. Backups v2 and earlier can still be imported (configuration only), and a backup whose history schema is newer than the server is rejected wholesale.

Automatic encrypted backups are enabled only when a backup password is configured via `-backup-password-file` (0600 file) or `ROLLCALL_BACKUP_PASSWORD` (environment; visible in process listings, less preferred). `-backup-dir` defaults to `<data>/backups`; `-backup-interval` is 1m–30d (default 24h); `-backup-keep` is 1–365 (default 14). Each backup is decrypted immediately after writing to verify recoverability; failure records `lastError` and keeps the previous good backup. Status/trigger: `GET /api/admin/backup/auto`, `POST /api/admin/backup/auto/run`. Lost password means the backup cannot be recovered.

### 13.3 Offsite backups (WebDAV and S3-compatible)

Once automatic backup is enabled, Settings → Storage & Backup → Offsite backup can target WebDAV (URL, username, password; Nextcloud, etc.) or S3-compatible storage (endpoint, region, bucket, prefix, access key, secret key, path-style option; SigV4 implemented with the standard library). Retention keeps the latest N remote copies (1–365, default 14). Upload is attempted after a successful local backup; a remote failure never rolls back the local backup and surfaces through status and `self_backup_failed`. The form can test connectivity with a temporary probe object. “Upload now” pushes the latest local backup; “remote restore” downloads (≤ 32 MiB), decrypts, validates notification configuration and then uses the same restore path as a local import.

Credentials are masked as `********` in responses and reused only when type and target address match; changing provider/host requires re-entering them. Targets block loopback/private/CGNAT/metadata by default (`-allow-private-offsite` for self-hosted MinIO/Nextcloud/WebDAV); IP literals are rejected at save/test time and redirects are not followed. APIs: `GET/PUT /api/admin/backup/remote`, `POST /api/admin/backup/remote/test`, `POST /api/admin/backup/remote/run`, `GET /api/admin/backup/remote/list`, `POST /api/admin/backup/remote/restore` (`{name, password, confirm}`). See [operations.md](operations.md) for the complete backup, rotation and restore runbook.

---

## 14. Teams, SSO, tokens and security

### 14.1 Accounts, roles, 2FA and sessions

The owner account (`admin-user.json`, 0600) plus up to **50 team members** (`team-users.json`, 0600) can sign in. Built-in roles: `admin` (all management except owner-only security/member/SSO management), `operator` (read + alert ACK/silence, notification retry, maintenance, incidents) and `viewer` (read-only). The owner can define up to **20 custom roles** from three coarse permissions: `operate`, `manage` and `users`; custom roles live in settings key `team_roles`. A role change, disable, password reset or deletion invalidates that member’s sessions immediately. Server-side route levels enforce authorization; an insufficient role gets 403 (not 401, so the frontend does not treat it as a session expiry). Sessions are HMAC-signed HttpOnly cookies (`SameSite=Strict`, 7 days, `Secure` under HTTPS or trusted `X-Forwarded-Proto: https`); the signing key is in `data/session.key` (0600; replacing it logs everyone out). Session-authenticated writes require `X-Requested-With: XMLHttpRequest`. Ten failed logins from an IP within 5 minutes trigger a 10-minute lockout; failures are audited.

Passwords use PBKDF2-HMAC-SHA256, minimum 12 characters; the owner can reset member passwords. TOTP (RFC 6238, 6 digits, 30 s, ±1 step) is available for the owner and for members via “My account” (`POST /api/admin/me/totp`, `authSelf`: panel session + same-origin header only, no admin/API token). Passkeys (WebAuthn) are supported for the owner and members (up to 20 per account; members self-manage at `/api/admin/me/passkeys*`, also requiring session + same-origin; adding/removing when TOTP is enabled requires the current password and a TOTP code). Demo `-demo` instances add a fixed read-only `demo` / `rollcall-demo-viewer` viewer account; it cannot modify anything.

### 14.2 SSO: OIDC and SAML 2.0

- **OIDC:** Settings → Account security → Single sign-on supports any standard OpenID Connect provider (Keycloak, Authentik, Dex, Okta, etc.); config is owner-only (`/api/admin/oidc`, `/api/admin/oidc/test`). Authorization Code + PKCE (S256), state/nonce validation, ID-token signatures RS*/PS*/ES* (none/HS* rejected), `iss`/`aud`/`exp`/`nbf`/`nonce` checks, no redirect following. Callback URL to register: `<panel>/api/auth/oidc/callback`. Mapping order: bound `source=oidc, subject=sub` → verified email or non-conflicting username → owner email if verified → auto-provision (if enabled) using `preferred_username`/email local part with default role. Allowed email domains (up to 20) can restrict logins. Client Secret is never returned (only `clientSecretSet`); leaving it blank keeps the existing value; `clearSecret:true` clears it. Up to 8 additional named OIDC providers are supported (`providers`); subjects are prefixed per provider. Outbound requests use the notification netguard policy (`-allow-private-notify` for private IdPs).
- **SAML 2.0 SP:** config key `saml` (`enabled`, `idpEntityId`, `idpSsoUrl`, `idpCert`, `spEntityId`, `buttonLabel`, `autoProvision`, `defaultRole`, `allowedDomains`); owner-only `/api/admin/saml`, `/api/admin/saml/test`. SP-initiated HTTP-Redirect AuthnRequest; ACS is `POST /api/auth/saml/acs`; signature/conditions/InResponseTo/Recipient/Audience are verified, assertion IDs are single-use (replay prevention), and IdP-initiated login is not supported. Account mapping and auto-provisioning are shared with OIDC.
- **Login endpoints:** `POST /api/auth/login` (`identifier` = username or email), `GET /api/auth/session`, `POST /api/auth/logout`, `GET /api/auth/passkey/begin`, `POST /api/auth/passkey/login`, `GET /api/auth/oidc/status|login|callback`, `GET /api/auth/saml/status|login`, `POST /api/auth/saml/acs`. OIDC/SAML login does not consume a panel TOTP code; locally-enabled TOTP still applies to password logins.

### 14.3 API tokens, source allowlist and the admin token

The fixed management token (`data/admin.token`, 0600; `-admin-token` can override) acts like the owner for automation via `X-Admin-Token` (or panel Basic credentials when `-auth` is configured). Scoped `rct_` tokens are created in Settings → API tokens: `read` (all read-only endpoints) or `admin` (all endpoints including writes); plaintext appears once, only its SHA-256 digest is stored; optional expiry (`expiresMinutes` ≥ 1, up to 10 years; `expiresDays` compatible; 0 = never; mutually exclusive), optional `paths` prefix allowlist (matched at path-segment boundaries, e.g. `/api/nodes/n1` does not allow `/api/nodes/n10`), and optional **`ipAllowlist`** (v1.80.0; IPv4/IPv6 addresses or CIDRs, up to 20, normalised and deduplicated; empty = any source). Tokens are sent as `Authorization: Bearer rct_...`.

`ipAllowlist` is checked after token digest/expiry and **before** updating `lastUsedAt`/`lastUsedIp`: a disallowed source is treated as an invalid token (401) and does not refresh usage. REST and read-only MCP share the same check; MCP tool calls retain the original source through in-process REST. Source IP uses the same `clientIP` rule as audit and rate limits: by default only loopback proxies are trusted; a reverse proxy on another host must be listed in `-trusted-proxies`. Misconfiguration can reject legitimate traffic or match the proxy IP. IPv4 and IPv4-mapped IPv6 (`::ffff:a.b.c.d`) are treated as distinct — add the mapped form as IPv6 if your proxy emits it. Admin tokens, Basic and panel sessions are not subject to token allowlists (and cannot call `/mcp`). Admin-scoped API tokens cannot access owner-only endpoints (account security, team members, custom roles, OIDC/SAML config), preventing privilege escalation by a team admin.

### 14.4 Audit log and export

Every write under `/api/admin/*` and `/api/export/*` is recorded: action name (for example `nodes.update`, `tokens.create`, `backup.restore`), actor, role/credential type, source IP, method, path, status and detail. Request bodies are never read for audit. Records are appended to `<data>/audit.jsonl` (0600) with the latest 10,000 kept in memory; queries scan the full retention period when needed. Audit is retained for **90 days** and capped at 50,000 file records. Scope-token reads are collapsed into `api.read` per token/path for 5 minutes; MCP tool calls add `mcp.call` (actor = token name, role `api-token`, detail = tool name only, ≤ 64 chars). Ordinary panel GETs are not audited.

`GET /api/admin/audit` lists entries with `limit`/`offset`, `actor`, `action`, `q` and `range=24h|7d|30d|90d` (plus `since`/`until`); `GET /api/v1/admin/audit` is the paginated envelope. `GET /api/admin/audit/export` (v1.81.0, `authAdmin`) exports filtered records as `format=csv` (default; UTF-8 BOM, CRLF, header `time,ts,action,actor,role,ip,method,path,status,detail,id`) or `format=jsonl` (one full audit record per line), newest first. Filters: `action` (exact, case-insensitive, or `prefix.*` such as `mcp.*` or `gitops.*`; any other `*` is 400), `actor` substring, `q` (actor/path/action/ip/detail substring), `from`/`to` inclusive Unix seconds, `limit` (default 10,000, max 50,000; clamped). Response headers include `Content-Disposition: attachment; filename="rollcall-audit-<UTC timestamp>.<csv|jsonl>"`, `Cache-Control: no-store`, `X-Audit-Export-Count`, `X-Content-Type-Options: nosniff`. CSV cells beginning with `=`, `+`, `-`, `@` (also after leading whitespace/tab/CR/LF) are prefixed with a single quote to prevent formula injection. A successful export writes an `audit.export` record **after** the query (so it is absent from that export and appears in later ones); detail is limited to format/filter summary and row count. The audit page links CSV/JSONL exports using the current filters. Audit files are not in encrypted config backups; archive the data directory if you need long-term retention. The audit log records who changed what and when, not old/new values — compare encrypted backups for configuration diffs. `GET /api/admin/storage` exposes capacity/retention data.

### 14.5 Security model summary

| Risk | Control |
|---|---|
| Agent turned into a RAT / remote control | No `os/exec`, no listening socket; one-way outbound reports; the server cannot execute on nodes or trigger Agent updates. On monitored nodes the only execution path is re-exec/restart of a locally configured, signed Agent binary (and the local Windows helper). |
| Agent update poisoning | Opt-in signed manifest (Ed25519 + SHA-256 + size), ELF/PE architecture checks, HTTPS-only updates, no redirects; rollback on failed startup and 7-day version blocking; helper accepts no arbitrary paths or network input. |
| Report forgery/replay | Per-node token with constant-time compare, optional HMAC-SHA256 report signatures with ±90 s timestamps and nonce replay protection; server-corrected timestamps; `requireSignature` enforcement after migration. |
| SSRF via probes/notifications/offsite/SSO | Dial-time checks of resolved IPs, per-hop redirect checks; blocks loopback/private/link-local/CGNAT/metadata by default; opt-in `-allow-private-*`; probe TLS verification on by default. |
| Notification/offsite credential leakage | No redirects, response bodies never echoed, credentials masked and bound to target, error messages scrubbed; private targets need explicit flags. |
| Panel/web injection | Output escaping, strict CSP (`default-src 'self'`, `frame-ancestors 'none'` on admin; preview only `frame-ancestors 'self'`), `X-Frame-Options: DENY`, nosniff, Referrer-Policy, HSTS, CSRF header for session writes, `SameSite=Strict` cookies. |
| API token abuse | Scopes, path prefixes, expiry, IP/CIDR allowlists; admin tokens cannot access owner-only endpoints; MCP only accepts read/no-admin tokens; every token can be revoked immediately. |
| Credential exposure | Node tokens are never serialized in Node responses (`json:"-"`); admin token only in headers; session cookies HttpOnly; passwords hashed; team/admin account files 0600. |
| Management-token/API-token misuse | Management token/API token minimum permissions; `authOwner`, `authSelf` and `authOperator` levels; owner-only routes refuse API tokens. |
| Exposed to the Internet by mistake | Loopback default; non-loopback plaintext refuses to start unless TLS or explicit `-allow-insecure`; rate-limited login/admin/readonly failures; security headers. |
| Update/install poisoning | Release `.sig` verification (server binaries only) via `rollsign` and `rollcall-server-upgrade.sh`; one-command installer verifies SHA-256/ELF/`-version` but **not** Ed25519; `.prev` rollback; no remote server upgrade. |
| Data corruption/exfiltration | Atomic snapshots with fsync + rename; quarantine of corrupt/newer snapshots; single-instance lock; public pages use opaque handles and strict field/visibility filters; backup encryption with authenticated GCM; audit redaction. |
| Third-party extensions | Notify plugins and theme packs are trusted local/admin-level code, explicitly opt-in; theme packs cannot elevate beyond the public page’s same-origin access, which is why installing a theme equals admin trust. |
| Supply chain | Default build has no third-party runtime dependencies; CodeQL, OpenSSF Scorecard and CycloneDX SBOM workflows added in v1.81.0 (SBOM is a workflow artifact, not a Release asset); SQLite-only dependencies are isolated to the optional variant. |

The full boundary statement and reporting process are in [SECURITY.md](../../SECURITY.md) and the English [security.md](security.md). Report vulnerabilities through GitHub Security Advisories, not public issues.

---

## 15. Read-only MCP

MCP exposes **11 read-only tools** — `get_overview`, `list_nodes`, `get_node`, `get_node_series`, `list_services`, `list_alerts`, `list_assets`, `get_overview_trend`, `list_rules`, `list_renewals`, `get_compare` — each mapped to an `authReadonly` GET endpoint. There are no write tools and no Agent command channel.

| Transport | Entry point | Notes |
|---|---|---|
| Local stdio | `rollcall-mcp` | Newline-delimited JSON-RPC 2.0; configure `ROLLCALL_URL` / `ROLLCALL_TOKEN` or `-url` / `-token`; does not require HTTP MCP to be enabled; stdout is the protocol channel, logs go to stderr. Use a read-scope `rct_` token. |
| Optional remote HTTP | `POST /mcp` | MCP Streamable HTTP, stateless JSON by default; v1.79.0+, off by default; v1.81.0 adds configurable rate limit, CORS allowlist and an optional SSE/session compatibility subset. |

HTTP is enabled with `-mcp-http` / `ROLLCALL_MCP_HTTP=true` / config `mcp-http = true` (flag > env > config > default). When disabled, `/mcp` returns **404** for every method and credential and sends no CORS headers. When enabled, startup logs the active rate limit, SSE and CORS mode. Only `Authorization: Bearer rct_...` tokens with the `read` scope and **no** `admin` scope are accepted; management tokens, panel sessions, Basic credentials and no credentials get 401. `/mcp` itself applies no path allowlist, but every tool call uses the same token through in-process REST against real `/api/*` routes, so the token’s `paths`, scope, IP allowlist and audit still apply; a denied tool returns a tool error (`isError`), not a bypass.

Client examples:

```bash
claude mcp add --transport http rollcall https://monitor.example.com/mcp \
  --header "Authorization: Bearer $ROLLCALL_READ_TOKEN"
```

```json
{
  "mcpServers": {
    "rollcall": {
      "type": "http",
      "url": "https://monitor.example.com/mcp",
      "headers": { "Authorization": "Bearer rct_..." }
    }
  }
}
```

```json
{
  "mcpServers": {
    "rollcall": {
      "command": "/path/to/rollcall-mcp",
      "env": { "ROLLCALL_URL": "http://127.0.0.1:19080", "ROLLCALL_TOKEN": "rct_..." }
    }
  }
}
```

**Protocol semantics (default JSON mode):**

- Each `POST /mcp` accepts a **single** JSON-RPC 2.0 message; batch arrays, empty bodies and invalid JSON return 400 with a JSON-RPC `-32700` error. Requests with an `id` return `application/json`; notifications (no `id`) return 202 with an empty body. Tool failures return HTTP 200 with `result.isError=true`; unknown tools return `-32602`; unknown methods return `-32601`. Body limit 1 MiB (413). `Content-Type` is not enforced. `initialize` echoes the client’s requested `protocolVersion` (default `2025-06-18`), advertises `tools` capability and `serverInfo` `rollcall-mcp`.
- Default methods: only `POST`; other methods return 405 with `Allow: POST` before authentication. Error responses are `application/json` with `{"error":"…"}` and `Cache-Control: no-store`; a disabled endpoint returns a plain NotFound 404. `GET /mcp` and `DELETE /mcp` become available only with `-mcp-sse`; `OPTIONS` only with CORS and `-mcp-http`. This remains an off-by-default read-only endpoint.
- **MCP security switches (v1.81.0):** `-mcp-rate-limit` (env `ROLLCALL_MCP_RATE_LIMIT`, config `mcp-rate-limit`; default **120**, range 0–10000, `0` disables with a startup warning). It is a per-token fixed 1-minute window applied after authentication and before session validation; it counts every authenticated request including GET/DELETE and SSE session calls, and returns **429** with `Retry-After` (1–60 s). State is in-memory and single-instance (restart clears it; up to 4,096 token keys). Invalid values fail startup. `-mcp-cors-origins` (env `ROLLCALL_MCP_CORS_ORIGINS`; comma-separated exact origins, max 20, normalised; scheme/host/port only, no wildcards, paths, query, fragment or credentials; invalid values fail startup) enables CORS: `OPTIONS /mcp` preflight requires no Bearer, returns 204 with `Access-Control-Allow-Origin` echoing the normalised allowed origin, `Allow-Methods` (`POST` plus SSE methods plus `OPTIONS`), fixed `Allow-Headers: Authorization, Content-Type, Mcp-Session-Id, Mcp-Protocol-Version, Accept`, `Max-Age: 600`; missing/invalid/disallowed origins get 403 with no allow headers. Actual requests receive ACAO only for allowed origins; there is no `Allow-Credentials` and no `*`; all `/mcp` responses carry `Vary: Origin` when CORS is configured. Without CORS, OPTIONS stays 405 and no CORS headers are sent. `-mcp-sse` (env `ROLLCALL_MCP_SSE`; requires `-mcp-http`; without it a warning is logged and `/mcp` remains 404) enables the compatibility subset below. All three are also config-file keys and are counted among the server’s 40 flags / 27 environment variables.
- **SSE/session compatibility subset (v1.81.0):** when enabled, a POST whose `Accept` explicitly includes `text/event-stream` receives one `event: message` + `data: <JSON-RPC response>` SSE frame (plain JSON requests stay stateless and unchanged). An SSE `initialize` (and only initialize) creates an in-memory session: a 64-hex `Mcp-Session-Id` is returned and echoed on subsequent requests; sessions are bound to the token, idle-expire after 30 minutes (each successful use renews), and the table evicts least-recently-used entries above 1,024. `GET /mcp` with a valid session opens a keepalive-only stream (`: connected`, then `: keepalive` every 15 s; up to 256 concurrent streams, 503 when full; the stream ends when the session is invalidated). `DELETE /mcp` with a valid session ends it and returns 204. GET/DELETE without a session → 400; unknown/expired session → 404; a session belonging to another token → 403 without deleting it. `initialize` without `Accept: text/event-stream` does not create a session, and an SSE POST without a session remains allowed for stateless requests. There are **no** server-initiated JSON-RPC requests, no `Last-Event-ID` replay, no batching and no resumable streams. SSE CORS responses also expose `Mcp-Session-Id`. `-mcp-sse` without `-mcp-http` does not enable anything.
- **Audit:** a `tools/call` with an `id` records `mcp.call` (actor = token name, role `api-token`, IP, `POST /mcp`, HTTP status, detail = tool name only, ≤ 64 chars; no arguments, token or response body; `isError` is recorded too). Notifications, `initialize` and `tools/list` do not create `mcp.call`; the real internal REST reads still record `api.read` with 5-minute dedupe; `/mcp` itself is not counted as `api.read` by the MCP layer. Tool calls denied by a token path allowlist return `isError` and do not increment the caller IP’s read failure limiter; likewise, a successful internal read does not reset external failure counts.

**Boundaries:** read-only does not mean data stays on your network — a read token holder can retrieve whatever the token allows. Use least-privilege tokens (`read` + `paths` + `ipAllowlist`), HTTPS, network controls and token hygiene. Do not create admin-scope tokens for MCP (they are rejected with 401). SSE/session and CORS are opt-in compatibility features, not a full MCP transport implementation; the rate limiter is per-instance and in-memory. Never expose `/mcp` over plaintext to untrusted networks.

---

## 16. HTTP API, CLI and configuration reference

### 16.1 Authentication levels and route table

All routes are registered with an explicit auth level in `internal/web/routes*.go`; the server validates the table at startup (no missing handler, duplicate pattern or missing level). Levels: `public`, `login` (login/SSO endpoints), `node-token` (`/api/report`), `readonly`, `operator` (alert ACK, silences, notification retry, maintenance, incidents), `admin` (management writes, exports, tokens, backups, webhooks, heartbeats, themes, GitOps, audit), `owner` (account security, team, custom roles, OIDC/SAML), `self` (own TOTP/passkeys; panel session + same-origin only), `metrics` (`/metrics`) and `mcp` (`/mcp`). Read-only sessions, role sessions, admin tokens, scoped API tokens and panel Basic credentials are accepted according to the route’s level and the credential’s scope. Session-authenticated writes need `X-Requested-With: XMLHttpRequest`; API tokens use `Authorization: Bearer`; automation normally uses `X-Admin-Token`. Agent reports use `X-Node-Token`; vantage workers use `X-Vantage-Token`.

**v1.81.0 route count: 162** (including `/metrics` and the static fallback), **9 more than v1.80.0**: three `/api/admin/gitops/*` endpoints, `GET /api/admin/audit/export`, `GET /agent/install.ps1` and four SLA endpoints (`/api/sla`, `/api/sla.csv`, `/api/sla.html`, `/api/v1/sla`).

### 16.2 v1 API, legacy routes and OpenAPI

`/api/v1/*` offers paginated read-only endpoints with a uniform envelope `{items,total,limit,offset,hasMore}`. `total` is the filtered match count; `hasMore` is `offset + len(items) < total`; `limit` defaults to 20, is capped at 200 (clamped, not an error); negative offset becomes 0; an out-of-range offset returns an empty page with the real total. Sorting is stable (ID tie-breakers where needed). `q` filtering happens before pagination. Legacy endpoints (`/api/alerts`, `/api/nodes`, `/api/admin/notify/jobs`, `/api/admin/audit`, etc.) keep their old shapes and “latest N” semantics for compatibility; v1 and legacy share data constructors.

OpenAPI 3.0.3 is published publicly at `/api/v1/openapi.json` and is tested bidirectionally against the route table (18 paths): `/api/v1/alerts`, `/api/v1/alerts/archive`, `/api/v1/nodes`, `/api/v1/services`, `/api/v1/rules`, `/api/v1/overview`, `/api/v1/overview/trend`, `/api/v1/live`, `/api/v1/assets`, `/api/v1/renewals`, `/api/v1/compare`, `/api/v1/services/compare`, `/api/v1/nodes/{id}`, `/api/v1/nodes/{id}/series`, `/api/v1/admin/audit`, `/api/v1/admin/notify/jobs`, `/api/v1/sla`, `/api/v1/openapi.json`. Parameters and more detail are in the [Chinese manual §12](../manual.md#十二http-apiv1-分页约定). The v1 surface covers all read-only dashboard endpoints plus the SLA JSON report; management writes remain under `/api/admin/*`, and GitOps/SLA exports plus the Windows installer route are not part of v1/OpenAPI.

Key read-only legacy endpoints: `/api/overview`, `/api/overview/trend?range=24h|7d`, `/api/live`, `/api/nodes`, `/api/nodes/{id}`, `/api/nodes/{id}/series?range=1h|6h|24h|7d|30d|365d`, `/api/services`, `/api/services/compare`, `/api/alerts`, `/api/rules`, `/api/assets`, `/api/renewals`, `/api/compare`. `/api/stream` is an admin-level SSE stream (change pings plus 25 s heartbeat); `/api/export/*` provides CSV exports. Public endpoints: `/healthz` (liveness), `/readyz` (storage loaded, data directory writable, snapshot not failing), `/api/status*`, `/api/theme`, `/status*`, `/monitor*`, `/badge.svg`, `/badge.json`, `/status/feed.xml`, `/themes/<name>/...`, `/agent/install.sh`, `/agent/install.ps1`, `/agent/download`, `/agent/download.sha256`, `/agent/tls-pin`, and the static public assets. `GET /metrics` exposes Prometheus metrics and requires the admin token or panel credentials. `/api/admin/*` is the management surface (nodes, services, settings, rules, silences, users, roles, SSO, tokens, backups, status pages, heartbeats, webhooks, vantages, maintenance, incidents, audit, storage, theme packs, update check, report security, GitOps, agent upgrades).

Other v1.81 additions beyond GitOps and SLA: `GET /api/admin/audit/export`; the public `GET /agent/install.ps1` script; the Windows variants `/agent/download?os=windows&arch=amd64` and `/agent/download.sha256?os=windows&arch=amd64`; and `GET /api/admin/nodes/{id}/install-command` now also accepting `os=windows` (alongside `linux`) and returning `{os, command}` (the Windows command is also returned as `windowsCommand` by node import). Without `-agent-dir`, download endpoints return 404. `/agent/tls-pin` returns the server certificate SHA-256 when TLS is enabled and 404 otherwise. Existing endpoints such as `POST /api/admin/nodes/{id}/rotate-token`, `POST /api/admin/nodes/{id}/traffic-adjust`, `POST /api/admin/services/{id}/test` and `POST /api/admin/alerts/{id}/ack` remain unchanged.

### 16.3 Server flags (40) and environment variables (27)

Every long-lived flag can be set via `ROLLCALL_*` where shown. Precedence: **explicit flag > environment variable > config file > default**. Running `rollcall-server -h` always reflects the current binary.

| Flag | Env | Default | Notes |
|---|---|---|---|
| `-addr` | `ROLLCALL_ADDR` | `127.0.0.1:19080` | Non-loopback requires TLS or `-allow-insecure` |
| `-data` | `ROLLCALL_DATA` | `./data` | Data directory |
| `-demo` | — | false | Temporary demo instance (15 seeded nodes, fixed viewer account) |
| `-probe-interval` | — | `10s` | Probe scheduler granularity (emitted probes keep each service’s interval) |
| `-admin-token` | — | — | Management token; empty reads/generates `data/admin.token` |
| `-admin-user` | `ROLLCALL_ADMIN_USER` | `admin` | Initial owner username |
| `-admin-email` | `ROLLCALL_ADMIN_EMAIL` | — | Optional owner email |
| `-admin-password` | `ROLLCALL_ADMIN_PASSWORD` | — | Initial/reset password, ≥ 12 chars |
| `-reset-admin-password` | — | false | One-shot reset using `-admin-password`/env; invalidates old sessions |
| `-auth` | — | — | Legacy Basic Auth `user:password` (panel UI uses account login; empty = off) |
| `-panel-link` | `ROLLCALL_PANEL_LINK` | — | External base URL for alert links and install commands |
| `-timezone` | `ROLLCALL_TIMEZONE` | system TZ | IANA name, e.g. `Asia/Shanghai`; drives reports, quiet hours, expiry reminders, Cron |
| `-tls-cert` / `-tls-key` | `ROLLCALL_TLS_CERT` / `ROLLCALL_TLS_KEY` | — | Both required to enable built-in HTTPS |
| `-allow-public` | — | false | Deprecated; no effect on startup |
| `-allow-insecure` | `ROLLCALL_ALLOW_INSECURE` | false | Allow plaintext HTTP on non-loopback (not recommended) |
| `-allow-private-probes` | `ROLLCALL_ALLOW_PRIVATE_PROBES` | false | Allow private/loopback/link-local probe targets |
| `-insecure-probe-tls` | `ROLLCALL_INSECURE_PROBE_TLS` | false | Skip probe TLS verification (self-signed targets only) |
| `-allow-private-notify` | `ROLLCALL_ALLOW_PRIVATE_NOTIFY` | false | Allow private targets for notifications, event webhooks, OIDC/SAML providers |
| `-allow-private-offsite` | `ROLLCALL_ALLOW_PRIVATE_OFFSITE` | false | Allow private targets for WebDAV/S3 offsite backups |
| `-update-check` | `ROLLCALL_UPDATE_CHECK` | false | Query GitHub Releases for a version hint only; no auto-upgrade; default off |
| `-mcp-http` | `ROLLCALL_MCP_HTTP` | false | Enable read-only MCP at `POST /mcp` |
| `-mcp-rate-limit` | `ROLLCALL_MCP_RATE_LIMIT` | `120` | Per-token MCP calls/minute, 0–10000; 0 disables with warning; invalid → startup failure |
| `-mcp-cors-origins` | `ROLLCALL_MCP_CORS_ORIGINS` | empty | Exact origin allowlist, comma-separated, max 20; no wildcard/path/credentials; invalid → startup failure |
| `-mcp-sse` | `ROLLCALL_MCP_SSE` | false | Enable SSE/session compatibility subset; requires `-mcp-http` |
| `-agent-dir` | `ROLLCALL_AGENT_DIR` | — | Directory containing Agent binaries for one-line install/download |
| `-backup-dir` | `ROLLCALL_BACKUP_DIR` | `<data>/backups` | Auto-backup directory (enabled only with a backup password) |
| `-backup-interval` | `ROLLCALL_BACKUP_INTERVAL` | `24h` | 1m–30d |
| `-backup-keep` | `ROLLCALL_BACKUP_KEEP` | `14` | 1–365 |
| `-backup-password-file` | `ROLLCALL_BACKUP_PASSWORD`* | — | 0600 password file; env-only alternative `ROLLCALL_BACKUP_PASSWORD` (≥ 8 chars) |
| `-notify-plugins` | — | — | Local notification plugin directory; explicitly opts into executing local plugins |
| `-trusted-proxies` | `ROLLCALL_TRUSTED_PROXIES` | loopback only | Comma-separated proxy CIDRs for client IPs and Secure cookies |
| `-save-interval` | — | `60s` | State snapshot interval, 10s–1h |
| `-history-1m-retention` | — | `7d` | 1-minute aggregate retention (must be ordered/multiples) |
| `-history-5m-retention` | — | `30d` | 5-minute aggregate retention |
| `-history-1h-retention` | — | `365d` | 1-hour aggregate retention |
| `-cny-rate` | — | `7.2` | CNY→USD rate, 0–1000 |
| `-config` | `ROLLCALL_CONFIG` | — | TOML-subset config file |
| `-sqlite` | `ROLLCALL_SQLITE` | — | SQLite database path; only in `-tags sqlite` builds |
| `-version` | — | false | Print version and exit |

\* `ROLLCALL_BACKUP_PASSWORD` is an environment-only setting; there is no `-backup-password` flag. The other 26 environment variables map to the flags shown. `ROLLCALL_ADMIN_*` are read when creating/resetting the owner. `-h` lists all 40 flags.

### 16.4 Config file

`-config <path>` / `ROLLCALL_CONFIG` reads a flat TOML-subset file: `key = value` lines using flag names, quoted strings, `true`/`false`, numbers and `#` comments. Sections, arrays, inline tables and multiline strings are rejected; unknown keys, duplicate keys and malformed values fail startup. One-shot flags (`config`, `demo`, `version`, `reset-admin-password`) are forbidden inside the file. A flag explicitly set on the command line is never overwritten; an environment variable explicitly set also wins over the file. See [`deploy/rollcall.env.example`](../../deploy/rollcall.env.example) and [`deploy/rollcall.toml.example`](../../deploy/rollcall.toml.example):

```toml
addr = "127.0.0.1:19080"
data = "/var/lib/rollcall"
timezone = "Asia/Shanghai"
trusted-proxies = "127.0.0.1/32"
backup-dir = "/var/lib/rollcall/backups"
backup-interval = "24h"
backup-keep = 14
mcp-http = true
mcp-rate-limit = 60
mcp-sse = false
```

### 16.5 Command-line tools

| Binary | Role and main flags/commands |
|---|---|
| `rollcall-server` | Control plane. Runs with the flags above. |
| `rollcall-agent` | Read-only collector/reporter: `-config`, `-once`, `-allow-insecure`, `-rollback`, `-update-now`, `-log-file`, `-version`. (No self-update on macOS/FreeBSD; no listening ports.) |
| `rollcall-mcp` | Local stdio MCP client: `-url` / `-token` or `ROLLCALL_URL` / `ROLLCALL_TOKEN`; stdout is protocol, logs on stderr. |
| `rollcall-vantage` | Optional multi-vantage worker: `-server`, `-token`, `-interval` (10–3600 s, default 60), `-insecure`, `-allow-private`, `-version`. It pulls enabled services from `/api/vantage/targets` and posts results to `/api/vantage/report`; it does not reuse the Agent report channel and takes no management commands. |
| `rollcall-theme` | Theme pack CLI: `init`, `validate`, `list`, `search`, `install`, `version`, `help`. |
| `rollsign` | Ed25519 signing: `keygen`, `pubkey`, `sign` (Agent update manifest; `-asset platform=file`), `sign-release`, `verify-release`. Keep private keys off monitored nodes. |

Only `rollcall-server` listens on a port; the Agent and helper tools are outbound-only or local CLI utilities.

---

## 17. Capacity and performance

The numbers below are **historical steady-state measurements** from the repository’s `bench/bench_steady.py` (Windows 11 development machine and Ubuntu 22.04 VPS, single instance, loopback). They were taken with the 24 h raw ring full (2,880 points/node), which is the honest steady state; the table predates later fields such as PSI, fans/ZFS, container lifecycle state and service SLA summaries. Treat them as order-of-magnitude planning data and rerun the benchmark on your version and data before sizing.

| Platform | Nodes | `state.json` | RSS | CPU cores | `/api/nodes` p50/p95 | `/api/status` p50/p95 | Snapshot |
|---|---|---|---|---|---|---|---|
| Linux VPS (shared vCPU) | 20 | 3.3 MB | 195 MB | 0.031 | 6.2 / 8.4 ms | 6.6 / 10.3 ms | 307 ms |
| Linux VPS | 40 | 6.7 MB | 361 MB | 0.050 | 11.5 / 17.3 ms | 11.1 / 14.9 ms | 662 ms |
| Windows 11 dev | 20 | 3.3 MB | 143 MB | 0.011 | 12.9 / 21.3 ms | 14.9 / 24.7 ms | 111 ms |
| Windows 11 dev | 40 | 6.7 MB | 287 MB | 0.028 | 14.8 / 24.0 ms | 15.3 / 28.9 ms | 229 ms |
| Windows 11 dev | 100 | 16.7 MB | 1252 MB | 0.043 | 24.0 / 33.2 ms | 21.9 / 34.5 ms | 583 ms |

Planning guidance: ~5–9 MB RSS per node at steady state; **40 nodes: 1 vCPU / 1.5–2 GB RAM / 5 GB disk**; under 10 nodes can start at 512 MB; 100 nodes ≥ 2 GB (4 GB safer). An empty ring underestimates memory by up to an order of magnitude; the snapshot is the only significant periodic CPU cost (single-threaded copy/marshal), and writes stall briefly during the deep copy. The 1m/5m/1h aggregate tiers at 40 nodes and full retention cost roughly 70 MB. Series are sharded into `series/<id>.json.gz` plus append-only `.log` files, with the main snapshot reduced to a few KB; the older 247 ms shard-rewrite figure is not the current append-log cost. Use `GOMEMLIMIT` to trade some snapshot CPU for lower steady memory. Raw 30 s retention is fixed at 24 h. The benchmark commands:

```bash
go build -o /tmp/rollcall-bench ./cmd/server
python3 bench/bench_steady.py --binary /tmp/rollcall-bench --nodes 20 40 100 --settle 75
python3 bench/bench_capacity.py --binary /tmp/rollcall-bench --nodes 40 100 200
```

`bench_capacity.py` uses short high-frequency reporting to test throughput/latency (ring not full); `bench_steady.py` pre-fills the ring to test memory/snapshot cost. They answer different questions. Service SLA summaries add a small per-service map (400 days × 24 hourly counters) per snapshot; container lifecycle adds at most 50 events/node (global cap 2,000). The full historical methodology and data are in the [Chinese manual §10](../manual.md#十容量基线).

---

## 18. Known limitations and explicit non-goals

1. **Single process, single instance.** There is no horizontal scaling, replication or per-tenant data plane; multi-tenant data planes are explicitly not planned. Identity supports an owner plus up to 50 team members and SSO, but all data is one fleet. Long-term archival or multi-instance aggregation needs an external TSDB. The data directory is protected by an instance lock.
2. **Read-only boundary.** No WebSSH, remote commands, file manager, scheduled tasks on nodes, or remote-triggered upgrades. The Agent does not listen and cannot execute commands. The server does not self-update remotely. These are design choices, not gaps.
3. **Probe scope.** Probes are availability/health checks, not a script engine or browser: no JS execution, screenshots, browser automation, YAML-only config or arbitrary HTTP scripting. Multi-step is HTTP-only (≤ 10 steps, 30 s total, 10 s per step, no loops/conditions beyond `alwaysRun`), and assertions are the fixed set in §7.2 with RE2 regex. `HEAD` cannot assert or extract response bodies. SNMP is v2c single-OID Get only; domain expiry is RDAP-only (some ccTLDs lack RDAP); NTP is SNTP; ICMP requires kernel permission for datagram sockets or raw fallback. DNS assertions are limited to the listed record types.
4. **Container coverage.** Docker on Linux cgroup v2 only (no Podman, containerd-direct or Kubernetes); at most 12 containers by memory in the snapshot; no container history curves; lifecycle events are limited to 50/node and 2,000 total and have a 15-minute alert window. All-stopped/empty-list reports are treated as baseline resets, not mass disappearance; missing-container attribution is deliberately conservative when > 12 containers run. Old Agents cannot report container restarts or use the new missing logic (OOM and host reboot still work). Container events are never exposed on public pages and are not part of the encrypted configuration backup (they live in the data snapshot).
5. **Sensors.** Fans and ZFS are Linux-only, read from hwmon/procfs/sysfs/statfs with no external commands. Fans are display-only (no alert metric), up to 12, positive RPM only; ZFS lists up to 16 pools with recognised states, and capacity is one representative mounted dataset (`statfs`), not a sum; unmounted pools show health without capacity. There are no fan/ZFS alert metrics. ZFS health does not replace a real storage monitoring stack.
6. **Platform differences.** Windows lacks CPU temperature, fans, ZFS and PSI; swap is approximated by commit charge and load is CPU%×cores; disk I/O and ATA SMART need elevation. macOS/FreeBSD collect core metrics only. PSI needs kernel ≥ 4.20 and `CONFIG_PSI`.
7. **Windows Agent is SYSTEM and not release-signed.** The one-line installer registers a SYSTEM scheduled task and handles the install directory fail-closed: an existing directory is never taken over or repaired (it must already have a trusted owner, a protected DACL allowing only trusted principals, only Rollcall-managed files, no subdirectories/reparse points, and trusted owners/ACLs on every managed file; otherwise exit 2 with rename/delete guidance); a missing directory is created without `-Force` and hardened non-recursively with `takeown /A` + protected ACL (SYSTEM/Administrators) before secrets are written. All recursive `/T` ACL operations are removed; junctions/symlinks are rejected and never followed. Pre-seeded `.prev`/update residue is cleaned on a fresh install; `.prev` is regenerated only from an existing exe, so a fresh install has no `.prev` until an upgrade/self-update. `-NoStart` skips directory trust validation, takeover, ACL hardening and task/start and is a drill only. Real Administrator-mode new-directory creation/ACL/scheduled-task/boot auto-start validation is still pending (see §5.2 and release checklist §5.6); treat local write access to that directory as admin-equivalent. The release `.exe` has no release signature (same as other Agents); self-update trust comes from the update public key configured locally. macOS/FreeBSD have no self-update/`-rollback`; enabling `update` there fails at startup. The Windows installer registers a Task Scheduler task, not a Windows service.
8. **Installer limits.** `deploy/rollcall-install.sh` is Linux + systemd only, does not verify Ed25519 release signatures, and refuses to migrate legacy layouts automatically. Panel sub-path deployment is unsupported. Mount at a domain root. The Docker image is Linux only.
9. **MCP limits.** HTTP MCP is off by default. It is read-only and never has write tools. Default mode is stateless single JSON-RPC; batching is rejected. SSE/session support is an optional compatibility subset (no server-initiated requests, no replay/resume, keepalive-only GET stream). CORS is an exact-origin allowlist (max 20, no wildcards/credentials). Rate limiting is per token per minute, in-memory, single-instance, and can be disabled. Read-only does not mean the data stays on your network. Audit export is not a SIEM; it exports retained audit records only.
10. **SLA limits.** UTC only; monthly/quarterly only; node granularity is 1 hour; service samples start at v1.81.0 and are retained for 400 days; node 1h history defaults to 365 days; service downtime and coverage are estimates based on the current interval; maintenance deductions are interval-intersection based and the same window is counted once in node and service rows. No public SLA page, no automatic archival, no native PDF generation (print the HTML); `/api/v1/sla` is in OpenAPI, but the CSV/HTML exports are legacy routes. Overlapping maintenance is unioned; recurring windows follow server-local calendar with UTC period boundaries.
11. **GitOps limits.** JSON only; full-resource declarations; nodes metadata only (no create/delete); prune is opt-in and never deletes nodes or the main status page; secret fields must be `""`, `${KEEP}` or `env:` references (literal URLs without userinfo are allowed); apply requires a full valid document and is not a merge; writes are not in v1/OpenAPI. A save failure after in-memory apply is reported explicitly (`applied:true`, `saved:false`).
12. **Themes/plugins are trusted code.** Theme packs run same-origin on the public page; notify plugins execute local programs as the server user. Both are admin-level capabilities and should only come from audited sources. The gallery is a curated set of 5 embedded themes, not a hosted marketplace or review/submission platform. Theme files are not in encrypted backups.
13. **Backups and retention.** Encrypted backups exclude the raw 24 h ring, themes, alert records, notification queue, audit log, account credentials, admin token, API tokens, `session.key`, container lifecycle baselines/events and per-service SLA summaries; those require full-directory backups. Restoring an encrypted configuration backup clears lifecycle state (the next report rebuilds the baseline), keeps service SLA only for services that still exist (removed services lose theirs; no ID-reuse inheritance), restores node aggregate history from `HistoryGz`, and never backfills service SLA. Alert history archives and audit are separate files. Automatic backups require a password that is not stored; losing it makes backups unrecoverable. Remote restore accepts ≤ 32 MiB. The audit log retains 90 days / 50,000 records.
14. **External dependencies and data.** Domain expiry depends on RDAP (via rdap.org by default); `-update-check` queries GitHub Releases only when enabled and only hints; outbound calls use netguard policies and may require explicit private-network opt-ins. The default build has no third-party runtime dependencies; the SQLite variant is optional and larger.
15. **Explicit non-goals.** Web terminal/command execution/file management; Kubernetes/logs/traces/APM/full-stack observability; a 90+ channel notification catalogue; dozens of UI languages (Chinese and English are supported); a JS/browser probe engine; multi-tenant isolated data planes; remote server self-update; PDF generation on the server; arbitrary shell/plugins invoked by probes. Use dedicated tools where those matter.

---

## 19. Development and verification

Requirements: **Go 1.27+** (`go.mod` pins 1.27.5; old toolchains may attempt a toolchain download and fail offline), git, make and curl for full release builds. `go test -race` needs gcc/CGO; ordinary builds do not. Windows tests skip a few POSIX permission-bit tests.

```bash
go build -o rollcall-server ./cmd/server
go build -o rollcall-agent ./cmd/agent
make test                         # go test ./...
make vet                          # go vet ./...
make linux                        # 32 release binaries + SHA256SUMS
go test -tags sqlite ./internal/store/
sh tools/install-test.sh          # offline installer tests (stubbed root/systemd/network)
node tools/frontend-unit.mjs      # front-end unit/guard tests
npm run lint:js
```

New in v1.81.0 test coverage includes assertion v2/multi-step (`internal/probe/assertions_test.go`, `steps_test.go`, `internal/web/service_assertions_test.go`), container lifecycle (`internal/store/container_lifecycle_test.go`, `internal/alert/container_lifecycle_test.go`, `internal/web/container_lifecycle_test.go`), sensors (`internal/collect/sensors*_test.go`, `internal/web/sensors_test.go`), MCP security/SSE/CORS (`internal/web/mcp_security_test.go`), audit export (`internal/web/audit_export_test.go`), theme gallery (`internal/web/theme_gallery_test.go`, frontend wiring tests), Windows install/self-update (`internal/web/agent_install_ps_test.go`, `internal/selfupdate/*_windows_test.go`, `cmd/agent/update_e2e_windows_test.go`), SLA (`internal/web/sla_test.go`), GitOps (`internal/web/gitops_test.go`), and route/permission assertions. Real Windows update/rollback E2E is opt-in:

```powershell
$env:ROLLCALL_UPDATE_E2E='1'; go test ./cmd/agent -run TestWindowsUpdate -v
```

Repository tools include `tools/audit-headers.mjs` (online security headers/TLS), `tools/health-check.mjs` (availability, clock skew, freshness), `tools/check-contrast.mjs` (WCAG contrast), `tools/ui-check.mjs` and `tools/install-test.sh`; `bench/` holds the capacity scripts. v1.81.0 adds CI security workflows: **CodeQL** (Go and JS/TS on push/PR/weekly), **OpenSSF Scorecard** (weekly/push, non-blocking SARIF) and **CycloneDX SBOM** (tag/manual artifact; it does not alter the 41-asset Release or the signature set). The `release-checklist` and `operations` guides cover the release and production validation procedure.

---

## 20. Documentation, changelog and community

| Document | Contents |
|---|---|
| [English docs index](README.md) | This English documentation set and language switching |
| [README_EN.md](../../README_EN.md) | English quick start, positioning, comparison, security and configuration summary |
| [docs/manual.md](../manual.md) | Complete Chinese feature manual (the most exhaustive UI/field/version reference) |
| [docs/en/operations.md](operations.md) · [docs/operations.md](../operations.md) | Deployment layouts, upgrade/rollback, backup/restore, tokens, migration, troubleshooting |
| [docs/en/security.md](security.md) · [SECURITY.md](../../SECURITY.md) | Security model, verification, vulnerability reporting |
| [docs/en/architecture.md](architecture.md) · [docs/architecture.md](../architecture.md) | Process boundaries, data flow, storage, routes/auth levels, tests |
| [docs/en/release-checklist.md](release-checklist.md) · [docs/release-checklist.md](../release-checklist.md) | Release gate checklist and validation |
| [docs/themes.md](../themes.md) | Theme pack specification, tokens and `rollcall-theme` CLI |
| [ROADMAP.md](../../ROADMAP.md) · [CHANGELOG.md](../../CHANGELOG.md) | Direction/decision gates and per-release changes plus validation records |
| [CONTRIBUTING.md](../../CONTRIBUTING.md) · [CODE_OF_CONDUCT.md](../../CODE_OF_CONDUCT.md) | Contribution rules and community standards |

Docs site: <https://motao123.github.io/rollcall/en/> · API reference: <https://motao123.github.io/rollcall/api.html> · Live demo: <https://demo.163.227.192.54.nip.io/monitor>. Usage questions and ideas belong in GitHub Discussions; security issues go through GitHub Security Advisories. If this project helps, a Star, a share, or a note in Discussions is appreciated.
