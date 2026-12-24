# Architecture Overview

## Goals

1. Minimal runtime and build resource footprint (<32 MiB RSS idle target, <64 MiB typical).
2. One binary, one container, one persistent data directory, one SQLite DB (WAL).
3. Remote MCP as primary interface for autonomous agents; REST + UI share the same core.
4. Content-addressed immutable blobs with installation-wide deduplication.
5. Strict isolation of untrusted published HTML/JS from management, API and MCP.

## Component Map

```
                 +---------------------------+
   AI Agents --->| /mcp  (Go MCP SDK,        |
                 |        Streamable HTTP)   |
   Admin UI  --->| /     (embedded Svelte 5) |---> core service layer
   REST      --->| /api/v1 (OpenAPI 3.1)     |     (permissions + domain logic)
                 +---------------------------+              |
                                                            v
        +------------------------+            +-----------------------------+
        | SQLite (WAL, migrations)|<---------->| SQLite store (metadata,     |
        | data/spaces.db         |            | manifests, snapshots, auth) |
        +------------------------+            +-----------------------------+
                                                            |
                                                            v
        +------------------------+            +-----------------------------+
        | publish.<domain>/<slug>/|<-----------| blob store (SHA-256 files)  |
        | share.<domain>/<token>/ |  streaming| data/blobs/ab/<sha256>      |
        +------------------------+            +-----------------------------+
```

Host routing (single binary inspects `Host` header; all hostnames configurable):

| Host | Role |
|---|---|
| `spaces.all-the.rest` | Admin UI, `/api/v1`, `/mcp`, private preview |
| `publish.reisinger.pictures`, `publish.all-the.rest` | Public releases |
| `share.reisinger.pictures`, `share.all-the.rest` | Protected shares |
| `reisinger.pictures`, `all-the.rest` | Workspace base domains (redirect / metadata) |

## Data Model

```
installation
 └── workspace (base_domain, publish_host, share_host, classification_policy)
      ├── project (slug, publish_domain, publish_url, current_manifest_rev, group)
      │    ├── working manifest (path -> blob SHA-256, size, mime)
      │    ├── snapshots (immutable manifest + provenance + trigger + stats)
      │    ├── deployments (snapshot ref, slug, published_at, active flag)
      │    └── shares (token hash, password hash, expires_at, revoked_at, snapshot/deployment ref)
      ├── assets (versioned, tags, group, workspace_share flag)
      └── project_groups
 └── users (shared pool), memberships, oidc_identities, sessions, mcp_keys
```

Slugs are unique only within their URL namespace. Publishing URLs never include a
workspace prefix. Projects can be moved or copied between workspaces; copies reuse blobs.

## Blob Store & Deduplication

- Each file is an immutable blob named by SHA-256 of its content, stored under a 2-hex-char
  shard directory. Writes stream through a hasher to a temp file and commit atomically with
  `rename` (fsync before rename). Existing blobs are reused.
- All authorization happens through the project/workspace/asset manifest and share records,
  never by knowing a blob hash. A blob hash alone never grants read access.
- Garbage collection uses reference counting derived from live manifests, snapshots,
  deployments, shares, assets and active upload sessions; retention policies and protected
  snapshots are respected. Deletion removes only unreferenced blobs.
- Storage stats report logical bytes (sum of all file references), physical bytes (unique
  blobs), saved bytes, unique blob count, per-project bytes, history bytes, reclaimable bytes.

## Working State, Patches, Snapshots

- Writing files updates the working manifest transactionally (SQLite transaction + atomic
  blob writes). `PATCH` touches only explicitly listed paths; `SYNC` reconciles against a
  complete manifest.
- Diff/patch engine applies unified diffs and structured search/replace operations to text
  blobs with base-revision conflict detection; atomic all-or-nothing application; dry-run
  and `read_file_range` minimize agent context.
- One central on-demand scheduler checks projects with pending inactivity timestamps
  (no per-project goroutines, no polling loops). Default inactivity 5 min after the last
  real change; identical manifests do not create snapshots; snapshots are persisted as
  `snapshot_due_at` so a restart recovers pending work. Publishing snapshots automatically;
  protected/shared snapshots are never auto-pruned.

## Delivery & Isolation

- Management/API/MCP origins never serve user content; `publish.*` and `share.*` origins
  serve only immutable manifests with strict CSP and `X-Content-Type-Options: nosniff`.
- Per-project isolation uses dedicated hostnames/subpaths plus sandbox headers; security
  profiles: `static` (no JS), `interactive` (JS allowed, strict sandbox CSP),
  `confidential` (no external requests, noindex, no-store).
- Every direct asset request (images, CSS, JS) passes the same permission/share check as
  `index.html`. HTTP Range, ETag and conditional requests are supported via streaming.

## Auth & Authorizations

- Admin: Authentik OIDC Authorization Code + PKCE, local sessions (SHA-256 token hash in DB),
  origin/CSRF checks, common user pool, per-workspace memberships and granular scopes.
- MCP: opaque 256-bit random keys (SHA-256 stored), optional expiry, scope intersection
  with user roles on every call, optional OAuth 2.1 for remote clients, one-time setup link.
- Temporary upload/download URLs: short-lived, random, single-operation, single-use,
  revocable; no credentials in URLs or logs.

## Privacy & Confidentiality

See [`privacy-security.md`](privacy-security.md). Classification levels GREEN/YELLOW/RED/
UNCLASSIFIED are enforced at publication, sharing, copies, asset attachment, rollbacks and
direct file delivery; no automatic content inspection is claimed.
