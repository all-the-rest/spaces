# Handover — productive rollout and acceptance (open outside this workstation)

**Status:** All application code, tests, CI/CD and the public GHCR release are
complete on `all-the-rest/spaces`. The productive host rollout cannot be executed
from this workstation (no SSH key, no host credentials/OIDC secrets, no
Tailscale host node, no Caddy admin access). It is therefore explicitly left
**open** as an operator task; public Docker images are prepared and verified.

- Release: `v0.1.0` (https://github.com/all-the-rest/spaces/releases/tag/v0.1.0)
- Release commit: `735f3933814b4ed2414a18b924318474abf0fb63`
- Final `main` commit: `b21d4f564e725c4ff45edb950d1c5d800b0931d8` (CI
  `51575971215` green on this exact commit)
- Public images: `ghcr.io/all-the-rest/spaces:v0.1.0`, `:latest`,
  `:735f3933814b4ed2414a18b924318474abf0fb63`, `:b21d4f564e725c4ff45edb950d1c5d800b0931d8`
  (anonymous pull verified: HTTP 200; ~35.2 MB, distroless static, nonroot 65532)
- Auto-deploy chain: implements the hidden skill **`github-deploy`**
  (`/projects/agents-skills/.agents/skills/github-deploy/SKILL.md`):
  `CI` green on exact SHA → `Release` publishes immutable SHA tag →
  `dispatch-deploy` triggers `Deploy` (`workflow_dispatch`) → OIDC
  `audience=deploy-vps` POST `{stack:"all-the-rest_spaces", image_tag:"<sha>"}`
  to `https://deploy.reisinger.pictures/v1/deploy`.
- Local verification: 23/23 MCP+REST acceptance steps, 2/2 Playwright browser
  E2E, Go race tests, frontend check/test/build, ratchet/actionlint, Docker
  build, backup/restore, benchmarks (`docs/acceptance-report.md`).
- Current host error: deploy-agent answered `500 {"error":"docker_failed"}`
  within ~2 s; Caddy returns `curl: (35) tlsv1 alert internal error` for
  `spaces.all-the.rest`, `publish.reisinger.pictures`, `share.reisinger.pictures`,
  `publish.all-the.rest`, `share.all-the.rest` (DNS resolves to `85.215.43.58`).

## Handover prompt (copy-paste for an agent or operator with host access)

```text
Task: Finish the productive rollout and acceptance of Spaces v0.1.0 on the host
behind deploy.reisinger.pictures (stack `all-the-rest_spaces`), then close
issues #24, #26 and #29 in github.com/all-the-rest/spaces.

Repository: https://github.com/all-the-rest/spaces (public)
Release: v0.1.0 (commit 735f3933814b4ed2414a18b924318474abf0fb63)
Deploy image tag: b21d4f564e725c4ff45edb950d1c5d800b0931d8 (or v0.1.0)
Deploy chain documentation: docs/deployment.md (hidden skill `github-deploy`)
Acceptance evidence so far: docs/acceptance-report.md
Handover context: docs/handover.md

Prerequisites to provision on the host (exact commands in docs/deployment.md):
1. Ensure external Docker network `webnet` exists and 127.0.0.1:8080 is free.
2. Create /opt/stacks/all-the-rest_spaces/data owned by 65532:65532 (0700)
   and write /opt/stacks/all-the-rest_spaces/.deploy-repository containing
   the single line `all-the-rest/spaces`.
3. Create /opt/stacks/all-the-rest_spaces/.env as a regular root:root 0600 file
   from .env.example with the real Authentik OIDC values:
   SPACES_OIDC_ISSUER, SPACES_OIDC_CLIENT_ID, SPACES_OIDC_CLIENT_SECRET,
   SPACES_OIDC_REDIRECT_URL=https://spaces.all-the.rest/auth/oidc/callback,
   SPACES_ADMIN_BOOTSTRAP_EMAIL. Never print or commit secret values.
   Verify interpolated variable NAMES only:
   docker compose -p all-the-rest_spaces -f /opt/stacks/all-the-rest_spaces/compose.yaml \
     --env-file /opt/stacks/all-the-rest_spaces/.env config --images
4. Add `all-the-rest/spaces deploy/compose.yaml env-required` to
   /etc/deploy-agent/allowed.repos, restart deploy-agent, and ensure the mirror
   /srv/deploy-agent/mirrors/all-the-rest_spaces exists with origin
   all-the-rest/spaces (required because the compose path is pinned).
5. Configure Caddy with all hostnames from docs/deployment.md § DNS and TLS,
   preserving the `Host` header on reverse_proxy 127.0.0.1:8080:
   spaces.all-the.rest, publish.reisinger.pictures, share.reisinger.pictures,
   publish.all-the.rest, share.all-the.rest, reisinger.pictures, all-the.rest.
   Run `caddy validate --config /etc/caddy/Caddyfile && systemctl reload caddy`.
6. Diagnose any remaining `500 {"error":"docker_failed"}` with the host
   deploy-agent log and `docker compose ... logs --tail=50 spaces`. The built-in
   /spaces-healthcheck sends `Host: spaces.all-the.rest` to /readyz (override via
   SPACES_HEALTHCHECK_HOST); host routing rejects unknown Host headers with 404.
7. Trigger the exact published tag:
   gh workflow run deploy.yml --ref main -f image_tag=b21d4f564e725c4ff45edb950d1c5d800b0931d8
   (or `-f image_tag=v0.1.0` for an explicit human-approved release rollout).
   Wait for the Deploy workflow and the deploy-agent to answer 204.

Production verification (after 204):
- curl -fsS https://spaces.all-the.rest/readyz
- Sign in via Authentik OIDC in a browser at https://spaces.all-the.rest,
  create a scoped MCP key in "MCP & API-Schlüssel", walk through projects,
  files/diff, snapshots/history, publish, protected share, keys, assets/GC.
- Run the 23-step acceptance suite against production (synthetic data only;
  the runner cleans up its synthetic projects and shares):
  go run ./cmd/spaces-acceptance \
    -base-url https://spaces.all-the.rest \
    -admin-host spaces.all-the.rest \
    -publish-host publish.reisinger.pictures \
    -share-host share.reisinger.pictures \
    -api-key "$SPACES_API_KEY"
- Run the browser suites against production where applicable
  (pnpm --dir frontend e2e) and record the results.
- Update docs/acceptance-report.md with the production evidence (real URLs,
  MCP endpoint, ChatGPT connection instructions, measured resource usage,
  backup/restore result, known limitations), then close #24, #26, #29 with
  `Closes #N` and a `Verify:` footer.

Open decisions to document if unresolved: final hostnames/certificates,
Authentik provider/client secrets, deploy-agent allowlist entry, and whether
Required Reviewers are configured for the `production` GitHub environment.
```

## What remains open (explicitly not executed here)

- Productive host provisioning: Caddy TLS sites/certificates, `.env` with
  Authentik OIDC secrets, `webnet`, `data` ownership, allowlist/mirror.
- Productive `Deploy` workflow success (last host response: `500 docker_failed`).
- Productive 23-step MCP+REST acceptance run and productive browser walkthrough.
- Issues `#24`, `#26`, `#29` stay open as the tracked handover items.
