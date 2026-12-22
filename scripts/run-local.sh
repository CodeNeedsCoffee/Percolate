#!/usr/bin/env bash
# Runs a whole Percolate on this machine with podman: database, sign-in, data API, a local
# inbox for sign-in codes, and the server. Data is kept between runs. For trying it out only.
#
#   scripts/run-local.sh up                      build and start (or restart)
#   scripts/run-local.sh admin <email> [name]    make an admin who signs in with that address
#   scripts/run-local.sh add <folder> <email>    copy a folder of books into that person's library
#   scripts/run-local.sh down                    stop, keeping the data
#   scripts/run-local.sh reset                   stop and delete the data
#
# LAN=1 scripts/run-local.sh up also lets other devices on your network reach it, over plain
# http. The inbox stays on this machine either way.
set -euo pipefail
cd "$(dirname "$0")/.."
root=$PWD dir=$PWD/data/local net=percolate-run volume=percolate-run-db
pg=docker.io/supabase/postgres:17.6.1.143
containers="percolate-run-server percolate-run-gateway percolate-run-rest percolate-run-auth percolate-run-db"

down() { podman rm -f $containers >/dev/null 2>&1 || true; podman network rm "$net" >/dev/null 2>&1 || true; }

settings() { # load data/local/env, making it on the first run
  mkdir -p "$dir/library"
  if [ ! -f "$dir/env" ]; then
    if podman volume exists "$volume"; then
      echo "The database exists but $dir/env is gone. Run: $0 reset" >&2; exit 1
    fi
    (umask 077; python3 - >"$dir/env" <<'PY'
import base64, hashlib, hmac, json, secrets, time
b = lambda x: base64.urlsafe_b64encode(x).rstrip(b"=").decode()
jwt = secrets.token_hex(32)
head = b(json.dumps({"alg": "HS256", "typ": "JWT"}).encode())
body = head + "." + b(json.dumps({"role": "service_role", "aud": "authenticated", "exp": int(time.time()) + 315360000}).encode())
print("dbpass=" + secrets.token_hex(20))
print("jwt=" + jwt)
print("service=" + body + "." + b(hmac.new(jwt.encode(), body.encode(), hashlib.sha256).digest()))
PY
    )
  fi
  . "$dir/env"
}

wait_for() { # <what> <command...>
  local what=$1; shift
  for _ in $(seq 90); do "$@" >/dev/null 2>&1 && return; sleep 1; done
  echo "$what did not start" >&2; exit 1
}

up() {
  settings
  local host=localhost bind=127.0.0.1 listen=127.0.0.1:8440
  if [ "${LAN:-}" = 1 ]; then
    host=$(ip -4 route get 1.1.1.1 | sed -n 's/.* src \([0-9.]*\).*/\1/p')
    bind=0.0.0.0 listen=:8440
  fi
  local public=http://$host:8441

  echo "building the server..."
  podman build -q -t percolate:local server >/dev/null
  down
  podman network create "$net" >/dev/null

  podman run -d --name percolate-run-db --network "$net" --network-alias db -p 127.0.0.1:54339:5432 \
    -v "$volume":/var/lib/postgresql/data -e POSTGRES_PASSWORD="$dbpass" "$pg" >/dev/null
  sql() { podman exec -i -e PGPASSWORD="$dbpass" percolate-run-db psql -h 127.0.0.1 -U supabase_admin -d postgres -v ON_ERROR_STOP=1 -q "$@"; }
  wait_for "the database" sql -c 'select 1'
  sleep 5 # it restarts once while setting itself up
  wait_for "the database" sql -c 'select 1'
  sql -c "alter role supabase_auth_admin with password '$dbpass'; alter role authenticator with password '$dbpass'" >/dev/null

  podman run -d --init --name percolate-run-gateway --network "$net" --network-alias gateway \
    -p "$bind":8441:8441 -p 127.0.0.1:"${INBOX_PORT:-8442}":8442 -v "$root/scripts/local-gateway.mjs:/gateway.mjs:ro,z" \
    docker.io/library/node:22-slim node /gateway.mjs >/dev/null

  podman run -d --name percolate-run-auth --network "$net" --network-alias auth \
    -e GOTRUE_DB_DRIVER=postgres -e DATABASE_URL="postgres://supabase_auth_admin:$dbpass@db:5432/postgres?search_path=auth" \
    -e GOTRUE_API_HOST=0.0.0.0 -e PORT=9999 -e API_EXTERNAL_URL="$public/auth/v1" -e GOTRUE_SITE_URL="$public" \
    -e GOTRUE_JWT_SECRET="$jwt" -e GOTRUE_JWT_AUD=authenticated -e GOTRUE_JWT_DEFAULT_GROUP_NAME=authenticated \
    -e GOTRUE_JWT_ISSUER="$public/auth/v1" -e GOTRUE_JWT_EXP=3600 -e GOTRUE_JWT_ADMIN_ROLES=service_role \
    -e GOTRUE_EXTERNAL_EMAIL_ENABLED=true -e GOTRUE_MFA_TOTP_ENROLL_ENABLED=true -e GOTRUE_MFA_TOTP_VERIFY_ENABLED=true \
    -e GOTRUE_SMTP_HOST=gateway -e GOTRUE_SMTP_PORT=2525 -e GOTRUE_SMTP_ADMIN_EMAIL=percolate@percolate.test \
    -e GOTRUE_SMTP_MAX_FREQUENCY=1s -e GOTRUE_RATE_LIMIT_EMAIL_SENT=1000 \
    -e GOTRUE_MAILER_TEMPLATES_MAGIC_LINK=http://gateway:8441/templates/code.html \
    -e GOTRUE_MAILER_TEMPLATES_CONFIRMATION=http://gateway:8441/templates/code.html \
    docker.io/supabase/gotrue:v2.180.0 >/dev/null
  wait_for "sign-in" curl -sf http://127.0.0.1:8441/auth/v1/health

  podman run -d --name percolate-run-rest --network "$net" --network-alias rest \
    -e PGRST_DB_URI="postgres://authenticator:$dbpass@db:5432/postgres" -e PGRST_DB_SCHEMAS=public \
    -e PGRST_DB_ANON_ROLE=anon -e PGRST_JWT_SECRET="$jwt" docker.io/postgrest/postgrest:v13.0.4 >/dev/null

  # on the host network, so the address it hands to apps is one it can reach too
  podman run -d --name percolate-run-server --network host --userns=keep-id:uid=10001,gid=10001 \
    -v "$dir/library:/library:z" -e PERCOLATE_LISTEN="$listen" \
    -e SUPABASE_URL="$public" -e SUPABASE_ANON_KEY=local-anon -e SUPABASE_JWT_SECRET="$jwt" \
    -e SUPABASE_SERVICE_KEY="$service" \
    -e DATABASE_URL="postgres://supabase_admin:$dbpass@127.0.0.1:54339/postgres" \
    percolate:local >/dev/null
  wait_for "the server (podman logs percolate-run-server)" curl -sf "http://$host:8440/api/v1/server"
  podman restart percolate-run-rest >/dev/null # so it sees the tables the server just made
  wait_for "the data API" curl -sf http://127.0.0.1:8441/rest/v1/

  cat <<OUT

Percolate is running.
  Server address for the app:  http://$host:8440
  Admin page:                  http://$host:8440/admin/
  Sign-in codes appear at:     http://localhost:${INBOX_PORT:-8442}
OUT
}

add() {
  local source=${1:?usage: $0 add <folder> <email>} email=${2:?usage: $0 add <folder> <email>}
  source=$(realpath -e "$source")
  settings
  local id
  id=$(podman exec -i -e PGPASSWORD="$dbpass" percolate-run-db psql -h 127.0.0.1 -U supabase_admin -d postgres -tAq \
    -v email="$email" <<<"select id from auth.users where email = :'email'")
  [ -n "$id" ] || { echo "Nobody signs in with $email yet." >&2; exit 1; }
  # label=disable reads the folder without relabelling your files; it is mounted read-only
  podman run --rm --network host --userns=keep-id:uid=10001,gid=10001 --security-opt label=disable \
    -v "$source:/source:ro" -v "$dir/library:/library" \
    -e SUPABASE_URL=http://localhost:8441 -e SUPABASE_ANON_KEY=local-anon \
    -e DATABASE_URL="postgres://supabase_admin:$dbpass@127.0.0.1:54339/postgres" \
    percolate:local import /source "$id"
}

admin() {
  local email=${1:?usage: $0 admin <email> [name]} name=${2:-Admin}
  settings
  local id
  id=$(curl -sf -X POST http://127.0.0.1:8441/auth/v1/admin/users -H "Authorization: Bearer $service" \
    -H 'Content-Type: application/json' -d "{\"email\":\"$email\",\"email_confirm\":true}" |
    python3 -I -c 'import json,sys;print(json.load(sys.stdin)["id"])') ||
    { echo "Could not create $email. Is it running, and is the address new?" >&2; exit 1; }
  podman exec percolate-run-server percolate create-admin "$id" "admin_${id:0:6}" "$name"
  echo "$email is an admin. Sign in with that address."
}

case ${1:-up} in
  up) up ;;
  admin) shift; admin "$@" ;;
  add) shift; add "$@" ;;
  down) down ;;
  reset) down; podman volume rm "$volume" >/dev/null 2>&1 || true; rm -rf "$dir" ;;
  *) echo "usage: $0 up|admin|add|down|reset" >&2; exit 2 ;;
esac
