#!/usr/bin/env bash
# Runs a command with a temporary Postgres in TEST_POSTGRES_DSN:
#
#   scripts/test-db.sh go test -race ./...
#
# It creates its own container, on a free port, and removes only that one.
set -euo pipefail

name="goutils-test-pg-$$"
docker run -d --rm --name "$name" --tmpfs /var/lib/postgresql/data \
  -e POSTGRES_PASSWORD=postgres -p 127.0.0.1::5432 postgres:16-alpine \
  -c fsync=off -c max_connections=300 >/dev/null
trap 'docker rm -f "$name" >/dev/null 2>&1 || true' EXIT

# Over TCP: while it initializes, Postgres only listens on the socket.
ready=
for _ in $(seq 120); do
  if docker exec "$name" pg_isready -h 127.0.0.1 -q 2>/dev/null; then ready=1 && break; fi
  sleep 0.25
done
[ -n "$ready" ] || { echo "Postgres did not start" >&2; exit 1; }

address=$(docker port "$name" 5432/tcp | head -n 1)
export TEST_POSTGRES_DSN="postgres://postgres:postgres@$address/postgres?sslmode=disable"
"$@"
