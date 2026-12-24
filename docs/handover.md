# Handover prompt — productive auto-deploy for both workspaces

Use the block below as a copy-paste prompt for an agent or operator with access
to the production host (`deploy.reisinger.pictures`, `85.215.43.58`) and Caddy.
It covers **both configured workspaces**: `all-the-rest` and `photography`
(`reisinger.pictures`).

```text
Task: Complete the productive auto-deploy and full acceptance of Spaces v0.1.0
for BOTH workspaces (`all-the-rest` and `reisinger.pictures`) via the GitHub
Actions pipeline. Do not build images manually and do not use SSH-based rollout;
the deploy-agent OIDC chain must succeed with HTTP 204.

Repository: https://github.com/all-the-rest/spaces (public)
Release: v0.1.0 (https://github.com/all-the-rest/spaces/releases/tag/v0.1.0)
Release commit: 735f3933814b4ed2414a18b924318474abf0fb63
Current main tip: <use `gh api repos/all-the-rest/spaces/commits/main --jq .sha`>
Public image: ghcr.io/all-the-rest/spaces:v0.1.0 (also :latest and :<sha>)
Auto-deploy chain docs: docs/deployment.md (hidden skill `github-deploy` at
  /projects/agents-skills/.agents/skills/github-deploy/SKILL.md)
Prior verification: docs/acceptance-report.md (23/23 MCP+REST steps and 2/2
  browser E2E passed on a production-equivalent local installation)

Workspaces that MUST both be configured and verified (built-in defaults in
internal/config/config.go, .env.example):
1. Workspace `all-the-rest`
   - base_domain: all-the.rest
   - publish_host: publish.all-the.rest  (public releases; permissive / interactive)
   - share_host: share.all-the.rest      (protected shares & private previews)
2. Workspace `photography`
   - base_domain: reisinger.pictures
   - publish_host: publish.reisinger.pictures (public releases; confirm / confidential)
   - share_host: share.reisinger.pictures     (protected shares & private previews)
Management origin (both workspaces):
   - spaces.all-the.rest (admin UI, /api/v1, /mcp, private preview)
   - SPACES_ADMIN_HOSTS=spaces.all-the.rest

Host prerequisites (exact commands in docs/deployment.md):
1. Docker network `webnet` exists and 127.0.0.1:8080 is free:
   docker network inspect webnet >/dev/null 2>&1 || docker network create webnet
2. STACK=/opt/stacks/all-the-rest_spaces
   mkdir -p "$STACK/data" && chown -R 65532:65532 "$STACK/data" && chmod 0700 "$STACK/data"
   printf '%s\n' 'all-the-rest/spaces' > "$STACK/.deploy-repository"
3. Create "$STACK/.env" as root:root 0600 regular file from .env.example:
   - SPACES_DEV=false
   - SPACES_ADMIN_HOSTS=spaces.all-the.rest
   - SPACES_WORKSPACES: keep the built-in default JSON containing BOTH workspaces
     (`all-the-rest` and `photography` with their publish_host/share_host values)
     or set an equivalent JSON with both workspaces explicitly.
   - Authentik OIDC: SPACES_OIDC_ISSUER, SPACES_OIDC_CLIENT_ID,
     SPACES_OIDC_CLIENT_SECRET, SPACES_OIDC_REDIRECT_URL
     (https://spaces.all-the.rest/auth/oidc/callback),
     SPACES_ADMIN_BOOTSTRAP_EMAIL.
   - Never print or commit secret values. Verify variable NAMES only:
     docker compose -p all-the-rest_spaces -f "$STACK/compose.yaml" \
       --env-file "$STACK/.env" config --images
4. Authentik: create application `spaces` with Authorization Code + PKCE
   provider (RS256, scopes openid/profile/email, client_secret_post or basic)
   and the exact redirect URI above; put the client credentials into .env.
5. Deploy-agent allowlist + mirror:
   echo 'all-the-rest/spaces deploy/compose.yaml env-required' >> /etc/deploy-agent/allowed.repos
   systemctl restart deploy-agent
   Ensure /srv/deploy-agent/mirrors/all-the-rest_spaces exists and its origin
   is all-the-rest/spaces (needed because the compose path is pinned).
6. Caddy / DNS / TLS — configure the FIVE Spaces hostnames for BOTH workspaces
   and preserve the Host header (Caddy reverse_proxy does by default); merge
   with existing Caddy config instead of overwriting, with separate site blocks
   per domain group so the `all-the.rest` and `reisinger.pictures` ACME certs
   stay independent:
   - spaces.all-the.rest
   - publish.all-the.rest, share.all-the.rest
   - publish.reisinger.pictures, share.reisinger.pictures
   Each needs DNS pointing to the VPS (85.215.43.58, or existing CNAME) and a
   valid ACME certificate. The apex domains `all-the.rest` (GitHub Pages) and
   `reisinger.pictures` (Cloudflare Pages) stay on their existing CDN certs and
   must NOT be added as Caddy sites. On this host Caddy runs as a container on
   `webnet`, so it reaches Spaces via `reverse_proxy spaces:8080` (network
   alias in `deploy/compose.yaml`; Spaces still publishes 127.0.0.1:8080 on the
   host), without `encode` so ETag/304/Range and confidential headers pass
   through unchanged. Example per-site block (explicit `header_up Host {host}`
   hardens Host preservation through rewrites/fallbacks):
     <hostname> {
         header -Server
         import security_headers
         reverse_proxy spaces:8080 {
             header_up Host {host}
         }
     }
   Add a catch-all `https://, http:// { respond "Not Found" 404 }` so unknown
   Host headers do not fall back to the first Spaces site.
   Roll out via `reisi007/caddyfile` (`.github/workflows/deploy.yml`, OIDC) or
   `docker exec caddy caddy validate --config /etc/caddy/Caddyfile &&
   docker exec caddy caddy reload --config /etc/caddy/Caddyfile`.
   Verify HTTPS for all 7 hostnames (curl -I https://<hostname>/readyz;
   management origin answers 200 ready, publish/share origins answer 404 on
   /readyz but serve their own routes, apex domains answer via their CDN).
   Previously all five Spaces hosts failed with
   `curl: (35) tlsv1 alert internal error` because Caddy had no site/cert.
7. Diagnose any remaining `500 {"error":"docker_failed"}` from the deploy-agent
   using host logs and `docker compose ... logs --tail=50 spaces`. Common causes:
   missing .env, unset DEPLOY_IMAGE_TAG, missing external webnet, port 8080
   already allocated. The built-in /spaces-healthcheck sends
   `Host: spaces.all-the.rest` to /readyz (override via SPACES_HEALTHCHECK_HOST);
   host routing rejects unknown Host headers with 404.

Trigger the rollout through GitHub ONLY (no manual rollout):
  gh workflow run deploy.yml --ref main -f image_tag=v0.1.0
  (or with the exact published 40-char SHA of main). Wait for 204 from the
  deploy-agent and confirm:
  curl -fsS https://spaces.all-the.rest/readyz

Production acceptance for BOTH workspaces (synthetic test data only; the runner
cleans up its synthetic projects and shares afterwards):
  export SPACES_API_KEY="<scoped key created in the admin UI under MCP & API-Schlüssel>"
  # Workspace all-the-rest:
  go run ./cmd/spaces-acceptance \
    -base-url https://spaces.all-the.rest \
    -admin-host spaces.all-the.rest \
    -publish-host publish.all-the.rest \
    -share-host share.all-the.rest \
    -workspace all-the-rest \
    -api-key "$SPACES_API_KEY"
  # Workspace photography (reisinger.pictures):
  go run ./cmd/spaces-acceptance \
    -base-url https://spaces.all-the.rest \
    -admin-host spaces.all-the.rest \
    -publish-host publish.reisinger.pictures \
    -share-host share.reisinger.pictures \
    -workspace photography \
    -api-key "$SPACES_API_KEY"
  Both runs must pass all 23 steps.

Browser workflow on https://spaces.all-the.rest:
  - Sign in via Authentik OIDC; first admin is SPACES_ADMIN_BOOTSTRAP_EMAIL.
  - Verify both workspace selectors (`all-the-rest` and `photography`),
    create/edit projects, files/diff, manual snapshot/history/restore,
    publication + rollback, private preview on share.<domain>, password-
    protected share + immediate revocation, confidential classification
    headers on the photography workspace, assets/GC, MCP keys.
  - Check real delivery on publish.all-the.rest, share.all-the.rest,
    publish.reisinger.pictures and share.reisinger.pictures (including
    no-store/noindex on confidential/protected content).

Finally:
  - Update docs/acceptance-report.md with production URLs, MCP endpoint,
    ChatGPT Remote-MCP connection instructions, test/CI results, measured
    resource usage, dedup/backup-restore results, and any limitations.
  - Close issues #24, #26 and #29 with `Closes #N` and a `Verify:` footer.
```

## Open items on this workstation

- Host provisioning, productive 23-step acceptance for both workspaces and the
  production browser walkthrough were completed and recorded in
  `docs/acceptance-report.md` (v0.1.0; `#24`, `#26`, `#29`).
- Follow-up fixes for the v0.1.0 observations (`#33`, `#34`, `#35`, `#36`) are
  released as `v0.1.1` and deployed to production (`Deploy` 51598172140,
  `image_tag=v0.1.1`). Re-verify the Domains/Stats views in an authenticated
  real browser on both workspaces, remove the v0.1.0-only Caddy/Authentik OIDC
  compatibility shims, and track `#37` (empty-snapshot manifest `null`).
