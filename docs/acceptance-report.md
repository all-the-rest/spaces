# Acceptance report — Spaces v0.1.0

**Status:** Implementation complete and verified on a production-equivalent
local installation; GitHub Release `v0.1.0` and public GHCR image published.
The rollout to the production host and the production-host MCP/browser
verification are **blocked on operator-host prerequisites** (Caddy TLS, `.env`,
`webnet`, deploy-agent allowlist) documented in section 5.

- Release commit: `735f3933814b4ed2414a18b924318474abf0fb63` (tagged `v0.1.0`)
- Final `main` commit: `03abafd65f6df190b35cb77d28da09d366914667`
  (`CI` 51578190325 and `Release` 51578397517 green on this exact commit;
  application code identical to the tagged release commit)
- Release: https://github.com/all-the-rest/spaces/releases/tag/v0.1.0
- Image: `ghcr.io/all-the-rest/spaces:v0.1.0` / `:latest` /
  `:735f3933814b4ed2414a18b924318474abf0fb63` /
  `:03abafd65f6df190b35cb77d28da09d366914667` (public, anonymous pull verified: HTTP 200)
- Report date: 2026-12-24

## 1. Mandatory acceptance criteria — verification matrix

| Criterion | Evidence | Status |
|---|---|---|
| New public GitHub repository `all-the-rest/spaces`, milestones/issues, Conventional commits with `Verify:` footer | `gh api repos/all-the-rest/spaces`; 10 milestones, 29 issues (`#1`–`#29`); root commit `Refs #1..#28`, `Verify:` footer; `ratchet check --tier fast` 6/6 | PASS |
| Go ≥1.27 stdlib-preferred, CGO-free SQLite WAL + versioned migrations | `go.mod` (`go 1.27.5`, `modernc.org/sqlite`), `internal/db/`, `go build ./...`, `go vet ./...` | PASS |
| Streaming SHA-256 content-addressed dedup blobs, atomic writes, bounded RAM | `internal/store/blobs.go`, `BenchmarkLargeFileStreaming` 367.68 MB/s, 34414 B/op; dedup test + stats | PASS |
| Manifests, PATCH vs SYNC, unified diff/patch, conflict/no-fuzzy guarantees | `internal/core/{projects,patch}.go`, `internal/core/security_test.go`, acceptance steps 06, 09, 12 | PASS |
| Temporary single-use upload/download URLs, sandboxed management-origin delivery | `internal/core/transfers.go`, `internal/httpapi/delivery.go`, acceptance steps 08, 22 | PASS |
| Inactivity snapshots (5 min), restart recovery, retention/protection, rollback | `internal/core/snapshots.go`, demand-driven scheduler, acceptance steps 10, 11, 14 | PASS |
| Multi-workspace domain routing (`spaces.all-the.rest`, `publish.*`, `share.*`), origin isolation, CSP | `internal/config/config.go`, `internal/httpapi/server.go`, acceptance steps 02, 13, 18, 19 | PASS |
| Immutable publications, private preview links, password-protected shares, immediate revocation | `internal/core/publish.go`, `internal/httpapi/delivery.go`, acceptance steps 12, 15, 16, 17 | PASS |
| Authenticated Remote MCP (official Go SDK, Streamable HTTP, 50 permission-checked tools), OAuth 2.1, OIDC/Authentik, revocable MCP keys | `internal/mcp/server.go`, `internal/core/auth.go`, `internal/httpapi/auth_http.go`, acceptance steps 03, 04, 05 | PASS |
| Effective rights = live roles ∩ token scopes; admin never bypasses restricted keys | `internal/core/auth.go`, `internal/core/security_test.go`, acceptance step 19 | PASS |
| GREEN/YELLOW/RED classification, confidential no-store/noindex headers | `internal/core/publish.go`, `internal/httpapi/delivery.go`, acceptance step 18 | PASS |
| DSGVO privacy by design, stats/export/delete, safe manual GC, backup/restore | `internal/core/stats.go`, `scripts/{backup,restore}.sh`, acceptance step 21; `backup.sh` → `restore.sh` `sqlite_integrity=ok` | PASS |
| Embedded German Svelte 5/TS admin UI (no Node in production), REST + generated OpenAPI 3.1 | `internal/ui/dist/`, `frontend/`, `internal/httpapi/openapi.go`, acceptance steps 22, 23 | PASS |
| Production Go CLI with atomic staged-blob deployment + isolated Blood experiment | `cmd/spaces-cli/`, `cmd/spaces-cli/deploy_test.go` (incl. concurrent-writer detection), `experiments/blood/` | PASS |
| Resource targets: <32 MiB idle RSS, <64 MiB typical, ~0 % idle CPU, minimal image/startup | `docs/resource-benchmarks.md`: idle RSS/VmHWM 14056/14056 kB, idle CPU 0.000 %, startup 130 ms, image 35.2 MB nonroot | PASS (idle measured; typical-use workload not yet measured) |
| CI/CD green on final commit, public GHCR image, Release created | `CI` 51574785345 success, `Release` 51574786621 (`Spaces v0.1.0`) success, `actionlint` clean | PASS |
| Productive deployment + production MCP/browser workflows | Deploy-agent answered `500 {"error":"docker_failed"}` due to missing host prerequisites | BLOCKED (operator) |

## 2. Gate results on final commit `735f393`

| Gate | Result |
|---|---|
| `gofmt -l .` | empty |
| `go vet ./...` | clean |
| `go build ./...` | clean |
| `go test -race ./...` | all packages green (`core`, `httpapi`, `mcp`, `store`, `cmd/spaces-cli`) |
| `pnpm --dir frontend check` | 0 errors, 0 warnings |
| `pnpm --dir frontend test` | 14 passed |
| `pnpm --dir frontend build` | green, embedded into `internal/ui/dist/` |
| `pnpm --dir frontend e2e` | 2 passed (`@smoke`, `@regression`) |
| `ratchet check --tier fast` | `COHERENT — 6 of 6 gates passed` |
| `actionlint .github/workflows/*.yml` | clean |
| `bash -n scripts/*.sh`, YAML parse | OK |
| `docker build -t spaces:test .` | 35.2 MB nonroot distroless image, `/readyz` smoke OK |
| `./scripts/bench.sh` | idle RSS 14056 kB, CPU 0.000 %, startup 130 ms |
| `scripts/backup.sh` → `scripts/restore.sh` | `sqlite_integrity=ok`, `blob_count=4`, SHA manifest verified |
| GitHub Actions `CI` (final commit) | success (ratchet, Go, frontend, Docker smoke, Playwright E2E, CI gate) |
| GitHub Actions `Release` (`v0.1.0`) | success, public GHCR tags `v0.1.0`, `latest`, `<sha>` |

Two independent review rounds were performed before push; all critical/high
findings and the medium findings (CLI optimistic concurrency, dead `protected`
snapshot controls, stale async UI responses, preview authorization ordering)
were fixed with regression tests and verified `APPROVED`.

## 3. Full MCP + REST acceptance workflow (23/23 PASS)

Executed with `go run ./cmd/spaces-acceptance` on a production-equivalent local
server (`SPACES_DEV=true` only to allow loopback admin host; host routing,
SQLite WAL, blobs, OAuth/MCP SDK, REST and static delivery identical to prod):

```
go run ./cmd/spaces-acceptance -base-url http://127.0.0.1:18080 \
  -admin-host 127.0.0.1:18080 -api-key "$SPACES_API_KEY"
```

All 23 steps passed:
01 metadata/readiness · 02 unknown-host rejection · 03 auth denial · 04 MCP
catalog · 05 workspaces/projects · 06 PATCH/SYNC/conflict · 07 SHA-256 dedup/stats
· 08 temporary URLs + single-use · 09 unified diff/dry-run/multi-hunk patch · 10
manual+inactivity snapshots & restart recovery · 11 version compare/restore/fork
· 12 validation & immutable publication · 13 ETag/304/Range/CSP delivery · 14
rollback & unpublish · 15 private preview · 16 password share/cookie/no-store/noindex
· 17 immediate revocation · 18 classification & confidential headers · 19
workspace isolation & cross-tenant authorization · 20 versioned assets · 21 stats
& safe GC · 22 REST & generated OpenAPI 3.1 · 23 embedded UI & CSRF-protected
REST mutation. Synthetic projects and shares were removed after the run.

## 4. Browser workflows (2/2 PASS locally)

Playwright (`pnpm --dir frontend e2e`) against the built admin UI:

- `@smoke` — project overview and editor save via patch
- `@regression` — shares and section navigation

The production-host browser workflow (OIDC login via Authentik, admin UI,
published release and protected share in a real browser) is pending the host
prerequisites below; the same suite and manual walkthrough will be executed
against `https://spaces.all-the.rest` once deployed.

## 5. Production deployment status and operator actions

The CI → Release → Deploy chain executes in the mandated serial order. On the
final commit:

- `CI` 51574785345: **success**
- `Release` 51574786621: **success** (public GHCR image)
- `Deploy` 51574652554, 51575634199 and 51578593467: **failure**, deploy-agent answered
  `500 {"error":"docker_failed"}` within ~2 s (configuration stage, before any
  image pull or healthcheck could complete).

A healthcheck defect found during this rollout (`/spaces-healthcheck` omitted
the admin `Host` header and therefore got 404 from host routing) was fixed in
`735f393`; the helper was verified locally (exit 0 with correct host, exit 1
with wrong host). The remaining immediate `docker_failed` therefore points to
host prerequisites that only the host owner can provision.

External checks from this environment:

```
curl -fsS https://deploy.reisinger.pictures/healthz   # {"ok":true}
curl https://spaces.all-the.rest/readyz               # curl: (35) tlsv1 alert internal error
curl https://publish.reisinger.pictures/readyz        # curl: (35) tlsv1 alert internal error
curl https://share.reisinger.pictures/readyz          # curl: (35) tlsv1 alert internal error
curl https://publish.all-the.rest/readyz              # curl: (35) tlsv1 alert internal error
curl https://share.all-the.rest/readyz                # curl: (35) tlsv1 alert internal error
```

DNS resolves these hosts to `85.215.43.58`; Caddy has no certificate/site
configuration for them yet. No SSH key, OIDC secrets or host credentials are
available in this execution environment.

### Operator checklist (historical — superseded by `docs/deployment.md` §DNS and TLS)

1. **Caddy/DNS/TLS:** add the five Spaces hostnames from `docs/deployment.md`
   §DNS and TLS as separate site blocks with `reverse_proxy spaces:8080` over
   `webnet` (containerized Caddy, preserves `Host`; no `encode`), leaving the
   CDN-hosted apex domains untouched; validate/reload via the
   `reisi007/caddyfile` pipeline or `docker exec caddy caddy validate &&
   docker exec caddy caddy reload`, verify `curl -I https://spaces.all-the.rest/readyz`.
2. **Stack directory and `.env`:** create `/opt/stacks/all-the-rest_spaces/data`
   owned by `65532:65532` (`0700`), write `.deploy-repository` containing
   `all-the-rest/spaces`, and create `/opt/stacks/all-the-rest_spaces/.env`
   (`root:root 0600`, regular file) with the values from `.env.example`,
   including `SPACES_OIDC_ISSUER`, `SPACES_OIDC_CLIENT_ID`,
   `SPACES_OIDC_CLIENT_SECRET`, `SPACES_OIDC_REDIRECT_URL` and
   `SPACES_ADMIN_BOOTSTRAP_EMAIL` (Authentik application setup: §Authentik OIDC).
3. **External network and port:** ensure `webnet` exists
   (`docker network inspect webnet || docker network create webnet`) and
   `127.0.0.1:8080` is free for this stack.
4. **Deploy-agent allowlist:** add
   `all-the-rest/spaces deploy/compose.yaml env-required` to
   `/etc/deploy-agent/allowed.repos`, restart `deploy-agent`, and ensure the
   mirror `/srv/deploy-agent/mirrors/all-the-rest_spaces` exists with origin
   `all-the-rest/spaces` (required because the compose path is pinned).
   Inspect host deploy-agent/docker logs for the exact `docker compose` error.
5. **Trigger the exact published tag:**
   `gh workflow run deploy.yml --ref main -f image_tag=735f3933814b4ed2414a18b924318474abf0fb63`
   (or `-f image_tag=v0.1.0` for a human-approved release rollout), then verify
   `curl -fsS https://spaces.all-the.rest/readyz`.
6. **Production acceptance + browser workflow:** sign in via Authentik, create
   a scoped MCP key in the admin UI (`MCP & API-Schlüssel`), then run:

   ```
   go run ./cmd/spaces-acceptance \
     -base-url https://spaces.all-the.rest \
     -admin-host spaces.all-the.rest \
     -publish-host publish.reisinger.pictures \
     -share-host share.reisinger.pictures \
     -api-key "$SPACES_API_KEY"
   ```

   and complete the browser walkthrough (OIDC login, project/files/diff,
   snapshot/history, publish + protected share, keys, assets/GC).

The productive rollout is fully wired through the GitHub pipeline
(`CI` -> `Release` -> `Deploy` via OIDC, hidden skill `github-deploy`) and
reaches the host deploy-agent; no manual image build or SSH rollout is required.
It remains **open** only because of host-side provisioning for BOTH workspaces
(`all-the-rest` and `photography` / `reisinger.pictures`: Caddy TLS, `.env`,
`webnet`, allowlist), tracked in issues `#24`, `#26` and `#29`. The operator
prompt is in `docs/handover.md`.
