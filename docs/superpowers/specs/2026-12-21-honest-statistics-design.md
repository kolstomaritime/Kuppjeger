# Honest statistics – the review's top four (design, 21 Dec 2026)

**Why:** Kristian wants to trust what the Statistics page says ("are V70s getting cheaper?") without
wondering whether it is just a different mix of cars for sale. Rules: `docs/STATISTICS-GUIDE.md`.

**Goals**
1. Price, both answers (his choice C):
   - Tile "Median asking price": typical asking price of what is for sale now; its sub-line compares
     this week's median with the first week's of the period ("−3 % since the first week"), "about
     unchanged" inside the normal week-to-week wobble.
   - Price chart line becomes "Price of the same kind of car": every listing adjusted to one
     reference car (the selection's typical model year and km, stated: "a 2016 with 140 000 km").
     Conclusion line: "→ the same kind of car: −2 % in 30 days (about 1 200 cars)". In compare mode
     each group gets its own adjusted line.
2. Zoomed lines get no area fill; count lines (listings for sale) start at 0.
3. n everywhere it matters: hover box shows "median of 41"; bars on fewer than 20 are faded,
   fewer than 5 show "too few".
4. "Time on FINN" = median days of listings that went in the period.

**Non-goals:** the other eight review points; inflation adjustment; using sold/withdrawn outcomes.
**Anti-goals:** a line that jumps because few cars were seen that week; a "−x %" that is noise.

**Approaches**
- *Chosen (Claude's call – Kristian left the how):* expected price per listing from the Finder's
  model (`expectedPrices`: per model family, per model year from ±2 neighbours, km-adjusted);
  weekly median of price ÷ expected, turned into kroner for the reference car.
  Works for a model, a make or all cars; reuses tested code.
- Rejected: a separate fit per model per week (too few cars per week for most models).
- Rejected: following price cuts on the same ad only (misses new listings).

**Left to the builder:** how weeks are cut (7-day buckets ending today); the wobble threshold
(change smaller than the spread of the weekly values → "about unchanged"); weeks with fewer than 5
listings left out of the line; where n is stored per bar.
