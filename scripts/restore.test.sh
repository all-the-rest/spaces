#!/usr/bin/env bash
# Regression test for atomic staged restore; only synthetic local data.
set -euo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
RESTORE="$SCRIPT_DIR/restore.sh"
bash -n "$RESTORE"
TMP="$(mktemp -d)"
trap 'rm -rf -- "$TMP"' EXIT
BACKUP="$TMP/backup"
TARGET="$TMP/target"
mkdir -p "$BACKUP" "$TARGET" "$TMP/archive/payload"
printf 'original\n' > "$TARGET/marker"
sqlite3 "$BACKUP/spaces.db" 'CREATE TABLE schema_migrations (version INTEGER);'
echo "synthetic restore fixture" > "$BACKUP/meta.txt"

checksums() {
  (cd "$BACKUP" && sha256sum spaces.db blobs.tar.gz > manifest.sha256)
}
# A validly checksummed archive with the wrong structure. The old script
# moved TARGET aside before discovering that it could not be restored.
tar -czf "$BACKUP/blobs.tar.gz" -C "$TMP/archive" payload
checksums
if bash "$RESTORE" "$BACKUP" --target "$TARGET/" --force; then
  echo "FAIL: restore accepted an archive without blobs/" >&2; exit 1
fi
grep -Fxq original "$TARGET/marker"
if compgen -G "$TARGET.pre-restore.*" >/dev/null; then
  echo "FAIL: existing target was moved before stage validation" >&2; exit 1
fi
echo "PASS: archive validation failure left existing target untouched"

mkdir -p "$TMP/archive/blobs"
printf 'fixture\n' > "$TMP/archive/blobs/example"
tar -czf "$BACKUP/blobs.tar.gz" -C "$TMP/archive" blobs
checksums

# Simulate a rename failure at the final promotion, without risking a real
# disk failure or production paths. All other mv calls use the real utility.
mkdir -p "$TMP/bin"
REAL_MV="$(command -v mv)"
export REAL_MV
export FAIL_PROMOTION_TARGET="$TARGET"
cat > "$TMP/bin/mv" <<'SH'
#!/usr/bin/env bash
if [[ "${@: -2:1}" == *.restore.* && "${@: -1}" == "$FAIL_PROMOTION_TARGET" ]]; then
  exit 1
fi
exec "$REAL_MV" "$@"
SH
chmod +x "$TMP/bin/mv"
if PATH="$TMP/bin:$PATH" bash "$RESTORE" "$BACKUP" --target "$TARGET" --force; then
  echo "FAIL: simulated promotion failure returned success" >&2; exit 1
fi
grep -Fxq original "$TARGET/marker"
if compgen -G "$TARGET.pre-restore.*" >/dev/null; then
  echo "FAIL: previous target was not restored to its original path" >&2; exit 1
fi
echo "PASS: promotion failure rolled back to the existing directory"

# A validly checksummed archive with a symlink to an outside file must be
# refused before cp/chmod can follow it; the outside file stays untouched.
OUTSIDE="$TMP/outside"
mkdir -p "$OUTSIDE/blobdir" "$TMP/linkarchive" "$TMP/linkarchive/blobs"
printf 'do not touch\n' > "$OUTSIDE/victim"
ln -s "$OUTSIDE/victim" "$TMP/linkarchive/spaces.db"
tar -czf "$BACKUP/blobs.tar.gz" -C "$TMP/linkarchive" blobs spaces.db
checksums
if bash "$RESTORE" "$BACKUP" --target "$TARGET" --force; then
  echo "FAIL: restore accepted an archive with a symlinked spaces.db" >&2; exit 1
fi
grep -Fxq 'do not touch' "$OUTSIDE/victim"
grep -Fxq original "$TARGET/marker"
if compgen -G "$TARGET.pre-restore.*" >/dev/null || compgen -G "$TARGET.restore.*" >/dev/null; then
  echo "FAIL: symlinked archive touched the destination or left a stage dir" >&2; exit 1
fi
echo "PASS: symlinked spaces.db rejected without touching outside file or target"

# A symlinked blobs/ directory would survive promotion and let the server
# follow a path outside the configured data directory.
rm -rf "$TMP/linkarchive"
mkdir "$TMP/linkarchive"
ln -s "$OUTSIDE/blobdir" "$TMP/linkarchive/blobs"
tar -czf "$BACKUP/blobs.tar.gz" -C "$TMP/linkarchive" blobs
checksums
if bash "$RESTORE" "$BACKUP" --target "$TARGET" --force; then
  echo "FAIL: restore accepted an archive with a symlinked blobs/" >&2; exit 1
fi
grep -Fxq original "$TARGET/marker"
if compgen -G "$TARGET.pre-restore.*" >/dev/null || compgen -G "$TARGET.restore.*" >/dev/null; then
  echo "FAIL: symlinked blobs/ touched the destination or left a stage dir" >&2; exit 1
fi
echo "PASS: symlinked blobs/ rejected without touching the target"

tar -czf "$BACKUP/blobs.tar.gz" -C "$TMP/archive" blobs
checksums
bash "$RESTORE" "$BACKUP" --target "$TARGET" --force
grep -Fxq fixture "$TARGET/blobs/example"
test "$(sqlite3 "$TARGET/spaces.db" 'PRAGMA integrity_check;')" = ok
saved="$(compgen -G "$TARGET.pre-restore.*")"
grep -Fxq original "$saved/marker"
echo "PASS: successful promotion with previous data saved"

# Existing empty targets remain supported without --force.
EMPTY="$TMP/empty"
mkdir "$EMPTY"
bash "$RESTORE" "$BACKUP" --target "$EMPTY"
grep -Fxq fixture "$EMPTY/blobs/example"
echo "PASS: empty target without --force"
