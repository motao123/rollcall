## Summary

<!-- What problem does this change solve, and how? Link related issues with "Closes #123". -->

## Type of change

- [ ] Bug fix
- [ ] Feature
- [ ] Documentation / translation
- [ ] CI / build / release tooling
- [ ] Refactor (no behavior change)

## How was this tested?

<!-- Paste the commands you ran and their results. -->

- [ ] `make vet` and `go test ./...` pass
- [ ] Frontend guards pass when `internal/web/dist` or `panel` files changed:
      `node tools/check-contrast.mjs`, `node tools/frontend-unit.mjs`, `node monitor-panel/build.mjs --check`, `node --check` on changed JS
- [ ] `tools/ui-check.mjs` run against a demo server when UI behavior changed (note the result in Summary)

## Checklist

- [ ] No third-party runtime dependencies added (zero-dependency policy)
- [ ] Agent remains read-only: no `os/exec`, no `net.Listen` in `cmd/agent`
- [ ] New HTTP routes are registered with an explicit auth level in `routes()` (and in `openapi.go` if part of `/api/v1`)
- [ ] No inline `style="..."` or inline scripts in embedded HTML/JS (use `data-s="..."` helpers)
- [ ] User-facing docs (`README.md`, `README_EN.md`, `deploy/rollcall.env.example`, `docs/`) updated where behavior or configuration changed
- [ ] Assertion counts / version numbers kept in sync where `tools/frontend-unit.mjs` guards them
- [ ] Snapshot schema changes stay backward compatible and include a regression test for the previous format
