#!/bin/bash
set -euo pipefail

CONTAINER_RUNTIME="${CONTAINER_RUNTIME:-docker}"
CONTAINER_NAME="forge-e2e-runner-$$"

free_port() {
  node -e "const s=require('net').createServer();s.listen(0,'127.0.0.1',()=>{process.stdout.write(String(s.address().port));s.close()})"
}

detect_playwright_mode() {
  if [ "${PLAYWRIGHT_MODE:-auto}" = "local" ] || [ "${PLAYWRIGHT_MODE:-auto}" = "container" ]; then
    return
  fi

  PLAYWRIGHT_MODE="local"

  if [ "$(uname -s)" = "Linux" ]; then
    # playwright only supports ubuntu/debian officially
    if ! grep -qE '^ID(_LIKE)?=.*(ubuntu|debian)' /etc/os-release 2>/dev/null; then
        PLAYWRIGHT_MODE="container"
    fi
  fi
}

wait_for_container() {
  local max_wait=30
  local elapsed=0
  echo "Waiting for container to start..."
  while ! (echo > "/dev/tcp/127.0.0.1/$PLAYWRIGHT_SERVER_PORT") 2>/dev/null; do
    if [ "$("$CONTAINER_RUNTIME" inspect -f '{{.State.Running}}' "$CONTAINER_NAME" 2>/dev/null)" != "true" ]; then
      echo "Error: container exited before becoming ready." >&2
      "$CONTAINER_RUNTIME" logs "$CONTAINER_NAME" >&2 || true
      return 1
    fi
    if [ "$elapsed" -ge "$max_wait" ]; then
      echo "Error: container did not become ready after ${max_wait}s." >&2
      "$CONTAINER_RUNTIME" logs "$CONTAINER_NAME" >&2 || true
      return 1
    fi
    sleep 1
    elapsed=$((elapsed + 1))
  done
  echo "Container is ready."
}

CMD="${1:-run}"
if [ "$CMD" = "install" ] || [ "$CMD" = "run" ]; then
  [ $# -gt 0 ] && shift
else
  CMD="run"
fi

detect_playwright_mode

if [ "$PLAYWRIGHT_MODE" = "container" ]; then
  if ! command -v "$CONTAINER_RUNTIME" >/dev/null 2>&1; then
    echo "error: PLAYWRIGHT_MODE=container but '$CONTAINER_RUNTIME' is not installed." >&2
    echo "Install docker/podman or set CONTAINER_RUNTIME to an available runtime." >&2
    exit 1
  fi
  PLAYWRIGHT_VERSION=$(sed -n 's/.*"@playwright\/test"[[:space:]]*:[[:space:]]*"[^[:digit:]]*\([^"]*\)".*/\1/p' package.json)
  if ! [[ "$PLAYWRIGHT_VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ ]]; then
    echo "error: invalid @playwright/test version in package.json: '${PLAYWRIGHT_VERSION}'" >&2
    exit 1
  fi
  PLAYWRIGHT_IMAGE="mcr.microsoft.com/playwright:v${PLAYWRIGHT_VERSION}-noble"
fi

if [ "$CMD" = "install" ]; then
  if [ "$PLAYWRIGHT_MODE" = "local" ]; then
    # on GitHub Actions VMs, playwright's system deps are pre-installed
    if [ -z "${GITHUB_ACTIONS:-}" ]; then
      # shellcheck disable=SC2086 # flag string
      pnpm exec playwright install --with-deps chromium firefox ${PLAYWRIGHT_FLAGS:-}
    else
      # shellcheck disable=SC2086 # flag string
      pnpm exec playwright install chromium firefox ${PLAYWRIGHT_FLAGS:-}
    fi
  else
    echo "Running playwright in container as host distro is not supported by playwright directly"
    if ! "$CONTAINER_RUNTIME" image inspect "$PLAYWRIGHT_IMAGE" >/dev/null 2>&1; then
      "$CONTAINER_RUNTIME" pull "$PLAYWRIGHT_IMAGE"
    fi
  fi
  exit 0
fi

# Create isolated work directory
WORK_DIR=$(mktemp -d)

# Find random free ports: the forge, the IAM stub, and the edge in front of the
# forge that answers IAM's credential paths on its origin (tests/e2e/iam.ts).
FREE_PORT=$(free_port)
IAM_PORT=$(free_port)
EDGE_PORT=$(free_port)

cleanup() {
  if [ "$PLAYWRIGHT_MODE" = "container" ]; then
    "$CONTAINER_RUNTIME" stop "$CONTAINER_NAME" >/dev/null 2>&1 || true
  fi
  if [ -n "${SERVER_PID:-}" ]; then
    kill "$SERVER_PID" 2>/dev/null || true
    wait "$SERVER_PID" 2>/dev/null || true
  fi
  if [ -n "${IAM_PID:-}" ]; then
    kill "$IAM_PID" 2>/dev/null || true
    wait "$IAM_PID" 2>/dev/null || true
  fi
  rm -rf "$WORK_DIR"
}
trap cleanup EXIT

if [ "$PLAYWRIGHT_MODE" = "container" ]; then
  PLAYWRIGHT_SERVER_PORT=$(free_port)
  # --network=host: container needs host loopback to reach forge.
  "$CONTAINER_RUNTIME" run --network=host --name "$CONTAINER_NAME" -d --rm --init --workdir /home/pwuser --user pwuser "$PLAYWRIGHT_IMAGE" /bin/sh -c "npx -y playwright@${PLAYWRIGHT_VERSION} run-server --port ${PLAYWRIGHT_SERVER_PORT} --host 0.0.0.0"

  if ! wait_for_container; then
    exit 1
  fi
fi

# Write config file for isolated instance
mkdir -p "$WORK_DIR/custom/conf"
cat > "$WORK_DIR/custom/conf/app.ini" <<EOF
[database]
DB_TYPE = sqlite3
PATH = $WORK_DIR/data/forge.db

[server]
HTTP_PORT = $FREE_PORT
ROOT_URL = http://localhost:$EDGE_PORT
STATIC_ROOT_PATH = $(pwd)

[iam]
ISSUER = http://localhost:$IAM_PORT
CLIENT_ID = hanzo-git
CLIENT_SECRET = e2e-secret

[oauth2_client]
ENABLE_AUTO_REGISTRATION = true
USERNAME = email

[security]
INSTALL_LOCK = true

[service]
ENABLE_CAPTCHA = false

[ui.notification]
EVENT_SOURCE_UPDATE_TIME = 500ms

[log]
MODE = console
LEVEL = Warn

[markup.test-external]
ENABLED = true
FILE_EXTENSIONS = .external
RENDER_COMMAND = cat
IS_INPUT_FILE = false
RENDER_CONTENT_MODE = iframe
EOF

export GIT_WORK_DIR="$WORK_DIR"
export GIT_TEST_E2E=true

# IAM and the edge, before the forge they answer for
IAM_PORT="$IAM_PORT" EDGE_PORT="$EDGE_PORT" FORGE_PORT="$FREE_PORT" node tests/e2e/iam.ts > "$WORK_DIR/iam.log" 2>&1 &
IAM_PID=$!

# Start server
echo "Starting server on port $FREE_PORT behind the edge on $EDGE_PORT (workdir: $WORK_DIR)..."
if [ -n "${GIT_TEST_E2E_DEBUG:-}" ]; then
  "./$EXECUTABLE" web &
else
  "./$EXECUTABLE" web > "$WORK_DIR/server.log" 2>&1 &
fi
SERVER_PID=$!

# Wait for server to be reachable
E2E_URL="http://localhost:$EDGE_PORT"
MAX_WAIT=120
ELAPSED=0
while ! curl -sf --max-time 5 "$E2E_URL" > /dev/null 2>&1; do
  if ! kill -0 "$SERVER_PID" 2>/dev/null; then
    echo "error: server process exited unexpectedly. Server log:" >&2
    cat "$WORK_DIR/server.log" 2>/dev/null >&2 || true
    exit 1
  fi
  if [ "$ELAPSED" -ge "$MAX_WAIT" ]; then
    echo "error: server not reachable after ${MAX_WAIT}s. Server log:" >&2
    cat "$WORK_DIR/server.log" 2>/dev/null >&2 || true
    exit 1
  fi
  sleep 2
  ELAPSED=$((ELAPSED + 2))
done

echo "server is ready at $E2E_URL"

GIT_TEST_E2E_DOMAIN="e2e.example.com"
GIT_TEST_E2E_USER="e2e-admin"
GIT_TEST_E2E_PASSWORD="password"
GIT_TEST_E2E_EMAIL="$GIT_TEST_E2E_USER@$GIT_TEST_E2E_DOMAIN"

# Create admin test user
"./$EXECUTABLE" admin user create \
  --username "$GIT_TEST_E2E_USER" \
  --password "$GIT_TEST_E2E_PASSWORD" \
  --email "$GIT_TEST_E2E_EMAIL" \
  --must-change-password=false \
  --admin

# timeout multiplier to make the tests pass on slow CI runners while using
# factor 1 on a fast local machine like a MacBook Pro M1+
if [ -z "${GIT_TEST_E2E_TIMEOUT_FACTOR:-}" ]; then
  if [ -n "${CI:-}" ]; then
    GIT_TEST_E2E_TIMEOUT_FACTOR=4
  else
    GIT_TEST_E2E_TIMEOUT_FACTOR=1
  fi
fi

export GIT_TEST_E2E_URL="$E2E_URL"
export GIT_TEST_E2E_IAM_URL="http://localhost:$IAM_PORT"
export GIT_TEST_E2E_DOMAIN
export GIT_TEST_E2E_USER
export GIT_TEST_E2E_PASSWORD
export GIT_TEST_E2E_EMAIL
export GIT_TEST_E2E_TIMEOUT_FACTOR

if [ "$PLAYWRIGHT_MODE" = "container" ]; then
  export PW_TEST_CONNECT_WS_ENDPOINT="ws://127.0.0.1:${PLAYWRIGHT_SERVER_PORT}/"
fi
pnpm exec playwright test "$@"
