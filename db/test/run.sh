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
for f in test/setup.sql ../server/migrations/001_schema.sql ../server/migrations/002_security.sql ../server/migrations/003_wishlist_library.sql ../server/migrations/004_privacy.sql ../server/migrations/005_libraries.sql ../server/migrations/006_quotas.sql ../server/migrations/007_child_limits.sql ../server/migrations/008_child_social.sql ../server/migrations/009_content_ratings.sql ../server/migrations/010_rating_suggestions.sql ../server/migrations/011_chat_checkpoints.sql ../server/migrations/012_book_page.sql ../server/migrations/013_ao3_import.sql ../server/migrations/014_preferences.sql ../server/migrations/015_members.sql ../server/migrations/016_library_social.sql ../server/migrations/017_accounts_jobs.sql ../server/migrations/018_invite_only.sql ../server/migrations/019_limits_and_sources.sql ../server/migrations/020_import_paths.sql test/access_test.sql test/members_test.sql; do echo "== $f"; sql -o /dev/null < "$f"; done
echo PASS
