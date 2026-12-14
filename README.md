# Kuppjeger – FINN bargain tracker for Windows

Kuppjeger watches your FINN.no searches (Torget, boats, cars, MC) and alerts you to good buys:
listings priced well under similar ones, and listings whose price has been cut. It runs in the
Windows tray, keeps all data as plain files in `Documents\Kuppjeger`, and updates itself.

## Install
Download [`download/Kuppjeger.exe`](download/Kuppjeger.exe), run it and answer **Yes** to install.

## Updates
The newest signed update is in [`updates/`](updates/) (`latest.json` names the file). Kuppjeger checks it
every hour and installs newer versions automatically. Only files signed with Kuppjeger's private key are
accepted; the key is not stored in this repository.

## Building
`./build.sh <version> "notes"` (Go 1.22+ and Python 3). See `README - for Claude.md` for maintainer notes.
