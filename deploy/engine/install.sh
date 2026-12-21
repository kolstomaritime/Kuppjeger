#!/usr/bin/env bash
# One-time setup of the Markedsloggen engine on the home server (Debian VM
# with Docker). Run as your normal user with sudo:
#
#   sudo bash /opt/markedsloggen/src/deploy/engine/install.sh
#
# Safe to run again: it keeps the data, the settings and the API key.
set -euo pipefail

# Everything is inside { … } so bash reads the whole script before running it
# (it updates the folder this file lives in).
{

BASE="${MARKEDSLOGGEN_BASE:-/opt/markedsloggen}"
REPO="${MARKEDSLOGGEN_REPO:-https://github.com/kolstomaritime/Kuppjeger.git}"
USER_NAME="${SUDO_USER:-$(id -un)}"

if [ "$(id -u)" -ne 0 ]; then
  echo "Run it with sudo:  sudo bash $0"; exit 1
fi
if [ "$USER_NAME" = "root" ]; then
  echo "Run it as your normal user with sudo (not logged in as root)."; exit 1
fi
UID_N=$(id -u "$USER_NAME"); GID_N=$(id -g "$USER_NAME")
as_user() { sudo -u "$USER_NAME" -H "$@"; }

echo "== Markedsloggen engine setup (user $USER_NAME, folder $BASE)"

command -v docker >/dev/null || { echo "Docker is missing – install it first."; exit 1; }
grep -qw docker <<<"$(id -nG "$USER_NAME")" || { echo "$USER_NAME is not in the docker group."; exit 1; }
missing=""
for c in git curl flock jq; do command -v $c >/dev/null || missing="$missing $c"; done
if [ -n "$missing" ]; then
  echo "-- installing:$missing"
  apt-get update -qq && apt-get install -y -qq git curl util-linux jq >/dev/null
fi

mkdir -p "$BASE"
for d in data state engine bin backups; do mkdir -p "$BASE/$d"; done
chown "$USER_NAME:" "$BASE" "$BASE/data" "$BASE/state" "$BASE/engine" "$BASE/bin" "$BASE/backups"

if [ ! -d "$BASE/src/.git" ]; then
  echo "-- fetching the code from $REPO"
  as_user git clone -q "$REPO" "$BASE/src"
fi

# settings and the Statens vegvesen key: private to the user
ENV_FILE="$BASE/engine.env"
if [ ! -f "$ENV_FILE" ]; then
  echo
  echo "Statens vegvesen API key (the same as in Markedsloggen's settings)."
  echo "Paste it and press Enter – nothing shows while you paste. Empty = add it later."
  key=""
  read -rs key </dev/tty || true
  echo
  umask 077
  cat > "$ENV_FILE" <<EOT
# Markedsloggen engine settings. After a change: cd $BASE/engine && docker compose up -d --force-recreate
MARKEDSLOGGEN_VEGVESEN_KEY=$key
# true = start paused (e.g. while another PC still collects from FINN on the same internet line)
MARKEDSLOGGEN_PAUSED=false
EOT
  chown "$USER_NAME:" "$ENV_FILE"
  chmod 600 "$ENV_FILE"
  umask 022
  [ -n "$key" ] && echo "-- key saved in $ENV_FILE (only $USER_NAME can read it)" || echo "-- no key yet; add it in $ENV_FILE later"
fi

# settings added in later versions (an existing file keeps everything it has)
add_setting() { # add_setting <name> <value> <comment>
  if ! grep -q "^$1=" "$ENV_FILE"; then
    printf '# %s\n%s=%s\n' "$3" "$1" "$2" >> "$ENV_FILE"
    echo "-- added $1 to engine.env"
  fi
}
add_setting MARKEDSLOGGEN_CATEGORIES "car,mc,boat" "FINN categories to collect (others off)"
add_setting MARKEDSLOGGEN_HA_WEBHOOK "http://192.168.10.11/api/webhook/markedsloggen-$(tr -dc a-z0-9 </dev/urandom | head -c 24)" "Home Assistant webhook for alerts to the phone (see ha-automation.yaml)"
add_setting MARKEDSLOGGEN_DAILY_REPORT_HOUR "8" "hour of the daily report to the phone (empty = none)"
chown "$USER_NAME:" "$ENV_FILE"
chmod 600 "$ENV_FILE"

# the Home Assistant automation that passes alerts on to the phone
WEBHOOK_ID=$(sed -n 's#^MARKEDSLOGGEN_HA_WEBHOOK=.*/api/webhook/##p' "$ENV_FILE" | tail -n1)
cat > "$BASE/ha-automation.yaml" <<EOT
alias: Markedsloggen engine to phone
description: Alerts from the Markedsloggen engine on the home server
mode: queued
triggers:
  - trigger: webhook
    webhook_id: $WEBHOOK_ID
    allowed_methods: [POST]
    local_only: true
actions:
  - action: notify.mobile_app_YOUR_PHONE
    data:
      title: "{{ trigger.json.title }}"
      message: "{{ trigger.json.message }}"
      data:
        tag: "{{ trigger.json.tag }}"
EOT
chown "$USER_NAME:" "$BASE/ha-automation.yaml"
chmod 600 "$BASE/ha-automation.yaml"

# compose settings: who the engine runs as, which port
if [ ! -f "$BASE/engine/.env" ]; then
  printf 'MARKEDSLOGGEN_UID=%s\nMARKEDSLOGGEN_GID=%s\nMARKEDSLOGGEN_PORT=8080\n' "$UID_N" "$GID_N" > "$BASE/engine/.env"
  chown "$USER_NAME:" "$BASE/engine/.env"
fi

as_user git -C "$BASE/src" fetch -q origin main && as_user git -C "$BASE/src" -c advice.detachedHead=false checkout -q --force origin/main || true
for sh in update backup watch; do
  install -m 755 -o "$USER_NAME" "$BASE/src/deploy/engine/$sh.sh" "$BASE/bin/$sh.sh"
  sed "s/__USER__/$USER_NAME/" "$BASE/src/deploy/engine/markedsloggen-$sh.service" > "/etc/systemd/system/markedsloggen-$sh.service"
  cp "$BASE/src/deploy/engine/markedsloggen-$sh.timer" "/etc/systemd/system/markedsloggen-$sh.timer"
done
systemctl daemon-reload

echo "-- building and starting the engine (first time: a few minutes)…"
if as_user "$BASE/bin/update.sh"; then
  :
else
  echo "!! The first start did not succeed – see $BASE/state/update.log"
fi
# the engine reads engine.env when it starts: restart it so changed settings apply
# (it stops collecting at a safe point and carries on)
if docker image inspect markedsloggen-engine:current >/dev/null 2>&1; then
  (cd "$BASE/engine" && as_user docker compose up -d --force-recreate >/dev/null 2>&1) || true
fi
systemctl enable --now markedsloggen-update.timer markedsloggen-watch.timer markedsloggen-backup.timer >/dev/null 2>&1
if [ ! -f "$BASE/state/backup.log" ]; then
  echo "-- first backup…"
  as_user "$BASE/bin/backup.sh" | tail -n1 || true
fi
echo
echo "== Done. The engine checks for updates every 2 minutes and installs them by itself."
echo "   Status:   curl -s http://localhost:8080/v1/status | head -40"
echo "   From the laptop or phone (Tailscale): http://192.168.10.12:8080/v1/status"
echo "   Update log: $BASE/state/update.log"
echo "   Backups:    $BASE/backups (every night 03:30, 7 days + 4 weeks)"
echo "   Alerts:     every 5 minutes to Home Assistant – automation for HA:  cat $BASE/ha-automation.yaml"
exit 0
}
