# ADR-006: Blood CLI, Go server

**Status:** Superseded 2026-12-25 (Accepted 2026-12-24)

## Context
The user asked to evaluate Blood (https://blood-lang.org/) for a CLI while requiring
production network communication to use established, battle-tested components. The
2026-12-24 experiment (`docs/blood-experiment.md`) recommended Go, so the first
production CLI was written in Go. On 2026-12-25 the user explicitly decided to use
Blood for the production CLI despite its alpha status, requiring feature parity with
the Go CLI, and to remove the Go CLI once parity was verified (#43, #45).

## Decision
The deployment protocol is language-independent (relative paths + SHA-256 manifest,
missing blobs, upload sessions, atomic commit) and is shared by the Go server and the
CLI. `cmd/spaces-blood-cli/` is now the sole Spaces CLI; `cmd/spaces-cli/` was removed
after independent verification confirmed command, manifest/MIME/hash and retry parity.

## Consequences
- The CLI build requires Blood 0.0.22 and Clang 16+; local validation is focused
  (`blood check`, `blood test`, `blood build`, `--version`/`--help`); the Go,
  frontend and E2E suites run in CI (Blood 0.0.22 + Clang 16+ is a local build
  prerequisite, with no Blood compiler job in CI).
- Blood v0.0.22 is pre-alpha with no backward compatibility before 1.0; `std.crypto`
  and `pkg/tls` are explicitly unaudited. This is an accepted user risk, not an
  endorsement of Blood's cryptography for production security.
- Known non-parity limitations remain documented in `docs/blood-cli.md`: 64 MiB
  buffered per-file upload cap, interactive login without echo suppression, and
  simplified tabular output. The Go server (not the CLI) terminates HTTPS.
