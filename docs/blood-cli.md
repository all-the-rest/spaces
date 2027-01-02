# Blood CLI (`cmd/spaces-blood-cli/`)

**Status:** Sole production CLI since 2026-12-25 (issues #43, #45). The former Go CLI
(`cmd/spaces-cli/`) was removed after independent verification confirmed command,
manifest/MIME/hash and retry parity. See [ADR-006](adr/ADR-006-cli-and-blood.md) for the
decision and risk assessment.

`spaces-blood-cli` implements the Spaces management CLI using the language-independent
deployment protocol (manifest, missing blobs, upload sessions, binary blob PUT, commit,
publish) shared with the Go server.

## Feature matrix

| Command / capability | Status | Notes |
|---|---|---|
| `login [--server URL] [--url MCP_URL] [--key KEY \| --key-stdin]` | yes | accepts the random MCP URL (`https://host/mcp/<secret>`) via `--url`, `SPACES_MCP_URL` or `SPACES_API_KEY`, parsing server + secret and using the secret as Bearer against `/api/v1`; legacy opaque `--key` / `SPACES_API_KEY` remains supported; interactive prompt reads stdin without echo suppression; `~/.config/spaces/config.json` (or `SPACES_CONFIG`) written atomically with mode `0600` |
| `workspaces list [--json]` | yes | tabular or JSON output |
| `projects list [--workspace ID] [--q QUERY] [--json]` | yes | tabular or JSON output |
| `init --project SLUG [--dir DIR] [--workspace ID] [--create] [--force]` | yes | writes `.spaces.json`; `--create` calls `POST /api/v1/projects` |
| `diff [DIR] [--project SLUG] [--from SNAP --to SNAP] [--json]` | yes | local-vs-remote manifest diff and snapshot diff |
| `snapshot create [--project SLUG] [--description TEXT] [--json]` | yes | |
| `rollback [--project SLUG] [--deployment ID] [--json]` | yes | defaults to active deployment |
| `share create --project SLUG [--label TEXT] [--password TEXT] [--expires-at RFC3339]` | yes | one-time capability token shown only on creation; `--json` also supported |
| `deploy [DIR] [--project SLUG \| --workspace ID] [--draft] [--dry-run] [--mode sync\|patch] [--retries N]` | yes | `missing-blobs` + upload-session + binary PUT `/api/v1/transfers/upload/{token}` + `write_files` (sync/patch, 409 conflict handling, optimistic `base_revision`) + publish unless `--draft`; uploaded blobs stay staged until the atomic `write_files` commit (no `transfers/complete` call). `--retries 0` disables retries (default 3). |
| `preview [--project SLUG] [--json]` | yes | `POST /api/v1/projects/{id}/preview` |
| `publish [--project SLUG] [--confirm-classification] [--allow-indexing true\|false] [--json]` | yes | `POST /api/v1/projects/{id}/publish` |
| `unpublish [--project SLUG] [--json]` | yes | `POST /api/v1/projects/{id}/unpublish` |
| `live-preview [--project SLUG] [--json]` | yes | `POST /api/v1/projects/{id}/live-preview`; 404 maps to a graceful "not available on this server" error |
| `--version` / `--help` | yes | |

`--json` is supported on list/command outputs including `deploy --json` and `share
create --json`. Flags may appear after positional arguments; the custom flag parser is
kept intentionally for exact CLI compatibility (`--flag=value`, options after positionals,
`--` terminator) instead of `@derive(cli.Command)`.

## Search indexing

Both `publish` and `deploy` accept `--allow-indexing true` to permit indexing or
`--allow-indexing false` to restore noindex, even for unchanged content. Omit the
flag to inherit the active deployment's setting for that project and slug. New
links default to noindex. The flag conflicts with `--draft`; confidential profiles
cannot opt in. Publish, deploy and rollback output report the deployment's
`allow_indexing` preference, not whether a search engine has indexed the page.

```sh
spaces-blood-cli deploy dist --project demo --allow-indexing=true
spaces-blood-cli publish --project demo --allow-indexing=false
```

## Protocol and implementation notes

Idiomatic Blood stdlib is used throughout: `std.enc.hex_32` for digests,
`std.enc.push_percent(..., .Component)` for path escaping (uppercase `%XX` hex),
`std.path.extension_view` / `std.path.join` / `std.path.parent_view` for paths,
`std.bytes.Bytes.into_str_lossy`, `errdefer`/`defer` for private-file cleanup,
borrowed parameters without needless clones, narrow `needs`/`fails` rows and narrow
catch patterns, `@derive(Copy)` on scalar structs, and a shared `backoff_ms` helper.
Package-local helpers are `priv`.

- **Manifest:** walks the target directory recursively via `std.sys.Fs.list`, skips dotfiles,
  validates relative paths (no absolute paths, `..`, backslashes, empty segments), reads
  files in 64 KiB chunks via `std.sys.Fs.read_some`, hashes with `std.crypto.Sha256` and
  resolves MIME from the basename extension with Go's `mime.TypeByExtension` precedence:
  the 65 builtin types, then the first existing `globs2` database
  (`/usr/local/share/mime/globs2`, `/usr/share/mime/globs2`, weight order, first seen wins),
  falling back to `mime.types` files only when no `globs2` database exists; `text/*` types
  without an explicit charset get `; charset=utf-8`. The manifest hash is the lowercase
  hex SHA-256 of compact JSON in `FileEntry` field order (`path`, `sha256`, `size`, `mime`)
  with Go's `encoding/json` escaping of `<`, `>`, `&`, U+2028 and U+2029, identical to
  `core.Manifest.Hash` (verified against Go's stdlib on this host).
- **HTTP:** `pkg/http` `http.ClientFetch` (`pkg/tls` / `http.tls` for HTTPS) with
  `allow_private_ips: true` for self-hosted deployments; cleartext HTTP requires an
  explicit truthy `SPACES_ALLOW_HTTP` (`1`, `true`, or `yes`, case-insensitive — `0`,
  `false` and unset keep HTTPS-only). Timeouts: connect 10 s, headers 30 s, total 120 s,
  idle 30 s. Retries (default 3, configurable with `deploy --retries N`) apply to
  transport errors, `429` and `5xx` with exponential backoff. Blob uploads use a single
  outer retry loop with inner clients set to `retries=0`, so total attempts are exactly
  `N+1` with a fresh upload session each time (no compound retries), and local read
  errors are not retried. Opaque URL query strings (including `?token=`) and Bearer
  values are redacted from API/transport error messages and the final stderr boundary so
  single-use upload tokens never reach stderr or logs.
- **Secrets:** the path secret from a random MCP URL (or a legacy API key) is only sent as
  `Authorization: Bearer` headers; never printed or logged. `--url` and `--key` print a
  warning about argv exposure, and `SPACES_MCP_URL`, `--key-stdin` / `SPACES_API_KEY` are
  preferred; `login` reads at most 8192 bytes from stdin. `redact_secrets` removes Bearer
  values, URL query strings and `/mcp/<secret>` path segments from errors. Capability,
  share and preview tokens are printed once on creation.
- **Limits:** `MAX_UPLOAD_BYTES` is 64 MiB per file because `http.ClientRequest.with_bytes_body`
  buffers the entire PUT body. Interactive `login` reads stdin with echo on
  (no `stty`/termios FFI). Tabular formatting is simplified.

## Building and running

Requires Blood `0.0.22` and Clang **16+** (Clang 14 fails on Blood's opaque-pointer LLVM IR).
On hosts with an older system Clang, provide LLVM 16 out-of-tree, e.g.:

```sh
export LD_LIBRARY_PATH=/tmp/opencode/llvm16/root/usr/lib/x86_64-linux-gnu
export BLOOD_CC=/tmp/opencode/llvm16/root/usr/lib/llvm-16/bin/clang-16
export PATH=/tmp/opencode/llvm16/root/usr/lib/llvm-16/bin:/tmp/opencode/blood-root/bin:$PATH

cd cmd/spaces-blood-cli
blood --db /tmp/opencode/blood-db-full check
blood --db /tmp/opencode/blood-db-full test
blood --db /tmp/opencode/blood-db-full build -o /tmp/opencode/spaces-blood-cli
/tmp/opencode/spaces-blood-cli --version
/tmp/opencode/spaces-blood-cli --help
```

Dependencies are declared in `package.blood` / `package.lock` (`blood pkg add http`), with
explicit capability grants for `http`, `schedule`, `tls` and `tls.io`. The `.blood/` build
store and the default `/spaces-blood-cli` binary are gitignored.

## Validation and security status

Focused local validation is limited to `blood lint`, `blood check`, `blood test` (unit
tests including globs2 MIME/hash parity, upload retry counts, UTF-8-safe redaction and
stubbed HTTP client tests), `blood build`, and `--version` / `--help` smoke checks.
The Go, frontend and Playwright E2E suites run in CI; there is no Blood compiler job
in CI because Blood 0.0.22 + Clang 16+ is a local build prerequisite.

**Alpha warning:** Blood v0.0.22 is pre-alpha with no backward compatibility before 1.0;
`std.crypto` and `pkg/tls` are explicitly unaudited. This is an accepted user risk (#43,
ADR-006); the Go server terminates HTTPS, and Blood's crypto/TLS stack must not be treated
as audited production security.
