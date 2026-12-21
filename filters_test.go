package main

import (
	"encoding/base64"
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"
)

func finnLikePage(b64 bool) string {
	obj := map[string]any{
		"docs": []any{},
		"filters": []any{
			map[string]any{"display_name": "Søk i Bil", "name": "q", "type": "QUERY_FILTER", "filter_items": []any{}},
			map[string]any{"display_name": "Merke og Modell", "name": "variant", "type": "STANDARD_FILTER", "filter_items": []any{
				map[string]any{"display_name": "Volvo", "name": "variant", "value": "0.818", "hits": 900, "filter_items": []any{
					map[string]any{"display_name": "V70", "name": "variant", "value": "1.818.3077", "hits": 300, "filter_items": []any{}},
				}},
				map[string]any{"display_name": "Toyota", "name": "variant", "value": "0.813", "hits": 1200, "filter_items": []any{}},
			}},
			map[string]any{"display_name": "Kilometerstand", "name": "mileage", "type": "RANGE_FILTER", "filter_items": []any{},
				"min_value": 0, "max_value": 200000, "step": 5000, "unit": "km", "name_from": "mileage_from", "name_to": "mileage_to", "is_year": false},
			map[string]any{"display_name": "Årsmodell", "name": "year", "type": "RANGE_FILTER", "filter_items": []any{},
				"min_value": 1950, "max_value": 2027, "step": 1, "unit": "", "name_from": "year_from", "name_to": "year_to", "is_year": true},
			map[string]any{"display_name": "Kategori", "name": "category", "type": "STANDARD_FILTER", "filter_items": []any{
				map[string]any{"display_name": "Elektronikk", "name": "category", "value": "0.93", "hits": 5, "filter_items": []any{
					map[string]any{"display_name": "Telefoner", "name": "sub_category", "value": "1.93.3217", "hits": 2, "filter_items": []any{}},
				}},
			}},
			map[string]any{"display_name": "Område i kart", "name": "bbox", "type": "MAP_BBOX_FILTER", "filter_items": []any{}},
		},
		"metadata": map[string]any{"result_size": map[string]any{"match_count": 377}},
	}
	j, _ := json.Marshal(map[string]any{"queries": []any{map[string]any{"state": map[string]any{"data": obj}}}})
	body := string(j)
	if b64 {
		body = base64.StdEncoding.EncodeToString(j)
	}
	return `<script type="application/json">` + body + `</script>`
}

func TestParseSearchInfo(t *testing.T) {
	for _, b64 := range []bool{false, true} {
		info, err := parseSearchInfo(finnLikePage(b64))
		if err != nil {
			t.Fatal(err)
		}
		if info.Total != 377 || len(info.Filters) != 4 {
			t.Fatalf("got total %d, %d filters", info.Total, len(info.Filters))
		}
		if !info.Filters[1].IsRange() || info.Filters[1].NameTo != "mileage_to" || !info.Filters[0].IsList() {
			t.Fatalf("filter types wrong: %+v", info.Filters)
		}
	}
}

func TestQueryRoundTrip(t *testing.T) {
	q, err := ParseQuery("https://www.finn.no/mobility/search/car?variant=0.818&variant=1.818.3077&mileage_to=150000&year_from=2012&page=3&sort=PRICE_ASC")
	if err != nil || q.Market.Key != "car" {
		t.Fatalf("parse: %v %+v", err, q.Market)
	}
	if q.Values.Get("page") != "" || q.Values.Get("sort") != "" {
		t.Fatal("page/sort should be dropped")
	}
	info, _ := parseSearchInfo(finnLikePage(false))
	f := info.Filters
	if s := q.Summary(f[0]); s != "Volvo, V70" {
		t.Fatalf("variant summary %q", s)
	}
	if s := q.Summary(f[1]); s != "up to 150 000 km" {
		t.Fatalf("mileage summary %q", s)
	}
	if s := q.Summary(f[2]); s != "from 2012" {
		t.Fatalf("year summary %q", s)
	}
	q.Toggle("variant", "0.813", true)
	q.Toggle("variant", "1.818.3077", false)
	if !q.Has("variant", "0.813") || q.Has("variant", "1.818.3077") {
		t.Fatal("toggle")
	}
	u := q.URL()
	if !strings.Contains(u, "/mobility/search/car?") || !strings.Contains(u, "sort=PUBLISHED_DESC") || !strings.Contains(u, "variant=0.813") {
		t.Fatalf("url %s", u)
	}
	q2, _ := ParseQuery(u)
	if strings.Join(q2.SortedKeys(), ",") != "mileage_to,variant,year_from" {
		t.Fatalf("round trip keys %v", q2.SortedKeys())
	}
	q.Clear(f[0])
	if len(q.Values["variant"]) != 0 {
		t.Fatal("clear")
	}
	// sub-items with their own parameter name
	q3, _ := ParseQuery("https://www.finn.no/recommerce/forsale/search?sub_category=1.93.3217")
	if s := q3.Summary(f[3]); s != "Telefoner" {
		t.Fatalf("category summary %q", s)
	}
	q3.Clear(f[3])
	if len(q3.Values) != 0 {
		t.Fatal("clear should remove sub_category too")
	}
	if q4, _ := ParseQuery("https://www.finn.no/realestate/homes/search.html?location=1"); q4.Market.Key != "other" {
		t.Fatal("unknown market")
	}
}

func TestStats(t *testing.T) {
	st := newStore(t.TempDir())
	sr := &Search{ID: "s", Name: "x", Enabled: true}
	st.Searches = []*Search{sr}
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.Local)
	docs := []Doc{}
	for i := 0; i < 8; i++ {
		docs = append(docs, Doc{ID: string(rune('a' + i)), Heading: "Thing", Price: float64(1000 + i*100), PriceUnit: "kr", Timestamp: int64(100 + i)})
	}
	sr.LastTotal = 8
	st.applyResults(sr, docs, 8, now) // first run: not counted as new
	docs = append(docs, Doc{ID: "z", Heading: "Thing", Price: 300, PriceUnit: "kr", Timestamp: 500})
	sr.LastTotal = 8
	st.applyResults(sr, docs[1:], 8, now.Add(24*time.Hour)) // a gone, z new (a deal)
	v := st.buildStats("s", 7, now.Add(24*time.Hour))
	if v.NewSum != 1 || v.GoneSum != 1 || v.DealsSum != 2 || v.ActiveNow != 8 {
		t.Fatalf("stats %+v", v)
	}
	if v.MedianDays < 0.9 || v.MedianDays > 1.1 {
		t.Fatalf("median days %v", v.MedianDays)
	}
	last := len(v.Days) - 1
	if v.Active[last] != 8 || math.IsNaN(v.Median[last]) {
		t.Fatalf("series %v %v", v.Active, v.Median)
	}
	all := st.buildStats("", 7, now.Add(24*time.Hour))
	if all.OneSearch || len(all.Prices) != 0 {
		t.Fatal("all-searches view should not mix prices")
	}
	// backfill from listings for a store without stats
	st2 := newStore(t.TempDir())
	st2.Searches = st.Searches
	st2.Listings = st.Listings
	st2.backfillStats()
	if len(st2.Stats["s"]) == 0 {
		t.Fatal("backfill made nothing")
	}
}
