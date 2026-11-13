#!/bin/bash
# Boot the forge on the database production holds.
#
# Production's database was written by one release and is opened by the next. This
# builds that state and then does what a roll does, in the order it does it:
#
#   1. the OLD gitd migrates a postgres, and the OLD init container's script runs
#      against it: the hanzo OAuth2 login source, the creator users, the
#      templates copied onto the volume. An account is then linked to an IAM
#      subject, as a sign-in under the old release left it.
#   2. the NEW gitd runs the NEW init container's script against that same
#      database and volume, and the server starts on it.
#   3. tests/upgrade/check.ts asserts what a person and the org-seeder see.
#
# The init scripts are read out of deployment values, so the test runs what the
# deployment runs: the env names, the commands, the order. Paths the init names
# (/data, /app/git/gitd, /etc/hanzo-git) are rewritten to a scratch tree, and
# su-exec, stat and chown are shimmed, because a laptop has none of them.
#
#   OLD_GITD     gitd of the release in production           (required)
#   NEW_GITD     gitd to roll to                             (required)
#   NEW_VALUES   deployment values of the roll: initContainers[0] and env (required)
#   OLD_VALUES   deployment values of production  (default tests/upgrade/production-1.26.51.yaml)
#   UPGRADE_TMP  a SHORT directory for the scratch tree (postgres's socket path is
#                limited to about a hundred characters; macOS's $TMPDIR is longer)
#
# Needs: postgres (initdb, pg_ctl, psql on PATH or PG_BIN), yq, jq, node, git, a built
# frontend (public/assets) and playwright's chromium.
set -euo pipefail

: "${OLD_GITD:?}" "${NEW_GITD:?}" "${NEW_VALUES:?}"
ROOT=$(cd "$(dirname "$0")/.." && pwd)
OLD_VALUES=${OLD_VALUES:-$ROOT/tests/upgrade/production-1.26.51.yaml}
OLD_GITD=$(cd "$(dirname "$OLD_GITD")" && pwd)/$(basename "$OLD_GITD")
NEW_GITD=$(cd "$(dirname "$NEW_GITD")" && pwd)/$(basename "$NEW_GITD")
[ -n "${PG_BIN:-}" ] && PATH="$PG_BIN:$PATH"

W=$(mktemp -d "${UPGRADE_TMP:-/tmp}/up.XXXXXX")
DATA=$W/data
ETC=$W/etc
PGDIR=$W/pg
SERVER_PID=""
IAM_PID=""
cleanup() {
  for p in $SERVER_PID $IAM_PID; do kill "$p" 2>/dev/null || true; done
  pg_ctl -D "$PGDIR" -m immediate stop >/dev/null 2>&1 || true
  if [ -n "${KEEP:-}" ]; then echo "kept $W"; else rm -rf "$W"; fi
}
trap cleanup EXIT
fail() { echo "FAIL: $*" >&2; [ -f "$W/server.log" ] && tail -40 "$W/server.log" >&2; exit 1; }
free_port() { node -e "const s=require('net').createServer();s.listen(0,'127.0.0.1',()=>{process.stdout.write(String(s.address().port));s.close()})"; }

PG_PORT=$(free_port) HTTP_PORT=$(free_port) IAM_PORT=$(free_port) EDGE_PORT=$(free_port)
ISSUER=http://localhost:$IAM_PORT
SITE=http://localhost:$EDGE_PORT

# --- shims for what the container has and a laptop does not -----------------------
mkdir -p "$W/bin" "$DATA/git" "$ETC/hanzo-git" "$ETC/hanzo-git-templates"
cat > "$W/bin/su-exec" <<'SH'
#!/bin/sh
shift
exec "$@"
SH
cat > "$W/bin/chown" <<'SH'
#!/bin/sh
exit 0
SH
# GNU `stat -c %u`, and `id -u git`, as the init reads them.
cat > "$W/bin/stat" <<'SH'
#!/bin/sh
[ "$1" = -c ] && [ "$2" = %u ] && exec /usr/bin/env id -u
exec /usr/bin/stat "$@"
SH
cat > "$W/bin/id" <<'SH'
#!/bin/sh
[ "$1" = -u ] && [ "$2" = git ] && exec /usr/bin/id -u
exec /usr/bin/id "$@"
SH
cat > "$W/bin/wget" <<'SH'
#!/bin/sh
# the fonts are CDN downloads the init tolerates failing
exit 1
SH
chmod +x "$W/bin/"*
echo '{}' > "$ETC/hanzo-git/group-team-map.json"
# What the old deployment's ConfigMap put on the volume. Marked, so a page that
# still serves one says so.
for t in home head_navbar footer_content; do echo '{{/* STALE-OVERRIDE */}}STALE-OVERRIDE' > "$ETC/hanzo-git-templates/$t.tmpl"; done

# --- the init and the server, read out of the deployment values -----------------------
script() { # values file, gitd path → the init script, its paths on the scratch tree
  # Through tokens, so a replacement is never matched again by the next one.
  yq -r '.initContainers[0].command[2]' "$1" |
    sed -e 's#/app/git/gitd#@GITD@#g' -e 's#/etc/hanzo-git-templates#@TEMPLATES@#g' \
        -e 's#/etc/hanzo-git#@CONF@#g' -e 's#/data#@DATA@#g' \
        -e 's#https://hanzo.id/.well-known#@ISSUER@/.well-known#g' |
    sed -e "s#@GITD@#$2#g" -e "s#@TEMPLATES@#$ETC/hanzo-git-templates#g" \
        -e "s#@CONF@#$ETC/hanzo-git#g" -e "s#@DATA@#$DATA#g" -e "s#@ISSUER@#$ISSUER#g"
}
# NAME=value lines from an env list, a secret's value being a dummy named for its key
envlist() { # values file, yq path of the list
  yq -o=json "$2" "$1" | jq -r '.[] | .name + "\u001f" + (.value // ("dummy-" + .valueFrom.secretKeyRef.key))'
}
run_env() { # a command with an env list, then the overrides
  local list=$1; shift
  local -a vars=()
  while IFS=$'\x1f' read -r k v; do [ -n "$k" ] && vars+=("$k=$v"); done <<<"$list"
  env "${vars[@]}" \
    PATH="$W/bin:$PATH" GIT_WORK_DIR="$DATA" GIT_CUSTOM="$DATA/git" USER=git \
    GIT__database__HOST="127.0.0.1:$PG_PORT" GIT__database__SSL_MODE=disable "$@"
}

# --- postgres ---------------------------------------------------------------------
initdb -D "$PGDIR" -A trust -U postgres >/dev/null
pg_ctl -D "$PGDIR" -o "-p $PG_PORT -c listen_addresses=127.0.0.1 -c unix_socket_directories=$PGDIR" -l "$W/pg.log" -w start >/dev/null
sql() { psql -h 127.0.0.1 -p "$PG_PORT" -U postgres -qtAX "${@:2}" -d "$1"; }
sql postgres -c "CREATE ROLE hanzo SUPERUSER LOGIN" -c "CREATE DATABASE git OWNER hanzo"

# --- IAM and the edge, for the old release's discovery and the new one's sign-in ----
IAM_PORT=$IAM_PORT EDGE_PORT=$EDGE_PORT FORGE_PORT=$HTTP_PORT node "$ROOT/tests/e2e/iam.ts" > "$W/iam.log" 2>&1 &
IAM_PID=$!
until curl -sf "$ISSUER/.well-known/openid-configuration" >/dev/null; do kill -0 "$IAM_PID" || fail "IAM stub exited"; sleep 0.2; done

# What the server runs with: the deployment's env, kept to what a laptop can reach.
server_env() {
  envlist "$NEW_VALUES" '.env' | grep -v -E '^GIT__(storage__|server__START_SSH|server__SSH_|git\.config__credential|packages__)' || true
  printf '%s\x1f%s\n' \
    GIT__server__HTTP_PORT "$HTTP_PORT" GIT__server__ROOT_URL "$SITE/" GIT__server__DOMAIN localhost \
    GIT__server__START_SSH_SERVER false GIT__repository__ROOT "$DATA/git/data/repositories" \
    GIT__indexer__REPO_INDEXER_PATH "$DATA/git/indexers/repos.bleve" \
    GIT__iam__ISSUER "$ISSUER" GIT__iam__CLIENT_SECRET e2e-secret \
    GIT__server__STATIC_ROOT_PATH "$ROOT" HANZO_TASKS_HOSTPORT "" TASKS_ADDR ""
}
apply_env() { # the image's server start: merge GIT__* into app.ini
  run_env "$(server_env)" "$1" config edit-ini --in-place --apply-env --config "$DATA/git/conf/app.ini"
}

# --- 1. production: the old release, and its init ---------------------------------------
echo "== old: $("$OLD_GITD" --version 2>&1 | head -1)"
mkdir -p "$DATA/git/conf"
printf '[security]\nINSTALL_LOCK = true\n' > "$DATA/git/conf/app.ini"
apply_env "$OLD_GITD"
run_env "$(envlist "$OLD_VALUES" '.initContainers[0].env')" sh -ec "$(script "$OLD_VALUES" "$OLD_GITD")" > "$W/old-init.log" 2>&1 || { cat "$W/old-init.log" >&2; fail "the old init failed: the test does not reproduce production"; }
grep -q "added OIDC source 'hanzo'" "$W/old-init.log" || fail "the old init did not add the hanzo source"

# An account an old sign-in linked to its IAM subject: login type OAuth2, the source, the link.
SRC=$(sql git -c "SELECT id FROM login_source WHERE name = 'hanzo' AND type = 6")
[ -n "$SRC" ] || fail "production's OAuth2 login source is not in the database"
run_env "$(server_env)" "$OLD_GITD" admin user create --username alice --email alice@hanzo.ai --random-password --must-change-password=false >/dev/null
sql git -c "UPDATE \"user\" SET login_type = 6, login_source = $SRC WHERE lower_name = 'alice'" \
  -c "INSERT INTO external_login_user (external_id, user_id, login_source_id, provider, email) SELECT 'iam-alice', id, $SRC, 'openidConnect', 'alice@hanzo.ai' FROM \"user\" WHERE lower_name = 'alice'"
USERS=$(sql git -c 'SELECT count(*) FROM "user"')
echo "production state: login_source=$(sql git -c 'SELECT count(*) FROM login_source') users=$USERS templates on the volume=$(find "$DATA/git/templates" -name '*.tmpl' | wc -l | tr -d ' ')"

# the old binary's own admin CLI reads that source, so the state is the state production reads
"$OLD_GITD" admin auth list --config "$DATA/git/conf/app.ini" 2>&1 | grep -q hanzo || fail "the old gitd cannot list the source it wrote"

# --- 2. the roll: the new init, against the same database and volume ------------------------
echo "== new: $("$NEW_GITD" --version 2>&1 | head -1)"
# the failure the revert named, reproduced on the new binary before the new init runs
if run_env "$(server_env)" "$NEW_GITD" admin auth list > "$W/auth-list.log" 2>&1; then
  echo "note: the new gitd lists sources without the migration"
else
  grep -q "unsupported Scan" "$W/auth-list.log" && echo "reproduced before the roll: $(grep -o 'unsupported Scan.*' "$W/auth-list.log" | head -1)"
fi

apply_env "$NEW_GITD"
run_env "$(envlist "$NEW_VALUES" '.initContainers[0].env')" sh -ec "$(script "$NEW_VALUES" "$NEW_GITD")" > "$W/new-init.log" 2>&1 || { cat "$W/new-init.log" >&2; fail "the new init failed"; }
[ "$(sql git -c 'SELECT count(*) FROM login_source')" = 0 ] || fail "login sources survived the migration"
# The new init adds the two accounts the native workload subjects resolve to, and
# nothing else; a second run of it is a no-op and does not fail.
[ "$(sql git -c 'SELECT count(*) FROM "user"')" = "$((USERS + 2))" ] || fail "the new init changed the users beyond the two workload accounts"
[ "$(sql git -c "SELECT count(*) FROM \"user\" WHERE is_admin AND type=0 AND login_name IN ('admin/hanzo-cloud','admin/hanzo-forge-reader')")" = 2 ] || fail "the workload accounts are not admin individuals linked by login_name"
run_env "$(envlist "$NEW_VALUES" '.initContainers[0].env')" sh -ec "$(script "$NEW_VALUES" "$NEW_GITD")" > "$W/new-init-again.log" 2>&1 || { cat "$W/new-init-again.log" >&2; fail "the new init is not idempotent"; }
[ "$(sql git -c 'SELECT count(*) FROM "user"')" = "$((USERS + 2))" ] || fail "a second run of the new init changed the users"
[ "$(sql git -c "SELECT count(*) FROM external_login_user WHERE external_id = 'iam-alice'")" = 1 ] || fail "the IAM link was lost"
for t in home.tmpl base/head_navbar.tmpl base/footer_content.tmpl custom/header.tmpl user/auth/signin.tmpl; do
  [ ! -e "$DATA/git/templates/$t" ] || fail "the new init left $t on the volume"
done
[ -s "$DATA/git/public/robots.txt" ] || fail "robots.txt was not written"
echo "ok - the new init ran: login_source=0, users and the IAM link kept, overrides removed, robots.txt written"

# the org-seeder sidecar's token command, as the sidecar runs it
SEEDER=$(run_env "$(server_env)" "$NEW_GITD" admin user generate-access-token --username zeekay --token-name "seeder-sidecar-$$" --scopes all --raw 2>/dev/null | tail -1)
[ -n "$SEEDER" ] || fail "generate-access-token printed no token"
[ -s "$DATA/git/seeder.token" ] || fail "the new init did not write seeder.token"
echo "ok - the org-seeder's token command mints a token (${#SEEDER} characters)"

# --- 3. the server ----------------------------------------------------------------------------
cd "$ROOT"
: > "$W/server.log"
run_env "$(server_env)" "$NEW_GITD" web > "$W/server.log" 2>&1 &
SERVER_PID=$!
for _ in $(seq 1 120); do
  grep -q "Listen: http://0.0.0.0:$HTTP_PORT" "$W/server.log" && break
  kill -0 "$SERVER_PID" 2>/dev/null || fail "the server exited"
  sleep 1
done
grep -q "Listen: http://0.0.0.0:$HTTP_PORT" "$W/server.log" || fail "the server never listened"
echo "ok - $(grep -o 'Listen: http://0.0.0.0:[0-9]*' "$W/server.log" | head -1)"
grep -q "unsupported Scan" "$W/server.log" && fail "the server logged the scan failure"

SITE=$SITE ISSUER=$ISSUER node "$ROOT/tests/upgrade/check.ts"
echo "PASS"
