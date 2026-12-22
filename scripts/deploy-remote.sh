#!/usr/bin/env bash
# Puts the self-contained stack (deploy/compose.yaml) on a Docker host reached over ssh. Images
# are built here and copied across, so the host builds and downloads nothing.
#
#   scripts/deploy-remote.sh up <host> <server url> <api url>
#   scripts/deploy-remote.sh admin <host> <email> [name]
#   scripts/deploy-remote.sh mail <host> [proton|other|off]   asks for the mail account; run it yourself
#
# The server url must reach port 8440 on the host and the api url port 8441. Settings and secrets
# stay in a folder on the host: PERCOLATE_REMOTE_DIR, default /DATA/AppData/percolate.
set -euo pipefail
cd "$(dirname "$0")/.."
cmd=${1:?usage: $0 up|admin|mail <host> ...} host=${2:?host}
dir=${PERCOLATE_REMOTE_DIR:-/DATA/AppData/percolate}
r() { ssh -o BatchMode=yes "$host" "$@"; }
dc() { r "cd $dir && docker compose $*"; }
sql() { r "cd $dir && . ./.env && docker compose exec -T -e PGPASSWORD=\$DB_PASSWORD db psql -h 127.0.0.1 -U supabase_admin -d postgres -v ON_ERROR_STOP=1 -tAq $*"; }

up() {
  local server_url=${1:?server url} api_url=${2:?api url}
  podman build -q -t percolate:local server >/dev/null
  for image in localhost/percolate:local docker.io/library/node:22-slim docker.io/supabase/postgres:17.6.1.143 \
    docker.io/supabase/gotrue:v2.180.0 docker.io/postgrest/postgrest:v13.0.4; do
    name=${image#docker.io/} name=${name#library/} name=${name#localhost/}
    ours=$(podman image inspect --format '{{.Id}}' "$image")
    theirs=$(r "docker image inspect --format '{{.Id}}' $name 2>/dev/null" || true)
    if [ "$ours" != "${theirs#sha256:}" ]; then
      echo "copying $name"
      podman save "$image" | r docker load >/dev/null
      [ "$name" = percolate:local ] && r docker tag localhost/percolate:local percolate:local
    fi
  done

  r "mkdir -p $dir && chmod 700 $dir"
  r "cat > $dir/compose.yaml" < deploy/compose.yaml
  r "cat > $dir/gateway.mjs && chmod 644 $dir/gateway.mjs" < scripts/local-gateway.mjs
  if ! r "test -f $dir/.env"; then
    python3 - <<'PY' | r "umask 077; cat > $dir/.env"
import base64, hashlib, hmac, json, secrets, time
b = lambda x: base64.urlsafe_b64encode(x).rstrip(b"=").decode()
jwt = secrets.token_hex(32)
def key(role):
    head = b(json.dumps({"alg": "HS256", "typ": "JWT"}).encode())
    body = head + "." + b(json.dumps({"role": role, "aud": "authenticated", "exp": int(time.time()) + 315360000}).encode())
    return body + "." + b(hmac.new(jwt.encode(), body.encode(), hashlib.sha256).digest())
print("DB_PASSWORD=" + secrets.token_hex(20))
print("JWT_SECRET=" + jwt)
print("ANON_KEY=" + key("anon"))
print("SERVICE_KEY=" + key("service_role"))
PY
  fi
  # added on its own, so an install made before backups gets a key too
  r "grep -q '^BACKUP_KEY=' $dir/.env" || python3 -c 'import secrets;print("BACKUP_KEY=" + secrets.token_urlsafe(32))' | r "cat >> $dir/.env"
  r "sed -i '/^API_URL=/d;/^SERVER_URL=/d' $dir/.env && printf 'API_URL=%s\nSERVER_URL=%s\n' '$api_url' '$server_url' >> $dir/.env"

  dc up -d db
  echo "waiting for the database (the first start takes a while)"
  # it restarts once while setting itself up, so wait for it to stay up
  local ok=0
  for _ in $(seq 450); do
    if sql "-c 'select 1'" >/dev/null 2>&1; then ok=$((ok + 1)); else ok=0; fi
    [ $ok -ge 5 ] && break
    sleep 2
  done
  [ $ok -ge 5 ] || { echo "the database did not come up" >&2; dc logs --tail 20 db; exit 1; }
  r "cd $dir && . ./.env && echo \"alter role supabase_auth_admin with password '\$DB_PASSWORD'; alter role authenticator with password '\$DB_PASSWORD'\" | docker compose exec -T -e PGPASSWORD=\$DB_PASSWORD db psql -h 127.0.0.1 -U supabase_admin -d postgres -v ON_ERROR_STOP=1 -q"
  dc up -d
  for _ in $(seq 180); do r "curl -sf http://127.0.0.1:8440/api/v1/server" >/dev/null && break; sleep 2; done
  r "curl -sf http://127.0.0.1:8440/api/v1/server" >/dev/null || { dc logs --tail 20 server; exit 1; }
  # rest: so it sees the tables the server just made. gateway: so it runs the file just copied
  dc restart rest gateway
  dc ps
}

admin() {
  local email=${1:?email} name=${2:-Admin} id
  id=$(r "cd $dir && . ./.env && curl -sf -X POST http://127.0.0.1:8441/auth/v1/admin/users -H \"Authorization: Bearer \$SERVICE_KEY\" -H 'Content-Type: application/json' -d '{\"email\":\"$email\",\"email_confirm\":true}'" |
    python3 -I -c 'import json,sys;print(json.load(sys.stdin)["id"])')
  dc exec -T server percolate create-admin "$id" "admin_${id:0:6}" "'$name'"
}

mail() {
  r "grep -q SMTP_HOST $dir/compose.yaml" || { echo "Run '$0 up' once first: the host's setup predates email." >&2; exit 1; }
  r "cat > $dir/mail-setup.sh" < scripts/mail-setup.sh
  # a terminal on the host, so the password is typed there and never passes through this machine's files
  ssh -t "$host" "bash $dir/mail-setup.sh ${1:-proton}"
}

shift 2
case $cmd in
  up) up "$@" ;;
  admin) admin "$@" ;;
  mail) case ${1:-proton} in proton|other|off) mail "${1:-proton}" ;; *) echo "mail: proton, other or off" >&2; exit 2 ;; esac ;;
  *) echo "usage: $0 up|admin|mail <host> ..." >&2; exit 2 ;;
esac
