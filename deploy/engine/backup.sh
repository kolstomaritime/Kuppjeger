#!/usr/bin/env bash
# Nightly backup of the Markedsloggen market database (systemd timer
# markedsloggen-backup.timer, 03:30). The engine keeps running: its files are
# written whole (temp file + rename), and a half-written last line of a plate
# list is passed over when read – so a backup taken while it runs is sound.
#
#   /opt/markedsloggen/backups/markedsloggen-YYYY-MM-DD-HHMM.tgz
#   kept: the newest 7, plus the newest of each of the 4 weeks before them
#   every archive is read back and checked before it counts
set -euo pipefail

BASE="${MARKEDSLOGGEN_BASE:-/opt/markedsloggen}"
DATA="$BASE/data"
BK="$BASE/backups"
STATE="$BASE/state"
KEEP_DAILY="${MARKEDSLOGGEN_KEEP_DAILY:-7}"
KEEP_WEEKLY="${MARKEDSLOGGEN_KEEP_WEEKLY:-4}"

mkdir -p "$BK" "$STATE"
LOG="$STATE/backup.log"
log() { printf '%s  %s\n' "$(date '+%F %T')" "$*" | tee -a "$LOG"; }

exec 8>"$STATE/backup.lock"
flock -n 8 || { log "Backup FAILED: another backup is still running"; exit 1; }

if [ ! -f "$DATA/catalog.json" ]; then
  log "Backup FAILED: no database in $DATA"
  exit 1
fi

stamp=$(date +%F-%H%M)
final="$BK/markedsloggen-$stamp.tgz"
part="$BK/.markedsloggen-$stamp.tgz.part"
rm -f "$BK"/.markedsloggen-*.part

rc=0
tar --warning=no-file-changed --warning=no-file-removed \
    --exclude='*.tmp' --exclude='./engine-log.txt*' \
    -czf "$part" -C "$DATA" . || rc=$?
# 1 = a file changed while it was read (normal while collecting); 2+ = a real error
if [ "$rc" -gt 1 ]; then
  rm -f "$part"
  log "Backup FAILED: tar exit $rc"
  exit 1
fi

# check it: the archive reads back whole and holds the database
if ! gzip -t "$part" 2>/dev/null; then
  rm -f "$part"
  log "Backup FAILED: the archive does not read back"
  exit 1
fi
listing=$(tar -tzf "$part")
for need in ./catalog.json ./builder.json; do
  if ! grep -qx "$need" <<<"$listing"; then
    rm -f "$part"
    log "Backup FAILED: $need missing from the archive"
    exit 1
  fi
done
shards=$(grep -c '^\./shards/.*\.json\.gz$' <<<"$listing" || true)
mv -f "$part" "$final"
size=$(du -h "$final" | cut -f1)
log "Backup OK: $(basename "$final") ($size, $shards categories)"

# keep the newest KEEP_DAILY, then the newest of each week for KEEP_WEEKLY weeks
mapfile -t all < <(ls -1 "$BK"/markedsloggen-*.tgz 2>/dev/null | sort -r)
declare -A weeks=()
kept_weeks=0
i=0
for f in "${all[@]}"; do
  i=$((i + 1))
  if [ "$i" -le "$KEEP_DAILY" ]; then
    continue
  fi
  d=$(basename "$f" | sed -E 's/^markedsloggen-([0-9]{4}-[0-9]{2}-[0-9]{2}).*/\1/')
  w=$(date -d "$d" +%G-%V 2>/dev/null || echo "?")
  if [ -z "${weeks[$w]:-}" ] && [ "$kept_weeks" -lt "$KEEP_WEEKLY" ]; then
    weeks[$w]=1
    kept_weeks=$((kept_weeks + 1))
    continue
  fi
  rm -f "$f"
  log "  removed old backup $(basename "$f")"
done
