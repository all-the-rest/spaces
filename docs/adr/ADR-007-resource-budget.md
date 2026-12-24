# ADR-007: Resource budget and streaming discipline

**Status:** Accepted (2026-12-24)

## Context
Resource consumption has highest technical priority, both in production and during local
development/compilation.

## Decision
- Targets: <32 MiB RSS idle, <64 MiB typical, near-zero idle CPU, bounded RAM independent
  of file size, minimal image and startup time, low temporary build memory.
- All file transfers and hashing stream with fixed-size buffers; no full-file reads into RAM,
  no base64 binary payloads through the MCP context.
- On-demand central inactivity scheduler; no per-project goroutines or permanent pollers.
- SQLite WAL with bounded connection pool, prepared statements, indexes on lookup paths.
- Multi-stage Docker build, static Go binary in minimal runtime image.

## Consequences
Targets are measured, not asserted; `docs/resource-benchmarks.md` records values and test
environment. Deviations must be justified with measured data.
