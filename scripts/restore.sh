#!/usr/bin/env bash
# Restore a Spaces backup produced by backup.sh into a target data directory.
# Verifies the backup BEFORE changing anything on disk; refuses to overwrite a
# live database unless --force is given (in which case the old directory is
# moved aside to <target>.pre-restore.<timestamp>, never deleted).
set -euo pipefail

TARGET="${SPACES_DATA_DIR:-/opt/stacks/all-the-rest_spaces/data}"
FORCE="false"
BACKUP=""

usage() {
  cat <<'EOF'
Usage: restore.sh <backup-dir> [--target DIR] [--force]

  <backup-dir>   Directory created by backup.sh (contains spaces.db,
                 blobs.tar.gz, manifest.sha256, meta.txt)
  --target DIR   Restore destination (default: $SPACES_DATA_DIR or
                 /opt/stacks/all-the-rest_spaces/data)
  --force        Move an existing non-empty target to
                 <target>.pre-restore.<timestamp> before restoring

Stop the Spaces service before restoring:
  docker compose -f deploy/compose.yaml stop spaces
EOF
}

while [ "$#" -gt 0 ]; do
  case "$1" in
    --target) TARGET="${2:?}"; shift 2 ;;
    --force) FORCE="true"; shift ;;
    -h|--help) usage; exit 0 ;;
    -*) echo "unknown option: $1" >&2; usage >&2; exit 2 ;;
    *)
      [ -z "$BACKUP" ] || { echo "multiple backup dirs given" >&2; exit 2; }
      BACKUP="$1"; shift ;;
  esac
done

die() { echo "restore: $*" >&2; exit 1; }
[ -n "$BACKUP" ] || { usage >&2; exit 2; }
[ -d "$BACKUP" ] || die "backup dir not found: $BACKUP"
for cmd in sqlite3 tar sha256sum stat mktemp; do
  command -v "$cmd" >/dev/null 2>&1 || die "missing required command: $cmd"
done

umask 077

# --- Verify the backup before touching the target ----------------------------
for f in spaces.db blobs.tar.gz manifest.sha256 meta.txt; do
  [ -s "$BACKUP/$f" ] || die "backup incomplete, missing: $BACKUP/$f"
done
has_secret_key=false
if grep -q ' mcp-secrets\.key$' "$BACKUP/manifest.sha256"; then
  has_secret_key=true
  [ -s "$BACKUP/mcp-secrets.key" ] || die "backup incomplete, missing: $BACKUP/mcp-secrets.key"
fi
(cd "$BACKUP" && sha256sum -c --status manifest.sha256) || die "backup checksum mismatch"
tar -tzf "$BACKUP/blobs.tar.gz" >/dev/null || die "blobs archive is corrupt"
integrity="$(sqlite3 "$BACKUP/spaces.db" 'PRAGMA integrity_check;' || true)"
[ "$integrity" = "ok" ] || die "backup SQLite integrity check failed: $integrity"
sqlite3 "$BACKUP/spaces.db" 'SELECT count(*) FROM schema_migrations;' >/dev/null \
  || die "backup schema_migrations table missing"

# --- Check the target --------------------------------------------------------
if [ -e "$TARGET" ]; then
  [ -d "$TARGET" ] || die "target exists and is not a directory: $TARGET"
  if [ -n "$(ls -A "$TARGET")" ]; then
    if [ "$FORCE" != "true" ]; then
      die "target is non-empty ($TARGET); stop Spaces and pass --force"
    fi
    STAMP="$(date -u +%Y%m%dT%H%M%SZ)"
    SAVED="${TARGET%.pre-restore.*}.pre-restore.${STAMP}"
    mv -- "$TARGET" "$SAVED"
    echo "moved previous target to: $SAVED"
  fi
fi

STAGE="$(mktemp -d "${TARGET}.restore.XXXXXX")" || die "cannot create staging dir"
cleanup() { rm -rf -- "$STAGE"; }
trap cleanup EXIT

tar -xzf "$BACKUP/blobs.tar.gz" -C "$STAGE" || die "extraction failed"
[ -d "$STAGE/blobs" ] || die "archive does not contain blobs/"
cp -- "$BACKUP/spaces.db" "$STAGE/spaces.db"
chmod 0600 "$STAGE/spaces.db"
if [ "$has_secret_key" = "true" ]; then
  cp -- "$BACKUP/mcp-secrets.key" "$STAGE/mcp-secrets.key"
  chmod 0600 "$STAGE/mcp-secrets.key"
fi

# Verify staged files before promoting them.
grep ' spaces\.db$' "$BACKUP/manifest.sha256" | (cd "$STAGE" && sha256sum -c --status) \
  || die "restored database checksum mismatch"
restored_integrity="$(sqlite3 "$STAGE/spaces.db" 'PRAGMA integrity_check;' || true)"
[ "$restored_integrity" = "ok" ] || die "restored SQLite integrity check failed"

[ -d "$TARGET" ] || mkdir -p "$TARGET"
shopt -s dotglob nullglob
mv -- "$STAGE"/* "$TARGET"/
shopt -u dotglob nullglob
trap - EXIT

# Match the container's non-root uid/gid when running as root.
if [ "$(id -u)" -eq 0 ]; then
  chown -R 65532:65532 "$TARGET"
fi
chmod 0700 "$TARGET"

echo "restore ok: $BACKUP -> $TARGET"
cat "$BACKUP/meta.txt"
echo "Next: docker compose -f deploy/compose.yaml up -d --wait"
echo "Then: curl -fsS http://127.0.0.1:8080/readyz"
