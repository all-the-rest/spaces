# ADR-002: SHA-256 content-addressed file blobs

**Status:** Accepted (2026-12-24)

## Context
Many projects, snapshots, shares and assets contain identical files (logos, CSS, photos).
Identical content must be stored physically once without leaking information across tenants.

## Decision
Store immutable whole-file blobs keyed by SHA-256 under sharded directories, written
atomically via streaming temp file + rename. Manifests map relative paths to blob hashes.
Whole-file blobs first; chunk/delta deduplication only after real benchmark evidence.
Authorization never derives from blob hash knowledge alone; it always requires a permitted
manifest, share or asset version.

## Consequences
Simple and robust; large identical files dedupe perfectly. Small edits to huge files create
a new blob (revisit with chunking only if benchmarks justify it). GC must be reference-counted
and dedup-aware.
