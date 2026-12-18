package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// fakeFinnSite serves Torget with two categories and the car market.
func fakeFinnSite(t *testing.T, sold map[int]bool) *httptest.Server {
	type ad struct {
		id    int
		cat   string
		price float64
	}
	var ads []ad
	for i := 0; i < 300; i++ {
		ads = append(ads, ad{i, "1.93.3217", float64(500 + i*10)})
	}
	for i := 300; i < 420; i++ {
		ads = append(ads, ad{i, "1.93.3218", float64(2000 + i)})
	}
	filters := []any{map[string]any{"display_name": "Kategori", "name": "category", "type": "STANDARD_FILTER", "filter_items": []any{
		map[string]any{"display_name": "Elektronikk", "name": "category", "value": "0.93", "hits": 420, "filter_items": []any{
			map[string]any{"display_name": "Telefoner", "name": "sub_category", "value": "1.93.3217", "hits": 300},
			map[string]any{"display_name": "Data", "name": "sub_category", "value": "1.93.3218", "hits": 120},
		}},
	}}}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		page := 1
		fmt.Sscan(q.Get("page"), &page)
		var lo, hi float64
		fmt.Sscan(q.Get("price_from"), &lo)
		fmt.Sscan(q.Get("price_to"), &hi)
		var docs []any
		match := 0
		if strings.HasPrefix(r.URL.Path, "/recommerce") {
			for _, a := range ads {
				if sold[a.id] || (q.Get("sub_category") != "" && a.cat != q.Get("sub_category")) || (lo > 0 && a.price < lo) || (hi > 0 && a.price > hi) {
					continue
				}
				match++
				if match > (page-1)*50 && match <= page*50 {
					docs = append(docs, map[string]any{"id": fmt.Sprint(a.id), "heading": "Ting", "price": map[string]any{"amount": a.price, "price_unit": "kr"}, "trade_type": "Til salgs"})
				}
			}
		} else {
			for i := 0; i < 80; i++ {
				match++
				if match > (page-1)*50 && match <= page*50 {
					docs = append(docs, map[string]any{"id": fmt.Sprint(5000 + i), "heading": "Volvo V70", "make": "Volvo", "model": "V70", "year": 2010 + i%8, "mileage": 100000 + i*1000,
						"price": map[string]any{"amount": 90000 + i*500, "price_unit": "kr"}})
				}
			}
		}
		last := (match + 49) / 50
		if docs == nil {
			docs = []any{}
		}
		obj := map[string]any{"docs": docs, "filters": filters, "metadata": map[string]any{"result_size": map[string]any{"match_count": match}, "paging": map[string]any{"last": last}}}
		j, _ := json.Marshal(map[string]any{"queries": []any{map[string]any{"state": map[string]any{"data": obj}}}})
		w.Write([]byte(`<script type="application/json">` + base64.StdEncoding.EncodeToString(j) + `</script>`))
	}))
}

func TestDataBuilder(t *testing.T) {
	sold := map[int]bool{}
	srv := fakeFinnSite(t, sold)
	defer srv.Close()
	old := finnBase
	finnBase = srv.URL
	defer func() { finnBase = old }()

	root := t.TempDir()
	var logs []string
	k, err := OpenKDB(root, func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) })
	if err != nil {
		t.Fatal(err)
	}
	k.Set.PaceMs = 1000
	if err := k.Discover(); err != nil {
		t.Fatal(err)
	}
	if len(k.Cat.Shards) != 4 { // the 4 vehicle markets (Torget is switched off)
		t.Fatalf("expected 4 categories, got %d", len(k.Cat.Shards))
	}
	// Torget sweeping still works when a Torget category is in the catalog
	for _, sub := range []string{"1.93.3217", "1.93.3218"} {
		k.Cat.Shards = append(k.Cat.Shards, &Shard{ID: "torget-" + sub, Market: "torget", Group: "Elektronikk", Name: sub, URL: torgetURL("sub_category", sub)})
	}
	k.Set.Off["mc"], k.Set.Off["boat"], k.Set.Off["caravan"] = true, true, true
	for _, id := range []string{"torget-1.93.3217", "torget-1.93.3218", "car"} {
		k.sweepShardPace(id, time.Millisecond)
	}
	sh := k.shardByID("torget-1.93.3217")
	if sh.Active != 300 || !sh.Complete || sh.LastSweep.IsZero() {
		t.Fatalf("shard after sweep: %+v (log %v)", sh, logs)
	}
	if k.next(time.Now()) != nil {
		t.Fatal("everything is fresh; nothing should be next")
	}
	if n := k.next(time.Now().Add(25 * time.Hour)); n == nil {
		t.Fatal("after 25 h something should be due")
	}
	// next day: 20 phones sold
	for i := 0; i < 20; i++ {
		sold[i] = true
	}
	db, _ := k.LoadShard("torget-1.93.3217")
	tomorrow := time.Now().Add(24 * time.Hour)
	docs, total, complete, _ := RunSweep(srv.URL+"/recommerce/forsale/search?sub_category=1.93.3217&trade_type=1", time.Millisecond, nil, func(SweepProgress) {})
	db.merge(docs, total, complete, tomorrow, 1)
	db.saveFile(k.shardFile("torget-1.93.3217"))
	k.addSummary("torget-1.93.3217", db, tomorrow, false)
	sums := k.Summaries("torget-1.93.3217")
	if len(sums) != 2 || sums[1].Gone != 20 || sums[1].Active != 280 {
		t.Fatalf("summaries %+v", sums)
	}
	v, recs := k.Aggregate([]string{"torget-1.93.3217", "torget-1.93.3218"}, 7, tomorrow)
	last := len(v.Days) - 1
	if v.Active[last] != 400 || v.GoneSum != 20 || recs[last] != 420 {
		t.Fatalf("aggregate: active %v gone %d recs %v", v.Active[last], v.GoneSum, recs[last])
	}
	rows := k.Rows()
	if len(rows) != 3 { // Torget and caravans are left out of the lists
		t.Fatal("rows")
	}
	if n := LoadVehicleIndex(root); n != 80 {
		t.Fatalf("vehicle index %d", n)
	}
	tp, cnt, _ := marketTypical("/mobility/search/car", Doc{ID: "x", Make: "Volvo", Model: "V70", Year: 2012, Mileage: 110000}, 3, time.Now())
	if tp == 0 || cnt < 3 {
		t.Fatalf("typical from database: %v %d", tp, cnt)
	}
	if vehicleIndexStamp(root) == "" {
		t.Fatal("stamp")
	}
	k2, _ := OpenKDB(root, func(string, ...any) {})
	if len(k2.Cat.Shards) != 6 || !k2.Set.Off["mc"] {
		t.Fatal("catalog/settings not saved")
	}
}

func TestAllowedHours(t *testing.T) {
	k := &KDB{Set: BuilderSettings{AnyTime: false, FromHour: 22, ToHour: 7}}
	at := func(h int) bool { return k.allowedNow(time.Date(2026, 1, 1, h, 0, 0, 0, time.Local)) }
	if !at(23) || !at(3) || at(12) || at(7) || !at(22) {
		t.Fatal("night window wrong")
	}
}

func TestIdleWork(t *testing.T) {
	srv := fakeFinnSite(t, map[int]bool{})
	defer srv.Close()
	old := finnBase
	finnBase = srv.URL
	defer func() { finnBase = old }()
	k, err := OpenKDB(t.TempDir(), func(string, ...any) {})
	if err != nil {
		t.Fatal(err)
	}
	k.Set.PaceMs = 1
	if err := k.Discover(); err != nil {
		t.Fatal(err)
	}
	k.Set.Off["mc"], k.Set.Off["boat"], k.Set.Off["caravan"] = true, true, true
	k.Set.ReadDetails = false // the pass itself reads no ad pages
	k.sweepShardPace("car", time.Millisecond)
	if idle := k.idleWork(); idle {
		t.Fatal("ad pages are switched off: nothing to do between passes")
	}
	k.Set.ReadDetails = true
	// every plate already known (as on the real PC on 18 Dec): the pages
	// still hold owners, EU-kontroll and weight, so they must still be read
	if sh := k.shardByID("car"); true {
		db, _ := k.LoadShard("car")
		dc := detailsCover(db)
		sh.Det = &dc
		sh.Reg = &RegCover{}
		if dc.Left == 0 {
			t.Fatal("test needs unread pages")
		}
	}
	if !k.idleWork() {
		t.Fatal("80 unread ad pages, plates all known: should still read them between passes")
	}
	db, _ := k.LoadShard("car")
	if left := unreadDetails(db); left != 0 {
		t.Fatalf("%d ad pages left", left)
	}
	if sh := k.shardByID("car"); sh.Reg == nil || sh.Reg.N[regNoAdYet] != 0 || k.Running != "" {
		t.Fatalf("after idle work: reg %+v running %q", sh.Reg, k.Running)
	}
	if k.idleWork() {
		t.Fatal("nothing left: should rest")
	}
}
