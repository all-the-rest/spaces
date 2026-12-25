#!/usr/bin/env bash
# Consistent online backup of a Spaces data directory.
# - SQLite WAL is snapshotted via SQLite's online backup API (`sqlite3 .backup`),
#   so a running server needs no downtime and no manual WAL checkpoint.
# - Immutable blobs are archived as tar.gz; uploads use atomic rename, so a
#   concurrently written blob is either complete or absent.
# - Each backup is written to a staging directory and moved atomically into
#   place, with SHA-256 manifest, integrity checks and retention pruning.
set -euo pipefail

DATA_DIR="${SPACES_DATA_DIR:-/opt/stacks/all-the-rest_spaces/data}"
OUT_DIR="${SPACES_BACKUP_DIR:-/var/backups/spaces}"
KEEP="${SPACES_BACKUP_KEEP:-14}"

usage() {
  cat <<'EOF'
Usage: backup.sh [--data-dir DIR] [--out DIR] [--keep N]

Options:
  --data-dir DIR   Spaces persistent data dir (default: $SPACES_DATA_DIR or
                   /opt/stacks/all-the-rest_spaces/data)
  --out DIR        Backup root (default: $SPACES_BACKUP_DIR or /var/backups/spaces)
  --keep N         Number of backups to retain (default: 14)
EOF
}

while [ "$#" -gt 0 ]; do
  case "$1" in
    --data-dir) DATA_DIR="${2:?}"; shift 2 ;;
    --out) OUT_DIR="${2:?}"; shift 2 ;;
    --keep) KEEP="${2:?}"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) echo "unknown option: $1" >&2; usage >&2; exit 2 ;;
  esac
done

die() { echo "backup: $*" >&2; exit 1; }

for cmd in sqlite3 tar sha256sum flock du df awk sort head xargs; do
  command -v "$cmd" >/dev/null 2>&1 || die "missing required command: $cmd"
done
[ "$KEEP" -ge 1 ] 2>/dev/null || die "--keep must be a positive integer"
[ -d "$DATA_DIR" ] || die "data directory not found: $DATA_DIR"
DB="$DATA_DIR/spaces.db"
[ -s "$DB" ] || die "SQLite database missing or empty: $DB"

umask 077
mkdir -p "$OUT_DIR"
exec 9>"$OUT_DIR/.backup.lock"
flock -n 9 || die "another backup is running (lock: $OUT_DIR/.backup.lock)"

# Rough free-space check before reading/copying possibly large blobs.
free_kb="$(df -Pk "$OUT_DIR" | awk 'NR==2 {print $4}')"
used_kb="$(du -sk "$DATA_DIR" | awk '{print $1}')"
[ "$free_kb" -gt "$used_kb" ] || die "insufficient free space in $OUT_DIR (need > ${used_kb} KiB, have ${free_kb} KiB)"

STAMP="$(date -u +%Y%m%dT%H%M%SZ)"
NAME="spaces-${STAMP}"
STAGE="$OUT_DIR/.staging-${STAMP}-$$"
cleanup() { rm -rf -- "$STAGE"; }
trap cleanup EXIT
mkdir -p "$STAGE"

# 1. Consistent SQLite WAL snapshot via the backup API (online, no downtime).
printf "PRAGMA busy_timeout=5000;\n.backup '%s/spaces.db'\n" "$STAGE" \
  | sqlite3 "$DB" >/dev/null || die "sqlite3 .backup failed"
[ -s "$STAGE/spaces.db" ] || die "empty SQLite backup produced"

integrity="$(sqlite3 "$STAGE/spaces.db" 'PRAGMA integrity_check;' || true)"
[ "$integrity" = "ok" ] || die "SQLite backup integrity check failed: $integrity"
migrations="$(sqlite3 "$STAGE/spaces.db" 'SELECT count(*) FROM schema_migrations;' || true)"
case "$migrations" in
  ''|*[!0-9]*) die "schema_migrations table missing in backup" ;;
esac

# 2. Immutable blobs (and exports if present). tmp/ is intentionally excluded.
tar_entries=(blobs)
[ -d "$DATA_DIR/exports" ] && tar_entries+=(exports)
tar -czf "$STAGE/blobs.tar.gz" -C "$DATA_DIR" "${tar_entries[@]}" \
  || die "tar of blobs failed"
tar -tzf "$STAGE/blobs.tar.gz" >/dev/null || die "blobs archive verification failed"

# Refuse to silently produce an unrestorable backup: if the database stores
# revealable MCP secrets but the key file is absent, fail instead of writing
# a backup whose ciphertexts could never be decrypted again.
stored_secrets="$(sqlite3 "$STAGE/spaces.db" "SELECT count(*) FROM mcp_keys WHERE secret_ciphertext <> '';" 2>/dev/null || true)"
case "$stored_secrets" in
  ''|*[!0-9]*) : ;; # pre-0003 database: no such column, nothing to protect
  0) : ;;
  *) [ -f "$DATA_DIR/mcp-secrets.key" ] || die "database stores $stored_secrets MCP secrets but $DATA_DIR/mcp-secrets.key is missing" ;;
esac

# 2b. Recoverable MCP secret key (AES-GCM key for audited URL reveals). Without
# this file a restored database keeps authenticating hashed keys but stored
# reveal ciphertexts cannot be decrypted; fail closed rather than lose it.
manifest_files=(spaces.db blobs.tar.gz)
mcp_secret_key=absent
if [ -f "$DATA_DIR/mcp-secrets.key" ]; then
  [ -r "$DATA_DIR/mcp-secrets.key" ] || die "cannot read $DATA_DIR/mcp-secrets.key"
  cp -- "$DATA_DIR/mcp-secrets.key" "$STAGE/mcp-secrets.key" || die "copy of mcp-secrets.key failed"
  chmod 0600 "$STAGE/mcp-secrets.key"
  manifest_files+=(mcp-secrets.key)
  mcp_secret_key=mcp-secrets.key
fi

# 3. Checksums + metadata.
(cd "$STAGE" && sha256sum "${manifest_files[@]}" > manifest.sha256)
(cd "$STAGE" && sha256sum -c --status manifest.sha256) || die "checksum verification failed"

blob_count="$(find "$DATA_DIR/blobs" -type f | wc -l | tr -d ' ')"
{
  echo "product=spaces"
  echo "created_at_utc=$STAMP"
  echo "source_data_dir=$DATA_DIR"
  echo "schema_migrations=$migrations"
  echo "blob_count=$blob_count"
  echo "db_bytes=$(stat -c %s "$STAGE/spaces.db")"
  echo "blobs_archive_bytes=$(stat -c %s "$STAGE/blobs.tar.gz")"
  echo "sqlite_integrity=$integrity"
  echo "archive_entries=${tar_entries[*]}"
  echo "mcp_secret_key=$mcp_secret_key"
  echo "git_sha=$(git -C "$(dirname -- "$(dirname -- "${BASH_SOURCE[0]}")")" rev-parse HEAD 2>/dev/null || echo unknown)"
} > "$STAGE/meta.txt"

chmod 0700 "$STAGE"
chmod 0600 "$STAGE"/*
mv -- "$STAGE" "$OUT_DIR/$NAME"
trap - EXIT

# 4. Retention (oldest first).
mapfile -t backups < <(find "$OUT_DIR" -maxdepth 1 -mindepth 1 -type d -name 'spaces-*' | sort)
if [ "${#backups[@]}" -gt "$KEEP" ]; then
  remove_count=$(( ${#backups[@]} - KEEP ))
  for i in $(seq 0 $((remove_count - 1))); do
    rm -rf -- "${backups[$i]}"
  done
fi

echo "backup ok: $OUT_DIR/$NAME"
cat "$OUT_DIR/$NAME/meta.txt"
