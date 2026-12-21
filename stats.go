package main

import (
	"math"
	"sort"
	"time"
)

// DayStat is one day's record for one search.
type DayStat struct {
	Day    string  `json:"day"` // 2006-01-02
	Active int     `json:"active"`
	Total  int     `json:"total"`
	Median float64 `json:"median"`
	New    int     `json:"new"`
	Gone   int     `json:"gone"`
	Deals  int     `json:"deals"`
	Drops  int     `json:"drops"`
}

const dayFmt = "2006-01-02"

func (s *Store) dayStat(searchID string, day string) *DayStat {
	if s.Stats == nil {
		s.Stats = map[string][]DayStat{}
	}
	list := s.Stats[searchID]
	if n := len(list); n > 0 && list[n-1].Day == day {
		return &s.Stats[searchID][n-1]
	}
	s.Stats[searchID] = append(list, DayStat{Day: day})
	if len(s.Stats[searchID]) > 800 {
		s.Stats[searchID] = s.Stats[searchID][len(s.Stats[searchID])-800:]
	}
	return &s.Stats[searchID][len(s.Stats[searchID])-1]
}

// recordRun adds one check's results to today's record. Call with s.mu held.
func (s *Store) recordRun(sr *Search, firstRun bool, newCount, goneCount int, events []Event, now time.Time) {
	d := s.dayStat(sr.ID, now.Format(dayFmt))
	active := 0
	for _, l := range s.Listings {
		if l.SearchID == sr.ID && l.Active {
			active++
		}
	}
	d.Active, d.Total, d.Median = active, sr.LastTotal, sr.Median
	if !firstRun {
		d.New += newCount
	}
	d.Gone += goneCount
	for _, e := range events {
		if e.Kind == "deal" {
			d.Deals++
		} else {
			d.Drops++
		}
	}
}

// backfillStats rebuilds daily records from listing history (used once, after upgrading).
func (s *Store) backfillStats() {
	if s.Stats == nil {
		s.Stats = map[string][]DayStat{}
	}
	for _, sr := range s.Searches {
		if len(s.Stats[sr.ID]) > 0 {
			continue
		}
		days := map[string]*DayStat{}
		get := func(t time.Time) *DayStat {
			k := t.Format(dayFmt)
			if days[k] == nil {
				days[k] = &DayStat{Day: k}
			}
			return days[k]
		}
		var first time.Time
		for _, l := range s.Listings {
			if l.SearchID == sr.ID && (first.IsZero() || l.FirstSeen.Before(first)) {
				first = l.FirstSeen
			}
		}
		for _, l := range s.Listings {
			if l.SearchID != sr.ID {
				continue
			}
			if l.FirstSeen.Format(dayFmt) != first.Format(dayFmt) {
				get(l.FirstSeen).New++
			}
			if !l.Active && !l.GoneAt.IsZero() {
				get(l.GoneAt).Gone++
			}
			if !l.DealSince.IsZero() {
				get(l.DealSince).Deals++
			}
			if !l.DropAt.IsZero() {
				get(l.DropAt).Drops++
			}
		}
		if !sr.LastRun.IsZero() {
			d := get(sr.LastRun)
			d.Total, d.Median = sr.LastTotal, sr.Median
			for _, l := range s.Listings {
				if l.SearchID == sr.ID && l.Active {
					d.Active++
				}
			}
		}
		var list []DayStat
		for _, d := range days {
			list = append(list, *d)
		}
		sort.Slice(list, func(i, j int) bool { return list[i].Day < list[j].Day })
		s.Stats[sr.ID] = list
	}
}

// StatsView is everything the Statistics tab draws.
type StatsView struct {
	Days        []string
	Active      []float64 // listings for sale (NaN = no data that day)
	Median      []float64
	New         []float64
	Gone        []float64
	Prices      []float64 // current prices of comparable listings for sale
	DaysOnMkt   []float64 // for listings that went in the period
	ActiveNow   int
	NewSum      int
	GoneSum     int
	DealsSum    int
	DropsSum    int
	MedianNow   float64
	MedianStart float64
	MedianN     []int   // listings behind each Median value
	WeekChange  float64 // raw median, last week against the first (−0.03 = 3 % lower)
	WeekSteady  bool    // the change is inside the normal wobble
	WeekOK      bool
	MedianDays  float64 // median days on FINN of listings that went in the period
	OneSearch   bool
}

// buildStats aggregates the last `days` days for one search ("" = all searches).
// Call with s.mu held.
func (s *Store) buildStats(searchID string, days int, now time.Time) StatsView {
	v := StatsView{OneSearch: searchID != ""}
	start := now.AddDate(0, 0, -(days - 1))
	idx := map[string]int{}
	for i := 0; i < days; i++ {
		d := start.AddDate(0, 0, i).Format(dayFmt)
		idx[d] = i
		v.Days = append(v.Days, d)
	}
	nan := math.NaN()
	fill := func() []float64 {
		a := make([]float64, days)
		for i := range a {
			a[i] = nan
		}
		return a
	}
	v.Active, v.Median, v.New, v.Gone = fill(), fill(), make([]float64, days), make([]float64, days)
	for _, sr := range s.Searches {
		if searchID != "" && sr.ID != searchID {
			continue
		}
		last := -1.0
		for _, d := range s.Stats[sr.ID] {
			i, ok := idx[d.Day]
			if !ok {
				if d.Day < v.Days[0] && d.Active > 0 {
					last = float64(d.Active)
				}
				continue
			}
			v.New[i] += float64(d.New)
			v.Gone[i] += float64(d.Gone)
			v.DealsSum += d.Deals
			v.DropsSum += d.Drops
			if d.Active > 0 || d.Total > 0 {
				if math.IsNaN(v.Active[i]) {
					v.Active[i] = 0
				}
				v.Active[i] += float64(d.Active)
			}
			if searchID != "" && d.Median > 0 {
				v.Median[i] = d.Median
			}
		}
		_ = last
	}
	for i := range v.New {
		v.NewSum += int(v.New[i])
		v.GoneSum += int(v.Gone[i])
	}
	var dom []float64
	for _, l := range s.Listings {
		if searchID != "" && l.SearchID != searchID {
			continue
		}
		if s.findSearch(l.SearchID) == nil {
			continue
		}
		if l.Active {
			v.ActiveNow++
			if l.Comparable && searchID != "" {
				v.Prices = append(v.Prices, l.Price)
			}
		} else if !l.GoneAt.IsZero() && !l.GoneAt.Before(start) {
			dd := l.GoneAt.Sub(l.FirstSeen).Hours() / 24
			if dd >= 0 {
				dom = append(dom, dd)
			}
		}
	}
	v.DaysOnMkt = dom
	v.MedianDays = median(dom)
	if searchID != "" {
		v.WeekChange, v.WeekSteady, v.WeekOK = weekChange(v.Median, 1)
		v.MedianNow = median(v.Prices)
		for _, m := range v.Median {
			if !math.IsNaN(m) {
				v.MedianStart = m
				break
			}
		}
	}
	return v
}
