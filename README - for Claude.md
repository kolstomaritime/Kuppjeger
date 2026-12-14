# Kuppjeger build kit

Source for Kuppjeger, a native Windows desktop program (Go, pure Win32 via syscall, no third-party modules)
that watches FINN.no searches and flags good buys, price cuts and sold listings.

- Build: `./build.sh <version> "notes"` (needs Go 1.22+ and Python 3) -> `dist/Kuppjeger.exe` + signed `dist/Kuppjeger-<version>.kjup`.
- **Always ship updates as the signed .kjup** from build.sh. The installed program picks it up from the user's
  Downloads folder (or from GitHub releases if a repo is set) and replaces itself. Bump the version every time.
- `keys/kuppjeger-signing.key` is the private signing key. The matching public key is `trustedPublicKey` in update.go.
  Never print, commit or upload the key.
- Saved data format: bump `currentDataVersion` in store.go and add a step to `migrate()` whenever the JSON format changes,
  so every update keeps the user's searches and history.
- Tests: `go test ./...` (logic, migration, update signing). The GUI files are `//go:build windows`.
- FINN parsing: search pages embed results as JSON (plain or base64) in `<script type="application/json">`; `finn.go` finds the
  object with `docs` + `metadata`. Paging uses `page=N`, newest-first sort is `sort=PUBLISHED_DESC`.
