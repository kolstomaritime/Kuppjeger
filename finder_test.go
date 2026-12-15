package main

import (
	"fmt"
	"math"
	"math/rand"
	"testing"
	"time"
)

func TestFinder(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	db := &MarketDB{Path: "/mobility/search/car", Recs: map[string]*MarketRec{}}
	rng := rand.New(rand.NewSource(5))
	var docs []Doc
	for i := 0; i < 80; i++ {
		year, km := 2015+rng.Intn(8), 20000+rng.Intn(150000)
		p := 300000 * math.Pow(1.1, float64(year-2019)) * math.Exp(-0.025*float64(km-90000)/10000) * (1 + 0.03*rng.NormFloat64())
		docs = append(docs, Doc{ID: fmt.Sprint(1000 + i), Heading: "Volvo V60", Make: "Volvo", Model: "V60", Year: year, Mileage: km, Price: math.Round(p), DealerSegment: "Privat", Fuel: "Diesel"})
	}
	// the bargain: 2019, 90 000 km, should be about 300 000
	docs = append(docs, Doc{ID: "9001", Heading: "Volvo V60 bargain", Make: "Volvo", Model: "V60", Year: 2019, Mileage: 90000, Price: 225000, DealerSegment: "Privat", Fuel: "Diesel"})
	db.merge(docs, len(docs), true, now.Add(-72*time.Hour), 1)
	// a price drop: listed at 400 000, now 340 000
	r := db.Recs["1005"]
	r.Hist = [][2]int64{{int64(dayNum(now) - 3), 400000}, {int64(dayNum(now)), 340000}}
	r.Price = 340000
	for _, r := range db.Recs {
		r.Sale, r.Gear = "used", "Manuell"
	}

	res := findBest(db, FinderQuery{Market: "car", Rank: "value"}, now)
	if res.Err != "" || res.Matched != 81 || res.Rated != 81 || len(res.Rows) == 0 {
		t.Fatalf("value: %+v", res.Err)
	}
	if top := res.Rows[0]; top.Rec.ID != "9001" || top.Diff > -0.18 {
		t.Fatalf("best value should be the bargain: %s %.2f (expected %.0f)", top.Rec.ID, top.Diff, top.Expected)
	}
	if res := findBest(db, FinderQuery{Market: "car", Rank: "drop"}, now); res.Rows[0].Rec.ID != "1005" || math.Abs(res.Rows[0].Drop-0.15) > 0.001 {
		t.Fatalf("drop: %s %.3f", res.Rows[0].Rec.ID, res.Rows[0].Drop)
	}
	// criteria
	res = findBest(db, FinderQuery{Market: "car", Make: "volvo", Model: "v60", YearFrom: 2019, YearTo: 2020, KmMax: 100000, PriceTo: 280000, Fuel: "diesel", Gear: "manual", Rank: "cheap"}, now)
	for _, row := range res.Rows {
		if row.Rec.Year < 2019 || row.Rec.Year > 2020 || row.Rec.Km > 100000 || row.Rec.Price > 280000 {
			t.Fatalf("outside the criteria: %+v", row.Rec)
		}
	}
	if len(res.Rows) == 0 || res.Rows[0].Rec.ID != "9001" {
		t.Fatalf("cheapest within criteria should be the bargain: %d rows", len(res.Rows))
	}
	if res := findBest(db, FinderQuery{Market: "car", Gear: "auto"}, now); res.Err == "" {
		t.Fatal("no automatics: should say nothing fits")
	}
}
