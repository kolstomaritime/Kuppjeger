package main

import (
	"fmt"
	"math"
	"testing"
	"time"
)

func TestMarketCleaning(t *testing.T) {
	day := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	db := &MarketDB{Path: "/mobility/search/mc", Recs: map[string]*MarketRec{}}
	base := []Doc{
		{ID: "1", Heading: "Yamaha MT-07", Make: "Yamaha", Model: "MT-07", Year: 2019, Mileage: 21000, Price: 85000, Location: "Bergen", DealerSegment: "Privat"},
		{ID: "2", Heading: "Yamaha MT-07", Make: "Yamaha", Model: "MT-07", Year: 2018, Mileage: 30000, Price: 80000, Location: "Oslo", DealerSegment: "Privat"},
		{ID: "3", Heading: "Yamaha MT-07 – samme sykkel, to annonser", Make: "Yamaha", Model: "MT-07", Year: 2018, Mileage: 30000, Price: 80000, Location: "Drammen", DealerSegment: "Privat"},
		{ID: "4", Heading: "Triumph Tiger 660 // LEASING", Make: "Triumph", Model: "Tiger Sport 660", Year: 2026, Price: 2952, Location: "Oslo", DealerSegment: "Forhandler"},
		{ID: "5", Heading: "X-PRO Balance 12 tommer – Julegavetips", Make: "X-PRO", Model: "Balance", Year: 2026, Price: 2895, Location: "Oslo", DealerSegment: "Forhandler"},
		{ID: "6", Heading: "Yamaha MT-07 2026", Make: "Yamaha", Model: "MT-07", Year: 2026, Price: 125900, Location: "Oslo", DealerSegment: "Forhandler"},
		{ID: "7", Heading: "Yamaha MT-07 2026", Make: "Yamaha", Model: "MT-07", Year: 2026, Price: 125900, Location: "Oslo", DealerSegment: "Forhandler"},
	}
	db.merge(base, len(base), true, day, 60)
	// two days later ad 1 is gone and the same bike is posted again as ad 8
	next := append([]Doc{}, base[1:]...)
	next = append(next, Doc{ID: "8", Heading: "Yamaha MT-07 pent brukt", Make: "Yamaha", Model: "MT-07", Year: 2019, Mileage: 21040, Price: 82000, Location: "Bergen", DealerSegment: "Privat"})
	db.merge(next, len(next), true, day.AddDate(0, 0, 2), 60)

	ma := analyse(db)
	why := map[string]string{}
	for r, in := range ma.info {
		why[r.ID] = in.Excl
	}
	if why["4"] != "leasing, rent or monthly price" || why["5"] != "toy or children's vehicle" || why["1"] != "" {
		t.Fatalf("exclusions: %v", why)
	}
	if ma.dups != 1 || ma.info[db.Recs["3"]].DupOf != db.Recs["2"] {
		t.Fatalf("duplicates: %d", ma.dups)
	}
	if ma.info[db.Recs["7"]].DupOf != nil {
		t.Fatal("two identical new bikes at a dealer are two bikes")
	}
	if ma.relists != 1 || ma.info[db.Recs["1"]].RelistedAs != db.Recs["8"] {
		t.Fatalf("repost not linked: %d", ma.relists)
	}
	v := db.View("", "", StatFilter{Segment: "used"}, 30, day.AddDate(0, 0, 2))
	if v.GoneSum != 0 || v.NewSum != 0 || v.ActiveNow != 2 || v.Relists != 1 || v.Dups != 1 {
		t.Fatalf("used view: gone %d new %d for sale %d reposts %d dups %d", v.GoneSum, v.NewSum, v.ActiveNow, v.Relists, v.Dups)
	}
	if v.Mix != [3]float64{2, 0, 2} {
		t.Fatalf("mix %v", v.Mix)
	}
	v = db.View("", "", StatFilter{Segment: "new"}, 30, day.AddDate(0, 0, 2))
	if v.ActiveNow != 2 || v.MedianNow != 125900 {
		t.Fatalf("new view: %d %.0f", v.ActiveNow, v.MedianNow)
	}
	v = db.View("", "", StatFilter{Segment: "all", ShowExcluded: true, KeepDuplicates: true}, 30, day.AddDate(0, 0, 2))
	if v.ActiveNow != 7 {
		t.Fatalf("everything: %d", v.ActiveNow)
	}
	if f := (StatFilter{Segment: "private", YearFrom: 2018, KmMax: 25000}); !f.passes(db.Recs["8"], ma.info[db.Recs["8"]], true) || f.passes(db.Recs["2"], ma.info[db.Recs["2"]], true) {
		t.Fatal("year/km filter")
	}
}

func TestYearlyValueLoss(t *testing.T) {
	// 10 % a year: 100, 90, 81, 72.9
	loss, ok := yearlyValueLoss([]float64{100, 90, 81, 72.9, 0}, []string{"1", "2", "3", "4", "5"})
	if !ok || loss < 9.9 || loss > 10.1 {
		t.Fatalf("loss %.2f %v", loss, ok)
	}
	if _, ok := yearlyValueLoss([]float64{100, 90}, []string{"1", "2"}); ok {
		t.Fatal("two points are too few")
	}
}

func TestModelMerges(t *testing.T) {
	defer setModelMerges(nil)
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	db := &MarketDB{Path: "/mobility/search/mc", Recs: map[string]*MarketRec{}}
	var docs []Doc
	for i, md := range []string{"MT-07", "MT-07", "MT 07 ABS", "FZ-07", "FZ-07", "MT-09"} {
		docs = append(docs, Doc{ID: fmt.Sprint(i), Heading: "Yamaha " + md, Make: "Yamaha", Model: md, Year: 2018, Mileage: 10000 + i*1000, Price: 80000 + float64(i)*100, DealerSegment: "Privat"})
	}
	db.merge(docs, len(docs), true, now, 1)
	count := func(key string) int {
		v := db.View("yamaha", "", StatFilter{Segment: "all"}, 30, now)
		for _, g := range v.Models {
			if g.Key == key {
				return g.Count
			}
		}
		return 0
	}
	if count("f:mt07") != 3 || count("f:fz07") != 2 {
		t.Fatalf("before: mt07 %d fz07 %d", count("f:mt07"), count("f:fz07"))
	}
	setModelMerges(map[string]map[string]string{"yamaha": {"fz07": "mt07"}}) // FZ-07 is the US name of the MT-07
	if count("f:mt07") != 5 || count("f:fz07") != 0 {
		t.Fatalf("after: mt07 %d fz07 %d", count("f:mt07"), count("f:fz07"))
	}
	v := db.View("yamaha", "f:mt07", StatFilter{Segment: "all"}, 30, now)
	if v.ActiveNow != 5 || v.ModelName != "MT-07" {
		t.Fatalf("merged family: %d %q", v.ActiveNow, v.ModelName)
	}
}

func TestCareStats(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	today := dayNum(now)
	db := &MarketDB{Path: "/mobility/search/mc", Recs: map[string]*MarketRec{}}
	var docs []Doc
	for i := 0; i < 40; i++ {
		docs = append(docs, Doc{ID: fmt.Sprint(i), Heading: "Yamaha MT-07", Make: "Yamaha", Model: "MT-07", Year: 2018 + i%2, Mileage: 20000 + i*137, Price: 80000, DealerSegment: "Privat"})
	}
	db.merge(docs, len(docs), true, now, 1)
	for i := 0; i < 40; i++ {
		r := db.Recs[fmt.Sprint(i)]
		r.DetDay = today
		if i < 20 { // one owner: 10 % dearer than the rest
			r.Owners, r.Price = 1, 88000
		} else {
			r.Owners = 4
		}
		r.EUNext = today + 30 + 400*(i%2)
	}
	v := db.View("", "", StatFilter{Segment: "all"}, 30, now)
	o := v.Care["owners"]
	if o == nil || o.N[0] != 20 || o.N[3] != 20 || !(o.Rel[0] > 3 && o.Rel[3] < -3) {
		t.Fatalf("owners: %+v", o)
	}
	if v.Care["eu"] == nil || v.Care["service"] != nil {
		t.Fatalf("eu should compare (two groups), service shouldn't (all 'not stated'): %+v", v.Care)
	}
}

func TestCustomStats(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	db := &MarketDB{Path: "/mobility/search/mc", Recs: map[string]*MarketRec{}}
	var docs []Doc
	for i := 0; i < 60; i++ {
		year := 2016 + i%3
		km := 10000 + (i*733)%30000
		// 0.6 kr per km, and 10 % per year
		price := 90000*math.Pow(0.9, float64(2018-year)) - 0.6*float64(km)
		docs = append(docs, Doc{ID: fmt.Sprint(i), Heading: "Yamaha MT-07", Make: "Yamaha", Model: "MT-07", Year: year, Mileage: km, Price: math.Round(price), DealerSegment: "Privat"})
	}
	db.merge(docs, len(docs), true, now, 1)
	f := StatFilter{Segment: "all", Custom: []CustomStat{{ID: "a", Measure: "perkm", Split: "none"}, {ID: "b", Measure: "price", Split: "year"}, {ID: "c", Measure: "peryear", Split: "make"}}}
	v := db.View("", "", f, 30, now)
	a, b, c := v.Custom["a"], v.Custom["b"], v.Custom["c"]
	if a == nil || len(a.Vals) != 1 || math.Abs(a.Vals[0]-600) > 1 {
		t.Fatalf("per km: %+v", a)
	}
	if b == nil || len(b.Labels) != 3 || b.Labels[0] != "2016" || !(b.Vals[0] < b.Vals[2]) {
		t.Fatalf("price by year: %+v", b)
	}
	if c == nil || len(c.Vals) != 1 || math.Abs(c.Vals[0]-10) > 2 {
		t.Fatalf("per year: %+v", c)
	}
}

func TestNumericX(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	db := &MarketDB{Path: "/mobility/search/car", Recs: map[string]*MarketRec{}}
	var docs []Doc
	for i := 0; i < 300; i++ {
		km := 5000 + i*600
		docs = append(docs, Doc{ID: fmt.Sprint(i), Heading: "Volvo V70", Make: "Volvo", Model: "V70", Year: 2015, Mileage: km, Price: math.Round(300000 - 1.0*float64(km)), DealerSegment: "Privat"})
	}
	db.merge(docs, len(docs), true, now, 1)
	f := StatFilter{Segment: "all", Custom: []CustomStat{{ID: "d", Measure: "price", Split: "x:km"}, {ID: "c", Measure: "count", Split: "x:km", XMin: 0, XMax: 100000}}}
	v := db.View("", "", f, 30, now)
	d, c := v.Custom["d"], v.Custom["c"]
	if d == nil || !d.Numeric || len(d.Points) < 250 || len(d.Trend) < 5 {
		t.Fatalf("dots: %+v", d)
	}
	if first, last := d.Trend[0], d.Trend[len(d.Trend)-1]; !(first.Y > last.Y && first.X < last.X) {
		t.Fatalf("trend should fall with km: %v … %v", first, last)
	}
	if c == nil || c.XLo != 0 || c.XHi < 100000 || c.XHi > 110000 || len(c.Labels) < 8 || c.Labels[0] != "0 km–10k km" {
		t.Fatalf("intervals: lo %v hi %v labels %v", c.XLo, c.XHi, c.Labels)
	}
	if c.Vals[0] != 9 { // 5 000…9 800 km: 9 listings
		t.Fatalf("first interval: %v", c.Vals)
	}
}
