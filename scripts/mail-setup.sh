#!/usr/bin/env bash
# Runs on the host, next to compose.yaml (scripts/deploy-remote.sh mail copies it there). Asks for
# a mail account, keeps it in .env and restarts sign-in so codes go out by email.
#
#   bash mail-setup.sh proton   a Proton address on your own domain, with an SMTP token
#   bash mail-setup.sh other    any SMTP server
#   bash mail-setup.sh off      back to the codes page; removes the settings
set -euo pipefail
cd "$(dirname "$0")"
mode=${1:-proton}
[ -f .env ] || { echo "No .env here." >&2; exit 1; }

ask() { # <variable> <question> [default]
  local answer
  read -rp "$2${3:+ [$3]}: " answer
  printf -v "$1" %s "${answer:-${3:-}}"
}

host='' port='' user='' pass='' from='' name=''
case $mode in
  proton)
    host=smtp.protonmail.ch port=587
    ask user "Proton address the SMTP token was made for"
    read -rsp "SMTP token (not your Proton password; nothing shows as you type): " pass; echo
    from=$user
    [ -n "$user" ] && [ -n "$pass" ] || { echo "Both are needed. Nothing changed." >&2; exit 1; }
    ;;
  other)
    ask host "SMTP server"
    ask port "Port (587 STARTTLS, 465 TLS)" 587
    ask user "Username (empty if the server needs no sign-in)"
    [ -z "$user" ] || { read -rsp "Password (nothing shows as you type): " pass; echo; }
    ask from "Send from address" "$user"
    [ -n "$host" ] && [ -n "$from" ] || { echo "A server and a from address are needed. Nothing changed." >&2; exit 1; }
    ;;
  off) ;;
  *) echo "usage: $0 proton|other|off" >&2; exit 2 ;;
esac

if [ "$mode" != off ]; then
  ask name "Sender name" Percolate
  [[ $port =~ ^[0-9]+$ ]] || { echo "The port must be a number. Nothing changed." >&2; exit 1; }
  # .env is read by both Compose and the shell; these two would break the quoting
  for value in "$host" "$user" "$pass" "$from" "$name"; do
    case $value in *\'*|*\\*) echo "A value contains ' or \\, which can't be stored. Nothing changed." >&2; exit 1 ;; esac
  done
fi

umask 077
{
  grep -v '^SMTP_' .env || true
  if [ "$mode" != off ]; then
    printf "SMTP_%s='%s'\n" HOST "$host" PORT "$port" USER "$user" PASS "$pass" FROM "$from" NAME "$name"
  fi
} > .env.new
mv .env.new .env

docker compose up -d auth gateway
if [ "$mode" = off ]; then
  echo "Email is off. Codes show on port 8442 again."
else
  echo "Saved. Ask for a sign-in code to try it. If none arrives: docker compose logs --tail 30 auth"
fi
