#!/usr/bin/env bash
# Markedsloggen engine updater – runs every 2 minutes on the home server
# (systemd timer markedsloggen-update.timer).
#
#   1. Ask GitHub for the newest version (branch main).
#   2. New version: build it (the tests run in the build) while the old one
#      keeps collecting. A failed build changes nothing.
#   3. Swap: Docker sends SIGTERM → the engine stops collecting at a safe
#      point and saves → the new version starts and carries on.
#   4. Health check: the new version must answer /health with its own
#      version within 2 minutes, or the previous version is put back.
#
# Files (BASE = /opt/markedsloggen):
#   src/           the repository            data/        the market database
#   engine/        compose file in use       engine.env   settings + API key (private)
#   state/         deployed, failed, update.log
set -euo pipefail

BASE="${MARKEDSLOGGEN_BASE:-/opt/markedsloggen}"
BRANCH="${MARKEDSLOGGEN_BRANCH:-main}"
SRC="$BASE/src"
ENG="$BASE/engine"
STATE="$BASE/state"
IMAGE="markedsloggen-engine"
HEALTH_WAIT="${MARKEDSLOGGEN_HEALTH_WAIT:-120}"
# tests can build differently (e.g. without network); normal use: the Dockerfile
BUILD_CMD="${MARKEDSLOGGEN_BUILD_CMD:-}"

mkdir -p "$STATE" "$ENG"
LOG="$STATE/update.log"
log() { printf '%s  %s\n' "$(date '+%F %T')" "$*" | tee -a "$LOG"; }

# one run at a time
exec 9>"$STATE/update.lock"
flock -n 9 || exit 0

# keep the log small
if [ -f "$LOG" ] && [ "$(stat -c %s "$LOG")" -gt 1048576 ]; then
  tail -n 2000 "$LOG" > "$LOG.tmp" && mv "$LOG.tmp" "$LOG"
fi

PORT=8080
if [ -f "$ENG/.env" ]; then
  p=$(sed -n 's/^MARKEDSLOGGEN_PORT=//p' "$ENG/.env" | tail -n1)
  [ -n "$p" ] && PORT="$p"
fi

compose() { docker compose -f "$ENG/compose.yaml" "$@"; }

# healthy <version>: /health answers "ok <version>" within HEALTH_WAIT seconds
healthy() {
  local want="$1" end=$((SECONDS + HEALTH_WAIT)) got=""
  while [ $SECONDS -lt $end ]; do
    got=$(curl -fsS --max-time 4 "http://127.0.0.1:$PORT/health" 2>/dev/null || true)
    if [ "$(echo "$got" | tr -d '\r\n')" = "ok $want" ]; then
      return 0
    fi
    sleep 3
  done
  log "  health check: wanted \"ok $want\", last answer \"$(echo "$got" | tr -d '\r\n')\""
  return 1
}

# make sure the running version is up (after a reboot Docker does this, but
# a stopped container is started here too)
ensure_running() {
  if docker image inspect "$IMAGE:current" >/dev/null 2>&1 && [ -f "$ENG/compose.yaml" ]; then
    compose up -d --no-recreate >/dev/null 2>&1 || log "Could not start the engine: $(compose up -d --no-recreate 2>&1 | tail -n1)"
  fi
}

cd "$SRC"
if ! git fetch -q origin "$BRANCH" 2>/dev/null; then
  # no network or GitHub down: try again next round, quietly
  ensure_running
  exit 0
fi
new=$(git rev-parse "origin/$BRANCH")
cur=$(cat "$STATE/deployed" 2>/dev/null || true)
failed=$(cat "$STATE/failed" 2>/dev/null || true)

if [ "$new" = "$cur" ] || [ "$new" = "$failed" ]; then
  ensure_running
  exit 0
fi

short="${new:0:12}"
oldshort="${cur:0:12}"
log "New version $short found (running: ${oldshort:-none})"

git -c advice.detachedHead=false checkout -q --force "$new"

# --- build, while the old version keeps collecting
build_ok=true
if [ -n "$BUILD_CMD" ]; then
  (VERSION="$short" TAG="$IMAGE:$short" bash -c "$BUILD_CMD") >>"$LOG" 2>&1 || build_ok=false
else
  docker build -q -f deploy/engine/Dockerfile --build-arg VERSION="$short" -t "$IMAGE:$short" . >>"$LOG" 2>&1 || build_ok=false
fi
if ! $build_ok; then
  log "Build or tests FAILED for $short – the running version ${oldshort:-none} carries on (see above)"
  echo "$new" > "$STATE/failed"
  [ -n "$cur" ] && git -c advice.detachedHead=false checkout -q --force "$cur" || true
  ensure_running
  exit 1
fi
log "  built and tested $short"

# --- swap: stop collection → new version → start collection
[ -f "$ENG/compose.yaml" ] && cp "$ENG/compose.yaml" "$ENG/compose.yaml.previous"
cp deploy/engine/compose.yaml "$ENG/compose.yaml"
if docker image inspect "$IMAGE:current" >/dev/null 2>&1; then
  docker tag "$IMAGE:current" "$IMAGE:previous"
fi
docker tag "$IMAGE:$short" "$IMAGE:current"
log "  stopping collection and starting $short"
compose up -d --force-recreate >>"$LOG" 2>&1 || true

if healthy "$short"; then
  echo "$new" > "$STATE/deployed"
  rm -f "$STATE/failed"
  log "Version $short is running"
  # the server scripts update themselves (each checked before it is put in place)
  for sh in update backup watch; do
    if [ -f "deploy/engine/$sh.sh" ] && ! cmp -s "deploy/engine/$sh.sh" "$BASE/bin/$sh.sh" 2>/dev/null; then
      if bash -n "deploy/engine/$sh.sh"; then
        mkdir -p "$BASE/bin"
        cp "deploy/engine/$sh.sh" "$BASE/bin/$sh.sh.new"
        chmod +x "$BASE/bin/$sh.sh.new"
        mv -f "$BASE/bin/$sh.sh.new" "$BASE/bin/$sh.sh"
        log "  $sh.sh updated"
      fi
    fi
  done
  # tidy: keep only current and previous
  for t in $(docker image ls "$IMAGE" --format '{{.Tag}}'); do
    case "$t" in current|previous|"$short") ;; *) docker image rm -f "$IMAGE:$t" >/dev/null 2>&1 || true ;; esac
  done
  docker image prune -f >/dev/null 2>&1 || true
  exit 0
fi

# --- the new version did not come up: put the old one back
log "Version $short did NOT come up healthy – rolling back to ${oldshort:-nothing}"
echo "$new" > "$STATE/failed"
compose logs --tail 30 >>"$LOG" 2>&1 || true
if [ -n "$cur" ] && docker image inspect "$IMAGE:previous" >/dev/null 2>&1; then
  docker tag "$IMAGE:previous" "$IMAGE:current"
  [ -f "$ENG/compose.yaml.previous" ] && cp "$ENG/compose.yaml.previous" "$ENG/compose.yaml"
  git -c advice.detachedHead=false checkout -q --force "$cur" || true
  compose up -d --force-recreate >>"$LOG" 2>&1 || true
  if healthy "$oldshort"; then
    log "Rolled back: $oldshort is running again"
  else
    log "WARNING: the rollback to $oldshort did not answer either"
  fi
fi
exit 1
