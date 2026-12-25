# Blood language experiment (2026-12-24)

**Status:** Done — historical experiment (2026-12-24). Its recommendation to keep Go for
the production CLI was superseded on 2026-12-25 by the user decision to implement
`cmd/spaces-blood-cli/` and retire `cmd/spaces-cli/` (#43, #45); see ADR-006.
**Scope:** `experiments/blood-cli/` is an isolated prototype; it does not affect the Go
server, the Blood CLI, CI, or the release. Measurements below are historical.

## Research sources

- <https://blood-lang.org/> — "early pre-alpha. cryptography and TLS are unaudited. do not use them in production."
- <https://github.com/anomalyco/blood> — README warning: "Blood is early pre-alpha and will change a lot, with no backward compatibility before 1.0"; 8.2k stars, 1.3k issues, 323 PRs, no outside PRs accepted, MIT license.
- <https://raw.githubusercontent.com/anomalyco/blood/HEAD/tools/install/install.sh> — installer v0.0.22, SHA-256 verified archive extraction.
- <https://raw.githubusercontent.com/anomalyco/blood/HEAD/skills/blood/SKILL.md> — `v0.0.22` syntax, `std` signatures, pre-alpha crypto/TLS warning.
- <https://raw.githubusercontent.com/anomalyco/blood/HEAD/docs/targets.md> — supported `--target` triples.
- <https://raw.githubusercontent.com/anomalyco/blood/HEAD/pkg/http/README.md>,
  <https://raw.githubusercontent.com/anomalyco/blood/HEAD/pkg/tls/README.md> — HTTP client/server and TLS 1.3 capabilities and audit status.

## Toolchain installation on linux-amd64 (feasible, with a Clang 16 prerequisite)

Host baseline: `Linux x86_64`, glibc 2.36, `Debian clang version 14.0.6`, Go 1.27.5,
`MemAvailable: 4248664 kB`.

```sh
curl -fsSLO https://github.com/anomalyco/blood/raw/HEAD/tools/install/install.sh
TMPDIR=/tmp/opencode sh install.sh --root /tmp/opencode/blood-root
# Downloading blood 0.0.22 (linux-x86_64) from anomalyco/blood...
# Installed blood 0.0.22 to /tmp/opencode/blood-root/toolchains/v0.0.22
/tmp/opencode/blood-root/bin/blood --version
# blood 0.0.22 (#22a8a91f, store vintage #97d9c993)
```

First native build failed on the host's Clang 14:

```text
$ blood build
error: [lower] rejected emit: cc exit 1: ...:3:28: error: expected type
@environ = external global ptr
hint: found Clang 14 (`clang-14`), but Blood requires Clang 16+ (opaque `ptr` and `memory(...)` IR).
```

Clang 16 was made available **without modifying system packages** by extracting Debian
bookworm `.deb`s into `/tmp/opencode/llvm16/root`:

```sh
apt-get download clang-16 lld-16 libclang1-16 libclang-cpp16 libclang-common-16-dev libllvm16 llvm-16-linker-tools
for f in *.deb; do dpkg-deb -x "$f" root; done
export LD_LIBRARY_PATH=/tmp/opencode/llvm16/root/usr/lib/x86_64-linux-gnu
export BLOOD_CC=/tmp/opencode/llvm16/root/usr/lib/llvm-16/bin/clang-16
export PATH=/tmp/opencode/llvm16/root/usr/lib/llvm-16/bin:$PATH
```

With that, `blood check`, `blood test`, and `blood build` succeeded.

## Prototype

`experiments/blood-cli/` (`package.blood`, `main.blood`) walks a local directory via
`std.sys.Fs.list` / `std.sys.Fs.read`, skips dotfiles, computes SHA-256 with
`std.crypto.sha256`, and prints one `path size sha256` line per file plus a manifest hash.
Store files are kept out of the repo with `--db /tmp/opencode/blood-db-cold`.

```sh
cd /projects/spaces/experiments/blood-cli
blood --db /tmp/opencode/blood-db-cold check     # ok: check
blood --db /tmp/opencode/blood-db-cold test      # ok listed=0 picked=1 executed=1 passed=1 failed=0 skipped=0 refused=0
blood --db /tmp/opencode/blood-db-cold build -o /tmp/opencode/spaces-blood-cli
/tmp/opencode/spaces-blood-cli /tmp/opencode/blood-fixture
# assets/app.js 14 0a286891c11c056e1ab5bfc25bf5d6b2f5b06d38eac10944f678fd8a2e70c393
# assets/style.css 6 7c98040a541657584690ae2a1cc3b42a8b53b159cc60c5d3abbfecbaeac6c94a
# index.html 11 e7fbb6fbbf4ce294913eb62b53ff03a7546649cfdc0d824d9e3a2b4541502f7f
# manifest: 3 files, hash b564e837ed14ba2fcab4e0c822819cb42ba673ad8e0afc7e664ff32b1e421320
```

The printed hashes match `sha256sum` on the same fixture exactly.

Language friction observed while writing the prototype:

- `let mut` is rejected (`old_syntax`); mutable calls require `mut` at the call site
  (`convention_mismatch`), e.g. `walk(full, rel, mut out)`.
- `for` loop elements are borrowed; storing `e.name` requires `e.name.clone()` (`view_escapes`).
- `std.os.args()[0]` is the first CLI argument, not `argv[0]`.
- POSIX `DirEntry.hidden` is always `false`; dotfiles must be filtered by name.
- `Vec<u8>.len()` already returns `u64` (no `.to_u64()`).

## Criteria table

Measured with `python3 /tmp/opencode/measure.py` (`time.perf_counter` + `getrusage(RUSAGE_CHILDREN).ru_maxrss`)
on the same host, one heavy run at a time. Blood compiler v0.0.22 + Clang 16.0.6, Go 1.27.5.

| Criterion | Blood (measured / documented) | Go (measured) | Assessment |
|---|---|---|---|
| **Stability** | Pre-alpha 0.0.22; no back-compat before 1.0; syntax changes rejected at check time (`old_syntax`, `convention_mismatch`); requires Clang 16+ (Clang 14 host failed on `ptr` IR); store-backed `.blood/store` auto-sync | Go 1.27.5 stable; single stdlib-only toolchain; no external C compiler | Go wins decisively for production |
| **HTTP client** | `pkg/http`: HTTP/1.1 + HTTP/2, `@derive(http.Api)`, timeouts, redirects, retries, streaming, stub tests; needs `blood pkg add http` + explicit `caps`/`grants` | `net/http` in stdlib: battle-tested HTTP/1.1 + HTTP/2, TLS, proxies, timeouts, cancellation; already used by server | Go wins on maturity and zero extra packages |
| **Filesystem** | `std.sys.Fs` service: `read`, `read_into`, `list`, `read_regular_bounded`, `read_at`/`write_at`, `mmap_ro_fd`, atomic writes; prototype uses whole-file `read` — production streaming needs `open`/`read_at` | `os`, `io/fs`, `crypto/sha256` streaming with 64 KiB buffer; manifest walker implemented in `cmd/spaces-cli/manifest.go` | Both capable; Go streaming is simpler and proven |
| **Hashing** | `std.crypto.sha256` (FIPS 180-4, available and matched `sha256sum`); `std.hash.Blake3` / `crc32c` / `xxh64` | `crypto/sha256` stdlib, audited and ubiquitous | Go wins: `std.crypto` is explicitly unaudited in Blood |
| **TLS** | `pkg/tls` sans-I/O TLS 1.3 + X.509, `pkg/tls/io`, `pkg/http/tls`; CI gates (binsec, ctgrind, wycheproof, tls-limbo) exist, but docs list 22 xfail cases in x509-limbo and no OCSP/CRL/resumption | `crypto/tls` in stdlib, widely audited, system roots, OIDC/OAuth already working in server | **Disqualifying for Blood**: ADR-006 requires battle-tested production network communication |
| **Cross-compilation** | `--target` matrix broad; locally `linux-x64` works, `linux-arm64` failed (missing `Scrt1.o`, `crti.o`, `-lc` etc. — no aarch64 sysroot), `wasm32-unknown` failed with undefined `open`/`read`/`fstat`/`close` from `std.sys.Fs` | `GOOS=linux GOARCH=arm64 go build ./cmd/spaces-cli` succeeded in 30.0 s / 255.0 MiB (9.56 MB arm64 binary); static single binary | Go wins on local reliability |
| **Binary size** | Prototype: **209,648 B** (~205 KiB); stripped 209,640 B | Production CLI: **10,395,915 B** (~9.9 MiB), stripped 7,066,400 B (~6.7 MiB); minimal Go hello-world `-s -w`: 1,515,680 B (~1.45 MiB) | **Blood wins** (~7× smaller than full Go CLI, ~7× smaller than minimal Go binary) |
| **RAM (runtime)** | Prototype on 3-file fixture: **10.5 MiB** peak RSS, ~0.002 s | Production CLI `--version`: **10.5 MiB** peak RSS, ~0.008 s | Comparable; both well below the <32 MiB idle target |
| **Temp build memory/RAM** | Cold build (empty `--db`): **178.2 MiB** peak RSS / **1.031 s**; warm incremental build: 59.0–73.1 MiB / 0.099–0.409 s; failed `wasm32` build: 416.3 MiB / 10.811 s | Warm `go build`: **151.1 MiB** / **0.780 s**; cold `GOCACHE`: **248.4 MiB** / **26.886 s**; linux/arm64 cross: 255.0 MiB / 30.029 s | Blood faster (incremental / no cold stdlib rebuild), similar peak RAM for normal builds |
| **Build speed** | 1.03 s cold, 0.10–0.41 s warm for prototype | 0.78 s warm, 26.9 s with cold build cache for CLI | **Blood wins** on build latency, but only for a tiny prototype |
| **Maintainability** | Young language, pre-1.0 breaking syntax, store-backed artifacts, Clang 16+ + lld requirement, first-party network/crypto stack in Blood, small ecosystem | Single stdlib-only codebase shared with the server; same language, tests, vet, gofmt, race detector; current maintainers already fluent | Go wins for this project |

### Commands behind the numbers

```sh
# Blood cold build
rm -rf /tmp/opencode/blood-db-cold
python3 /tmp/opencode/measure.py blood --db /tmp/opencode/blood-db-cold build -o /tmp/opencode/spaces-blood-cli-cold
# ok: built spaces_blood_cli.main -> /tmp/opencode/spaces-blood-cli-cold
# MEASURE wall_s=1.031 peak_rss_mib=178.2 exit=0

# Blood warm build + runtime
python3 /tmp/opencode/measure.py blood --db /tmp/opencode/blood-db-cold build -o /tmp/opencode/spaces-blood-cli-warm
# MEASURE wall_s=0.099 peak_rss_mib=59.0 exit=0
python3 /tmp/opencode/measure.py /tmp/opencode/spaces-blood-cli /tmp/opencode/blood-fixture
# MEASURE wall_s=0.002 peak_rss_mib=10.5 exit=0

# Go CLI warm build + runtime + cold cache + arm64 cross
python3 /tmp/opencode/measure.py go build -o /tmp/opencode/spaces-cli-bin ./cmd/spaces-cli
# MEASURE wall_s=0.780 peak_rss_mib=151.1 exit=0
python3 /tmp/opencode/measure.py /tmp/opencode/spaces-cli-bin --version
# MEASURE wall_s=0.008 peak_rss_mib=10.5 exit=0
GOCACHE=/tmp/opencode/go-cache-cold python3 /tmp/opencode/measure.py go build -o /tmp/opencode/spaces-cli-cold ./cmd/spaces-cli
# MEASURE wall_s=26.886 peak_rss_mib=248.4 exit=0
GOOS=linux GOARCH=arm64 python3 /tmp/opencode/measure.py go build -o /tmp/opencode/spaces-cli-arm64 ./cmd/spaces-cli
# MEASURE wall_s=30.029 peak_rss_mib=255.0 exit=0
```

## Conclusion / ADR-006 alignment

ADR-006 decided: *"The deployment protocol is language-independent (manifest, missing blobs,
atomic commit). The production CLI is implemented in Go using the standard library. An
experimental Blood prototype lives in `experiments/blood-cli` ... and never blocks the server
release."*

The experiment confirms that decision:

1. Blood is **technically usable** on linux-amd64 for a small offline manifest/hash tool
   (205 KiB binary, ~1 s cold build, correct SHA-256), so a prototype was built, compiled,
   tested and run — no feasibility blocker.
2. Blood is **not suitable for the production Spaces CLI**: the required HTTPS network
   communication would rely on unaudited pre-alpha `pkg/tls` / `std.crypto`, with no
   backward compatibility before 1.0 and an additional Clang 16+ build dependency.
   ADR-006's requirement of established, battle-tested components for production network
   communication is not met.
3. The deployment protocol's language independence is demonstrated: the Blood prototype
   produces the same relative-path + SHA-256 manifest entries as
   `cmd/spaces-cli/manifest.go` (`WalkManifest`), which feeds
   `POST /api/v1/transfers/missing-blobs` in the Go CLI.
4. Release impact: **none**. `experiments/blood-cli/` is isolated and excluded from all Go
   build/test gates. The Go CLI was later retired in #45 after the Blood CLI reached
   verified parity; see `docs/blood-cli.md`.
