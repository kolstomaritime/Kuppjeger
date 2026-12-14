#!/bin/sh
# Builds Kuppjeger.exe and a signed update file.
#   ./build.sh 1.0.1 "What's new in this version"
# Needs Go and Python 3. The signing key is read from keys/kuppjeger-signing.key
# (never commit or share that file).
set -e
VER="$1"; NOTES="$2"
[ -n "$VER" ] || { echo "usage: ./build.sh <version> \"notes\""; exit 1; }
mkdir -p dist
KJ_ICON=dist/Kuppjeger.ico go test -run TestExportIcon . >/dev/null
PY=$(command -v python || command -v python3); "$PY" tools/winres/make_syso.py dist/Kuppjeger.ico "$VER" rsrc_windows_amd64.syso
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -H windowsgui -X main.appVersion=$VER" -o dist/Kuppjeger.exe .
if [ -f keys/kuppjeger-signing.key ]; then
  go run tools/sign/main.go -key keys/kuppjeger-signing.key -exe dist/Kuppjeger.exe -version "$VER" -notes "$NOTES" -out "dist/Kuppjeger-$VER.kjup"
fi
ls -la dist
