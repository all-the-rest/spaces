# Rollback

There are three distinct rollback levels. Choose the smallest one that fixes
the problem, and **always take a backup before any data-level rollback**.

## 1. Image-only rollback (preferred for a bad release)

The deploy-agent has no SHA selector other than `image_tag`, so redeploy the
previously known-good, already-published tag:

```sh
# Find the last two deployed tags in ghcr.io/all-the-rest/spaces
gh api 'orgs/all-the-rest/packages/container/spaces/versions' --jq '.[].name'

gh workflow run deploy.yml --ref main -f image_tag=<previous-good-sha>
curl -fsS https://spaces.all-the.rest/readyz
```

SQLite migrations are additive/versioned
(`internal/db/migrations/*.sql`, table `schema_migrations`); there is no
automatic down-migration, so an older binary may fail against a newer schema.
If startup logs show a schema error, restore the backup taken before the update
(see level 3) instead of trying to guess a compatible image.

## 2. Compose / configuration rollback

The deploy-agent writes `deploy/compose.yaml` into
`/opt/stacks/all-the-rest_spaces/compose.yaml` and keeps a backup of the old
file on each deploy.

- To roll back **compose + image together**: revert the offending commit on
  `main` (new commit with green CI), publish its image, and deploy that exact
  tag. The API has no "deploy old compose" selector, so a reverted commit is
  the clean path.
- For an emergency local fix, restore the agent's compose backup in
  `/opt/stacks/all-the-rest_spaces/` and run
  `docker compose -p all-the-rest_spaces up -d --wait` with the known-good
  `DEPLOY_IMAGE_TAG` set in the shell. Be aware that the next deploy-agent run
  overwrites that file from `main`.
- For a bad `.env` value: restore the previous `.env` (`root:root 0600`, regular
  file), then `docker compose -p all-the-rest_spaces -f /opt/stacks/all-the-rest_spaces/compose.yaml up -d --wait`.

## 3. Data rollback (last resort)

Only if a bad update or operator action corrupted data. Database, blobs and
`mcp-secrets.key` must always be restored together from the same backup
directory; without the key file, stored MCP URL secrets cannot be revealed.

```sh
sudo /projects/spaces/scripts/backup.sh   # safety backup of current state

docker compose -p all-the-rest_spaces \
  -f /opt/stacks/all-the-rest_spaces/compose.yaml stop spaces

sudo /projects/spaces/scripts/restore.sh \
  /var/backups/spaces/spaces-<UTC-timestamp> \
  --target /opt/stacks/all-the-rest_spaces/data --force

# Redeploy the image matching that backup's git_sha (from meta.txt)
gh workflow run deploy.yml --ref main -f image_tag=<sha-from-meta.txt>

curl -fsS https://spaces.all-the.rest/readyz
```

After verifying the service, create a fresh backup and remove the
`.pre-restore.<timestamp>` directory only when it is no longer needed.

## Failure diagnostics

| Symptom | Check |
|---|---|
| `403 stack_not_allowed` | body `stack` must be `all-the-rest_spaces` |
| `403 event_not_allowed` | deploy must be `workflow_dispatch` from `main`, never `workflow_run` |
| `409 env_missing` / `env_unsafe` / `env_insecure` | `$STACK/.env` must exist as a regular `root:root 0600` file |
| `409 compose_missing` | `deploy/compose.yaml` on `main` + mirror for the pinned path |
| pull `unauthorized` | GHCR package `all-the-rest/spaces` must be public (`docs/deployment.md`) |
| `204` but 502 from Caddy | container not healthy or `webnet`/loopback upstream mismatch; check `/readyz` on `127.0.0.1:8080` and Caddy logs |
