# ADR-004: Origin isolation for untrusted uploaded content

**Status:** Accepted (2026-12-24)

## Context
Uploaded HTML and JavaScript are untrusted and may be authored by third-party agents.
They must not be able to reach management APIs, MCP or other projects' content.

## Decision
- Dedicated publishing origins (`publish.*`, `share.*`) separate from `spaces.all-the.rest`.
- Different workspace domains and per-project namespacing provide origin-level separation;
  responses carry strict CSP profiles (`static` disallows scripts, `interactive` uses
  sandbox-style restrictions, `confidential` forbids external fetches and sets `noindex`).
- `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY` (except on allowlisted publish
  responses, see below), `Referrer-Policy: no-referrer`, `Cache-Control: private, no-store`
  for protected content.
- Published pages may optionally be embedded in an iframe on an explicit per-workspace
  `frame_ancestors` allowlist of exact HTTPS origins (`https://host[:port]`; `http://`
  additionally in `SPACES_DEV`); empty means framing denied. Only the publish origin
  uses this allowlist; admin and share origins always keep `frame-ancestors 'none'`.
  `X-Frame-Options: DENY` is omitted **only** on publish responses with a non-empty
  allowlist because that legacy header cannot express an origin allowlist (and would
  deny the permitted frames); CSP `frame-ancestors` enforces the allowlist instead.
  The current Caddy `(security_headers)` snippet does not set `X-Frame-Options`, so
  no Caddy change is required; a custom edge snippet must not re-add
  `X-Frame-Options: DENY` on publish hosts.
- No server-side execution of uploaded files; only safe static MIME types are delivered.
- Single controlled same-origin framing exception: on `share.*`, the Spaces-generated
  trusted live-preview viewer at `/live/<token>/` embeds `/live/<token>/content/` with the
  exact sandbox `sandbox="allow-same-origin allow-scripts"` — deliberately without
  `allow-forms` or `allow-top-navigation`. Only the content response omits
  `X-Frame-Options` and sets `frame-ancestors 'self'` (plus `script-src 'self'`,
  `form-action 'none'` and `private, no-store`), so cross-origin framing remains blocked
  while the preview runs same-origin scripts like publish and share (owner-accepted:
  same-origin framed JS can access the viewer page; the live token is already in the
  frame URL). The content CSP also carries `sandbox allow-scripts allow-same-origin`
  so the restrictions survive iframe-attribute removal. Only `interactive` and
  `confidential` projects run scripts in preview; `static` and empty/unknown
  profiles fail closed (`script-src 'none'`, no `allow-scripts`), matching publish. **Operators must not re-add a global
  `X-Frame-Options: DENY` on `/live/<token>/content/` at the edge**, as that would break
  the live preview while CSP `frame-ancestors 'self'` already enforces the restriction.
  The viewer itself keeps `X-Frame-Options: DENY`, `frame-ancestors 'none'`,
  `connect-src 'self'` and SSE; viewer, content and event requests require a
  login-minted 24-hour grant, delivered as an HttpOnly cookie to `share.*` through an
  admin-origin handoff. The handoff grant is single-use and burned in exchange for a
  rotated cookie credential; both are bound to the preview workspace's share host.
  OIDC login returns through a validated local path to resume
  the handoff. Live tokens no longer expire; revocation remains immediate. Admin, API and
  MCP origins continue to deny all framing. An open SSE stream ends at the earliest of
  the access-grant expiry, any legacy live-token expiry, or the 30-minute stream cap;
  revocation is re-checked on revision notification. Old revoked live-preview rows and
  expired grants are purged by central cleanup. Published pages are never rewritten by
  the server; opt-in reload notifications use the static `/__spaces/reload.js` helper.

## Consequences
Browser isolation is defense in depth, not a substitute for server-side authorization:
every direct file request re-checks the publication/share entitlement.
