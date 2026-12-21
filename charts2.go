//go:build windows

package main

// Markedsloggen's chart engine. Each chart is a data set (one or more
// series, up to four when comparing) drawn in a form the user picks: line,
// bars, horizontal bars, pie, table or dots. Charts can open in their own
// windows. Click targets (form switch, open-in-window, comparison chips) are
// remembered at paint time and handled on mouse clicks.

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"unsafe"
)

// seriesView is one line in a comparison: what was asked for, and its numbers.
type seriesView struct {
	Spec  SeriesSpec
	Label string
	Color uint32
	V     SweepView
}

// compareColors are the comparison colours (blue, coral, teal, purple).
var compareColors = []uint32{rgb(55, 138, 221), rgb(216, 90, 48), rgb(29, 158, 117), rgb(127, 119, 221)}

// chart forms
const (
	fLine  = "line"
	fBars  = "bars"
	fHBars = "hbars"
	fPie   = "pie"
	fTable = "table"
	fDots  = "dots"
	fBox   = "box"
	fHeat  = "heat"
)

var formNames = map[string]string{fLine: "Line", fBars: "Bars", fHBars: "Bars across", fPie: "Pie", fTable: "Table", fDots: "Dots", fBox: "Range", fHeat: "Map"}

type dsSeries struct {
	Name  string
	Color uint32
	Vals  []float64 // NaN = no data
	N     []int     // listings behind each value (nil = not counted)
}

// dataset is what one chart shows, independent of how it's drawn.
type dataset struct {
	Title, Note string
	Time        bool     // labels are days (line charts get a date axis)
	Labels      []string // x categories or days
	Series      []dsSeries
	Fmt         func(float64) string
	Money       bool
	Empty       string
	Points      [][]ScatterPoint // dots, per series
	PointColors []uint32
	Trend       [][]ScatterPoint     // a line through the dots, per series
	XFmt        func(float64) string // the dots' X axis (nil = km)
	XLo, XHi    float64              // the dots' X range (0, 0 = from the data)
	Rows        [][]string           // table-only charts
	RowColors   []uint32
	Forms       []string       // allowed forms, first is the default
	Legend      bool           // show series names
	Boxes       [][][5]float64 // range charts: per series, per label: p10, p25, median, p75, p90 (NaN = none)
	Heat        [][]float64    // price map: rows (HeatRows) × columns (Labels); 0 = too few
	HeatRows    []string
	Keys        []string                 // what clicking a label filters on (parallel to Labels)
	Click       func(label int, row int) // set by the page: what a click on a bar/slice/cell does
	Insight     string                   // a plain-text conclusion, shown under the title
	Diverge     bool                     // values are ± around zero: bars go up and down, zero is a value
	FromZero    bool                     // a count: lines start their axis at 0 too
}

// n rules for medians: fewer than nTooFew shows nothing, fewer than nFew is faded
const (
	nTooFew = 5
	nFew    = 20
)

func seriesN(s dsSeries, i int) int {
	if s.N == nil || i >= len(s.N) {
		return -1
	}
	return s.N[i]
}

func countFmt(f float64) string { return groupDigits(fmt.Sprintf("%.0f", f), false) }

// hitArea is a clickable spot on the canvas.
type hitArea struct {
	r  RECT
	fn func()
}

// ---------------------------------------------------------------- data sets

func histCounts(vals, edges []float64, n int) []float64 {
	out := make([]float64, n)
	for _, v := range vals {
		for b := len(edges) - 1; b >= 0; b-- {
			if v >= edges[b] {
				out[b]++
				break
			}
		}
	}
	return out
}

// marketDataset builds the data for one chart from the (compared) series.
func marketDataset(id string, ss []seriesView, t *Theme) dataset {
	one := len(ss) == 1
	green := mix(t.Accent, rgb(34, 160, 90), 0.75)
	orange := mix(t.Accent, rgb(230, 120, 40), 0.85)
	purple := mix(t.Accent, rgb(140, 90, 200), 0.6)
	col := func(i int, single uint32) uint32 {
		if one {
			return single
		}
		return ss[i].Color
	}
	nan := math.NaN()
	ds := dataset{Legend: !one, Fmt: countFmt}
	if sp, ok := userStat(id); ok {
		customDataset(&ds, sp, ss, col, t)
		return ds
	}
	v0 := ss[0].V
	perSeries := func(single uint32, get func(v *SweepView) []float64) {
		for i := range ss {
			ds.Series = append(ds.Series, dsSeries{ss[i].Label, col(i, single), get(&ss[i].V), nil})
		}
	}
	// union of categorical keys (years, ages) across series
	union := func(get func(v *SweepView) map[string]float64, order func(a, b string) bool) {
		keys := map[string]bool{}
		maps := make([]map[string]float64, len(ss))
		for i := range ss {
			maps[i] = get(&ss[i].V)
			for k := range maps[i] {
				keys[k] = true
			}
		}
		for k := range keys {
			ds.Labels = append(ds.Labels, k)
		}
		sort.Slice(ds.Labels, func(i, j int) bool { return order(ds.Labels[i], ds.Labels[j]) })
		for i := range ss {
			vals := make([]float64, len(ds.Labels))
			for j, k := range ds.Labels {
				if x, ok := maps[i][k]; ok {
					vals[j] = x
				} else {
					vals[j] = nan
				}
			}
			ds.Series = append(ds.Series, dsSeries{ss[i].Label, col(i, green), vals, nil})
		}
	}
	// labelN gives each series the counts behind its labels
	labelN := func(get func(v *SweepView) map[string]int) {
		for si := range ds.Series {
			if si >= len(ss) {
				break
			}
			n := get(&ss[si].V)
			ds.Series[si].N = make([]int, len(ds.Labels))
			for i, l := range ds.Labels {
				ds.Series[si].N[i] = n[l]
			}
		}
	}
	numOrder := func(a, b string) bool {
		x, _ := strconv.Atoi(strings.TrimPrefix(a, "'"))
		y, _ := strconv.Atoi(strings.TrimPrefix(b, "'"))
		return x < y
	}
	switch id {
	case "active":
		ds.Title, ds.Note, ds.Time, ds.Labels, ds.FromZero = "Listings for sale", "from each sweep", true, v0.Days, true
		ds.Forms, ds.Empty = []string{fLine, fBars, fTable}, "No data yet – it builds up over time."
		perSeries(t.Accent, func(v *SweepView) []float64 { return v.Active })
	case "median":
		// like with like where the model allows: "the same kind of car"
		ds.Time, ds.Labels, ds.Money, ds.Fmt = true, v0.Days, true, shortKr
		ds.Forms, ds.Empty = []string{fLine, fBars, fTable}, "No data yet – it builds up over time."
		sameAny := false
		var raw []string
		for i := range ss {
			v := &ss[i].V
			if v.Same.Cars > 0 {
				sameAny = true
				ds.Series = append(ds.Series, dsSeries{ss[i].Label, col(i, green), v.Same.Vals, v.Same.N})
			} else {
				raw = append(raw, ss[i].Label)
				ds.Series = append(ds.Series, dsSeries{ss[i].Label, col(i, green), maskFew(v.Median, v.MedianN), v.MedianN})
			}
		}
		switch {
		case !sameAny:
			ds.Title, ds.Note = "Median asking price", "of what is listed – the mix of cars changes"
		case one:
			ds.Title = "Price of the same kind of car"
			ds.Note = fmt.Sprintf("adjusted to a %d with %s km · asking prices", v0.Same.RefYear, groupDigits(fmt.Sprint(v0.Same.RefKm), false))
			if v0.Same.RefKm == 0 {
				ds.Note = fmt.Sprintf("adjusted to a %d · asking prices", v0.Same.RefYear)
			}
		default:
			ds.Title, ds.Note = "Price of the same kind of car", "each group adjusted to its typical model year and km · asking prices"
			if len(raw) > 0 {
				ds.Note += " · too few to adjust: " + strings.Join(raw, ", ") + " (plain median)"
			}
		}
	case "newgone":
		ds.Time, ds.Labels, ds.Forms, ds.Empty = true, v0.Days, []string{fBars, fLine, fTable}, "No data yet."
		if one {
			ds.Title, ds.Legend = "New and sold", true
			ds.Series = []dsSeries{{"new", t.Accent, v0.New, nil}, {"sold/removed", orange, v0.Gone, nil}}
		} else {
			ds.Title, ds.Note = "New listings", "per day"
			perSeries(t.Accent, func(v *SweepView) []float64 { return v.New })
		}
	case "spread":
		ds.Title, ds.Note = "Price spread now", "% under / over the median"
		ds.Labels = []string{"−50", "−25", "−10", "±10", "+10", "+25", "+50"}
		ds.Forms, ds.Empty = []string{fBars, fPie, fLine, fTable}, "No prices yet."
		perSeries(purple, func(v *SweepView) []float64 {
			if len(v.Prices) == 0 {
				return nil
			}
			m := median(v.Prices)
			var edges []float64
			for _, f := range []float64{0, 0.5, 0.75, 0.9, 1.1, 1.25, 1.5} {
				edges = append(edges, m*f)
			}
			return histCounts(v.Prices, edges, 7)
		})
	case "year":
		ds.Title, ds.Note, ds.Money, ds.Fmt = "Median price by model year", "for sale, 3 or more per year", true, shortKr
		ds.Forms, ds.Empty = []string{fBars, fLine, fTable}, "No model years in this data."
		if !one {
			ds.Forms = []string{fLine, fBars, fTable}
		}
		union(func(v *SweepView) map[string]float64 {
			m := map[string]float64{}
			for _, y := range v.ByYear {
				m[fmt.Sprintf("'%02d", y.Year%100)] = y.Median
			}
			return m
		}, func(a, b string) bool { return yearOf(a) < yearOf(b) })
		labelN(func(v *SweepView) map[string]int {
			m := map[string]int{}
			for _, y := range v.ByYear {
				m[fmt.Sprintf("'%02d", y.Year%100)] = y.Count
			}
			return m
		})
	case "kept":
		ds.Title, ds.Note = "Value kept by age, %", "used · age in years · 100 = youngest with data"
		ds.Fmt = func(f float64) string { return fmt.Sprintf("%.0f", f) }
		ds.Forms, ds.Empty = []string{fBars, fLine, fTable}, "Needs 3 or more used listings per age."
		if !one {
			ds.Forms = []string{fLine, fBars, fTable}
		}
		union(func(v *SweepView) map[string]float64 {
			m := map[string]float64{}
			for i, l := range v.AgeLabels {
				if v.KeptByAge[i] > 0 {
					m[l] = v.KeptByAge[i]
				}
			}
			return m
		}, numOrder)
		labelN(func(v *SweepView) map[string]int {
			m := map[string]int{}
			for i, l := range v.AgeLabels {
				if i < len(v.AgeN) {
					m[l] = v.AgeN[i]
				}
			}
			return m
		})
	case "range":
		ds.Title, ds.Note, ds.Money, ds.Fmt = "Price range by model year", "bar = middle half of prices, line = most, mark = median", true, shortKr
		ds.Forms, ds.Empty = []string{fBox, fLine, fTable}, "No model years in this data."
		years := map[int]bool{}
		for i := range ss {
			for _, y := range ss[i].V.ByYear {
				years[y.Year] = true
			}
		}
		var ys []int
		for y := range years {
			ys = append(ys, y)
		}
		sort.Ints(ys)
		for _, y := range ys {
			ds.Labels = append(ds.Labels, fmt.Sprintf("'%02d", y%100))
		}
		for i := range ss {
			by := map[int]YearPoint{}
			for _, y := range ss[i].V.ByYear {
				by[y.Year] = y
			}
			boxes := make([][5]float64, len(ys))
			med := make([]float64, len(ys))
			for j, y := range ys {
				if p, ok := by[y]; ok {
					boxes[j], med[j] = [5]float64{p.P10, p.P25, p.Median, p.P75, p.P90}, p.Median
				} else {
					boxes[j], med[j] = [5]float64{nan, nan, nan, nan, nan}, nan
				}
			}
			ds.Boxes = append(ds.Boxes, boxes)
			ds.Series = append(ds.Series, dsSeries{ss[i].Label, col(i, purple), med, nil})
		}
	case "heat":
		ds.Title, ds.Note, ds.Money, ds.Fmt = "Price map: model year × kilometres", "median price · stronger colour = dearer · grey = too few", true, shortKr
		ds.Forms, ds.Empty, ds.Labels = []string{fHeat, fTable}, "Needs model years and kilometres.", v0.KmLabels
		if !one {
			ds.Note = "for " + ss[0].Label + " (the first in the comparison)"
		}
		for _, y := range v0.HeatYears {
			ds.HeatRows = append(ds.HeatRows, fmt.Sprint(y))
		}
		ds.Heat = v0.Heat
		ds.Series = []dsSeries{{ss[0].Label, col(0, t.Accent), nil, nil}}
	case "owners", "service", "condrep", "eu", "import", "ownedfor":
		titles := map[string][2]string{
			"owners":   {"Price by number of owners", "% above / below similar (same model and year)"},
			"service":  {"Service documented", "% above / below similar · cars only"},
			"condrep":  {"Condition report", "% above / below similar"},
			"eu":       {"Next EU-kontroll", "% above / below similar"},
			"import":   {"Imported or Norwegian from new", "% above / below similar"},
			"ownedfor": {"How long the seller has owned it", "% above / below similar"},
		}
		ds.Title, ds.Note = titles[id][0], titles[id][1]
		ds.Fmt = func(f float64) string {
			if math.Abs(f) < 9.95 {
				return strings.Replace(fmt.Sprintf("%+.1f%%", f), ".", ",", 1)
			}
			return fmt.Sprintf("%+.0f%%", f)
		}
		ds.Diverge = true
		ds.Forms, ds.Empty = []string{fBars, fTable, fLine}, "Not enough data yet – it comes with ad pages and register lookups."
		var cs0 *CareStat
		for i := range ss {
			if c := ss[i].V.Care[id]; c != nil {
				cs0 = c
				break
			}
		}
		if cs0 == nil {
			break
		}
		for j, l := range cs0.Labels {
			n := 0
			for i := range ss {
				if c := ss[i].V.Care[id]; c != nil {
					n += c.N[j]
				}
			}
			ds.Labels = append(ds.Labels, fmt.Sprintf("%s (%d)", l, n))
		}
		for i := range ss {
			vals := make([]float64, len(cs0.Labels))
			for j := range vals {
				vals[j] = nan
			}
			if c := ss[i].V.Care[id]; c != nil {
				copy(vals, c.Rel)
			}
			ds.Series = append(ds.Series, dsSeries{ss[i].Label, col(i, t.Accent), vals, nil})
		}
	case "km":
		ds.Title, ds.Note, ds.Forms = "Price and kilometres", "each dot is a listing for sale", []string{fDots}
		ds.Fmt = shortKr
		ds.Empty = "Not enough listings with km yet."
		for i := range ss {
			ds.Points = append(ds.Points, ss[i].V.Scatter)
			ds.PointColors = append(ds.PointColors, col(i, purple))
			ds.Series = append(ds.Series, dsSeries{Name: ss[i].Label, Color: col(i, purple)})
		}
	case "kmband":
		ds.Title, ds.Note, ds.Labels, ds.Money, ds.Fmt = "Median price by kilometres", "for sale, 3 or more per band", v0.KmLabels, true, shortKr
		ds.Forms, ds.Empty = []string{fBars, fLine, fTable}, "No kilometres given in these listings."
		perSeries(purple, func(v *SweepView) []float64 {
			out := make([]float64, len(v.KmBands))
			for i, x := range v.KmBands {
				out[i] = x
				if x == 0 {
					out[i] = nan
				}
			}
			return out
		})
		for i := range ds.Series {
			ds.Series[i].N = ss[i].V.KmBandN
		}
	case "register":
		ds.Title, ds.Note = "Checked against Statens vegvesen", "listings for sale in the selection"
		ds.Labels = append([]string(nil), regLabels[:]...)
		ds.Forms, ds.Empty = []string{fPie, fHBars, fTable}, "Nothing for sale."
		perSeries(t.Accent, func(v *SweepView) []float64 {
			out := make([]float64, regKinds)
			for i, n := range v.Reg.N {
				out[i] = float64(n)
			}
			return out
		})
	case "mix":
		ds.Title, ds.Note, ds.Labels = "Who is selling", "for sale now, whatever is chosen above", []string{"New", "Used, dealer", "Used, private"}
		ds.Keys = []string{"seg:new", "seg:dealer", "seg:private"}
		ds.Forms, ds.Empty = []string{fPie, fBars, fTable}, "Nothing for sale."
		perSeries(t.Accent, func(v *SweepView) []float64 { return append([]float64(nil), v.Mix[:]...) })
	case "top":
		ds.Forms, ds.Empty = []string{fHBars, fPie, fTable}, "Nothing for sale."
		if one {
			ds.Title, ds.Note = "Most listed "+orStr(v0.TopWhat, "makes"), "for sale now · count · median price"
			var vals []float64
			for _, g := range v0.Top {
				ds.Labels = append(ds.Labels, g.Name+"  ·  "+shortKr(g.Median))
				vals = append(vals, float64(g.Count))
				switch v0.TopWhat {
				case "models":
					ds.Keys = append(ds.Keys, "f:"+g.Key)
				case "variants":
					ds.Keys = append(ds.Keys, "v:"+g.Key)
				default:
					ds.Keys = append(ds.Keys, "make:"+g.Key)
				}
			}
			ds.Series = []dsSeries{{"for sale", t.Accent, vals, nil}}
		} else {
			ds.Title, ds.Note = "For sale now", "count · median price"
			ds.Forms = []string{fHBars, fPie, fTable}
			for i := range ss {
				ds.Labels = append(ds.Labels, ss[i].Label+"  ·  "+shortKr(ss[i].V.MedianNow))
			}
			for i := range ss {
				vals := make([]float64, len(ss))
				for j := range vals {
					vals[j] = nan
				}
				vals[i] = float64(ss[i].V.ActiveNow)
				ds.Series = append(ds.Series, dsSeries{ss[i].Label, ss[i].Color, vals, nil})
			}
		}
	case "cheapest":
		ds.Title, ds.Note, ds.Forms, ds.Empty = "Cheapest for sale now", "price · listing · year · km · place", []string{fTable}, "Nothing for sale."
		type row struct {
			r MarketRec
			c uint32
		}
		var rows []row
		for i := range ss {
			for _, r := range ss[i].V.Cheapest {
				rows = append(rows, row{r, col(i, t.Text)})
			}
		}
		sort.Slice(rows, func(i, j int) bool { return rows[i].r.Price < rows[j].r.Price })
		for _, r := range rows {
			yr, km := "", ""
			if r.r.Year > 0 {
				yr = fmt.Sprint(r.r.Year)
			}
			if r.r.Km > 0 {
				km = shortKr(float64(r.r.Km)) + " km"
			}
			ds.Rows = append(ds.Rows, []string{shortKr(r.r.Price), r.r.Title, yr, km, r.r.Loc})
			ds.RowColors = append(ds.RowColors, r.c)
		}
	case "dom":
		ds.Title, ds.Note, ds.Labels = "Time on FINN", "for listings that went in the period", []string{"<1 d", "1–3", "3–7", "1–2 w", "2–4 w", ">4 w"}
		ds.Forms, ds.Empty = []string{fBars, fPie, fTable}, "Nothing has gone yet – needs two or more sweeps."
		perSeries(t.Accent, func(v *SweepView) []float64 {
			if len(v.DaysOnMkt) == 0 {
				return nil
			}
			return histCounts(v.DaysOnMkt, []float64{0, 1, 3, 7, 14, 30}, 6)
		})
	case "weekday":
		ds.Title, ds.Note, ds.Labels = "New listings by weekday", "which days sellers post", []string{"Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"}
		ds.Forms, ds.Empty = []string{fBars, fPie, fLine, fTable}, "No new listings in the period yet."
		perSeries(green, func(v *SweepView) []float64 {
			if v.NewSum == 0 {
				return nil
			}
			return append([]float64(nil), v.Weekday[:]...)
		})
	}
	ds.Insight = insight(id, ss)
	return ds
}

// insight says in words what a chart shows, where that can be said simply.
func insight(id string, ss []seriesView) string {
	var parts []string
	for _, s := range ss {
		v := &s.V
		name := ""
		if len(ss) > 1 {
			name = s.Label + ": "
		}
		switch id {
		case "kept":
			if loss, ok := yearlyValueLoss(v.KeptByAge, v.AgeLabels); ok {
				parts = append(parts, fmt.Sprintf("%sloses about %.0f%% a year", name, loss))
			}
		case "median":
			if v.Same.Cars > 0 { // the chart shows the same kind of car: so do the words
				if p := sameCarWords(v); p != "" {
					if name == "" {
						name = "the same kind of car: "
					}
					parts = append(parts, name+p)
				}
			} else if v.WeekOK {
				parts = append(parts, name+"what is listed: "+changeWords(v.WeekChange, v.WeekSteady, "since the first week"))
			}
		case "dom":
			if len(v.DaysOnMkt) >= 5 {
				parts = append(parts, fmt.Sprintf("%shalf were gone within %.0f days", name, medianOf(v.DaysOnMkt)))
			}
		case "spread":
			if len(v.Prices) >= 10 {
				p := append([]float64(nil), v.Prices...)
				sort.Float64s(p)
				parts = append(parts, fmt.Sprintf("%shalf ask %s–%s", name, shortKr(quantile(p, 0.25)), shortKr(quantile(p, 0.75))))
			}
		case "owners", "service", "condrep", "eu", "import", "ownedfor":
			if c := v.Care[id]; c != nil {
				var bits []string
				for j, l := range c.Labels {
					if !math.IsNaN(c.Rel[j]) {
						bits = append(bits, strings.ToLower(l[:1])+l[1:]+" "+strings.Replace(fmt.Sprintf("%+.1f%%", c.Rel[j]), ".", ",", 1))
					}
				}
				if len(bits) > 3 {
					bits = []string{bits[0], bits[len(bits)-1]}
				}
				parts = append(parts, name+strings.Join(bits, ", "))
			}
		case "register":
			if c := v.Reg; c.Checkable() > 0 {
				s := fmt.Sprintf("%s%.0f%% checked (%s of %s that can be)", name, 100*float64(c.Checked())/float64(c.Checkable()),
					groupDigits(fmt.Sprint(c.Checked()), false), groupDigits(fmt.Sprint(c.Checkable()), false))
				if c.Differs > 0 {
					s += fmt.Sprintf(" · model name corrected on %d", c.Differs)
				}
				parts = append(parts, s)
			}
		case "mix":
			if tot := v.Mix[0] + v.Mix[1] + v.Mix[2]; tot > 0 {
				parts = append(parts, fmt.Sprintf("%s%.0f%% sold privately", name, 100*v.Mix[2]/tot))
			}
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, " · ")
}

// customDataset fills in a chart for one of the user's own statistics.
func customDataset(ds *dataset, sp CustomStat, ss []seriesView, col func(int, uint32) uint32, t *Theme) {
	ds.Title = sp.Name
	ds.Note = choiceName(customMeasures, sp.Measure)
	if sp.Split != "none" {
		ds.Note += " · by " + strings.ToLower(choiceName(customSplits, sp.Split))
	}
	if sp.Measure == "days" {
		ds.Note += " · listings that went in the period"
	} else {
		ds.Note += " · for sale now"
	}
	ds.Fmt = customFmt(sp.Measure)
	numeric := isNumericSplit(sp.Split)
	if numeric {
		ds.Note = choiceName(customMeasures, sp.Measure) + " · by " + strings.ToLower(strings.TrimSuffix(choiceName(numericSplits, sp.Split), " (each listing)"))
	}
	switch sp.Split {
	case "x:km", "x:age", "x:hp", "x:price", "x:kg", "x:len":
		ds.Forms = []string{fBars, fLine, fTable}
		if perListing(sp.Measure) {
			ds.Forms = []string{fDots, fLine, fBars, fTable}
		}
	case "year", "month", "kmband", "owners", "power":
		ds.Forms = []string{fBars, fLine, fTable}
	case "none":
		ds.Forms = []string{fBars, fTable}
	default:
		ds.Forms = []string{fHBars, fBars, fTable}
	}
	if sp.Measure == "count" && sp.Split != "none" {
		ds.Forms = append(ds.Forms, fPie)
	}
	ds.Empty = "Too few listings for this yet."
	if sp.Measure == "perkm" || sp.Measure == "peryear" {
		ds.Empty = "Needs 8 or more listings of the same model (and year) to compare."
	}
	// labels in the first series' order, then any the others add
	idx := map[string]int{}
	var keys []string
	var counts []int
	for i := range ss {
		res := ss[i].V.Custom[sp.ID]
		if res == nil {
			continue
		}
		for j, l := range res.Labels {
			if _, ok := idx[l]; !ok {
				idx[l] = len(ds.Labels)
				ds.Labels = append(ds.Labels, l)
				keys = append(keys, res.Keys[j])
				counts = append(counts, 0)
			}
			counts[idx[l]] += res.N[j]
		}
	}
	if numeric { // intervals in order along X, also when several selections are compared
		starts := map[string]float64{}
		for i := range ss {
			if res := ss[i].V.Custom[sp.ID]; res != nil {
				for j, l := range res.Labels {
					if j < len(res.Starts) {
						starts[l] = res.Starts[j]
					}
				}
			}
		}
		order := make([]int, len(ds.Labels))
		for i := range order {
			order[i] = i
		}
		sort.SliceStable(order, func(a, b int) bool { return starts[ds.Labels[order[a]]] < starts[ds.Labels[order[b]]] })
		labels, ks, cs := make([]string, len(order)), make([]string, len(order)), make([]int, len(order))
		for n, i := range order {
			labels[n], ks[n], cs[n] = ds.Labels[i], keys[i], counts[i]
		}
		ds.Labels, keys, counts = labels, ks, cs
		idx = map[string]int{}
		for n, l := range ds.Labels {
			idx[l] = n
		}
		// the dots and the trend through them
		ds.XFmt, ds.XLo, ds.XHi = xFmt(sp.Split), sp.XMin, sp.XMax
		for i := range ss {
			c := col(i, t.Accent)
			var pts, tr []ScatterPoint
			if res := ss[i].V.Custom[sp.ID]; res != nil {
				pts, tr = res.Points, res.Trend
			}
			ds.Points = append(ds.Points, pts)
			ds.PointColors = append(ds.PointColors, c)
			ds.Trend = append(ds.Trend, tr)
		}
	}
	if len(ss) == 1 && sp.Measure != "count" {
		for i := range ds.Labels {
			ds.Labels[i] += fmt.Sprintf(" (%d)", counts[i])
		}
	}
	ds.Keys = keys
	for i := range ss {
		vals := make([]float64, len(ds.Labels))
		for j := range vals {
			vals[j] = math.NaN()
		}
		if res := ss[i].V.Custom[sp.ID]; res != nil {
			for j, l := range res.Labels {
				vals[idx[l]] = res.Vals[j]
			}
		}
		ds.Series = append(ds.Series, dsSeries{ss[i].Label, col(i, t.Accent), vals, nil})
	}
	// a conclusion: the one number, or the highest and lowest
	var parts []string
	for i, s := range ds.Series {
		hi, lo := -1, -1
		for j, v := range s.Vals {
			if math.IsNaN(v) {
				continue
			}
			if hi < 0 || v > s.Vals[hi] {
				hi = j
			}
			if lo < 0 || v < s.Vals[lo] {
				lo = j
			}
		}
		name := ""
		if len(ds.Series) > 1 {
			name = ss[i].Label + ": "
		}
		label := func(j int) string { l, _, _ := strings.Cut(ds.Labels[j], " ("); return l }
		if numeric && i < len(ds.Trend) && len(ds.Trend[i]) >= 2 { // a dot chart: how Y moves along X
			tr := ds.Trend[i]
			a, z := tr[0], tr[len(tr)-1]
			unit, per := trendUnit(sp.Split)
			slope := (z.Y - a.Y) / (z.X - a.X) * per
			dir := "rises"
			if slope < 0 {
				dir, slope = "falls", -slope
			}
			parts = append(parts, fmt.Sprintf("%s%s %s about %s per %s", name, strings.ToLower(choiceName(customMeasures, sp.Measure)), dir, ds.Fmt(slope), unit))
			continue
		}
		switch {
		case hi < 0:
		case hi == lo:
			parts = append(parts, name+ds.Fmt(s.Vals[hi]))
		default:
			parts = append(parts, fmt.Sprintf("%shighest %s %s, lowest %s %s", name, label(hi), ds.Fmt(s.Vals[hi]), label(lo), ds.Fmt(s.Vals[lo])))
		}
	}
	ds.Insight = strings.Join(parts, " · ")
}

// trendUnit is the step a trend is told in ("10 000 km").
func trendUnit(split string) (string, float64) {
	switch split {
	case "x:km":
		return "10 000 km", 10000
	case "x:age":
		return "year", 1
	case "x:hp":
		return "10 hp", 10
	case "x:price":
		return "10 000 kr", 10000
	case "x:kg":
		return "100 kg", 100
	case "x:len":
		return "foot", 1
	}
	return "step", 1
}

func yearOf(l string) int {
	y, _ := strconv.Atoi(strings.TrimPrefix(l, "'")) // not Sscan: it reads "08" as octal
	if y < 50 {
		return 2000 + y
	}
	return 1900 + y
}

// hasData says whether any series has a value to draw.
func (ds *dataset) hasData() bool {
	if len(ds.Rows) > 0 || len(ds.Heat) > 0 {
		return true
	}
	for _, bs := range ds.Boxes {
		for _, b := range bs {
			if !math.IsNaN(b[2]) {
				return true
			}
		}
	}
	for _, p := range ds.Points {
		if len(p) >= 3 {
			return true
		}
	}
	for _, s := range ds.Series {
		for _, v := range s.Vals {
			if !math.IsNaN(v) && (v != 0 || ds.Diverge) {
				return true
			}
		}
	}
	return false
}

// ---------------------------------------------------------------- drawing

// drawCtx carries what the renderers need.
type drawCtx struct {
	a      *App
	t      *Theme
	hdc    uintptr
	p      *painter
	texts  []func()
	hovers []hoverArea
	scale  ChartScale // the user's choice for the chart being drawn
}

// yAxis maps values to heights: linear or logarithmic, between lo and hi.
type yAxis struct {
	lo, hi float64
	log    bool
}

// axis works out the value axis from the data range and the user's scale.
// zeroDefault: the chart normally starts at zero (bars).
func (d *drawCtx) axis(lo, hi float64, zeroDefault bool) yAxis {
	mode := d.scale.Mode
	if mode == "" {
		mode = map[bool]string{true: "zero", false: "zoom"}[zeroDefault]
	}
	switch mode {
	case "zero":
		return yAxis{0, hi * 1.08, false}
	case "fixed":
		if d.scale.Max > d.scale.Min {
			return yAxis{d.scale.Min, d.scale.Max, false}
		}
	case "log":
		l := math.Max(lo*0.8, 1)
		if hi > l {
			return yAxis{l, hi * 1.25, true}
		}
	}
	if hi == lo {
		lo, hi = lo*0.9, hi*1.1+1
	}
	pad := (hi - lo) * 0.1
	return yAxis{math.Max(0, lo-pad), hi + pad, false}
}

// frac is where a value sits between the bottom (0) and the top (1).
func (ax yAxis) frac(v float64) float64 {
	if ax.log {
		if v <= 0 {
			return 0
		}
		return math.Log(math.Max(v, ax.lo)/ax.lo) / math.Log(ax.hi/ax.lo)
	}
	return (v - ax.lo) / (ax.hi - ax.lo)
}

// yOf is the screen y of a value in a plot area (clamped).
func (ax yAxis) yOf(v float64, y, h int) int {
	f := math.Max(0, math.Min(1, ax.frac(v)))
	return y + h - int(float64(h)*f)
}

// at gives the value at a fraction of the height (for grid labels).
func (ax yAxis) at(f float64) float64 {
	if ax.log {
		return ax.lo * math.Pow(ax.hi/ax.lo, f)
	}
	return ax.lo + (ax.hi-ax.lo)*f
}

func (d *drawCtx) gridAxis(x, y, w, h int, ax yAxis, fv func(float64) string) {
	for k := 0; k <= 2; k++ {
		yy := y + h - k*h/2
		fillRect(d.hdc, RECT{int32(x), int32(yy), int32(x + w), int32(yy + 1)}, mix(d.t.Panel, d.t.Line, 0.7))
		d.later(fv(ax.at(float64(k)/2)), x-d.px(64), yy-d.px(9), d.px(58), d.px(18), d.t.Muted, d.a.font, DT_RIGHT|DT_SINGLELINE)
	}
	if ax.log {
		d.later("log", x+w-d.px(30), y-d.px(4), d.px(30), d.px(14), d.t.Muted, d.a.font, DT_RIGHT|DT_SINGLELINE)
	}
}

// hoverArea shows a tip when the mouse is over it, and may filter on click.
type hoverArea struct {
	r     RECT
	tip   string
	click func()
}

func (d *drawCtx) hover(x, y, w, h int, tip string, click func()) {
	d.hovers = append(d.hovers, hoverArea{RECT{int32(x), int32(y), int32(x + w), int32(y + h)}, tip, click})
}

// slotTip is the tip for one label: its value in every series.
func slotTip(ds *dataset, i int) string {
	label := ""
	if i < len(ds.Labels) {
		label = ds.Labels[i]
		if ds.Time {
			label = dayLabel(label)
		}
	}
	lines := []string{label}
	for _, s := range ds.Series {
		if i >= len(s.Vals) || math.IsNaN(s.Vals[i]) {
			continue
		}
		name := s.Name
		if len(ds.Series) == 1 {
			name = ""
		} else {
			name += ": "
		}
		line := name + ds.Fmt(s.Vals[i])
		switch n := seriesN(s, i); {
		case n < 0:
		case n < nTooFew:
			line = name + "too few"
		case ds.Money:
			line += fmt.Sprintf(" · median of %d", n)
		default:
			line += fmt.Sprintf(" · %d listings", n)
		}
		lines = append(lines, line)
	}
	if ds.Click != nil {
		lines = append(lines, "(click to show only this)")
	}
	return strings.Join(lines, "\n")
}

// slotHovers makes each label's column a hover spot.
func (d *drawCtx) slotHovers(ds *dataset, x, y, w, h int, centred bool) {
	n := len(ds.Labels)
	if n == 0 {
		return
	}
	for i := 0; i < n; i++ {
		var sx, sw int
		if centred || !ds.Time {
			sw = w / n
			sx = x + i*sw
		} else { // points on the edges: columns centred on each point
			step := float64(w) / float64(max(1, n-1))
			sx, sw = x+int(float64(i)*step-step/2), int(step)
		}
		var click func()
		if ds.Click != nil {
			i := i
			click = func() { ds.Click(i, -1) }
		}
		d.hover(sx, y-d.px(10), max(1, sw), h+d.px(28), slotTip(ds, i), click)
	}
}

func (d *drawCtx) px(v int) int { return d.a.px(v) }

func (d *drawCtx) text(s string, x, y, w, h int, color uint32, font uintptr, flags uint32) {
	old, _, _ := pSelectObject.Call(d.hdc, font)
	pSetTextColor.Call(d.hdc, uintptr(color))
	drawText(d.hdc, s, RECT{int32(x), int32(y), int32(x + w), int32(y + h)}, flags)
	pSelectObject.Call(d.hdc, old)
}

// later queues text to draw after the GDI+ shapes.
func (d *drawCtx) later(s string, x, y, w, h int, color uint32, font uintptr, flags uint32) {
	d.texts = append(d.texts, func() { d.text(s, x, y, w, h, color, font, flags) })
}

func (d *drawCtx) message(msg string, x, y, w, h int) {
	d.later(msg, x, y+h/2-d.px(10), w, d.px(20), d.t.Muted, d.a.font, DT_CENTER|DT_SINGLELINE|DT_END_ELLIPSIS)
}

func (d *drawCtx) gridY(x, y, w, h int, lo, hi float64, fv func(float64) string) {
	for k := 0; k <= 2; k++ {
		yy := y + h - k*h/2
		fillRect(d.hdc, RECT{int32(x), int32(yy), int32(x + w), int32(yy + 1)}, mix(d.t.Panel, d.t.Line, 0.7))
		d.later(fv(lo+(hi-lo)*float64(k)/2), x-d.px(64), yy-d.px(9), d.px(58), d.px(18), d.t.Muted, d.a.font, DT_RIGHT|DT_SINGLELINE)
	}
}

// xLabels writes category labels under a chart, skipping some if they don't fit.
func (d *drawCtx) xLabels(ds *dataset, x, y, w, h int) {
	n := len(ds.Labels)
	if n == 0 {
		return
	}
	if ds.Time {
		d.later(dayLabel(ds.Labels[0]), x, y+h+d.px(4), d.px(90), d.px(18), d.t.Muted, d.a.font, DT_LEFT|DT_SINGLELINE)
		d.later(dayLabel(ds.Labels[n-1]), x+w-d.px(90), y+h+d.px(4), d.px(90), d.px(18), d.t.Muted, d.a.font, DT_RIGHT|DT_SINGLELINE)
		return
	}
	slotW := w / n
	widest := 0
	for _, l := range ds.Labels {
		widest = max(widest, d.a.textW(l, d.a.font))
	}
	step := 1
	for step < n && widest+d.px(6) > slotW*step {
		step++
	}
	for i, l := range ds.Labels {
		if i%step != 0 && !(i == n-1 && (i%step)*slotW >= widest+d.px(6)) {
			continue
		}
		d.later(l, x+i*slotW-d.px(30), y+h+d.px(4), slotW+d.px(60), d.px(18), d.t.Muted, d.a.font, DT_CENTER|DT_SINGLELINE)
	}
}

func valueRange(ds *dataset, fromZero bool) (lo, hi float64, ok bool) {
	lo, hi = math.Inf(1), math.Inf(-1)
	for _, s := range ds.Series {
		for _, v := range s.Vals {
			if !math.IsNaN(v) {
				lo, hi = math.Min(lo, v), math.Max(hi, v)
			}
		}
	}
	if math.IsInf(lo, 1) {
		return 0, 0, false
	}
	if fromZero {
		lo = 0
	}
	if hi == lo {
		lo, hi = lo*0.9, hi*1.1+1
	}
	if !fromZero {
		pad := (hi - lo) * 0.1
		lo, hi = math.Max(0, lo-pad), hi+pad
	} else {
		hi *= 1.12
	}
	return lo, hi, true
}

// render draws a data set in a form inside the plot area x,y,w,h. The
// plot area has room to the left for axis numbers (64 px) and below for labels.
func (d *drawCtx) render(ds *dataset, form string, x, y, w, h int) {
	if !ds.hasData() {
		d.message(ds.Empty, x-d.px(60), y, w+d.px(60), h)
		return
	}
	switch form {
	case fLine:
		d.lineForm(ds, x, y, w, h)
	case fHBars:
		d.hbarForm(ds, x-d.px(60), y, w+d.px(60), h+d.px(14))
	case fPie:
		d.pieForm(ds, x-d.px(60), y, w+d.px(60), h+d.px(14))
	case fTable:
		d.tableForm(ds, x-d.px(60), y, w+d.px(60), h+d.px(16))
	case fDots:
		d.dotForm(ds, x, y, w, h)
	case fBox:
		d.boxForm(ds, x, y, w, h)
	case fHeat:
		d.heatForm(ds, x-d.px(30), y, w+d.px(30), h)
	default:
		d.barForm(ds, x, y, w, h)
	}
}

func (d *drawCtx) lineForm(ds *dataset, x, y, w, h int) {
	lo, hi, _ := rawRange(ds)
	ax := d.axis(lo, hi, ds.FromZero)
	d.gridAxis(x, y, w, h, ax, ds.Fmt)
	d.xLabels(ds, x, y, w, h)
	d.slotHovers(ds, x, y, w, h, false)
	n := len(ds.Labels)
	xOf := func(i int) int {
		if ds.Time {
			if n <= 1 {
				return x + w/2
			}
			return x + i*w/(n-1)
		}
		slot := w / max(1, n)
		return x + i*slot + slot/2
	}
	for _, s := range ds.Series {
		var seg []POINT
		flush := func() {
			if len(seg) == 1 {
				d.p.dot(int(seg[0].X), int(seg[0].Y), d.px(3), s.Color)
			}
			if len(ds.Series) == 1 && ax.lo <= 0 { // a fill says "this much from zero": only when the axis starts there
				d.p.area(seg, y+h, s.Color, 40)
			}
			d.p.lines(seg, s.Color, float32(2*d.a.scale))
			if !ds.Time && n <= 20 {
				for _, q := range seg {
					d.p.dot(int(q.X), int(q.Y), d.px(3), s.Color)
				}
			}
			seg = nil
		}
		for i, v := range s.Vals {
			if math.IsNaN(v) {
				flush()
				continue
			}
			seg = append(seg, POINT{int32(xOf(i)), int32(ax.yOf(v, y, h))})
		}
		flush()
	}
}

func (d *drawCtx) barForm(ds *dataset, x, y, w, h int) {
	lo, hi, _ := rawRange(ds)
	ax := d.axis(lo, hi, true)
	if lo < 0 || ds.Diverge { // values around zero (e.g. % below similar): bars grow up and down from zero
		m := math.Max(math.Max(math.Abs(lo), math.Abs(hi))*1.15, 2)
		ax = yAxis{lo: -m, hi: m}
	}
	n := max(1, len(ds.Labels))
	if len(ds.Labels) == 0 { // series without labels (shouldn't happen)
		n = len(ds.Series[0].Vals)
	}
	d.gridAxis(x, y, w, h, ax, ds.Fmt)
	if ax.lo < 0 {
		zy := ax.yOf(0, y, h)
		fillRect(d.hdc, RECT{int32(x), int32(zy), int32(x + w), int32(zy + max(1, d.px(1)))}, d.t.Muted)
	}
	d.xLabels(ds, x, y, w, h)
	d.slotHovers(ds, x, y, w, h, true)
	k := len(ds.Series)
	slotW := float64(w) / float64(n)
	inner := slotW * 0.8
	bw := math.Max(1, inner/float64(k))
	// numbers on bars: only when they fit
	numW := 0
	for _, s := range ds.Series {
		for _, v := range s.Vals {
			if !math.IsNaN(v) && (v != 0 || ds.Diverge) {
				numW = max(numW, d.a.textW(ds.Fmt(v), d.a.font))
			}
		}
	}
	showNums := !ds.Time && float64(numW+d.px(2)) <= bw+float64(d.px(6))
	for si, s := range ds.Series {
		for i, v := range s.Vals {
			if math.IsNaN(v) || v == 0 && !ds.Diverge || i >= n || v < 0 && ax.lo >= 0 {
				continue
			}
			alpha := byte(230)
			switch c := seriesN(s, i); {
			case c >= 0 && c < nTooFew: // too few to show
				continue
			case c >= 0 && c < nFew: // few: faded
				alpha = 110
			}
			base := y + h
			if ax.lo < 0 {
				base = ax.yOf(0, y, h)
			}
			top := ax.yOf(v, y, h)
			bx := x + int(float64(i)*slotW+slotW*0.1+float64(si)*bw)
			if v >= 0 {
				d.p.rect(bx, top-1, max(1, int(bw)-1), max(2, base-top+1), s.Color, alpha)
				if showNums {
					d.later(ds.Fmt(v), bx-d.px(20), top-d.px(18), int(bw)+d.px(40), d.px(18), d.t.Text, d.a.font, DT_CENTER|DT_SINGLELINE)
				}
			} else {
				d.p.rect(bx, base, max(1, int(bw)-1), top-base, s.Color, 170)
				if showNums {
					d.later(ds.Fmt(v), bx-d.px(20), top+d.px(1), int(bw)+d.px(40), d.px(18), d.t.Text, d.a.font, DT_CENTER|DT_SINGLELINE)
				}
			}
		}
	}
}

func (d *drawCtx) hbarForm(ds *dataset, x, y, w, h int) {
	type row struct {
		label string
		v     float64
		c     uint32
		i     int
	}
	var rows []row
	for i, l := range ds.Labels {
		for _, s := range ds.Series {
			if i < len(s.Vals) && !math.IsNaN(s.Vals[i]) {
				rows = append(rows, row{l, s.Vals[i], s.Color, i})
			}
		}
	}
	if len(rows) == 0 {
		d.message(ds.Empty, x, y, w, h)
		return
	}
	n := min(len(rows), max(1, h/d.px(18)))
	rowH := min(h/n, d.px(26))
	hi := 1.0
	for _, r := range rows[:n] {
		hi = math.Max(hi, r.v)
	}
	nameW, valW := w*42/100, d.px(60)
	for i, r := range rows[:n] {
		yy := y + i*rowH
		bw := max(1, int(float64(w-nameW-valW)*r.v/hi))
		bh := min(rowH*3/5, d.px(14))
		d.p.rect(x+nameW, yy+(rowH-bh)/2, bw, bh, r.c, 220)
		d.later(r.label, x, yy, nameW-d.px(8), rowH, d.t.Text, d.a.font, DT_SINGLELINE|DT_VCENTER|DT_END_ELLIPSIS)
		d.later(ds.Fmt(r.v), x+nameW+bw+d.px(6), yy, valW+d.px(20), rowH, d.t.Muted, d.a.font, DT_SINGLELINE|DT_VCENTER)
		tip := r.label + "\n" + ds.Fmt(r.v)
		var click func()
		if ds.Click != nil {
			idx := r.i
			click = func() { ds.Click(idx, -1) }
			tip += "\n(click to show only this)"
		}
		d.hover(x, yy, w, rowH, tip, click)
	}
}

// pie colours for slices (categories), the same in every pie so they compare
func sliceColors(t *Theme, n int) []uint32 {
	base := []uint32{rgb(55, 138, 221), rgb(216, 90, 48), rgb(29, 158, 117), rgb(127, 119, 221), rgb(186, 117, 23), rgb(212, 83, 126), rgb(99, 153, 34), rgb(135, 135, 135)}
	out := make([]uint32, n)
	for i := range out {
		out[i] = base[i%len(base)]
	}
	return out
}

func (d *drawCtx) pieForm(ds *dataset, x, y, w, h int) {
	k := len(ds.Series)
	per := 3 // legend columns: fewer when the names are long
	maxW := 0
	for _, l := range ds.Labels {
		maxW = max(maxW, d.a.textW(l, d.a.font))
	}
	for per > 2 && maxW+d.px(20) > w/per {
		per--
	}
	legendH := d.px(20) * ((len(ds.Labels) + per - 1) / per)
	nameH := 0
	if k > 1 {
		nameH = d.px(18)
	}
	cols := sliceColors(d.t, len(ds.Labels))
	cellW := w / max(1, k)
	r := min(cellW-d.px(16), h-legendH-nameH-d.px(8)) / 2
	if r < d.px(12) {
		d.message("Too small for a pie – open the chart in its own window.", x, y, w, h)
		return
	}
	for si, s := range ds.Series {
		total := 0.0
		for _, v := range s.Vals {
			if !math.IsNaN(v) && v > 0 {
				total += v
			}
		}
		cx, cy := x+si*cellW+cellW/2, y+r+d.px(2)
		if total == 0 {
			d.message("–", x+si*cellW, cy-r, cellW, 2*r)
			continue
		}
		start := float32(-90)
		for i, v := range s.Vals {
			if math.IsNaN(v) || v <= 0 {
				continue
			}
			sweep := float32(360 * v / total)
			d.p.pie(cx-r, cy-r, 2*r, 2*r, start, sweep, cols[i])
			if sweep >= 28 { // percentage inside big enough slices
				mid := float64(start+sweep/2) * math.Pi / 180
				tx, ty := cx+int(math.Cos(mid)*float64(r)*0.62), cy+int(math.Sin(mid)*float64(r)*0.62)
				d.later(fmt.Sprintf("%.0f%%", 100*v/total), tx-d.px(24), ty-d.px(9), d.px(48), d.px(18), rgb(255, 255, 255), d.a.bold, DT_CENTER|DT_SINGLELINE)
			}
			start += sweep
		}
		if k > 1 {
			d.later(s.Name, x+si*cellW, cy+r+d.px(4), cellW, d.px(18), s.Color, d.a.bold, DT_CENTER|DT_SINGLELINE|DT_END_ELLIPSIS)
		}
		lines := []string{}
		if k > 1 {
			lines = append(lines, s.Name)
		}
		for i, v := range s.Vals {
			if !math.IsNaN(v) && v > 0 && i < len(ds.Labels) {
				lines = append(lines, fmt.Sprintf("%s: %s (%.0f%%)", ds.Labels[i], ds.Fmt(v), 100*v/total))
			}
		}
		d.hover(cx-r, cy-r, 2*r, 2*r, strings.Join(lines, "\n"), nil)
	}
	// legend: one colour per category
	ly := y + 2*r + nameH + d.px(10)
	lw := w / per
	for i, l := range ds.Labels {
		lx, lyy := x+(i%per)*lw, ly+(i/per)*d.px(20)
		fillRect(d.hdc, RECT{int32(lx), int32(lyy + d.px(5)), int32(lx + d.px(10)), int32(lyy + d.px(15))}, cols[i])
		d.later(l, lx+d.px(14), lyy, lw-d.px(16), d.px(20), d.t.Muted, d.a.font, DT_SINGLELINE|DT_VCENTER|DT_END_ELLIPSIS)
		if ds.Click != nil {
			i := i
			d.hover(lx, lyy, lw, d.px(20), l+"\n(click to show only this)", func() { ds.Click(i, -1) })
		}
	}
}

func (d *drawCtx) tableForm(ds *dataset, x, y, w, h int) {
	rowH := d.px(19)
	maxRows := max(1, h/rowH-1)
	if len(ds.Rows) > 0 { // a ready-made table (cheapest)
		W := w
		cPrice, cYear, cKm, cPlace := d.px(46), d.px(40), d.px(62), W*22/100
		if W < d.px(420) {
			cPlace = 0
		}
		if W < d.px(320) {
			cKm = 0
		}
		cTitle := W - cPrice - cYear - cKm - cPlace - d.px(24)
		for i, r := range ds.Rows {
			if i > maxRows {
				break
			}
			yy := y + i*rowH
			xx := x
			d.later(r[0], xx, yy, cPrice, rowH, ds.RowColors[i], d.a.bold, DT_SINGLELINE|DT_VCENTER|DT_RIGHT)
			xx += cPrice + d.px(8)
			d.later(r[1], xx, yy, cTitle, rowH, d.t.Text, d.a.font, DT_SINGLELINE|DT_VCENTER|DT_END_ELLIPSIS)
			xx += cTitle + d.px(6)
			d.later(r[2], xx, yy, cYear, rowH, d.t.Muted, d.a.font, DT_SINGLELINE|DT_VCENTER)
			xx += cYear + d.px(4)
			if cKm > 0 {
				d.later(r[3], xx, yy, cKm, rowH, d.t.Muted, d.a.font, DT_SINGLELINE|DT_VCENTER)
			}
			xx += cKm + d.px(6)
			if cPlace > 0 {
				d.later(r[4], xx, yy, cPlace, rowH, d.t.Muted, d.a.font, DT_SINGLELINE|DT_VCENTER|DT_END_ELLIPSIS)
			}
		}
		return
	}
	// label column + one column per series
	k := len(ds.Series)
	labW := w * 40 / 100
	colW := (w - labW) / max(1, k)
	for si, s := range ds.Series {
		name := s.Name
		if k == 1 || name == "" {
			name = "value"
		}
		d.later(name, x+labW+si*colW, y, colW-d.px(4), rowH, s.Color, d.a.bold, DT_SINGLELINE|DT_RIGHT|DT_END_ELLIPSIS)
	}
	rows := len(ds.Labels)
	from := 0
	if ds.Time && rows > maxRows { // newest days
		from = rows - maxRows
	}
	shown := 0
	for i := from; i < rows && shown < maxRows; i++ {
		any := false
		for _, s := range ds.Series {
			if i < len(s.Vals) && !math.IsNaN(s.Vals[i]) {
				any = true
			}
		}
		if !any {
			continue
		}
		yy := y + (shown+1)*rowH
		label := ds.Labels[i]
		if ds.Time {
			label = dayLabel(label)
		}
		d.later(label, x, yy, labW, rowH, d.t.Muted, d.a.font, DT_SINGLELINE|DT_VCENTER|DT_END_ELLIPSIS)
		for si, s := range ds.Series {
			val := "–"
			if i < len(s.Vals) && !math.IsNaN(s.Vals[i]) {
				val = ds.Fmt(s.Vals[i])
			}
			d.later(val, x+labW+si*colW, yy, colW-d.px(4), rowH, d.t.Text, d.a.font, DT_SINGLELINE|DT_VCENTER|DT_RIGHT)
		}
		shown++
	}
}

func (d *drawCtx) dotForm(ds *dataset, x, y, w, h int) {
	var xs, ys []float64
	for _, pts := range ds.Points {
		for _, q := range pts {
			xs, ys = append(xs, q.X), append(ys, q.Y)
		}
	}
	if len(xs) < 3 {
		d.message(ds.Empty, x-d.px(60), y, w+d.px(60), h)
		return
	}
	sort.Float64s(xs)
	sort.Float64s(ys)
	// X: the range asked for, or the data without the most extreme 3 %
	xlo, xhi := ds.XLo, ds.XHi
	if xhi <= xlo {
		xlo, xhi = math.Min(0, xs[0]), xs[len(xs)*97/100]*1.05
		if xs[0] > 0 && xs[0] > xhi*0.3 { // e.g. model years: no need to start at 0
			xlo = xs[len(xs)*3/100]
		}
	}
	if xhi <= xlo {
		xhi = xlo + 1
	}
	ax := d.axis(ys[len(ys)*3/100], ys[len(ys)*97/100], true)
	yfmt := ds.Fmt
	if yfmt == nil || ds.Money {
		yfmt = shortKr
	}
	d.gridAxis(x, y, w, h, ax, yfmt)
	xOf := func(v float64) int { return x + int(float64(w)*(v-xlo)/(xhi-xlo)) }
	r := max(1, d.px(2))
	for si, pts := range ds.Points {
		c := ds.PointColors[si]
		for _, q := range pts {
			if q.X < xlo || q.X > xhi || q.Y < ax.lo || q.Y > ax.hi {
				continue
			}
			d.p.dot(xOf(q.X), ax.yOf(q.Y, y, h), r, c)
		}
	}
	// the trend: the middle value along X
	for si, tr := range ds.Trend {
		var line []POINT
		for _, q := range tr {
			if q.X >= xlo && q.X <= xhi {
				line = append(line, POINT{int32(xOf(q.X)), int32(ax.yOf(math.Max(ax.lo, math.Min(ax.hi, q.Y)), y, h))})
			}
		}
		if len(line) > 1 {
			c := d.t.Text
			if si < len(ds.PointColors) && len(ds.Trend) > 1 {
				c = mix(ds.PointColors[si], d.t.Text, 0.35)
			}
			d.p.lines(line, c, float32(d.px(2)))
		}
	}
	// X axis: five labels
	xf := ds.XFmt
	if xf == nil {
		xf = func(f float64) string { return shortKr(f) + " km" }
	}
	for k := 0; k <= 4; k++ {
		v := xlo + (xhi-xlo)*float64(k)/4
		lx := xOf(v)
		flags := uint32(DT_CENTER | DT_SINGLELINE)
		bx := lx - d.px(45)
		switch k {
		case 0:
			flags, bx = DT_LEFT|DT_SINGLELINE, lx
		case 4:
			flags, bx = DT_RIGHT|DT_SINGLELINE, lx-d.px(90)
		}
		d.later(xf(v), bx, y+h+d.px(4), d.px(90), d.px(18), d.t.Muted, d.a.font, flags)
	}
}

// pie fills a pie slice (GDI+).
func (p *painter) pie(x, y, w, h int, start, sweep float32, color uint32) {
	if p.g == 0 {
		return
	}
	var br uintptr
	pGdipCreateSolidFill.Call(argb(color, 235), uintptr(unsafe.Pointer(&br)))
	pGdipFillPieI.Call(p.g, br, uintptr(x), uintptr(y), uintptr(w), uintptr(h), uintptr(math.Float32bits(start)), uintptr(math.Float32bits(sweep)))
	pGdipDeleteBrush.Call(br)
}

// boxForm draws a price range per label: the bar spans the middle half
// (25–75 %), the thin line 10–90 %, the mark is the median.
func (d *drawCtx) boxForm(ds *dataset, x, y, w, h int) {
	hi := 0.0
	for _, bs := range ds.Boxes {
		for _, b := range bs {
			if !math.IsNaN(b[4]) {
				hi = math.Max(hi, b[4])
			}
		}
	}
	if hi == 0 {
		d.message(ds.Empty, x, y, w, h)
		return
	}
	lo := math.Inf(1)
	for _, bs := range ds.Boxes {
		for _, b := range bs {
			if !math.IsNaN(b[0]) {
				lo = math.Min(lo, b[0])
			}
		}
	}
	ax := d.axis(lo, hi, true)
	d.gridAxis(x, y, w, h, ax, ds.Fmt)
	d.xLabels(ds, x, y, w, h)
	n := max(1, len(ds.Labels))
	k := max(1, len(ds.Boxes))
	slotW := float64(w) / float64(n)
	bw := math.Max(3, slotW*0.7/float64(k))
	yOf := func(v float64) int { return ax.yOf(v, y, h) }
	for si, bs := range ds.Boxes {
		col := ds.Series[si].Color
		for i, b := range bs {
			if math.IsNaN(b[2]) || i >= n {
				continue
			}
			cx := x + int(float64(i)*slotW+slotW*0.15+float64(si)*bw+bw/2)
			d.p.rect(cx, yOf(b[4]), max(1, d.px(1)), yOf(b[0])-yOf(b[4]), col, 160)               // 10–90 %
			d.p.rect(cx-int(bw/2)+1, yOf(b[3]), max(2, int(bw)-2), yOf(b[1])-yOf(b[3]), col, 200) // 25–75 %
			d.p.rect(cx-int(bw/2), yOf(b[2])-d.px(1), max(3, int(bw)), max(2, d.px(2)), d.t.Text, 255)
		}
	}
	// hover: the whole range for each label
	for i := 0; i < len(ds.Labels); i++ {
		lines := []string{ds.Labels[i]}
		for si, bs := range ds.Boxes {
			if i < len(bs) && !math.IsNaN(bs[i][2]) {
				b := bs[i]
				name := ""
				if len(ds.Boxes) > 1 {
					name = ds.Series[si].Name + ": "
				}
				lines = append(lines, fmt.Sprintf("%smedian %s · middle half %s–%s · most %s–%s", name, ds.Fmt(b[2]), ds.Fmt(b[1]), ds.Fmt(b[3]), ds.Fmt(b[0]), ds.Fmt(b[4])))
			}
		}
		var click func()
		if ds.Click != nil {
			i := i
			click = func() { ds.Click(i, -1) }
			lines = append(lines, "(click to show only this)")
		}
		d.hover(x+int(float64(i)*slotW), y-d.px(10), max(1, int(slotW)), h+d.px(28), strings.Join(lines, "\n"), click)
	}
}

// heatForm draws a price map: rows (model years) × columns (km bands),
// darker = dearer. Empty cells have too few listings.
func (d *drawCtx) heatForm(ds *dataset, x, y, w, h int) {
	rows, cols := len(ds.HeatRows), len(ds.Labels)
	if rows == 0 || cols == 0 {
		d.message(ds.Empty, x, y, w, h)
		return
	}
	lo, hi := math.Inf(1), 0.0
	for _, r := range ds.Heat {
		for _, v := range r {
			if v > 0 {
				lo, hi = math.Min(lo, v), math.Max(hi, v)
			}
		}
	}
	if hi == 0 {
		d.message(ds.Empty, x, y, w, h)
		return
	}
	labW := d.px(38)
	cellW := (w - labW) / cols
	avail := h - d.px(4) // room above the km labels
	minH := d.px(15)
	if rows*minH > avail { // too many model years: show the newest that fit
		over := rows - max(1, avail/minH)
		ds.HeatRows, ds.Heat, rows = ds.HeatRows[over:], ds.Heat[over:], rows-over
	}
	cellH := min(d.px(34), avail/max(1, rows))
	base := ds.Series[0].Color
	for ri := 0; ri < rows; ri++ {
		yy := y + ri*cellH
		if cellH >= d.px(14) || ri%2 == 0 {
			d.later(ds.HeatRows[ri], x, yy, labW-d.px(4), cellH, d.t.Muted, d.a.font, DT_SINGLELINE|DT_VCENTER|DT_RIGHT)
		}
		for ci := 0; ci < cols; ci++ {
			v := ds.Heat[ri][ci]
			cx := x + labW + ci*cellW
			if v <= 0 {
				fillRect(d.hdc, RECT{int32(cx + 1), int32(yy + 1), int32(cx + cellW - 1), int32(yy + cellH - 1)}, mix(d.t.Panel, d.t.Line, 0.35))
				continue
			}
			f := 0.15 + 0.85*(v-lo)/math.Max(1, hi-lo)
			fillRect(d.hdc, RECT{int32(cx + 1), int32(yy + 1), int32(cx + cellW - 1), int32(yy + cellH - 1)}, mix(d.t.Panel, base, f))
			if cellH >= d.px(16) && cellW >= d.px(40) {
				fg := d.t.Text
				if f > 0.6 {
					fg = rgb(255, 255, 255)
				}
				d.later(ds.Fmt(v), cx, yy, cellW, cellH, fg, d.a.font, DT_SINGLELINE|DT_VCENTER|DT_CENTER)
			}
			tip := fmt.Sprintf("%s, %s km\nmedian %s", ds.HeatRows[ri], ds.Labels[ci], ds.Fmt(v))
			var click func()
			if ds.Click != nil {
				ri := ri
				click = func() { ds.Click(ri, ci) }
				tip += "\n(click to show only this year)"
			}
			d.hover(cx, yy, cellW, cellH, tip, click)
		}
	}
	// km labels: on two staggered lines when they don't fit side by side
	widest := 0
	for _, l := range ds.Labels {
		widest = max(widest, d.a.textW(l, d.a.font))
	}
	stagger := widest+d.px(4) > cellW
	for ci, l := range ds.Labels {
		ly := y + rows*cellH + d.px(2)
		if stagger && ci%2 == 1 {
			ly += d.px(15)
		}
		d.later(l, x+labW+ci*cellW-cellW/2, ly, 2*cellW, d.px(16), d.t.Muted, d.a.font, DT_SINGLELINE|DT_CENTER)
	}
}

// rawRange is the smallest and largest value in a data set.
func rawRange(ds *dataset) (lo, hi float64, ok bool) {
	lo, hi = math.Inf(1), math.Inf(-1)
	for _, s := range ds.Series {
		for _, v := range s.Vals {
			if !math.IsNaN(v) {
				lo, hi = math.Min(lo, v), math.Max(hi, v)
			}
		}
	}
	if math.IsInf(lo, 1) {
		return 0, 1, false
	}
	return lo, hi, true
}

// scalable says whether a form has a value axis the user can adjust.
func scalable(form string) bool {
	return form == fLine || form == fBars || form == fBox || form == fDots
}
