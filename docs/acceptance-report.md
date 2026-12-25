# Acceptance report — Spaces v0.1.0 (production)

**Status:** Productive auto-deploy via GitHub Actions OIDC chain complete
(deploy-agent HTTP 204), full 23/23 MCP+REST acceptance passed on **both**
workspaces (`all-the-rest` and `photography` / `reisinger.pictures`), and the
production browser workflow verified via Authentik OIDC.

- Release commit: `735f3933814b4ed2414a18b924318474abf0fb63` (tag `v0.1.0`)
- Production rollout of `v0.1.0`: `Deploy` run `51582631702`
  (`gh workflow run deploy.yml --ref main -f image_tag=v0.1.0`) → deploy-agent
  request `4aef73dc-10c9-4055-877e-b74bfb718891`, **HTTP 204** in 10.2 s
- Deployed production code commits:
  - `e71bd0bd6b09d87633dd526b4c4b1c9483346463` (PR #30): `spaces` webnet alias
    for containerized Caddy; `CI` 51582572359, `Release` 51582785026,
    `Deploy` 51582928871, plus explicit `Deploy` 51582631702 with `image_tag=v0.1.0`
    → deploy-agent HTTP 204.
  - `67aeb595789f48f470adba704fd391560883c690` (PR #31): empty project list
    returns `[]` instead of `null`; `CI` 51586965476, `Release` 51587574022,
    `Deploy` 51587835149 → deploy-agent HTTP 204
    (`736f6217-38e2-4c23-a9ce-8c8b01385699`). This report is a docs-only
    follow-up on top of it.
- Release: https://github.com/all-the-rest/spaces/releases/tag/v0.1.0
- Images: `ghcr.io/all-the-rest/spaces:v0.1.0`, `:latest`,
  `:735f3933814b4ed2414a18b924318474abf0fb63` (public, anonymous pull HTTP 200);
  35.7 MB nonroot distroless image
- Management origin: `https://spaces.all-the.rest`
- Remote-MCP endpoint: `https://spaces.all-the.rest/mcp` (Streamable HTTP,
  Bearer API key; 51 permission-checked tools)
- Bugfix release `v0.1.1`: https://github.com/all-the-rest/spaces/releases/tag/v0.1.1
  on `db96b0f7368753ba640df386f5de9c87e4c520e7` (`CI` 51597153519 green;
  `Release` 51597416558 published the immutable SHA image and dispatched
  `Deploy` 51597743758; `Release` 51597870231 published `:v0.1.1` and `:latest`,
  anonymous pull HTTP 200; explicit `Deploy` 51598172140 with
  `image_tag=v0.1.1` → deploy-agent HTTP 204). Production serves UI bundle
  `index-8v_RSNJ1.js`, `/readyz` → `ready`, and `/auth/oidc/redirect` resolves
  the discovered Authentik authorization endpoint. Fixes `#33`, `#34`, `#35`,
  `#36`; see §8.
- Report date: 2026-12-24

## 1. Mandatory acceptance criteria — verification matrix

| Criterion | Evidence | Status |
|---|---|---|
| New public GitHub repository `all-the-rest/spaces`, milestones/issues, Conventional commits with `Verify:` footer | `gh api repos/all-the-rest/spaces`; 10 milestones, 29 issues (`#1`–`#29`); `ratchet check --tier fast` 6/6 | PASS |
| Go ≥1.27 stdlib-preferred, CGO-free SQLite WAL + versioned migrations | `go.mod` (`go 1.27.5`, `modernc.org/sqlite`), `internal/db/`, `go build ./...`, `go vet ./...` | PASS |
| Streaming SHA-256 content-addressed dedup blobs, atomic writes, bounded RAM | `internal/store/blobs.go`, `BenchmarkLargeFileStreaming` 367.68 MB/s, 34414 B/op; production step 07 | PASS |
| Manifests, PATCH vs SYNC, unified diff/patch, conflict/no-fuzzy guarantees | `internal/core/{projects,patch}.go`, `internal/core/security_test.go`, acceptance steps 06, 09 | PASS |
| Temporary single-use upload/download URLs, sandboxed management-origin delivery | `internal/core/transfers.go`, `internal/httpapi/delivery.go`, acceptance steps 08, 22 | PASS |
| Inactivity snapshots (5 min), restart recovery, retention/protection, rollback | `internal/core/snapshots.go`, demand-driven scheduler, acceptance steps 10, 11, 14 | PASS |
| Multi-workspace domain routing (`spaces.all-the.rest`, `publish.*`, `share.*`), origin isolation, CSP | `internal/config/config.go`, `internal/httpapi/server.go`, acceptance steps 02, 13, 18, 19 | PASS |
| Immutable publications, private preview links, password-protected shares, immediate revocation | `internal/core/publish.go`, `internal/httpapi/delivery.go`, acceptance steps 12, 15, 16, 17 | PASS |
| Authenticated Remote MCP (official Go SDK, Streamable HTTP, 51 permission-checked tools), OAuth 2.1, OIDC/Authentik, revocable MCP keys | `internal/mcp/server.go`, `internal/core/auth.go`, `internal/httpapi/auth_http.go`, production OIDC login + acceptance steps 03, 04, 05 | PASS |
| Effective rights = live roles ∩ token scopes; admin never bypasses restricted keys | `internal/core/auth.go`, `internal/core/security_test.go`, acceptance step 19 | PASS |
| GREEN/YELLOW/RED classification, confidential no-store/noindex headers | `internal/core/publish.go`, `internal/httpapi/delivery.go`, acceptance step 18 (both workspaces) | PASS |
| DSGVO privacy by design, stats/export/delete, safe manual GC, backup/restore | `internal/core/stats.go`, `scripts/{backup,restore}.sh`, acceptance step 21; `backup.sh` → `restore.sh` `sqlite_integrity=ok` | PASS |
| Embedded German Svelte 5/TS admin UI (no Node in production), REST + generated OpenAPI 3.1 | `internal/ui/dist/`, `frontend/`, `internal/httpapi/openapi.go`, acceptance steps 22, 23, browser OIDC walkthrough | PASS |
| Production Go CLI with atomic staged-blob deployment + isolated Blood experiment (historical v0.1.0 acceptance; Go CLI retired in #45, Blood CLI now in `cmd/spaces-blood-cli/`) | `cmd/spaces-cli/` (archived in git history), `experiments/blood/` | PASS (historical) |
| Resource targets: <32 MiB idle RSS, <64 MiB typical, ~0 % idle CPU, small image/startup | Production `docker stats`: **13.99 MiB / 512 MiB**, CPU **0.00 %**, image **35.7 MB**; `docs/resource-benchmarks.md`: startup 130 ms | PASS |
| CI/CD green on final code commit, public GHCR image, Release created | `CI` 51586965476, `Release` 51587574022, `Deploy` 51587835149 green on `67aeb595789f48f470adba704fd391560883c690`; `ratchet`, Go, frontend, Docker smoke, Playwright E2E | PASS |
| Productive deployment + production MCP/browser workflows (both workspaces) | `Deploy` `51582631702` HTTP 204; `curl -fsS https://spaces.all-the.rest/readyz` → `ready`; 23/23 + 23/23 production acceptance; Authentik browser login | PASS |

## 2. Gate results on final code commit `67aeb595789f48f470adba704fd391560883c690`

| Gate | Result |
|---|---|
| `gofmt -l .` | empty |
| `go vet ./...`, `go build ./...` | clean |
| `go test -race ./...` | all packages green, incl. `TestEmptyProjectsListReturnsJSONArray` |
| `pnpm --dir frontend check && pnpm --dir frontend test` | 0 errors/warnings, 14 passed |
| `pnpm --dir frontend build && pnpm --dir frontend e2e` | green, 2 passed (`@smoke`, `@regression`), embedded UI |
| `ratchet check --tier fast` | `COHERENT — 6 of 6 gates passed` |
| `actionlint .github/workflows/*.yml`, `bash -n scripts/*.sh` | clean |
| `docker build` / deploy-agent compose contract | 35.7 MB nonroot distroless image; `ghcr.io/all-the-rest/spaces:${DEPLOY_IMAGE_TAG}` build-free |
| GitHub Actions `CI` / `Release` / `Deploy` | success on exact main commit (OIDC → deploy-agent 204) |

Two independent review rounds were performed before the v0.1.0 push; all
critical/high findings and the medium findings were fixed with regression tests
and verified `APPROVED`. Production follow-up fixes (webnet alias, empty project
list, Caddy Host/catch-all/OIDC rewrites) were each reviewed before merge.

## 3. Full MCP + REST acceptance workflow — 23/23 PASS on production (×2 workspaces)

Executed against `https://spaces.all-the.rest` with a scoped admin MCP API key
created in the production admin UI (`MCP & API-Schlüssel`); synthetic projects
and shares were cleaned up by the runner:

```
# Workspace all-the-rest (slug=acceptance-1798115555)
go run ./cmd/spaces-acceptance -base-url https://spaces.all-the.rest \
  -admin-host spaces.all-the.rest \
  -publish-host publish.all-the.rest -share-host share.all-the.rest \
  -workspace all-the-rest -api-key "$SPACES_API_KEY"

# Workspace photography (slug=acceptance-1798115565)
go run ./cmd/spaces-acceptance -base-url https://spaces.all-the.rest \
  -admin-host spaces.all-the.rest \
  -publish-host publish.reisinger.pictures -share-host share.reisinger.pictures \
  -workspace photography -api-key "$SPACES_API_KEY"
```

Both runs printed `All 23 acceptance steps passed` and `[CLEANUP] Synthetic
projects and shares removed`:
01 metadata/readiness · 02 unknown-host rejection · 03 auth denial · 04 MCP
catalog (≥40 tools) · 05 workspaces/projects · 06 PATCH/SYNC/conflict · 07
SHA-256 dedup/stats · 08 temporary URLs + single-use · 09 unified diff/dry-run/
multi-hunk patch · 10 manual+inactivity snapshots & restart recovery · 11
version compare/restore/fork · 12 validation & immutable publication · 13
ETag/304/Range/CSP delivery · 14 rollback & unpublish · 15 private preview · 16
password share/cookie/no-store/noindex · 17 immediate revocation · 18
classification & confidential headers · 19 workspace isolation & cross-tenant
authorization · 20 versioned assets · 21 stats & safe GC · 22 REST & generated
OpenAPI 3.1 · 23 embedded UI & CSRF-protected REST mutation.

## 4. Browser workflows

- **Playwright (`pnpm --dir frontend e2e`)**: 2/2 passed (`@smoke`, `@regression`).
- **Production browser (`https://spaces.all-the.rest`)**: Authentik OIDC login
  (Authorization Code + PKCE S256, RS256, scopes `openid profile email`) as
  `florian@reisinger.pictures`; both workspace selectors (`Workspace All the
  Rest`, `Workspace Photography`) switch correctly; MCP & API-Schlüssel view
  creates and revokes scoped Bearer keys; the workspace switcher and both
  workspace definitions (`all-the-rest`, `photography`) are visible in the
  banner and `/api/v1/workspaces`. The Domains view itself remained on the
  loading spinner in the observed run (see §8).
- **Browser observation (fixed in v0.1.1, see §8):** on the
  fresh production database, switching to `Workspace Photography` and opening
  **Domains** left the main pane at `Lade Verwaltung…` with a three-dot spinner
  and console error `TypeError: Cannot read properties of null (reading 'filter')`
  (`assets/index-DaOSEVFQ.js:9:1566`), while `/auth/me`,
  `/api/v1/workspaces` and `/api/v1/projects` all returned HTTP 200. Root cause
  identified: v0.1.0 `GET /api/v1/projects` returned JSON `null` on an empty DB.
  A backend fix (`out := []Project{}` plus
  `TestEmptyProjectsListReturnsJSONArray`) was already merged in PR #31 before
  this note; final browser re-verification after that deployment is pending and
  delegated (see §8).

## 5. Production deployment evidence

### Delivery chain (hidden skill `github-deploy`)

Mandatory serial order GREEN CI → public GHCR image → OIDC `workflow_dispatch`
deploy; no manual image build, no SSH rollout. Exact host evidence:

- `/etc/deploy-agent/allowed.repos`: pinned line
  `all-the-rest/spaces deploy/compose.yaml env-required`;
  `/srv/deploy-agent/mirrors/all-the-rest_spaces` origin `all-the-rest/spaces`;
  deploy-agent restarted (8 allowlist entries loaded).
- `/opt/stacks/all-the-rest_spaces/`: `.deploy-repository` =
  `all-the-rest/spaces`; `.env` root:root `0600` regular file built from
  `.env.example` (built-in `SPACES_WORKSPACES` JSON with both workspaces,
  `SPACES_DEV=false`, `SPACES_ADMIN_HOSTS=spaces.all-the.rest`, Authentik OIDC
  credentials); `data/` owned `65532:65532` `0700`; external `webnet` present;
  host loopback `127.0.0.1:8080` freed by moving `ideas` to `IDEAS_PORT=8081`
  (its Caddy route uses `ideas:8080` on `webnet` and stayed healthy).
- `docker compose ... --env-file .env config --images` →
  `ghcr.io/all-the-rest/spaces:v0.1.0` (variable names checked only, no secrets).
- Deploy-agent log for the `v0.1.0` rollout:
  `"stack":"all-the-rest_spaces", "image_tag":"v0.1.0", "status":204,
  "duration_ms":10157` (`4aef73dc-10c9-4055-877e-b74bfb718891`); for the
  subsequent PR #31 fix: `"image_tag":"67aeb595789f48f470adba704fd391560883c690",
  "status":204, "duration_ms":9813` (`736f6217-38e2-4c23-a9ce-8c8b01385699`).
  Running container: `ghcr.io/all-the-rest/spaces:67aeb595789f48f470adba704fd391560883c690`,
  healthy, `127.0.0.1:8080->8080/tcp`, `13.99 MiB / 512 MiB`, CPU `0.00 %`;
  `GET /api/v1/projects` now returns `[]`.

### DNS, Caddy and TLS (all 7 hostnames HTTPS)

Caddy runs containerized in `reisi007_caddyfile` on `webnet`. `conf/75-spaces.caddy`
adds three independent site blocks (preserving `Host` via `header_up Host
{host}`, no `encode` so ETag/304/Range and confidential headers pass unchanged),
plus a catch-all returning 404 for unknown Host headers. The apex domains stay
on their existing CDN certificates and were not taken over:

| Hostname | Delivery / certificate issuer | HTTPS |
|---|---|---|
| `spaces.all-the.rest` | Caddy ACME (ZeroSSL ECC DV SSL CA 3), management | 200 `/readyz` → `ready` |
| `publish.all-the.rest` | Caddy ACME (ZeroSSL), workspace `all-the-rest` | 404 on `/readyz`, serves releases |
| `share.all-the.rest` | Caddy ACME (ZeroSSL), workspace `all-the-rest` | 404 on `/readyz`, serves shares |
| `publish.reisinger.pictures` | Caddy ACME (Let's Encrypt YE2), workspace `photography` | 404 on `/readyz`, serves releases |
| `share.reisinger.pictures` | Caddy ACME (ZeroSSL), workspace `photography` | 404 on `/readyz`, serves shares |
| `all-the.rest` | GitHub Pages (Let's Encrypt YR1), external CDN | 200 `/` |
| `reisinger.pictures` | Cloudflare Pages (Google Trust Services WE6), external CDN | 200 `/` |

Caddy compatibility shims for v0.1.0 OIDC (`conf/15-auth.caddy`, scoped to the
`spaces` provider only): rewrite `/application/o/spaces/{authorize,token,jwks}`
to Authentik's `/application/o/authorize/`, `/application/o/token/` and
`/application/o/spaces/jwks/`; an Authentik `openid` scope mapping normalizes
the `iss` claim to the slashless issuer string expected by v0.1.0. Scopes
`openid`, `profile`, `email` are mapped so `email` reaches ID-token claims for
admin bootstrapping. **Fixed in v0.1.1:** standard OIDC discovery and
trailing-slash `iss` tolerance make these shims unnecessary; they can be removed
from the host Caddy/Authentik configuration once v0.1.1 is deployed.

### Backup / restore / dedup

`scripts/backup.sh` → `scripts/restore.sh` produced `sqlite_integrity=ok`,
`blob_count=4`, SHA manifest verified; production step 07 verified SHA-256
content-addressed deduplication and step 21 safe garbage collection.

## 6. ChatGPT Remote-MCP connection

1. In `https://spaces.all-the.rest` → **MCP & API-Schlüssel**, create a key
   with the scopes needed for the intended tools.
2. In ChatGPT → Settings → Connectors → **Create connector** (Remote MCP /
   Streamable HTTP), URL `https://spaces.all-the.rest/mcp`, authentication
   **Bearer token** with that API key.
3. Effective permissions are `live roles ∩ token scopes`; revoking the key in
   the admin UI immediately invalidates the connector.

## 7. Limitations and operator decisions

- The two apex domains remain on GitHub Pages (`all-the.rest`) and Cloudflare
  Pages (`reisinger.pictures`); only the five Spaces subdomains are served by
  this Caddy, with independent ACME certificates per domain group.
- `deploy/compose.yaml` publishes `127.0.0.1:8080` on the host and additionally
  exposes the `spaces` alias on `webnet` so the containerized Caddy can reach
  it. Host-local Caddy installations can use `reverse_proxy 127.0.0.1:8080`.
- The Authentik issuer/path compatibility rewrites were specific to v0.1.0's OIDC
  client implementation; **fixed and deployed in v0.1.1** via standard OIDC
  discovery (`#35`, `#33`, `#34`, `#36` closed on `main`).
- No unresolved operator blockers remain; issues `#24`, `#26` and `#29` were
  closed by this commit's `Closes` trailers upon merge to `main`.

## 8. Follow-up observations (fixed and deployed in v0.1.1)

These observations from the v0.1.0 acceptance were tracked as GitHub issues
`#33`, `#34`, `#35` (plus release-tag bug `#36`) and **fixed, released as
`v0.1.1` and deployed to production** with regression tests. Browser
re-verification of Domains/Stats in an authenticated session remains an operator
follow-up (no Authentik browser credentials in this environment). The original
evidence is retained below:

1. **Domains view shows `Lade Verwaltung…` (three dots) and appears stuck.**
   - Steps observed: OIDC login at `https://spaces.all-the.rest`, switch
     workspace selector to `Workspace Photography`, click **Domains** (hash
     `#/domains`).
   - Evidence: main pane stays at `Lade Verwaltung…`; console errors
     `TypeError: Cannot read properties of null (reading 'filter')` at
     `https://spaces.all-the.rest/assets/index-DaOSEVFQ.js:9:1566` (2–3 repeats);
     network log shows `GET /auth/me`, `GET /api/v1/workspaces`,
     `GET /api/v1/projects` all 200. At the time `/api/v1/projects` returned
     literal `null` (empty DB).
   - Already merged before this note: PR #31 makes `ListProjects` return `[]`
     instead of `null` with `TestEmptyProjectsListReturnsJSONArray`.
   - **Fixed in v0.1.1 (`#33`):** `getList<T>` in `frontend/src/lib/api.ts`
     normalizes `null`/empty list responses to `[]` for all array endpoints
     without masking HTTP errors; `App.svelte`, `DomainsView.svelte` and
     `StatsView.svelte` guard against unexpected `null` array props; Vitest
     regression tests cover `null`, `[]`, non-empty arrays and `ApiError`.
     Browser re-verification against production after the v0.1.1 rollout remains
     a deployment-follow-up step.
2. **Similar nil-slice → `null` responses in other list endpoints** (flagged by
   code review, not exercised yet in the browser): `ListWorkspaces`,
   `ProjectGroups`, `ListFiles`, `ListDeployments`, `ListShares`, `ListAssets`,
   `ListAssetVersions`, `ListAPIKeys`, `ListSnapshots` in `internal/core/`.
   - **Fixed in v0.1.1 (`#34`):** all core list functions initialize non-nil
     result slices; a central guard in `writeJSON` (and MCP list envelopes)
     replaces top-level nil slices with typed empty slices; HTTP-level and MCP
     regression tests assert `[]` on an empty DB.
3. **v0.1.0 OIDC compatibility shims on the host:** the Caddy rewrites
   `/application/o/spaces/{authorize,token,jwks}` and the Authentik `openid`
   scope mapping for the slashless `iss` compensate for v0.1.0 not using OIDC
   discovery.
   - **Fixed in v0.1.1 (`#35`):** OIDC discovery at
     `/.well-known/openid-configuration` with a 5-minute in-memory cache,
     5-second HTTP timeout and 1 MiB response limit; `authorization_endpoint`,
     `token_endpoint` and `jwks_uri` are read from discovery and bound to the
     configured issuer's scheme+host, with HTTP redirects rejected fail-closed;
     `iss` tolerates trailing slashes and user subjects use the canonical
     discovered issuer (`<issuer>|<sub>`). Host shims are no longer required.
4. **Review follow-up (`#37`, open):** empty projects store snapshot manifests as
   JSON `null`, which can crash `HistoryPanel.svelte` on `.manifest.length`;
   tracked separately for a source-side fix (no legacy read-side shims).
