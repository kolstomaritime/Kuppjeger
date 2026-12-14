#!/bin/sh
# Copies a built version into a clone of the GitHub repository:
#   ./publish.sh 1.0.1 /path/to/repo-clone
# Then commit and push the clone. Kuppjeger reads updates/latest.json every hour.
set -e
VER="$1"; REPO="$2"
[ -f "dist/Kuppjeger-$VER.kjup" ] || { echo "build $VER first"; exit 1; }
mkdir -p "$REPO/updates" "$REPO/download"
rm -f "$REPO"/updates/*.kjup
cp "dist/Kuppjeger-$VER.kjup" "$REPO/updates/"
printf '{\n  "version": "%s",\n  "file": "Kuppjeger-%s.kjup"\n}\n' "$VER" "$VER" > "$REPO/updates/latest.json"
cp dist/Kuppjeger.exe "$REPO/download/Kuppjeger.exe"
echo "published $VER to $REPO"
