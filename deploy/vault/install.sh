#!/usr/bin/env bash
# Installs the password vault (Vaultwarden) on the vault VM. Run once, as your
# user with sudo, on the vault VM (192.168.10.13):
#
#   sudo bash install.sh
#
# Safe to run again: it keeps the vault, its settings and its keys.
set -euo pipefail
# Everything inside { … }: bash reads the whole script before running it.
{
BASE=/opt/vault
SRC=https://raw.githubusercontent.com/kolstomaritime/Kuppjeger/main/deploy/vault
[ "$(id -u)" -eq 0 ] || { echo "Run it with sudo:  sudo bash $0"; exit 1; }

echo "== Password vault setup"
echo "-- system packages (and automatic Debian security updates)"
export DEBIAN_FRONTEND=noninteractive
apt-get update -qq
apt-get install -y -qq ca-certificates curl jq argon2 openssl sqlite3 unattended-upgrades qemu-guest-agent >/dev/null
systemctl enable --now qemu-guest-agent >/dev/null 2>&1 || true
dpkg-reconfigure -f noninteractive unattended-upgrades >/dev/null 2>&1 || true

if ! command -v docker >/dev/null; then
  echo "-- Docker"
  install -m 0755 -d /etc/apt/keyrings
  curl -fsSL https://download.docker.com/linux/debian/gpg -o /etc/apt/keyrings/docker.asc
  chmod a+r /etc/apt/keyrings/docker.asc
  cat > /etc/apt/sources.list.d/docker.sources <<EOT
Types: deb
URIs: https://download.docker.com/linux/debian
Suites: $(. /etc/os-release && echo "$VERSION_CODENAME")
Components: stable
Signed-By: /etc/apt/keyrings/docker.asc
EOT
  apt-get update -qq
  apt-get install -y -qq docker-ce docker-ce-cli containerd.io docker-compose-plugin >/dev/null
fi

if ! command -v tailscale >/dev/null; then
  echo "-- Tailscale"
  curl -fsSL https://tailscale.com/install.sh | sh >/dev/null
fi
if ! tailscale status >/dev/null 2>&1; then
  echo
  echo "Tailscale: open the link below in your browser and approve this machine (\"vault\")."
  tailscale up --hostname=vault
fi
TSNAME=$(tailscale status --json | jq -r '.Self.DNSName' | sed 's/\.$//')
[ -n "$TSNAME" ] && [ "$TSNAME" != "null" ] || { echo "Could not read the Tailscale name."; exit 1; }
DOMAIN="https://$TSNAME"
echo "-- the vault's address: $DOMAIN"

mkdir -p "$BASE"/{data,backups,state,bin}
chmod 700 "$BASE" "$BASE/backups"
echo "-- scripts"
for f in compose.yaml update.sh backup.sh watch.sh vault-update.service vault-update.timer vault-backup.service vault-backup.timer vault-watch.service vault-watch.timer vault-signups; do
  curl -fsSL "$SRC/$f" -o "$BASE/bin/$f.new"
  mv -f "$BASE/bin/$f.new" "$BASE/bin/$f"
done
chmod 755 "$BASE"/bin/*.sh "$BASE/bin/vault-signups"
cp "$BASE/bin/compose.yaml" "$BASE/compose.yaml"
install -m 755 "$BASE/bin/vault-signups" /usr/local/bin/vault-signups
for u in update backup watch; do
  cp "$BASE/bin/vault-$u.service" "$BASE/bin/vault-$u.timer" /etc/systemd/system/
done
systemctl daemon-reload

if [ ! -f "$BASE/vault.env" ]; then
  echo "-- settings and the admin password"
  ADMIN=$(openssl rand -hex 16)   # 32 characters, 128 bits
  HASH=$(echo -n "$ADMIN" | argon2 "$(openssl rand -base64 32)" -e -id -k 65540 -t 3 -p 4)
  umask 077
  cat > "$BASE/vault.env" <<EOT
# Vaultwarden settings. After a change: cd $BASE && docker compose up -d
DOMAIN=$DOMAIN
# open while the two accounts are created; close with: sudo vault-signups off
SIGNUPS_ALLOWED=true
INVITATIONS_ALLOWED=true
SHOW_PASSWORD_HINT=false
PASSWORD_HINTS_ALLOWED=false
ADMIN_TOKEN='$HASH'
LOG_LEVEL=warn
EOT
  umask 022
  echo
  echo "  ┌──────────────────────────────────────────────────────────────┐"
  echo "  │ ADMIN PASSWORD for $DOMAIN/admin"
  echo "  │   $ADMIN"
  echo "  │ Shown only now. Save it in the vault itself once you are in. │"
  echo "  └──────────────────────────────────────────────────────────────┘"
  echo
fi
# who gets a copy of the newest backups in ~/vault-backups (for the laptop)
[ -n "${SUDO_USER:-}" ] && [ "$SUDO_USER" != root ] && echo "$SUDO_USER" > "$BASE/copy-owner"
if [ ! -f "$BASE/.env" ]; then
  echo "VW_VERSION=" > "$BASE/.env"
fi
if [ ! -f "$BASE/alerts.env" ]; then
  echo "Home Assistant webhook for alerts (the MARKEDSLOGGEN_HA_WEBHOOK line from /opt/markedsloggen/engine.env"
  echo "on the engine VM – paste the address after '=', or press Enter to skip):"
  read -r HOOK </dev/tty || true
  umask 077
  echo "HA_WEBHOOK=$HOOK" > "$BASE/alerts.env"
  umask 022
fi

echo "-- starting Vaultwarden (newest release)"
"$BASE/bin/update.sh" || true
if ! curl -fsS -m 5 http://127.0.0.1:8080/alive >/dev/null; then
  echo "!! Vaultwarden did not start – see $BASE/state/update.log"; exit 1
fi

echo "-- HTTPS through Tailscale (if it asks, enable HTTPS certificates with the link it shows)"
tailscale serve --bg --https=443 http://127.0.0.1:8080
systemctl enable --now vault-update.timer vault-backup.timer vault-watch.timer >/dev/null 2>&1
[ -n "$(ls "$BASE"/backups 2>/dev/null)" ] || "$BASE/bin/backup.sh" | tail -n1

echo
echo "== Done. The vault: $DOMAIN"
echo "   (Tailscale must be on – phone, laptop – to reach it.)"
echo "   Next: create the two accounts at $DOMAIN, then:  sudo vault-signups off"
echo "   Updates every 6 h (with backup + rollback), backups every night 03:15, alerts to Home Assistant."
exit 0
}
