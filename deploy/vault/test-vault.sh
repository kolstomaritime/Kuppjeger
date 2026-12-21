#!/usr/bin/env bash
# Tests the password vault's update, rollback, backup and alerts with the
# real Vaultwarden images (GitHub Actions, run with sudo – as on the server,
# where the scripts run as root).
#
#   1. first install of the release before the newest
#   2. update to the newest: backup first, data kept, phone told
#   3. a release that does not exist: refused, nothing changes
#   4. a release that starts but never answers: rolled back, and the
#      database from just before the update is put back
#   5. backups pruned to 14; alerts: down, back, sign-ups left open
set -euo pipefail
HERE=$(cd "$(dirname "$0")" && pwd)
W=$(mktemp -d)
BASE="$W/vault"
export VAULT_BASE="$BASE" VAULT_HEALTH_WAIT=60
PORT=18200
HA=18201
REL=18202
PIDS=()
pass() { echo "PASS: $*"; }
fail() {
  echo "FAIL: $*"
  echo "---- update.log"; cat "$BASE/state/update.log" 2>/dev/null || true
  echo "---- backup.log"; cat "$BASE/state/backup.log" 2>/dev/null || true
  echo "---- watch.log"; cat "$BASE/state/watch.log" 2>/dev/null || true
  echo "---- sent"; cat "$W/sent.jsonl" 2>/dev/null || true
  echo "---- images"; docker image ls ci-vw 2>&1 || true
  echo "---- container"; docker ps -a 2>&1 || true
  exit 1
}
cleanup() {
  [ -d "$BASE" ] && (cd "$BASE" && docker compose down -t 5 >/dev/null 2>&1) || true
  for p in "${PIDS[@]}"; do kill "$p" 2>/dev/null || true; done
  docker image rm -f ci-dead:latest >/dev/null 2>&1 || true
  docker image ls ci-vw --format '{{.Repository}}:{{.Tag}}' | xargs -r docker image rm -f >/dev/null 2>&1 || true
  rm -rf "$W"
}
trap cleanup EXIT

# the two newest real releases
if [ -n "${VAULT_TEST_TAGS:-}" ]; then   # "NEW OLD", when the GitHub API can't be reached
  read -r NEW OLD <<<"$VAULT_TEST_TAGS"
else
  auth=(); [ -n "${GH_TOKEN:-}" ] && auth=(-H "Authorization: Bearer $GH_TOKEN")
  mapfile -t tags < <(curl -fsS "${auth[@]}" "https://api.github.com/repos/dani-garcia/vaultwarden/releases?per_page=10" \
    | jq -r '.[] | select(.prerelease | not) | .tag_name' | grep -E '^[0-9]+\.[0-9]+\.[0-9]+$' | head -n2)
  NEW=${tags[0]:-}; OLD=${tags[1]:-}
fi
[ -n "$NEW" ] && [ -n "$OLD" ] || { echo "Could not find two Vaultwarden releases"; exit 1; }
echo "testing $OLD → $NEW"
for t in "$OLD" "$NEW"; do docker pull -q "vaultwarden/server:$t" >/dev/null; done
# a release that starts but never answers
printf 'FROM busybox\nCMD ["sh","-c","sleep 3600"]\n' | docker build -q -t ci-dead:latest - >/dev/null
# "publish" a release: update.sh removes the vault's other images after a good
# update (as on the server), so each one is made available just before its step
stage() { docker tag "$1" "ci-vw:$2"; }

# the vault, set up as install.sh does it (without Tailscale)
mkdir -p "$BASE"/{data,backups,state,bin} "$W/rel"
cp "$HERE"/{update.sh,backup.sh,watch.sh} "$BASE/bin/"
cp "$HERE/compose.yaml" "$BASE/compose.yaml"
printf 'VW_VERSION=\nVW_IMAGE=ci-vw\nVW_PORT=%s\n' "$PORT" > "$BASE/.env"
printf "DOMAIN=http://127.0.0.1:%s\nSIGNUPS_ALLOWED=true\nADMIN_TOKEN='%s'\n" "$PORT" \
  "$(echo -n ci | argon2 "$(openssl rand -base64 32)" -e -id -k 19456 -t 2 -p 1)" > "$BASE/vault.env"
printf 'HA_WEBHOOK=http://127.0.0.1:%s/api/webhook/test\n' "$HA" > "$BASE/alerts.env"

# fake GitHub "latest release" and fake Home Assistant
(cd "$W/rel" && exec python3 -m http.server "$REL" --bind 127.0.0.1) >/dev/null 2>&1 &
PIDS+=($!)
cat > "$W/ha.py" <<'PY'
import http.server, sys
class H(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        b = self.rfile.read(int(self.headers.get("Content-Length", 0)))
        open(sys.argv[2], "ab").write(b + b"\n"); self.send_response(200); self.end_headers()
    def log_message(self, *a): pass
http.server.HTTPServer(("127.0.0.1", int(sys.argv[1])), H).serve_forever()
PY
touch "$W/sent.jsonl"
python3 "$W/ha.py" "$HA" "$W/sent.jsonl" &
PIDS+=($!)
export VAULT_RELEASES_URL="http://127.0.0.1:$REL/latest.json"
release() { echo "{\"tag_name\": \"$1\"}" > "$W/rel/latest.json"; }
running() { docker inspect -f '{{.Config.Image}}' vaultwarden 2>/dev/null; }
alive() { curl -fsS -m 4 "http://127.0.0.1:$PORT/alive" >/dev/null 2>&1; }
marker() { sqlite3 "$BASE/data/db.sqlite3" "SELECT group_concat(x) FROM ci_marker;" 2>/dev/null || true; }
sent() { wc -l < "$W/sent.jsonl" | tr -d ' '; }
sleep 1

# 1 ── first install
stage "vaultwarden/server:$OLD" "$OLD"
release "$OLD"
"$BASE/bin/update.sh" >/dev/null || fail "first install"
[ "$(running)" = "ci-vw:$OLD" ] && alive || fail "$OLD not running"
sqlite3 "$BASE/data/db.sqlite3" "CREATE TABLE ci_marker(x); INSERT INTO ci_marker VALUES(42);"
"$BASE/bin/watch.sh"   # first round: quiet
[ "$(sent)" -eq 0 ] || fail "first watch round sent messages"
pass "1 first install: $OLD runs"

# 2 ── update
stage "vaultwarden/server:$NEW" "$NEW"
release "$NEW"
"$BASE/bin/update.sh" >/dev/null || fail "update to $NEW"
[ "$(running)" = "ci-vw:$NEW" ] && alive || fail "$NEW not running"
[ "$(marker)" = "42" ] || fail "data lost in the update (marker: '$(marker)')"
ls "$BASE"/backups/vault-*-pre-"$NEW".tgz >/dev/null 2>&1 || fail "no backup before the update"
"$BASE/bin/watch.sh"
grep -q "Vaultwarden $NEW is running" "$W/sent.jsonl" || fail "no 'updated' message"
pass "2 update: backup first, $NEW runs, data kept, phone told"

# 3 ── a release that does not exist
release "9.9.9"
if "$BASE/bin/update.sh" >/dev/null 2>&1; then fail "a missing image was accepted"; fi
[ "$(running)" = "ci-vw:$NEW" ] && alive || fail "$NEW should still run"
"$BASE/bin/update.sh" >/dev/null || fail "the next round should leave 9.9.9 alone quietly"
"$BASE/bin/watch.sh"
grep -q "could not be downloaded" "$W/sent.jsonl" || fail "no 'refused' message"
pass "3 missing release: refused, $NEW carries on"

# 4 ── a release that never answers: rollback with the data from just before
sqlite3 "$BASE/data/db.sqlite3" "INSERT INTO ci_marker VALUES(43);"
stage ci-dead:latest 9.9.10
release "9.9.10"
if VAULT_HEALTH_WAIT=20 "$BASE/bin/update.sh" >/dev/null 2>&1; then fail "a dead release was accepted"; fi
[ "$(running)" = "ci-vw:$NEW" ] && alive || fail "not rolled back to $NEW"
[ "$(marker)" = "42,43" ] || fail "rollback did not bring the data back (marker: '$(marker)')"
[ -d "$BASE/data.failed-9.9.10" ] || fail "the data the dead release saw is not kept"
grep -q "Rolled back: Vaultwarden $NEW is running again" "$BASE/state/update.log" || fail "no rollback in the log"
"$BASE/bin/watch.sh"
grep -q "rolled back" "$W/sent.jsonl" || fail "no 'rolled back' message"
pass "4 dead release: rolled back to $NEW with the database from just before"

# 5 ── backups and alerts
"$BASE/bin/backup.sh" >/dev/null || fail "nightly backup"
# shellcheck disable=SC2010 # our own file names
f=$(ls -1t "$BASE"/backups/vault-*.tgz | grep -v -- -pre- | head -n1)
mkdir "$W/restore" && tar -xzf "$f" -C "$W/restore"
[ "$(sqlite3 "$W/restore/vault/db.sqlite3" 'PRAGMA integrity_check;')" = ok ] || fail "backup database damaged"
[ -f "$W/restore/vault/rsa_key.pem" ] || fail "backup lacks the server key"
for i in $(seq 1 20); do cp "$f" "$BASE/backups/vault-2000-01-$(printf %02d "$i")-0315.tgz"; done
"$BASE/bin/backup.sh" >/dev/null
# shellcheck disable=SC2010
n=$(ls "$BASE"/backups/vault-*.tgz | grep -vc -- -pre- || true)
[ "$n" -eq 14 ] || fail "$n nightly backups kept, want 14"
pass "5a backups: readable, with keys, pruned to 14"

(cd "$BASE" && docker compose stop -t 5 >/dev/null 2>&1)
c=$(sent); "$BASE/bin/watch.sh"; "$BASE/bin/watch.sh"
[ "$(sent)" -eq $((c + 1)) ] && grep -q "does not answer" <<<"$(tail -n1 "$W/sent.jsonl")" || fail "no 'down' alarm"
(cd "$BASE" && docker compose start >/dev/null 2>&1)
for _ in $(seq 1 30); do alive && break; sleep 2; done
"$BASE/bin/watch.sh"
grep -q "answers again" <<<"$(tail -n1 "$W/sent.jsonl")" || fail "no all-clear"
echo $(( $(date +%s) - 2 * 86400 )) > "$BASE/state/watch.since"
"$BASE/bin/watch.sh"
grep -q "vault-signups off" "$W/sent.jsonl" || fail "no reminder about open sign-ups"
sed -i 's/^SIGNUPS_ALLOWED=.*/SIGNUPS_ALLOWED=false/' "$BASE/vault.env"
"$BASE/bin/watch.sh"
grep -q "Sign-ups are closed" <<<"$(tail -n1 "$W/sent.jsonl")" || fail "no all-clear for sign-ups"
pass "5b alerts: down → back, sign-ups left open → closed"

echo "ALL VAULT TESTS PASSED"
