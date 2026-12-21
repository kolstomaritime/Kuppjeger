package main

// The price of "the same kind of car" over time.
//
// The median asking price of everything for sale moves when the mix moves:
// a week with more old cars listed looks like falling prices although no car
// got cheaper. Here every listing is compared with what its own model, year
// and km are listed at (the Finder's expected price), so only real price
// changes move the line. The line is shown in kroner for a reference car:
// the typical model year and km of what is for sale at the end.

import (
	"fmt"
	"math"
	"strings"
	"time"
)

type SameCar struct {
	Vals     []float64 // kroner for the reference car per sample day (NaN = fewer than 5 listings)
	N        []int     // listings behind each value
	RefYear  int
	RefKm    int
	RefPrice float64 // what the reference car is listed at now
	Change   float64 // last week against the first week (−0.02 = 2 % cheaper)
	Steady   bool    // the change is inside the normal wobble
	ChangeOK bool
	Cars     int // different listings used
}

const sameCarMinN = 5

// sameCarIndex follows the median of price ÷ expected price per sample day.
// One pass over the listings: each one's price on every sample day is read
// once, walking its price history alongside the days.
func sameCarIndex(recs []*MarketRec, exp map[*MarketRec]float64, pts []int) SameCar {
	s := SameCar{Vals: make([]float64, len(pts)), N: make([]int, len(pts))}
	ratios := make([][]float64, len(pts))
	prices := make([]float64, len(pts))
	var years, kms, exps []float64
	used := make([]*MarketRec, 0, len(recs))
	for _, r := range recs {
		e := exp[r]
		if e <= 0 {
			continue
		}
		pricesOn(r, pts, prices)
		any := false
		for i, p := range prices {
			if p > 0 {
				ratios[i] = append(ratios[i], p/e)
				any = true
			}
		}
		if !any {
			continue
		}
		used = append(used, r)
		if len(pts) > 0 && prices[len(pts)-1] > 0 { // for sale on the last day: the reference car
			years = append(years, float64(r.Year))
			if r.Km > 0 {
				kms = append(kms, float64(r.Km))
			}
			exps = append(exps, e)
		}
	}
	if len(exps) > 0 {
		s.RefYear, s.RefPrice = int(median(years)+0.5), median(exps)
		if len(kms) > 0 {
			s.RefKm = int(median(kms)/1000+0.5) * 1000
		}
	}
	shown := false
	for i := range pts {
		s.N[i] = len(ratios[i])
		if s.N[i] < sameCarMinN || s.RefPrice <= 0 {
			s.Vals[i] = math.NaN()
			continue
		}
		s.Vals[i] = s.RefPrice * median(ratios[i])
		shown = true
	}
	if shown {
		for _, r := range used { // listings behind at least one value shown
			pricesOn(r, pts, prices)
			for i, p := range prices {
				if p > 0 && s.N[i] >= sameCarMinN {
					s.Cars++
					break
				}
			}
		}
	}
	step := 1
	if len(pts) > 1 {
		step = max(1, pts[1]-pts[0])
	}
	s.Change, s.Steady, s.ChangeOK = weekChange(s.Vals, step)
	return s
}

// pricesOn fills out with the listing's asking price on each day (0 = not for
// sale), walking the price history once.
func pricesOn(r *MarketRec, pts []int, out []float64) {
	h, p := 0, 0.0
	for i, d := range pts {
		for h < len(r.Hist) && int(r.Hist[h][0]) <= d {
			p = float64(r.Hist[h][1])
			h++
		}
		if d < r.First || (r.Gone != 0 && d >= r.Gone) {
			out[i] = 0
		} else {
			out[i] = p
		}
	}
}

// weekChange compares the first and the last week of a series sampled every
// step days (the first and last 3 samples of a short one), and says whether
// the change is inside the series' normal wobble. ok is false when there is
// too little to say anything.
func weekChange(vals []float64, step int) (change float64, steady bool, ok bool) {
	var have []float64
	for _, v := range vals {
		if !math.IsNaN(v) && v > 0 {
			have = append(have, v)
		}
	}
	if len(have) < 4 {
		return 0, true, false
	}
	w := min(max(1, int(7.0/float64(max(1, step))+0.5)), len(have)/2)
	first, last := median(have[:w]), median(have[len(have)-w:])
	if first <= 0 {
		return 0, true, false
	}
	change = last/first - 1
	// the normal wobble from one sample to the next (the spread of the whole
	// period would count a real change as wobble too)
	var steps []float64
	for i := 1; i < len(have); i++ {
		steps = append(steps, math.Abs(have[i]-have[i-1]))
	}
	wobble := 1.5 * median(steps) / median(have)
	return change, math.Abs(change) < math.Max(0.015, wobble), true
}

// changeWords says a change in plain words: "−3 %" or "about unchanged".
func changeWords(ch float64, steady bool, when string) string {
	if steady {
		return "about unchanged " + when
	}
	return strings.Replace(fmt.Sprintf("%+.0f %% %s", ch*100, when), "-", "−", 1) // a real minus sign
}

// shownDays is how many days the values actually cover: from the first to
// the last value there is (a young database covers less than the period).
func shownDays(v *SweepView, vals []float64) int {
	first, last := -1, -1
	for i, x := range vals {
		if !math.IsNaN(x) && x > 0 {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	if first < 0 || last >= len(v.Days) {
		return 0
	}
	a, err1 := time.Parse(dayFmt, v.Days[first])
	b, err2 := time.Parse(dayFmt, v.Days[last])
	if err1 != nil || err2 != nil {
		return last - first + 1
	}
	return int(b.Sub(a).Hours()/24+0.5) + 1
}

// sameCarWords: "−2 % in 30 days (about 1 200 cars)" ("" = no same-car line).
func sameCarWords(v *SweepView) string {
	s := v.Same
	if s.Cars == 0 || !s.ChangeOK {
		return ""
	}
	cars := s.Cars
	if cars >= 100 {
		cars = (cars + 50) / 100 * 100
	}
	about := "about "
	if s.Cars < 100 {
		about = ""
	}
	return fmt.Sprintf("%s (%s%s cars)", changeWords(s.Change, s.Steady, fmt.Sprintf("in %d days", shownDays(v, s.Vals))), about, groupDigits(fmt.Sprint(cars), false))
}

// maskFew leaves out values that rest on fewer than sameCarMinN listings.
func maskFew(vals []float64, n []int) []float64 {
	out := append([]float64(nil), vals...)
	for i := range out {
		if i < len(n) && n[i] < sameCarMinN {
			out[i] = math.NaN()
		}
	}
	return out
}
