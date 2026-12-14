package main

import (
	"math"
	"net/url"
	"sort"
	"strings"
	"time"
)

func median(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	c := append([]float64(nil), v...)
	sort.Float64s(c)
	n := len(c)
	if n%2 == 1 {
		return c[n/2]
	}
	return (c[n/2-1] + c[n/2]) / 2
}

var notForSaleWords = []string{"kjøpes", "ønskes", "søkes", "byttes", "gis bort", "leies ut", "til leie"}

// comparable says whether an ad is an ordinary for-sale ad with a usable price.
func comparable(d Doc) bool {
	if d.Price <= 1 {
		return false
	}
	if u := strings.ToLower(strings.TrimSpace(d.PriceUnit)); u != "" && u != "kr" && u != "nok" {
		return false
	}
	if d.TradeType != "" && !strings.EqualFold(d.TradeType, "Til salgs") {
		return false
	}
	h := strings.ToLower(d.Heading)
	for _, w := range notForSaleWords {
		if strings.Contains(h, w) {
			return false
		}
	}
	return true
}

func searchPath(u string) string {
	if p, err := url.Parse(u); err == nil {
		return strings.TrimRight(p.Path, "/")
	}
	return ""
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// typicalPrice finds the median price of listings like d. For vehicles and
// boats it first compares against similar year (and mileage), then widens.
func typicalPrice(d Doc, pool []Doc, minSamples int) (float64, int, string) {
	others := func(keep func(Doc) bool) []float64 {
		var p []float64
		for _, o := range pool {
			if o.ID != d.ID && keep(o) {
				p = append(p, o.Price)
			}
		}
		return p
	}
	if d.Year > 1900 {
		if d.Mileage > 0 {
			lo, hi := float64(d.Mileage)*0.6-15000, float64(d.Mileage)*1.4+15000
			p := others(func(o Doc) bool {
				return abs(o.Year-d.Year) <= 1 && o.Mileage > 0 && float64(o.Mileage) >= lo && float64(o.Mileage) <= hi
			})
			if len(p) >= minSamples {
				return median(p), len(p), "same year ±1 and similar mileage"
			}
		}
		if p := others(func(o Doc) bool { return abs(o.Year-d.Year) <= 1 }); len(p) >= minSamples {
			return median(p), len(p), "same year ±1"
		}
		if p := others(func(o Doc) bool { return o.Year > 1900 && abs(o.Year-d.Year) <= 3 }); len(p) >= minSamples {
			return median(p), len(p), "year ±3"
		}
	}
	p := others(func(o Doc) bool { return true })
	if len(p) >= minSamples {
		return median(p), len(p), "all listings in this search"
	}
	return 0, len(p), "too few comparable listings yet"
}

type Event struct {
	Kind    string // "deal" or "drop"
	Listing Listing
	Search  string
}

// applyResults merges a fresh search result into the store and returns new events.
// Call with s.mu held.
func (s *Store) applyResults(sr *Search, docs []Doc, total int, now time.Time) []Event {
	cfg := s.Config
	below := cfg.BelowPct
	if sr.BelowPct > 0 {
		below = sr.BelowPct
	}
	seenID := map[string]bool{}
	var pool []Doc
	var prices []float64
	var oldestTS int64 = math.MaxInt64
	for _, d := range docs {
		seenID[d.ID] = true
		if d.Timestamp > 0 && d.Timestamp < oldestTS {
			oldestTS = d.Timestamp
		}
		if comparable(d) {
			pool = append(pool, d)
			prices = append(prices, d.Price)
		}
	}
	sr.Median = median(prices)
	// Learn from listings that sold or were removed in the last 60 days, and from
	// still-active listings beyond the pages read this time.
	for _, l := range s.Listings {
		if l.SearchID != sr.ID || seenID[l.ID] || !l.Comparable || now.Sub(l.LastSeen) > 60*24*time.Hour {
			continue
		}
		pool = append(pool, Doc{ID: l.ID, Price: l.Price, Year: l.Year, Mileage: l.Mileage})
	}

	firstRun := true
	for _, l := range s.Listings {
		if l.SearchID == sr.ID {
			firstRun = false
			break
		}
	}
	newCount, goneCount := 0, 0
	var events []Event
	for _, d := range docs {
		key := sr.ID + ":" + d.ID
		l, exists := s.Listings[key]
		if !exists {
			l = &Listing{Key: key, ID: d.ID, SearchID: sr.ID, FirstSeen: now}
			s.Listings[key] = l
			newCount++
		}
		oldPrice := l.Price
		l.Title, l.URL, l.Image, l.Location = d.Heading, d.URL, d.Image, d.Location
		l.Seller, l.Year, l.Mileage, l.Published = d.DealerSegment, d.Year, d.Mileage, d.Timestamp
		if l.Seller == "" {
			for _, f := range d.Flags {
				if f == "private" {
					l.Seller = "Privat"
				}
			}
		}
		l.Price = d.Price
		l.LastSeen = now
		l.Active = true
		l.GoneAt = time.Time{}
		l.Comparable = comparable(d)
		if len(l.History) == 0 || l.History[len(l.History)-1].P != d.Price {
			l.History = append(l.History, PricePoint{T: now, P: d.Price})
		}
		inRange := d.Price >= sr.MinPrice && (sr.MaxPrice <= 0 || d.Price <= sr.MaxPrice)

		if exists && oldPrice > 0 && d.Price > 0 && d.Price < oldPrice {
			pct := (oldPrice - d.Price) / oldPrice * 100
			if pct >= cfg.DropPct {
				if l.DropFrom < oldPrice || now.Sub(l.DropAt) > 30*24*time.Hour {
					l.DropFrom = oldPrice
				}
				l.DropPct = math.Round((l.DropFrom-d.Price)/l.DropFrom*1000) / 10
				l.DropAt = now
				if inRange && l.Comparable && (l.AlertedDropPrice == 0 || d.Price < l.AlertedDropPrice) && !l.Dismissed {
					l.AlertedDropPrice = d.Price
					events = append(events, Event{Kind: "drop", Listing: *l, Search: sr.Name})
				}
			}
		} else if oldPrice > 0 && d.Price > oldPrice {
			l.DropFrom, l.DropPct = 0, 0
		}

		l.Typical, l.BelowPct, l.PeerCount, l.PeerNote = 0, 0, 0, ""
		if l.Comparable {
			t, n, note := marketTypical(searchPath(sr.URL), d, cfg.MinSamples, now)
			if t == 0 {
				t, n, note = typicalPrice(d, pool, cfg.MinSamples)
			}
			l.Typical, l.PeerCount, l.PeerNote = math.Round(t), n, note
			if t > 0 {
				l.BelowPct = math.Round((t-d.Price)/t*1000) / 10
			}
		}
		wasDeal := l.IsDeal
		l.IsDeal = l.Comparable && inRange && l.Typical > 0 && l.BelowPct >= below
		if l.IsDeal && !wasDeal {
			l.DealSince = now
		}
		if l.IsDeal && !l.AlertedDeal && !l.Dismissed {
			l.AlertedDeal = true
			events = append(events, Event{Kind: "deal", Listing: *l, Search: sr.Name})
		}
	}

	// Mark listings as gone only when they should have been within the pages we read.
	sawAll := total > 0 && len(docs) >= total
	for k, l := range s.Listings {
		if l.SearchID != sr.ID || seenID[l.ID] {
			continue
		}
		inWindow := sawAll || (l.Published > 0 && oldestTS != math.MaxInt64 && l.Published >= oldestTS)
		if l.Active && inWindow {
			l.Active = false
			l.GoneAt = now
			goneCount++
		} else if l.Active && now.Sub(l.LastSeen) > 7*24*time.Hour {
			l.Active = false // not seen for a week; treat as gone
			l.GoneAt = l.LastSeen
		}
		if now.Sub(l.LastSeen) > 120*24*time.Hour {
			delete(s.Listings, k)
		}
	}
	s.recordRun(sr, firstRun, newCount, goneCount, events, now)
	return events
}

func (s *Store) visibleDeals(now time.Time) []*Listing {
	var out []*Listing
	for _, l := range s.Listings {
		if !l.Active || l.Dismissed || s.findSearch(l.SearchID) == nil {
			continue
		}
		if l.IsDeal || (l.DropPct > 0 && now.Sub(l.DropAt) < 21*24*time.Hour) {
			out = append(out, l)
		}
	}
	sort.Slice(out, func(i, j int) bool { return dealTime(out[i]).After(dealTime(out[j])) })
	return out
}

func dealTime(l *Listing) time.Time {
	t := l.DealSince
	if l.DropAt.After(t) {
		t = l.DropAt
	}
	return t
}
