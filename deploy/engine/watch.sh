#!/usr/bin/env bash
# Markedsloggen engine watcher – every 5 minutes (markedsloggen-watch.timer).
# Sends messages to Home Assistant, which passes them to the phone:
#
#   ⚠  the engine does not answer · an update failed its tests · an update
#      was rolled back · FINN is refusing (paused) · Statens vegvesen refuses
#      the key · a category not scanned for 2 days · disk nearly full ·
#      no backup for 36 hours · a backup failed
#   ✅ when a problem has cleared
#   ℹ  an update was installed · a short daily report in the morning
#
# A problem is sent once, then again every 12 hours while it lasts.
# Settings in /opt/markedsloggen/engine.env:
#   MARKEDSLOGGEN_HA_WEBHOOK=http://192.168.10.11/api/webhook/<id>
#   MARKEDSLOGGEN_DAILY_REPORT_HOUR=8     (empty = no daily report)
set -euo pipefail

BASE="${MARKEDSLOGGEN_BASE:-/opt/markedsloggen}"
STATE="$BASE/state"
AL="$STATE/alerts"
REPEAT=$((12 * 3600))
NOW=$(date +%s)
mkdir -p "$AL"
LOG="$STATE/watch.log"
log() { printf '%s  %s\n' "$(date '+%F %T')" "$*" >>"$LOG"; }

exec 7>"$STATE/watch.lock"
flock -n 7 || exit 0

setting() { sed -n "s/^$1=//p" "$BASE/engine.env" 2>/dev/null | tail -n1; }
WEBHOOK=$(setting MARKEDSLOGGEN_HA_WEBHOOK)
REPORT_HOUR=$(setting MARKEDSLOGGEN_DAILY_REPORT_HOUR)
# not in the file at all = 8 o'clock; there but empty = no daily report
grep -q '^MARKEDSLOGGEN_DAILY_REPORT_HOUR=' "$BASE/engine.env" 2>/dev/null || REPORT_HOUR=8
PORT=8080
if [ -f "$BASE/engine/.env" ]; then
  p=$(sed -n 's/^MARKEDSLOGGEN_PORT=//p' "$BASE/engine/.env" | tail -n1)
  [ -n "$p" ] && PORT="$p"
fi
DISK_MIN=$((10 * 1024 * 1024 * 1024)) # 10 GB
STALE_AFTER=$((48 * 3600))
BACKUP_AFTER=$((36 * 3600))

[ -f "$STATE/watch.since" ] || echo "$NOW" >"$STATE/watch.since"
SINCE=$(cat "$STATE/watch.since")

send() { # send <tag> <title> <message>
  log "SEND [$1] $2 – $3"
  [ -n "$WEBHOOK" ] || return 0
  local body
  body=$(jq -nc --arg tag "markedsloggen-$1" --arg title "$2" --arg message "$3" '{tag:$tag,title:$title,message:$message}')
  curl -fsS -m 10 -X POST -H 'Content-Type: application/json' -d "$body" "$WEBHOOK" >/dev/null 2>&1 \
    || log "  could not reach Home Assistant at $WEBHOOK"
}

problem() { # problem <key> <message>
  local f="$AL/$1"
  if [ ! -f "$f" ]; then
    printf '%s %s\n' "$NOW" "$NOW" >"$f"
    send "$1" "⚠ Markedsloggen" "$2"
  else
    local first last
    read -r first last <"$f"
    if [ $((NOW - last)) -ge "$REPEAT" ]; then
      printf '%s %s\n' "$first" "$NOW" >"$f"
      send "$1" "⚠ Markedsloggen (still)" "$2 – since $(date -d "@$first" '+%d.%m %H:%M')"
    fi
  fi
}

cleared() { # cleared <key> <message>
  if [ -f "$AL/$1" ]; then
    rm -f "$AL/$1"
    send "$1" "✅ Markedsloggen" "$2"
  fi
}

# new lines in a log since last time (the first time: none – no old news)
new_lines() { # new_lines <file> <name>
  local f="$1" off="$STATE/watch.$2.offset" size start
  [ -f "$f" ] || return 0
  size=$(stat -c %s "$f")
  if [ ! -f "$off" ]; then echo "$size" >"$off"; return 0; fi
  start=$(cat "$off")
  [ "$size" -lt "$start" ] && start=$size # the log was shortened
  echo "$size" >"$off"
  [ "$size" -gt "$start" ] && tail -c +$((start + 1)) "$f" | head -c $((size - start))
  return 0
}

# ── updates (from update.log)
while IFS= read -r line; do
  case "$line" in
    *"Version "*" is running"*)
      v=$(sed -E 's/.*Version ([0-9a-f]+) is running.*/\1/' <<<"$line")
      send update "ℹ Markedsloggen updated" "The engine now runs version $v (stopped, updated and started again by itself)." ;;
    *"FAILED for "*)
      v=$(sed -E 's/.*FAILED for ([0-9a-f]+).*/\1/' <<<"$line")
      send update-failed "⚠ Markedsloggen update refused" "Version $v failed its build or tests and was not installed. The running version carries on." ;;
    *"did NOT come up healthy"*)
      send update-rollback "⚠ Markedsloggen update rolled back" "$(sed -E 's/^[0-9-]+ [0-9:]+  //' <<<"$line")" ;;
    *"WARNING: the rollback"*)
      send update-rollback "⚠ Markedsloggen: rollback did not answer" "Neither the new nor the previous version answers. Look at the server." ;;
  esac
done < <(new_lines "$STATE/update.log" update)

# ── backups (from backup.log, and their age)
while IFS= read -r line; do
  case "$line" in
    *"Backup FAILED"*) send backup-failed "⚠ Markedsloggen backup failed" "$(sed -E 's/^[0-9-]+ [0-9:]+  Backup FAILED: //' <<<"$line")" ;;
  esac
done < <(new_lines "$STATE/backup.log" backup)
newest=$(ls -1t "$BASE"/backups/markedsloggen-*.tgz 2>/dev/null | head -n1 || true)
if [ -n "$newest" ]; then
  age=$((NOW - $(stat -c %Y "$newest")))
  if [ "$age" -gt "$BACKUP_AFTER" ]; then
    problem backup-old "No new backup for $((age / 3600)) hours (newest: $(basename "$newest"))."
  else
    cleared backup-old "Backups are running again ($(basename "$newest"))."
  fi
elif [ $((NOW - SINCE)) -gt "$BACKUP_AFTER" ]; then
  problem backup-old "There is no backup of the market database yet."
fi

# ── the engine itself (skipped while an update is being installed)
if ! flock -n "$STATE/update.lock" true 2>/dev/null; then
  exit 0
fi
health=$(curl -fsS -m 5 "http://127.0.0.1:$PORT/health" 2>/dev/null | tr -d '\r\n' || true)
if [ "${health#ok }" = "$health" ]; then
  n=$(( $(cat "$STATE/watch.down" 2>/dev/null || echo 0) + 1 ))
  echo "$n" >"$STATE/watch.down"
  [ "$n" -ge 2 ] && problem engine-down "The engine does not answer (checked twice, 5 minutes apart)."
  exit 0
fi
rm -f "$STATE/watch.down"
cleared engine-down "The engine answers again (${health#ok })."

status=$(curl -fsS -m 10 "http://127.0.0.1:$PORT/v1/status" 2>/dev/null || true)
[ -n "$status" ] || exit 0

# FINN slowing us down
until=$(jq -r '.backoffUntil // empty' <<<"$status")
if [ -n "$until" ]; then
  problem finn-backoff "FINN is refusing or slowing requests – collection waits until $(date -d "$until" '+%d.%m %H:%M')."
else
  cleared finn-backoff "FINN answers normally again."
fi

# Statens vegvesen refusing the key
if jq -e '.recentLog | map(select(test("refused the API key"))) | length > 0' <<<"$status" >/dev/null; then
  problem vv-key "Statens vegvesen refuses the API key – check MARKEDSLOGGEN_VEGVESEN_KEY in engine.env."
else
  cleared vv-key "Statens vegvesen accepts the key again."
fi

# disk
free=$(jq -r '.diskFreeBytes // -1' <<<"$status")
if [ "$free" -ge 0 ] && [ "$free" -lt "$DISK_MIN" ]; then
  problem disk-low "Only $((free / 1024 / 1024 / 1024)) GB free on the server's disk."
else
  cleared disk-low "Disk space is fine again."
fi

# categories that should collect but have not been scanned for 2 days
paused=$(jq -r '.paused' <<<"$status")
while IFS=$'\t' read -r id name last; do
  [ -n "$id" ] || continue
  if [ "$paused" = "true" ]; then
    cleared "stale-$id" "$name: (collection is paused)"
    continue
  fi
  t=0
  [ "$last" != "0001-01-01T00:00:00Z" ] && t=$(date -d "$last" +%s 2>/dev/null || echo 0)
  ref=$t
  [ "$t" -eq 0 ] && ref=$SINCE
  if [ $((NOW - ref)) -gt "$STALE_AFTER" ]; then
    if [ "$t" -eq 0 ]; then
      problem "stale-$id" "$name has never been scanned whole."
    else
      problem "stale-$id" "$name has not been scanned whole since $(date -d "@$t" '+%d.%m %H:%M')."
    fi
  else
    cleared "stale-$id" "$name is being scanned again."
  fi
done < <(jq -r '.categories[] | select(.Off | not) | [.id, .name, .lastSweep] | @tsv' <<<"$status")

# ── daily report, once a day from REPORT_HOUR
if [ -n "$REPORT_HOUR" ] && [ "$(date +%-H)" -ge "$REPORT_HOUR" ] && [ "$(cat "$STATE/watch.report-day" 2>/dev/null || true)" != "$(date +%F)" ]; then
  date +%F >"$STATE/watch.report-day"
  summary=$(jq -r '[.categories[] | select(.Off | not) | "\(.name): \(.active) active, \(.New7) new / \(.Gone7) gone in 7 days"] | join("\n")' <<<"$status")
  calls=$(jq -r '.vegvesenCallsToday' <<<"$status")
  ver=$(jq -r '.version' <<<"$status")
  b="none yet"
  [ -n "$newest" ] && b=$(basename "$newest" .tgz | sed 's/^markedsloggen-//')
  send daily "ℹ Markedsloggen today" "$summary
Vegvesen lookups today: $calls · backup: $b · version $ver · $(ls "$AL" | wc -l) open problem(s)"
fi
exit 0
