#!/usr/bin/env bash
# A local stand-in for a Supabase project: its Postgres image and its real sign-in service
# (GoTrue), Writes .env with freshly made local-only secrets.
# Usage: scripts/local-supabase.sh [up|down]
set -euo pipefail
cd "$(dirname "$0")/.."
net=percolate-local db=percolate-localdb auth=percolate-localauth rest=percolate-localrest
auth_image=docker.io/supabase/gotrue:v2.180.0
url=http://localhost:9999
if [ "${1:-up}" = down ]; then podman rm -f "$rest" "$auth" "$db" >/dev/null 2>&1 || true; podman network rm "$net" >/dev/null 2>&1 || true; exit 0; fi
rand() { head -c 32 /dev/urandom | base64 | tr -dc 'a-zA-Z0-9' | head -c 40; }
dbpass=$(rand) jwt=$(rand)
podman network exists "$net" || podman network create "$net" >/dev/null
podman run -d --replace --pull=never --name "$db" --network "$net" -p 127.0.0.1:54329:5432 \
  -e POSTGRES_PASSWORD="$dbpass" docker.io/supabase/postgres:17.6.1.143 >/dev/null
sql() { podman exec -i -e PGPASSWORD="$dbpass" "$db" psql -h 127.0.0.1 -U supabase_admin -d postgres -v ON_ERROR_STOP=1 -q "$@"; }
for _ in $(seq 90); do sql -c 'select 1' >/dev/null 2>&1 && break; sleep 1; done
sleep 5
sql -c "alter role supabase_auth_admin with password '$dbpass'" >/dev/null
podman run -d --replace --name "$auth" --network "$net" -p 127.0.0.1:9999:9999 \
  -e GOTRUE_DB_DRIVER=postgres -e DATABASE_URL="postgres://supabase_auth_admin:$dbpass@$db:5432/postgres?search_path=auth" \
  -e GOTRUE_API_HOST=0.0.0.0 -e PORT=9999 -e API_EXTERNAL_URL="$url" -e GOTRUE_SITE_URL="$url" \
  -e GOTRUE_JWT_SECRET="$jwt" -e GOTRUE_JWT_AUD=authenticated -e GOTRUE_JWT_DEFAULT_GROUP_NAME=authenticated \
  -e GOTRUE_JWT_ISSUER="$url/auth/v1" -e GOTRUE_JWT_EXP=3600 -e GOTRUE_MAILER_AUTOCONFIRM=true \
  -e GOTRUE_EXTERNAL_EMAIL_ENABLED=true -e GOTRUE_JWT_ADMIN_ROLES=service_role -e GOTRUE_MFA_TOTP_ENROLL_ENABLED=true -e GOTRUE_MFA_TOTP_VERIFY_ENABLED=true \
  "$auth_image" >/dev/null
for _ in $(seq 60); do curl -sf "$url/health" >/dev/null && break; sleep 1; done
curl -sf "$url/health" >/dev/null || { podman logs --tail 20 "$auth"; exit 1; }
# the server applies the database changes itself when it starts
# the data API (PostgREST), so the queries apps make can be tried too
sql -c "alter role authenticator with password '$dbpass'" >/dev/null
podman run -d --replace --name "$rest" --network "$net" -p 127.0.0.1:3000:3000 \
  -e PGRST_DB_URI="postgres://authenticator:$dbpass@$db:5432/postgres" -e PGRST_DB_SCHEMAS=public \
  -e PGRST_DB_ANON_ROLE=anon -e PGRST_JWT_SECRET="$jwt" docker.io/postgrest/postgrest:v13.0.4 >/dev/null
umask 077
cat > .env <<ENV
# Local development only. Made by scripts/local-supabase.sh; safe to delete.
SUPABASE_URL=$url
SUPABASE_ANON_KEY=local-anon
SUPABASE_JWT_SECRET=$jwt
SUPABASE_AUTH_URL=$url
SUPABASE_SERVICE_KEY=$(python3 -c "import hmac,hashlib,base64,json,sys,time;b=lambda x:base64.urlsafe_b64encode(x).rstrip(b'=').decode();h=b(json.dumps({'alg':'HS256','typ':'JWT'}).encode())+'.'+b(json.dumps({'role':'service_role','aud':'authenticated','iss':sys.argv[2]+'/auth/v1','exp':int(time.time())+864000}).encode());print(h+'.'+b(hmac.new(sys.argv[1].encode(),h.encode(),hashlib.sha256).digest()))" "$jwt" "$url")
DATABASE_URL=postgres://supabase_admin:$dbpass@localhost:54329/postgres
ENV
echo "up: $url, settings in .env"
