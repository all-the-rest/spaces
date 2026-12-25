# ADR-008: Random-URL MCP secret authentication

**Status:** Accepted (2026-12-25)

## Context
ChatGPT custom connectors and the Blood CLI need a simple copyable credential
without OAuth setup, matching Portal's random MCP URL UX. The user explicitly
requested MCP-style random URLs instead of OAuth/opaque Bearer-only onboarding,
while standard MCP clients must keep working via Bearer and OAuth.

## Decision
- Each MCP key is reachable at `https://spaces.all-the.rest/mcp/<64-hex-secret>`.
  The path secret is authoritative: wrong URL secrets never fall back to a Bearer
  header or session cookie. `/mcp` still accepts `Authorization: Bearer <secret>`,
  OAuth tokens and browser sessions.
- Secrets remain 256-bit random values stored as SHA-256 hashes for authentication.
  Creation also stores an AES-256-GCM ciphertext in `mcp_keys.secret_ciphertext`,
  encrypted with a 256-bit key in `$SPACES_DATA_DIR/mcp-secrets.key` (0600). The
  key is included in backups. A corrupt key file always fails startup; a missing
  key file fails startup when the database already stores ciphertexts (fresh
  databases create the key), so a lost key can never silently rotate and orphan
  stored secrets. Corrupt, hash-mismatched, legacy, expired or revoked
  ciphertexts fail closed.
- Creation returns the key and full URL once with `Cache-Control: no-store`; list
  responses only expose `secret_available`. `POST /api/v1/keys/{id}/secret` reveals
  the URL only to browser-session principals with admin management authority —
  delegated MCP-key/OAuth credentials are refused (uniform 404), so a read-only
  token can never escalate to a higher-scope key's secret. It records an audit
  row (`mcp_key_reveals`: key, user, TCP peer address, time; never the secret;
  forwarded headers are not trusted), rate-limits to 10/minute with `429` +
  `Retry-After` (single constant in core), is `no-store`, and audit rows are
  pruned after 90 days by the central expired-resource cleanup. Repeated
  copying is supported in
  the UI without re-revealing.
- The admin UI groups scopes into read/write/admin permission pickers with
  descriptions and select-all/group toggles, and provides a Portal-style reveal
  modal with repeatable copy buttons.
- The Blood CLI accepts `login --url <MCP URL>`, `SPACES_MCP_URL` or
  `SPACES_API_KEY` containing a URL, extracts server + secret and uses the secret
  as Bearer for `/api/v1`; opaque legacy `--key` credentials remain supported.
- OAuth form POSTs with `Origin: null` are accepted only when a valid CSRF token
  is present (browsers send `Origin: null` under `Referrer-Policy: no-referrer`).
  Cross-site non-null origins and missing CSRF tokens remain forbidden.

## Consequences
- A permanent secret appears in the MCP URL; treat URLs like passwords: never log,
  never place in public chats/tickets, revoke immediately if leaked. URL secrets are
  exposed to any intermediary/proxy logs that record full paths, so edge access logs
  must avoid path capture for `/mcp/*`. MCP responses and admin responses are `no-store`.
- Backups contain `mcp-secrets.key` next to `spaces.db`; both must be protected and
  restored together. A database-only copy still cannot decrypt reveal ciphertexts.
- Existing legacy keys remain authenticatable via Bearer but require re-creation to
  gain copyable URL reveal.
