# Honest statistics (review top four) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** The Statistics page tells the truth: a like-for-like "same kind of car" price line, week-vs-week tile change, no misleading zoom fills, n on figures, median time on FINN.

**Architecture:** A new pure function computes the same-car index from the Finder's expected prices (generalised to listings for sale at any time in the period); `MarketDB.View` puts it and week medians into `SweepView`; `charts2.go` / `market_paint.go` show them. Drawing changes are confined to `lineForm`, `barForm` and `slotTip`.

**Tech Stack:** Go 1.24, pure Win32/GDI+ (`//go:build windows` for drawing), tests with `go test ./...`, Windows test machine on `next`.

**Spec:** `docs/superpowers/specs/2026-12-21-honest-statistics-design.md` (rules: `docs/STATISTICS-GUIDE.md`)

## Global Constraints

- Tile sub-line: "−3 % since the first week" / "about unchanged".
- Chart title "Price of the same kind of car"; note names the reference car, e.g. "adjusted to a 2016 with 140 000 km · asking prices".
- Conclusion: "→ the same kind of car: −2 % in 30 days (about 1 200 cars)"; inside the wobble: "→ the same kind of car: about unchanged in 30 days (about 1 200 cars)".
- n rules: fewer than 5 → no value ("too few"); 5–19 → faded bar; 20+ → normal. Hover: "median of 41".
- Days with fewer than 5 listings are left out of the same-car line.
- "About unchanged" when |change| < max(1.5 %, half the middle-half spread of the period's daily index values).
- Weeks are the first and last 7 days of the period (by sample day).
- No Windows-only code in the index maths (engine and tests build on Linux).

## Review Focus

1. A selection with no family of 8+ listings (rare model, boats with few) → no same-car line; chart falls back to the raw median titled "Median asking price" with note "of what is listed – the mix of cars changes". (Task 1 test `TestSameCarTooFew`; Task 3 fallback.)
2. Period shorter than 14 days (7-day "Last 7 days") → first and last week overlap: compare first and last 3 days instead (min(7, len/2)). (Task 1 test `TestSameCarShortPeriod`.)
3. Prices that only changed mix (more old cars listed late) must show "about unchanged". (Task 1 test `TestSameCarIgnoresMix` — the core promise.)
4. Compare mode with 3 groups, one too small → that group falls back alone; others keep their adjusted line. (Task 3 handles per series.)
5. Listings with no km (boats) → km taken as the family mean, as `expectedPrices` already does. (Covered by reusing the model.)

---

### Task 1: Same-car index (maths)

**Files:**
- Modify: `finder.go` (generalise the model)
- Create: `samecar.go`
- Test: `samecar_test.go`

**Interfaces:**
- Produces:
  - `func expectedFor(ma *marketAnalysis, include func(r *MarketRec, in *recInfo) bool) map[*MarketRec]float64` — body of today's `expectedPrices` with its `r.Gone == 0` condition replaced by `include`; `expectedPrices(ma)` becomes `expectedFor(ma, func(r, in) bool { return r.Gone == 0 })` (behaviour unchanged; `TestFinder`, `TestFinderOldCarsNotCheap` must still pass).
  - `type SameCar struct { Vals []float64; N []int; RefYear, RefKm int; RefPrice float64; Change float64; Steady bool; Cars int }` — Vals in kroner per sample day (NaN = fewer than 5), N listings per day, Change = last week ÷ first week − 1, Steady = inside the wobble, Cars = distinct listings used.
  - `func sameCarIndex(recs []*MarketRec, exp map[*MarketRec]float64, pts []int) SameCar` — `recs` are the selection's listings (filter already applied); a listing counts on day d if `r.priceAt(d) > 0` and `exp[r] > 0`.
  - `func weekChange(vals []float64) (change float64, steady bool, ok bool)` — first vs last min(7, len/2) non-NaN values, pooled median; shared by the tile (Task 2).

- [ ] **Step 1: Write the failing tests** in `samecar_test.go`, building records directly (`MarketRec` with `Hist`, `Year`, `Km`, `Price`) and an `exp` map:
  - `TestSameCarIgnoresMix`: 40 cars, each priced exactly `exp`; in the last week 20 extra old cheap cars appear, also priced at `exp`. Assert `Steady == true`, `|Change| < 0.005`, while the raw median of prices falls more than 5 %.
  - `TestSameCarFalls`: 40 cars whose prices drop 4 % in the last week (Hist entries). Assert `Change` within −0.04 ± 0.005 and `Steady == false`.
  - `TestSameCarTooFew`: 3 listings per day → all `Vals` NaN, `Cars == 0`.
  - `TestSameCarShortPeriod`: 7 sample days, 2 % drop on day 7 → `weekChange` compares 3 vs 3 days, `ok == true`.
  - `RefYear`/`RefKm` = medians of the listings for sale on the last day; `RefPrice` = median `exp` of those; `Vals[i] = RefPrice × median(price/exp on day i)`.
- [ ] **Step 2:** `go test -run TestSameCar .` → FAIL (undefined: sameCarIndex).
- [ ] **Step 3:** Implement `expectedFor`, `sameCarIndex`, `weekChange` in `finder.go` / `samecar.go`. Steady rule: `|change| < max(0.015, (P75−P25)/2 / median)` of the non-NaN daily Vals.
- [ ] **Step 4:** `go test ./...` → PASS (incl. finder tests).
- [ ] **Step 5:** Commit `samecar.go samecar_test.go finder.go` – "Same-car price index from the Finder's expected prices".

### Task 2: View carries the index, week medians, n and median days

**Files:**
- Modify: `sweep.go` (`SweepView`, `MarketDB.View`), `stats.go` (`StatsView`, `buildStats`), `kdb.go` (summary days)
- Test: `sweep_test.go`

**Interfaces:**
- Consumes: `expectedFor`, `sameCarIndex`, `weekChange` (Task 1).
- Produces on `SweepView`: `Same SameCar`; on `StatsView`: `MedianDays float64` (replaces `AvgDays`), `MedianN []int` (listings per sample day for the raw median), `WeekChange float64`, `WeekSteady, WeekOK bool` (raw median, first vs last week). Also `KmBandN []int`, `AgeN []int` (counts behind `KmBands`, `KeptByAge`). `YearPoint.Count` already exists.
- `View` builds `exp := expectedFor(ma, include)` with include = passes the filter and (`r.Gone == 0` or gone within the period), then `v.Same = sameCarIndex(selected, exp, pts)` for vehicle DBs.
- `kdb.go` `DaySummary.AvgDays` and `stats.go`: compute the **median** (keep the JSON name `avgDays`, comment "median despite the name, kept for saved summaries").

- [ ] **Step 1:** Extend `sweep_test.go`: `TestViewSameCar` on the existing sample DB helper asserts `len(v.Same.Vals) == len(v.Days)`, `v.Same.Cars > 0`, `v.MedianDays` equals the median of `v.DaysOnMkt`, `len(v.MedianN) == len(v.Days)`.
- [ ] **Step 2:** `go test -run TestViewSameCar .` → FAIL.
- [ ] **Step 3:** Implement; remove `AvgDays` from `StatsView` and fix callers (`market_paint.go` tile in Task 3).
- [ ] **Step 4:** `go test ./... && GOOS=windows go vet .` → PASS.
- [ ] **Step 5:** Commit – "View: same-car index, week change, counts, median days".

### Task 3: Show it (Windows)

**Files:**
- Modify: `charts2.go` (`dataset`, `dsSeries`, "median"/"active"/"year"/"kept"/"kmband" sets, `insight`, `lineForm`, `barForm`, `slotTip`), `market_paint.go` (tiles)
- Test: `uitest_windows.go` (capture + check), `charts_test`-free: logic tested via Task 1–2

**Interfaces:**
- `dsSeries` gains `N []int` (nil = unknown). `dataset` gains `FromZero bool`.
- `slotTip`: when `s.N` has a value, append `" · median of N"` for `ds.Money`, `" · N listings"` otherwise; N < 5 → "too few".
- `barForm`: bar alpha 230 → 110 when 5 ≤ N < 20; N < 5 → not drawn (value treated as NaN).
- `lineForm`: axis `d.axis(lo, hi, ds.FromZero)`; area fill only when single series **and** `ax.lo <= 0`. "active" sets `FromZero = true`.
- "median" set: per series, if `Same.Cars > 0` use `Same.Vals`/`Same.N`, title "Price of the same kind of car", note "adjusted to a %d with %s km · asking prices"; else raw `Median`/`MedianN`, title "Median asking price", note "of what is listed – the mix of cars changes". Insight per Global Constraints wording (with group name prefix in compare mode).
- Tile "Median asking price": sub-line from `WeekChange` ("−3 % since the first week" / "about unchanged"); "Time on FINN" uses `MedianDays`, sub-line "median of N that went".
- "year" N from `YearPoint.Count`, "kept" from `AgeN`, "kmband" from `KmBandN`.

- [ ] **Step 1:** Add to the walkthrough after "stats shard:car": check `a.canvas` dataset "median" title is "Price of the same kind of car" (via `chartDataset(a, "median")`) else `uiNote("ERROR: …")` + `caughtErrors.Add(1)`; capture `statistics-samecar`.
- [ ] **Step 2:** Implement; `GOOS=windows go vet .` clean; `go test ./...` PASS.
- [ ] **Step 3:** Push to `next`; Windows test passes with 0 caught errors; look at `statistics-samecar`, `statistics-9-charts`, `compare-forms` in light and dark: no fill under zoomed lines, faded small bars, insight wording, no overlaps.
- [ ] **Step 4:** Commit – "Statistics: same kind of car, week change, n, no zoomed fills, median days".

### Task 4: Release

- [ ] `./build.sh 1.24.0 "<notes>"`, `KJ_PKG=dist/Kuppjeger-1.24.0.kjup go test -run TestOpenBuiltPackage .` → ok.
- [ ] Update `docs/STATISTICS-GUIDE.md` Part 3: mark points 1–4 done.
- [ ] Ask Kristian before publishing to `main`.
