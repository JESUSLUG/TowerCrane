#!/usr/bin/env bash
# End-to-end tests with the real OpenTofu and Floci (a local AWS emulator):
#
#   backend/e2e/run.sh                      every scenario
#   backend/e2e/run.sh -run TestSimple -v   any flag of "go test"
#   backend/e2e/run.sh web                  the web interface (see README.md)
#   backend/e2e/run.sh floci                the backend's own tests that need Floci
#
# It starts its own Postgres and Floci and removes them at the end: yours
# aren't touched. Needs docker, go and tofu.
set -euo pipefail
cd "$(dirname "$0")/.."

name="towercrane-e2e-$$"
cleanup() { docker rm -f -v "$name-db" "$name-floci" >/dev/null 2>&1 || true; }
server=
trap cleanup EXIT

floci=$(sed -n 's/^ *image: \(floci\/floci:.*\)$/\1/p' ../docker-compose.yml)
docker run -d --name "$name-db" -p 127.0.0.1::5432 -e POSTGRES_USER=towercrane -e POSTGRES_PASSWORD=towercrane \
  -e POSTGRES_DB=towercrane_e2e postgres:16-alpine >/dev/null
docker run -d --name "$name-floci" -p 127.0.0.1::4566 -e FLOCI_DEFAULT_REGION=us-east-1 \
  -e FLOCI_DEFAULT_ACCOUNT_ID=000000000000 "$floci" >/dev/null

port() { docker port "$1" "$2" | head -n1 | sed 's/.*://'; }
export DB_HOST=127.0.0.1 DB_USER=towercrane DB_PASSWORD=towercrane DB_NAME=towercrane_e2e DB_SSLMODE=disable
DB_PORT=$(port "$name-db" 5432); export DB_PORT
FLOCI_ENDPOINT="http://localhost:$(port "$name-floci" 4566)"; export FLOCI_ENDPOINT
export TOWERCRANE_E2E=1

ready() { docker exec "$name-db" pg_isready -q -h 127.0.0.1 && curl -s -o /dev/null "$FLOCI_ENDPOINT"; }
for _ in $(seq 60); do ready && break; sleep 0.5; done
ready || { echo "Postgres or Floci didn't start" >&2; exit 1; }

if [ "${1:-}" = web ]; then
  shift
  files=$(mktemp -d)
  trap 'kill "$server" 2>/dev/null || true; cleanup; rm -rf "$files"' EXIT
  go build -o "$files/server" ./e2e/web & build=$!
  (cd ../frontend && npx vite build --outDir "$files/web" --emptyOutDir --logLevel warn)
  wait "$build"
  mkfifo "$files/ready"
  "$files/server" "$files/data" "$files/web" >"$files/ready" & server=$!
  read -r E2E_BASE_URL <"$files/ready" || { echo "TowerCrane didn't start" >&2; exit 1; }
  export E2E_BASE_URL E2E_EMAIL=e2e@example.com E2E_PASSWORD=e2e-only-password E2E_FLOCI="$FLOCI_ENDPOINT"
  (cd ../frontend && npx playwright test "$@")
elif [ "${1:-}" = floci ]; then
  shift
  # Without them the tests are skipped, and that would look like a pass.
  for engine in tofu terragrunt; do
    command -v "$engine" >/dev/null || { echo "$engine is needed" >&2; exit 1; }
  done
  go test -count=1 -run Floci -v ./internal/cloud ./internal/api "$@"
else
  go test -count=1 -timeout 20m ./e2e "$@"
fi
