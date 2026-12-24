# Update

Updates follow the strict serial order of the deploy-agent (see
`docs/deployment.md`): **green CI on an exact commit -> public GHCR image ->
deploy that exact tag**. Never run `docker compose pull` manually on a
production container while an image build is still in flight.

## Before updating

1. Take a backup (schema migrations run on startup):
   `sudo /projects/spaces/scripts/backup.sh`
2. Check the CI status of the target commit:

```sh
SHA=<40-char-commit-sha>
gh run list --repo all-the-rest/spaces --commit "$SHA" --workflow ci.yml --status success
gh api "repos/all-the-rest/spaces/commits/$SHA/check-runs" \
  --jq '[.check_runs[] | select(.name == "CI gate (push)") | .conclusion]'
```

3. Confirm the immutable image exists publicly:

```sh
tok="$(curl -fsS 'https://ghcr.io/token?service=ghcr.io&scope=repository:all-the-rest/spaces:pull' | jq -r .token)"
curl -s -o /dev/null -w '%{http_code}\n' -H "Authorization: Bearer $tok" \
  -H 'Accept: application/vnd.oci.image.index.v1+json, application/vnd.oci.image.manifest.v1+json' \
  "https://ghcr.io/v2/all-the-rest/spaces/manifests/$SHA"
```

## Automatic rollout (main)

A push to `main` with green CI triggers `release.yml` (publishes
`ghcr.io/all-the-rest/spaces:<sha>`), which dispatches `deploy.yml` with that
exact `image_tag`. If `main` advanced in the meantime, the dispatch aborts and
the newer commit's own chain takes over.

## Manual rollout / pinning a version

```sh
gh workflow run deploy.yml --ref main -f image_tag=<sha>
# Or a published release tag (e.g. v0.1.0):
gh workflow run deploy.yml --ref main -f image_tag=v0.1.0
```

`deploy.yml` requires `image_tag` and rejects `latest`, so production never
silently rolls out an unpinned build. Look at the workflow run log for the
deploy-agent's HTTP status (`204` = success).

## After updating

```sh
STACK=/opt/stacks/all-the-rest_spaces
docker compose -p all-the-rest_spaces -f "$STACK/compose.yaml" ps
docker compose -p all-the-rest_spaces -f "$STACK/compose.yaml" logs --tail=80 spaces
curl -fsS https://spaces.all-the.rest/readyz
curl -fsS https://spaces.all-the.rest/
```

- `/readyz` checks the SQLite connection; migration failures appear in the
  startup log and leave the container unhealthy.
- Check that `/opt/stacks/all-the-rest_spaces/compose.yaml` matches
  `deploy/compose.yaml` at the deployed commit.
- No `.env` changes are written by the deploy path; if configuration changed,
  edit `$STACK/.env` as `root:root 0600` first, then restart the stack:
  `docker compose -p all-the-rest_spaces -f "$STACK/compose.yaml" up -d --wait`.
- If anything fails, follow `docs/rollback.md`.
