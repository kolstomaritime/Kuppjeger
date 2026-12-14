package main

// Sorting listings by FINN's own filters. Some things FINN doesn't send with
// each listing (MC type, MC and caravan new/used, car body type), but it does
// let you search by them. So after a market has been collected, each value of
// such a filter is searched and the listings found are marked with it.
//
// The first time, every value is read in full. After that only the newest
// pages are read, until a page holds nothing that isn't already sorted.

import (
	"fmt"
	"net/url"
	"strings"
	"time"
)

// tagDim is one of FINN's filters used to sort listings.
type tagDim struct {
	Param   string            // FINN's filter name
	Label   string            // shown while it runs
	Field   string            // cls, sale or body
	Only    map[string]string // only these values (FINN value → stored text); nil = every value, stored as FINN names it
	Default string            // stored for listings not found under any of Only
}

var tagDims = map[string][]tagDim{
	"mc": {
		{Param: "type", Label: "MC by type", Field: "cls"},
		{Param: "mc_condition", Label: "new MC", Field: "sale", Only: map[string]string{"1": "new"}, Default: "used"},
	},
	"car": {
		{Param: "body_type", Label: "cars by body type", Field: "body"},
	},
	"caravan": {
		{Param: "caravancondition", Label: "new caravans", Field: "sale", Only: map[string]string{"1": "new"}, Default: "used"},
	},
}

func (d tagDim) get(r *MarketRec) string {
	switch d.Field {
	case "cls":
		return r.Cls
	case "sale":
		return r.Sale
	default:
		return r.Body
	}
}

func (d tagDim) set(r *MarketRec, v string) {
	switch d.Field {
	case "cls":
		r.Cls = v
	case "sale":
		r.Sale = v
	default:
		r.Body = v
	}
}

// tagState remembers which filters have been read in full once (day number).
type tagState map[string]int

// tagMarket sorts the listings of one market by its filters. full forces a
// complete pass. It returns how many listings got a value.
func tagMarket(market, marketURL string, db *MarketDB, done tagState, pace time.Duration, cancel <-chan struct{}, note func(string)) (int, error) {
	dims := tagDims[market]
	if len(dims) == 0 {
		return 0, nil
	}
	info, err := FetchSearchInfo(marketURL)
	if err != nil {
		return 0, fmt.Errorf("reading FINN's filters: %v", err)
	}
	marked := 0
	today := dayNum(time.Now())
	for _, d := range dims {
		var items []FilterItem
		for _, f := range info.Filters {
			if f.Name == d.Param {
				items = f.Items
			}
		}
		if len(items) == 0 {
			note(fmt.Sprintf("FINN no longer has the filter %q – skipped", d.Param))
			continue
		}
		full := done[d.Param] == 0
		ok := true
		for _, it := range items {
			name := it.Display
			if d.Only != nil {
				n, want := d.Only[it.Value]
				if !want {
					continue
				}
				name = n
			}
			select {
			case <-cancel:
				return marked, fmt.Errorf("stopped")
			default:
			}
			q := url.Values{}
			q.Set(orStr(it.Name, d.Param), it.Value)
			u := marketURL + "?" + q.Encode()
			if strings.Contains(marketURL, "?") {
				u = marketURL + "&" + q.Encode()
			}
			var ids []string
			if full {
				note(fmt.Sprintf("Sorting %s: %s (first time, reading all %d)", d.Label, it.Display, it.Hits))
				docs, _, _, err := RunSweep(u, pace, cancel, func(SweepProgress) {})
				if err != nil {
					ok = false
					note(fmt.Sprintf("Sorting %s: %s failed: %v", d.Label, it.Display, err))
					if err.Error() == "stopped" {
						return marked, err
					}
					continue
				}
				for _, doc := range docs {
					ids = append(ids, doc.ID)
				}
			} else {
				note(fmt.Sprintf("Sorting %s: %s (new listings)", d.Label, it.Display))
				ids, err = newestUnsorted(u, db, d, pace, cancel)
				if err != nil {
					ok = false
					if err.Error() == "stopped" {
						return marked, err
					}
					continue
				}
			}
			for _, id := range ids {
				if r := db.Recs[id]; r != nil && d.get(r) != name {
					d.set(r, name)
					marked++
				}
			}
		}
		if ok && d.Default != "" {
			// everything for sale that wasn't found under the chosen values
			for _, r := range db.Recs {
				if r.Gone == 0 && d.get(r) == "" {
					d.set(r, d.Default)
				}
			}
		}
		if ok && full {
			done[d.Param] = today
		}
	}
	return marked, nil
}

// newestUnsorted reads a filtered search newest-first and stops at the first
// page where everything is already sorted for this filter (at most 40 pages).
func newestUnsorted(searchURL string, db *MarketDB, d tagDim, pace time.Duration, cancel <-chan struct{}) ([]string, error) {
	var ids []string
	for page := 1; page <= 40; page++ {
		select {
		case <-cancel:
			return ids, fmt.Errorf("stopped")
		default:
		}
		u, _ := url.Parse(searchURL)
		q := u.Query()
		q.Set("sort", "PUBLISHED_DESC")
		if page > 1 {
			q.Set("page", fmt.Sprint(page))
		}
		u.RawQuery = q.Encode()
		html, err := fetchPage(u.String())
		if err != nil {
			return ids, err
		}
		docs, _, last, err := parseSearchHTML(html)
		if err != nil {
			return ids, err
		}
		unsorted := 0
		for _, doc := range docs {
			ids = append(ids, doc.ID)
			if r := db.Recs[doc.ID]; r != nil && d.get(r) == "" {
				unsorted++
			}
		}
		if unsorted == 0 || len(docs) == 0 || (last > 0 && page >= last) {
			break
		}
		time.Sleep(pace)
	}
	return ids, nil
}
