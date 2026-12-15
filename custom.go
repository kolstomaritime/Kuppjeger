package main

// Statistics the user puts together: a measure, split by something, on the
// listings the filters above choose. Saved in builder.json and shown as charts
// next to the built-in ones (chart id "u:<ID>").

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

type CustomStat struct {
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	Measure string  `json:"measure"` // Y: what is measured
	Split   string  `json:"split"`   // X: what it is split by, or "x:…" a number of each listing
	XMin    float64 `json:"xMin,omitempty"`
	XMax    float64 `json:"xMax,omitempty"` // 0 = from the data
}

// numeric X choices: a number of each listing ("x:km"). Shown as dots (one
// per listing) or put into intervals for bars, lines and tables.
var numericSplits = []statChoice{
	{"x:km", "Kilometres (each listing)", ""},
	{"x:age", "Age in years (each listing)", ""},
	{"x:hp", "Horsepower (each listing)", ""},
	{"x:price", "Asking price (each listing)", ""},
	{"x:kg", "Weight (each listing)", ""},
	{"x:len", "Length in feet (each listing, boats)", ""},
}

func isNumericSplit(s string) bool { return strings.HasPrefix(s, "x:") }

// xValue is a listing's number for a numeric X.
func xValue(split string, r *MarketRec, now time.Time) (float64, bool) {
	switch split {
	case "x:km":
		return float64(r.Km), r.Km > 0
	case "x:age":
		return float64(now.Year() - r.Year), r.Year > 1900 && r.Year <= now.Year()
	case "x:hp":
		return float64(r.HP), r.HP > 0
	case "x:price":
		return r.Price, r.Price > 0
	case "x:kg":
		kg := r.VVKg
		if kg == 0 {
			kg = r.AdKg
		}
		return float64(kg), kg > 0
	case "x:len":
		return r.Len, r.Len > 0
	}
	return 0, false
}

// xFmt formats a numeric X.
func xFmt(split string) func(float64) string {
	switch split {
	case "x:km":
		return func(f float64) string { return shortNum(f) + " km" }
	case "x:age":
		return func(f float64) string { return fmt.Sprintf("%.0f yr", f) }
	case "x:hp":
		return func(f float64) string { return fmt.Sprintf("%.0f hp", f) }
	case "x:price":
		return func(f float64) string { return shortKr(f) }
	case "x:kg":
		return func(f float64) string { return shortNum(f) + " kg" }
	case "x:len":
		return func(f float64) string { return fmt.Sprintf("%.0f ft", f) }
	}
	return func(f float64) string { return fmt.Sprintf("%.0f", f) }
}

// shortNum: 127000 → "127k", 950 → "950".
func shortNum(f float64) string {
	switch a := math.Abs(f); {
	case a >= 1e6:
		return strings.Replace(fmt.Sprintf("%.1fM", f/1e6), ".", ",", 1)
	case a >= 1e4:
		return fmt.Sprintf("%.0fk", f/1e3)
	case a >= 1e3:
		return strings.Replace(fmt.Sprintf("%.1fk", f/1e3), ".", ",", 1)
	}
	return fmt.Sprintf("%.0f", f)
}

// yValue is a listing's own value of a measure, for measures that have one
// (dots need it); false for measures of a group (count, value lost…).
func yValue(measure string, r *MarketRec, ma *marketAnalysis, now time.Time) (float64, bool) {
	switch measure {
	case "price":
		return r.Price, r.Price > 0
	case "km":
		return float64(r.Km), r.Km > 0
	case "kmyear":
		age := float64(now.Year()-r.Year) + 0.5
		return float64(r.Km) / age, r.Km > 0 && r.Year > 1900 && r.Year <= now.Year()
	case "power":
		return float64(r.HP), r.HP > 0
	case "weight":
		kg := r.VVKg
		if kg == 0 {
			kg = r.AdKg
		}
		return float64(kg), kg > 0
	case "perhp":
		return r.Price / float64(r.HP), r.HP > 20 && r.Price > 0
	case "kgperhp":
		return float64(r.VVKg) / float64(r.HP), r.VVKg > 0 && r.HP > 5
	case "perft":
		return r.Price / r.Len, r.Len >= 8 && r.Price > 0 && !r.NoEngine
	case "owners":
		return float64(r.Owners), r.Owners > 0
	case "days":
		fc := ma.firstOfChain(r)
		return float64(r.Gone - fc), r.Gone > fc
	}
	return 0, false
}

// perListing: the measure is a number each listing has (so it can be dots).
func perListing(measure string) bool {
	switch measure {
	case "price", "km", "kmyear", "power", "weight", "perhp", "kgperhp", "perft", "owners", "days":
		return true
	}
	return false
}

// niceStep rounds a step up to 1, 2, 2.5 or 5 × a power of ten.
func niceStep(raw float64) float64 {
	if raw <= 0 {
		return 1
	}
	p := math.Pow(10, math.Floor(math.Log10(raw)))
	for _, m := range []float64{1, 2, 2.5, 5, 10} {
		if raw <= m*p {
			return m * p
		}
	}
	return 10 * p
}

// numericResult works out a numeric X: intervals with the measure in each,
// and (for a measure each listing has) the listings as dots with a trend.
func numericResult(sp CustomStat, recs []*MarketRec, ma *marketAnalysis, now time.Time) *CustomResult {
	res := &CustomResult{Unit: customUnit(sp.Measure), Numeric: true}
	var xs []float64
	for _, r := range recs {
		if x, ok := xValue(sp.Split, r, now); ok {
			xs = append(xs, x)
		}
	}
	if len(xs) < 3 {
		return res
	}
	sort.Float64s(xs)
	lo, hi := xs[len(xs)*2/100], xs[len(xs)*98/100]
	if sp.XMin != 0 || sp.XMax != 0 {
		lo, hi = sp.XMin, sp.XMax
	}
	if hi <= lo {
		hi = lo + 1
	}
	step := niceStep((hi - lo) / 12)
	start := math.Floor(lo/step) * step
	nb := int(math.Ceil((hi-start)/step)) + 0
	nb = max(1, min(nb, 40))
	res.XLo, res.XHi = start, start+float64(nb)*step
	f := xFmt(sp.Split)
	bins := make([][]*MarketRec, nb)
	var pts []ScatterPoint
	type keyed struct {
		h uint32
		p ScatterPoint
	}
	var all []keyed
	one := perListing(sp.Measure)
	for _, r := range recs {
		x, ok := xValue(sp.Split, r, now)
		if !ok || x < res.XLo || x >= res.XHi {
			continue
		}
		b := min(int((x-start)/step), nb-1)
		bins[b] = append(bins[b], r)
		if one {
			if y, ok := yValue(sp.Measure, r, ma, now); ok {
				all = append(all, keyed{fnv32(r.ID), ScatterPoint{x, y}})
			}
		}
	}
	// at most 2 500 dots: always the same ones for the same listings
	if len(all) > 2500 {
		sort.Slice(all, func(i, j int) bool { return all[i].h < all[j].h })
		all = all[:2500]
	}
	for _, k := range all {
		pts = append(pts, k.p)
	}
	res.Points = pts
	for b := 0; b < nb; b++ {
		a, z := start+float64(b)*step, start+float64(b+1)*step
		res.Labels = append(res.Labels, f(a)+"–"+strings.TrimLeft(f(z), " "))
		res.Vals = append(res.Vals, measureOf(sp.Measure, bins[b], ma, now))
		res.N = append(res.N, len(bins[b]))
		res.Keys = append(res.Keys, "")
		res.Starts = append(res.Starts, a)
		if one { // the trend: the middle value of each interval
			var ys []float64
			for _, r := range bins[b] {
				if y, ok := yValue(sp.Measure, r, ma, now); ok {
					ys = append(ys, y)
				}
			}
			if len(ys) >= 3 {
				res.Trend = append(res.Trend, ScatterPoint{(a + z) / 2, median(ys)})
			}
		}
	}
	return res
}

func fnv32(s string) uint32 {
	h := uint32(2166136261)
	for i := 0; i < len(s); i++ {
		h ^= uint32(s[i])
		h *= 16777619
	}
	return h
}

type statChoice struct{ Key, Name, Help string }

var customMeasures = []statChoice{
	{"perkm", "Value lost per 1 000 km", "How much the price drops for every 1 000 km driven, comparing listings of the same model and year."},
	{"peryear", "Value lost per year", "How much the price drops (%) for each year older, comparing listings of the same model."},
	{"price", "Median asking price", "The middle asking price of the listings for sale."},
	{"count", "Number for sale", "How many listings are for sale now."},
	{"km", "Median kilometres", "The middle mileage of the listings for sale."},
	{"kmyear", "Kilometres per year", "Mileage divided by the vehicle's age (median)."},
	{"days", "Days on FINN before gone", "Median days from listed to gone, for listings that went in the period."},
	{"perhp", "Price per horsepower", "Asking price divided by horsepower (median). Horsepower from the ad, or from Statens vegvesen."},
	{"power", "Horsepower", "Median engine power (hp), from the ad or Statens vegvesen."},
	{"weight", "Weight", "Median kerb weight (kg) from Statens vegvesen."},
	{"kgperhp", "Weight per horsepower", "Kerb weight divided by horsepower (median) – lower is livelier."},
	{"perft", "Price per foot (boats)", "Asking price divided by length in feet (median), boats sold with an engine."},
	{"owners", "Number of owners", "Median number of owners, from the ad pages."},
	{"private", "Share sold privately", "Share of the listings for sale that private sellers have (%)."},
}

var customSplits = []statChoice{
	{"year", "Model year", ""},
	{"make", "Make", ""},
	{"model", "Model", ""},
	{"kmband", "Kilometres", ""},
	{"type", "Type", ""},
	{"seller", "Seller", ""},
	{"fuel", "Fuel", ""},
	{"gear", "Gearbox", ""},
	{"owners", "Number of owners", ""},
	{"month", "Month listed", ""},
	{"power", "Horsepower", ""},
	{"engine", "Engine make (boats)", ""},
	{"material", "Hull material (boats)", ""},
	{"enginetype", "Engine type (boats)", ""},
	{"none", "Nothing (one number)", ""},
}

func choiceName(list []statChoice, key string) string {
	for _, c := range list {
		if c.Key == key {
			return c.Name
		}
	}
	return key
}

// CustomResult is a computed custom statistic.
type CustomResult struct {
	Labels []string
	Vals   []float64 // NaN = too few
	N      []int
	Keys   []string // what a click filters on ("year:2016", "make:yamaha", "seg:private"; "" = nothing)
	// numeric X ("x:km"): the listings as dots and the trend through them
	Numeric  bool
	Starts   []float64 // where each interval starts (to line up several selections)
	Points   []ScatterPoint
	Trend    []ScatterPoint
	XLo, XHi float64
	Unit     string // "kr", "%", "km", "" (count / plain number), "days"
}

// userStats are the user's own statistics (from builder.json), kept here so
// the chart code can find them by id. Set from the UI thread.
var userStats []CustomStat

func setUserStats(s []CustomStat) { userStats = append([]CustomStat(nil), s...) }

func userStat(chartID string) (CustomStat, bool) {
	id, ok := strings.CutPrefix(chartID, "u:")
	if !ok {
		return CustomStat{}, false
	}
	for _, s := range userStats {
		if s.ID == id {
			return s, true
		}
	}
	return CustomStat{}, false
}

// defaultStatName names a statistic from its parts.
func defaultStatName(measure, split string) string {
	if split == "none" || split == "" {
		return choiceName(customMeasures, measure)
	}
	return choiceName(customMeasures, measure) + " by " + strings.ToLower(choiceName(customSplits, split))
}

// customUnit is the unit of a measure.
func customUnit(measure string) string {
	switch measure {
	case "perkm", "price", "perhp", "perft":
		return "kr"
	case "peryear", "private":
		return "%"
	case "km", "kmyear":
		return "km"
	case "power":
		return "hp"
	case "weight":
		return "kg"
	case "days":
		return "days"
	}
	return ""
}

// customFmt formats a value of a measure.
func customFmt(measure string) func(float64) string {
	switch customUnit(measure) {
	case "kr":
		return func(f float64) string {
			if math.Abs(f) < 10000 {
				return groupDigits(fmt.Sprintf("%.0f", f), false) + " kr"
			}
			return shortKr(f)
		}
	case "%":
		return func(f float64) string { return strings.Replace(fmt.Sprintf("%.1f %%", f), ".", ",", 1) }
	case "km":
		return func(f float64) string { return groupDigits(fmt.Sprintf("%.0f", f), false) + " km" }
	case "days":
		return func(f float64) string { return fmt.Sprintf("%.0f d", f) }
	case "hp":
		return func(f float64) string { return fmt.Sprintf("%.0f hp", f) }
	case "kg":
		return func(f float64) string { return groupDigits(fmt.Sprintf("%.0f", f), false) + " kg" }
	}
	if measure == "kgperhp" {
		return func(f float64) string { return strings.Replace(fmt.Sprintf("%.1f kg/hp", f), ".", ",", 1) }
	}
	if measure == "owners" {
		return func(f float64) string { return strings.Replace(fmt.Sprintf("%.1f", f), ".", ",", 1) }
	}
	return func(f float64) string { return groupDigits(fmt.Sprintf("%.0f", f), false) }
}

// customStats works out each spec. act: for sale now; gone: went in the period.
func customStats(specs []CustomStat, act, gone []*MarketRec, ma *marketAnalysis, now time.Time, bandEdges []int, bandLabels []string) map[string]*CustomResult {
	out := map[string]*CustomResult{}
	makeNames, modelNames := nameCounter{}, nameCounter{}
	for _, r := range act {
		in := ma.info[r]
		makeNames.add(in.MakeKey, r.Make, 1)
		modelNames.add(in.MakeKey+"|"+in.Family, r.Make+" "+r.model(), 1)
	}
	for _, sp := range specs {
		recs := act
		if sp.Measure == "days" {
			recs = gone
		}
		if isNumericSplit(sp.Split) {
			out[sp.ID] = numericResult(sp, recs, ma, now)
			continue
		}
		groupOf := splitter(sp.Split, ma, now, bandEdges, bandLabels, makeNames, modelNames)
		groups := map[string][]*MarketRec{}
		for _, r := range recs {
			if g, ok := groupOf(r); ok {
				groups[g.key] = append(groups[g.key], r)
			}
		}
		order := splitOrder(sp.Split, groups, groupOf)
		res := &CustomResult{Unit: customUnit(sp.Measure)}
		for _, k := range order {
			rs := groups[k]
			label := k
			if len(rs) > 0 {
				g, _ := groupOf(rs[0])
				label = g.name
			}
			res.Labels = append(res.Labels, label)
			res.Vals = append(res.Vals, measureOf(sp.Measure, rs, ma, now))
			res.N = append(res.N, len(rs))
			key := ""
			switch sp.Split {
			case "year":
				key = "year:" + k
			case "make":
				key = "make:" + k
			case "seller":
				key = "seg:" + k
			}
			res.Keys = append(res.Keys, key)
		}
		out[sp.ID] = res
	}
	return out
}

type splitGroup struct {
	key, name string
	order     float64 // for splits with a natural order
}

func splitter(split string, ma *marketAnalysis, now time.Time, bandEdges []int, bandLabels []string, makeNames, modelNames nameCounter) func(r *MarketRec) (splitGroup, bool) {
	return func(r *MarketRec) (splitGroup, bool) {
		in := ma.info[r]
		switch split {
		case "year":
			if r.Year < 1900 {
				return splitGroup{}, false
			}
			return splitGroup{fmt.Sprint(r.Year), fmt.Sprint(r.Year), float64(r.Year)}, true
		case "make":
			return splitGroup{in.MakeKey, orStr(makeNames.best(in.MakeKey), r.Make), 0}, true
		case "model":
			k := in.MakeKey + "|" + in.Family
			return splitGroup{k, orStr(modelNames.best(k), r.model()), 0}, true
		case "kmband":
			if r.Km <= 0 || len(bandEdges) == 0 {
				return splitGroup{}, false
			}
			for b := len(bandEdges) - 1; b >= 0; b-- {
				if r.Km >= bandEdges[b] {
					return splitGroup{bandLabels[b], bandLabels[b], float64(b)}, true
				}
			}
		case "type":
			t := orStr(r.Cls, "Not sorted yet")
			if r.Body != "" {
				t += " › " + r.Body
			}
			return splitGroup{t, t, 0}, true
		case "seller":
			switch {
			case in.New:
				return splitGroup{"new", "New", 0}, true
			case in.Dealer:
				return splitGroup{"dealer", "Used, dealer", 1}, true
			}
			return splitGroup{"private", "Used, private", 2}, true
		case "fuel":
			if r.Fuel == "" {
				return splitGroup{}, false
			}
			return splitGroup{strings.ToLower(r.Fuel), calmCaps(r.Fuel), 0}, true
		case "gear":
			if r.Gear == "" {
				return splitGroup{}, false
			}
			return splitGroup{strings.ToLower(r.Gear), calmCaps(r.Gear), 0}, true
		case "owners":
			if r.Owners <= 0 {
				return splitGroup{}, false
			}
			n := min(r.Owners, 5)
			name := fmt.Sprintf("%d owners", n)
			if n == 1 {
				name = "1 owner"
			} else if n == 5 {
				name = "5 or more"
			}
			return splitGroup{fmt.Sprint(n), name, float64(n)}, true
		case "power":
			if r.HP <= 0 {
				return splitGroup{}, false
			}
			edges := []int{0, 50, 100, 150, 200, 300, 400}
			b := 0
			for i, e := range edges {
				if r.HP >= e {
					b = i
				}
			}
			name := fmt.Sprintf("%d+ hp", edges[b])
			if b < len(edges)-1 {
				name = fmt.Sprintf("%d–%d hp", edges[b], edges[b+1]-1)
			}
			return splitGroup{fmt.Sprint(b), name, float64(b)}, true
		case "engine":
			if r.Engine == "" {
				return splitGroup{}, false
			}
			m := engineMake(r.Engine)
			return splitGroup{strings.ToLower(m), m, 0}, true
		case "material":
			if r.Material == "" {
				return splitGroup{}, false
			}
			return splitGroup{strings.ToLower(r.Material), calmCaps(r.Material), 0}, true
		case "enginetype":
			switch {
			case r.NoEngine:
				return splitGroup{"none", "No engine included", 0}, true
			case r.Motor == "":
				return splitGroup{}, false
			}
			return splitGroup{strings.ToLower(r.Motor), calmCaps(r.Motor), 0}, true
		case "month":
			t := dayTime(r.First)
			return splitGroup{t.Format("2006-01"), t.Format("Jan 06"), float64(t.Year()*12 + int(t.Month()))}, true
		default: // none
			return splitGroup{"all", "All", 0}, true
		}
		return splitGroup{}, false
	}
}

// splitOrder: natural order where there is one, else the 15 biggest groups.
func splitOrder(split string, groups map[string][]*MarketRec, groupOf func(*MarketRec) (splitGroup, bool)) []string {
	var keys []string
	for k := range groups {
		keys = append(keys, k)
	}
	switch split {
	case "year", "kmband", "seller", "owners", "month", "power":
		ord := map[string]float64{}
		for k, rs := range groups {
			g, _ := groupOf(rs[0])
			ord[k] = g.order
		}
		sort.Slice(keys, func(i, j int) bool { return ord[keys[i]] < ord[keys[j]] })
		if split == "year" && len(keys) > 25 { // the newest 25 years
			keys = keys[len(keys)-25:]
		}
		return keys
	}
	sort.Slice(keys, func(i, j int) bool {
		if len(groups[keys[i]]) != len(groups[keys[j]]) {
			return len(groups[keys[i]]) > len(groups[keys[j]])
		}
		return keys[i] < keys[j]
	})
	if len(keys) > 15 {
		keys = keys[:15]
	}
	return keys
}

// measureOf works out one measure for one group of listings (NaN = too few).
func measureOf(measure string, rs []*MarketRec, ma *marketAnalysis, now time.Time) float64 {
	nan := math.NaN()
	collect := func(f func(r *MarketRec) (float64, bool)) []float64 {
		var vs []float64
		for _, r := range rs {
			if v, ok := f(r); ok {
				vs = append(vs, v)
			}
		}
		return vs
	}
	med := func(vs []float64) float64 {
		if len(vs) < 3 {
			return nan
		}
		return median(vs)
	}
	switch measure {
	case "count":
		return float64(len(rs))
	case "price":
		return med(collect(func(r *MarketRec) (float64, bool) { return r.Price, r.Price > 0 }))
	case "km":
		return med(collect(func(r *MarketRec) (float64, bool) { return float64(r.Km), r.Km > 0 }))
	case "kmyear":
		y := now.Year()
		return med(collect(func(r *MarketRec) (float64, bool) {
			age := float64(y-r.Year) + 0.5
			return float64(r.Km) / age, r.Km > 0 && r.Year > 1900 && r.Year <= y
		}))
	case "days":
		return med(collect(func(r *MarketRec) (float64, bool) {
			fc := ma.firstOfChain(r)
			return float64(r.Gone - fc), r.Gone > fc
		}))
	case "perhp":
		return med(collect(func(r *MarketRec) (float64, bool) { return r.Price / float64(r.HP), r.HP > 20 }))
	case "owners":
		return med(collect(func(r *MarketRec) (float64, bool) { return float64(r.Owners), r.Owners > 0 }))
	case "power":
		return med(collect(func(r *MarketRec) (float64, bool) { return float64(r.HP), r.HP > 0 }))
	case "weight":
		return med(collect(func(r *MarketRec) (float64, bool) { return float64(r.VVKg), r.VVKg > 0 }))
	case "kgperhp":
		return med(collect(func(r *MarketRec) (float64, bool) { return float64(r.VVKg) / float64(r.HP), r.VVKg > 0 && r.HP > 5 }))
	case "perft":
		return med(collect(func(r *MarketRec) (float64, bool) { return r.Price / r.Len, r.Len >= 8 && r.Price > 0 && !r.NoEngine }))
	case "private":
		if len(rs) < 3 {
			return nan
		}
		p := 0
		for _, r := range rs {
			if in := ma.info[r]; !in.New && !in.Dealer {
				p++
			}
		}
		return 100 * float64(p) / float64(len(rs))
	case "perkm":
		// within each model and year, how price moves with km (pooled slope)
		slope, n := pooledSlope(rs, ma, func(r *MarketRec) string {
			in := ma.info[r]
			return fmt.Sprintf("%s|%s|%d", in.MakeKey, in.Family, r.Year)
		}, func(r *MarketRec) (float64, float64, bool) {
			return float64(r.Km), r.Price, r.Km > 0 && r.Year > 1900 && r.Price > 0
		})
		if n < 8 {
			return nan
		}
		return -slope * 1000
	case "peryear":
		slope, n := pooledSlope(rs, ma, func(r *MarketRec) string {
			in := ma.info[r]
			return in.MakeKey + "|" + in.Family
		}, func(r *MarketRec) (float64, float64, bool) {
			return float64(r.Year), math.Log(r.Price), r.Year > 1900 && r.Price > 0 && !ma.info[r].New
		})
		if n < 8 {
			return nan
		}
		return (1 - math.Exp(-slope)) * 100
	}
	return nan
}

// pooledSlope fits y = a_group + b·x over all groups (each group with 3 or
// more points and some spread in x) and gives b and the number of points used.
func pooledSlope(rs []*MarketRec, ma *marketAnalysis, groupKey func(*MarketRec) string, xy func(*MarketRec) (float64, float64, bool)) (float64, int) {
	type pt struct{ x, y float64 }
	groups := map[string][]pt{}
	for _, r := range rs {
		if x, y, ok := xy(r); ok {
			k := groupKey(r)
			groups[k] = append(groups[k], pt{x, y})
		}
	}
	var sxy, sxx float64
	n := 0
	for _, ps := range groups {
		if len(ps) < 3 {
			continue
		}
		var mx, my float64
		for _, p := range ps {
			mx += p.x
			my += p.y
		}
		mx /= float64(len(ps))
		my /= float64(len(ps))
		var gxx float64
		for _, p := range ps {
			gxx += (p.x - mx) * (p.x - mx)
		}
		if gxx == 0 {
			continue
		}
		for _, p := range ps {
			sxy += (p.x - mx) * (p.y - my)
			sxx += (p.x - mx) * (p.x - mx)
		}
		n += len(ps)
	}
	if sxx == 0 {
		return 0, 0
	}
	return sxy / sxx, n
}

// engineMake: the make of a boat engine, without the model ("Volvo Penta
// MD2B" → "Volvo Penta", "Yamaha F100" → "Yamaha").
func engineMake(s string) string {
	var out []string
	for _, w := range strings.Fields(s) {
		if strings.ContainsAny(w, "0123456789") {
			break
		}
		out = append(out, w)
		if len(out) == 2 {
			break
		}
	}
	if len(out) == 2 && !strings.EqualFold(out[0], "Volvo") && !strings.EqualFold(out[0], "Mercury") {
		out = out[:1] // "Mercury Mercruiser" and "Volvo Penta" keep two words
	}
	if len(out) == 0 {
		return calmCaps(s)
	}
	return calmCaps(strings.Join(out, " "))
}
