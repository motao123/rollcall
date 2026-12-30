# Rollcall Operations Manual (v1.81.0)

This manual is for operators of a deployed Rollcall instance. It covers installation layouts, upgrades and rollback, Agent deployment (including Windows), data layout, backup and restore, accounts and tokens, audit and audit export, the optional read-only MCP endpoint, alerts/maintenance/SLA, the official theme gallery, declarative configuration (GitOps), troubleshooting, capacity, and security self-checks.

It is written for **v1.81.0**. Version strings in commands use `v1.81.0` as the example; substitute the release you are installing. Commands use the one-command layout (`/var/lib/rollcall`) unless noted; on the legacy manual layout, replace it with `/opt/rollcall/data`. The companion documents are the [English feature manual](manual.md), [security notes](security.md), [architecture](architecture.md), and [release checklist](release-checklist.md). The Chinese reference manuals remain in [`docs/manual.md`](../manual.md) and [`docs/operations.md`](../operations.md).

> **Do not mix the two server layouts.** The one-command installer (`deploy/rollcall-install.sh`, Linux + systemd) and the legacy manual layout (`/opt/rollcall/data` + `/etc/rollcall/server.env`) are distinct. The installer creates and manages only the new layout and deliberately refuses to take over an old one.

## What is new for operators in v1.81.0

| Area | Operational change | Where |
|---|---|---|
| Probe assertions / multi-step | Assertions v2 and HTTP-only multi-step flows are configured per service; new validation limits and SSRF checks. No server-side enablement step. | §7, [manual §7](manual.md#7-service-probes) |
| Container lifecycle alerts | Four new alert metrics and four default rules, seeded automatically; requires a new Linux Agent and server-first upgrade order; 15-minute alert window. | §7.2 |
| Sensors (fans, ZFS) | Linux Agents report hwmon fans and ZFS pool health/capacity; display only, no alert metrics. Server-first upgrade order. | §7.3 |
| MCP security | New `-mcp-rate-limit`, `-mcp-cors-origins`, `-mcp-sse` flags/env/config keys; optional in-memory sessions; new `GET /api/admin/audit/export`. | §6, §5.4 |
| Audit export | CSV/JSONL export of the retained audit log; admin-only; writes an `audit.export` record. | §5.4 |
| Official theme gallery | Five built-in official themes, offline install and style-only preview; still no hosted marketplace. | §8 |
| Windows Agent | One-line PowerShell join (`/agent/install.ps1`); signed self-update and rollback (helper-restarted); still unsigned for release and amd64-only. | §3 |
| SLA reports | Monthly/quarterly availability reports for nodes and services with maintenance deduction, CSV and printable HTML. | §7.5 |
| GitOps | JSON export, plan, and apply of nodes metadata, services, rules, and status pages, with `${KEEP}` and `env:` secrets. | §9 |
| CI security | New CodeQL, OpenSSF Scorecard, and CycloneDX SBOM workflows; Release assets remain 32 binaries + `SHA256SUMS` + 8 `.sig` = 41. | §2.6, §15 |

The current server has **40 flags**, **27 `ROLLCALL_*` environment variables**, and **162 routes** (including `/metrics` and the static fallback). `/api/v1` and its OpenAPI document cover **18 paths** (the v1 SLA JSON report was added). See [architecture §5](architecture.md) for the route and authorization matrix.

## 1. Installation and deployment layouts

### 1.1 Installation choices

**Docker (trial or containerized control plane).** The image is Linux-only (distroless, non-root), listens on `0.0.0.0:19080` inside the container, stores data in `/data`, and sets `ROLLCALL_ALLOW_INSECURE=1` because the container bridge is not the host loopback. Bind the published port to host loopback unless you terminate TLS in front of it.

```bash
docker run -d --name rollcall -p 127.0.0.1:19080:19080 -v rollcall-data:/data \
  -e ROLLCALL_ADMIN_PASSWORD='replace-with-a-12+-character-password' \
  ghcr.io/motao123/rollcall:1.81.0
```

A Compose template with a named volume, timezone, trusted proxy CIDR and TLS notes is in [`deploy/docker-compose.yml`](../../deploy/docker-compose.yml). Pin the image tag (`1.81.0`, not `latest`) for reproducible upgrades; keep the same volume. To upgrade Docker, pull the new tag and recreate the container with the same volume and environment, then check `/readyz`; to roll back, recreate it with the previous tag and the pre-upgrade volume backup. The named volume holds `state.json` (including the new `serviceSla` and `containerLifecycles` fields), credentials, themes, and backups, so snapshot the volume before any upgrade. Rolling back across a snapshot with newer data requires restoring the backup made before the upgrade.

**One-command Linux install (recommended for systemd hosts).**

```bash
curl -fsSL https://raw.githubusercontent.com/motao123/rollcall/main/deploy/rollcall-install.sh | sudo sh
# pin a release
curl -fsSL https://raw.githubusercontent.com/motao123/rollcall/main/deploy/rollcall-install.sh | sudo sh -s -- --version v1.81.0
sh deploy/rollcall-install.sh --help
```

The installer downloads the requested (or latest) Release, enforces the `SHA256SUMS` entry, ELF header, and `-version` output, creates the `rollcall` system user, installs the binary, writes `/etc/rollcall/rollcall.env` (0600; never overwritten if it exists), installs a hardened systemd unit, starts the service, and waits for `/readyz` with the expected version. On first install it generates a 48-character admin password and prints it **once** (or accepts `ROLLCALL_ADMIN_PASSWORD` of at least 12 characters at install time). `ROLLCALL_DOWNLOAD_TIMEOUT` (default 600 s) and `ROLLCALL_HEALTH_TIMEOUT` (default 30 s) tune slow links.

The installer enforces SHA-256, ELF and version, but **not** the Ed25519 release signature; use `deploy/rollcall-server-upgrade.sh` with `/etc/rollcall/release.pub` installed if you need signature-enforced upgrades, or verify `.sig` manually as in §2.1.

**Manual binaries (custom or legacy layout).**

```bash
VERSION=v1.81.0; ARCH=amd64
BASE="https://github.com/motao123/rollcall/releases/download/${VERSION}"
curl -fsSLO "$BASE/rollcall-server-linux-$ARCH" "$BASE/SHA256SUMS"
sha256sum -c --ignore-missing SHA256SUMS
sudo install -m 0755 "rollcall-server-linux-$ARCH" /opt/rollcall/rollcall-server
```

**Windows Agent** is installed with the PowerShell one-liner described in §3 (or manually with the same release `.exe`). Control-plane binaries and container images are Linux-only.

### 1.2 One-command layout (recommended)

| Item | Default location | Notes |
|---|---|---|
| Server binary | `/opt/rollcall/rollcall-server` | `root:root 0755`; previous version kept as `/opt/rollcall/rollcall-server.prev` during upgrades |
| Server data | `/var/lib/rollcall` | `rollcall:rollcall 0700`; snapshots, history, series, audit, credentials, themes, backups |
| Configuration | `/etc/rollcall/rollcall.env` | `root:root 0600`; created once, never overwritten; systemd `EnvironmentFile` |
| Initial password | `ROLLCALL_ADMIN_PASSWORD` in `/etc/rollcall/rollcall.env` | 48 characters, printed once at install; set your own ≥12 characters via the environment before first install, then clear the line after login |
| systemd unit | `/etc/systemd/system/rollcall-server.service` | runs as `rollcall`; `EnvironmentFile=/etc/rollcall/rollcall.env`; `ExecStart=/opt/rollcall/rollcall-server`; `ReadWritePaths=/var/lib/rollcall`; old unit kept as `.bak` |
| Install lock | `/run/rollcall-install.lock` | serializes installs/upgrades; stale locks are recovered by PID and process start time |
| Agent binaries (optional) | `/opt/rollcall/agent` | when `ROLLCALL_AGENT_DIR` is set; for one-line Linux and Windows installs (see §3) |

Detect the layout by inspecting `systemctl cat rollcall-server`: the one-command unit uses `EnvironmentFile=/etc/rollcall/rollcall.env` and data under `/var/lib/rollcall` (or an explicit `ROLLCALL_DATA`).

### 1.3 Legacy manual layout (still supported)

| Item | Default location | Notes |
|---|---|---|
| Server binary | `/opt/rollcall/rollcall-server` | systemd unit `rollcall-server.service` |
| Server data | `/opt/rollcall/data` | `state.json`, `history.json`, `series/`, `audit.jsonl`, `admin.token`, `admin-user.json`, `team-users.json`, `session.key`, `themes/`, `backups/`; sensitive files 0600 |
| Initial password | `/opt/rollcall/data/initial-admin-password.txt` | generated only when no initial password was supplied (0600); deleted after the first successful login |
| Configuration | `/etc/rollcall/server.env` | optional, imported via a systemd drop-in |
| Agent binary | `/usr/local/bin/rollcall-agent` | unit `rollcall-agent.service` |
| Agent configuration | `/etc/rollcall/agent.json` | `root:rollcall-agent 0640` |
| Agent distribution | `/opt/rollcall/agent` | optional; add `rollcall-agent-windows-amd64.exe` when using Windows one-line install |
| TLS material | `/etc/rollcall/tls/` | only when built-in TLS is used; production normally terminates TLS in Caddy/nginx |

**Migrating an old manual layout.** The installer refuses a machine that has only `/etc/rollcall/server.env`, or where `/opt/rollcall/data` is non-empty while `ROLLCALL_DATA` does not point to it and the new data directory is empty.

- **Option A — keep the legacy layout.** Do not run the installer; keep `/opt/rollcall/data` and `/etc/rollcall/server.env`, upgrade with `deploy/rollcall-server-upgrade.sh` or a manual binary swap.
- **Option B — zero-copy migration.** Back up the env, unit/drop-ins and data. Create `/etc/rollcall/rollcall.env` (0600) with `ROLLCALL_DATA=/opt/rollcall/data` plus the `ROLLCALL_*` equivalents of old parameters (admin, proxy/panel link, timezone, TLS, `ROLLCALL_AGENT_DIR`, private-target flags, update check). Drop `ExecStart=` overrides from old drop-ins after moving those parameters into the env file, then run `sudo sh deploy/rollcall-install.sh --version v1.81.0`. Keep `/opt/rollcall/data` in place and do not run two instances.
- **Option C — copy the data.** Stop the server, copy `/opt/rollcall/data` to `/var/lib/rollcall` (`chown -R rollcall:rollcall`, `chmod 0700`), then install fresh and keep the old directory as a fallback.

The installer never imports `server.env`, never moves `/opt/rollcall/data`, and never merges old drop-ins.

### 1.4 Data directory contents

| Path | Contents |
|---|---|
| `state.json` | Main snapshot (gzip JSON, schema 5). Configuration and live state, including **`serviceSla`** (per-service UTC hourly sample counters, 400-day retention) and **`containerLifecycles`** (per-node container baseline, last uptime, retained lifecycle events, max 50 events per node / 2,000 total) added in v1.81.0. There is **no new separate file** for either feature. |
| `history.json` | Three aggregate tiers (1m/5m/1h; current schema 4), written atomically every 5 minutes by default |
| `series/<id>.json.gz`, `series/<id>.log` | Per-node 24 h raw ring (gz base shard + append log) |
| `audit.jsonl` | Audit log (0600, append; 90-day retention, 50,000-record file cap); not in encrypted config backups |
| `alerts-archive.jsonl` (+ rotations) | Rolling archive of resolved alerts |
| `heartbeats.json`, `vantage/` | Heartbeat items/logs and vantage workers/results |
| `admin-user.json`, `team-users.json` | Owner and team credentials (hashes + TOTP/Passkey material only; 0600) |
| `session.key`, `admin.token` | Session signing key and fixed management token (0600) |
| `themes/` | Public status-page theme packs. Gallery installs write `<data>/themes/<name>/` with an atomically renamed 0700 directory and 0600 files. Not in encrypted backups. |
| `backups/`, `backup-status.json`, `backups/offsite-status.json` | Automatic encrypted backups, local/offsite status |
| `.instance.lock` | Single-instance lock; not counted as user data |

`state.json` and `history.json` are replaced atomically (temp file → fsync → rename). Copying them while the server runs yields a complete snapshot, at most one save interval old. For full coverage of credentials, audit, themes, backups, and the v1.81 snapshot fields, back up the entire data directory (§4).

> **Rollback warning for v1.81 data.** The v1.81 additions stay inside snapshot schema 5; an older server can load the snapshot but does not know `serviceSla` or `containerLifecycles`, and will drop them from the next save. Keep a pre-upgrade `state.json` (and `history.json`) and restore them if you need to roll back.

### 1.5 Capacity baseline

The following is a **historical measurement baseline** from the project's repository benchmark (`bench/bench_steady.py`, Linux VPS and Windows 11 development machine, single instance, full 24 h raw ring). It predates v1.81 fields and has **not** been re-measured for v1.81.0; treat it as planning guidance and rerun the benchmark against your build and data:

| Scale | Planning guidance | Historical measurement |
|---|---|---|
| ≤10 nodes | 1 vCPU, 512 MB RAM, 2 GB disk | — |
| ~40 nodes | 1 vCPU, 1.5–2 GB RAM, 5 GB disk | Linux VPS: ~361 MB RSS, `state.json` ~6.7 MB; Windows 11 dev: ~287 MB RSS |
| ~100 nodes | 2 vCPU, 4 GB+ RAM (4 GB safer) | Windows 11 dev: ~1,252 MB RSS, `state.json` ~16.7 MB |

Memory must be sized for the **full ring steady state**: an empty ring underestimates memory by up to an order of magnitude. Disk use is driven by `history.json`, `series/`, and backup retention. v1.81's additions are bounded: service SLA summaries are small per-service maps (up to 400 days × 24 hourly counters); container lifecycle state is at most 12 containers per node plus 50 events/node and 2,000 events globally; MCP sessions/rate buckets are capped in memory (1,024 sessions, 4,096 rate-limit keys, 256 SSE streams). The detailed historical table and methodology are in [manual §17](manual.md#17-capacity-and-performance) and the [Chinese manual §10](../manual.md#十容量基线).

The benchmark scripts (`bench/bench_steady.py` and `bench/bench_capacity.py`) and their exact invocations are documented in [manual §17](manual.md#17-capacity-and-performance); check the checked-out tree before running them. Monitor `/readyz` and the filesystem holding `<data>`; an unwritable data directory returns 503 from `/readyz`.

## 2. Upgrades, rollback, and release verification

### 2.1 Verify a release

Release assets: **32 binaries + `SHA256SUMS` + 8 server `.sig` files = 41 assets** after the signing machine uploads the signatures (CI itself publishes 33 assets: 32 binaries + `SHA256SUMS`). Only the eight server binaries — `rollcall-server-linux-{amd64,arm64,arm,386}` and `rollcall-server-sqlite-linux-{amd64,arm64,arm,386}` — carry Ed25519 release signatures. Agents (including the Windows `.exe`) and tools (`rollcall-mcp`, `rollcall-vantage`, `rollcall-theme`, `rollsign`) are **not** release-signed. The release public key is the repository file [`release.pub`](../../release.pub):

```
Kio4NqDhZtaBmIeOsopAG1s7G315DVhR3AkGhXaZYmQ=
```

```bash
BASE="https://github.com/motao123/rollcall/releases/download/v1.81.0"
curl -fsSLO "$BASE/SHA256SUMS" "$BASE/rollcall-server-linux-amd64" \
  "$BASE/rollcall-server-linux-amd64.sig" "$BASE/rollsign-linux-amd64" \
  "https://raw.githubusercontent.com/motao123/rollcall/main/release.pub"
chmod +x rollsign-linux-amd64
sha256sum -c --ignore-missing SHA256SUMS
./rollsign-linux-amd64 verify-release -pubkey release.pub \
  -signature rollcall-server-linux-amd64.sig -file rollcall-server-linux-amd64
```

The successful `verify-release` prints the signed version, and the signature binds version, SHA-256, and file size. The Agent **update** key (`update.publicKey`) is a separate key generated with `rollsign keygen`; never reuse the release key for Agent update manifests.

### 2.2 One-command upgrade (Linux + systemd)

Re-run the same installer with a new version:

```bash
curl -fsSL https://raw.githubusercontent.com/motao123/rollcall/main/deploy/rollcall-install.sh \
  | sudo sh -s -- --version v1.81.0
```

- Data and `/etc/rollcall/rollcall.env` are preserved; the previous binary is saved as `/opt/rollcall/rollcall-server.prev`.
- A start/health-check failure during an upgrade rolls back to `.prev` and restarts the old version. A failed first install leaves the service stopped and disabled.
- Re-running the same version is idempotent: no download, no replacement, no password print; an existing env file is not overwritten.
- The installer does **not** verify Ed25519. For signature-enforced production upgrades, use `deploy/rollcall-server-upgrade.sh` from the legacy workflow (below) or verify `.sig` manually before installing.

After the upgrade, check `/readyz` and the version:

```bash
curl -fsS http://127.0.0.1:19080/readyz
/opt/rollcall/rollcall-server -version
sudo systemctl status rollcall-server --no-pager
```

### 2.3 Manual / legacy upgrade and rollback

Always take a backup before upgrading. On the legacy layout (`DATA=/opt/rollcall/data`):

```bash
DATA=/opt/rollcall/data
sudo install -d -m 0700 /var/backups/rollcall
sudo cp "$DATA/state.json" /var/backups/rollcall/state-$(date +%F-%H%M).json
sudo cp "$DATA/history.json" /var/backups/rollcall/history-$(date +%F-%H%M).json
sudo systemctl stop rollcall-server
sudo cp -p /opt/rollcall/rollcall-server /opt/rollcall/rollcall-server.prev
sudo install -m 0755 rollcall-server-linux-amd64 /opt/rollcall/rollcall-server
# install the matching unit only if it changed; then:
sudo systemctl daemon-reload && sudo systemctl start rollcall-server
curl -fsS http://127.0.0.1:19080/readyz
```

`deploy/rollcall-server-upgrade.sh` wraps verification, `.prev` backup, atomic replacement, restart, and health check:

```bash
# with /etc/rollcall/release.pub installed and rollsign available:
sudo sh deploy/rollcall-server-upgrade.sh upgrade \
  --file /tmp/rollcall-server.new --signature /tmp/rollcall-server.new.sig \
  --sha256 <64-hex checksum from the release> \
  --service rollcall-server --health http://127.0.0.1:19080/readyz
# rollback
sudo sh deploy/rollcall-server-upgrade.sh rollback \
  --service rollcall-server --health http://127.0.0.1:19080/readyz
```

- When `/etc/rollcall/release.pub` exists, `--signature` is mandatory; `--allow-unsigned` is rejected as conflicting with the configured public key. Only instances without a public key may use `--allow-unsigned` (a warning is printed; not recommended).
- The script verifies that the signed version, the binary's `-version`, and `/readyz` all agree, and also checks the ELF header. It derives the binary path from the unit's `ExecStart` unless `--bin` is passed; a mismatch between `--bin` and the unit is rejected.
- Health checks require `curl` or `wget`; `--health ""` explicitly skips the check. Leaving the check out is not the same as skipping it.
- Locks prevent concurrent upgrades (`/run/rollcall-upgrade.lock`).

Rollback caveats: restore the pre-upgrade `state.json` and `history.json` if the new server wrote a newer schema or if you are downgrading across v1.81 data (see §2.4). The upgrade script restores only the previous binary; it does not touch data.

### 2.4 Upgrade order and v1.81 compatibility

**Server first, then Agents.** `/api/report` decodes with `DisallowUnknownFields`. A v1.81 Agent sends new report fields (`fans`, `zfsPools`, `containerTotal`, container `startedAt`, `restartCount`). An older v1.80 server would reject the entire report with HTTP 400, so upgrade the server to v1.81.0 **before** upgrading Agents. After the server upgrade, old Agents can keep reporting with no change.

What old Agents can and cannot do against a v1.81 server:

| Capability | Old Agent (v1.80 and earlier) | New v1.81 Agent |
|---|---|---|
| `container_missing` | Conservative: only when both snapshots are complete lists under 12 and the current list is non-empty; empty list is a baseline reset | Full logic incl. running total (`ContainerTotal`) and top-12 handling |
| `container_restart` | Not detected (`StartedAt`/`RestartCount` absent) | Detected |
| `container_oom` | Detected (`OOMKills` was already reported) | Detected |
| `host_reboot` | Detected when the Agent reports `Uptime` (an existing field) | Detected |
| `fans` / `zfsPools` | Not reported; `fans`/`zfs` not in `X-Agent-Caps` | Reported when available; capability bits set |

The node detail reports `containerLifecycleCapable: false` until the first report from a new Agent, so an operator can distinguish "no recent events" from "Agent needs upgrading".

**Report-signature rollout** follows the opposite order (as before v1.81): Agent first, then server, then enable `requireSignature`. Old servers ignore the extra signature headers, so a new Agent works against them; flipping `requireSignature` before upgrading Agents would reject old Agents.

**Data rollback.** Snapshot schema stays 5 in v1.81.0; the new fields are additive. The old binary ignores them on load and drops them when it next saves, so keep and restore the pre-upgrade `state.json` if you roll back and want to preserve container baselines/SLA data. `history.json` schema 4 is unchanged. Encrypted backup format remains v3.

### 2.5 Agent semi-automatic upgrades and distribution

The control plane can distribute Linux Agents when `-agent-dir` (`ROLLCALL_AGENT_DIR`) is configured. For v1.81, the directory must contain the four Linux Agent binaries **and** `rollcall-agent-windows-amd64.exe` for Windows one-line install and download.

```bash
sudo install -m 0755 dist/rollcall-agent-linux-{amd64,arm64,arm,386} /opt/rollcall/agent/
sudo install -m 0755 dist/rollcall-agent-windows-amd64.exe /opt/rollcall/agent/
```

The distribution directory is never refreshed automatically; replace its files for every release. Linux nodes upgrade with:

```bash
curl -fsSL https://<panel>/agent/install.sh | sudo sh -s -- --upgrade
```

This downloads the matching architecture, checks `/agent/download.sha256`, verifies the binary, keeps config/unit, backs up the old binary as `<binary>.prev`, and restarts the unit; a failed restart restores `.prev`. Windows nodes cannot use `/agent/install.sh`; they either use self-update or re-run the PowerShell install command (idempotent). Manual replacement and rollback commands are documented in §3 and in the [Chinese manual](../manual.md).

### 2.6 Release signing, CI, and the new security workflows

The release pipeline is unchanged for v1.81: CI builds 32 binaries + `SHA256SUMS`, creates a release with 33 assets (including the Windows `.exe`), and the signing machine adds eight server `.sig` files (41 total). The release notes are extracted from the matching `CHANGELOG.md` section; a missing section fails the release job. Local and CI digests must match; do not rebuild with a different toolchain.

New in v1.81.0 and **not** part of the Release assets:

- [`.github/workflows/codeql.yml`](../../.github/workflows/codeql.yml) — CodeQL static analysis for Go and JavaScript/TypeScript using `security-extended`, on push to `main`, PRs to `main`, a weekly schedule, and manual dispatch. Results appear in the repository Security tab; this is a static scanner, not a security audit. It does not block the release workflow.
- [`.github/workflows/scorecard.yml`](../../.github/workflows/scorecard.yml) — OpenSSF Scorecard on push to `main`, weekly, branch-protection events, and manual dispatch; publishes results to the OpenSSF API and uploads SARIF. It is a repository-practice signal, not a certification.
- [`.github/workflows/sbom.yml`](../../.github/workflows/sbom.yml) — generates a CycloneDX JSON SBOM of the Go module graph on `v*` tags and manual dispatch, validates its format, and uploads it as a workflow artifact (30-day retention). It covers Go module dependencies only (including the optional SQLite dependencies), not OS packages or compiled binary provenance, and is not signed or attached to the Release.

See [security.md](security.md) for the exact security claims and non-claims around these workflows.

## 3. Windows Agent: join, operations, and self-update

The Windows Agent runs on Windows 10/11 or Windows Server 2012+ (amd64 only), with **PowerShell 5.1+ or PowerShell 7+ as Administrator** for normal installation. The detailed reference is [`deploy/windows/README.md`](../../deploy/windows/README.md).

> **Validation status at this revision.** Argument/command construction, PowerShell 5.1/7 syntax, installer helper functions (TLS policy, trusted-directory/file checks, reparse-point tree detection, single-path ACL hardening, stale-update-file cleanup), the `-NoStart` sandbox/E2E and an opt-in Windows update E2E test are covered by tests. A full real-machine run of **Administrator-mode new-directory creation, ACL enforcement, scheduled-task registration and boot auto-start** has not yet been completed in this working tree and is a required pre-release check in [release-checklist §5.6](release-checklist.md). Treat those operations as code-reviewed and test-covered, not as production-proven on your hardware; perform the checklist on a disposable Windows test machine before rollout.

### 3.1 One-line join

The panel's Node Access dialog provides this command; `GET /api/admin/nodes/{id}/install-command?os=windows` and node imports return it as `windowsCommand`. The server generates the command and a one-time random script filename: it downloads `/agent/install.ps1` into the current administrator's per-user temp directory (`%TEMP%`) and runs it with `-SelfDelete`. Use the generated command verbatim; the shape is:

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -Command "Invoke-WebRequest -UseBasicParsing -Uri 'https://panel.example.com/agent/install.ps1' -OutFile (Join-Path ([System.IO.Path]::GetTempPath()) 'rollcall-install-<32-hex>.ps1'); if (-not (Test-Path -LiteralPath (Join-Path ([System.IO.Path]::GetTempPath()) 'rollcall-install-<32-hex>.ps1'))) { exit 1 }; & (Join-Path ([System.IO.Path]::GetTempPath()) 'rollcall-install-<32-hex>.ps1') -BaseUrl 'https://panel.example.com' -NodeId 'n_xxx' -Token '<node-token>' -SelfDelete"
```

- The script is fetched to the current administrator's temp directory under a random `rollcall-install-<32-hex>.ps1` name and removes itself on normal or exceptional exit (`-SelfDelete`); no fixed filename is written to the working directory. Values containing characters that host shells would expand cause the server to emit a `-EncodedCommand` (base64 UTF-16LE) form instead. The script itself contains no secrets, only the arguments do.
- For normal mode, open an elevated PowerShell. `-NoStart` is only for file-level drills: it does not validate/take over/harden ACLs and does not register or start the task.
- For a reverse proxy that terminates TLS, `-BaseUrl` must be the external HTTPS URL; the proxy must pass `Host` and `X-Forwarded-Proto` correctly. A self-signed reverse-proxy certificate needs explicit `-AllowInsecure` on the script download (accepting the no-pin risk) or a trusted CA on the machine.
- The node token appears in the command line and in the local process list; do not store it in other scripts, tickets, or chat logs. Rotate the node token if it leaks.
- The first hop (`Invoke-WebRequest`) normally validates TLS. For a self-signed server, download `install.ps1` manually (browser or `curl -k`) and run it with `-AllowInsecure`; plaintext HTTP is allowed only for loopback or with `-AllowInsecure` on a trusted link.
- `-agent-dir` must contain `rollcall-agent-windows-amd64.exe`; otherwise `/agent/download?os=windows&arch=amd64` returns 404 (and the script reports it). `GET /agent/install.ps1` itself is public and returns UTF-8 with BOM for Windows PowerShell 5.1.

### 3.2 What the installer does

1. Validates arguments and the base URL (root URL only, no credentials/query/fragment; HTTPS default, TLS 1.2+; non-loopback HTTP only with `-AllowInsecure`, TLS verification skipped for downloads only with `-AllowInsecure`).
2. In normal mode (Administrator required), directory handling happens **before downloading or writing any secret or binary** and is **fail-closed**:
   - **Existing target directory — never taken over or modified.** The installer proceeds only when: the owner is SYSTEM, Administrators, TrustedInstaller or the current elevated administrator; the DACL is already protected and contains only Allow entries for those trusted principals (no inherited ACEs, no Deny, no other principals); the directory contains only Rollcall-managed files and **no subdirectories** (including `.staging-*`); the whole tree contains no reparse points (junctions/symlinks); and every managed file's owner/ACL is trusted. If any check fails, it exits with code 2 and tells the administrator to rename or delete the directory (or choose a new `-InstallDir`) and retry. It does **not** take ownership, reset ACLs, repair or delete anything in a pre-existing directory.
   - **New target directory.** Created without `-Force` (if it appears concurrently, creation fails); the owner is checked immediately, then `takeown /A`, a non-recursive `/reset`, `/inheritance:r` and grants only for SYSTEM and Administrators are applied, the ACL is verified, and the installer confirms no entries were injected during the hardening window before writing tokens. The target must be a dedicated subdirectory: the installer rejects using `C:\ProgramData`, `C:\Windows` (or anything under it), `C:\Program Files`, user directories or other system/shared directories themselves; the parent must already exist and satisfy the trusted-owner/ACE checks. The default `C:\ProgramData\Rollcall` is created safely when absent.
   - **No recursive ACL operations.** All recursive `/T` takeown/reset logic is removed; junctions/symlinks are rejected, never followed, deleted or modified. Only the installer's own single new directory/file paths receive non-recursive ACL operations; existing managed files are validated individually.
   - **`-NoStart`** skips all of the above (no directory trust validation, no takeover, no ACL hardening, no task/start) and prints an explicit warning that the directory/config are unprotected; it is a drill only and must not be used with real node tokens on shared or multi-user hosts.
3. Downloads the Agent from `/agent/download?os=windows&arch=amd64` into a random `.staging-<guid>` directory inside the validated/hardened install directory (created without `-Force`, protected and verified), fetches the expected digest from `/agent/download.sha256?os=windows&arch=amd64`, stops if SHA-256 differs, then checks the MZ header and runs `-version` to confirm it is a Rollcall Agent.
4. Writes or reuses `agent.json` according to the TLS policy below (an existing `agent.json` must already have passed the managed-file trust check; writes use a same-directory temporary file that is protected and verified, then replace the old file and are re-verified). Then: stops the existing task and Agent/helper processes; **cleans stale update residue first** (`.prev`, `.update-pending`, `.new`, `.failed-*`, `.old-*`, `.update-helper-*.exe`, `.rollcall-agent-*`); if `.prev` cannot be removed the install fails closed; **only when a current exe exists** is it backed up as `.prev` (a fresh install never keeps a pre-seeded `.prev`, so a pre-created `.prev` cannot later be restored by `-rollback`); replaces the executable; re-verifies directory/`agent.json`/exe ACLs; registers the `RollcallAgent` scheduled task (SYSTEM, at startup, highest privileges); starts it and checks that it remains running. On a fresh directory, `-NoStart` also clears pre-seeded `.prev`/`.new`/`.update-pending`; an existing exe keeps its `.prev`. If the command used `-SelfDelete`, the downloaded script removes itself on normal or exceptional exit.

Parameters: `-BaseUrl`, `-NodeId`, `-Token`, `-AllowInsecure`, `-InstallDir` (default `%ProgramData%\Rollcall`), `-NoStart`, `-Force`, `-SelfDelete` (remove the running script on exit; used by the one-line command), and `-UpdateManifestUrl` + `-UpdatePublicKey` (both required to enable signed self-update in a new config; manifest must be HTTPS or loopback). Exit codes: `0` success, `1` download/verify/replace/task/start failure, `2` argument or permission error — including an existing directory that fails the fail-closed trust checks (with rename/delete guidance) and concurrent pre-creation of a new directory.

**TLS and certificate pin policy.** `/agent/tls-pin` returns the server certificate SHA-256 only when built-in TLS is enabled; behind a TLS-terminating reverse proxy it normally returns 404.

| Install mode | `tlsSkipVerify` written | `serverCertPin` | Meaning |
|---|---|---|---|
| HTTPS, no `-AllowInsecure` | `false` (always) | written when `/agent/tls-pin` returns a valid pin | Certificates are always verified; with a built-in certificate the Agent additionally pins it at runtime. If no pin is available (reverse proxy/ACME or tls-pin 404), verification stays on and the script warns; it does **not** default to skipping verification. |
| HTTPS with `-AllowInsecure` | `false` when a valid pin is available; `true` without a pin | written when a valid pin is available | Download skipped verification. With a pin, runtime identity is pinned and `tlsSkipVerify=false`; without a pin, the Agent runs encrypted but unverified and the script warns. |
| Plain HTTP (loopback or `-AllowInsecure`) | `false` | none | No certificate pin; token traffic is plaintext, so HTTP is only for trusted links. |

Success text about pinning is printed only when a pin was actually written. `-AllowInsecure` is an explicit risk choice; default installs validate TLS.

**Custom install directories.** The target must be a dedicated subdirectory whose parent already exists and is owned by Administrators, SYSTEM, TrustedInstaller or the current elevated administrator, without granting untrusted principals delete/rename/ACL-change rights. The installer refuses system/shared directories themselves (for example `C:\ProgramData`, `C:\Windows` or anything under it, `C:\Program Files`, user profile directories); user-writable parents such as `C:\Temp` or `C:\Users\Public` are normally rejected. The default `C:\ProgramData\Rollcall` is created safely when absent. If the target already exists, it is accepted only under the strict trust rules above; otherwise rename or delete it (or choose a new directory) and retry — the installer never repairs a pre-existing directory.

**Idempotence and config preservation.** Re-running with identical `server` (ignoring a trailing slash), `nodeId`, and `token` reuses the existing `agent.json` (keeping `interval`, `update` and other fields), refreshes the binary and task, and **refreshes `serverCertPin`/`tlsSkipVerify` to the endpoint as reachable in this run** (for example after a reverse-proxy/TLS change). If the existing config differs (server/nodeId/token) or is not valid JSON, the script refuses to overwrite without `-Force`; with `-Force` it rewrites the whole config (with no `-Update*` arguments it sets `update.enabled=false`). A reinstall clears a previous update/rollback cooldown marker. `.prev` is regenerated only from a current exe when upgrading; a fresh install, including with `-NoStart`, removes pre-seeded `.prev`/`.new`/`.update-pending` (an existing exe keeps its `.prev`), and a failure to remove `.prev` aborts the install. A fresh installation therefore has no previous version for `-rollback` until an upgrade or self-update creates one.

### 3.3 Installed layout and scheduled task

| Path | Purpose |
|---|---|
| `<InstallDir>\rollcall-agent.exe` | Agent binary (installed from `rollcall-agent-windows-amd64.exe`) |
| `<InstallDir>\agent.json` | Config: `server`, `nodeId`, `token`, `interval: 30`, `tlsSkipVerify`, optional `serverCertPin`, `update`; UTF-8 without BOM; normal installs inherit the protected ACL (SYSTEM/Administrators only). `-NoStart` does not harden the directory ACL. |
| `<InstallDir>\agent.log` | Log written by `-log-file`; appended, not rotated automatically |
| `<InstallDir>\rollcall-agent.exe.prev` | Previous build for rollback and failed-update rollback; generated only when a current exe existed before replacement (fresh installs never retain a pre-seeded `.prev`) |
| `<InstallDir>\rollcall-agent.exe.new`, `.update-pending` | Temporary self-update staging and pending-verification/cooldown state |
| Other `*.failed-*`, `*.old-*`, `rollcall-agent.update-helper-*.exe` | Transient update/rollback artifacts, cleaned by the Agent at startup (helper copies may persist until their 60-second watchdog ends) |

- Task name: `RollcallAgent`; account `NT AUTHORITY\SYSTEM`; run level Highest; trigger at startup; working directory is the install directory; command is `rollcall-agent.exe -config "<InstallDir>\agent.json" -log-file "<InstallDir>\agent.log"` (plus `-allow-insecure` for non-loopback HTTP).
- It is a **scheduled task, not a Windows service**: no Service Control Manager integration; failures restart every minute up to 999 times so a crash-looping new version can reach the rollback threshold.
- In normal installs only SYSTEM and Administrators can read `agent.json` (contains the node token); the Agent runs with high privilege, so treat write access to the install directory as admin-equivalent. Pre-existing directories that fail the fail-closed checks (untrusted owner/DACL, inherited/Deny ACEs, unexpected files, subdirectories including `.staging-*`, reparse points) are rejected with exit code 2 and never repaired or modified; nothing is written. A directory created by this installer is hardened non-recursively before secrets are written.

### 3.4 Upgrade, manual rollback, and uninstall

**Signed self-update (recommended).** Enable `update` in `agent.json` (or supply `-UpdateManifestUrl` + `-UpdatePublicKey` on a fresh install). The Agent checks the manifest 30 seconds after start and then every `checkIntervalHours` (1–168, default 6); `-update-now` runs one check immediately. Updates are downloaded only from HTTPS URLs in the signed manifest (no redirects), verified with Ed25519, checked for size and SHA-256, and for Windows also PE-validated. Applying an update keeps `.prev`, stages `.new`, and starts a same-directory helper that waits for the old process to exit (60-second timeout), validates `.new` again, swaps it in, and restarts with `-config`/`-log-file`/`-allow-insecure`/`-update-now` only. The new process must report successfully; after three failed startup attempts the helper restores `.prev` and blocks that version for 7 days. See §2.5 for general self-update configuration and manifest signing.

**Manual Windows upgrade.** As Administrator, stop the task and re-run the Windows install command with the same node parameters (idempotent; keeps `agent.json` and its `interval`/`update` settings, refreshes pin/TLS policy, replaces the binary and task). The existing install directory must still satisfy the fail-closed trust checks; if it does not (for example a subdirectory such as `.staging-*` or an untrusted file remains), rename or delete it and perform a clean install instead — the installer will not take it over. Alternatively, stop the Agent and replace the `.exe` under `C:\ProgramData\Rollcall`, keeping `agent.json`.

```powershell
Stop-ScheduledTask -TaskName RollcallAgent
& 'C:\ProgramData\Rollcall\rollcall-agent.exe' -version
# replace the exe if doing it manually, or re-run the install command
Start-ScheduledTask -TaskName RollcallAgent
```

**Manual rollback.** Stop the task, then run the Agent with `-rollback`; it restores `.prev` and re-execs the previous build. If the old build does not support `-rollback`, stop the task and copy `rollcall-agent.exe.prev` over `rollcall-agent.exe` manually, then start the task. Once `-update-pending` is rolled back, the same failed version is skipped for 7 days; remove the marker only if you understand the risk.

```powershell
Stop-ScheduledTask -TaskName RollcallAgent
& 'C:\ProgramData\Rollcall\rollcall-agent.exe' -rollback -config 'C:\ProgramData\Rollcall\agent.json'
```

The `-rollback` run starts the restored old version as a new process and then exits; that process is not tracked by Task Scheduler, so if you need task-managed supervision again, stop it and use `Start-ScheduledTask -TaskName RollcallAgent` (or reboot). A fresh install has no `.prev` (pre-seeded `.prev` is removed), so `-rollback` before any upgrade/self-update reports that no previous version backup is available. `-update-now` and `-rollback` require the task to be stopped first on Windows (`检测到 Agent 正在运行` otherwise). Normal automatic updates happen in the background and need no manual command.

**Uninstall** (Administrator PowerShell; adjust the path if `-InstallDir` was changed):

```powershell
Stop-ScheduledTask -TaskName RollcallAgent -ErrorAction SilentlyContinue
Unregister-ScheduledTask -TaskName RollcallAgent -Confirm:$false -ErrorAction SilentlyContinue
Remove-Item -Recurse -Force 'C:\ProgramData\Rollcall'
```

**Limits that remain in v1.81:** Windows amd64 only; no Windows service installer; release `.exe` is not release-signed (no Authenticode/EV signature); helper brings a new Agent outside the task's tracking for its 60-second watchdog window; auto-rotation of `agent.log` is not provided; the self-update download client uses system roots for TLS (the `serverCertPin`/`tlsSkipVerify` settings apply to the reporting channel, not to manifest/asset downloads), so host update artifacts on trusted HTTPS or loopback. `-AllowInsecure` on install skips TLS verification for the script download and permits HTTP; it is an explicit risk choice. `-NoStart` does not validate directory trust, take over directories or harden ACLs, and must not be used for production with real tokens; a pre-created target directory is never repaired or taken over. Installer logic requires a dedicated, already-trusted parent and (for upgrades) an existing directory containing only managed files with no subdirectories or reparse points; all `/T` recursive ACL operations are gone. Full Administrator-mode new-directory/ACL/scheduled-task/boot auto-start validation on real hardware is still pending — see the validation status note at the start of §3 and checklist §5.6.

## 4. Backup and restore

### 4.1 File-level backup (full data directory)

For complete coverage — including credentials, `admin.token`, API tokens, `session.key`, audit, themes, backup files and the v1.81 `serviceSla` / `containerLifecycles` fields — archive the whole data directory while stopped, or copy the atomically replaced snapshot files while running:

```bash
DATA=/var/lib/rollcall   # /opt/rollcall/data on the legacy layout
sudo install -d -m 0700 /var/backups/rollcall
sudo systemctl stop rollcall-server
sudo tar -C "$(dirname "$DATA")" -czf /var/backups/rollcall/data-$(date +%F).tgz "$(basename "$DATA")"
sudo chmod 0600 /var/backups/rollcall/data-$(date +%F).tgz
sudo systemctl start rollcall-server
```

For a minimal state restore, stop the server, restore `state.json` and `history.json`, fix ownership (`rollcall:rollcall`) and mode (0600), then start. A corrupt snapshot is quarantined as `.corrupt-*` and the server refuses to start with an empty store; a snapshot with a higher schema is renamed `.newer-*`; restore a known-good backup instead of deleting the quarantine file first.

Restoring a full directory from a different host requires matching service user ownership and the same layout paths; also check that read-only permissions of `/etc/rollcall/rollcall.env` are preserved or recreated.

### 4.2 Encrypted in-panel configuration backup (v3)

Settings → Backup (or `POST /api/admin/backup`) exports an encrypted v3 file. It contains the node ledger, services, rules, silences, renewals, settings (notifications, appearance, status pages, offsite, OIDC/SAML), **node report tokens**, and **aggregated monitoring history** (`HistoryGz`, all three tiers). It uses PBKDF2-HMAC-SHA256 (600,000 iterations) + AES-256-GCM; the header (magic, iterations, salt) is authenticated as AAD. The response includes `filename`, `data` (base64), `size` and a `checksum` (first 8 bytes of ciphertext SHA-256; an integrity hint, not a signature). The password is at least 8 characters and is not stored.

Restore requires `{"confirm":true,"password":"…","data":"<base64>"}` at `POST /api/admin/restore` (body cap 32 MiB). Configuration and aggregated history are **replaced wholesale**; if `HistoryGz` is absent, history stays as it is. Node report tokens are preserved. v2 and earlier backups remain importable (configuration only), and a history schema newer than the server causes the whole import to be rejected.

**Not included in v3 backups:**

- the raw 24 h ring (it rebuilds within 24 h of reporting);
- theme pack files under `themes/`;
- alert records and the notification outbox;
- the audit log (`audit.jsonl`);
- owner/team credentials (`admin-user.json`, `team-users.json`), the admin token, `rct_` API tokens and `session.key`;
- **v1.81: service SLA hour summaries (`serviceSla`) and container lifecycle baselines/events (`containerLifecycles`)**. These live in `state.json` and are carried by a full data-directory backup, not by the encrypted config backup.

**Restore behavior for v1.81 state (verified in `ImportConfig`):** restoring a configuration backup **clears all container lifecycle baselines and events**; the next Agent report rebuilds the baseline (this prevents stale baselines/events from resurfacing when a node with the same ID is restored). For service SLA, summaries of services that still exist in the restored configuration are **kept from the local instance** (they are not imported from the backup), while summaries for services that no longer exist after the restore are removed so a later reused service ID cannot inherit old history. Node 1-hour aggregate history is in the backup (`HistoryGz`) and takes effect after restore; service SLA hourly summaries are **not backfilled** — they continue from new probe samples. Use a full-directory backup if you need to migrate container lifecycle or service SLA data to another instance.

The panel backup is therefore a **configuration + aggregated-history** backup. Keep a full-directory backup for the rest.

### 4.3 Automatic encrypted backups and offsite copies

Automatic backups are enabled only when a backup password is configured:

- `-backup-password-file /opt/rollcall/backup.pass` (0600) or `ROLLCALL_BACKUP_PASSWORD` (visible in process environment; less preferred);
- `-backup-dir` defaults to `<data>/backups`; add the flags to the same `ExecStart` line or the environment file. `-backup-interval` is 1m–30d (default 24h); `-backup-keep` is 1–365 (default 14).
- Each backup is decrypted immediately after writing to verify recoverability; a failure records `lastError` and keeps the previous good backup.
- Status and immediate run: `GET /api/admin/backup/auto`, `POST /api/admin/backup/auto/run`.
- Losing the password makes the files unrecoverable. Store it in a password manager and keep the `.rcbk` files off the host.
- Offsite (WebDAV or S3-compatible) runs after a successful local backup; target configuration and credentials are under Settings → Storage & Backup and are masked in API responses. Remote targets block private/metadata addresses unless `-allow-private-offsite`; IP literals and redirects are rejected. Remote restore uses the same restore path as local import (≤ 32 MiB).

### 4.4 History tiers, optional SQLite, and retention

| Resolution | Default retention | Use |
|---|---|---|
| Raw 30 s | 24 h (fixed) | 1h / 6h / 24h queries |
| 1 minute | 7 days | 7d |
| 5 minutes | 30 days | 30d |
| 1 hour | 365 days | 365d and SLA node availability |

Adjust with `-history-1m-retention`, `-history-5m-retention`, `-history-1h-retention`; the values must be ordered (`1m ≤ 5m ≤ 1h`), integer multiples of 60s/300s/3600s, and within 10 years/1,000,000 buckets. Invalid values refuse startup. The 1h tier is what SLA node calculations use, so keeping less than 365 days reduces historical SLA coverage. For the optional SQLite variant (`-sqlite` / `ROLLCALL_SQLITE`, `-tags sqlite` builds), the first start migrates the file backend into `rollcall.db`; do not alternate standard and SQLite builds on the same data. Cold-copy `rollcall.db`, `rollcall.db-wal` and `rollcall.db-shm` while stopped; the encrypted panel backup still works from in-memory state. See [manual §13.2](manual.md#132-encrypted-backups-and-restore) and [Chinese operations §3](../operations.md).

## 5. Accounts, sessions, tokens, and audit

### 5.1 Owner account and sessions

- The owner account is stored in `<data>/admin-user.json` (0600) with PBKDF2-HMAC-SHA256 hashes, TOTP, and Passkey data. Initialization uses `ROLLCALL_ADMIN_PASSWORD` (≥ 12 chars) or `-admin-password` on first creation; without either, a random password is written to `<data>/initial-admin-password.txt` (deleted after the first successful login) or printed by the one-command installer. The one-command layout also prints the 48-character install password once.
- Reset the owner password offline (server stopped):

```bash
read -rsp 'New password: ' PW && echo
sudo systemctl stop rollcall-server
sudo runuser -u rollcall -- env ROLLCALL_ADMIN_PASSWORD="$PW" \
  /opt/rollcall/rollcall-server -data /var/lib/rollcall -reset-admin-password
sudo systemctl start rollcall-server
unset PW
```

Reset bumps the session version, invalidating existing cookies. In the UI, Settings → Admin account supports changing username/email (current password required) and password; both invalidate other sessions. TOTP and Passkeys are supported for the owner and members. Sessions are HMAC-signed, `HttpOnly`, `SameSite=Strict`, 7 days, `Secure` under HTTPS; the signing key is `<data>/session.key` (0600). Replacing it forces everyone to sign in again. Ten failed logins from one IP lock that IP out for 10 minutes. Session-authenticated writes need `X-Requested-With: XMLHttpRequest`; admin-token requests do not.

### 5.2 Roles

Built-in roles: `owner` (the owner account and owner-only routes), `admin`, `operator` and `viewer`, plus up to custom roles created by the owner. Route levels are `readonly`, `operator`, `admin`, `owner`, `self`, `metrics` and `mcp` as described in [architecture §5](architecture.md); `self` accepts only panel sessions with same-origin proof (never admin tokens or API tokens). Insufficient role returns 403 (not 401). Admin-scoped API tokens cannot use `owner`-only endpoints.

### 5.3 Tokens

- **Admin token (`<data>/admin.token`, 0600, 48 hex by default)** via `X-Admin-Token` (or panel Basic when legacy `-auth` is configured). It acts like the owner for automation. Rotate while stopped by writing 24 random bytes hex; update every script and Prometheus basic-auth password.
- **Scoped `rct_` API tokens** are created in Settings → API tokens. `read` or `admin` scope; plaintext shown once, only SHA-256 stored; optional expiry (1 minute to 10 years, 0 = never, `expiresDays` compatible); optional `paths` prefix allowlist matched at segment boundaries; optional `ipAllowlist` (v1.80, IPv4/IPv6 addresses or CIDRs, max 20, normalized/deduplicated, empty = any). A request from a disallowed IP is treated as an invalid token (401) and does not update `lastUsedAt`/`lastUsedIp`. REST and read-only MCP share this check. Admin tokens, Basic credentials and panel sessions are not subject to token allowlists and cannot be used for `/mcp`.
- Source IP uses the same `clientIP` rule everywhere: by default only loopback proxies are trusted; a reverse proxy on another host must be listed in `-trusted-proxies`. IPv4 and IPv4-mapped IPv6 forms are distinct. Misconfiguration can reject legitimate requests or record the proxy IP.
- **Node tokens** are managed in Node Access → rotate token or `POST /api/admin/nodes/{id}/rotate-token`; the old token stops working immediately. Update `agent.json` (and restart the Agent) afterward. Token rotation breaks existing report signatures until the Agent has the new token. Node tokens are included in the encrypted v3 backup; never publish them.

### 5.4 Audit log and audit export

Every write under `/api/admin/*` and `/api/export/*` is recorded (action, actor, role, IP, method, path, status, detail), plus scope-token reads (`api.read`, deduplicated per token/path for 5 minutes), MCP tool calls (`mcp.call`, tool name only) and the explicit read endpoints that export data (`audit.export`, `gitops.export`). Plain panel GETs and plain read-token GETs are not recorded. Request bodies are never read for audit.

- Stored in `<data>/audit.jsonl` (0600), last 10,000 records in memory, queries can scan the full retention period; **90 days / 50,000 records**.
- Query: `GET /api/admin/audit?limit=50&offset=0&actor=&action=&q=&range=7d|90d` returns `entries`, `total`, `stats` (`count`, `earliest`, `latest`, `retentionDays`). `GET /api/admin/storage` reports capacity/retention.
- **Audit export (v1.81):** `GET /api/admin/audit/export` — `authAdmin` (admin token, admin-scope API token with sufficient scope, or admin/owner panel session). Parameters: `format=csv` (default) or `jsonl`; `action` exact (case-insensitive) or a `prefix.*` prefix such as `gitops.*`/`mcp.*` (any other `*` is 400); `actor` substring; `q` substring over actor/path/action/ip/detail; `from`/`to` inclusive Unix seconds; `limit` 1..50,000, default 10,000, values above the cap are clamped. Results are newest first.
  - CSV: UTF-8 BOM, CRLF, header `time,ts,action,actor,role,ip,method,path,status,detail,id`; cells beginning with `=`, `+`, `-`, `@` (also after leading whitespace/TAB/CR/LF) are prefixed with `'` to prevent spreadsheet formula injection. JSONL: one full audit record per line. Headers include `Content-Disposition: attachment`, `Cache-Control: no-store`, `X-Audit-Export-Count`, `X-Content-Type-Options: nosniff`.
- A successful export writes `audit.export` **after** the query, so it is not present in that export but appears in later ones. Its detail is limited to format/filter summary and row count (200-character cap), never tokens or bodies.
  - The audit page offers CSV/JSONL links using the current filters. Audit files are not part of encrypted backups; archive them with the data directory. The log records who changed what and when, not old/new values; it is metadata, not a tamper-evident WORM store — protect the host and ship copies off-box if you need stronger retention.

```bash
curl -sS -H "X-Admin-Token: $(sudo cat /var/lib/rollcall/admin.token)" \
  'http://127.0.0.1:19080/api/admin/audit/export?format=csv&action=gitops.*&limit=1000' -o audit-gitops.csv
```

## 6. Read-only MCP over HTTP: configuration and operations

Remote read-only MCP at `POST /mcp` is **off by default** and must be enabled. Local stdio `rollcall-mcp` does not require HTTP MCP. Both expose the same 11 read-only tools.

### 6.1 Flags, environment, and config keys

| Flag | Environment | Config key | Default | Meaning |
|---|---|---|---|---|
| `-mcp-http` | `ROLLCALL_MCP_HTTP` | `mcp-http` | false | Enable `POST /mcp` (and, with SSE, GET/DELETE) |
| `-mcp-rate-limit` | `ROLLCALL_MCP_RATE_LIMIT` | `mcp-rate-limit` | `120` | Per-token fixed 1-minute limit, `0`–`10000`; `0` disables with a startup warning |
| `-mcp-cors-origins` | `ROLLCALL_MCP_CORS_ORIGINS` | `mcp-cors-origins` | empty | Comma-separated exact origin allowlist (max 20); empty = no CORS |
| `-mcp-sse` | `ROLLCALL_MCP_SSE` | `mcp-sse` | false | Enable optional SSE/session compatibility subset; requires `-mcp-http` |

Precedence is flag > environment > config > default. An out-of-range `-mcp-rate-limit`, an invalid `-mcp-cors-origins` value, or an invalid MCP configuration fails startup. `-mcp-sse` with `-mcp-http` off logs a warning and `/mcp` remains 404.

### 6.2 Authentication, rate limiting, CORS, and sessions

- **Auth:** only `Authorization: Bearer rct_...` tokens with the `read` scope and **no** `admin` scope are accepted. Admin tokens, panel cookies/sessions, Basic credentials, admin-scope API tokens and unauthenticated requests are rejected (401). Token `paths` and `ipAllowlist` still apply inside tool calls because the tools call the real `/api/*` routes in-process. `/mcp` itself is not a public v1/OpenAPI route and is not subject to a separate path allowlist.
- **Rate limit:** applied after authentication and before session validation, per token, fixed 1-minute window; it counts every authenticated `/mcp` request including GET/DELETE session calls; CORS preflight OPTIONS (unauthenticated) is not counted. Over limit returns 429 with `Retry-After` (seconds). State is in-memory only, single-instance, capped at 4,096 token keys; a restart clears limits. `0` turns it off (logged with a warning).
- **CORS (opt-in):** exact allowed origins are normalized to `scheme://host[:port]`, lower-cased, default ports removed; wildcards, paths, queries, fragments, credentials and empty entries are rejected; max 20 entries. With CORS enabled, `OPTIONS /mcp` preflight requires no Bearer: allowed origin and allowed requested method get 204 with `Access-Control-Allow-Origin` echoing the normalized origin, `Allow-Methods` (`POST` plus GET/DELETE when SSE is on), fixed `Allow-Headers: Authorization, Content-Type, Mcp-Session-Id, Mcp-Protocol-Version, Accept`, and `Max-Age: 600`; missing, invalid or disallowed origins get 403 with no CORS allow headers. Actual requests receive `Access-Control-Allow-Origin` only when the origin is allowed. There is no wildcard and no `Access-Control-Allow-Credentials`. All `/mcp` responses carry `Vary: Origin` when CORS is configured. With CORS off, OPTIONS stays 405 and no CORS headers are sent. When the endpoint is disabled, no CORS headers are sent.
- **SSE/session (opt-in):** with `-mcp-sse`, a POST whose `Accept` explicitly contains `text/event-stream` gets one SSE `event: message` frame containing the JSON-RPC response; plain JSON requests remain stateless and unchanged. Only an SSE `initialize` without an existing session creates an in-memory session (64-hex `Mcp-Session-Id`, returned in the header and echoed on later requests). Sessions are bound to the token, idle-expire after 30 minutes (successful use renews), and the table holds at most 1,024 sessions (LRU eviction). `GET /mcp` with a valid session opens a keepalive-only stream (`: connected`, then `: keepalive` every 15 s; up to 256 concurrent streams, 503 when full); `DELETE /mcp` with a valid session returns 204. GET/DELETE without a session → 400; unknown/expired session → 404; a session used with another token → 403 without deleting it. A POST without a session remains allowed; `initialize` without `Accept: text/event-stream` does not create a session. There are no server-initiated JSON-RPC requests, no `Last-Event-ID` replay/resume, and no batching.
- **Audit:** a `tools/call` with an `id` writes `mcp.call` (actor = token name, role `api-token`, IP, `POST /mcp`, status, detail = tool name only ≤ 64 chars; no arguments, token or response body). Notifications, `initialize` and `tools/list` do not create `mcp.call`; the internal REST reads still produce `api.read` with the 5-minute dedupe.

### 6.3 Smoke tests

```bash
# endpoint state (404 when disabled, even with credentials)
curl -sS -o /dev/null -w '%{http_code}\n' http://127.0.0.1:19080/mcp
# with -mcp-http enabled and READ_TOKEN a read-scope, non-admin rct_ token:
curl -sS -X POST http://127.0.0.1:19080/mcp \
  -H "Authorization: Bearer $READ_TOKEN" -H 'Content-Type: application/json' \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}'
curl -sS -X POST http://127.0.0.1:19080/mcp \
  -H "Authorization: Bearer $READ_TOKEN" -H 'Content-Type: application/json' \
  -d '{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}' | jq '.result.tools | length'
curl -sS -X POST http://127.0.0.1:19080/mcp \
  -H "Authorization: Bearer $READ_TOKEN" -H 'Content-Type: application/json' \
  -d '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"get_overview","arguments":{}}}'
curl -sS -o /dev/null -w '%{http_code}\n' http://127.0.0.1:19080/mcp   # GET -> 405 without -mcp-sse; 401 unauthenticated when SSE is on (400 only once authenticated, if no session)
# CORS preflight (when configured with https://app.example.com):
curl -sS -i -X OPTIONS http://127.0.0.1:19080/mcp \
  -H 'Origin: https://app.example.com' -H 'Access-Control-Request-Method: POST'
```

Check the startup log for the effective rate limit, SSE mode and CORS count. Restart the server after changing any MCP flag or config key; there is no Settings-page switch.

### 6.4 Operational guidance

- Keep `-mcp-http` off unless needed. Use read-scope tokens scoped with `paths` and `ipAllowlist`, set realistic expiry, and rotate them. Never create admin-scope tokens for MCP clients.
- Put MCP (and all API access) behind HTTPS; a reverse-proxy deployment must set `-trusted-proxies` so rate limiting, audit, and source allowlists see real client IPs.
- For browser-based MCP clients, list the exact origins; do not expect cookie credentials to work — `/mcp` accepts only Bearer tokens, and CORS responses never allow credentials.
- SSE sessions and rate-limit buckets are lost on restart; clients must re-`initialize` and retry. The SSE subset is not a resumable transport.
- For MCP throughput, set `-mcp-rate-limit` to match client polling; `0` is only appropriate on fully trusted hosts. Read-only means read scope, not "no data leaves the server": treat read tokens like credentials.

## 7. Alerts, notifications, maintenance, SLA, containers, and sensors

### 7.1 Alert rules and defaults

Rules can target `nodeIds`, `groups`, `serviceIds` and channels; an empty scope means all. Rules are evaluated on a 15-second loop; sustained conditions use the rule's `Duration`. Default rules are seeded once per marker: core rules, self-check rules, trend rules, heartbeat rules, heartbeat-failed rule, and v1.81 container-lifecycle rules (four) plus the host-reboot rule use separate markers (`rulesInitialized`, `selfRulesInitialized`, `predRulesInitialized`, `heartbeatRulesInitialized`, `heartbeatFailedRulesInitialized`, `containerLifecycleRulesInitialized`, `hostRebootRulesInitialized`). On upgrade the missing rules are added once; if you delete or disable them later they are not resurrected. v1.81 has **42 selectable metrics** and **20 default rules**.

- Outbox: notifications are queued persistently and retried; failed/enabled states, queue depth and retry counts are visible in the UI, `/metrics`, and `GET /api/admin/notify/jobs`. Rules with no channels send to all enabled channels; deleted/disabled channel fallbacks append a warning to the notification.
- Quiet hours and digests: `quietStart`/`quietEnd` (`-1` off), `digestMins`, templates `titleFormat`/`bodyFormat`, report schedules (`reportDaily`/`reportWeekly`/`reportMonthly`, `reportHour` local time). Expiry reminders use `expiryDays`. See [manual §9](manual.md#9-alerts-and-notifications).
- Notification plugins require an explicit `-notify-plugins <dir>`; without it no external program path exists. Plugins are trusted local extensions running as the server user, not a sandbox; the environment is rebuilt and secrets are not inherited.
- Event-subscription webhooks (max 32) are delivered with HMAC signatures and retry; outbound traffic goes through the netguard policy and requires `-allow-private-notify` for private targets.

### 7.2 Container lifecycle alerts

**Requirements and activation.** Linux Docker nodes on cgroup v2 report a latest snapshot (up to 12 containers by memory) plus `ContainerTotal` and per-container `StartedAt`/`RestartCount`; the new Agent also reports `OOMKills` as before. There is no switch or setting: upgrade the **server** to v1.81.0 first, then Linux Agents to v1.81.0. The v1.81 server seeds four rules for existing installations automatically. Old Agents remain accepted but have limited coverage (see §2.4).

**Events and rules.**

| Event / metric | Trigger (server-side diff of consecutive reports) | Default rule | Severity |
|---|---|---|---|
| `container_missing` | Running total decreases. If the current list is complete (total ≤ 12), missing IDs are named; if more than 12 run, only the total decrease is reported (top-12 list is not evidence of disappearance). Empty current list is treated as a baseline reset, not bulk disappearance. | `r_container_missing`, critical, Duration 0 | critical |
| `container_restart` | Same container's `StartedAt` increases or `RestartCount` increases. Counter regression is a baseline reset. | `r_container_restart`, warn, Duration 0 | warn |
| `container_oom` | `OOMKills` increases for the same container. Decreases are a baseline reset. Old Agents can trigger this. | `r_container_oom`, critical, Duration 0 | critical |
| `host_reboot` | Agent-reported `Uptime` drops by more than 60 seconds. First sample, missing/zero Uptime, or no decrease does not fire. | `r_host_reboot`, warn, Duration 0 | warn |

- Alert value is the number of matching events (or weighted container count for aggregate missing events) **within the last 15 minutes** (`ContainerEventWindow = 900` seconds). No threshold is required; `op=gt`, `Threshold=0`. Duration can require the event count to persist; events expire after 15 minutes, the count returns to zero, and the alert recovers automatically. Old events are not counted.
- Rules can be scoped to nodes/groups like other node metrics; the threshold is omitted in the UI/API (`noVal`). Reports retain at most 50 events per node and 2,000 events globally; node detail returns at most the 30 newest events within the window plus `containerEventCount`, `containerEventWindow`, `containerLifecycleCapable`.
- Event payloads only carry identifiers, names, timestamps, summary text and counters (no image, env, mounts or commands). Container names are sanitized and length-limited at ingress; alert text lists at most 3 names.

**Verify:**

```bash
curl -sS -H "X-Admin-Token: $(sudo cat /var/lib/rollcall/admin.token)" \
  http://127.0.0.1:19080/api/admin/nodes/<node-id> \
  | jq '{capable: .containerLifecycleCapable, window: .containerEventWindow, count: .containerEventCount, events: .containerEvents}'
```

On the node, stop, restart and OOM-kill a container, or reboot the host (or use a test node), then watch the node detail and alerts. Confirm the alert appears within the window and clears after the events age out (15 minutes). `capable: false` on a Docker node means the Agent has not yet reported the new fields (or the node has not reported since upgrade); it is not proof that no events occurred. Rules can be inspected under Alerts; rule IDs above are stable.

**Known limits:** Docker only (no Podman/containerd/Kubernetes); at most 12 containers in snapshots and lifecycle baselines; no per-container history curves; all-stopped/empty-list reports cannot be distinguished from a transient read failure and are treated as baseline resets (use `host_reboot` or manual inspection); with more than 12 containers, attribution is deliberately aggregate; OOM restart counters come from the Agent; the 15-minute window is fixed; events are not shown on public status pages; events and baselines live in `state.json` and are not in encrypted backups.

### 7.3 Fans and ZFS sensors

Linux Agents read:

- **Fans:** `/sys/class/hwmon/*/fan*_input` (sysfs only). Names combine chip/label/hwmon, positive RPM only (1–100,000), sorted by RPM descending, max 12. Capability `fans` is advertised only when at least one valid fan reading is readable. Server re-clamps names to 96 chars and RPM to 0–100,000; no alert metric exists.
- **ZFS:** pool health from `/proc/spl/kstat/zfs/<pool>/state` (recognized: `ONLINE`, `DEGRADED`, `FAULTED`, `OFFLINE`, `REMOVED`, `UNAVAIL`, `SUSPENDED`; read-only, no `zpool`/`zfs` commands) and capacity from `/proc/mounts` (fallback `/proc/self/mounts`) for `fstype=zfs` plus `statfs` on mounted datasets. Pools are sorted by name, max 16. `Healthy` is true only for `ONLINE`; the server re-derives it from the state string. Unknown-state or unreadable pools are omitted; capability `zfs` is advertised only when at least one pool state was read.

**Capacity semantics (important):** one ZFS pool can have several mounted datasets, but their free space is shared, so capacity is **not summed**. For each pool the Agent selects one representative mounted dataset: the one with the largest `TotalBytes` reported by `statfs` (ties: lexicographically smallest mount point); `UsedBytes = Total - Available(Bavail)`. With quotas/reserves, the reported figure reflects that dataset, not the raw pool. Unmounted pools, or `statfs` failures, still report health with capacity omitted/0. Values are capped at 1 PiB; the server enforces the same caps. `ZFS` capacity is display-only; there are no ZFS/fan alert metrics.

**Upgrade order:** server first, then Agents — `fans`/`zfsPools` are body fields that an older server rejects with 400. Check a node with:

```bash
curl -sS -H "X-Admin-Token: $(sudo cat /var/lib/rollcall/admin.token)" \
  http://127.0.0.1:19080/api/admin/nodes/<node-id> \
  | jq '{caps: .node.caps, fans: .latest.fans, zfsPools: .latest.zfsPools}'
```

No alerts are generated for fan speed, missing fans, or ZFS health; monitor the node detail or export `/metrics`/API data into your own alerting if required. Windows, macOS and FreeBSD do not report these sensors.

### 7.4 Maintenance, notifications, and related runbooks

- **Assertion/extraction failure details may echo response content.** When an assertion or extraction fails, the probe `detail` includes a truncated actual header value, JSON scalar or text snippet (about 60 characters). That detail flows into alert records, notifications and event-subscription webhooks. Do not use high-sensitivity response values as assertion/extraction targets; if a sensitive field must be monitored, restrict webhook receivers and who can read alert history.

- **Maintenance windows** (global or node-scoped, recurring daily/weekly/monthly) suppress alerts and are deducted from SLA availability. Recurring windows advance by the server's local calendar (`ActiveAt` semantics); SLA statistical periods remain UTC. Maintenance windows are stored in the `maintenance` settings entry, so the encrypted configuration backup includes them, as do full-directory backups.
- **Private-network targets** are denied by default (loopback, private, link-local, CGNAT, metadata). Use `-allow-private-probes`, `-allow-private-notify`, or `-allow-private-offsite` only for the needed direction. Do not edit shipped units; add a drop-in or set `ROLLCALL_*` in the environment file.
- **ICMP probes** need `net.ipv4.ping_group_range` to include the `rollcall` group; do not add `CAP_NET_RAW`. IPv4 only (IPv6 ICMP targets are not supported); ICMP is subject to private-target blocking.
- **TLS pins:** `GET /agent/tls-pin` returns the server certificate SHA-256 when built-in TLS is enabled. New Agents prefer the pin over `tlsSkipVerify`. Rotating a certificate requires removing old pins or moving to a public CA; production normally terminates TLS at Caddy/ACME so Agents verify via system roots and pinning is unnecessary. Details: [Chinese operations §7.5](../operations.md).
- **Report signing:** enable `requireSignature` only after all Agents are upgraded to a version that signs reports. Check `GET /api/admin/report-security` for the list of unsigned nodes; signed reports use `X-Node-Ts`, `X-Node-Nonce`, `X-Node-Sig` with a ±90 s window and nonce replay protection. This rollout order is Agent → server → enforce, opposite to the server-first order for v1.81 protocol fields.
- **Timezone:** set `-timezone`/`ROLLCALL_TIMEZONE`/`TZ` explicitly. Changing the timezone changes the traffic-cycle start and resets the current period's usage unless you apply the documented state repair (`docs/scripts/repin-traffic-tz.py`); see [Chinese operations §7.10](../operations.md). Daily/weekly reports, quiet hours and expiry reminders follow this timezone; SLA periods stay UTC.
- **Traffic adjustment:** `POST /api/admin/nodes/{id}/traffic-adjust` with `{"usedGb":...}` or `{"usedBytes":...}` corrects the current cycle and writes `nodes.traffic-adjust` to audit.
- **Login alerts:** Agents read `/var/log/wtmp`; bad login attempts are not recorded there. Setup and wtmp caveats are in [Chinese operations §7.6](../operations.md).
- **Public status page gate:** access-token links (`?t=`) create a 30-day HttpOnly cookie; the token proves "knows the link", not user identity. Use reverse-proxy auth if you need per-visitor access control. The public page is truncated to a strict whitelist (no IPs, prices, expiry dates or host fingerprints). Public-page configuration is in settings and included in config backups.

### 7.5 SLA reports

SLA reports are **read-only**, `authReadonly` (any signed-in role, admin token, read-scope API token, or panel Basic credentials; anonymous 401), not audited, not exposed on public status pages, and distinct from scheduled run reports.

| Endpoint (GET only) | Output |
|---|---|
| `/api/sla?period=month\|quarter&date=YYYY-MM\|YYYY-Qn` | JSON (`Cache-Control: no-store`), also available as `/api/v1/sla` (in OpenAPI) |
| `/api/sla.csv?...` | UTF-8 BOM CSV attachment `rollcall-sla-<date>.csv`, 27 columns, formula-injection safe |
| `/api/sla.html?...` | Standalone script-free printable HTML (inline CSS, CSP `default-src 'none'; style-src 'unsafe-inline'`) |

`period` defaults to `month`; `date` defaults to the current UTC month/quarter; years 1970–2100; `date` supports `YYYY-MM` for months and `YYYY-Q1..Q4` for quarters; invalid/mismatched values are 400. The UI view is “Availability reports” (`#/sla`), available to all signed-in roles, with month/quarter selection, tables, coverage notes and CSV/HTML links.

**Semantics (UTC only, half-open windows `[from,to)`):**

- `state`: `completed`, `in_progress`, or `future`; statistics stop at `now`; future periods are empty. `dataThrough = min(periodEnd, now)`.
- **Nodes** (1-hour history, default 365-day retention): coverage starts at the first non-empty 1h bucket (or the first raw sample inside that hour, when present). Expected seconds = window after coverage start minus maintenance overlap. Observed seconds = non-empty 1h buckets intersected with the window and maintenance. Availability = observed / effective expected × 100 (4 decimals); downtime = expected − observed. Unobserved time counts as downtime. A node never seen has `hasData=false`, `availability=null`; a node that has connected but has no observations is 0%. A 1h bucket with any data counts as fully observed, so short interruptions inside an hour may be invisible.
- **Services** (UTC hourly sample summaries persisted from v1.81.0; last 400 UTC dates): coverage starts at the first hourly bucket with samples. Effective samples and OK samples are reduced proportionally by maintenance overlap in seconds. Availability = effective OK / effective samples × 100; coverage hours = Σ min(effective hour span, effective samples × Interval); expected hours = coverage start → cutoff minus maintenance; coverage % = coverage / expected; estimated downtime = coverage × failure ratio. No valid samples gives `hasData=false`, `availability=null`. Service downtime is an estimate at probe-interval/1h granularity, not incident timestamps; uncovered monitoring gaps lower coverage but are not counted as downtime; historical coverage uses the *current* interval value.
- **Maintenance:** global plus node-scoped windows, including daily/weekly/monthly recurrence; overlaps are unioned and deducted once; services inherit their node's windows. Each resource row reports its own deduction, so a shared window appears in both the node and service rows; summary maintenance totals are sums of rows.
- **Summary:** `weightedAvailability = (node observed seconds + service coverage − service estimated downtime) / (node expected seconds + service coverage)`; separate node/service weighted values, `avgAvailability` (simple mean of resources with data), counts and totals. Per-row `coverageNote` strings document the formulas.
- **Data limits:** node 1h history beyond its retention (365 days by default) loses coverage; service summaries start only after the v1.81 upgrade; no data before that is fabricated; 400-day retention; custom `-history-1h-retention` also caps node SLA; service `interval` changes affect historical coverage estimates. Reports are not automatically archived: save the HTML/CSV as evidence.

**Operations:** verify after upgrade by requesting the current month; if services show “no data”, confirm probes have run since the upgrade and `state.json` updates (hourly counters accumulate). Back up `state.json` (full-directory backup) to preserve SLA data; the encrypted v3 config backup does **not** contain it. Use the HTML for customer/audit evidence; do not present “no data” as 100%.

## 8. Official theme gallery and theme packs

The admin console (Settings → Appearance → Official theme gallery) offers five built-in official themes, embedded in the server binary and installable **offline**:

| Theme | Style | Includes JS? |
|---|---|---|
| `aurora-minimal` (极光极简) | Cool accent, rounded cards (reference example) | Yes (`status.js` demo marker only) |
| `dracula` (德古拉) | Purple/violet, high-contrast dark palette | No, CSS only |
| `nord-frost` (北境霜蓝) | Muted frost blue/slate palette | No, CSS only |
| `solarized-light` (暖砂日晒) | Warm light and deep teal dark variants | No, CSS only |
| `tokyo-night` (东京夜航) | Deep indigo/night blue with neon accents | No, CSS only |

- **List and preview:** `GET /api/admin/theme-packs` returns installed packs plus the gallery (`gallery`, `galleryUpdatedAt`, installed/active/update flags, optional `palette`). `GET /api/admin/theme-packs?preview=<name>&mode=light|dark` returns a **style-only preview page** for a same-origin iframe. The preview inlines validated CSS and a mock status page; it **does not execute `status.js`** and runs under CSP `default-src 'none'; style-src 'unsafe-inline'; img-src data:; base-uri 'none'; form-action 'none'; frame-ancestors 'self'` with `X-Frame-Options: SAMEORIGIN`. Only official gallery themes can be previewed; CSS containing `</style` is rejected at gallery validation. The preview is not a sandbox for the installed theme on the real status page.
- **Install / apply:** `PUT` or `POST /api/admin/theme-packs` with one of:
  - `{"name":"dracula"}` — select an installed theme pack (empty name restores the built-in look). Rejects packs that do not validate at selection time.
  - `{"install":"dracula"}` — install from the embedded gallery; an existing directory returns 409 unless `force` is set.
  - `{"install":"dracula","apply":true}` — install and select it.
  - `{"install":"dracula","force":true}` — overwrite an existing installed theme directory.
  Unknown fields, conflicting `name`/`install`, `apply`/`force` without `install`, or bad JSON return 400. Unknown themes return 404; validation failures return 422.
- **Validation and atomic install:** the gallery registry is parsed and fully verified from its embedded copy on first use (schema, file whitelist, size limits, manifest consistency, canonical SHA-256 digest over `path + "\n" + content + "\n"` in sorted path order). Installation re-validates, writes to a temporary directory inside the data directory with 0600 files, atomically renames it into `<data>/themes/<name>`, then re-validates with the same `themepack.Load` used at runtime; failures roll back and restore the previous directory when overwriting. Installed directories are 0700. Symlinks, non-directory targets and path traversal are rejected. Concurrent installs are serialized.
- **Selection and runtime:** selecting a pack validates it (`themepack.Load`) before saving; the public status page injects `data-theme-pack="<name>"`, the pack's `status.css` after the built-in CSS, and `status.js` after the built-in script. Asset serving re-validates each request and returns `Cache-Control: no-cache`. A broken/removed pack falls back to the built-in appearance; the admin list shows the reason. Theme packs are not in encrypted backups — archive `<data>/themes/` separately.
- **CLI and registry:** [`rollcall-theme`](../../cmd/theme) supports `init`, `validate`, `list`, `search`, `install`; the registry [`themes/index.json`](../../themes/index.json) lists the same five official themes. `rollcall-theme search` shows them; `rollcall-theme install -data <data> <name>` verifies the digest and fixed file set before writing, with rollback on failure. It is a curated registry/start point, not a hosted marketplace or review platform. Default registry URL is the docs-site copy; use `-registry <local file>` offline.
- **Security warning:** theme `status.js` runs same-origin with the public page (CSP still `script-src 'self'`) and can read public-page data and make same-origin requests. **Installing a theme is equivalent to granting admin privileges.** Use only themes you wrote or trust; review `status.js` before installing. The five official themes are maintained in this repository; the four CSS-only themes contain no JavaScript, and the gallery preview does not execute scripts. Preview and the official gallery do not execute third-party code; custom themes copied into `themes/` are your responsibility. See [themes.md](../themes.md) for the pack specification and tokens.

## 9. Declarative configuration (GitOps) runbook

GitOps is a JSON-in-Git workflow for **existing** resources: node metadata, services (including assertions and multi-step flows), alert rules, and status pages. YAML is not supported and no YAML dependency was added. All three routes are admin-level (`authAdmin`) and excluded from `/api/v1` and OpenAPI.

| Route | Behavior |
|---|---|
| `GET /api/admin/gitops/export` | Deterministic, redacted JSON attachment (`rollcall-config.json`); resources sorted, arrays stable, no timestamps. Sensitive fields become `${KEEP}`. Records `gitops.export` (counts only). |
| `POST /api/admin/gitops/plan` | Full validation and diff, no writes. 200 `{valid:true, errors:[], changes:[...], summary:{...}}`; 400 `{valid:false, errors:[...], changes:[], summary:{0,0,0,0}}`. Records `gitops.plan`. |
| `POST /api/admin/gitops/apply[?dryRun=1]` | Full validation; any error → 400 and **no writes**. Otherwise writes in dependency order, saves the snapshot and wakes SSE. `dryRun=1` matches plan and returns `applied:false`. Records `gitops.apply`. |

**Document shape** (`apiVersion: "rollcall/v1"`, `kind: "Config"`; body ≤ 1 MiB; strict decoding, unknown fields rejected):

```json
{
  "apiVersion": "rollcall/v1",
  "kind": "Config",
  "prune": false,
  "resources": {
    "nodes": [{"id": "n_xxx", "name": "Tokyo 1", "provider": "Example", "region": "JP", "group": "prod", "weight": 100, "tags": ["web"], "trafficQuotaGb": 1000}],
    "services": [{"id": "s_xxx", "name": "API health", "type": "https", "target": "https://api.example.com/health", "interval": 30, "enabled": true, "assertions": [{"type": "status", "value": "200-299"}]}],
    "rules": [{"id": "r_cpu", "name": "CPU high", "metric": "cpu", "op": "gt", "threshold": 90, "duration": 300, "severity": "warn", "enabled": true}],
    "statusPages": {"main": {"enabled": true, "title": "Status", "token": "${KEEP}"}, "extra": [{"slug": "customer-a", "enabled": true, "title": "Customer A", "token": "${KEEP}"}]}
  }
}
```

- **Nodes:** only existing nodes are updated; GitOps never creates or deletes nodes. Only ledger metadata is accepted; report tokens, Agent version, last IP, signed status, login data and other runtime fields are neither exported nor accepted. An unknown node ID is an error. Duplicate IDs and invalid `validRecordID` values are rejected.
- **Services:** complete declarations; create/update. `enabled` omitted defaults to true. Validation reuses `normalizeService` (assertion/step limits, SSRF, field limits). **Rules:** complete declarations; threshold normalization/no-threshold rules match the admin API; `enabled` omitted defaults to true; node/service references must exist in the final state.
- **Status pages:** `main`, if present, is a complete declaration using product defaults for omitted fields (`enabled` defaults true; to disable, send `enabled:false`); absent `main` leaves the current page unchanged. An omitted status-page `token` means empty/clear — use `"token": "${KEEP}"` to preserve the current token. `extra` items are flattened StatusPage fields plus a top-level `slug`; absent `extra` leaves extras unchanged. Final custom-domain conflicts are checked, and the 10-page limit applies. `announcement.updatedAt` is server-managed and excluded from export/diff.
- **Secrets:** exported sensitive fields — HTTP header values (top-level and step-level), request bodies, SNMP community, any URL containing userinfo (top-level target or step URL), status-page tokens — become `${KEEP}`. On apply, a sensitive field accepts only:
  - `""` — clear;
  - `${KEEP}` — keep the existing value; error for a new resource, a new step index, or a new page without an existing value;
  - `env:VAR` — read from the server process environment at apply time; missing variable is an error; the value is never echoed in errors or responses;
  - any other non-empty literal — rejected. For a URL, a literal without userinfo is allowed; a literal with userinfo is rejected. For non-sensitive fields, `env:` is ordinary text.
  - `${KEEP}` for **step URLs, bodies and headers is resolved by step index** (`existing.steps[i]` / header key); reordering or inserting steps can bind `${KEEP}` to the wrong previous value. Review step changes carefully. Header `${KEEP}` is matched by header key (keys are trimmed before storage).
  - Error messages are scrubbed of resolved secret values (replaced with `***`). Resolved values are persisted into the normal configuration (state.json), so protect backups and the data directory as you would for any configured secret. Values injected through `env:` are visible in the server process environment (`/proc/<pid>/environ`, `systemctl show`); prefer a 0600 `EnvironmentFile` and avoid long-lived secrets in shared environments.
- **Redaction boundary:** only the sensitive fields listed above are replaced with `${KEEP}`. Credentials in a URL **query string** (for example `?token=...`), the existing TCP probe payload fields `tcpSend`/`tcpExpect`, and ordinary fields such as names and notes are exported **verbatim**. The exported JSON is still sensitive configuration (topology, targets, rules, status-page layout) even after redaction. Do not put long-lived credentials in query strings or `tcpSend`; move them into headers or `env:`, and review exports before committing them to Git.
- **Prune (opt-in, implemented):** default `prune:false` — undeclared services, rules and extra status pages are left untouched. Only when `prune:true` **and** a category is explicitly present (`resources.services`, `resources.rules`, or `resources.statusPages.extra`, even as an empty array) are unlisted items of that category deleted. Nodes and the main status page are never deleted. Deleting a service referenced by a kept rule is rejected; declare/prune the rule or remove the reference. Pruned extra pages release their domains; extra-page declarations that remain conflict-checked against the final set. Deletion uses the same alert-recovery behavior as the admin APIs (deleted service/rule closes active alerts and sends recovery notifications).
- **Validation and atomicity:** all decoding and validation errors are collected (unknown fields, duplicates, cross-resource references, domain conflicts, limits) before any write; any error prevents all writes. Application order is nodes metadata → delete unlisted rules → upsert services → delete unlisted services → upsert rules → status pages, then explicit `Save()`. A write-stage failure (e.g., concurrent deletion) returns 500 with `partial:true` and `applied:false`; a save failure after in-memory writes returns 500 with `applied:true`, `saved:false`, `partial:true`. Treat these as non-transactional outcomes and reconcile with `plan`.
- **Diff and idempotence:** export → plan on an unchanged instance reports noops; `changes` carry only top-level field names, never values; rules use canonical no-threshold normalization so seeded defaults do not produce spurious diffs. Export is idempotent and suitable for Git diffs. Applying a document is a full replacement of declared resources, not a merge; only resources/categories you declare (plus prune-enabled categories) change.
- **Audit:** `gitops.export`, `gitops.plan`, `gitops.apply` record actor, role, IP, method, path, status and count/error summary only — no configuration or secret values. Filter with `action=gitops.*` in the audit export.
- **UI:** “Declarative config” (`#/gitops`, admin/owner) offers export/download, ≤1 MiB file upload, JSON editor, plan and apply with a confirmation step (apply previews first); help text lists fields and examples. Network calls use 30 s timeouts; errors and IDs are HTML-escaped.

```bash
TOKEN=$(sudo cat /var/lib/rollcall/admin.token)
curl -sS -H "X-Admin-Token: $TOKEN" http://127.0.0.1:19080/api/admin/gitops/export -o rollcall-config.json
curl -sS -H "X-Admin-Token: $TOKEN" -H 'Content-Type: application/json' \
  --data-binary @rollcall-config.json http://127.0.0.1:19080/api/admin/gitops/plan | jq '.changes, .summary'
curl -sS -H "X-Admin-Token: $TOKEN" -H 'Content-Type: application/json' \
  --data-binary @rollcall-config.json 'http://127.0.0.1:19080/api/admin/gitops/apply?dryRun=1' | jq '.applied'
curl -sS -H "X-Admin-Token: $TOKEN" -H 'Content-Type: application/json' \
  --data-binary @rollcall-config.json http://127.0.0.1:19080/api/admin/gitops/apply | jq '.applied, .summary'
```

Not managed by GitOps: node creation/deletion, API/admin tokens, alert notification channels/templates/settings, silences, maintenance windows, status page tokens literals (only references), theme selection/packs, backups, audit. Those stay under their own admin endpoints.

## 10. Troubleshooting

| Symptom | Checks and resolution |
|---|---|
| Server fails after v1.81 Agent upgrade (HTTP 400 for reports) | The server was not upgraded first. New Agents send new fields that old servers reject with `DisallowUnknownFields`. Upgrade the server to v1.81.0 (or revert Agents); old Agents are accepted by the new server. |
| No container lifecycle events / `containerLifecycleCapable: false` | Node needs a v1.81 Agent (and Docker on Linux cgroup v2). Upgrade server then Agent. Old Agents only support OOM/host reboot and conservative missing detection. Check node detail; events expire after 15 minutes. |
| No fan/ZFS data | Linux-only; check `node.caps` contains `fans`/`zfs`, `/sys/class/hwmon` fan inputs, `/proc/spl/kstat/zfs/<pool>/state`. Imported ZFS pools with unknown state or unmounted pools only report health if state is readable; unmounted pools have no capacity. Server first, then Agent. |
| Container “disappeared” events not reported when all containers stop or after a restart | Empty current container list is intentionally treated as a baseline reset (protects against transient read failures/Agent restarts); use `host_reboot` or inspect the node. The next non-empty snapshot re-establishes the baseline. |
| Too many false container-missing events? | With more than 12 running containers the server reports only total decreases, not specific containers; confirm actual container counts in Docker. Top-12 lists are not complete inventories. |
| `/api/sla` shows “no data” for services | Service summaries only begin after v1.81 upgrade and the first probe results; check probe success and that `state.json` persists. No backfill occurs. |
| Node SLA lower/has gaps | Node coverage is limited by the 1h tier retention (default 365 days), history gaps count as downtime, and 1h buckets hide sub-hour outages. Check maintenance windows. |
| GitOps apply returns 400 with many errors | Validation is full-document and all-or-nothing. Fix every item; unknown fields, missing `${KEEP}` source (new resource/step), bad `env:` variable, reference to a missing node/service, rule referencing a service to be pruned. No writes occurred. |
| GitOps `${KEEP}` applied to the wrong step | Step-level `${KEEP}` binds by step index; reorder/insert can shift it. Replace with explicit `env:` values or preserve step order. |
| GitOps apply 500 `partial:true` / `saved:false` | A write conflict or snapshot save failure occurred; memory may differ from disk. Re-run plan, fix conflicts, ensure `<data>` is writable and disk is not full, then apply again. |
| MCP returns 401 | Use `Authorization: Bearer rct_...` with `read` scope and no `admin` scope; not admin token/session/Basic. Check token `paths`/`ipAllowlist` and source IP via `-trusted-proxies`. |
| MCP returns 429 | Per-token rate limit (default 120/min; current setting in startup log). Wait for `Retry-After` or raise `-mcp-rate-limit` / disable with 0 if appropriate. State resets on restart. |
| MCP CORS preflight 403 or no CORS headers | Origin must exactly match the normalized allowlist (scheme, host, optional port); OPTIONS is only handled when CORS is configured and the endpoint enabled; no wildcard, no credentials. Check for trailing slash/path. |
| MCP SSE `400 missing Mcp-Session-Id` | GET/DELETE require a session created by an SSE `initialize` (Accept: text/event-stream) while `-mcp-sse` is on. GET is a keepalive-only stream; replay/is not resumable. Re-`initialize` after restart or TTL expiry. |
| `Mcp-Session-Id` returns 404/403 | Session expired after 30 idle minutes or was deleted (404); it belongs to another token (403). Re-`initialize` with the same token. |
| Theme install 409 / 422 | 409: the theme is already installed — use `force:true` if you really want to overwrite. 422: gallery validation/installation verification failed and was rolled back; check built-in gallery data and server logs. |
| Theme preview blank / no scripts | Preview is style-only by design (does not run `status.js`); verify with `mode=light|dark`, and check the real public page after selecting the theme. |
| Public page falls back to built-in theme | The selected pack is missing/invalid at runtime; Assets revalidate on every request. Inspect the admin theme list warning, fix files or reinstall from the gallery. |
| v1.81 rollback lost container/SLA data | The old server drops unknown `serviceSla`/`containerLifecycles` fields on its next save. Restore the pre-upgrade `state.json` backup (and `history.json` if needed); do not run mixed versions for long. |
| `gitops.export` / `audit.export` not in audit? | Successful exports write their audit record after the query/response is built; it appears in subsequent queries, not in the export just produced. Give it a moment and query again. |
| Audit export forbidden | Requires `authAdmin`: admin token, admin-scope API token, or admin/owner session. Viewer/operator sessions get 403; read-only tokens 401. |
| Package/CI SBOM missing | SBOM runs only on `v*` tag pushes and manual dispatch, not on PR/main. Download artifact `sbom-cyclonedx-<ref>` (30 days). Not attached to Release and not release-signed. |
| Windows install says not admin / missing file | Run in an elevated PowerShell for normal mode. `-NoStart` avoids admin/task but **does not validate or harden directory ACLs** (it warns; drill only). Ensure `-agent-dir` includes `rollcall-agent-windows-amd64.exe`; check `/agent/download?os=windows&arch=amd64`. |
| Windows install stops at directory/ACL validation (exit 2) | The installer is fail-closed for a pre-existing target: it never takes over, resets or repairs it. The existing directory must have a trusted owner (SYSTEM/Administrators/TrustedInstaller/current elevated admin), an already-protected DACL allowing only those principals (no inherited/Deny/other ACEs), only managed Rollcall files, **no subdirectories** (including `.staging-*`), no reparse points in the tree, and trusted owners/ACLs on every managed file. If it fails, rename or delete the directory (or choose a new `-InstallDir`) and rerun; nothing was written. A new directory is created safely if absent; the parent must be trusted. A fresh install cleans pre-seeded `.prev`/`.new`/`.update-pending`; if `.prev` cannot be removed, the install aborts. |
| Windows Agent lands unverified after TLS change | Default HTTPS always writes `tlsSkipVerify=false`; a pin is written only when `/agent/tls-pin` returns one (built-in TLS), so a reverse proxy with a trusted cert relies on normal CA verification. Re-run the install command after changing the server endpoint/TLS (it refreshes `serverCertPin`/`tlsSkipVerify`); only an explicit `-AllowInsecure` without a pin runs encrypted-but-unverified (the script warns). |
| Windows self-update not happening | Check `update.enabled`, `manifestUrl`/`publicKey`, HTTPS, the manifest's `windows-amd64` asset and signatures; Agent log shows reason. Check that the install directory is writable by SYSTEM; `-update-now`/`-rollback` require stopping the task. |
| Windows `-update-now` says Agent running | Stop the `RollcallAgent` task first; the running instance holds the exe. |
| Rollback denied / old version | If a version was rolled back after failed startup, it is blocked for 7 days; delete the pending marker only after understanding the risk. |
| Release verify fails | Confirm `.sig` was uploaded (8 server binaries only) and matches the exact binary; re-sign/re-upload. Signature is not expected for Agents/tools. |
| `-mcp-rate-limit` / `-mcp-cors-origins` startup failure | Invalid values fail closed; fix flags/env/config. `-mcp-sse` without `-mcp-http` only warns and leaves `/mcp` 404. |
| Installer or upgrade issues | See [release-checklist.md](release-checklist.md) appendix and [Chinese operations §9](../operations.md); run `journalctl -u rollcall-server -n 100` and `systemctl show` for the actual args. |

For general deployment issues (login, Agent offline, probe failures, notifications, snapshot errors, history retention, plugin channels), see the full table in the [Chinese operations manual §9](../operations.md); the underlying behaviors for those items are unchanged.

## 11. Post-upgrade verification checklist (v1.81.0)

- [ ] Back up `/var/lib/rollcall/state.json` and `history.json` (or the Docker volume) before upgrading; note v1.81 data is not in encrypted config backups.
- [ ] Server upgraded first; `/readyz` returns the new version; service active; old binary kept as `.prev`; Ed25519 verified if using signature enforcement.
- [ ] Server version is at least v1.81.0 before any new Agent reports; no HTTP 400 report rejections in logs.
- [ ] Linux Agents upgraded; Windows Agents upgraded or self-update enabled; `agentOutdated` empty.
- [ ] `-agent-dir` contains four Linux Agents **and** `rollcall-agent-windows-amd64.exe`; `/agent/download?os=windows&arch=amd64` and `.sha256` return 200 for a Windows test.
- [ ] `/api/admin/nodes/<id>` response includes `containerEventWindow: 900`, `containerLifecycleCapable` true after a new agent report, and `latest.fans`/`latest.zfsPools` where hardware exists.
- [ ] Default rules `r_container_missing`, `r_container_restart`, `r_container_oom`, and `r_host_reboot` exist and are enabled on upgraded installs.
- [ ] `GET /api/sla?period=month` returns 200 for a read-only session/token; UI `#/sla` renders; CSV has 27 columns and HTML opens with no scripts.
- [ ] `GET /api/admin/gitops/export` returns JSON with `${KEEP}` in sensitive fields and no secret literal; export → plan reports noops on an unchanged instance.
- [ ] `GET /api/admin/audit/export?format=csv` works for an admin and is rejected for a read token/viewer; the next audit query shows `audit.export`.
- [ ] If MCP enabled: startup log shows the expected rate/CORS/SSE state; `/mcp` accepts only read/no-admin `rct_` tokens; rate/CORS/SSE behavior matches §6; a `mcp.call` is audited.
- [ ] If Windows: the generated install command downloads the script to the admin temp directory under a random name and self-deletes; on a clean VM the fresh directory is created and hardened (owner Administrators, protected DACL only SYSTEM/Administrators), the `RollcallAgent` task runs, and boot auto-start is checked. Existing-directory behavior verified: a trusted managed-only directory upgrades; a pre-created untrusted directory, a subdirectory (including `.staging-*`) or a reparse point is rejected with exit 2 **without modification**, and pre-seeded `.prev` is removed on fresh installation. `-NoStart` warns and is not used in production; no recursive `/T` ACL operation is observed in logs/behavior; a test self-update produces a working new version or rolls back cleanly (a fresh install has no `.prev` until the first upgrade/self-update).
- [ ] Theme gallery shows 5 official themes, preview does not execute JS, install/apply works offline, and the public page uses the selected theme.
- [ ] Data dir permissions are 0700 (or layout-equivalent); `/etc/rollcall/rollcall.env` is 0600; `admin.token`/`session.key`/credential files are 0600/0640 as required.
- [ ] `docker run`/compose deployments: same volume preserved and `/readyz` checked after recreate.
- [ ] Logs contain no sensitive tokens; audit export, backup, and release artifacts were handled per §4 and §2.

## 12. Uninstall

Back up `<data>` first; deletion is irreversible. On the one-command layout also remove `/var/lib/rollcall` and `/etc/rollcall/rollcall.env`. On shared hosts, do not delete `/etc/rollcall` until no Rollcall component remains (it contains Agent credentials and possibly TLS keys for another component). Uninstall the server:

```bash
sudo systemctl disable --now rollcall-server
sudo rm -f /etc/systemd/system/rollcall-server.service
sudo rm -rf /etc/systemd/system/rollcall-server.service.d
sudo systemctl daemon-reload
sudo rm -rf /opt/rollcall                 # only after backups
sudo rm -f /etc/rollcall/server.env /etc/rollcall/rollcall.env
sudo rm -rf /var/lib/rollcall             # one-command layout data
sudo rm -f /etc/rollcall/release.pub
sudo userdel rollcall 2>/dev/null || true
```

Uninstall a Linux Agent on each node:

```bash
sudo systemctl disable --now rollcall-agent 2>/dev/null || true
sudo rm -f /etc/systemd/system/rollcall-agent.service
sudo rm -rf /etc/systemd/system/rollcall-agent.service.d
sudo rm -f /usr/local/bin/rollcall-agent /usr/local/bin/rollcall-agent.prev
sudo rm -rf /opt/rollcall-agent
sudo rm -f /etc/rollcall/agent.json /var/log/rollcall-agent.log
sudo systemctl daemon-reload
sudo userdel rollcall-agent 2>/dev/null || true
```

Windows Agent uninstall: see §3.4. Finally, remove reverse-proxy sites and DNS records, and revoke unused admin/API tokens in the password manager/CI. Deleting `<data>` destroys node tokens; revoke Agents in the panel first if they can reach other systems. Only execute `rm -rf /etc/rollcall` when no component remains on that host.

## 13. Online demo hosting (reference)

The public demo uses `-demo` and a separate unit (`deploy/rollcall-demo.service`) on `127.0.0.1:19081` with temporary data, 15 seeded nodes, 24 h history, sample alerts, no real probes and a fixed viewer account `demo` / `rollcall-demo-viewer` (viewer; write APIs return 403). The admin password is random and only written to the journal. The unit sets memory/CPU/task limits and `RuntimeMaxSec=24h` + `Restart=always`, resetting daily. A reverse proxy routes `/` → `/monitor` (302), `/admin` → the read-only admin shell, and the rest to the demo process; the reference deployment uses `demo.163.227.192.54.nip.io`. See [Chinese operations §12](../operations.md) and [`deploy/rollcall-demo.service`](../../deploy/rollcall-demo.service) for the Caddy block and verification commands. Keep demo and production isolated; never configure production tokens, notification channels or a real Agent directory in the demo. The demo is **not** a production multi-tenant deployment; there is no claim of external production users here.

## 14. Security self-check (run before and after upgrades)

- [ ] Source-tree read-only boundary: `go list -deps ./cmd/agent | grep -x 'os/exec'` prints nothing. Also verify the control-plane binary listens only where intended (`ss -ltnp`).
- [ ] Release artifacts: `SHA256SUMS` has 32 lines and all match; the Windows `.exe` is present; for server binaries run `rollsign verify-release` with `release.pub`; note Agent/tools are not release-signed (expected).
- [ ] Installer/upgrade path: one-command installer uses SHA-256/ELF/version (no Ed25519); if signature enforcement is required, `/etc/rollcall/release.pub` exists and `rollcall-server-upgrade.sh` is used. Never install binaries from unverified mirrors.
- [ ] Secrets and file permissions: `rollcall.env`/`server.env` 0600; `data/` 0700 for the one-command layout; `admin.token`, `session.key`, credential and backup password files restricted; no tokens in shell history/logs/environment where avoidable. `ROLLCALL_BACKUP_PASSWORD` and GitOps `env:` values are visible in process environment.
- [ ] Access control: owner password ≥12 chars + TOTP/passkeys as possible; use read-scope API tokens with expiry/paths/ipAllowlist for automation; do not create admin-scope tokens for MCP; verify anonymous admin calls 401 and role boundaries 403. Configure `-trusted-proxies` for your reverse-proxy topology.
- [ ] MCP: disabled unless needed; if enabled, only read/no-admin tokens, exact CORS origins, rate limit not 0 unless fully trusted, SSE only for compatible clients, HTTPS in front.
- [ ] Audit: `audit.jsonl` 0600, retention 90 days/50,000 records; export periodically off-box if needed; confirm `audit.export`, `mcp.call`, and `gitops.*` records appear. Audit is not tamper-evident and excludes request bodies.
- [ ] Backups: test an actual restore (config + full-directory); keep backup password off-host; schedule offsite copies; verify automatic backup decryption check/status. Remember SLA/container lifecycle state is only in full-directory/volume backups.
- [ ] Theme/plugin trust: only install reviewed theme packs and notification plugins; treat them as admin-equivalent code. Preview is style-only; installed `status.js` runs same-origin on the public page.
- [ ] GitOps: exported JSON is sensitive (topology, targets, rules, status pages); store it in a private repository; secrets use `${KEEP}`/`env:`; validate with plan before apply; protect the server data directory.
- [ ] Supply chain: default build has no third-party runtime dependencies; SQLite variant is opted in. CI runs govulncheck, staticcheck, CodeQL, Scorecard and emits a CycloneDX SBOM artifact; none of these is a third-party audit. Keep the Go toolchain on a supported patch level (`go.mod` pins 1.27.5).
- [ ] Release notes and CHANGELOG record the production verification evidence for the release; external claims (independent audit, external co-maintainers, external production cases) must not be overstated.

For the full security policy, boundaries, and current external-validation status, see [security.md](security.md) and [SECURITY.md](../../SECURITY.md).
