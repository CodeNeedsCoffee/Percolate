#!/usr/bin/env bash
# Applies the schema to a throwaway Supabase Postgres container and runs the access tests.
set -euo pipefail
cd "$(dirname "$0")/.."
name=abs-schema-test
image=docker.io/supabase/postgres:17.6.1.143
podman run -d --rm --replace --pull=never --name "$name" -e POSTGRES_PASSWORD=test "$image" >/dev/null
trap 'podman stop -t 1 "$name" >/dev/null' EXIT
sql() { podman exec -i -e PGPASSWORD=test "$name" psql -h 127.0.0.1 -U supabase_admin -d postgres -v ON_ERROR_STOP=1 -q "$@"; }
for _ in $(seq 60); do sql -c 'select 1' >/dev/null 2>&1 && break; sleep 1; done
sleep 3
for f in test/setup.sql ../server/migrations/*.sql test/access_test.sql test/members_test.sql test/admin_test.sql test/services_test.sql test/features_test.sql test/lists_test.sql test/paper_test.sql test/circle_formats_test.sql test/root_test.sql; do echo "== $f"; sql -o /dev/null < "$f"; done
echo PASS
