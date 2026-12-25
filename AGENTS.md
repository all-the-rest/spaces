# Spaces — Project Rules

Rules of this level. Rules affecting only one directory belong in that directory's
`AGENTS.md`; it is loaded when a file from it is read.

A plan in `docs/plans/` starts with `**Status:** Plan | In Arbeit | Done |
Empfehlung, nicht implementiert`.

## Language & Purpose

- Code, comments, docs and AGENTS.md: EN (German technical terms allowed in docs); Admin UI: EN + DE (bilingual, DE default, switchable).
- Spaces is a resource-efficient, self-hosted, multi-tenant platform for static websites with Remote MCP as primary interface.
- No domain-specific requirements for website content or design.

## Open Work & Documentation

- **GitHub Issues are the tracker**: open work, review notes and session tracking live in issues and milestones, never in a local todo file.
- Commits reference issues (`Closes #N` / `Refs #N`) and carry a `Verify:` footer.
- `docs/` = permanent target state (architecture, ADRs, data model, API contracts, privacy, deployment, benchmarks). `docs/plans/` = time-bound plans with a status line.
- Facts from code/data are generated and checked by a drift gate; rationale is hand-written (hidden skill `generated-docs`).

## DoD — Tests per Stack

- Backend (Go): `go test ./...` — unit and integration tests for every core function.
- Frontend (Svelte 5/TS): `svelte-check`, `vitest run`.
- UI/End-to-End: Playwright with `{ tag: [...] }` (`@smoke` critical path, `@regression` before deploy, `@feature:<name>` for features).
- Bugfixes need a regression test; refactorings without new tests must be justified.
- Patch/diff, blob, snapshot, release and dedup logic need explicit conflict, negative and persistence tests.

## Quality Gates

| Gate | Command |
|---|---|
| Go format / vet / build | `gofmt -l .` (empty), `go vet ./...`, `go build ./...` |
| Backend tests | `go test -race ./...` |
| MCP parity | `go test ./internal/parity -run TestMCPParity -v` |
| Frontend | `pnpm --dir frontend check && pnpm --dir frontend test` |
| Gates | `ratchet check --tier fast -q` |
| Image | `docker build -t spaces:test .` |
| E2E | `pnpm --dir frontend e2e` |

Canonical agent-rule gates: `ratchet.config.jsonc` (`{"preset":"agent-rules"}`), `ratchet.baseline.json`, `.githooks/pre-commit`, CI job `ratchet`.
No `any`, `@ts-ignore`, `eslint-disable`; validate every search/replace; no pre-existing errors; max. 3 fix attempts, then escalate to the user.

## Resource & Security Rules

- Target: <32 MiB RSS idle, <64 MiB typical, near-zero idle CPU, small production image, minimal startup time.
- Stream large files; never load them fully into RAM.
- No permanent polling loops, per-project daemons or unnecessary background processes; central on-demand scheduler.
- One server binary, one application container, one persistent data directory, one SQLite database (WAL), no Node/Redis/object storage in production.
- Uploaded HTML/JS is untrusted; separate management/API/MCP from `publish.*`/`share.*`; never publicly cache protected content.
- No telemetry, no external fonts/CDNs, no credentials/tokens in logs.
- Privacy: self-hosting, data-minimized logs, configurable retention, export/deletion, documented dedup/GC semantics.

## Commit & Review Flow

Build-Verify-Flow (hidden skill `build-verify`): Pull → implement → one commit → review of the unpushed range by another agent → amend if needed → push + CI. `Verify:` footer with concrete gate results; no gate change in the same commit as product code.
The Blood CLI (`cmd/spaces-blood-cli/`) uses the language-independent deployment protocol (relative paths + SHA-256 manifest, missing blobs, atomic commit) shared with the Go server.
