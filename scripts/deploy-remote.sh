#!/usr/bin/env bash
# Puts Percolate on a Docker host reached over ssh: either the self-contained stack
# (deploy/compose.yaml) or only the server, using a hosted Supabase project
# (deploy/compose.hosted.yaml). Images are built here and copied across, so the host builds and
# downloads nothing.
#
#   scripts/deploy-remote.sh up <host> <server url> <api url>   self-contained
#   scripts/deploy-remote.sh hosted <host> [settings file]      hosted Supabase
#   scripts/deploy-remote.sh admin <host> <email> [name]
#   scripts/deploy-remote.sh mail <host> [proton|other|off]   asks for the mail account; run it yourself
#
# The server url must reach port 8440 on the host and the api url port 8441 (hosted: only 8440).
# Settings and secrets stay in a folder on the host: PERCOLATE_REMOTE_DIR, default
# /DATA/AppData/percolate. hosted reads these from .env there, or copies them from the settings
# file: SUPABASE_URL, SUPABASE_ANON_KEY, DATABASE_URL, and if used SUPABASE_SERVICE_KEY,
# SUPABASE_JWT_SECRET and the SMTP_ lines (Send to Kindle). Nothing else in that file is copied,
# except the Firebase service account file its FIREBASE_SERVICE_ACCOUNT_FILE line names (push).
set -euo pipefail
caller=$PWD
cd "$(dirname "$0")/.."
cmd=${1:?usage: $0 up|hosted|admin|mail <host> ...} host=${2:?host}
dir=${PERCOLATE_REMOTE_DIR:-/DATA/AppData/percolate}
r() { ssh -o BatchMode=yes "$host" "$@"; }
dc() { r "cd $dir && docker compose $*"; }
sql() { r "cd $dir && . ./.env && docker compose exec -T -e PGPASSWORD=\$DB_PASSWORD db psql -h 127.0.0.1 -U supabase_admin -d postgres -v ON_ERROR_STOP=1 -tAq $*"; }

copy_images() { # build the server, then copy whatever the host lacks
  podman build -q --build-arg VERSION="$(git describe --tags --always)" -t percolate:local server >/dev/null
  for image in localhost/percolate:local "$@"; do
    name=${image#docker.io/} name=${name#library/} name=${name#localhost/}
    ours=$(podman image inspect --format '{{.Id}}' "$image")
    theirs=$(r "docker image inspect --format '{{.Id}}' $name 2>/dev/null" || true)
    if [ "$ours" != "${theirs#sha256:}" ]; then
      # the server that is running now, kept to go back to
      if [ "$name" = percolate:local ] && [ -n "$theirs" ]; then r docker tag percolate:local percolate:previous; fi
      echo "copying $name"
      podman save "$image" | r docker load >/dev/null
      if [ "$name" = percolate:local ]; then r docker tag localhost/percolate:local percolate:local; fi
    fi
  done
}

backup_key() { # added on its own, so an install made before backups gets a key too
  r "grep -q '^BACKUP_KEY=' $dir/.env" || python3 -c 'import secrets;print("BACKUP_KEY=" + secrets.token_urlsafe(32))' | r "cat >> $dir/.env"
}

wait_for_server() {
  for _ in $(seq 180); do r "curl -sf http://127.0.0.1:8440/api/v1/health" >/dev/null && break; sleep 2; done
  r "curl -sf http://127.0.0.1:8440/api/v1/health" >/dev/null || { dc logs --tail 20 server; rollback_help; exit 1; }
}

# An update changes the database as it starts. It is backed up first if backups are turned on in
# the server's settings, or if you run the script with BACKUP_NOW=1.
backup_first() {
  [ -n "$(r "cd $dir && docker compose ps -aq server 2>/dev/null" || true)" ] || return 0 # a first install
  local only_if_on=--if-on
  if [ "${BACKUP_NOW:-}" = 1 ]; then only_if_on=; fi
  dc run --rm --no-deps -T server backup-database $only_if_on ||
    { echo "The database could not be backed up, so nothing was started. The old server is still running." >&2; exit 1; }
}

rollback_help() {
  r "docker image inspect percolate:previous >/dev/null 2>&1" || return 0
  echo "To go back to the server from before this update:"
  echo "  ssh $host 'cd $dir && docker tag percolate:previous percolate:local && docker compose up -d server'"
  echo "A server from before backups had an on/off switch backs up every night on its own."
  echo "That leaves the database changed. README, \"Restore a backup\", covers putting it back."
}

up() {
  local server_url=${1:?server url} api_url=${2:?api url}
  copy_images docker.io/library/node:22-slim docker.io/supabase/postgres:17.6.1.143 \
    docker.io/supabase/gotrue:v2.180.0 docker.io/postgrest/postgrest:v13.0.4
  own_plugins

  r "mkdir -p $dir && chmod 700 $dir"
  r "cat > $dir/compose.yaml" < deploy/compose.yaml
  host_folders
  r "cat > $dir/gateway.mjs && chmod 644 $dir/gateway.mjs" < scripts/local-gateway.mjs
  if ! r "grep -q '^DB_PASSWORD=' $dir/.env 2>/dev/null"; then
    python3 - <<'PY' | r "umask 077; cat >> $dir/.env"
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
  backup_key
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
  backup_first
  dc up -d
  wait_for_server
  # rest: so it sees the tables the server just made. gateway: so it runs the file just copied
  dc restart rest gateway
  dc ps
  rollback_help
}

# the server installs catalog plugins there and you can still add them by hand; needs the image on the host
own_plugins() { r "docker run --rm -v $dir/plugins:/plugins --user root --entrypoint sh percolate:local -c 'chown 10001:$(r id -g) /plugins && chmod 2775 /plugins'"; }

# folders the server reads from, made before Docker would make them as root
host_folders() { r "mkdir -p $dir/secrets $dir/plugins && chmod 755 $dir/secrets"; }

# the Firebase key file named in the settings file, if any, so that the server can send push
copy_firebase() {
  local key from
  from=$(sed -n 's/^\(export \)\{0,1\}FIREBASE_SERVICE_ACCOUNT_FILE=//p' "$1" | tail -1 | tr -d "\"'")
  [ -n "$from" ] || return 0
  [[ $from = /* ]] || from=$(dirname "$1")/$from
  [ -f "$from" ] || { echo "the Firebase service account file named in the settings file isn't there" >&2; exit 1; }
  # readable inside the server's container; the folder holding it is closed to others on the host
  r "cat > $dir/secrets/firebase.json && chmod 644 $dir/secrets/firebase.json" < "$from"
  key=FIREBASE_IN_CONTAINER
  r "sed -i '/^$key=/d' $dir/.env && echo '$key=/secrets/firebase.json' >> $dir/.env"
}

# only these leave the settings file, quoted so that both Compose and the shell read them as they are
hosted_settings() {
  python3 -I - "$1" <<'PY'
import sys
needed = ["SUPABASE_URL", "SUPABASE_ANON_KEY", "DATABASE_URL"]
wanted = needed + ["SUPABASE_SERVICE_KEY", "SUPABASE_JWT_SECRET",
                   "SMTP_HOST", "SMTP_PORT", "SMTP_USER", "SMTP_PASSWORD", "SMTP_FROM"]
found = {}
for line in open(sys.argv[1]):
    key, eq, value = line.strip().removeprefix("export ").partition("=")
    value = value.strip()
    if len(value) > 1 and value[0] == value[-1] and value[0] in "\"'":
        value = value[1:-1]
    if eq and key in wanted:
        found[key] = value
missing = [k for k in needed if not found.get(k)]
if missing:
    sys.exit("not set in the settings file: " + ", ".join(missing))
bad = [k for k, v in found.items() if "'" in v or "\\" in v]
if bad:
    sys.exit("contains ' or \\, which can't be stored: " + ", ".join(bad))
for key, value in found.items():
    if value:
        print(f"{key}='{value}'")
PY
}

hosted() {
  local settings='' file=${1:-}
  if [ -n "$file" ]; then
    [[ $file = /* ]] || file=$caller/$file # relative to where you ran this from
    settings=$(hosted_settings "$file")    # before anything on the host changes
  fi
  r "mkdir -p $dir && chmod 700 $dir && touch $dir/.env && chmod 600 $dir/.env"
  if [ -n "$settings" ]; then
    # a setting left out of the file keeps what the host already has
    local names
    names=$(printf '%s\n' "$settings" | cut -d= -f1 | paste -sd'|')
    printf '%s\n' "$settings" | r "cd $dir && umask 077 && { grep -vE '^($names)=' .env || true; cat; } > .env.new && mv .env.new .env"
  fi
  local key
  for key in SUPABASE_URL SUPABASE_ANON_KEY DATABASE_URL; do
    r "grep -q '^$key=.' $dir/.env" || { echo "$key is not in $dir/.env on the host. Give a settings file." >&2; exit 1; }
  done
  backup_key
  host_folders
  if [ -n "$file" ]; then copy_firebase "$file"; fi

  copy_images
  own_plugins
  r "cat > $dir/compose.yaml" < deploy/compose.hosted.yaml
  # takes away the box's own database and sign-in containers. Their volumes, and the books, stay
  backup_first
  dc up -d --remove-orphans
  wait_for_server
  dc ps
  rollback_help
}

admin() {
  local email=${1:?email} name=${2:-Admin} id auth='http://127.0.0.1:8441' key='$SERVICE_KEY'
  r "grep -q '^  gateway:' $dir/compose.yaml" || { auth='$SUPABASE_URL' key='$SUPABASE_SERVICE_KEY'; }
  id=$(r "cd $dir && . ./.env && curl -sf -X POST \"$auth/auth/v1/admin/users\" -H \"apikey: $key\" -H \"Authorization: Bearer $key\" -H 'Content-Type: application/json' -d '{\"email\":\"$email\",\"email_confirm\":true}'" |
    python3 -I -c 'import json,sys;print(json.load(sys.stdin)["id"])')
  dc exec -T server percolate create-admin "$id" "admin_${id:0:6}" "'$name'"
}

mail() {
  r "grep -q '^  gateway:' $dir/compose.yaml" || { echo "This host uses hosted Supabase: set up email in its dashboard." >&2; exit 1; }
  r "grep -q SMTP_HOST $dir/compose.yaml" || { echo "Run '$0 up' once first: the host's setup predates email." >&2; exit 1; }
  r "cat > $dir/mail-setup.sh" < scripts/mail-setup.sh
  # a terminal on the host, so the password is typed there and never passes through this machine's files
  ssh -t "$host" "bash $dir/mail-setup.sh ${1:-proton}"
}

shift 2
case $cmd in
  up) up "$@" ;;
  hosted) hosted "$@" ;;
  admin) admin "$@" ;;
  mail) case ${1:-proton} in proton|other|off) mail "${1:-proton}" ;; *) echo "mail: proton, other or off" >&2; exit 2 ;; esac ;;
  *) echo "usage: $0 up|hosted|admin|mail <host> ..." >&2; exit 2 ;;
esac
