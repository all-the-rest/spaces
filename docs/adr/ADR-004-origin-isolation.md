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

## Consequences
Browser isolation is defense in depth, not a substitute for server-side authorization:
every direct file request re-checks the publication/share entitlement.
