# Resource Benchmarks

## Targets

| Metric | Target |
|---|---|
| Idle RSS | < 32 MiB |
| Typical-use RSS | < 64 MiB |
| Idle CPU | ~0 % |
| RAM vs file size | bounded (streaming, fixed buffers) |
| Production image | minimal (static Go binary + embedded UI) |
| Startup time | minimal |
| Build temporary RAM | low |

## Measurement method

`scripts/bench.sh` runs reproducible Go benchmarks and measures peak RSS with
`/usr/bin/time -v` (or `/proc/<pid>/status` `VmHWM`). Commands:

```sh
./scripts/bench.sh
go test -bench=. -benchmem ./internal/...
```

Covered scenarios: idle, project listing, static delivery, large file transfer,
concurrent downloads, snapshot creation, deduplication, DB size, build artifacts/cache.

## Measured results

Measured with `./scripts/bench.sh` at 2026-12-24T10:41:01Z.
Environment: Linux x86_64, 4 CPUs, MemAvailable=4845508 kB, go1.27.5,
commit `1aaf03d` with review fixes applied, `spaces:test` image built with
`Dockerfile` (`golang:1.27-alpine` -> `gcr.io/distroless/static-debian12:nonroot`).
Individual runs vary with host load; re-run `./scripts/bench.sh` for a fresh table.

| Scenario | Measurement | Environment |
|---|---|---|
| Build (static binary) | 2295 ms, 14684320 bytes (`CGO_ENABLED=0`) | Linux x86_64, 4 CPUs, go1.27.5 |
| Build temporary RAM | NOT MEASURED (`/usr/bin/time -v` unavailable; `/proc` VmHWM used for the server) | Linux x86_64, 4 CPUs |
| Build artifacts/cache | binary=14684320 B, GOCACHE=1355988992 B | Linux x86_64, 4 CPUs, go1.27.5 |
| Production image size | `spaces:test` = 35169299 bytes (~35.2 MB, nonroot 65532:65532) | Docker 29.10.2, distroless static |
| Startup time (`/readyz`) | 130 ms | Linux x86_64, 4 CPUs, go1.27.5 |
| Idle RSS / peak VmHWM | 14056 / 14056 kB (< 32 MiB target) | `/proc/<pid>/status`, 5 s idle |
| Idle CPU (5 s window) | 0.000 % | `/proc/<pid>/stat`, 5 s idle |
| Static delivery (embedded UI `/`) | 200, 0.003771 s, 457 B | `Host: spaces.all-the.rest`, loopback |
| Health endpoints | `/healthz`: 200, 0.000475 s, 3 B; `/readyz`: 200, 0.000645 s, 6 B | loopback |
| DB size after startup | `spaces.db`=4096 B, `-wal`=284312 B, `-shm`=32768 B | fresh data dir, WAL mode |
| Project listing (HTTP) | NOT MEASURED (set `SPACES_BENCH_TOKEN` for a live authenticated fixture) | — |
| Project listing (Go benchmark) | `BenchmarkProjectListing-3`: 446034 ns/op, 69344 B/op, 702 allocs/op | `go test -bench=. -benchmem -run='^$' ./...` |
| Large transfer (Go benchmark) | `BenchmarkLargeFileStreaming-3`: 45630070 ns/op, 367.68 MB/s, 34414 B/op, 21 allocs/op | `go test -bench=. -benchmem -run='^$' ./...` |
| Concurrent downloads | NOT MEASURED (no matching Go benchmark or live fixture yet) | — |
| Snapshots (Go benchmark) | `BenchmarkSnapshotCreation-3`: 4801837 ns/op, 46155 B/op, 293 allocs/op | `go test -bench=. -benchmem -run='^$' ./...` |
| Deduplication (Go benchmark) | `BenchmarkDeduplication-3`: 8649664 ns/op, 516621 B/op, 6198 allocs/op | `go test -bench=. -benchmem -run='^$' ./...` |

The 23-step end-to-end acceptance suite (`go run ./cmd/spaces-acceptance`)
passes all steps on a local production-equivalent installation. Typical-use RSS
(< 64 MiB) under a realistic multi-tenant workload is not yet measured; only
idle and startup numbers above are verified.
