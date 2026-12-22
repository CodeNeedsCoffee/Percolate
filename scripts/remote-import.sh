#!/usr/bin/env bash
# Imports a copy of an Audiobookshelf library on the server host into a test volume, with a
# temporary database. The source is mounted read-only. Leaves the containers so they can be checked.
# Usage: scripts/remote-import.sh ssh-host /path/to/audiobooks
set -euo pipefail
cd "$(dirname "$0")/.."
host="${1:?ssh host}" source_dir="${2:?folder to read}"
r() { ssh -o BatchMode=yes "$host" "$@"; }
owner=00000000-0000-0000-0009-000000000001
./scripts/go.sh go build -o /src/bin/percolate ./cmd/percolate
r 'docker rm -f percolate-testdb percolate-import >/dev/null 2>&1; docker volume rm percolate-library >/dev/null 2>&1; docker network create percolate-test >/dev/null 2>&1; docker volume create percolate-bin >/dev/null; docker volume create percolate-library >/dev/null'
r 'docker run -d --name percolate-testdb --network percolate-test --memory 2g -e PGCTLTIMEOUT=900 -e POSTGRES_PASSWORD=test supabase/postgres:17.6.1.143 >/dev/null'
r 'ok=0; for i in $(seq 420); do if docker exec -e PGPASSWORD=test percolate-testdb psql -h 127.0.0.1 -U supabase_admin -d postgres -c "select 1" >/dev/null 2>&1; then ok=$((ok+1)); else ok=0; fi; [ $ok -ge 8 ] && exit 0; sleep 2; done; exit 1'
sql() { r 'docker exec -i -e PGPASSWORD=test percolate-testdb psql -h 127.0.0.1 -U supabase_admin -d postgres -v ON_ERROR_STOP=1 -q -o /dev/null'; }
for f in db/test/setup.sql server/migrations/*.sql; do sql < "$f" 2>&1 | grep -v NOTICE || true; done
sql <<SQL
insert into auth.users (id) values ('$owner');
insert into public.profiles (id, username, display_name) values ('$owner', 'importer', 'Importer');
insert into private.staff values ('$owner');
SQL
r 'docker run --rm -i -v percolate-bin:/b alpine sh -c "cat > /b/percolate && chmod +x /b/percolate"' < bin/percolate
r "docker run -d --name percolate-import --network percolate-test --memory 1g --cpus 2 \
  -v percolate-bin:/b:ro -v percolate-library:/library -v '$source_dir':/source:ro \
  -e SUPABASE_URL=http://unused.invalid -e SUPABASE_ANON_KEY=unused -e PERCOLATE_LIBRARY=/library \
  -e DATABASE_URL=postgres://supabase_admin:test@percolate-testdb:5432/postgres \
  alpine /b/percolate import /source $owner >/dev/null"
r 'docker wait percolate-import; docker logs percolate-import 2>&1 | tail -40'
