package main

import (
	"fmt"
	"math"
	"math/rand"
	"testing"
	"time"
)

func TestValuation(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	db := &MarketDB{Path: "/mobility/search/car", Recs: map[string]*MarketRec{}}
	rng := rand.New(rand.NewSource(3))
	var docs []Doc
	add := func(id, make_, model string, base float64, n int) {
		for i := 0; i < n; i++ {
			year := 2017 + rng.Intn(7)
			km := 30000 + rng.Intn(150000)
			p := base * math.Pow(1.10, float64(year-2020)) * math.Exp(-0.03*float64(km-100000)/10000) * (1 + 0.04*rng.NormFloat64())
			docs = append(docs, Doc{ID: fmt.Sprintf("%s%d", id, i), Heading: make_ + " " + model, Make: make_, Model: model, Year: year, Mileage: km,
				Price: math.Round(p), DealerSegment: "Privat", Fuel: "Plug-in Bensin"})
		}
	}
	add("v", "Volvo", "V90", 400000, 120)
	add("b", "BMW", "530e", 430000, 60)
	add("a", "Audi", "A6", 380000, 40)
	db.merge(docs, len(docs), true, now, 1)
	today := dayNum(now)
	n := 0
	for _, r := range db.Recs {
		r.Body, r.HP, r.Sale = "Stasjonsvogn", 300, "used"
		if r.Make == "Volvo" && n < 30 { // 30 that went, their last price 7 % under the line
			r.Gone, r.Price = today-10, math.Round(r.Price*0.93)
			n++
		}
	}
	v := valueOf(db, ValueQuery{Make: "VOLVO", Model: "V90", Year: 2020, Km: 100000, Fuel: "Bensin + Elektrisitet"}, now)
	if v.Err != "" {
		t.Fatal(v.Err)
	}
	if math.Abs(v.Asking-400000)/400000 > 0.04 {
		t.Fatalf("asking %.0f, want about 400 000", v.Asking)
	}
	if math.Abs(v.PerYearPct-10) > 2.5 || math.Abs(v.Per10k/v.Asking+0.03) > 0.008 {
		t.Fatalf("slopes: %.1f %%/year, %.0f per 10 000 km", v.PerYearPct, v.Per10k)
	}
	if v.Lo >= v.Asking || v.Hi <= v.Asking || v.SaleN < 10 || math.Abs(v.Sale/v.Asking-0.93) > 0.03 {
		t.Fatalf("range %.0f–%.0f, sale %.0f from %d", v.Lo, v.Hi, v.Sale, v.SaleN)
	}
	if len(v.Comps) != 12 || len(v.Curve) < 10 || v.N < 45 {
		t.Fatalf("comps %d curve %d n %d", len(v.Comps), len(v.Curve), v.N)
	}
	if len(v.Others) != 2 || v.Others[0].Name != "BMW 530" {
		t.Fatalf("others: %+v", v.Others)
	}
	if d := v.Others[0].Diff; math.Abs(d-0.075) > 0.04 { // BMW about 7.5 % dearer
		t.Fatalf("BMW vs yours: %.3f", d)
	}
	if bad := valueOf(db, ValueQuery{Make: "Tesla", Model: "Model 3", Year: 2020, Km: 1}, now); bad.Err == "" {
		t.Fatal("unknown model should say so")
	}
	t.Logf("asking %.0f (%.0f–%.0f), sale %.0f, %.1f %%/yr, %.0f kr/10k km, others %+v", v.Asking, v.Lo, v.Hi, v.Sale, v.PerYearPct, v.Per10k, v.Others)
}
