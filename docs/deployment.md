# Deployment

Spaces runs as one static Go binary in one container with a single persistent
data directory (`/data`, SQLite in WAL mode, content-addressed `blobs/` and the
0600 `mcp-secrets.key` used only to encrypt recoverable MCP URL secrets). There
is no Node.js, Redis, external database or object store in production.

## Delivery chain (CI -> GHCR -> deploy-agent)

This chain implements the hidden skill **`github-deploy`**
(`/projects/agents-skills/.agents/skills/github-deploy/SKILL.md`): mandatory
serial order **GREEN CI on exact commit -> publish immutable image -> deploy
exactly that tag**, OIDC from `workflow_dispatch` only (the deploy-agent forbids
`event_name=workflow_run`), no push-triggered deploy and no retry on POST.

1. `.github/workflows/ci.yml` runs `gofmt`, `go vet`, `go build`, `go test -race`,
   pinned ratchet fast gates, Docker build/runtime smoke check, frontend and
   Playwright gates.
2. Only after `CI gate (push)` is green on an exact commit,
   `.github/workflows/release.yml` builds `Dockerfile` and publishes
   `ghcr.io/all-the-rest/spaces:<40-char-sha>` (plus `<version>` / `latest` for
   any valid `vMAJOR.MINOR.PATCH` tag or published release).
3. `release.yml` checks that `main` has not advanced and dispatches
   `.github/workflows/deploy.yml` via `workflow_dispatch` with `image_tag=<sha>`.
   `deploy.yml` mints an OIDC token (`audience=deploy-vps`) and POSTs
   `{stack:"all-the-rest_spaces", image_tag:"<sha>"}` to
   `https://deploy.reisinger.pictures/v1/deploy` (no retry).
4. The host deploy-agent fetches `main`, writes `deploy/compose.yaml` into
   `/opt/stacks/all-the-rest_spaces/compose.yaml`, sets `DEPLOY_IMAGE_TAG`, pulls
   the public image and runs `docker compose -p all-the-rest_spaces up -d --wait`.

### GHCR package visibility (hard requirement)

The deploy-agent pulls anonymously, so `ghcr.io/all-the-rest/spaces` **must be
public**. No CI job uses a job-level `container:` image (an anonymous pull
before the first step would fail with exit 125 if a package were private).
Check visibility in the GitHub org settings → Packages → `spaces` →
**Change visibility → Public** (the Packages API `PATCH` route can return 404
for some tokens; use the UI). Verify anonymous pull:

```sh
tok="$(curl -fsS 'https://ghcr.io/token?service=ghcr.io&scope=repository:all-the-rest/spaces:pull' | jq -r .token)"
curl -s -o /dev/null -w '%{http_code}\n' \
  -H "Authorization: Bearer $tok" \
  -H 'Accept: application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json' \
  "https://ghcr.io/v2/all-the-rest/spaces/manifests/v0.1.0"
```

`200` = public; `401`/`403` = set visibility to Public before deploying.

## Host prerequisites (one-time, owner only)

```sh
# External edge network used by Caddy and other stacks
docker network inspect webnet >/dev/null 2>&1 || docker network create webnet

STACK=/opt/stacks/all-the-rest_spaces
mkdir -p "$STACK/data"
chown -R 65532:65532 "$STACK/data"   # distroless nonroot uid/gid
chmod 0700 "$STACK/data"

# Ownership marker for a manually pre-created stack dir (before first deploy)
printf '%s\n' 'all-the-rest/spaces' > "$STACK/.deploy-repository"

# Environment file from .env.example; root:root 0600, regular file (no symlink)
install -m 0600 /dev/null "$STACK/.env"
# Copy .env.example values and set real OIDC secrets and admin bootstrap email.
chown root:root "$STACK/.env"
chmod 0600 "$STACK/.env"

# Deploy-agent allowlist (exact compose path + env-required)
echo 'all-the-rest/spaces deploy/compose.yaml env-required' >> /etc/deploy-agent/allowed.repos
systemctl restart deploy-agent

# Mirror required when a compose path is pinned
mkdir -p /srv/deploy-agent/mirrors/all-the-rest_spaces
git -C /srv/deploy-agent/mirrors/all-the-rest_spaces remote -v  # must point to all-the-rest/spaces
```

Check interpolated variables by NAME only, never print secret values:

```sh
docker compose -f "$STACK/compose.yaml" --env-file "$STACK/.env" config --images
```

## DNS and TLS (Caddy)

Spaces inspects the HTTP `Host` header to distinguish management from published
and shared origins, so the reverse proxy **must preserve `Host`** (Caddy's
`reverse_proxy` does by default). No TLS is terminated inside the container;
Caddy handles ACME certificates automatically for the five Spaces hostnames
below. The two apex domains remain on their existing CDN certificates and are
not served by this Caddy.

DNS (A / AAAA records to the VPS, or CNAME where appropriate):

| Hostname | Role | DNS / TLS |
|---|---|---|
| `spaces.all-the.rest` | Admin UI, `/api/v1`, `/mcp`, private preview | VPS / Caddy ACME |
| `publish.reisinger.pictures` | Public releases, workspace `photography` | VPS / Caddy ACME |
| `share.reisinger.pictures` | Protected shares, workspace `photography` | VPS / Caddy ACME |
| `publish.all-the.rest` | Public releases, workspace `all-the-rest` | VPS / Caddy ACME |
| `share.all-the.rest` | Protected shares, workspace `all-the-rest` | VPS / Caddy ACME |
| `reisinger.pictures` | Workspace `photography` base domain (redirect / metadata) | Cloudflare Pages / CDN cert (external) |
| `all-the.rest` | Workspace `all-the-rest` base domain (redirect / metadata) | GitHub Pages / CDN cert (external) |

Caddyfile snippet (merge with existing sites; separate site blocks keep ACME
certificates independent for the `all-the.rest` and `reisinger.pictures` domains
and preserve `Host`). On this production host Caddy itself runs in a container on
`webnet`, so it reaches the Spaces container via the `spaces` network alias;
`reverse_proxy` preserves the `Host` header either way (a host-local Caddy uses
`127.0.0.1:8080`). The apex domains `all-the.rest` (GitHub Pages) and
`reisinger.pictures` (Cloudflare Pages) stay on their existing CDN certificates
and are deliberately not added as Caddy sites:

```caddyfile
spaces.all-the.rest {
    header -Server
    import security_headers
    reverse_proxy spaces:8080 {
        header_up Host {host}
    }
}

publish.all-the.rest, share.all-the.rest {
    header -Server
    import security_headers
    reverse_proxy spaces:8080 {
        header_up Host {host}
    }
}

publish.reisinger.pictures, share.reisinger.pictures {
    header -Server
    import security_headers
    reverse_proxy spaces:8080 {
        header_up Host {host}
    }
}

# Unknown Host headers must not fall back to the first Spaces site.
https://, http:// {
    respond "Not Found" 404
}
```

Reload Caddy after changing the Caddyfile: `caddy validate --config /etc/caddy/Caddyfile && systemctl reload caddy` (containerized Caddy: `docker exec caddy caddy validate --config /etc/caddy/Caddyfile && docker exec caddy caddy reload --config /etc/caddy/Caddyfile`, or deploy the `reisi007/caddyfile` stack via its own GitHub Actions pipeline).
Verify TLS and headers for every hostname: `curl -I https://spaces.all-the.rest/readyz`.
For the complete operator prompt covering both workspaces, see `docs/handover.md`.

### iframe embedding allowlist (publish origins only)

To allow specific parent sites to embed published pages, add exact HTTPS origins
(`https://host[:port]`, no wildcards or paths) to `frame_ancestors` on the desired
workspace object in `$STACK/.env` (`SPACES_WORKSPACES`) and restart the container.
Empty/absent `frame_ancestors` denies framing (`X-Frame-Options: DENY` and CSP
`frame-ancestors 'none'`). With a non-empty allowlist, Spaces omits
`X-Frame-Options` on publish responses only and enforces the list via CSP
`frame-ancestors`; admin and share sites always deny framing.

The current Caddy `(security_headers)` snippet sets only
`Strict-Transport-Security`, `X-Content-Type-Options` and `Referrer-Policy`, so it
does not add `X-Frame-Options` and **no Caddy change is required**. If a custom edge
snippet adds `X-Frame-Options: DENY`, remove or omit it for publish sites
(e.g. `header -X-Frame-Options` in those site blocks) so it does not override the
allowlist; admin and share sites keep `DENY`.

### Patching non-secret env variables

`scripts/patch-env.sh` patches allowlisted, non-secret variables of the
production stack on the host:

```sh
Usage: patch-env.sh KEY VALUE [--stack-dir DIR] [--no-restart]
# Default DIR: /opt/stacks/all-the-rest_spaces
```

Allowlist: **only** `SPACES_WORKSPACES` and `SPACES_ADMIN_HOSTS`; every other
key (in particular all `SPACES_OIDC_*` secrets) is rejected. The script verifies
that the caller owns `.env` (uid/gid match, normally root:root), that `.env` is a
regular file with mode 0600, and that `.deploy-repository` contains
`all-the-rest/spaces`. `SPACES_WORKSPACES` must be a strict, non-empty JSON array
of workspace objects with the five required string fields (`id`, `name`,
`base_domain`, `publish_host`, `share_host`), only the optional fields
`classification_policy`, `security_profile`, `frame_ancestors`, unique ids and
exact HTTPS origins in `frame_ancestors`; `SPACES_ADMIN_HOSTS` must be
comma-separated hosts without whitespace. Validation fails closed before any
file is changed.

Before replacing `.env`, the script copies it to
`.env.patch-backup.<UTC stamp>` (mode 0600) in the same directory, writes the new
content to a 0600 temp file in that directory preserving every other line
byte-for-byte, applies `mv -f`, and re-checks mode 0600. It prints only variable
names, the backup path, status and a rollback hint
(`cp <backup> .env && docker compose ... up -d --wait`) — **never** a value or
secret. By default it restarts the stack
(`docker compose -p all-the-rest_spaces -f "$STACK_DIR/compose.yaml" up -d --wait`)
and checks `/readyz` with `Host: ${SPACES_HEALTHCHECK_HOST:-spaces.all-the.rest}`;
`--no-restart` skips that step.

**Why host-side patching:** `/v1/deploy` accepts GitHub Actions OIDC
(`audience=deploy-vps`), but `/v1/env/<stack>` on `https://deploy.reisinger.pictures`
is behind Authentik Outpost. A probe with an Actions OIDC Bearer token returned
HTTP 302 to Authentik authorize for both `PATCH` and `PUT`, so GitHub Actions
cannot patch env directly without host-side Outpost changes. Use
`scripts/patch-env.sh` on the host, or an Authentik-authenticated
`PUT /v1/env/all-the-rest_spaces`.

To enable iframe embedding once an operator has explicit user approval, add the
approved exact origin(s) to `frame_ancestors` of the chosen workspace while
keeping all other lines/fields intact (placeholder
`https://parent.example` — replace with the approved origin):

```sh
sudo bash scripts/patch-env.sh SPACES_WORKSPACES \
  '[{"id":"photography","name":"Workspace Photography","base_domain":"reisinger.pictures","publish_host":"publish.reisinger.pictures","share_host":"share.reisinger.pictures","classification_policy":"confirm","security_profile":"confidential","frame_ancestors":[]},{"id":"all-the-rest","name":"Workspace All the Rest","base_domain":"all-the.rest","publish_host":"publish.all-the.rest","share_host":"share.all-the.rest","classification_policy":"permissive","security_profile":"interactive","frame_ancestors":["https://parent.example"]}]'
```

**No origins are enabled by default, and none are enabled by current decision
(2026-12-24).** This example documents the supported mechanism only; see
`docs/iframe-handover.md` for the operator handover prompt.

## Authentik OIDC setup

1. In Authentik: **Applications → Applications → Create** (`spaces`).
2. **Providers → OAuth2/OpenID Provider**: type Authorization Code, client
   authentication method `client_secret_post` or `client_secret_basic`, signing
   key RS256, scopes `openid`, `profile`, `email`.
3. Redirect URI (exact match):
   `https://spaces.all-the.rest/auth/oidc/callback`.
4. Copy client ID and client secret into `$STACK/.env`:

```dotenv
SPACES_OIDC_ISSUER=https://auth.reisinger.pictures/application/o/spaces/
SPACES_OIDC_CLIENT_ID=<authentik-client-id>
SPACES_OIDC_CLIENT_SECRET=<authentik-client-secret>
SPACES_OIDC_REDIRECT_URL=https://spaces.all-the.rest/auth/oidc/callback
SPACES_ADMIN_BOOTSTRAP_EMAIL=<first-admin@example.com>
```

Spaces uses standard OIDC discovery: it reads
`<SPACES_OIDC_ISSUER>/.well-known/openid-configuration` (trailing slashes are
tolerated) and takes `authorization_endpoint`, `token_endpoint` and `jwks_uri`
from that document. No hardcoded `/authorize`, `/token` or `/jwks` path is
required, so platform-native Authentik endpoints and an `iss` claim with a
trailing slash work out of the box — no Caddy rewrites or `iss` scope-mapping
shims are needed. Discovery metadata is cached in memory for 5 minutes;
discovered endpoints must share the configured issuer's scheme and host, and
the ID token's `iss` must still match the configured issuer (modulo a trailing
slash). User subjects use the canonical discovered issuer (`<issuer>|<sub>`).

OIDC is enabled iff `SPACES_OIDC_ISSUER` is set; omit all four `SPACES_OIDC_*`
values to keep OIDC disabled (only intended for isolated local development).
`SPACES_DEV` must remain `false` in production.

## Deploy a known-good image

```sh
gh workflow run deploy.yml --ref main -f image_tag=<40-char-sha>
```

Wait for OIDC authorization in the `production` environment if a reviewer gate
is configured, then verify:

```sh
docker compose -p all-the-rest_spaces -f /opt/stacks/all-the-rest_spaces/compose.yaml ps
curl -fsS https://spaces.all-the.rest/readyz
docker compose -p all-the-rest_spaces -f /opt/stacks/all-the-rest_spaces/compose.yaml logs --tail=50 spaces
```

The compose file binds `127.0.0.1:8080:8080` only, runs as uid/gid `65532`,
uses `read_only: true` plus a small `/tmp` tmpfs, drops all capabilities, caps
memory/logs, and sets a `/readyz` healthcheck. See `docs/update.md` and
`docs/rollback.md` for rollout and recovery steps.

## Troubleshooting `500 {"error":"docker_failed"}`

The deploy-agent returns `docker_failed` when `docker compose pull` or
`docker compose up -d --wait` fails on the host. Check in this order:

1. Run `docker compose -p all-the-rest_spaces -f /opt/stacks/all-the-rest_spaces/compose.yaml --env-file /opt/stacks/all-the-rest_spaces/.env config --images`
   and inspect the exact compose error (missing `.env`, unset `DEPLOY_IMAGE_TAG`,
   missing external `webnet`, port `127.0.0.1:8080` already allocated).
2. Anonymous registry pull from the host:
   `docker pull ghcr.io/all-the-rest/spaces:v0.1.0` (package must be public).
3. Check the container log after an `up` attempt:
   `docker compose -p all-the-rest_spaces -f /opt/stacks/all-the-rest_spaces/compose.yaml logs --tail=50 spaces`.
   The built-in `/spaces-healthcheck` sends `Host: spaces.all-the.rest` to
   `/readyz` (override with `SPACES_HEALTHCHECK_HOST`) because host routing
   rejects unknown Host headers with 404.
4. If Caddy has no site/certificate for the Spaces hostnames, TLS handshakes
   fail with `curl: (35) tlsv1 alert internal error` even when the container is
   healthy; configure the Caddyfile as in § DNS and TLS.

Once the host prerequisites are met, no manual image build or SSH rollout is
needed: push to `main` (or run `gh workflow run deploy.yml --ref main -f
image_tag=<published-sha>`) and the GitHub pipeline performs the complete
OIDC rollout automatically.
