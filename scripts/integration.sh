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
for f in db/test/setup.sql server/migrations/*.sql; do sql -o /dev/null < "$f"; done
sql -c 'create database empty template template0'
podman exec -i -e PGPASSWORD=test "$db" psql -h 127.0.0.1 -U supabase_admin -d empty -v ON_ERROR_STOP=1 -q -o /dev/null <<SQL
create schema auth; create schema extensions; create extension if not exists pgcrypto with schema extensions;
create table auth.users (id uuid primary key);
create table auth.mfa_factors (id uuid primary key default gen_random_uuid(), user_id uuid, status text);
create function auth.uid() returns uuid language sql stable as 'select null::uuid';
create function auth.jwt() returns jsonb language sql stable as 'select null::jsonb';
SQL
podman run --rm --security-opt label=disable --network "$net" \
  -v "$PWD":/src -v percolate-gomod:/go/pkg/mod -v percolate-gobuild:/root/.cache/go-build -w /src/server \
  -e CGO_ENABLED=0 -e PERCOLATE_EMPTY_DATABASE="postgres://supabase_admin:test@$db:5432/empty" \
  -e PERCOLATE_TEST_DATABASE="postgres://supabase_admin:test@$db:5432/postgres" \
  docker.io/library/golang:1.26-alpine go test -p 1 -tags integration -count=1 ./...
