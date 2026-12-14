package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestTagMarket(t *testing.T) {
	type bike struct {
		id   int
		typ  string
		isNy bool
	}
	var bikes []bike
	for i := 0; i < 130; i++ {
		bikes = append(bikes, bike{i, []string{"20", "2", "11"}[i%3], i%4 == 0})
	}
	filters := []any{
		map[string]any{"display_name": "Type", "name": "type", "type": "STANDARD_FILTER", "filter_items": []any{
			map[string]any{"display_name": "Adventure", "name": "type", "value": "20", "hits": 44},
			map[string]any{"display_name": "Classic/Nakne", "name": "type", "value": "2", "hits": 43},
			map[string]any{"display_name": "Sport", "name": "type", "value": "11", "hits": 43},
		}},
		map[string]any{"display_name": "Tilstand", "name": "mc_condition", "type": "STANDARD_FILTER", "filter_items": []any{
			map[string]any{"display_name": "Brukt MC", "name": "mc_condition", "value": "2", "hits": 97},
			map[string]any{"display_name": "Ny MC", "name": "mc_condition", "value": "1", "hits": 33},
		}},
	}
	pages := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pages++
		q := r.URL.Query()
		page := 1
		fmt.Sscan(q.Get("page"), &page)
		var docs []any
		match := 0
		for i := len(bikes) - 1; i >= 0; i-- { // newest first
			b := bikes[i]
			if q.Get("type") != "" && b.typ != q.Get("type") || q.Get("mc_condition") == "1" && !b.isNy || q.Get("mc_condition") == "2" && b.isNy {
				continue
			}
			match++
			if match > (page-1)*50 && match <= page*50 {
				docs = append(docs, map[string]any{"id": fmt.Sprint(b.id), "heading": "Bike", "make": "Yamaha", "model": "MT-07", "year": 2020,
					"price": map[string]any{"amount": 90000, "price_unit": "kr"}})
			}
		}
		if docs == nil {
			docs = []any{}
		}
		obj := map[string]any{"docs": docs, "filters": filters, "metadata": map[string]any{"result_size": map[string]any{"match_count": match}, "paging": map[string]any{"last": (match + 49) / 50}}}
		j, _ := json.Marshal(map[string]any{"queries": []any{map[string]any{"state": map[string]any{"data": obj}}}})
		w.Write([]byte(`<script type="application/json">` + base64.StdEncoding.EncodeToString(j) + `</script>`))
	}))
	defer srv.Close()
	u := srv.URL + "/mobility/search/mc"
	docs, total, complete, err := RunSweep(u, time.Millisecond, nil, func(SweepProgress) {})
	if err != nil || len(docs) != 130 {
		t.Fatalf("sweep: %d %v", len(docs), err)
	}
	db := &MarketDB{Path: "/mobility/search/mc", Recs: map[string]*MarketRec{}}
	db.merge(docs, total, complete, time.Now(), 1)
	done := tagState{}
	n, err := tagMarket("mc", u, db, done, time.Millisecond, nil, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	if n != 130+33 || done["type"] == 0 || done["mc_condition"] == 0 {
		t.Fatalf("first pass marked %d, done %v", n, done)
	}
	if r := db.Recs["4"]; r.Cls != "Classic/Nakne" || r.Sale != "new" {
		t.Fatalf("bike 4: %q %q", r.Cls, r.Sale)
	}
	if r := db.Recs["5"]; r.Cls != "Sport" || r.Sale != "used" {
		t.Fatalf("bike 5: %q %q", r.Cls, r.Sale)
	}
	// a day later 4 new bikes: only the newest pages are read
	for i := 130; i < 134; i++ {
		bikes = append(bikes, bike{i, "11", i == 132})
	}
	docs, total, complete, _ = RunSweep(u, time.Millisecond, nil, func(SweepProgress) {})
	db.merge(docs, total, complete, time.Now().Add(24*time.Hour), 1)
	pages = 0
	n, _ = tagMarket("mc", u, db, done, time.Millisecond, nil, func(string) {})
	if n != 5 || db.Recs["132"].Sale != "new" || db.Recs["133"].Sale != "used" || db.Recs["131"].Cls != "Sport" {
		t.Fatalf("second pass marked %d: %+v %+v", n, db.Recs["132"], db.Recs["133"])
	}
	if pages > 6 { // the filter page + one page per value
		t.Fatalf("second pass read %d pages – should stop at the first sorted page", pages)
	}
}
