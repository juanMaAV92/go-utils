#!/usr/bin/env bash
# Runs a command with a temporary Postgres in TEST_POSTGRES_DSN and a temporary Redis
# in TEST_REDIS_ADDR:
#
#   scripts/test-db.sh go test -race ./...
#
# It creates its own containers, on free ports, and removes only those.
set -euo pipefail

pg="goutils-test-pg-$$"
rd="goutils-test-rd-$$"
trap 'docker rm -f "$pg" "$rd" >/dev/null 2>&1 || true' EXIT
docker run -d --rm --name "$pg" --tmpfs /var/lib/postgresql/data \
  -e POSTGRES_PASSWORD=postgres -p 127.0.0.1::5432 postgres:16-alpine \
  -c fsync=off -c max_connections=300 >/dev/null
docker run -d --rm --name "$rd" -p 127.0.0.1::6379 redis:7-alpine --save '' >/dev/null

wait_for() {
  for _ in $(seq 120); do
    if "${@:2}" >/dev/null 2>&1; then return; fi
    sleep 0.25
  done
  echo "$1 did not start" >&2
  exit 1
}
# Over TCP: while it initializes, Postgres only listens on the socket.
wait_for Postgres docker exec "$pg" pg_isready -h 127.0.0.1 -q
wait_for Redis docker exec "$rd" redis-cli -e ping

address=$(docker port "$pg" 5432/tcp | head -n 1)
export TEST_POSTGRES_DSN="postgres://postgres:postgres@$address/postgres?sslmode=disable"
TEST_REDIS_ADDR=$(docker port "$rd" 6379/tcp | head -n 1)
export TEST_REDIS_ADDR
"$@"
