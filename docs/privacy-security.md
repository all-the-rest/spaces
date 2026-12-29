# Privacy & Security Concept

## Scope and legal framing

Spaces is intended for self-hosted use, including an Austrian photography business
processing potentially sensitive personal data and photographs. The design follows
Privacy by Design and Privacy by Default. **Technical measures alone do not establish full
GDPR compliance**; the operator remains responsible for lawful basis, data subject rights,
retention decisions, processor agreements and risk assessment.

## Technical defaults

- Full self-hosting; no mandatory external transfer; no telemetry, analytics, external
  fonts or external CDNs in the admin UI.
- The application never sends project data to AI services by itself. Data leaves the host
  only when the operator connects an external AI client (ChatGPT, Codex), mail provider or
  reverse proxy; those transfers are outside Spaces' control and must be assessed by the
  operator.
- Data-minimized logging: request method/path/status and generic error codes only. Never
  log credentials, Bearer keys, random `/mcp/<secret>` path credentials, share tokens,
  signed URL parameters, passwords or file contents. The CLI redacts both Bearer values
  and `/mcp/<secret>` URL segments from error output.
- Recoverable MCP access URLs are opt-in random path secrets (`/mcp/<secret>`): each key's
  64-hex-char secret is stored as a SHA-256 hash for authentication plus an AES-256-GCM
  ciphertext encrypted with `mcp-secrets.key` (0600, outside SQLite) so admins can
  re-copy the URL through an audited, rate-limited (10/min) reveal endpoint (browser
  sessions only; delegated MCP/OAuth credentials are refused). List responses
  expose only `secret_available`; expired, revoked, legacy, corrupt or hash-mismatched
  rows fail closed and are never revealable. Reveal audit rows record key, user, TCP
  peer address and time (forwarded headers are not trusted), never the secret; they are
  pruned after 90 days by the central cleanup. Responses are `no-store`.
- Protected content is served with `Cache-Control: private, no-store`, `X-Robots-Tag: noindex`,
  and restrictive CSP. No public caching of protected resources.
- All origins send `X-Robots-Tag: noindex, nofollow, noarchive` by default, including
  admin, setup, MCP, password challenges and error responses. Only successfully
  delivered published files can opt out of this header:
  search-engine indexing is opt-in per deployment at publish time via UI, REST/MCP
  (`allow_indexing`) or CLI (`--allow-indexing true|false`). Omission inherits only from the active deployment of the same
  project and slug. New links and links published after unpublishing default to noindex.
  Rollback reactivates the preceding deployment of the same slug, restoring that predecessor's stored preference. The admin UI offers this action on the active deployment only when a predecessor exists and confirms its snapshot. Under a confidential
  profile, publishing or rolling back clears that preference on the activated deployment.
  Public caches must revalidate; a policy change changes the ETag even for identical bytes.
  Confidential profiles and all share/live-preview links always remain noindex, and no
  `robots.txt` is served.
- Session cookies: HttpOnly, SameSite=Lax, Secure in production, host-only; session values
  stored as SHA-256 hashes.
- Temporary upload files, abandoned upload sessions and upload/download URLs expire and
  are purged; temporary URLs carry no permanent credentials (MCP random URLs are the
  explicit opt-in exception above).
- Live-preview tokens are 256-bit random values stored only as SHA-256 hashes and do not
  expire; they can be revoked immediately. Viewing requires an authenticated user with
  project and file-read access. A 24-hour handoff grant is single-use and burned when
  exchanged for a rotated HttpOnly cookie credential scoped to the `share.*` preview
  path. Live viewer/content/events are served with
  `Cache-Control: private, no-store` and `X-Robots-Tag: noindex, nofollow, noarchive`.
  SSE ends at grant expiry (and is capped at 30 minutes); expired grants and live previews
  revoked for at least 90 days are removed by central cleanup.

## Confidentiality classifications

Optional per-workspace/project/asset classification:

| Level | Policy |
|---|---|
| GREEN | External sharing allowed |
| YELLOW | External sharing requires explicit confirmation |
| RED | External sharing technically blocked |
| UNCLASSIFIED | Workspace default policy |

Classification is evaluated for deduplication references, project copies, attached assets,
snapshots, rollbacks, direct file URLs and publications. Dedup does not bypass
classification: shared physical blobs remain subject to the strictest referencing policy's
access controls, and RED content cannot be exposed through a copy or share.

**Technical limit:** Spaces does not inspect newly generated or embedded files for hidden
personal data or re-classify derived content. Operators and agents must classify content
explicitly; a restrictive delivery profile for confidential workspaces disables external
requests and public indexing.

## Deletion and retention with deduplication

Deleting a project, snapshot, share or asset removes its manifest/authorization records.
Physical blob removal happens only during garbage collection when **no** live reference
remains in any working manifest, protected snapshot, deployment, share, asset version or
active upload session. Therefore a deleted project's bytes may persist while another
project references the same blob. This is expected dedup behavior and is reported in
`get_storage_stats` (logical vs physical vs reclaimable bytes).

- Configurable retention for snapshots, abandoned uploads, expired/revoked shares and
  inactive projects.
- Protected or shared snapshots are excluded from automatic pruning.
- Export (complete project zip/manifest + blobs, user/permission export) and deletion
  workflows are provided for data subject and operator requests.
- Backups are access-controlled, encrypted at rest by the operator's infrastructure and
  covered by the same retention and deletion policy; restore documentation describes
  re-establishing deleted-state invariants.

## Secure delivery

Uploaded HTML/JS is untrusted: no server-side execution, isolated origins (`publish.*`,
`share.*`), security profiles (`static`, `interactive`, `confidential`), CSP, no-sniff,
frame denial, and per-request authorization for every direct file request.

Live-preview SSE streams (`/live/<token>/events`, `/__spaces/events/<slug>`) carry only
revision or deployment IDs — never file contents, credentials or personal data — and are
bounded by a central subscription cap (64 per key, 128 total) plus a 15-second heartbeat.
The opt-in reload helper `/__spaces/reload.js` is served only on `publish.*` as trusted
static Spaces code (no cookies, tokens or external requests); pages using the `static`
CSP profile block it via `script-src 'none'`, while `interactive` and `confidential`
allow same-origin scripts.

## Operator decisions

- Which workspaces are confidential and which classification policy applies.
- Retention periods and backup schedule/access.
- Authentik application configuration, OIDC client secrets, allowed redirect URIs.
- Whether external AI clients are connected and which data they may receive.
- Reverse proxy/TLS certificate management and DNS.
