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
- `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`,
  `Cache-Control: private, no-store` for protected content.
- No server-side execution of uploaded files; only safe static MIME types are delivered.

## Consequences
Browser isolation is defense in depth, not a substitute for server-side authorization:
every direct file request re-checks the publication/share entitlement.
