package main

import (
	"fmt"
	"math"
	"testing"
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
	ch, _, ok := weekChange(s.Vals)
	if !ok || math.Abs(ch-(-0.02)) > 0.004 {
		t.Fatalf("7 days: change %.4f ok %v", ch, ok)
	}
}

func TestSameCarWords(t *testing.T) {
	v := &SweepView{}
	for d := 1; d <= 30; d++ {
		v.Days = append(v.Days, fmt.Sprintf("2026-12-%02d", d))
	}
	v.Same = SameCar{Cars: 1234, Change: -0.021, ChangeOK: true}
	if got := sameCarWords(v); got != "−2 % in 30 days (about 1\u00a0200 cars)" {
		t.Fatalf("%q", got)
	}
	v.Same.Steady = true
	if got := sameCarWords(v); got != "about unchanged in 30 days (about 1\u00a0200 cars)" {
		t.Fatalf("%q", got)
	}
	v.Same = SameCar{Cars: 42, Change: 0.03, ChangeOK: true}
	if got := sameCarWords(v); got != "+3 % in 30 days (42 cars)" {
		t.Fatalf("%q", got)
	}
	if got := changeWords(-0.03, false, "since the first week"); got != "−3 % since the first week" {
		t.Fatalf("%q", got)
	}
}
