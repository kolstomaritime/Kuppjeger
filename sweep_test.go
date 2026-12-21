package main

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type fakeAd struct {
	id    int
	price float64
	year  int
	km    int
	make_ string
	model string
}

func fakeFinn(ads func() []fakeAd) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		var lo, hi float64
		fmt.Sscan(q.Get("price_from"), &lo)
		fmt.Sscan(q.Get("price_to"), &hi)
		var match []fakeAd
		for _, a := range ads() {
			if (lo == 0 || a.price >= lo) && (hi == 0 || a.price <= hi) {
				match = append(match, a)
			}
		}
		page := 1
		fmt.Sscan(q.Get("page"), &page)
		per := 50
		last := (len(match) + per - 1) / per
		if last > 50 {
			last = 50
		}
		var docs []map[string]any
		if page <= 50 {
			for i := (page - 1) * per; i < page*per && i < len(match); i++ {
				a := match[i]
				docs = append(docs, map[string]any{"id": fmt.Sprint(a.id), "heading": "Bil " + fmt.Sprint(a.id), "location": "Bergen",
					"price": map[string]any{"amount": a.price, "price_unit": "kr"}, "year": a.year, "mileage": a.km, "make": a.make_, "model": a.model,
					"timestamp": 1000 + a.id})
			}
		}
		w.Write([]byte(page2html(docs, last, len(match))))
	}))
}

func page2html(docs []map[string]any, last, total int) string {
	if docs == nil {
		docs = []map[string]any{}
	}
	return page(docs, last, total, true)
}

func TestSweepSplitsPastFiftyPages(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	var all []fakeAd
	for i := 0; i < 7000; i++ {
		all = append(all, fakeAd{id: i + 1, price: float64(5000 + rng.Intn(400000)), year: 2005 + rng.Intn(18), km: 20000 + rng.Intn(250000), make_: "Volvo", model: "V70"})
	}
	srv := fakeFinn(func() []fakeAd { return all })
	defer srv.Close()
	docs, total, complete, err := RunSweep(srv.URL+"/mobility/search/car?q=x", 0, nil, func(SweepProgress) {})
	if err != nil || !complete {
		t.Fatalf("sweep failed: %v complete=%v", err, complete)
	}
	if total != 7000 || len(docs) != 7000 {
		t.Fatalf("expected all 7000 listings, got %d of %d", len(docs), total)
	}

	// market database: first sweep, then 100 sold, 50 new, one price cut
	db := &MarketDB{SweepID: "w", Path: "/mobility/search/car", Recs: map[string]*MarketRec{}}
	now := time.Date(2026, 12, 1, 3, 0, 0, 0, time.Local)
	added, gone := db.merge(docs, total, true, now, 60)
	if added != 7000 || gone != 0 {
		t.Fatalf("first merge %d/%d", added, gone)
	}
	all = all[100:]
	for i := 0; i < 50; i++ {
		all = append(all, fakeAd{id: 90000 + i, price: 123456, year: 2015, km: 100000, make_: "Volvo", model: "V70"})
	}
	all[0].price = 4000
	docs, total, complete, _ = RunSweep(srv.URL+"/mobility/search/car?q=x", 0, nil, func(SweepProgress) {})
	added, gone = db.merge(docs, total, complete, now.AddDate(0, 0, 1), 60)
	if added != 50 || gone != 100 {
		t.Fatalf("second merge: %d new, %d gone", added, gone)
	}
	if r := db.Recs[fmt.Sprint(all[0].id)]; len(r.Hist) != 2 || r.Price != 4000 {
		t.Fatalf("price history not kept: %+v", r)
	}
	v := db.View("", "", StatFilter{Segment: "all", KeepDuplicates: true, ShowExcluded: true}, 30, now.AddDate(0, 0, 1))
	if v.ActiveNow != 6950 || v.NewSum != 50 || v.GoneSum != 100 || v.TotalRecs != 7050 || len(v.Makes) != 1 {
		t.Fatalf("view: now %d new %d gone %d recs %d", v.ActiveNow, v.NewSum, v.GoneSum, v.TotalRecs)
	}
	if len(v.ByYear) == 0 || len(v.Scatter) == 0 {
		t.Fatal("charts empty")
	}
	// typical price from the market database
	dbMu.Lock()
	rebuildIndex(map[string]*MarketDB{"w": db})
	dbMu.Unlock()
	tp, n, note := marketTypical("/mobility/search/car", Doc{ID: "new", Make: "Volvo", Model: "V70", Year: 2012, Mileage: 150000, Price: 1}, 6, now.AddDate(0, 0, 1))
	if tp == 0 || n < 6 {
		t.Fatalf("market typical: %v %d %s", tp, n, note)
	}
	t.Logf("typical %v from %d (%s)", tp, n, note)
	// save / load / export
	dir := t.TempDir()
	if err := db.save(dir); err != nil {
		t.Fatal(err)
	}
	db2, err := loadMarketDB(dir, "w")
	if err != nil || len(db2.Recs) != 7050 {
		t.Fatalf("reload: %v %d", err, len(db2.Recs))
	}
	if err := db2.exportCSV(dir + "/x.csv"); err != nil {
		t.Fatal(err)
	}
}

func TestSweepStop(t *testing.T) {
	var all []fakeAd
	for i := 0; i < 500; i++ {
		all = append(all, fakeAd{id: i, price: 1000})
	}
	srv := fakeFinn(func() []fakeAd { return all })
	defer srv.Close()
	stop := make(chan struct{})
	close(stop)
	_, _, complete, err := RunSweep(srv.URL+"/x", time.Millisecond, stop, func(SweepProgress) {})
	if complete || err == nil {
		t.Fatal("a stopped sweep must not count as complete")
	}
}

func TestSweepResume(t *testing.T) {
	rng := rand.New(rand.NewSource(2))
	var all []fakeAd
	for i := 0; i < 7000; i++ {
		all = append(all, fakeAd{id: i + 1, price: float64(5000 + rng.Intn(400000)), year: 2010, km: 50000, make_: "Volvo", model: "V70"})
	}
	pages := 0
	srv := fakeFinn(func() []fakeAd { pages++; return all })
	defer srv.Close()
	u := srv.URL + "/mobility/search/car?q=x"
	// stop part-way, as an update restart would
	stop := make(chan struct{})
	var saved *SweepCheckpoint
	stopped := false
	_, _, complete, err := RunSweepResume(u, 0, stop, func(p SweepProgress) {
		if p.Pages >= 80 && !stopped {
			stopped = true
			close(stop)
		}
	}, nil, func(c *SweepCheckpoint) {
		b, _ := json.Marshal(c) // as it goes to disk
		saved = &SweepCheckpoint{}
		json.Unmarshal(b, saved)
	})
	if complete || err == nil || saved == nil || len(saved.Done) == 0 {
		t.Fatalf("stop: complete=%v err=%v saved=%v", complete, err, saved != nil)
	}
	firstPages := pages
	pages = 0
	docs, total, complete, err := RunSweepResume(u, 0, nil, func(SweepProgress) {}, saved, func(*SweepCheckpoint) {})
	if err != nil || !complete || len(docs) != 7000 || total != 7000 {
		t.Fatalf("resume: err=%v complete=%v %d of %d", err, complete, len(docs), total)
	}
	resumed := pages
	pages = 0
	RunSweep(u, 0, nil, func(SweepProgress) {})
	t.Logf("first try %d pages, resume %d pages, a whole pass %d pages", firstPages, resumed, pages)
	if resumed > pages-60 {
		t.Fatalf("resume read %d pages of %d – it started over", resumed, pages)
	}
}

func TestViewSameCar(t *testing.T) {
	day1 := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	db := &MarketDB{Path: "/mobility/search/car", Recs: map[string]*MarketRec{}}
	docs := func(n int) []Doc {
		var out []Doc
		for i := 0; i < n; i++ {
			year := 2014 + i%5
			km := 60000 + (i*7919)%120000
			price := 250000*math.Pow(0.9, float64(2018-year)) - 0.5*float64(km)
			out = append(out, Doc{ID: fmt.Sprint(i), Heading: "Volvo V70", Make: "Volvo", Model: "V70", Year: year, Mileage: km, Price: math.Round(price), DealerSegment: "Privat"})
		}
		return out
	}
	db.merge(docs(40), 40, true, day1, 1)
	db.merge(docs(60), 60, true, day1.AddDate(0, 0, 3), 1) // 20 new
	now := day1.AddDate(0, 0, 10)
	db.merge(docs(40), 40, true, now, 1) // the 20 new went after a week
	v := db.View("", "", StatFilter{Segment: "all"}, 30, now)
	if len(v.Same.Vals) != len(v.Days) || v.Same.Cars == 0 || v.Same.RefYear == 0 {
		t.Fatalf("same car: %d vals for %d days, %d cars, ref %d", len(v.Same.Vals), len(v.Days), v.Same.Cars, v.Same.RefYear)
	}
	if len(v.MedianN) != len(v.Days) {
		t.Fatalf("median n: %d for %d days", len(v.MedianN), len(v.Days))
	}
	if len(v.DaysOnMkt) == 0 || v.MedianDays != median(v.DaysOnMkt) {
		t.Fatalf("days on FINN: median %v of %v", v.MedianDays, v.DaysOnMkt)
	}
	if !v.Same.ChangeOK || !v.Same.Steady {
		t.Fatalf("prices did not change: %+v", v.Same)
	}
	if len(v.KmBandN) != len(v.KmBands) || len(v.AgeN) != len(v.KeptByAge) {
		t.Fatalf("counts: km %d/%d age %d/%d", len(v.KmBandN), len(v.KmBands), len(v.AgeN), len(v.KeptByAge))
	}
}
