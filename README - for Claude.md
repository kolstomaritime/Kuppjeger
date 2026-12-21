# Kuppjeger build kit

**Statistics and charts:** read `docs/STATISTICS-GUIDE.md` before adding or changing any figure, chart, conclusion
line or tool – how to work the numbers out, how to show them, and the review list of what to fix.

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
- **Headless engine (home server)**: on Linux this same code builds as the Markedsloggen engine (`main_engine.go`,
  `headless.go`): the Data Builder's collection only (FINN scans, ad pages, Statens vegvesen) into the KDB format,
  no Kuppjeger, no windows. Web port: `/health` and `/v1/status`. It runs in Docker on the Debian VM
  (`192.168.10.12`, data in `/opt/markedsloggen/data`, settings/API key in `/opt/markedsloggen/engine.env`).
  **Every push to `main` is deployed to the server automatically** within a few minutes by `deploy/engine/update.sh`
  (systemd timer, every 2 min): build + tests while the old version keeps collecting → SIGTERM (the engine stops
  collecting at a safe point; an unfinished scan carries on from its checkpoint) → new version → health check →
  automatic rollback if it doesn't answer. A version whose tests fail is never installed. So: push to `next`, check
  both CI runs (Windows test + Engine test), then `main`. Plan and server details: `docs/ENGINE-PLAN.md` in
  `kolstomaritime/markedsloggen-app`.
- `deploy/engine/test-update.sh` proves the update cycle with real containers (runs in the Engine test workflow;
  locally without Docker Hub: `MARKEDSLOGGEN_TEST_LOCAL=1`).
- **Server operations (Phase 1)**: `deploy/engine/backup.sh` (nightly 03:30 → `/opt/markedsloggen/backups`, 7 daily + 4
  weekly, each archive read back), `deploy/engine/watch.sh` (every 5 min → Home Assistant webhook in `engine.env` →
  phone: engine down, update refused/rolled back/installed, FINN backoff, vegvesen key refused, category not scanned
  for 48 h, disk < 10 GB, backup old/failed, daily report). The updater keeps `update.sh`, `backup.sh` and `watch.sh`
  in `/opt/markedsloggen/bin` current; new systemd units need `install.sh` again (safe to re-run). Categories to
  collect: `MARKEDSLOGGEN_CATEGORIES` in `engine.env`. Laptop copy of backups: `deploy/engine/get-backup.ps1`.
  Tested by `deploy/engine/test-ops.sh` (fake engine + fake Home Assistant) in the Engine test workflow.
- **App API (Phase 2)**: `appapi.go` — `/v1/app/status`, `/v1/app/prices`, `/v1/app/value` (plate via Statens vegvesen →
  `valueOf`). v1 fields are only ever added. Used by the Flutter app `kolstomaritime/markedsloggen-app`.
- **Sold or withdrawn (Phase 3)**: `outcome.go` — gone car/MC listings are looked up again 3/14/28 days after they
  went (register loop, only when no new plates wait, 5 000 lookups/day kept for new listings). New owner since the
  listing → sold (`OutDay` = new owner's date); unchanged at 28 days → withdrawn; not in the register twice →
  unregistered. Kept in `<category>.outcome.jsonl` (the plate cache always holds the newest answer, so it can't be
  compared against). `valueOf` leaves withdrawn/unregistered out of the likely sale price; the desktop program does
  not load outcomes yet.
- **Open statistics (Phase 5)**: `opendata.go` — SSB table 14700 (CPI, monthly, 2025=100; `VareTjenesteGrp=00`,
  `KpiIndMnd`), SSB 12578 (average km a year per passenger car by fuel and age; `Kjoretoytype=15`,
  `GjsnittKjorelengde`), OFV's monthly passenger-car owner changes read from its NTB newsroom release sentence
  ("registrert N eierskifter av personbiler i <måned>"). Stored in `<data>/openstats.json`; figures typed by hand
  in `<data>/ofv-owner-changes.json` win. Fetched when due (CPI/OFV daily, km weekly), failures keep old figures.
  Used by `/v1/app/market` (monthly median first asking price, nominal + today's kroner; FINN share = sold FINN
  cars by new-owner month / OFV owner changes) and by `/v1/app/value` (`normalKm`, `kmVsNormal`). If SSB replaces a
  table again (as 03013 → 14700 in 2026), change the table/codes in `opendata.go`.
- **Windows program as a viewer of the server (1.23.0)**: `remotefiles.go` — the engine shares its data files at
  `/v1/files` (list) and `/v1/files/<path>` (Range works). Only a whitelist is shared (`sharedPath`): catalog,
  summaries, shards (`.json.gz`, `.plates.json`, `.register.jsonl`, `.outcome.jsonl`), openstats, OFV figures —
  **never builder.json** (it holds the vegvesen key), unfinished passes or logs. The Windows program
  (`remote_windows.go`, Settings › Data source) with `Source: "server"` collects nothing (Loop, RegisterLoop and
  keep-awake stand still), fetches changed files every `FetchMins` into its own `C:\KuppjegerData` (`.jsonl` files
  only their new end), remembers them in `server-sync.json`, and shows the engine's `/v1/status` jobs in the
  Collect page's job rows. Its own builder.json (charts, dashboards, settings) is never touched, and in server
  mode `KDB.Save` doesn't write catalog.json. A copy that never chose a source is switched to the server
  (`192.168.10.12:8080`, reachable at home and over Tailscale) at its first start.
