package main

import (
	"fmt"
	"math"
	"testing"
	"time"
)

// carsFor builds n listings for sale over days 1..days, each priced at its
// expected price times f(day).
func carsFor(n, days, year, km int, exp float64, f func(day int) float64) ([]*MarketRec, map[*MarketRec]float64) {
	ex := map[*MarketRec]float64{}
	var out []*MarketRec
	for i := 0; i < n; i++ {
		e := exp * (1 + 0.01*float64(i%9-4)) // a little spread between cars
		r := &MarketRec{ID: fmt.Sprintf("c%d-%d", year, i), Year: year, Km: km + 1000*i, First: 1}
		for d := 1; d <= days; d++ {
			r.Hist = append(r.Hist, [2]int64{int64(d), int64(e * f(d))})
		}
		r.Price = e * f(days)
		ex[r] = e
		out = append(out, r)
	}
	return out, ex
}

func days(n int) []int {
	var p []int
	for d := 1; d <= n; d++ {
		p = append(p, d)
	}
	return p
}

func TestSameCarIgnoresMix(t *testing.T) {
	same := func(int) float64 { return 1 }
	recs, exp := carsFor(40, 30, 2018, 80000, 300000, same)
	// in the last week 50 old, cheap cars come for sale – at their own fair price
	old, oexp := carsFor(50, 30, 2008, 250000, 60000, same)
	for _, r := range old {
		r.First = 24
		r.Hist = r.Hist[23:]
		recs = append(recs, r)
		exp[r] = oexp[r]
	}
	s := sameCarIndex(recs, exp, days(30))
	if !s.Steady || math.Abs(s.Change) > 0.005 {
		t.Fatalf("only the mix changed: change %.3f steady %v", s.Change, s.Steady)
	}
	raw := func(d int) float64 {
		var ps []float64
		for _, r := range recs {
			if p := r.priceAt(d); p > 0 {
				ps = append(ps, p)
			}
		}
		return median(ps)
	}
	if fall := raw(30)/raw(1) - 1; fall > -0.05 {
		t.Fatalf("test setup: the raw median should fall more than 5 %%, fell %.3f", fall)
	}
	if s.Cars != 90 || s.RefYear != 2008 {
		t.Fatalf("cars %d ref year %d", s.Cars, s.RefYear)
	}
}

func TestSameCarFalls(t *testing.T) {
	recs, exp := carsFor(40, 30, 2016, 140000, 200000, func(d int) float64 {
		if d >= 24 {
			return 0.96
		}
		return 1
	})
	s := sameCarIndex(recs, exp, days(30))
	if math.Abs(s.Change-(-0.04)) > 0.005 || s.Steady {
		t.Fatalf("a real 4 %% fall: change %.4f steady %v", s.Change, s.Steady)
	}
	if s.RefKm < 140000 || s.RefPrice <= 0 || len(s.Vals) != 30 || s.N[0] != 40 {
		t.Fatalf("ref %d km %.0f kr, %d vals, n %v", s.RefKm, s.RefPrice, len(s.Vals), s.N[:1])
	}
}

func TestSameCarTooFew(t *testing.T) {
	recs, exp := carsFor(3, 10, 2016, 100000, 200000, func(int) float64 { return 1 })
	s := sameCarIndex(recs, exp, days(10))
	for i, v := range s.Vals {
		if !math.IsNaN(v) {
			t.Fatalf("day %d: %v from 3 cars", i, v)
		}
	}
	if s.Cars != 0 {
		t.Fatalf("cars %d", s.Cars)
	}
}

func TestSameCarShortPeriod(t *testing.T) {
	recs, exp := carsFor(30, 7, 2016, 100000, 200000, func(d int) float64 {
		if d >= 5 {
			return 0.98
		}
		return 1
	})
	s := sameCarIndex(recs, exp, days(7))
	ch, _, ok := weekChange(s.Vals, 1)
	if !ok || math.Abs(ch-(-0.02)) > 0.004 {
		t.Fatalf("7 days: change %.4f ok %v", ch, ok)
	}
}

func TestSameCarWords(t *testing.T) {
	v := &SweepView{}
	for d := 1; d <= 30; d++ {
		v.Days = append(v.Days, fmt.Sprintf("2026-12-%02d", d))
	}
	full := make([]float64, 30)
	for i := range full {
		full[i] = 100
	}
	v.Same = SameCar{Cars: 1234, Change: -0.021, ChangeOK: true, Vals: full}
	if got := sameCarWords(v); got != "−2 % in 30 days (about 1\u00a0200 cars)" {
		t.Fatalf("%q", got)
	}
	v.Same.Steady = true
	if got := sameCarWords(v); got != "about unchanged in 30 days (about 1\u00a0200 cars)" {
		t.Fatalf("%q", got)
	}
	v.Same = SameCar{Cars: 42, Change: 0.03, ChangeOK: true, Vals: full}
	if got := sameCarWords(v); got != "+3 % in 30 days (42 cars)" {
		t.Fatalf("%q", got)
	}
	if got := changeWords(-0.03, false, "since the first week"); got != "−3 % since the first week" {
		t.Fatalf("%q", got)
	}
}

// review #1: a young database must not claim the whole chosen period
func TestSameCarWordsYoungData(t *testing.T) {
	v := &SweepView{}
	v.Same = SameCar{Cars: 40, Change: -0.05, ChangeOK: true}
	for d := 0; d < 90; d++ {
		v.Days = append(v.Days, time.Date(2026, 9, 23, 0, 0, 0, 0, time.UTC).AddDate(0, 0, d).Format(dayFmt))
		x := math.NaN()
		if d >= 79 {
			x = 100
		}
		v.Same.Vals = append(v.Same.Vals, x)
	}
	if got := sameCarWords(v); got != "−5 % in 11 days (40 cars)" {
		t.Fatalf("%q", got)
	}
}

// review #2: sampled series – a week is 7 days, and two samples say nothing
func TestWeekChangeSampled(t *testing.T) {
	if _, _, ok := weekChange([]float64{100, 95}, 7); ok {
		t.Fatal("two samples gave a verdict")
	}
	var vals []float64 // a year sampled weekly, 5 % lower for the last 10 weeks
	for i := 0; i < 52; i++ {
		x := 100.0
		if i >= 42 {
			x = 95
		}
		vals = append(vals, x)
	}
	ch, steady, ok := weekChange(vals, 7)
	if !ok || steady || math.Abs(ch-(-0.05)) > 0.001 {
		t.Fatalf("weekly samples: %.3f steady %v ok %v", ch, steady, ok)
	}
}

// review #5: nothing for sale on the last day → no same-car line
func TestSameCarNoneForSaleNow(t *testing.T) {
	recs, exp := carsFor(30, 10, 2016, 100000, 200000, func(int) float64 { return 1 })
	for _, r := range recs {
		r.Gone = 9
	}
	if s := sameCarIndex(recs, exp, days(10)); s.Cars != 0 {
		t.Fatalf("sold out, yet %d cars and ref %.0f", s.Cars, s.RefPrice)
	}
}

// review #4: a line must not jump to a value from fewer than 5 listings
func TestMaskFew(t *testing.T) {
	got := maskFew([]float64{100, 200, 300}, []int{3, 5, 40})
	if !math.IsNaN(got[0]) || got[1] != 200 || got[2] != 300 {
		t.Fatalf("%v", got)
	}
}
