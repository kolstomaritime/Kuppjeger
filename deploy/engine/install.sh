#!/usr/bin/env bash
# One-time setup of the Markedsloggen engine on the home server (Debian VM
# with Docker). Run as your normal user with sudo:
#
#   sudo bash /opt/markedsloggen/src/deploy/engine/install.sh
#
# Safe to run again: it keeps the data, the settings and the API key.
set -euo pipefail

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
for c in git curl flock; do command -v $c >/dev/null || missing="$missing $c"; done
if [ -n "$missing" ]; then
  echo "-- installing:$missing"
  apt-get update -qq && apt-get install -y -qq git curl util-linux >/dev/null
fi

mkdir -p "$BASE"
for d in data state engine bin; do mkdir -p "$BASE/$d"; done
chown "$USER_NAME:" "$BASE" "$BASE/data" "$BASE/state" "$BASE/engine" "$BASE/bin"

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

# compose settings: who the engine runs as, which port
if [ ! -f "$BASE/engine/.env" ]; then
  printf 'MARKEDSLOGGEN_UID=%s\nMARKEDSLOGGEN_GID=%s\nMARKEDSLOGGEN_PORT=8080\n' "$UID_N" "$GID_N" > "$BASE/engine/.env"
  chown "$USER_NAME:" "$BASE/engine/.env"
fi

install -m 755 -o "$USER_NAME" "$BASE/src/deploy/engine/update.sh" "$BASE/bin/update.sh"
sed "s/__USER__/$USER_NAME/" "$BASE/src/deploy/engine/markedsloggen-update.service" > /etc/systemd/system/markedsloggen-update.service
cp "$BASE/src/deploy/engine/markedsloggen-update.timer" /etc/systemd/system/markedsloggen-update.timer
systemctl daemon-reload

echo "-- building and starting the engine (first time: a few minutes)…"
if as_user "$BASE/bin/update.sh"; then
  :
else
  echo "!! The first start did not succeed – see $BASE/state/update.log"
fi
systemctl enable --now markedsloggen-update.timer >/dev/null
echo
echo "== Done. The engine checks for updates every 2 minutes and installs them by itself."
echo "   Status:   curl -s http://localhost:8080/v1/status | head -40"
echo "   From the laptop or phone (Tailscale): http://192.168.10.12:8080/v1/status"
echo "   Update log: $BASE/state/update.log"
