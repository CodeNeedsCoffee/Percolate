#!/usr/bin/env bash
# Sets up the alert Supabase sends when the server stops answering. Run `npx supabase login` once
# first. Usage: scripts/setup-server-down.sh [settings file, default .env.cloud] [supabase flags]
set -euo pipefail
cd "$(dirname "$0")/.."
settings=${1:-.env.cloud}
value() { sed -n "s/^$1=//p" "$settings" | head -1 | tr -d "\"'"; }

url=$(value SUPABASE_URL)
ref=${url#https://}
ref=${ref%%.*}
key=$(value FIREBASE_SERVICE_ACCOUNT_FILE)
[ -n "$ref" ] || { echo "SUPABASE_URL is missing from $settings" >&2; exit 1; }
[ -f "$key" ] || { echo "FIREBASE_SERVICE_ACCOUNT_FILE in $settings doesn't name a file" >&2; exit 1; }

# the key goes through a private file, not the command line, where other programs could read it
secret=$(mktemp)
trap 'rm -f "$secret"' EXIT
printf 'FIREBASE_SERVICE_ACCOUNT=%s\n' "$(base64 -w0 "$key")" > "$secret"

npx --yes supabase secrets set --project-ref "$ref" --env-file "$secret" "${@:2}"
npx --yes supabase functions deploy server-down --project-ref "$ref" --no-verify-jwt --use-api "${@:2}"
echo "Done. Turn on \"Your server stops answering\" in Steeped to receive it."
