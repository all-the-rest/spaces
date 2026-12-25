# ADR-005: OIDC, opaque MCP keys and OAuth 2.1

**Status:** Accepted (2026-12-24); MCP URL-secret decision amended by [ADR-008](ADR-008-mcp-secret-urls.md) (2026-12-25)

## Context
Administration uses Authentik SSO; AI clients (ChatGPT, Codex) need simple, revocable
remote MCP access without leaking permanent credentials in URLs.

## Decision
- Admin: OIDC Authorization Code + PKCE (RS256 JWKS validation), opaque random session
  token stored hashed, HttpOnly/SameSite cookie, CSRF/origin checks; shared user pool.
- MCP: 256-bit random opaque keys (random `/mcp/<secret>` URL or Bearer), SHA-256 hashed at rest, granular scopes
  intersected with the user's roles on every call, expiry and immediate revocation;
  one-time setup link for initial enrollment.
- OAuth 2.1 authorization server endpoints for standard remote MCP clients, backed by
  Authentik where available and local short-lived codes/tokens.
- Short-lived single-use signed URLs for binary upload/download.

## Consequences
Temporary capability URLs carry no permanent credentials; MCP random URLs carry an opt-in permanent secret by explicit user decision (ADR-008) and are never logged. Reuses concepts from
`portal.reisinger.pictures` (`McpAccessTokenService`, `McpFileTransferService`,
`OidcService`) adapted to Go.
