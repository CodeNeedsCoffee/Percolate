#!/usr/bin/env bash
# Runs the end-to-end tests on a remote Docker host (the one the server will live on), then removes
# everything it started. Usage: scripts/remote-test.sh ssh-host
set -euo pipefail
cd "$(dirname "$0")/.."
host="${1:?usage: $0 ssh-host}"
r() { ssh -o BatchMode=yes "$host" "$@"; }
img=supabase/postgres:17.6.1.143
./scripts/go.sh sh -c 'go test -tags integration -c -o /src/bin/e2e.test ./internal/httpapi'
r 'docker rm -f percolate-testdb >/dev/null 2>&1; docker network create percolate-test >/dev/null 2>&1; true'
trap 'r "docker rm -f percolate-testdb >/dev/null; docker network rm percolate-test >/dev/null; docker volume rm percolate-bin >/dev/null"' EXIT
r "docker run -d --name percolate-testdb --network percolate-test --memory 2g -e PGCTLTIMEOUT=900 -e POSTGRES_PASSWORD=test $img >/dev/null"
# the image restarts its database once while setting up, so wait for it to stay up
r 'ok=0; for i in $(seq 420); do if docker exec -e PGPASSWORD=test percolate-testdb psql -h 127.0.0.1 -U supabase_admin -d postgres -c "select 1" >/dev/null 2>&1; then ok=$((ok+1)); else ok=0; fi; [ $ok -ge 8 ] && exit 0; sleep 2; done; echo "database never came up"; docker logs --tail 20 percolate-testdb; exit 1'
for f in db/test/setup.sql server/migrations/*.sql; do
  r 'docker exec -i -e PGPASSWORD=test percolate-testdb psql -h 127.0.0.1 -U supabase_admin -d postgres -v ON_ERROR_STOP=1 -q -o /dev/null' < "$f" 2>&1 | grep -v NOTICE || true
done
r 'docker volume create percolate-bin >/dev/null; docker run --rm -i -v percolate-bin:/b alpine sh -c "cat > /b/e2e && chmod +x /b/e2e"' < bin/e2e.test
r 'docker run --rm --name percolate-e2e --network percolate-test --memory 512m --cpus 2 -v percolate-bin:/b:ro -e PERCOLATE_TEST_DATABASE=postgres://supabase_admin:test@percolate-testdb:5432/postgres alpine /b/e2e -test.v -test.count=1'
