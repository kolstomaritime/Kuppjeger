# Statistics and how to show them – Markedsloggen's guide

Read this before you add or change a figure, chart, conclusion line or tool in Markedsloggen
(Windows program, engine API, phone app). Kristian has no training in statistics but enjoys it,
thinks in text and finds it hard to picture things in his head: every figure must be **right**,
**say how sure it is**, and be **shown so it can be read at a glance** – with the plain-words
conclusion next to it.

Part 1 is how to work the numbers out, part 2 how to show them, part 3 what the program does
today against these rules (review of 21 Dec 2026, version 1.23.0), with what to fix first.

---

## Part 1 – Working the numbers out

### 1. Asking price is not sale price
FINN shows what sellers *ask*. Call it "asking price" everywhere. A sale price is an estimate
(`valuation.go`: last asking price of listings that went × the market's ratio) and is always
labelled "likely sale price" with what it rests on. A listing that went is **not** a sale:
`outcome.go` tells sold / withdrawn / unregistered apart for cars and MC – use it, and say
"sold or removed" where it isn't known.

### 2. Medians, not averages, for prices, km and days
Prices, km and time on FINN are skewed (a few very dear cars, a few ads that sit for months).
The average follows the tail; the median is the typical listing. Use the median by default,
the middle half (25–75 %) for spread. Averages only where a total matters (e.g. "kroner for sale").

### 3. Say how many it rests on – and don't claim from too few
Every figure has an *n*. Show it (tile footnote, tooltip, "median of 34 that went").
Rules of thumb for medians of prices:
- n < 5: don't show a value ("too few").
- n 5–19: show it, faded or marked "few".
- n ≥ 20: show it normally.
For a change between two figures, both sides need their n. A median of 5 can move 10 % by chance.

### 4. Like with like (the mix trap) – the most important rule
"Median asking price for Cars fell 7 %" can be entirely because more *old* cars were listed this
week, not because any car got cheaper. Whenever a price is compared over time or between groups,
ask: *did the mix change?* (model year, km, make, type, dealer/private, fuel).
- Within one model: compare like with like – adjust each listing to the same year and km with
  the model fit (`fit3` in `valuation.go`), then take the median of the adjusted prices.
- For the whole market: an index of adjusted prices (same idea, per model family, weighted by
  how many there are), not the raw median.
- If a raw median is shown over time, say so: "median of what is listed – the mix changes".

### 5. A change needs more than two points
"−7 % in the period" from the first and the last day of a noisy daily series is mostly noise.
Compare the first and last **week** (median of each), or the slope of a fitted line, and only
call it a change when it is bigger than the day-to-day wobble; otherwise "about unchanged".
Show daily series with a 7-day rolling median when the dots jump about.

### 6. Kroner lose value
Over months, a price change includes inflation. The engine has SSB's consumer price index
(`openstats.json`, also copied to the PC). For anything spanning more than about 6 months, offer
"in today's kroner" and say which is shown.

### 7. Where the data is biased, say so
- Cars that sell fast are under-counted between scans (a listing up for 6 hours may be missed).
- Dealers and private sellers price differently: split or filter, don't mix silently.
- Leasing, new cars, "wanted" and rentals are not used-car prices: leave them out (done today).
- Duplicates (the same car re-listed) inflate counts: one car = one plate where a plate is known.

### 8. Fits: say what the line means, and where it stops
A trend line ("falls about 4 000 kr per 10 000 km") is a summary, not a law. Fit within the range
the data covers, never extend it past the ends, trim outliers (MAD, as `fit3` does), and say the
range ("for 2010–2020 cars with 50–250k km").

### 9. Ranges, not just points
For a valuation or any "what is it worth": a likely range (e.g. the middle half of comparable
listings after adjustment) beside the single figure, and the number of comparables.

---

## Part 2 – Showing it

### The form follows the question
| The reader wants to… | Show | Not |
|---|---|---|
| know one number | a **tile**: value, what it is, n, change | a one-bar chart |
| see change over time | **line** (thin, 2 px); area only if the axis starts at 0 | bars per day for 30+ days |
| compare amounts between groups | **bars**, starting at 0, ranked unless the order means something (years, km bands) | pie / donut |
| see how a whole splits | **one horizontal bar in parts** (≤ 6 parts, rest = "Other"), or ranked bars | pie, several pies side by side |
| compare splits of several groups | **stacked horizontal bars**, one per group, same order of parts | a pie per group |
| see how two numbers go together | **dots** with a trend line; many dots → smaller, see-through, or a **heat map** | 2 500 solid dots |
| see a spread | **range bars** (middle half + median), or a histogram | an average alone |
| find the best buys | a **ranked list** with a bar showing how far under the expected price | a chart only |

### Axes
- **Bars always start at 0** (their length is the value). Lines may zoom in on the range, but
  then **no area fill** under them – an area says "this much from zero".
- Never two y-axes on one chart. Two measures → two charts, or both indexed (= 100 at the start).
- 3–5 axis labels, short ("200k", "'16", "50k km"), never overlapping – drop every other one.
- Same unit everywhere: kr, km, years, days; "k" for thousands in charts, full kroner in tiles.

### Colour
- **One series = one colour.** All single-series charts on a page use the same blue. Different
  colours per chart suggest a meaning that isn't there.
- Compared groups (Compare chips) keep their colour on every chart – colour follows the group,
  never its position. The program's compare palette (blue, orange, green, purple, brown, pink,
  olive, grey) passes the colour-blindness check (validator, light and dark); grey only for "Other".
- **Emphasis:** when one thing is the point (the user's car, the best buy, the chosen model),
  colour it and grey the rest.
- Green/red only for good/bad (under/over expected price), and always with a sign or word too.
- Dark mode: lighter steps of the same colours, checked against the dark background.

### Words
- Every chart: a title that says what it shows ("Median asking price"), a line under it with what
  it is based on ("used cars for sale, private sellers, 3 or more per year"), and – where there is
  one – **the conclusion in plain words** in the accent line ("→ falls about 4 000 kr per 10 000 km").
- Numbers on bars only where few (≤ ~8) and they fit; otherwise the axis and the hover box carry them.
- Say "too few to say" rather than draw a shaky figure.

### Interaction
- Hover shows the exact value **and n**. A table view for every chart (exists: chart window → Table).
- One filter row above all charts (exists). Saved views and the dashboard keep the user's layout.

---

## Part 3 – Review of Markedsloggen 1.23.0 (21 Dec 2026)

What is already good: tiles for headline numbers; conclusion lines in plain words; bars from 0;
medians for prices; "3 or more per year" thresholds; table view per chart; compare colours that
follow the group and pass the colour-blindness check; one filter row; fits with outlier trimming.

To fix, most important first (1–4 done in 1.24.0, 21 Dec 2026):

1. **✅ Mix trap in "Median asking price … −7 % in the period"** (tile and chart, `charts2.go`
   `MedianStart/MedianNow`, `market_paint.go`). It compares the first and last day's raw median of
   whatever was listed. → Compare first vs last week, and for a make/model use year- and
   km-adjusted prices; say "about unchanged" inside the noise. Same for compare chips.
2. **✅ Area fill under zoomed line charts** ("Listings for sale" 634–685 looks like a big rise).
   → No fill when the axis doesn't start at 0 (or start it at 0 for counts).
3. **✅ n not shown** for medians per model year, value kept by age, price spread, the value tool's
   comparables in charts. → n in the hover box; fade bars with n < 20; hide n < 5.
4. **✅ "Time on FINN" is an average** (`stats.go`, `kdb.go` `AvgDays`). → Median days, and say
   "of listings that went".
5. **Single-series charts in different colours** (purple price spread, green model years, purple
   value kept, purple dots). → All slot 1 blue; colour only when it means something.
6. **Pies for splits** ("Checked against Statens vegvesen" with 6 parts, "Who is selling" as three
   pies when comparing). → One bar in parts with a legend; stacked horizontal bars when comparing.
7. **Numbers on every bar** in price spread / value kept (9 labels). → Label the ends and the
   extreme; hover for the rest.
8. **Overplotted dot charts** (2 500 dots). → Smaller, see-through dots, or switch to the heat map
   (exists as "Price map") above ~800 dots.
9. **Axis labels collide** ("199k km265k km"). → Fewer ticks; drop a label that would overlap.
10. **Noisy daily lines** in compare mode. → 7-day rolling median option, on by default with ≥ 3 lines.
11. **Sold vs withdrawn** is known on the server (`*.outcome.jsonl`, now copied to the PC) but the
    Windows program doesn't use it. → "Last price before gone" from sold cars only, with n.
12. **Kroner over time** – CPI is on the PC now (`openstats.json`): offer "in today's kroner" for the
    12-month period.
