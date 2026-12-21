#!/usr/bin/env bash
# Backup of the vault (nightly 03:15, and before every update):
#   /opt/vault/backups/vault-YYYY-MM-DD-HHMM[-note].tgz
# The database is copied with SQLite's own backup (consistent while it runs)
# and checked; then the keys, attachments and settings. The passwords inside
# are encrypted by the apps – the archive is still kept private (600).
# Kept: the 14 newest nightly ones and the 3 newest from before updates.
#
#   backup.sh [note]
set -euo pipefail

BASE="${VAULT_BASE:-/opt/vault}"
DATA="$BASE/data"
BK="$BASE/backups"
LOG="$BASE/state/backup.log"
note="${1:-}"
mkdir -p "$BK" "$BASE/state"
chmod 700 "$BK"
log() { printf '%s  %s\n' "$(date '+%F %T')" "$*" | tee -a "$LOG"; }

exec 8>"$BASE/state/backup.lock"
flock -w 120 8 || { log "Backup FAILED: another backup is running"; exit 1; }

[ -f "$DATA/db.sqlite3" ] || { log "Backup FAILED: no database in $DATA"; exit 1; }

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir "$tmp/vault"
if ! sqlite3 "$DATA/db.sqlite3" ".timeout 20000" ".backup '$tmp/vault/db.sqlite3'"; then
  log "Backup FAILED: could not copy the database"
  exit 1
fi
if [ "$(sqlite3 "$tmp/vault/db.sqlite3" 'PRAGMA integrity_check;')" != "ok" ]; then
  log "Backup FAILED: the copied database is damaged"
  exit 1
fi
for f in rsa_key.pem rsa_key.pub.pem rsa_key.der rsa_key.pub.der config.json; do
  if [ -e "$DATA/$f" ]; then cp -a "$DATA/$f" "$tmp/vault/"; fi
done
for d in attachments sends; do
  if [ -d "$DATA/$d" ]; then cp -a "$DATA/$d" "$tmp/vault/"; fi
done

stamp=$(date +%F-%H%M)
name="vault-$stamp${note:+-$note}.tgz"
umask 077
tar -czf "$BK/.$name.part" -C "$tmp" vault
gzip -t "$BK/.$name.part"
mv -f "$BK/.$name.part" "$BK/$name"
users=$(sqlite3 "$tmp/vault/db.sqlite3" 'SELECT count(*) FROM users;' 2>/dev/null || echo "?")
items=$(sqlite3 "$tmp/vault/db.sqlite3" 'SELECT count(*) FROM ciphers;' 2>/dev/null || echo "?")
log "Backup OK: $name ($(du -h "$BK/$name" | cut -f1), $users users, $items items)"

# a copy for fetching to the laptop (get-backup.ps1): the newest 3, readable only by the owner
owner=$(cat "$BASE/copy-owner" 2>/dev/null || true)
if [ -n "$owner" ] && id "$owner" >/dev/null 2>&1; then
  home=$(getent passwd "$owner" | cut -d: -f6)
  mkdir -p "$home/vault-backups"
  install -m 600 -o "$owner" "$BK/$name" "$home/vault-backups/$name"
  chown "$owner:" "$home/vault-backups" && chmod 700 "$home/vault-backups"
  ls -1t "$home"/vault-backups/vault-*.tgz | tail -n +4 | xargs -r rm -f || true
fi

# keep 14 nightly + 3 from before updates (newest first)
nightly=0; pre=0
while IFS= read -r f; do
  case "$f" in
    *-pre-*) pre=$((pre + 1)); if [ "$pre" -gt 3 ]; then rm -f "$f"; fi ;;
    *) nightly=$((nightly + 1)); if [ "$nightly" -gt 14 ]; then rm -f "$f"; fi ;;
  esac
done < <(ls -1t "$BK"/vault-*.tgz 2>/dev/null || true)
exit 0
