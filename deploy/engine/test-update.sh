#!/usr/bin/env bash
# Proves the engine's update cycle with real Docker containers, using a
# local copy of the repository as "GitHub":
#
#   1. first install            → version 1 runs
#   2. new version pushed       → old stops collecting and saves, new runs
#   3. version with a failing test → not installed, the running one carries on
#   4. version that won't start → rolled back to the one before
#   5. fixed version            → runs
#
# Runs in GitHub Actions on every push (real Dockerfile). Locally, without
# access to Docker Hub: MARKEDSLOGGEN_TEST_LOCAL=1 builds a stand-in image.
set -euo pipefail

ROOT=$(git rev-parse --show-toplevel)
W=$(mktemp -d)
BASE="$W/base"
ORIGIN="$W/origin.git"
WC="$W/wc"
PORT=18080
export MARKEDSLOGGEN_BASE="$BASE" MARKEDSLOGGEN_HEALTH_WAIT=90

pass() { echo "PASS: $*"; }
fail() {
  echo "FAIL: $*"
  echo "---- update.log"; cat "$BASE/state/update.log" 2>/dev/null || true
  echo "---- engine-log.txt"; tail -n 40 "$BASE/data/engine-log.txt" 2>/dev/null || true
  exit 1
}
cleanup() {
  docker compose -f "$BASE/engine/compose.yaml" down -t 5 >/dev/null 2>&1 || true
  docker image ls markedsloggen-engine --format '{{.Repository}}:{{.Tag}}' | xargs -r docker image rm -f >/dev/null 2>&1 || true
  rm -rf "$W"
}
trap cleanup EXIT

if [ "${MARKEDSLOGGEN_TEST_LOCAL:-}" = 1 ]; then
  export MARKEDSLOGGEN_BUILD_CMD='set -e; go test -count=1 . >/dev/null; d=$(mktemp -d); CGO_ENABLED=0 go build -tags timetzdata -ldflags "-X main.engineVersion=$VERSION" -o "$d/markedsloggen-engine" .; printf "FROM scratch\nCOPY markedsloggen-engine /usr/local/bin/markedsloggen-engine\nENV MARKEDSLOGGEN_DATA=/data MARKEDSLOGGEN_LISTEN=:8080\nENTRYPOINT [\"/usr/local/bin/markedsloggen-engine\"]\n" > "$d/Dockerfile"; docker build -q -t "$TAG" "$d" >/dev/null; rm -rf "$d"'
fi

# "GitHub" with the code as it is now on branch main
# (a fresh one-commit copy, so a shallow checkout like GitHub Actions' works too)
git init -q --bare -b main "$ORIGIN"
mkdir -p "$WC"
git -C "$ROOT" archive HEAD | tar -x -C "$WC"
git -C "$WC" init -q -b main
git -C "$WC" config user.email test@example.com
git -C "$WC" config user.name test
git -C "$WC" add -A && git -C "$WC" commit -qm "code as pushed"
git -C "$WC" remote add origin "$ORIGIN"
git -C "$WC" push -q origin main

# the server, set up as install.sh does it (without systemd)
mkdir -p "$BASE"/{data,state,engine,bin}
git clone -q "$ORIGIN" "$BASE/src"
printf 'MARKEDSLOGGEN_FINN_BASE=http://127.0.0.1:9\nMARKEDSLOGGEN_PAUSED=false\n' > "$BASE/engine.env"
printf 'MARKEDSLOGGEN_UID=%s\nMARKEDSLOGGEN_GID=%s\nMARKEDSLOGGEN_PORT=%s\n' "$(id -u)" "$(id -g)" "$PORT" > "$BASE/engine/.env"
cp "$ROOT/deploy/engine/update.sh" "$BASE/bin/update.sh"

health() { curl -fsS --max-time 4 "http://127.0.0.1:$PORT/health" 2>/dev/null | tr -d '\r\n'; }
head_of() { git -C "$WC" rev-parse HEAD | cut -c1-12; }
push() { git -C "$WC" add -A && git -C "$WC" commit -qm "$1" && git -C "$WC" push -q origin HEAD:main; }

# 1 ── first install
v1=$(head_of)
"$BASE/bin/update.sh" >/dev/null || fail "first install"
[ "$(health)" = "ok $v1" ] || fail "version 1 not answering (got '$(health)')"
pass "1 first install: $v1 runs"
sleep 3

# 2 ── a new version
echo "// bump $(date +%s)" > "$WC/deploy/engine/ci-bump.go.txt"
push "new version"
v2=$(head_of)
"$BASE/bin/update.sh" >/dev/null || fail "update to version 2"
[ "$(health)" = "ok $v2" ] || fail "version 2 not answering (got '$(health)')"
grep -q "Collection stopped and saved" "$BASE/data/engine-log.txt" || fail "version 1 did not stop collection cleanly"
[ "$(grep -c "engine .* started" "$BASE/data/engine-log.txt")" -ge 2 ] || fail "engine-log.txt does not show two starts"
[ "$(cut -c1-12 "$BASE/state/deployed")" = "$v2" ] || fail "state/deployed"
pass "2 update: $v1 stopped collecting and saved, $v2 started"

# 3 ── a version whose tests fail is never installed
cat > "$WC/zz_ci_broken_test.go" <<'EOF'
package main

import "testing"

func TestCIBroken(t *testing.T) { t.Fatal("deliberately broken version") }
EOF
push "broken version"
v3=$(head_of)
if "$BASE/bin/update.sh" >/dev/null; then fail "a version with a failing test was accepted"; fi
[ "$(health)" = "ok $v2" ] || fail "version 2 not running after the failed build (got '$(health)')"
[ "$(cut -c1-12 "$BASE/state/failed")" = "$v3" ] || fail "state/failed"
"$BASE/bin/update.sh" >/dev/null || fail "the next round should leave the failed version alone quietly"
pass "3 failing tests: $v3 refused, $v2 carries on"

# 4 ── a version that builds but does not start properly is rolled back
rm "$WC/zz_ci_broken_test.go"
python3 - "$WC/deploy/engine/compose.yaml" <<'EOF'
import sys
p = sys.argv[1]
s = open(p).read()
s = s.replace("    restart: unless-stopped\n", "    restart: unless-stopped\n    command: [\"-listen\", \":9999\"]\n", 1)
open(p, "w").write(s)
EOF
push "version that does not answer"
v4=$(head_of)
if MARKEDSLOGGEN_HEALTH_WAIT=20 "$BASE/bin/update.sh" >/dev/null; then fail "an unhealthy version was accepted"; fi
[ "$(health)" = "ok $v2" ] || fail "not rolled back to version 2 (got '$(health)')"
grep -q "Rolled back: $v2 is running again" "$BASE/state/update.log" || fail "no rollback in the log"
pass "4 unhealthy: $v4 rolled back, $v2 runs again"

# 5 ── the fix
git -C "$WC" checkout -q HEAD~1 -- deploy/engine/compose.yaml
push "fixed"
v5=$(head_of)
"$BASE/bin/update.sh" >/dev/null || fail "update to the fixed version"
[ "$(health)" = "ok $v5" ] || fail "version 5 not answering (got '$(health)')"
pass "5 fixed: $v5 runs"

echo "ALL UPDATE TESTS PASSED"
echo "---- update.log (what the server would show)"
cat "$BASE/state/update.log"
