#!/usr/bin/env bash
# Atomic, allowlisted patcher for non-secret env variables of the production
# Spaces stack. Never prints a value or any other line of .env.
set -euo pipefail
umask 077

STACK_DIR="/opt/stacks/all-the-rest_spaces"
NO_RESTART="false"
KEY=""
VALUE=""
HAVE_KEY="false"
HAVE_VALUE="false"

usage() {
  cat <<'EOF'
Usage: patch-env.sh KEY VALUE [--stack-dir DIR] [--no-restart]

Allowlisted keys: SPACES_WORKSPACES, SPACES_ADMIN_HOSTS
Default stack dir: /opt/stacks/all-the-rest_spaces

Patches only the KEY= line of .env (or appends it if absent), keeps every other
line byte-for-byte, creates an 0600 backup before replacing .env atomically, and
restarts the stack unless --no-restart is given.
EOF
}

die() { echo "patch-env: $*" >&2; exit 1; }

while [ "$#" -gt 0 ]; do
  case "$1" in
    --stack-dir) [ "$#" -ge 2 ] || die "--stack-dir requires a directory"; STACK_DIR="$2"; shift 2 ;;
    --no-restart) NO_RESTART="true"; shift ;;
    -h|--help) usage; exit 0 ;;
    -*) die "unknown option (see --help)" ;;
    *)
      if [ "$HAVE_KEY" = "false" ]; then
        KEY="$1"; HAVE_KEY="true"
      elif [ "$HAVE_VALUE" = "false" ]; then
        VALUE="$1"; HAVE_VALUE="true"
      else
        die "unexpected positional argument"
      fi
      shift ;;
  esac
done

[ "$HAVE_KEY" = "true" ] && [ "$HAVE_VALUE" = "true" ] || { usage >&2; exit 2; }

case "$KEY" in
  SPACES_WORKSPACES|SPACES_ADMIN_HOSTS) ;;
  *) die "key is not in the allowlist (SPACES_WORKSPACES, SPACES_ADMIN_HOSTS)" ;;
esac

for cmd in python3 stat cp mv mktemp chmod date; do
  command -v "$cmd" >/dev/null 2>&1 || die "missing required command: $cmd"
done

[ -d "$STACK_DIR" ] || die "stack directory not found: $STACK_DIR"
MARKER="$STACK_DIR/.deploy-repository"
[ -f "$MARKER" ] && [ ! -L "$MARKER" ] || die "missing or invalid .deploy-repository marker"
marker="$(sed -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//' "$MARKER")"
[ "$marker" = "all-the-rest/spaces" ] || die "unexpected .deploy-repository marker"

ENV_FILE="$STACK_DIR/.env"
[ -e "$ENV_FILE" ] || die ".env not found: $ENV_FILE"
[ -f "$ENV_FILE" ] && [ ! -L "$ENV_FILE" ] || die ".env must be a regular file (not a symlink)"
owner="$(stat -c '%u:%g' -- "$ENV_FILE")"
[ "$owner" = "$(id -u):$(id -g)" ] || die ".env must be owned by the caller (uid/gid mismatch)"
mode="$(stat -c '%a' -- "$ENV_FILE")"
[ "$mode" = "600" ] || die ".env must have mode 0600 (found $mode)"

# Validation and byte-preserving patch generation. PATCH_VALUE is passed via the
# environment, never on a printed line; diagnostics never echo the value.
py_patch() {
  PATCH_VALUE="$VALUE" python3 - "$ENV_FILE" "$KEY" "$1" "${2:-}" <<'PY'
import ipaddress
import json
import os
import re
import stat
import sys

env_file, key, mode, target = sys.argv[1], sys.argv[2], sys.argv[3], sys.argv[4]
value = os.environ["PATCH_VALUE"]

DNS_ORIGIN = re.compile(r"https://([A-Za-z0-9-]+\.)*[A-Za-z0-9-]+(:[0-9]+)?", re.IGNORECASE)
IPV6_ORIGIN = re.compile(r"https://\[([0-9A-Fa-f:.]+)\](:[0-9]+)?", re.IGNORECASE)
ADMIN_HOST = re.compile(r"[A-Za-z0-9.-]+(:[0-9]+)?")
REQUIRED = ("id", "name", "base_domain", "publish_host", "share_host")
OPTIONAL = ("classification_policy", "security_profile", "frame_ancestors")


def fail(reason):
    print("patch-env: validation failed: " + reason, file=sys.stderr)
    sys.exit(1)


def no_duplicate_keys(pairs):
    out = {}
    for k, v in pairs:
        if k in out:
            fail("duplicate JSON key")
        out[k] = v
    return out


def reject_constant(name):
    raise ValueError("non-standard JSON constant: " + name)


if "\n" in value or "\r" in value or "\x00" in value:
    fail("value must be a single line")

if key == "SPACES_WORKSPACES":
    try:
        workspaces = json.loads(
            value,
            object_pairs_hook=no_duplicate_keys,
            parse_constant=reject_constant,
        )
    except ValueError:
        fail("SPACES_WORKSPACES must be strict JSON")
    if not isinstance(workspaces, list) or not workspaces:
        fail("SPACES_WORKSPACES must be a non-empty JSON array")
    ids = set()
    for ws in workspaces:
        if not isinstance(ws, dict):
            fail("each workspace must be a JSON object")
        for field in REQUIRED:
            if field not in ws or not isinstance(ws[field], str) or not ws[field]:
                fail("missing or empty required workspace field")
        if ws["id"] in ids:
            fail("duplicate workspace id")
        ids.add(ws["id"])
        for field in ws:
            if field not in REQUIRED and field not in OPTIONAL:
                fail("unknown workspace field")
        for field in ("classification_policy", "security_profile"):
            if field in ws and not isinstance(ws[field], str):
                fail("optional workspace field must be a string")
        if "frame_ancestors" in ws:
            ancestors = ws["frame_ancestors"]
            if not isinstance(ancestors, list):
                fail("frame_ancestors must be an array")
            for origin in ancestors:
                ipv6 = IPV6_ORIGIN.fullmatch(origin) if isinstance(origin, str) else None
                try:
                    valid_ipv6 = bool(ipv6 and ipaddress.IPv6Address(ipv6.group(1)))
                except ValueError:
                    valid_ipv6 = False
                if not isinstance(origin, str) or not (
                    DNS_ORIGIN.fullmatch(origin) or valid_ipv6
                ):
                    fail("frame_ancestors entry must be an exact HTTPS origin")
elif key == "SPACES_ADMIN_HOSTS":
    hosts = value.split(",")
    if not hosts or any(not ADMIN_HOST.fullmatch(h) for h in hosts):
        fail("SPACES_ADMIN_HOSTS must be comma-separated hosts without whitespace or empty entries")
else:
    fail("key not in allowlist")

if mode == "validate":
    sys.exit(0)
if mode != "apply" or not target:
    fail("internal error: invalid mode")

# Re-open with O_NOFOLLOW and verify ownership/mode to close the TOCTOU window
# between the Bash preconditions and the read/write below.
fd = os.open(env_file, os.O_RDONLY | os.O_NOFOLLOW | os.O_CLOEXEC)
try:
    st = os.fstat(fd)
    if stat.S_IMODE(st.st_mode) != 0o600 or st.st_uid != os.geteuid() or st.st_gid != os.getegid():
        fail(".env ownership or mode changed before patch")
    content = os.read(fd, 1 << 30)
finally:
    os.close(fd)

prefix = key.encode("ascii") + b"="
lines = content.splitlines(keepends=True)
matches = [i for i, line in enumerate(lines) if line.startswith(prefix)]
if len(matches) > 1:
    fail("multiple lines for key")

new_line = prefix + value.encode("utf-8")
if matches:
    idx = matches[0]
    old = lines[idx]
    if old.endswith(b"\r\n"):
        ending = b"\r\n"
    elif old.endswith(b"\n"):
        ending = b"\n"
    else:
        ending = b""
    lines[idx] = new_line + ending
    out = b"".join(lines)
else:
    if content and not content.endswith(b"\n"):
        out = content + b"\n" + new_line + b"\n"
    else:
        out = content + new_line + b"\n"

try:
    out_fd = os.open(target, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW | os.O_CLOEXEC, 0o600)
    try:
        view = memoryview(out)
        while view:
            written = os.write(out_fd, view)
            if written <= 0:
                fail("short write to temp file; original .env unchanged")
            view = view[written:]
        os.fsync(out_fd)
    finally:
        os.close(out_fd)
except OSError:
    fail("temp file write failed; original .env unchanged")
PY
}

py_patch validate

STAMP="$(date -u +%Y%m%dT%H%M%S.%NZ)"
BACKUP="$STACK_DIR/.env.patch-backup.$STAMP"
cp -- "$ENV_FILE" "$BACKUP"
chmod 0600 "$BACKUP"
[ "$(stat -c '%a' -- "$BACKUP")" = "600" ] || die "backup is not mode 0600"

TMP="$(mktemp "$STACK_DIR/.env.patch.XXXXXX")"
cleanup() { rm -f -- "$TMP"; }
trap cleanup EXIT
# mktemp reserves the unique name; remove the placeholder so Python creates it
# exclusively with O_EXCL|O_NOFOLLOW and mode 0600.
rm -f -- "$TMP"
py_patch apply "$TMP"
chmod 0600 "$TMP"
mv -f -- "$TMP" "$ENV_FILE"
trap - EXIT

[ "$(stat -c '%a' -- "$ENV_FILE")" = "600" ] || die ".env is not mode 0600 after patch; rollback from $BACKUP"

printf -v q_backup '%q' "$BACKUP"
printf -v q_env '%q' "$ENV_FILE"
printf -v q_compose '%q' "$STACK_DIR/compose.yaml"
echo "patched $KEY; backup: $BACKUP"
echo "rollback: cp -- $q_backup $q_env && docker compose -p all-the-rest_spaces -f $q_compose up -d --wait"

if [ "$NO_RESTART" != "true" ]; then
  docker compose -p all-the-rest_spaces -f "$STACK_DIR/compose.yaml" up -d --wait
  ready="$(curl -fsS -H "Host: ${SPACES_HEALTHCHECK_HOST:-spaces.all-the.rest}" http://127.0.0.1:8080/readyz)"
  case "$ready" in
    *ready*) echo "status: ready" ;;
    *) die "/readyz did not report ready; rollback from $BACKUP" ;;
  esac
else
  echo "status: patched (restart skipped)"
fi
