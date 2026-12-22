#!/usr/bin/env bash
# Runs the server's end-to-end tests against a throwaway database with every migration applied.
set -euo pipefail
cd "$(dirname "$0")/.."
net=percolate-test
db=percolate-testdb
podman network exists "$net" || podman network create "$net" >/dev/null
podman run -d --rm --replace --pull=never --name "$db" --network "$net" -e POSTGRES_PASSWORD=test \
  docker.io/supabase/postgres:17.6.1.143 >/dev/null
trap 'podman stop -t 1 "$db" >/dev/null' EXIT
sql() { podman exec -i -e PGPASSWORD=test "$db" psql -h 127.0.0.1 -U supabase_admin -d postgres -v ON_ERROR_STOP=1 -q "$@"; }
for _ in $(seq 60); do sql -c 'select 1' >/dev/null 2>&1 && break; sleep 1; done
sleep 3
for f in db/test/setup.sql db/0*.sql; do sql -o /dev/null < "$f"; done
podman run --rm --security-opt label=disable --network "$net" \
  -v "$PWD":/src -v percolate-gomod:/go/pkg/mod -v percolate-gobuild:/root/.cache/go-build -w /src/server \
  -e CGO_ENABLED=0 -e PERCOLATE_TEST_DATABASE="postgres://supabase_admin:test@$db:5432/postgres" \
  docker.io/library/golang:1.26-alpine go test -tags integration -count=1 ./...
