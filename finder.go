package main

// Tools › Finder: the listings for sale that fit your criteria, ranked by
// what you choose – most below the expected price for its model, year and
// km (best value), biggest price drop, cheapest, lowest km, newest or
// longest on FINN.

import (
	"math"
	"sort"
	"strings"
	"time"
)

type FinderQuery struct {
	Name      string  `json:"name,omitempty"`
	Market    string  `json:"market"`
	Make      string  `json:"make,omitempty"`
	Model     string  `json:"model,omitempty"`
	YearFrom  int     `json:"yf,omitempty"`
	YearTo    int     `json:"yt,omitempty"`
	KmMax     int     `json:"kmMax,omitempty"`
	PriceFrom float64 `json:"pf,omitempty"`
	PriceTo   float64 `json:"pt,omitempty"`
	Fuel      string  `json:"fuel,omitempty"` // fuelGroup: bensin, diesel, el, hybrid
	Gear      string  `json:"gear,omitempty"` // auto, manual
	Seller    string  `json:"seller,omitempty"`
	HPMin     int     `json:"hpMin,omitempty"`
	Rank      string  `json:"rank"`
}

var finderRanks = []statChoice{
	{"value", "Best value: most below the expected price", "Its price against what the same model, year and km is listed at."},
	{"drop", "Biggest price drop since listed", ""},
	{"cheap", "Cheapest", ""},
	{"km", "Lowest kilometres", ""},
	{"new", "Newest model year, then lowest km", ""},
	{"days", "Longest on FINN (room to bargain?)", ""},
}

type FinderRow struct {
	Rec      MarketRec
	Expected float64 // what its model, year and km is listed at (0 = too few to say)
	Diff     float64 // price against expected: −0.12 = 12 % under
	Drop     float64 // price drop since first listed, share of the first price
	Days     int
}

type FinderResult struct {
	Rows    []FinderRow // ranked, at most 100
	Matched int         // listings that fit the criteria
	Rated   int         // of those, how many have an expected price
	All     []ScatterPoint
	Err     string
}

// expectedPrices fits, per model family, ln(price) on model year and km over
// the used listings for sale, and gives each listing its expected price.
// Families with fewer than 8 listings get none.
func expectedPrices(ma *marketAnalysis) map[*MarketRec]float64 {
	return expectedFor(ma, func(r *MarketRec, in *recInfo) bool { return r.Gone == 0 })
}

// expectedFor fits the model on the listings include lets in (e.g. all that
// were for sale in a period) and gives each of them its expected price.
func expectedFor(ma *marketAnalysis, include func(r *MarketRec, in *recInfo) bool) map[*MarketRec]float64 {
	fams := map[string][]*MarketRec{}
	for r, in := range ma.info {
		if include(r, in) && in.Excl == "" && !in.New && in.DupOf == nil && r.Price > 0 && r.Year > 1900 && in.Family != "" {
			fams[in.MakeKey+"|"+in.Family] = append(fams[in.MakeKey+"|"+in.Family], r)
		}
	}
	out := map[*MarketRec]float64{}
	for _, rs := range fams {
		if len(rs) < 8 {
			continue
		}
		var y0, k0 float64
		hasKm := 0
		for _, r := range rs {
			y0 += float64(r.Year)
			if r.Km > 0 {
				k0 += float64(r.Km)
				hasKm++
			}
		}
		y0 /= float64(len(rs))
		if hasKm > 0 {
			k0 /= float64(hasKm)
		}
		pt := func(r *MarketRec) fitPt {
			km := float64(r.Km)
			if r.Km <= 0 {
				km = k0 // boats: no km, the year carries it
			}
			return fitPt{float64(r.Year) - y0, (km - k0) / 10000, math.Log(r.Price)}
		}
		var pts []fitPt
		for _, r := range rs {
			pts = append(pts, pt(r))
		}
		a, b, c := fit3(pts, 0.10, -0.02)
		// leave out the ones far off, fit again
		var res []float64
		for _, p := range pts {
			res = append(res, math.Abs(p.y-(a+b*p.x1+c*p.x2)))
		}
		if mad := median(res) * 1.4826; mad > 0 {
			var keep []fitPt
			for i, p := range pts {
				if res[i] <= 3*mad {
					keep = append(keep, p)
				}
			}
			if len(keep) >= 8 {
				a, b, c = fit3(keep, 0.10, -0.02)
			}
		}
		// each model year against its neighbours (±2 years): old vehicles lose
		// value more slowly than new, so one line for all years would make
		// the oldest look cheap
		byYear := map[int][]*MarketRec{}
		for _, r := range rs {
			byYear[r.Year] = append(byYear[r.Year], r)
		}
		for y, own := range byYear {
			var near []fitPt
			for _, r := range rs {
				if abs(r.Year-y) <= 2 {
					p := pt(r)
					p.x1 = float64(r.Year - y)
					near = append(near, p)
				}
			}
			la, lb, lc := a+b*(float64(y)-y0), b, c // the family's line, if too few nearby
			if len(near) >= 8 {
				la, lb, lc = fit3(near, b, c)
				var res []float64
				for _, p := range near {
					res = append(res, math.Abs(p.y-(la+lb*p.x1+lc*p.x2)))
				}
				if mad := median(res) * 1.4826; mad > 0 {
					var keep []fitPt
					for i, p := range near {
						if res[i] <= 3*mad {
							keep = append(keep, p)
						}
					}
					if len(keep) >= 8 {
						la, lb, lc = fit3(keep, b, c)
					}
				}
			}
			for _, r := range own {
				p := pt(r)
				out[r] = math.Exp(la + lc*p.x2)
			}
			_ = lb
		}
	}
	return out
}

func findBest(db *MarketDB, q FinderQuery, now time.Time) FinderResult {
	var res FinderResult
	ma := analyse(db)
	exp := expectedPrices(ma)
	today := dayNum(now)
	mk := ""
	if q.Make != "" {
		mk = makeKey(q.Make)
	}
	model := strings.ToLower(strings.TrimSpace(q.Model))
	var rows []FinderRow
	for r, in := range ma.info {
		if r.Gone != 0 || in.Excl != "" || in.DupOf != nil || r.Price <= 0 {
			continue
		}
		switch q.Seller {
		case "new":
			if !in.New {
				continue
			}
		case "private":
			if in.New || in.Dealer {
				continue
			}
		case "dealer":
			if in.New || !in.Dealer {
				continue
			}
		default: // used, any seller
			if in.New {
				continue
			}
		}
		if mk != "" && !strings.HasPrefix(in.MakeKey, mk) {
			continue
		}
		if model != "" && !strings.Contains(strings.ToLower(r.model()), model) && !strings.Contains(strings.ToLower(r.Model), model) {
			continue
		}
		if q.YearFrom > 0 && r.Year < q.YearFrom || q.YearTo > 0 && r.Year > q.YearTo {
			continue
		}
		if q.KmMax > 0 && (r.Km <= 0 || r.Km > q.KmMax) {
			continue
		}
		if q.PriceFrom > 0 && r.Price < q.PriceFrom || q.PriceTo > 0 && r.Price > q.PriceTo {
			continue
		}
		if q.Fuel != "" && fuelGroup(r.Fuel) != q.Fuel {
			continue
		}
		if q.Gear != "" {
			g := strings.ToLower(r.Gear)
			if q.Gear == "auto" && !strings.Contains(g, "auto") || q.Gear == "manual" && !strings.Contains(g, "manu") {
				continue
			}
		}
		if q.HPMin > 0 && r.HP < q.HPMin {
			continue
		}
		row := FinderRow{Rec: *r, Expected: exp[r], Days: today - ma.firstOfChain(r)}
		if row.Expected > 0 {
			row.Diff = r.Price/row.Expected - 1
			res.Rated++
		}
		if len(r.Hist) > 0 { // the price history: the first price it was listed at
			if first := float64(r.Hist[0][1]); first > r.Price {
				row.Drop = 1 - r.Price/first
			}
		}
		rows = append(rows, row)
		if r.Km > 0 || q.Market == "boat" {
			x := float64(r.Km)
			if q.Market == "boat" {
				x = float64(r.Year)
			}
			res.All = append(res.All, ScatterPoint{x, r.Price})
		}
	}
	res.Matched = len(rows)
	if len(rows) == 0 {
		res.Err = "Nothing for sale fits these criteria."
		return res
	}
	less := map[string]func(a, b FinderRow) bool{
		"value": func(a, b FinderRow) bool {
			if (a.Expected > 0) != (b.Expected > 0) {
				return a.Expected > 0
			}
			return a.Diff < b.Diff
		},
		"drop":  func(a, b FinderRow) bool { return a.Drop > b.Drop },
		"cheap": func(a, b FinderRow) bool { return a.Rec.Price < b.Rec.Price },
		"km": func(a, b FinderRow) bool {
			if (a.Rec.Km > 0) != (b.Rec.Km > 0) {
				return a.Rec.Km > 0
			}
			return a.Rec.Km < b.Rec.Km
		},
		"new": func(a, b FinderRow) bool {
			if a.Rec.Year != b.Rec.Year {
				return a.Rec.Year > b.Rec.Year
			}
			return a.Rec.Km < b.Rec.Km
		},
		"days": func(a, b FinderRow) bool { return a.Days > b.Days },
	}[q.Rank]
	if less == nil {
		less = func(a, b FinderRow) bool { return a.Diff < b.Diff }
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if less(rows[i], rows[j]) != less(rows[j], rows[i]) {
			return less(rows[i], rows[j])
		}
		return rows[i].Rec.ID < rows[j].Rec.ID
	})
	if q.Rank == "value" { // only those that can be rated
		n := 0
		for n < len(rows) && rows[n].Expected > 0 {
			n++
		}
		rows = rows[:n]
		if n == 0 {
			res.Err = "None of these has enough similar listings to say what it should cost – try another ranking."
		}
	}
	if len(rows) > 100 {
		rows = rows[:100]
	}
	if len(res.All) > 2500 { // the same dots each time
		sort.Slice(res.All, func(i, j int) bool {
			return math.Mod(res.All[i].X*7+res.All[i].Y, 97) < math.Mod(res.All[j].X*7+res.All[j].Y, 97)
		})
		res.All = res.All[:2500]
	}
	res.Rows = rows
	return res
}
