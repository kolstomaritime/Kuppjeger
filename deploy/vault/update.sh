#!/usr/bin/env bash
# Vaultwarden updater – every 6 hours (vault-update.timer).
#
#   1. Ask GitHub for Vaultwarden's newest release.
#   2. New one: download the image first (the vault keeps running).
#   3. Back up the vault, then switch to the new version.
#   4. It must answer within 2 minutes – or the previous version is put
#      back together with the backup from just before (a new version may
#      have upgraded the database).
# Messages to the phone come from watch.sh, which reads state/update.log.
set -euo pipefail

BASE="${VAULT_BASE:-/opt/vault}"
STATE="$BASE/state"
LOG="$STATE/update.log"
RELEASES="${VAULT_RELEASES_URL:-https://api.github.com/repos/dani-garcia/vaultwarden/releases/latest}"
WAIT="${VAULT_HEALTH_WAIT:-120}"
mkdir -p "$STATE"
log() { printf '%s  %s\n' "$(date '+%F %T')" "$*" | tee -a "$LOG"; }

exec 9>"$STATE/update.lock"
flock -n 9 || exit 0

cd "$BASE"
setting() { sed -n "s/^$1=//p" "$BASE/.env" | tail -n1; }
set_setting() { # set_setting NAME VALUE (in .env)
  if grep -q "^$1=" "$BASE/.env"; then
    sed -i "s|^$1=.*|$1=$2|" "$BASE/.env"
  else
    echo "$1=$2" >> "$BASE/.env"
  fi
}
IMAGE=$(setting VW_IMAGE); IMAGE="${IMAGE:-vaultwarden/server}"
PORT=$(setting VW_PORT); PORT="${PORT:-8080}"
cur=$(setting VW_VERSION)

alive() { # alive <version>: answers /alive and runs that version
  local want="$1" end=$((SECONDS + WAIT))
  while [ $SECONDS -lt $end ]; do
    img=$(docker inspect -f '{{.Config.Image}}' vaultwarden 2>/dev/null || true)
    if [ "$img" = "$IMAGE:$want" ] && curl -fsS -m 4 "http://127.0.0.1:$PORT/alive" >/dev/null 2>&1; then
      return 0
    fi
    sleep 3
  done
  return 1
}

ensure_running() {
  docker compose up -d --no-recreate >/dev/null 2>&1 || log "Could not start Vaultwarden: $(docker compose up -d --no-recreate 2>&1 | tail -n1)"
}

latest=$(curl -fsS -m 20 "$RELEASES" 2>/dev/null | jq -r '.tag_name // empty' 2>/dev/null || true)
if ! [[ "$latest" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  ensure_running # GitHub not reachable or an odd answer: try again next time
  exit 0
fi
failed=$(cat "$STATE/failed" 2>/dev/null || true)
if [ "$latest" = "$cur" ] || [ "$latest" = "$failed" ]; then
  ensure_running
  exit 0
fi

log "New Vaultwarden version $latest found (running: ${cur:-none})"
# a release tag's image never changes, so one already here is used as it is
if ! docker image inspect "$IMAGE:$latest" >/dev/null 2>&1 && ! docker pull -q "$IMAGE:$latest" >>"$LOG" 2>&1; then
  log "Update FAILED for $latest: the image could not be downloaded – $cur carries on"
  echo "$latest" > "$STATE/failed"
  exit 1
fi

backup=""
if [ -n "$cur" ] && [ -f "$BASE/data/db.sqlite3" ]; then
  if ! "$BASE/bin/backup.sh" "pre-$latest" >/dev/null; then
    log "Update FAILED for $latest: no backup could be made first – $cur carries on"
    exit 1
  fi
  backup=$(ls -1t "$BASE"/backups/vault-*-pre-"$latest".tgz | head -n1)
fi

log "  switching to $latest"
set_setting VW_VERSION "$latest"
docker compose up -d >>"$LOG" 2>&1 || true

if alive "$latest"; then
  rm -f "$STATE/failed"
  log "Vaultwarden $latest is running"
  # keep the image of the version before, tidy the rest
  for t in $(docker image ls "$IMAGE" --format '{{.Tag}}'); do
    [ "$t" = "$latest" ] || [ "$t" = "$cur" ] || docker image rm -f "$IMAGE:$t" >/dev/null 2>&1 || true
  done
  exit 0
fi

log "Vaultwarden $latest did NOT come up – rolling back to ${cur:-nothing}"
echo "$latest" > "$STATE/failed"
docker compose logs --tail 30 >>"$LOG" 2>&1 || true
if [ -n "$cur" ]; then
  docker compose down -t 30 >>"$LOG" 2>&1 || true
  if [ -n "$backup" ]; then
    # the database from just before the update (the new version may have changed it)
    rm -rf "$BASE/data.failed-$latest"
    mv "$BASE/data" "$BASE/data.failed-$latest"
    mkdir -p "$BASE/data"
    tar -xzf "$backup" -C "$BASE/data" --strip-components=1
    for d in icon_cache tmp; do
      if [ -d "$BASE/data.failed-$latest/$d" ]; then cp -a "$BASE/data.failed-$latest/$d" "$BASE/data/"; fi
    done
    log "  restored the vault from $(basename "$backup") (the data the new version saw is kept in data.failed-$latest)"
  fi
  set_setting VW_VERSION "$cur"
  docker compose up -d >>"$LOG" 2>&1 || true
  if alive "$cur"; then
    log "Rolled back: Vaultwarden $cur is running again"
  else
    log "WARNING: the rollback to $cur did not answer either"
  fi
fi
exit 1
