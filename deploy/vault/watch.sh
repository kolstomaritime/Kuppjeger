#!/usr/bin/env bash
# Vault watcher – every 5 minutes (vault-watch.timer). Messages go to Home
# Assistant (the same webhook as the engine's), which passes them to the phone:
#
#   ⚠  Vaultwarden does not answer · not reachable over Tailscale HTTPS ·
#      an update failed or was rolled back · no backup for 36 hours ·
#      a backup failed · new sign-ups still open a day after setup
#   ✅ when a problem has cleared        ℹ  an update was installed
#
# A problem is sent once, then every 12 hours while it lasts.
set -euo pipefail

BASE="${VAULT_BASE:-/opt/vault}"
STATE="$BASE/state"
AL="$STATE/alerts"
NOW=$(date +%s)
REPEAT=$((12 * 3600))
mkdir -p "$AL"
LOG="$STATE/watch.log"
log() { printf '%s  %s\n' "$(date '+%F %T')" "$*" >>"$LOG"; }

exec 7>"$STATE/watch.lock"
flock -n 7 || exit 0

WEBHOOK=$(sed -n 's/^HA_WEBHOOK=//p' "$BASE/alerts.env" 2>/dev/null | tail -n1)
PORT=$(sed -n 's/^VW_PORT=//p' "$BASE/.env" 2>/dev/null | tail -n1); PORT="${PORT:-8080}"
DOMAIN=$(sed -n 's/^DOMAIN=//p' "$BASE/vault.env" 2>/dev/null | tail -n1 | tr -d "'\"")
[ -f "$STATE/watch.since" ] || echo "$NOW" >"$STATE/watch.since"
SINCE=$(cat "$STATE/watch.since")

send() { # send <tag> <title> <message>
  log "SEND [$1] $2 – $3"
  [ -n "$WEBHOOK" ] || return 0
  local body
  body=$(jq -nc --arg tag "vault-$1" --arg title "$2" --arg message "$3" '{tag:$tag,title:$title,message:$message}')
  curl -fsS -m 10 -X POST -H 'Content-Type: application/json' -d "$body" "$WEBHOOK" >/dev/null 2>&1 \
    || log "  could not reach Home Assistant at $WEBHOOK"
}
problem() {
  local f="$AL/$1" first last
  if [ ! -f "$f" ]; then
    printf '%s %s\n' "$NOW" "$NOW" >"$f"
    send "$1" "⚠ Password vault" "$2"
  else
    read -r first last <"$f"
    if [ $((NOW - last)) -ge "$REPEAT" ]; then
      printf '%s %s\n' "$first" "$NOW" >"$f"
      send "$1" "⚠ Password vault (still)" "$2 – since $(date -d "@$first" '+%d.%m %H:%M')"
    fi
  fi
}
cleared() {
  if [ -f "$AL/$1" ]; then
    rm -f "$AL/$1"
    send "$1" "✅ Password vault" "$2"
  fi
}
new_lines() { # new lines of a log since last time (none the first time)
  local f="$1" off="$STATE/watch.$2.offset" size start
  [ -f "$f" ] || return 0
  size=$(stat -c %s "$f")
  if [ ! -f "$off" ]; then echo "$size" >"$off"; return 0; fi
  start=$(cat "$off")
  [ "$size" -lt "$start" ] && start=$size
  echo "$size" >"$off"
  [ "$size" -gt "$start" ] && tail -c +$((start + 1)) "$f" | head -c $((size - start))
  return 0
}

# updates
while IFS= read -r line; do
  case "$line" in
    *"Vaultwarden "*" is running"*)
      send update "ℹ Password vault updated" "$(sed -E 's/^[0-9-]+ [0-9:]+  //' <<<"$line") – updated and checked by itself." ;;
    *"Update FAILED"*)
      send update-failed "⚠ Password vault update refused" "$(sed -E 's/^[0-9-]+ [0-9:]+  //' <<<"$line")" ;;
    *"did NOT come up"*)
      send update-rollback "⚠ Password vault update rolled back" "$(sed -E 's/^[0-9-]+ [0-9:]+  //' <<<"$line")" ;;
    *"WARNING: the rollback"*)
      send update-rollback "⚠ Password vault: rollback did not answer" "Neither version answers. Your apps still have their own copy of the passwords. Look at the server." ;;
  esac
done < <(new_lines "$STATE/update.log" update)

# backups
while IFS= read -r line; do
  case "$line" in
    *"Backup FAILED"*) send backup-failed "⚠ Password vault backup failed" "$(sed -E 's/^[0-9-]+ [0-9:]+  Backup FAILED: //' <<<"$line")" ;;
  esac
done < <(new_lines "$STATE/backup.log" backup)
newest=$(ls -1t "$BASE"/backups/vault-*.tgz 2>/dev/null | head -n1 || true)
if [ -n "$newest" ]; then
  age=$((NOW - $(stat -c %Y "$newest")))
  if [ "$age" -gt $((36 * 3600)) ]; then
    problem backup-old "No new backup of the password vault for $((age / 3600)) hours."
  else
    cleared backup-old "Vault backups are running again."
  fi
elif [ $((NOW - SINCE)) -gt $((36 * 3600)) ]; then
  problem backup-old "There is no backup of the password vault yet."
fi

# sign-ups left open after setup
if grep -qi '^SIGNUPS_ALLOWED=true' "$BASE/vault.env" 2>/dev/null && [ $((NOW - SINCE)) -gt $((24 * 3600)) ]; then
  problem signups "New accounts can still be created. When both accounts exist, close it: sudo vault-signups off"
else
  cleared signups "Sign-ups are closed."
fi

# the vault itself (not while an update is being installed)
if ! flock -n "$STATE/update.lock" true 2>/dev/null; then
  exit 0
fi
if curl -fsS -m 5 "http://127.0.0.1:$PORT/alive" >/dev/null 2>&1; then
  rm -f "$STATE/watch.down"
  cleared down "Vaultwarden answers again."
else
  n=$(( $(cat "$STATE/watch.down" 2>/dev/null || echo 0) + 1 ))
  echo "$n" >"$STATE/watch.down"
  [ "$n" -ge 2 ] && problem down "Vaultwarden does not answer on the vault server. Your apps still have their own copy of the passwords."
  exit 0
fi
# the way the apps reach it: HTTPS through Tailscale
if [[ "$DOMAIN" == https://*.ts.net* ]]; then
  if curl -fsS -m 10 "$DOMAIN/alive" >/dev/null 2>&1; then
    cleared https "The vault is reachable over Tailscale HTTPS again."
  else
    problem https "Vaultwarden runs, but $DOMAIN does not answer (Tailscale or its certificate)."
  fi
fi
exit 0
