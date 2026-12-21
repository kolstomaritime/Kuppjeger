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
func sameCarIndex(recs []*MarketRec, exp map[*MarketRec]float64, pts []int) SameCar {
	s := SameCar{Vals: make([]float64, len(pts)), N: make([]int, len(pts))}
	used := map[*MarketRec]bool{}
	ratios := make([][]float64, len(pts))
	for _, r := range recs {
		e := exp[r]
		if e <= 0 {
			continue
		}
		for i, d := range pts {
			if p := r.priceAt(d); p > 0 {
				ratios[i] = append(ratios[i], p/e)
			}
		}
	}
	// the reference car: what is for sale on the last day
	var years, kms, exps []float64
	if len(pts) > 0 {
		last := pts[len(pts)-1]
		for _, r := range recs {
			if e := exp[r]; e > 0 && r.priceAt(last) > 0 {
				years = append(years, float64(r.Year))
				if r.Km > 0 {
					kms = append(kms, float64(r.Km))
				}
				exps = append(exps, e)
			}
		}
	}
	if len(exps) > 0 {
		s.RefYear, s.RefPrice = int(median(years)+0.5), median(exps)
		if len(kms) > 0 {
			s.RefKm = int(median(kms)/1000+0.5) * 1000
		}
	}
	for i := range pts {
		s.N[i] = len(ratios[i])
		if s.N[i] < sameCarMinN || s.RefPrice <= 0 {
			s.Vals[i] = math.NaN()
			continue
		}
		s.Vals[i] = s.RefPrice * median(ratios[i])
	}
	for _, r := range recs {
		if exp[r] <= 0 {
			continue
		}
		for i, d := range pts {
			if s.N[i] >= sameCarMinN && r.priceAt(d) > 0 {
				used[r] = true
				break
			}
		}
	}
	s.Cars = len(used)
	s.Change, s.Steady, s.ChangeOK = weekChange(s.Vals)
	return s
}

// weekChange compares the first and the last week of a daily series (the
// first and last 3 days of a shorter one), and says whether the change is
// inside the series' normal wobble.
func weekChange(vals []float64) (change float64, steady bool, ok bool) {
	var have []float64
	for _, v := range vals {
		if !math.IsNaN(v) && v > 0 {
			have = append(have, v)
		}
	}
	w := min(7, len(have)/2)
	if w < 1 {
		return 0, true, false
	}
	first, last := median(append([]float64(nil), have[:w]...)), median(append([]float64(nil), have[len(have)-w:]...))
	if first <= 0 {
		return 0, true, false
	}
	change = last/first - 1
	// the normal wobble from one day to the next (the spread of the whole
	// period would count a real change as wobble too)
	var steps []float64
	for i := 1; i < len(have); i++ {
		steps = append(steps, math.Abs(have[i]-have[i-1]))
	}
	wobble := 0.0
	if len(steps) > 0 {
		wobble = 1.5 * median(steps) / median(append([]float64(nil), have...))
	}
	return change, math.Abs(change) < math.Max(0.015, wobble), true
}

// changeWords says a change in plain words: "−3 %" or "about unchanged".
func changeWords(ch float64, steady bool, when string) string {
	if steady {
		return "about unchanged " + when
	}
	return strings.Replace(fmt.Sprintf("%+.0f %% %s", ch*100, when), "-", "−", 1) // a real minus sign
}

// periodDays is how many days the view covers.
func periodDays(v *SweepView) int {
	if len(v.Days) < 2 {
		return len(v.Days)
	}
	a, err1 := time.Parse(dayFmt, v.Days[0])
	b, err2 := time.Parse(dayFmt, v.Days[len(v.Days)-1])
	if err1 != nil || err2 != nil {
		return len(v.Days)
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
	return fmt.Sprintf("%s (%s%s cars)", changeWords(s.Change, s.Steady, fmt.Sprintf("in %d days", periodDays(v))), about, groupDigits(fmt.Sprint(cars), false))
}
