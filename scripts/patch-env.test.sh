#!/usr/bin/env bash
# Self-contained regression test for scripts/patch-env.sh (no root needed).
set -euo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
PATCH="$SCRIPT_DIR/patch-env.sh"
SECRET="do-not-print-this"

bash -n "$PATCH"
echo "PASS syntax: bash -n patch-env.sh"

TMP="$(mktemp -d)"
trap 'rm -rf -- "$TMP"' EXIT
ENV="$TMP/.env"
BEFORE="$TMP/.env.before"
LOG_OUT="$TMP/stdout.log"
LOG_ERR="$TMP/stderr.log"

printf '%s\n' 'all-the-rest/spaces' > "$TMP/.deploy-repository"
printf '# stub compose file for tests\n' > "$TMP/compose.yaml"

INITIAL_WORKSPACES='[{"id":"photography","name":"Workspace Photography","base_domain":"reisinger.pictures","publish_host":"publish.reisinger.pictures","share_host":"share.reisinger.pictures","classification_policy":"confirm","security_profile":"confidential"},{"id":"all-the-rest","name":"Workspace All the Rest","base_domain":"all-the.rest","publish_host":"publish.all-the.rest","share_host":"share.all-the.rest","classification_policy":"permissive","security_profile":"interactive"}]'
PATCHED_WORKSPACES='[{"id":"photography","name":"Workspace Photography","base_domain":"reisinger.pictures","publish_host":"publish.reisinger.pictures","share_host":"share.reisinger.pictures","classification_policy":"confirm","security_profile":"confidential","frame_ancestors":[]},{"id":"all-the-rest","name":"Workspace All the Rest","base_domain":"all-the.rest","publish_host":"publish.all-the.rest","share_host":"share.all-the.rest","classification_policy":"permissive","security_profile":"interactive","frame_ancestors":[]}]'

{
  echo 'SPACES_DEV=false'
  echo "SPACES_OIDC_CLIENT_SECRET=$SECRET"
  echo "SPACES_WORKSPACES=$INITIAL_WORKSPACES"
} > "$ENV"
chmod 0600 "$ENV"

assert_no_secret() {
  if grep -Fq -- "$SECRET" "$1" "$2"; then
    echo "FAIL: secret leaked into output" >&2
    exit 1
  fi
}

ws_with_origin() {
  python3 - "$1" <<'PY'
import json, sys
print(json.dumps([{
    "id": "all-the-rest",
    "name": "Workspace All the Rest",
    "base_domain": "all-the.rest",
    "publish_host": "publish.all-the.rest",
    "share_host": "share.all-the.rest",
    "classification_policy": "permissive",
    "security_profile": "interactive",
    "frame_ancestors": [sys.argv[1]],
}], separators=(",", ":")))
PY
}

# Positive: replace existing SPACES_WORKSPACES (adding frame_ancestors: []).
"$PATCH" SPACES_WORKSPACES "$PATCHED_WORKSPACES" --stack-dir "$TMP" --no-restart >"$LOG_OUT" 2>"$LOG_ERR"
assert_no_secret "$LOG_OUT" "$LOG_ERR"
grep -Fxq "SPACES_WORKSPACES=$PATCHED_WORKSPACES" "$ENV"
grep -Fxq "SPACES_OIDC_CLIENT_SECRET=$SECRET" "$ENV"
grep -Fxq 'SPACES_DEV=false' "$ENV"
[ "$(stat -c '%a' -- "$ENV")" = "600" ]
compgen -G "$TMP/.env.patch-backup.*" >/dev/null
echo "PASS: replace SPACES_WORKSPACES, secret unchanged, mode 0600, backup created"

# Positive: append missing SPACES_ADMIN_HOSTS.
"$PATCH" SPACES_ADMIN_HOSTS 'spaces.all-the.rest' --stack-dir "$TMP" --no-restart >"$LOG_OUT" 2>"$LOG_ERR"
assert_no_secret "$LOG_OUT" "$LOG_ERR"
grep -Fxq 'SPACES_ADMIN_HOSTS=spaces.all-the.rest' "$ENV"
grep -Fxq "SPACES_OIDC_CLIENT_SECRET=$SECRET" "$ENV"
grep -Fxq "SPACES_WORKSPACES=$PATCHED_WORKSPACES" "$ENV"
[ "$(stat -c '%a' -- "$ENV")" = "600" ]
[ "$(compgen -G "$TMP/.env.patch-backup.*" | wc -l)" -ge 2 ]
echo "PASS: append SPACES_ADMIN_HOSTS, other lines byte-for-byte preserved"

# Positive: exact non-empty frame_ancestors origin activates embedding.
ALLOWED_WORKSPACES="$(ws_with_origin 'https://parent.example:8443')"
"$PATCH" SPACES_WORKSPACES "$ALLOWED_WORKSPACES" --stack-dir "$TMP" --no-restart >"$LOG_OUT" 2>"$LOG_ERR"
assert_no_secret "$LOG_OUT" "$LOG_ERR"
grep -Fxq "SPACES_WORKSPACES=$ALLOWED_WORKSPACES" "$ENV"
grep -Fxq "SPACES_OIDC_CLIENT_SECRET=$SECRET" "$ENV"
[ "$(stat -c '%a' -- "$ENV")" = "600" ]
echo "PASS: non-empty frame_ancestors origin applied, secret unchanged"

neg() {
  local label="$1" key="$2" value="$3"
  cp -- "$ENV" "$BEFORE"
  if "$PATCH" "$key" "$value" --stack-dir "$TMP" --no-restart >"$LOG_OUT" 2>"$LOG_ERR"; then
    echo "FAIL (expected non-zero): $label" >&2
    exit 1
  fi
  cmp -s -- "$ENV" "$BEFORE" || { echo "FAIL (.env changed): $label" >&2; exit 1; }
  assert_no_secret "$LOG_OUT" "$LOG_ERR"
  echo "PASS negative: $label"
}

neg 'disallowed key' 'SPACES_OIDC_CLIENT_SECRET' "$SECRET"
neg 'invalid JSON' 'SPACES_WORKSPACES' '[{"id":'
neg 'wildcard frame_ancestors' 'SPACES_WORKSPACES' "$(ws_with_origin 'https://*.example.com')"
neg 'CSP metacharacter' 'SPACES_WORKSPACES' "$(ws_with_origin 'https://parent.example;sandbox')"
neg 'trailing colon' 'SPACES_WORKSPACES' "$(ws_with_origin 'https://parent.example:')"
neg 'invalid IPv6 origin' 'SPACES_WORKSPACES' "$(ws_with_origin 'https://[::::]:443')"
neg 'IPv6 zone id' 'SPACES_WORKSPACES' "$(ws_with_origin 'https://[fe80::1%25eth0]')"
neg 'empty workspace array' 'SPACES_WORKSPACES' '[]'
neg 'invalid admin host' 'SPACES_ADMIN_HOSTS' 'spaces.all-the.rest,bad host'

# Negative: unknown CLI option must not echo the token (could be a secret).
cp -- "$ENV" "$BEFORE"
if "$PATCH" "--$SECRET" --stack-dir "$TMP" --no-restart >"$LOG_OUT" 2>"$LOG_ERR"; then
  echo "FAIL (expected non-zero): unknown option" >&2
  exit 1
fi
cmp -s -- "$ENV" "$BEFORE" || { echo "FAIL (.env changed): unknown option" >&2; exit 1; }
assert_no_secret "$LOG_OUT" "$LOG_ERR"
echo "PASS negative: unknown option does not echo token"

# Negative: write exhaustion must never promote a truncated temp file to .env.
cp -- "$ENV" "$BEFORE"
BIG_HOSTS="$(python3 -c 'print("a"*12030, end="")')"
if ( ulimit -f 8; "$PATCH" SPACES_ADMIN_HOSTS "$BIG_HOSTS" --stack-dir "$TMP" --no-restart ) >"$LOG_OUT" 2>"$LOG_ERR"; then
  echo "FAIL (expected non-zero): write limit" >&2
  exit 1
fi
cmp -s -- "$ENV" "$BEFORE" || { echo "FAIL (.env changed): write limit" >&2; exit 1; }
assert_no_secret "$LOG_OUT" "$LOG_ERR"
echo "PASS negative: write limit leaves .env intact"

# Negative: symlink .env must be rejected without touching the target.
mv -- "$ENV" "$TMP/.env.real"
ln -s "$TMP/.env.real" "$ENV"
cp -- "$TMP/.env.real" "$BEFORE"
if "$PATCH" SPACES_ADMIN_HOSTS 'spaces.all-the.rest' --stack-dir "$TMP" --no-restart >"$LOG_OUT" 2>"$LOG_ERR"; then
  echo "FAIL (expected non-zero): symlink .env" >&2
  exit 1
fi
[ -L "$ENV" ]
cmp -s -- "$TMP/.env.real" "$BEFORE"
assert_no_secret "$LOG_OUT" "$LOG_ERR"
rm -- "$ENV"
mv -- "$TMP/.env.real" "$ENV"
echo "PASS negative: symlink .env"

# Negative: wrong .deploy-repository marker.
printf '%s\n' 'other/repository' > "$TMP/.deploy-repository"
cp -- "$ENV" "$BEFORE"
if "$PATCH" SPACES_ADMIN_HOSTS 'spaces.all-the.rest' --stack-dir "$TMP" --no-restart >"$LOG_OUT" 2>"$LOG_ERR"; then
  echo "FAIL (expected non-zero): wrong .deploy-repository marker" >&2
  exit 1
fi
cmp -s -- "$ENV" "$BEFORE"
assert_no_secret "$LOG_OUT" "$LOG_ERR"
printf '%s\n' 'all-the-rest/spaces' > "$TMP/.deploy-repository"
echo "PASS negative: wrong .deploy-repository marker"

echo "ALL PASS"
