#!/usr/bin/env bash
# Installs the house sync on the engine VM (192.168.10.12). It keeps Home Assistant's house
# settings, dashboard and cards in step with github.com/kolstomaritime/house (private).
#
#   curl -fsSL https://raw.githubusercontent.com/kolstomaritime/Kuppjeger/main/deploy/house/install.sh -o house-install.sh
#   sudo bash house-install.sh
#
# Safe to run again: keeps keys, token and state.
set -euo pipefail
{
BASE=/opt/house
HA_IP=192.168.10.11
[ "$(id -u)" -eq 0 ] || { echo "Run it with sudo:  sudo bash $0"; exit 1; }
pause() { read -r -p "   Press Enter when done… " _ </dev/tty; }

echo "== House sync setup"
apt-get update -qq
DEBIAN_FRONTEND=noninteractive apt-get install -y -qq git python3 python3-websocket openssh-client >/dev/null
mkdir -p "$BASE"/{keys,state,ha-backups,bin}
chmod 700 "$BASE" "$BASE/keys"

[ -f "$BASE/keys/github_deploy" ] || ssh-keygen -q -t ed25519 -N "" -C "house-sync@engine" -f "$BASE/keys/github_deploy"
[ -f "$BASE/keys/ha_ed25519" ] || ssh-keygen -q -t ed25519 -N "" -C "house-sync@engine" -f "$BASE/keys/ha_ed25519"

if [ ! -d "$BASE/repo/.git" ]; then
  echo
  echo "1) GitHub: let this server read the house repository."
  echo "   github.com/kolstomaritime/house → Settings → Deploy keys → Add deploy key"
  echo "   Title: engine server   Key (copy the whole line below)   leave 'Allow write access' OFF → Add key"
  echo
  cat "$BASE/keys/github_deploy.pub"
  echo
  pause
  GIT_SSH_COMMAND="ssh -i $BASE/keys/github_deploy -o IdentitiesOnly=yes -o StrictHostKeyChecking=accept-new" \
    git clone -q git@github.com:kolstomaritime/house.git "$BASE/repo" || { echo "!! Could not read the repository – check the deploy key and run again."; exit 1; }
  echo "   ✓ repository reachable"
fi

ha_user=""
for u in root hassio; do
  if ssh -i "$BASE/keys/ha_ed25519" -o BatchMode=yes -o ConnectTimeout=8 -o StrictHostKeyChecking=accept-new \
       "$u@$HA_IP" 'ls /homeassistant/configuration.yaml /config/configuration.yaml' >/dev/null 2>&1; then ha_user=$u; break; fi
done
if [ -z "$ha_user" ]; then
  echo
  echo "2) Home Assistant: let this server put files in place."
  echo "   http://$HA_IP → Settings → Add-ons → Add-on store → Terminal & SSH → Install"
  echo "   Then its Configuration tab:"
  echo "     authorized_keys: add the line below          (keep it a list: - ssh-ed25519 …)"
  echo "     Network: put 22 in the port box               → Save, then Start on the Info tab"
  echo
  cat "$BASE/keys/ha_ed25519.pub"
  echo
  pause
  for u in root hassio; do
    if ssh -i "$BASE/keys/ha_ed25519" -o BatchMode=yes -o ConnectTimeout=8 -o StrictHostKeyChecking=accept-new \
         "$u@$HA_IP" 'ls /homeassistant/configuration.yaml /config/configuration.yaml' >/dev/null 2>&1; then ha_user=$u; break; fi
  done
  [ -n "$ha_user" ] || { echo "!! Could not log in to Home Assistant over SSH – check the add-on settings and run again."; exit 1; }
fi
echo "   ✓ Home Assistant reachable over SSH as $ha_user"

if ! grep -q '^HA_TOKEN=.' "$BASE/house.env" 2>/dev/null; then
  echo
  echo "3) Home Assistant: a key for this server."
  echo "   http://$HA_IP → your name (bottom left) → Security → Long-lived access tokens → Create token"
  echo "   Name: house-sync → OK → copy it. Paste it here (nothing shows while you paste) and press Enter:"
  read -r -s TOKEN </dev/tty
  echo
  code=$(curl -s -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $TOKEN" "http://$HA_IP/api/") || true
  [ "$code" = 200 ] || { echo "!! Home Assistant did not accept that token (HTTP $code) – run again."; exit 1; }
  umask 077
  cat > "$BASE/house.env" <<EOT
# House sync settings (private).
HA_URL=http://$HA_IP
HA_TOKEN=$TOKEN
HA_SSH=$ha_user@$HA_IP
HA_SSH_PORT=22
HA_SSH_KEY=$BASE/keys/ha_ed25519
HOUSE_REPO=$BASE/repo
EOT
  umask 022
  echo "   ✓ token works"
fi
sed -i "s/^HA_SSH=.*/HA_SSH=$ha_user@$HA_IP/" "$BASE/house.env"

# The runner: takes the newest house_sync.py from the repository (if it compiles), then runs it.
cat > "$BASE/bin/run.sh" <<'EOT'
#!/usr/bin/env bash
set -euo pipefail
B=/opt/house
export GIT_SSH_COMMAND="ssh -i $B/keys/github_deploy -o IdentitiesOnly=yes -o StrictHostKeyChecking=accept-new"
git -C $B/repo fetch -q origin main 2>/dev/null || true
if git -C $B/repo show origin/main:deploy/house_sync.py > $B/bin/house_sync.py.new 2>/dev/null \
   && python3 -m py_compile $B/bin/house_sync.py.new 2>/dev/null; then
  mv -f $B/bin/house_sync.py.new $B/bin/house_sync.py
else
  rm -f $B/bin/house_sync.py.new
fi
exec python3 $B/bin/house_sync.py "$@"
EOT
chmod 755 "$BASE/bin/run.sh"

cat > /etc/systemd/system/house-sync.service <<EOT
[Unit]
Description=House: put the configuration from GitHub into Home Assistant
After=network-online.target
[Service]
Type=oneshot
ExecStart=$BASE/bin/run.sh run
TimeoutStartSec=20min
EOT
cat > /etc/systemd/system/house-sync.timer <<EOT
[Unit]
Description=House: look for changes every 2 minutes
[Timer]
OnBootSec=3min
OnUnitInactiveSec=2min
[Install]
WantedBy=timers.target
EOT
cat > /etc/systemd/system/house-backup.service <<EOT
[Unit]
Description=House: copy the newest Home Assistant backup to this server
[Service]
Type=oneshot
ExecStart=$BASE/bin/run.sh backups
EOT
cat > /etc/systemd/system/house-backup.timer <<EOT
[Unit]
Description=House: copy Home Assistant's backup every night at 04:15
[Timer]
OnCalendar=*-*-* 04:15
Persistent=true
[Install]
WantedBy=timers.target
EOT
systemctl daemon-reload
systemctl enable --now house-backup.timer >/dev/null 2>&1

echo
echo "-- first sync (Home Assistant restarts once, about a minute)"
"$BASE/bin/run.sh" run || true
tail -n 12 "$BASE/state/sync.log" 2>/dev/null || true
systemctl enable --now house-sync.timer >/dev/null 2>&1
echo
if grep -q "is running" "$BASE/state/sync.log" 2>/dev/null; then
  echo "== Done. Open Home Assistant: 'Huset' is in the left-hand menu."
else
  echo "== Not finished – see the lines above (log: $BASE/state/sync.log). Running this again is safe."
fi
exit 0
}
