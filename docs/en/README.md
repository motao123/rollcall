# Rollcall Documentation — English

**Rollcall v1.81.0** · **English** | [简体中文](../../README.md) · [English quick start](../../README_EN.md)

This directory is the English documentation set for **v1.81.0**. The [feature manual](manual.md) is the complete English reference; the other guides expand on operations, security, architecture and release procedure. Every capability, count and API statement here was checked against the v1.81.0 code and its tests.

> **Language switching:** the concise project overview is available in [English](../../README_EN.md) and [简体中文](../../README.md). The full Chinese manual is [docs/manual.md](../manual.md). Public status pages and `/monitor` accept `?lang=en`/Chinese and have a language toggle; the admin console also has an in-app language switch. On the docs site, use the language links in the header (English: <https://motao123.github.io/rollcall/en/>).
>
> **[README_EN.md](../../README_EN.md)** is the short English quick-start summary; it is maintained separately and may omit detail or lag the manual between releases. For the full v1.81.0 reference — assertions v2 and multi-step probes, container lifecycle alerts, fan/ZFS sensors, MCP rate limit/CORS/SSE/audit export, the 5-theme gallery, Windows one-line install and self-update, SLA reports and GitOps — treat [manual.md](manual.md) and the code as authoritative.

## Start here

| Document | What it covers |
|---|---|
| **[Feature manual](manual.md)** | Complete English manual: positioning, all features and defaults, assertion v2 and multi-step probes, heartbeats, container lifecycle alerts, SLA, GitOps, themes and gallery, sensors, MCP security, Windows Agent, API/CLI/flags, capacity, limitations, development. |
| **[Operations](operations.md)** | Deployment layouts, upgrade/rollback, backup/restore, accounts/tokens, troubleshooting, go-live checklist, uninstall, demo hosting. |
| **[Security](security.md)** | Security model and boundaries, verification steps, supply-chain and release integrity, reporting. See also [SECURITY.md](../../SECURITY.md). |
| **[Architecture](architecture.md)** | Process boundaries, data flow, storage layout, route auth levels, embedded frontend, test matrix. |
| **[Release checklist](release-checklist.md)** | Pre-release, build/signature, deployment, Agent rollout, post-release regression and cleanup gates. |
| **[README_EN.md](../../README_EN.md)** | Short English overview: 3-minute quick start, comparison, configuration and FAQ. |
| **[docs/themes.md](../themes.md)** | Theme-pack specification, design tokens and `rollcall-theme` CLI (Chinese; English manual §10.2–10.3 summarises the v1.81 gallery). |

## What is new in v1.81.0

- **Assertions v2 and HTTP-only multi-step probes** — [manual §7.2](manual.md#72-assertion-arrays-v2-v1810) and [§7.3](manual.md#73-http-only-multi-step-flows-v1810)
- **Container lifecycle and host-reboot alerting** (`container_missing`, `container_restart`, `container_oom`, `host_reboot`; 15-minute window; four default rules; node detail events) — [manual §9.2](manual.md#92-container-lifecycle-and-host-reboot-alerts-v1810)
- **Fan RPM and ZFS pool health/capacity sensors** — [manual §6.2](manual.md#62-fans-and-zfs-pools-v1810)
- **MCP security**: configurable rate limit, CORS allowlist, SSE/session compatibility subset and audit export — [manual §15](manual.md#15-read-only-mcp) and [§14.4](manual.md#144-audit-log-and-export)
- **Official theme gallery** (5 offline themes, preview, atomic install/update) — [manual §10.3](manual.md#103-official-theme-gallery-v1810)
- **Windows Agent**: PowerShell one-line install and signed self-update/rollback — [manual §5.2](manual.md#52-agent-configuration-one-line-install-and-self-update)
- **SLA / availability reports** (UTC month/quarter, node + service, CSV/HTML, `#/sla` view, `/api/v1/sla`) — [manual §11](manual.md#11-sla-and-availability-reports-v1810)
- **GitOps declarative configuration** (export/plan/apply, secrets via `${KEEP}` / `env:`, prune, dry-run) — [manual §12](manual.md#12-declarative-configuration-gitops-v1810)
- **Security/CI**: CodeQL, OpenSSF Scorecard and CycloneDX SBOM workflows — [manual §19](manual.md#19-development-and-verification)

Per-release change details and production validation records are in [CHANGELOG.md](../../CHANGELOG.md); direction and decision gates are in [ROADMAP.md](../../ROADMAP.md).

## Find it by task

| I want to… | Read |
|---|---|
| Install the control plane or a demo | [manual §3](manual.md#3-quick-start), [README_EN.md](../../README_EN.md), [operations.md](operations.md) |
| Add Linux, Windows, macOS or FreeBSD nodes | [manual §5](manual.md#5-agents-platforms-and-reporting), [operations.md](operations.md) |
| Upgrade the server or Agents, or roll back | [manual §4](manual.md#4-upgrades-rollback-and-uninstall), [operations.md](operations.md) |
| Configure probes, assertions or multi-step flows | [manual §7](manual.md#7-service-probes) |
| Set up alerts, quiet hours, maintenance or container events | [manual §9](manual.md#9-alerts-and-notifications) |
| Publish a status page or install a theme | [manual §10](manual.md#10-public-status-pages-themes-and-gallery) |
| Produce customer/audit availability reports | [manual §11](manual.md#11-sla-and-availability-reports-v1810) |
| Manage configuration from Git | [manual §12](manual.md#12-declarative-configuration-gitops-v1810) |
| Back up, restore or replicate offsite | [manual §13](manual.md#13-assets-renewals-traffic-and-backups), [operations.md](operations.md) |
| Manage team accounts, SSO, tokens or audit | [manual §14](manual.md#14-teams-sso-tokens-and-security), [operations.md](operations.md) |
| Connect an AI client through MCP | [manual §15](manual.md#15-read-only-mcp) |
| Call the HTTP API, use the CLI or set flags/config | [manual §16](manual.md#16-http-api-cli-and-configuration-reference), [API reference](https://motao123.github.io/rollcall/api.html) |
| Review security boundaries or verify the build | [security.md](security.md), [SECURITY.md](../../SECURITY.md), [manual §14.5](manual.md#145-security-model-summary) |
| Contribute, test or cut a release | [manual §19](manual.md#19-development-and-verification), [architecture.md](architecture.md), [release-checklist.md](release-checklist.md), [CONTRIBUTING.md](../../CONTRIBUTING.md) |

## v1.81.0 facts at a glance

Verified against the code and tests at v1.81.0 (details and sources in the manual):

- **40** `rollcall-server` flags and **27** `ROLLCALL_*` environment variables — [manual §16.3](manual.md#163-server-flags-40-and-environment-variables-27)
- **162** registered routes (including `/metrics` and the static `/` fallback; 9 added since v1.80.0), **18** OpenAPI 3.0.3 paths
- **42** alert metrics and **20** default rules
- **11** read-only MCP tools; **21** built-in notification channels; **5** official gallery themes
- **9** probe types; up to **10** multi-step steps and **20** assertions per list; **10** extra status pages
- **40** nodes ≈ 1 vCPU / 1.5–2 GB RAM (historical steady-state measurements; see [manual §17](manual.md#17-capacity-and-performance))

## Chinese documentation

The Chinese manual is the most exhaustive source for UI layout, field notes and version history; the English set above is the compact functional counterpart for v1.81.0.

| Chinese source | Contents |
|---|---|
| [README.md](../../README.md) | Project overview and 3-minute quick start (Chinese) |
| [docs/manual.md](../manual.md) | Complete Chinese feature manual |
| [docs/operations.md](../operations.md) | Operations, deployment, backup, tokens |
| [docs/architecture.md](../architecture.md) | Architecture and test matrix |
| [docs/themes.md](../themes.md) | Theme-pack specification and CLI |
| [docs/release-checklist.md](../release-checklist.md) | Chinese release checklist |
| [docs/comparison-2026-12-30.md](../comparison-2026-12-30.md) | Comparison with 8 projects (2026-12-30) |

## Documentation sites, release and community

- **Docs site (English):** <https://motao123.github.io/rollcall/en/> · **Chinese:** <https://motao123.github.io/rollcall/>
- **API reference:** <https://motao123.github.io/rollcall/api.html> · live OpenAPI: `GET /api/v1/openapi.json` on your instance
- **Releases:** <https://github.com/motao123/rollcall/releases/latest> · **changelog:** [CHANGELOG.md](../../CHANGELOG.md)
- **Live demo:** <https://demo.163.227.192.54.nip.io/monitor> (read-only viewer `demo` / `rollcall-demo-viewer`; public page `/status`; add `?lang=en`)
- **Discussions:** <https://github.com/motao123/rollcall/discussions>
- **Security reports:** GitHub Security Advisories — see [SECURITY.md](../../SECURITY.md); do not open a public issue for exploitable details.
- **License:** [MIT](../../LICENSE) · **Contributing:** [CONTRIBUTING.md](../../CONTRIBUTING.md) · [CODE_OF_CONDUCT.md](../../CODE_OF_CONDUCT.md)

## Notes on this English set

- The English manual was written for **v1.81.0** from the code, its tests and the Chinese manual. It intentionally stays compact (about 1,000 lines) while covering every capability, default, boundary and operator action. Where it differs from the Chinese docs or README_EN, the v1.81.0 code and tests are the tie-breaker — please report discrepancies.
- `README_EN.md` and the Chinese docs are maintained separately; this English set is the v1.81.0 reference. Do not assume a capability is absent solely because a summary document does not mention it.
- Internal links are relative. English guides live in this directory; Chinese equivalents are in the parent `docs/` directory. The docs site publishes the English landing page (<https://motao123.github.io/rollcall/en/>) and API reference, and renders the Chinese Markdown guides; if an English guide page is not yet on the site, read it here in the repository.
- The English set is documentation, not a certification: capacity numbers are historical measurements, not benchmarks for your workload, and security boundaries are described honestly (for example, the one-command installer checks SHA-256/ELF/version but not Ed25519; Windows Agents are not release-signed; SSE/CORS/session support for MCP is an opt-in compatibility subset).
