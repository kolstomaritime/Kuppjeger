# Kuppjeger build kit

Source for Kuppjeger, a native Windows desktop program (Go, pure Win32 via syscall, no third-party modules)
that watches FINN.no searches and flags good buys, price cuts and sold listings.

- Build: `./build.sh <version> "notes"` (needs Go 1.22+ and Python 3) -> `dist/Kuppjeger.exe` + signed `dist/Kuppjeger-<version>.kjup`.
- **Always ship updates as the signed .kjup** from build.sh, and bump the version every time.
- Publishing: GitHub repo `kolstomaritime/Kuppjeger`. Run `./publish.sh <version> <repo-clone>`, then commit and push.
  That writes `updates/latest.json` + the .kjup (Kuppjeger checks it hourly) and `download/Kuppjeger.exe` (for fresh installs).
  Claude sessions cannot create GitHub releases, so releases are not used. Kuppjeger also installs a .kjup saved to
  the user's Downloads folder, which works as a backup route.
- `keys/kuppjeger-signing.key` is the private signing key. The matching public key is `trustedPublicKey` in update.go.
  Never print, commit or upload the key.
- Saved data format: bump `currentDataVersion` in store.go and add a step to `migrate()` whenever the JSON format changes,
  so every update keeps the user's searches and history.
- Tests: `go test ./...` (logic, migration, update signing). The GUI files are `//go:build windows`.
- FINN parsing: search pages embed results as JSON (plain or base64) in `<script type="application/json">`; `finn.go` finds the
  object with `docs` + `metadata`. Paging uses `page=N`, newest-first sort is `sort=PUBLISHED_DESC`.
- **Preview before publishing big changes**: copy `dist/Kuppjeger.exe` as `Kuppjeger-<version>-preview.exe` into the user's
  Downloads. A file name containing "preview" runs as a separate test copy (own window class and mutex, data copied to
  `Documents\Kuppjeger-preview`, no updates, no emails, no install). The GUI cannot be run in Claude's workspace (Wine fails),
  so previews are how the window gets checked.
- Dark mode: push buttons and combo boxes are owner-drawn in dark mode (darktext.go), list headers are coloured via a
  subclass; keep new controls going through `App.ctl` / `Builder.ctl` so they get themed.
- **Windows test machine**: `.github/workflows/windows-test.yml` runs on every push to `main` or `next` (GitHub Actions,
  windows-latest): unit tests, build, then `Kuppjeger.exe --ui-test <dir>` and `--databuilder --ui-test <dir>`, which seed
  sample data, walk every screen in light and dark mode and save PNGs + report.txt + crash.log. Results land in the
  `ci-results` branch under `<branch>/`. Read them with `git fetch origin ci-results` (and `gh api repos/.../actions/runs`
  for status). Process: push a new version to `next` → check results → only then publish to `main` (which is where
  installed copies take updates from). Never publish without a clean run.
- Data Builder = the same exe with `--databuilder` (or "databuilder" in the file name). Database in `C:\KuppjegerData`
  (kdb.go), one shard file per category; Kuppjeger reads vehicle shards for typical prices (engine.indexLoop).
