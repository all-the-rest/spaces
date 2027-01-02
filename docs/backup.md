# Backup and Restore

Data lives in one persistent directory (`SPACES_DATA_DIR`, `/data` in
production, bind-mounted from `/opt/stacks/all-the-rest_spaces/data`):

- `spaces.db` (+ `-wal`, `-shm`): SQLite metadata, manifests, snapshots, shares,
  sessions, API keys, audit/provenance records. WAL mode is enabled by
  `internal/db.Open`.
- `mcp-secrets.key`: 0600 AES-256-GCM key that encrypts the recoverable MCP
  secret URLs stored in `mcp_keys.secret_ciphertext`. Back it up with the database:
  without it, existing keys keep authenticating via hashes but cannot be revealed
  and must be recreated (`scripts/backup.sh` includes it when present).
- `blobs/<2-hex>/<sha256>`: immutable, content-addressed file content.
- `tmp/`: transient upload staging (excluded from backups).
- `exports/`: generated exports (included in the archive when present).

A backup is only usable if the database and the blobs are from the **same
point in time**. `scripts/backup.sh` takes a consistent SQLite WAL snapshot via
SQLite's online backup API (`sqlite3 .backup`) and archives the immutable blobs
while the server keeps running.

## Backup

```sh
# Default: /opt/stacks/all-the-rest_spaces/data -> /var/backups/spaces, keep 14
sudo /projects/spaces/scripts/backup.sh

# Explicit paths / retention
sudo /projects/spaces/scripts/backup.sh \
  --data-dir /opt/stacks/all-the-rest_spaces/data \
  --out /var/backups/spaces \
  --keep 30
```

Requires `sqlite3`, `tar`, `sha256sum`, `flock`, `du`, `df`, `awk`. The script:

1. Takes an exclusive lock (`.backup.lock`) so two backups never interleave.
2. Checks free space against the data directory size.
3. Runs `PRAGMA busy_timeout=5000` + `.backup` into a staging directory.
4. Verifies `PRAGMA integrity_check` = `ok` and `schema_migrations` presence.
5. Archives `blobs/` (and `exports/` if present) as `blobs.tar.gz`, verifies the
   tar listing, and copies `mcp-secrets.key` (0600) when present.
6. Writes `manifest.sha256` and `meta.txt` (timestamp, migration count, blob
   count, sizes, integrity result, git sha, key presence), verifies checksums,
   and moves the staging directory atomically to `/var/backups/spaces/spaces-<UTC-timestamp>`.
7. Prunes oldest backup directories beyond `--keep`.

Each backup directory is `0700` with `0600` files. Off-site copy example:

```sh
sudo rsync -a --delete /var/backups/spaces/ backup-host:/backups/spaces/
```

Schedule via systemd timer or cron (daily, e.g. `0 3 * * *`), and test restores
periodically.

## Verify a backup

```sh
BAC=/var/backups/spaces/spaces-20261224T030000Z
(cd "$BAC" && sha256sum -c manifest.sha256)
sqlite3 "$BAC/spaces.db" 'PRAGMA integrity_check;'
tar -tzf "$BAC/blobs.tar.gz" | head
cat "$BAC/meta.txt"
```

## Restore

**Stop Spaces first** so no new writes land in the database or blob store:

```sh
docker compose -p all-the-rest_spaces \
  -f /opt/stacks/all-the-rest_spaces/compose.yaml stop spaces

sudo /projects/spaces/scripts/restore.sh "$BAC"
# If the target directory is non-empty, --force moves it aside to
# <target>.pre-restore.<timestamp> instead of deleting it:
sudo /projects/spaces/scripts/restore.sh "$BAC" \
  --target /opt/stacks/all-the-rest_spaces/data --force

docker compose -p all-the-rest_spaces \
  -f /opt/stacks/all-the-rest_spaces/compose.yaml up -d --wait
curl -fsS https://spaces.all-the.rest/readyz
```

`restore.sh` verifies checksums, tar integrity, and SQLite integrity **before**
touching the target; it stages the extracted files and verifies the restored
database's SHA-256 again and applies ownership/permissions before changing the configured destination. With `--force`, the prior directory is moved aside only after staging succeeds. The staged sibling directory is then renamed into place; if promotion fails before the new path exists, the previous directory is renamed back. When run as root it sets
`65532:65532` ownership to match the container user. Extracted archives must contain only regular files and directories; symlinks or special files are refused before any file copy or destination change so a crafted archive cannot write outside the data directory.

## Consistency and recovery notes

- Never restore only `spaces.db`, `mcp-secrets.key` or only `blobs/`: dangling
  blob references, orphaned blobs or unrecoverable MCP URL secrets result.
  Always restore a full backup directory; treat backup archives as credential
  material because they contain the encryption key alongside the ciphertext.
- The `.pre-restore.<timestamp>` directory is kept for manual inspection; remove
  it only after verifying the restored service and taking a fresh backup.
- A SQLite WAL left over from a crashed container is handled automatically by
  SQLite on startup; do not copy `-wal`/`-shm` files into a backup manually.
- Garbage collection is manual (`POST /api/v1/gc`) and never runs on a timer.
  Do not trigger GC while `backup.sh` is copying the SQLite snapshot and
  `blobs/` directory, so the two halves stay consistent.
- See `docs/rollback.md` for code/image rollback versus data restore.
