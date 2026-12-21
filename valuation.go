package main

// The market model behind Tools › Value: what a vehicle of a given model,
// year and kilometres is listed at on FINN, what similar ones went for, and
// what the same class of vehicle from other makes costs.
//
// Within the model (and nearby model years) the asking price is fitted as
//   ln(price) = a + b·(year − your year) + c·(km − your km)/10 000
// so a is your vehicle's expected price, b how much a year newer is worth
// and c what 10 000 km costs. Listings far off the line are left out and the
// line fitted again.

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

type ValueQuery struct {
	Make, Model string
	Year, Km    int
	Fuel        string // from the register, if known
	HP, Kg      int
}

type ValueComp struct {
	Rec  MarketRec
	Adj  float64 // its price moved to your year and km
	Dist float64
}

type OtherModel struct {
	Name   string
	Median float64 // at your year and km
	N      int
	Diff   float64 // against your expected price (0.06 = 6 % dearer)
}

type ValueResult struct {
	Q                  ValueQuery
	Market, FamilyName string
	N, NGone           int     // listings the fit used: for sale, and gone
	YearFrom, YearTo   int     // the model years compared
	Asking, Lo, Hi     float64 // expected asking price, normal range (middle half)
	Sale               float64 // likely sale price
	SaleN              int     // how many gone listings that rests on (0 = a rough rule)
	Per10k             float64 // kr per 10 000 km (negative = cheaper)
	PerYearPct         float64 // % per year newer
	Comps              []ValueComp
	Points             []ScatterPoint // similar ones for sale: km, price
	GonePts            []ScatterPoint // similar ones that went: km, last price
	Curve              []ScatterPoint // the expected price along km, at your year
	Others             []OtherModel
	Err                string
}

// fuelGroup puts FINN's and the register's fuel names in four groups.
func fuelGroup(s string) string {
	l := strings.ToLower(s)
	switch {
	case l == "":
		return ""
	case strings.Contains(l, "plug") || strings.Contains(l, "hybrid") || strings.Contains(l, "+"):
		return "hybrid"
	case strings.Contains(l, "elektr") || l == "el":
		return "el"
	case strings.Contains(l, "diesel"):
		return "diesel"
	case strings.Contains(l, "bensin") || strings.Contains(l, "petrol"):
		return "bensin"
	}
	return l
}

// solve3 solves a 3×3 system (false if it has no single answer).
func solve3(m [3][3]float64, v [3]float64) ([3]float64, bool) {
	det := func(a [3][3]float64) float64 {
		return a[0][0]*(a[1][1]*a[2][2]-a[1][2]*a[2][1]) - a[0][1]*(a[1][0]*a[2][2]-a[1][2]*a[2][0]) + a[0][2]*(a[1][0]*a[2][1]-a[1][1]*a[2][0])
	}
	d := det(m)
	if math.Abs(d) < 1e-9 {
		return [3]float64{}, false
	}
	var out [3]float64
	for k := 0; k < 3; k++ {
		mk := m
		for r := 0; r < 3; r++ {
			mk[r][k] = v[r]
		}
		out[k] = det(mk) / d
	}
	return out, true
}

type fitPt struct{ x1, x2, y float64 }

// fit3 fits y = a + b·x1 + c·x2 by least squares. When there is too little
// spread in a direction, that slope is held at the fallback.
func fit3(pts []fitPt, fb, fc float64) (a, b, c float64) {
	var s [3][3]float64
	var v [3]float64
	for _, p := range pts {
		x := [3]float64{1, p.x1, p.x2}
		for i := 0; i < 3; i++ {
			for j := 0; j < 3; j++ {
				s[i][j] += x[i] * x[j]
			}
			v[i] += x[i] * p.y
		}
	}
	if r, ok := solve3(s, v); ok && len(pts) >= 6 && r[1] > -0.05 && r[1] < 0.5 && r[2] < 0.02 && r[2] > -0.5 {
		return r[0], r[1], r[2]
	}
	// held slopes: only the level is fitted
	sum := 0.0
	for _, p := range pts {
		sum += p.y - fb*p.x1 - fc*p.x2
	}
	return sum / float64(max(1, len(pts))), fb, fc
}

// valueOf works out what the query is worth, from one category's database.
func valueOf(db *MarketDB, q ValueQuery, now time.Time) ValueResult {
	res := ValueResult{Q: q}
	if q.Make == "" || q.Model == "" || q.Year < 1950 || q.Km < 0 {
		res.Err = "Give make, model, model year and kilometres."
		return res
	}
	ma := analyse(db)
	mk := makeKey(q.Make)
	mi := modelOf(mk, q.Model)
	fam := mergedFamily(mk, mi.Family)
	res.FamilyName = mi.FamilyName
	today := dayNum(now)
	ok := func(r *MarketRec, in *recInfo) bool {
		return in.Excl == "" && !in.New && in.DupOf == nil && r.Price > 0 && r.Km > 0 && r.Year > 1900 &&
			(r.Gone == 0 || today-r.Gone <= 120)
	}
	var fam0 []*MarketRec
	for r, in := range ma.info {
		if in.MakeKey == mk && in.Family == fam && ok(r, in) {
			fam0 = append(fam0, r)
		}
	}
	if len(fam0) == 0 {
		res.Err = fmt.Sprintf("No %s %s in the collected data yet.", calmCaps(q.Make), q.Model)
		return res
	}
	// nearby model years: wider when there are few
	var comps []*MarketRec
	for _, w := range []int{2, 3, 4, 6} {
		comps = comps[:0]
		forSale := 0
		for _, r := range fam0 {
			if abs(r.Year-q.Year) <= w {
				comps = append(comps, r)
				if r.Gone == 0 {
					forSale++
				}
			}
		}
		res.YearFrom, res.YearTo = q.Year-w, q.Year+w
		if forSale >= 10 {
			break
		}
	}
	var sale, gone []*MarketRec
	for _, r := range comps {
		if r.Gone == 0 {
			sale = append(sale, r)
		} else if r.Out != outWithdrawn && r.Out != outUnregistered { // only ones that may have sold (outcome.go)
			gone = append(gone, r)
		}
	}
	if len(sale) < 3 {
		res.Err = fmt.Sprintf("Only %d %s %s for sale around %d – too few to say.", len(sale), calmCaps(q.Make), mi.FamilyName, q.Year)
		return res
	}
	pt := func(r *MarketRec) fitPt {
		return fitPt{float64(r.Year - q.Year), float64(r.Km-q.Km) / 10000, math.Log(r.Price)}
	}
	// fallback slopes: 10 % a year, 2 % per 10 000 km
	fb, fc := 0.10, -0.02
	var pts []fitPt
	for _, r := range sale {
		pts = append(pts, pt(r))
	}
	a, b, c := fit3(pts, fb, fc)
	// leave out the ones far off the line, fit again
	resid := func(p fitPt) float64 { return p.y - (a + b*p.x1 + c*p.x2) }
	var rs []float64
	for _, p := range pts {
		rs = append(rs, math.Abs(resid(p)))
	}
	mad := median(rs) * 1.4826
	if mad > 0 {
		var keep []fitPt
		var keepRecs []*MarketRec
		for i, p := range pts {
			if math.Abs(resid(p)) <= 3*mad {
				keep, keepRecs = append(keep, p), append(keepRecs, sale[i])
			}
		}
		if len(keep) >= 3 {
			pts, sale = keep, keepRecs
			a, b, c = fit3(pts, fb, fc)
		}
	}
	res.N = len(sale)
	res.Asking = math.Exp(a)
	var signed []float64
	for _, p := range pts {
		signed = append(signed, resid(p))
	}
	sort.Float64s(signed)
	res.Lo, res.Hi = math.Exp(a+quantile(signed, 0.25)), math.Exp(a+quantile(signed, 0.75))
	res.Per10k = res.Asking * (math.Exp(c) - 1)
	res.PerYearPct = (math.Exp(b) - 1) * 100
	// what similar ones went for: their last price against the line
	var ratios []float64
	for _, r := range gone {
		p := pt(r)
		ratios = append(ratios, math.Exp(p.y-(a+b*p.x1+c*p.x2)))
		res.GonePts = append(res.GonePts, ScatterPoint{float64(r.Km), r.Price})
	}
	res.NGone = len(gone)
	if len(ratios) >= 5 {
		res.Sale, res.SaleN = res.Asking*math.Min(1.05, median(ratios)), len(ratios)
	} else {
		res.Sale = res.Asking * 0.95 // a usual few per cent off
	}
	// the nearest for sale, prices moved to your year and km
	for _, r := range sale {
		p := pt(r)
		res.Points = append(res.Points, ScatterPoint{float64(r.Km), r.Price})
		res.Comps = append(res.Comps, ValueComp{Rec: *r, Adj: math.Exp(p.y - b*p.x1 - c*p.x2),
			Dist: math.Abs(p.x1) + math.Abs(p.x2)/3})
	}
	sort.Slice(res.Comps, func(i, j int) bool { return res.Comps[i].Dist < res.Comps[j].Dist })
	if len(res.Comps) > 12 {
		res.Comps = res.Comps[:12]
	}
	maxKm := float64(q.Km) * 1.3
	for _, p := range res.Points {
		maxKm = math.Max(maxKm, p.X)
	}
	for k := 0.0; k <= maxKm; k += maxKm / 24 {
		res.Curve = append(res.Curve, ScatterPoint{k, math.Exp(a + c*(k-float64(q.Km))/10000)})
	}
	res.Others = sameClass(ma, q, mk, fam, b, c, res.Asking, today, fam0)
	return res
}

// sameClass: other makes' models of the same kind – body (or MC type),
// fuel, ±25 % horsepower and model year ±2 – their median at your year and km.
func sameClass(ma *marketAnalysis, q ValueQuery, mk, fam string, b, c, yours float64, today int, own []*MarketRec) []OtherModel {
	// the kind: what most of your model's listings say
	kinds := map[string]int{}
	hp := q.HP
	var hps []float64
	for _, r := range own {
		kinds[r.Body+"|"+r.Cls]++
		if r.HP > 0 {
			hps = append(hps, float64(r.HP))
		}
	}
	kind, best := "", 0
	for k, n := range kinds {
		if n > best || n == best && k < kind {
			kind, best = k, n
		}
	}
	if hp == 0 && len(hps) >= 3 {
		hp = int(median(hps))
	}
	fuel := fuelGroup(q.Fuel)
	if fuel == "" {
		fuels := map[string]int{}
		for _, r := range own {
			fuels[fuelGroup(r.Fuel)]++
		}
		for f, n := range fuels {
			if f != "" && n > fuels[fuel] {
				fuel = f
			}
		}
	}
	type acc struct {
		prices []float64
		names  nameCounter
	}
	groups := map[string]*acc{}
	for r, in := range ma.info {
		if in.Excl != "" || in.New || in.DupOf != nil || r.Gone != 0 || r.Price <= 0 || r.Km <= 0 || r.Year < 1900 {
			continue
		}
		if in.MakeKey == mk && in.Family == fam || r.Body+"|"+r.Cls != kind || abs(r.Year-q.Year) > 2 {
			continue
		}
		if fuel != "" && fuelGroup(r.Fuel) != fuel {
			continue
		}
		if hp > 0 && (r.HP <= 0 || math.Abs(float64(r.HP-hp)) > 0.25*float64(hp)) {
			continue
		}
		k := in.MakeKey + "|" + in.Family
		g := groups[k]
		if g == nil {
			g = &acc{names: nameCounter{}}
			groups[k] = g
		}
		adj := r.Price * math.Exp(-b*float64(r.Year-q.Year)-c*float64(r.Km-q.Km)/10000)
		g.prices = append(g.prices, adj)
		g.names.add(k, calmCaps(r.Make)+" "+modelOf(in.MakeKey, r.model()).FamilyName, 1)
	}
	var out []OtherModel
	for k, g := range groups {
		if len(g.prices) < 3 {
			continue
		}
		m := median(g.prices)
		out = append(out, OtherModel{Name: g.names.best(k), Median: m, N: len(g.prices), Diff: m/yours - 1})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].N > out[j].N || out[i].N == out[j].N && out[i].Name < out[j].Name })
	if len(out) > 6 {
		out = out[:6]
	}
	return out
}

// marketOfClass: which category a technical class belongs to ("" = unknown).
func marketOfClass(class string) string {
	c := strings.ToUpper(class)
	switch {
	case strings.HasPrefix(c, "M1"), strings.HasPrefix(c, "N1"):
		return "car"
	case strings.HasPrefix(c, "L"):
		return "mc"
	}
	return ""
}
