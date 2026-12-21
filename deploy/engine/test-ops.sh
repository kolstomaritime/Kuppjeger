#!/usr/bin/env bash
# Tests the nightly backup and the alert watcher with a fake engine and a
# fake Home Assistant (both small Python web servers). Runs in GitHub Actions.
set -euo pipefail

ROOT=$(git rev-parse --show-toplevel)
W=$(mktemp -d)
BASE="$W/base"
export MARKEDSLOGGEN_BASE="$BASE"
ENGINE_PORT=18090
HA_PORT=18091

pass() { echo "PASS: $*"; }
fail() {
  echo "FAIL: $*"
  echo "---- watch.log"; cat "$BASE/state/watch.log" 2>/dev/null || true
  echo "---- sent";      cat "$W/sent.jsonl" 2>/dev/null || true
  exit 1
}
PIDS=()
cleanup() { for p in "${PIDS[@]}"; do kill "$p" 2>/dev/null || true; done; rm -rf "$W"; }
trap cleanup EXIT

mkdir -p "$BASE"/{data/shards,state,engine,backups,bin} "$W/www/v1"
cp "$ROOT"/deploy/engine/{backup,watch}.sh "$BASE/bin/"
printf 'MARKEDSLOGGEN_PORT=%s\n' "$ENGINE_PORT" >"$BASE/engine/.env"
printf 'MARKEDSLOGGEN_HA_WEBHOOK=http://127.0.0.1:%s/api/webhook/test\nMARKEDSLOGGEN_DAILY_REPORT_HOUR=\n' "$HA_PORT" >"$BASE/engine.env"

# a small database
echo '{"shards":[]}' >"$BASE/data/catalog.json"
echo '{"paceMs":2000}' >"$BASE/data/builder.json"
echo '{}' | gzip >"$BASE/data/shards/car.json.gz"
echo '{}' | gzip >"$BASE/data/shards/mc.json.gz"

# fake engine: serves files from $W/www (status written by the test)
(cd "$W/www" && exec python3 -m http.server "$ENGINE_PORT" --bind 127.0.0.1) >/dev/null 2>&1 &
PIDS+=($!)
# fake Home Assistant: records every message
cat >"$W/ha.py" <<'EOF'
import http.server, sys
out = sys.argv[2]
class H(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        b = self.rfile.read(int(self.headers.get("Content-Length", 0)))
        with open(out, "ab") as f:
            f.write(b + b"\n")
        self.send_response(200); self.end_headers()
    def log_message(self, *a): pass
http.server.HTTPServer(("127.0.0.1", int(sys.argv[1])), H).serve_forever()
EOF
python3 "$W/ha.py" "$HA_PORT" "$W/sent.jsonl" &
PIDS+=($!)
touch "$W/sent.jsonl"
sleep 1

engine_up() { # engine_up <lastSweep car> [backoffUntil] [diskFree] [recent]
  printf 'ok v1\n' >"$W/www/health"
  jq -n --arg last "$1" --arg bo "${2:-}" --argjson free "${3:-100000000000}" --arg rec "${4:-started}" '{
    version:"v1", paused:false, diskFreeBytes:$free, vegvesenCallsToday:5, recentLog:[$rec],
    categories:[{id:"car",name:"Cars",lastSweep:$last,active:100,New7:5,Gone7:4,Off:false},
                {id:"boat",name:"Boats",lastSweep:"0001-01-01T00:00:00Z",active:0,New7:0,Gone7:0,Off:true}]
  } + (if $bo == "" then {} else {backoffUntil:$bo} end)' >"$W/www/v1/status"
}
engine_down() { rm -f "$W/www/health" "$W/www/v1/status"; }
sent() { wc -l <"$W/sent.jsonl" | tr -d ' '; }
last_msg() { tail -n1 "$W/sent.jsonl"; }
watch() { "$BASE/bin/watch.sh"; }
NOW_ISO=$(date -Iseconds)

# ── backup
"$BASE/bin/backup.sh" >/dev/null || fail "backup"
f=$(ls "$BASE"/backups/markedsloggen-*.tgz)
grep -qx './shards/car.json.gz' <<<"$(tar -tzf "$f")" || fail "backup does not contain the shards"
grep -q "Backup OK" "$BASE/state/backup.log" || fail "backup.log"
pass "backup made and checked ($(basename "$f"))"

# restore check: unpacks to the same files
mkdir "$W/restore" && tar -xzf "$f" -C "$W/restore"
cmp "$W/restore/catalog.json" "$BASE/data/catalog.json" || fail "restore differs"
pass "backup restores"

# pruning: 14 old daily backups + today's → 7 newest kept + weekly ones
for i in $(seq 1 40); do
  d=$(date -d "-$i day" +%F)
  cp "$f" "$BASE/backups/markedsloggen-$d-0330.tgz"
done
sleep 61 # a new minute, so the next backup gets its own name
"$BASE/bin/backup.sh" >/dev/null || fail "second backup"
n=$(ls "$BASE"/backups/markedsloggen-*.tgz | wc -l)
[ "$n" -le 11 ] && [ "$n" -ge 10 ] || fail "after pruning: $n backups kept (want 7 daily + 3–4 weekly)"
pass "old backups pruned to $n (7 newest + one per week for 4 weeks)"

# a failed backup (no database) is logged
mv "$BASE/data/catalog.json" "$W/catalog.json"
if "$BASE/bin/backup.sh" >/dev/null 2>&1; then fail "backup without a database should fail"; fi
mv "$W/catalog.json" "$BASE/data/catalog.json"

# ── watcher: first run is quiet when all is well (old log lines are not news)
echo "2026-01-01 00:00:00  Version aaaaaaaaaaaa is running" >"$BASE/state/update.log"
engine_up "$NOW_ISO"
watch
[ "$(sent)" -eq 0 ] || fail "first run sent $(sent) message(s): $(cat "$W/sent.jsonl")"
pass "all well: no messages"

# the failed backup above → message (backup.log is read from where it was)
echo "$(date '+%F %T')  Backup FAILED: disk full" >>"$BASE/state/backup.log"
watch
grep -q "disk full" <<<"$(last_msg)" || fail "backup failure not sent"
pass "failed backup → phone"

# an update installed → info message
echo "$(date '+%F %T')  Version bbbbbbbbbbbb is running" >>"$BASE/state/update.log"
c=$(sent); watch
[ "$(sent)" -eq $((c + 1)) ] && grep -q "bbbbbbbbbbbb" <<<"$(last_msg)" || fail "update message"
pass "update installed → phone"

# an update refused, and one rolled back
echo "$(date '+%F %T')  Build or tests FAILED for cccccccccccc – the running version carries on" >>"$BASE/state/update.log"
echo "$(date '+%F %T')  Version dddddddddddd did NOT come up healthy – rolling back to bbbbbbbbbbbb" >>"$BASE/state/update.log"
c=$(sent); watch
[ "$(sent)" -eq $((c + 2)) ] || fail "refused + rolled back should be 2 messages"
grep -q "cccccccccccc failed" "$W/sent.jsonl" && grep -q "rolling back" "$W/sent.jsonl" || fail "texts"
pass "update refused / rolled back → phone"

# engine down: no alarm on the first miss (could be a restart), alarm on the second, once
engine_down
c=$(sent); watch
[ "$(sent)" -eq "$c" ] || fail "alarm on the first miss"
watch
[ "$(sent)" -eq $((c + 1)) ] && grep -q "does not answer" <<<"$(last_msg)" || fail "no alarm on the second miss"
watch; watch
[ "$(sent)" -eq $((c + 1)) ] || fail "the same problem was sent again"
pass "engine down → one alarm, no repeats"

# repeated after 12 hours
read -r first _ <"$BASE/state/alerts/engine-down"
echo "$first $((first - 13 * 3600))" >"$BASE/state/alerts/engine-down"
c=$(sent); watch
[ "$(sent)" -eq $((c + 1)) ] && grep -q "still" <<<"$(last_msg)" || fail "no reminder after 12 hours"
pass "still down after 12 h → reminder"

# back up → cleared
engine_up "$NOW_ISO"
c=$(sent); watch
[ "$(sent)" -eq $((c + 1)) ] && grep -q "answers again" <<<"$(last_msg)" || fail "no all-clear"
pass "engine back → all-clear"

# FINN backing off, disk low, vegvesen key refused, a stale category
engine_up "$(date -Iseconds -d '-3 days')" "$(date -Iseconds -d '+2 hours')" 5000000000 "Statens vegvesen refused the API key (403) – check it in Settings"
c=$(sent); watch
new=$(( $(sent) - c ))
[ "$new" -eq 4 ] || fail "want 4 alarms (FINN, key, disk, stale car), got $new"
grep -q "FINN is refusing" "$W/sent.jsonl" && grep -q "API key" "$W/sent.jsonl" && grep -q "GB free" "$W/sent.jsonl" && grep -q "Cars has not been scanned" "$W/sent.jsonl" || fail "alarm texts"
grep -q "Boats" "$W/sent.jsonl" && fail "a switched-off category must not alarm"
pass "FINN backoff, key refused, disk low, stale category → 4 alarms (switched-off boats quiet)"

engine_up "$NOW_ISO"
c=$(sent); watch
[ "$(sent)" -eq $((c + 4)) ] || fail "want 4 all-clears, got $(( $(sent) - c ))"
pass "all cleared → 4 all-clears"

# no backup for 36 hours
touch -d '-40 hours' "$BASE"/backups/*.tgz
c=$(sent); watch
grep -q "No new backup" <<<"$(last_msg)" || fail "old backup not noticed"
pass "backup older than 36 h → alarm"

# the watcher stays quiet about the engine while an update is being installed
engine_down
rm -f "$BASE/state/watch.down"
exec 6>"$BASE/state/update.lock"; flock 6
watch; watch
[ ! -f "$BASE/state/alerts/engine-down" ] || fail "alarm during an update"
flock -u 6; exec 6>&-
pass "no false alarm while an update is installed"

# daily report
engine_up "$NOW_ISO"
sed -i 's/^MARKEDSLOGGEN_DAILY_REPORT_HOUR=.*/MARKEDSLOGGEN_DAILY_REPORT_HOUR=0/' "$BASE/engine.env"
c=$(sent); watch
grep -q "Cars: 100 active" <<<"$(last_msg)" || fail "daily report"
watch
[ "$(sent)" -eq $((c + 1)) ] || fail "daily report sent twice"
pass "daily report once a day"

echo "ALL OPS TESTS PASSED"
