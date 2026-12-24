# ADR-001: Go, SQLite, Svelte 5 and embedded frontend

**Status:** Accepted (2026-12-24)

## Context
Target is an extremely low-resource, self-hosted platform with one binary, one container,
one data directory. No Node.js runtime, Redis, external DB or object store in production.

## Decision
- Go ≥1.27 with standard library preferred; `modernc.org/sqlite` (pure Go, CGO-free) for a
  static scratch/distroless image and simple cross-compilation.
- SQLite WAL mode, versioned forward-only embedded SQL migrations, bounded connection pool.
- Svelte 5 (Runes) + TypeScript compiled to static assets during build and embedded via
  `go:embed`.
- Official `modelcontextprotocol/go-sdk` with Streamable HTTP for MCP.

## Consequences
Pure-Go SQLite is slightly larger than CGO/musl SQLite but avoids toolchain coupling and
keeps builds reproducible with low memory. Single-process design keeps idle RSS low; all
heavy operations stream.
