#!/usr/bin/env bash
# Proves a backup can be put back: makes a throwaway Percolate with a member and a book, lets the
# server back it up, restores into a second empty database and folder, and compares. It follows
# the steps in README, "Restore a backup", and touches nothing of yours.
set -euo pipefail
cd "$(dirname "$0")/.."
net=percolate-rehearse tag=percolate:rehearse
pg=docker.io/supabase/postgres:17.6.1.143 gotrue=docker.io/supabase/gotrue:v2.180.0
work=$(mktemp -d)
names="rehearse-src rehearse-dst rehearse-src-auth rehearse-dst-auth rehearse-server"
tidy() {
  podman rm -f $names >/dev/null 2>&1 || true
  podman network rm "$net" >/dev/null 2>&1 || true
  podman unshare rm -rf "$work"
}
trap tidy EXIT
podman rm -f $names >/dev/null 2>&1 || true
podman network rm "$net" >/dev/null 2>&1 || true
podman network create "$net" >/dev/null
echo "building the server"
podman build -q -t "$tag" server >/dev/null

sql() { local db=$1 role=$2; shift 2; podman exec -i -e PGPASSWORD=test "$db" psql -h 127.0.0.1 -U "$role" -d postgres -v ON_ERROR_STOP=1 -q "$@"; }
wait_for() { local what=$1; shift; for _ in $(seq 90); do "$@" >/dev/null 2>&1 && return; sleep 1; done; echo "$what did not start" >&2; exit 1; }

# a new project: database and sign-in service, then Percolate's tables as the server makes them
project() {
  local db=$1
  podman run -d --pull=never --name "$db" --network "$net" -e POSTGRES_PASSWORD=test "$pg" >/dev/null
  wait_for "the database" sql "$db" supabase_admin -c 'select 1'
  sleep 5
  wait_for "the database" sql "$db" supabase_admin -c 'select 1'
  sql "$db" supabase_admin -c "alter role supabase_auth_admin with password 'test'"
  podman run -d --name "$db-auth" --network "$net" -p 127.0.0.1::9999 \
    -e GOTRUE_DB_DRIVER=postgres -e DATABASE_URL="postgres://supabase_auth_admin:test@$db:5432/postgres?search_path=auth" \
    -e GOTRUE_API_HOST=0.0.0.0 -e PORT=9999 -e API_EXTERNAL_URL=http://localhost -e GOTRUE_SITE_URL=http://localhost \
    -e GOTRUE_JWT_SECRET=rehearsal-rehearsal-rehearsal-rehearsal -e GOTRUE_JWT_ADMIN_ROLES=service_role "$gotrue" >/dev/null
  wait_for "sign-in" curl -sf "http://$(podman port "$db-auth" 9999)/health"
}
project rehearse-src
project rehearse-dst

token=$(python3 -I -c '
import base64,hashlib,hmac,json,time
b=lambda x:base64.urlsafe_b64encode(x).rstrip(b"=").decode()
body=b(json.dumps({"alg":"HS256","typ":"JWT"}).encode())+"."+b(json.dumps({"role":"service_role","exp":int(time.time())+600}).encode())
print(body+"."+b(hmac.new(b"rehearsal-rehearsal-rehearsal-rehearsal",body.encode(),hashlib.sha256).digest()))')

mkdir -p "$work/library/Author/A Book" "$work/backups" "$work/restored"
head -c 300000 /dev/urandom > "$work/library/Author/A Book/book.m4b"
chmod -R a+rwX "$work"

server() { # <database> <arguments for podman run...>
  local db=$1; shift
  podman run --rm --network "$net" --security-opt label=disable \
    -e SUPABASE_URL=http://localhost -e SUPABASE_ANON_KEY=x -e DATABASE_URL="postgres://postgres:test@$db:5432/postgres" \
    -e PERCOLATE_BACKUP_DIR=/backups -e PERCOLATE_BACKUP_KEY=rehearsal-rehearsal-key \
    -v "$work/backups:/backups" "$@"
}
started() { # the server applies its tables on start; wait for that, then stop it
  server "$1" -d --name rehearse-server -v "$work/library:/library" "$tag" >/dev/null
  wait_for "the server" podman exec rehearse-server percolate healthcheck
}

echo "filling the first project"
started rehearse-src
user=$(curl -sf -X POST "http://$(podman port rehearse-src-auth 9999)/admin/users" -H "Authorization: Bearer $token" \
  -H 'Content-Type: application/json' -d '{"email":"reader@rehearsal.test","email_confirm":true}' |
  python3 -I -c 'import json,sys;print(json.load(sys.stdin)["id"])')
podman stop -t 5 rehearse-server >/dev/null && podman rm -f rehearse-server >/dev/null 2>&1 || true
sql rehearse-src supabase_admin <<SQL
insert into auth.mfa_factors (id, user_id, factor_type, status, secret, created_at, updated_at)
  values (gen_random_uuid(), '$user', 'totp', 'verified', 'JBSWY3DPEHPK3PXP', now(), now());
insert into public.profiles (id, username, display_name) values ('$user', 'reader', 'Reader');
insert into public.member_permissions values ('$user', true, true, 0);
insert into public.books (id, owner_id, title) values ('10000000-0000-0000-0000-000000000001', '$user', 'A Book');
insert into public.media_files (book_id, kind, storage_key, mime_type, size_bytes)
  values ('10000000-0000-0000-0000-000000000001', 'audio', 'Author/A Book/book.m4b', 'audio/mp4', 300000);
insert into public.progress (user_id, book_id, medium, position_ms, percent, recorded_at)
  values ('$user', '10000000-0000-0000-0000-000000000001', 'audio', 1234, 5, now());
select private.server_heartbeat();
update public.server_settings set value = 'true' where key = 'backups_on';
delete from public.jobs; -- so that the next start backs up straight away
SQL

echo "backing up"
started rehearse-src
wait_for "the backup" sh -c "podman exec -e PGPASSWORD=test rehearse-src psql -h 127.0.0.1 -U supabase_admin -d postgres -tAc \"select 1 from public.jobs where kind = 'backup' and status = 'done'\" | grep -q 1"
podman rm -f rehearse-server >/dev/null
dump=$(basename "$(ls "$work"/backups/database-*.sql.enc | tail -1)")

echo "restoring into the second project"
started rehearse-dst
podman rm -f rehearse-server >/dev/null
server rehearse-dst "$tag" restore-database "/backups/$dump" > "$work/restore.sql"
# as the role a hosted project gives you, not a superuser
sql rehearse-dst postgres < "$work/restore.sql" >/dev/null
server rehearse-dst -v "$work/restored:/restored" "$tag" restore-books /backups /restored

count() { sql "$1" supabase_admin -tA -c "select format('%s %s %s %s %s %s', (select count(*) from auth.users), (select count(*) from auth.identities),
  (select count(*) from auth.mfa_factors), (select count(*) from public.profiles), (select count(*) from public.books),
  (select count(*) from public.progress))"; }
before=$(count rehearse-src) after=$(count rehearse-dst)
echo "people, identities, second factors, profiles, books, places: $before -> $after"
[ "$before" = "$after" ] || { echo "FAILED: the databases differ" >&2; exit 1; }
podman unshare diff -r "$work/library/Author" "$work/restored/Author"
started rehearse-dst
echo "PASS: restored, the books are identical and the server starts on the result"
