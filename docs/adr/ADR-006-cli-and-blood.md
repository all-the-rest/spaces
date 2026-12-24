# ADR-006: Go production CLI, separate Blood experiment

**Status:** Accepted (2026-12-24)

## Context
The user asked to evaluate the Blood programming language (https://blood-lang.org/) for a
CLI prototype while requiring production network communication to use established,
battle-tested components.

## Decision
The deployment protocol is language-independent (manifest, missing blobs, atomic commit).
The production CLI is implemented in Go using the standard library. An experimental
Blood prototype lives in `experiments/blood-cli` (or a documented feasibility report if
the toolchain is unusable) and never blocks the server release.

## Consequences
No release risk from an immature compiler; the experiment is documented with measured
criteria (stability, HTTP/TLS/FS/hashing, cross-compilation, binary size, RAM, build time).
