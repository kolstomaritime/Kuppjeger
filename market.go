package main

// Market analysis on top of the stored records, worked out when the data is
// read (so the rules can improve without collecting anything again):
//
//   - segment: new bike/car from a dealer, used from a dealer, used from a private seller
//   - left out: prices that aren't sale prices (leasing, rent, monthly, toys,
//     deposits) – kept in the database, just not in the statistics
//   - duplicates: the same vehicle in several ads at the same time counts once
//   - reposts: an ad deleted and posted again is one listing, not "sold" + "new"

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// StatFilter is what the user has chosen on the statistics page.
type StatFilter struct {
	NoSameCar      bool         `json:"-"`                 // skip the same-car line (a quick look, e.g. which types exist)
	Segment        string       `json:"segment,omitempty"` // used (default), private, dealer, new, all
	Type           string       `json:"type,omitempty"`    // "c:<class>" or "c:<class>|b:<body>" ("" = all types)
	YearFrom       int          `json:"yearFrom,omitempty"`
	YearTo         int          `json:"yearTo,omitempty"`
	KmMax          int          `json:"kmMax,omitempty"`
	PriceFrom      float64      `json:"priceFrom,omitempty"`
	PriceTo        float64      `json:"priceTo,omitempty"`
	ShowExcluded   bool         `json:"showExcluded,omitempty"`
	KeepDuplicates bool         `json:"keepDuplicates,omitempty"`
	Custom         []CustomStat `json:"-"` // the user's own statistics to work out too
}

var segmentKeys = []string{"used", "private", "dealer", "new", "all"}
var segmentNames = []string{"Used – all sellers", "Used – private sellers", "Used – dealers", "New", "New and used"}

func segmentName(k string) string {
	for i, s := range segmentKeys {
		if s == k {
			return segmentNames[i]
		}
	}
	return segmentNames[0]
}

// recInfo is what the analysis knows about one stored listing.
type recInfo struct {
	MakeKey, Family, Variant string
	New                      bool
	Dealer                   bool
	Excl                     string     // why it is left out of the statistics ("" = it counts)
	DupOf                    *MarketRec // the same vehicle in another ad at the same time
	RelistOf                 *MarketRec // this ad is a repost of an earlier one
	RelistedAs               *MarketRec // this ad was deleted and posted again
}

type marketAnalysis struct {
	info     map[*MarketRec]*recInfo
	excluded map[string]int
	dups     int
	relists  int
}

var (
	analysisMu    sync.Mutex
	analysisCache = map[*MarketDB]struct {
		stamp string
		a     *marketAnalysis
	}{}
)

// isVehicleDB says whether a database holds cars, MC, boats or caravans.
func isVehicleDB(db *MarketDB) bool { return strings.HasPrefix(db.Path, "/mobility/") }

var (
	reLeasing = regexp.MustCompile(`(?i)leasing|utleie|\bleie\b|til leie|pr\.? ?mnd|per mnd|/ ?mnd|månedspris|mndpris|delbetal|månedlig`)
	reToy     = regexp.MustCompile(`(?i)balance|minimoto|mini moto|barnesykkel|barnemotor|for barn|\bbarn\b|julegave|sparkesykkel|el-?sparkesykkel|leketøy`)
	reWanted  = regexp.MustCompile(`(?i)^\s*(ønskes kjøpt|kjøpes|søker)\b`)
)

// analyse works out segments, exclusions, duplicates and reposts for a
// database. Cached until the database changes. Call with dbMu held (read) or
// on a database nobody else is changing.
func analyse(db *MarketDB) *marketAnalysis {
	vv := 0
	for _, r := range db.Recs {
		vv += r.VVDay & 1 // changes when register answers arrive
		if r.VVDay != 0 {
			vv += 2
		}
	}
	stamp := fmt.Sprintf("%d|%d|%d|m%d|v%d", len(db.Recs), len(db.Runs), db.FirstDay, currentMergeVersion(), vv)
	if n := len(db.Runs); n > 0 {
		stamp += fmt.Sprintf("|%d|%d", db.Runs[n-1].Day, db.Runs[n-1].Count)
	}
	analysisMu.Lock()
	if c, ok := analysisCache[db]; ok && c.stamp == stamp {
		analysisMu.Unlock()
		return c.a
	}
	analysisMu.Unlock()

	ma := &marketAnalysis{info: make(map[*MarketRec]*recInfo, len(db.Recs)), excluded: map[string]int{}}
	vehicle := isVehicleDB(db)
	recs := make([]*MarketRec, 0, len(db.Recs))
	for _, r := range db.Recs {
		recs = append(recs, r)
	}
	sort.Slice(recs, func(i, j int) bool { // oldest first, stable
		if recs[i].First != recs[j].First {
			return recs[i].First < recs[j].First
		}
		return recs[i].ID < recs[j].ID
	})
	for _, r := range recs {
		in := &recInfo{Dealer: r.Seller == "Forhandler" || r.Seller == "Dealer" || r.Seller == "Firma"}
		if r.Make != "" {
			in.MakeKey = makeKey(r.Make)
			mi := modelOf(in.MakeKey, r.model())
			in.Family, in.Variant = mergedFamily(in.MakeKey, mi.Family), mi.Variant
		}
		if vehicle {
			switch r.Sale {
			case "new":
				in.New = true
			case "used", "leasing", "auction", "rent", "wanted":
				in.New = false
			default: // FINN didn't say: model year and kilometres decide
				fy := dayTime(r.First).Year()
				in.New = (r.Year >= fy && r.Km <= 500) || (in.Dealer && r.Year >= fy-1 && r.Km <= 100)
			}
		}
		text := r.Title + " " + r.Model
		switch {
		case r.Price <= 0:
			in.Excl = "no price"
		case r.Sale == "leasing" || r.Sale == "rent":
			in.Excl = "leasing, rent or monthly price"
		case r.Sale == "auction":
			in.Excl = "auction (starting bid, not a price)"
		case r.Sale == "wanted":
			in.Excl = "wanted ad, not for sale"
		case reWanted.MatchString(r.Title):
			in.Excl = "wanted ad, not for sale"
		case reLeasing.MatchString(text):
			in.Excl = "leasing, rent or monthly price"
		case vehicle && reToy.MatchString(text):
			in.Excl = "toy or children's vehicle"
		case vehicle && r.Price < 2000:
			in.Excl = "price too low to be real"
		}
		ma.info[r] = in
	}

	// prices far from similar vehicles: deposits, monthly prices, parts, typos
	if vehicle {
		peers := map[string][]float64{}
		key := func(in *recInfo) string { return fmt.Sprintf("%s|%s|%v", in.MakeKey, in.Family, in.New) }
		for _, r := range recs {
			if in := ma.info[r]; in.Excl == "" && in.Family != "" {
				peers[key(in)] = append(peers[key(in)], r.Price)
			}
		}
		meds := map[string]float64{}
		for k, ps := range peers {
			if len(ps) >= 5 {
				meds[k] = median(ps)
			}
		}
		for _, r := range recs {
			in := ma.info[r]
			if in.Excl != "" || in.Family == "" {
				continue
			}
			m := meds[key(in)]
			switch {
			case m > 0 && r.Price < m*0.25:
				in.Excl = "far below similar (deposit, monthly price or parts?)"
			case m > 0 && r.Price > m*5:
				in.Excl = "far above similar (typo or wrong model?)"
			}
		}
	}
	for _, in := range ma.info {
		if in.Excl != "" {
			ma.excluded[in.Excl]++
		}
	}

	// the same used vehicle in several ads at once: same make, model, year,
	// km and price, and the ads were up at the same time. (New vehicles are
	// left alone – a dealer with five identical new bikes really has five.)
	if vehicle {
		groups := map[string][]*MarketRec{}
		for _, r := range recs {
			in := ma.info[r]
			if in.Excl != "" || in.MakeKey == "" || in.New && r.IDH == "" {
				continue
			}
			k := fmt.Sprintf("%s|%s|%d|%d|%.0f", in.MakeKey, in.Variant, r.Year, r.Km, r.Price/100)
			if r.IDH != "" { // the registration/chassis number says for sure
				k = "id:" + r.IDH
			}
			groups[k] = append(groups[k], r)
		}
		for _, g := range groups {
			for i := 1; i < len(g); i++ {
				for j := 0; j < i; j++ {
					a, b := g[j], g[i]
					if ma.info[a].DupOf == nil && a.First <= b.Last && b.First <= a.Last {
						ma.info[b].DupOf = a
						ma.dups++
						break
					}
				}
			}
		}
	}

	// reposts: an ad disappears and the same vehicle turns up again shortly
	// after (or just before) from the same kind of seller in the same place
	if vehicle {
		groups := map[string][]*MarketRec{}
		for _, r := range recs {
			in := ma.info[r]
			if in.MakeKey == "" || in.DupOf != nil {
				continue
			}
			k := fmt.Sprintf("%s|%s|%d|%v|%s", in.MakeKey, in.Variant, r.Year, in.Dealer, strings.ToLower(r.Loc))
			if r.IDH != "" {
				k = "id:" + r.IDH
			}
			groups[k] = append(groups[k], r)
		}
		for _, g := range groups {
			if len(g) < 2 {
				continue
			}
			for _, old := range g {
				if old.Gone == 0 || ma.info[old].RelistedAs != nil {
					continue
				}
				for _, nw := range g {
					ni := ma.info[nw]
					if nw == old || ni.RelistOf != nil || nw.First <= old.First {
						continue
					}
					if nw.First < old.Last-7 || nw.First > old.Gone+30 {
						continue
					}
					sure := old.IDH != "" && old.IDH == nw.IDH // same registration number: same vehicle
					if !sure && (!similarKm(old.Km, nw.Km) || nw.Price > old.Price*1.3 || nw.Price < old.Price*0.7) {
						continue
					}
					ma.info[old].RelistedAs, ni.RelistOf = nw, old
					ma.relists++
					break
				}
			}
		}
	}

	analysisMu.Lock()
	if len(analysisCache) > 64 {
		analysisCache = map[*MarketDB]struct {
			stamp string
			a     *marketAnalysis
		}{}
	}
	analysisCache[db] = struct {
		stamp string
		a     *marketAnalysis
	}{stamp, ma}
	analysisMu.Unlock()
	return ma
}

func similarKm(a, b int) bool {
	if a == 0 && b == 0 {
		return true
	}
	if a == 0 || b == 0 || b < a-100 {
		return false
	}
	d := b - a
	return d <= 500 || float64(d) <= float64(a)*0.03
}

// firstOfChain follows reposts back to when the vehicle was first advertised.
func (ma *marketAnalysis) firstOfChain(r *MarketRec) int {
	f := r.First
	for i := 0; i < 20; i++ {
		p := ma.info[r].RelistOf
		if p == nil {
			break
		}
		r, f = p, p.First
	}
	return f
}

// segmentOK says whether a listing belongs to the chosen segment.
func (in *recInfo) segmentOK(seg string) bool {
	switch seg {
	case "all":
		return true
	case "new":
		return in.New
	case "private":
		return !in.New && !in.Dealer
	case "dealer":
		return !in.New && in.Dealer
	default: // used
		return !in.New
	}
}

// passes says whether a listing counts under the filter.
func (f StatFilter) passes(r *MarketRec, in *recInfo, vehicle bool) bool {
	if in.Excl != "" && !f.ShowExcluded {
		return false
	}
	if in.DupOf != nil && !f.KeepDuplicates {
		return false
	}
	if vehicle {
		if !in.segmentOK(f.Segment) || !f.typeOK(r) {
			return false
		}
		if f.YearFrom > 0 && r.Year < f.YearFrom || f.YearTo > 0 && (r.Year == 0 || r.Year > f.YearTo) {
			return false
		}
		if f.KmMax > 0 && r.Km > f.KmMax {
			return false
		}
	}
	if f.PriceFrom > 0 && r.Price < f.PriceFrom || f.PriceTo > 0 && r.Price > f.PriceTo {
		return false
	}
	return true
}

// describe sums up a filter in a few words, for view names and the info line.
func (f StatFilter) describe(vehicle bool) string {
	var parts []string
	if vehicle {
		parts = append(parts, strings.ToLower(segmentName(f.Segment)[:1])+segmentName(f.Segment)[1:])
		switch {
		case f.YearFrom > 0 && f.YearTo > 0:
			parts = append(parts, fmt.Sprintf("%d–%d", f.YearFrom, f.YearTo))
		case f.YearFrom > 0:
			parts = append(parts, fmt.Sprintf("%d or newer", f.YearFrom))
		case f.YearTo > 0:
			parts = append(parts, fmt.Sprintf("%d or older", f.YearTo))
		}
		if f.KmMax > 0 {
			parts = append(parts, "under "+groupDigits(fmt.Sprint(f.KmMax), false)+" km")
		}
	}
	switch {
	case f.PriceFrom > 0 && f.PriceTo > 0:
		parts = append(parts, shortKr(f.PriceFrom)+"–"+shortKr(f.PriceTo)+" kr")
	case f.PriceFrom > 0:
		parts = append(parts, "from "+shortKr(f.PriceFrom)+" kr")
	case f.PriceTo > 0:
		parts = append(parts, "up to "+shortKr(f.PriceTo)+" kr")
	}
	return strings.Join(parts, " · ")
}

// typeOK says whether a listing has the chosen type ("c:Personbil",
// "c:Personbil|b:SUV/Offroad", "c:Adventure").
func (f StatFilter) typeOK(r *MarketRec) bool {
	if f.Type == "" {
		return true
	}
	cls, body, _ := strings.Cut(f.Type, "|b:")
	if strings.TrimPrefix(cls, "c:") != orStr(r.Cls, "Not sorted yet") {
		return false
	}
	return body == "" || body == orStr(r.Body, "Not sorted yet")
}

// typeGroups counts listings by type (and body type under it, for cars).
func typeGroups(cls map[string]map[string]int) []GroupCount {
	var out []GroupCount
	var names []string
	tot := map[string]int{}
	for c, bs := range cls {
		names = append(names, c)
		for _, n := range bs {
			tot[c] += n
		}
	}
	sort.Slice(names, func(i, j int) bool {
		if tot[names[i]] != tot[names[j]] {
			return tot[names[i]] > tot[names[j]]
		}
		return names[i] < names[j]
	})
	for _, c := range names {
		out = append(out, GroupCount{Name: c, Count: tot[c], Key: "c:" + c})
		bs := cls[c]
		if len(bs) < 2 {
			continue
		}
		var bn []string
		for b := range bs {
			bn = append(bn, b)
		}
		sort.Slice(bn, func(i, j int) bool {
			if bs[bn[i]] != bs[bn[j]] {
				return bs[bn[i]] > bs[bn[j]]
			}
			return bn[i] < bn[j]
		})
		for _, b := range bn {
			out = append(out, GroupCount{Name: b, Count: bs[b], Key: "c:" + c + "|b:" + b, Level: 1})
		}
	}
	return out
}

// SeriesSpec is one compared selection (the filter row is shared by all).
type SeriesSpec struct {
	Type  string `json:"type,omitempty"`
	Make  string `json:"make,omitempty"`
	Model string `json:"model,omitempty"`
	Label string `json:"label"`
}

// yearlyValueLoss fits value-kept-by-age to a steady yearly loss: about how
// many percent a vehicle loses per year. Needs 3 ages or more.
func yearlyValueLoss(kept []float64, ages []string) (float64, bool) {
	var xs, ys []float64
	for i, k := range kept {
		if k <= 0 || i >= len(ages) {
			continue
		}
		var a float64
		if _, err := fmt.Sscanf(ages[i], "%g", &a); err != nil {
			continue
		}
		xs, ys = append(xs, a), append(ys, math.Log(k))
	}
	if len(xs) < 3 {
		return 0, false
	}
	var mx, my float64
	for i := range xs {
		mx += xs[i]
		my += ys[i]
	}
	mx /= float64(len(xs))
	my /= float64(len(xs))
	var sxy, sxx float64
	for i := range xs {
		sxy += (xs[i] - mx) * (ys[i] - my)
		sxx += (xs[i] - mx) * (xs[i] - mx)
	}
	if sxx == 0 {
		return 0, false
	}
	return (1 - math.Exp(sxy/sxx)) * 100, true
}

// medianOf is the median of a copy (the input is left as it is).
func medianOf(vals []float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	return median(append([]float64(nil), vals...))
}

// ChartScale is how a chart's value axis is drawn.
type ChartScale struct {
	Mode string  `json:"mode,omitempty"` // "" automatic, zero, zoom, log, fixed
	Min  float64 `json:"min,omitempty"`  // for fixed
	Max  float64 `json:"max,omitempty"`
}

// ---------------------------------------------------------------- model combinations

// Combinations the user made by hand: within a make, one model family
// counts as another ("MT 07" → "MT-07"). Applied when data is read.
var (
	mergeMu      sync.RWMutex
	modelMerges  = map[string]map[string]string{} // make key → family → family it joins
	mergeVersion int
)

// setModelMerges replaces the combination rules (from builder.json).
func setModelMerges(m map[string]map[string]string) {
	cp := map[string]map[string]string{}
	for mk, fs := range m {
		cp[mk] = map[string]string{}
		for a, b := range fs {
			cp[mk][a] = b
		}
	}
	mergeMu.Lock()
	modelMerges = cp
	mergeVersion++
	mergeMu.Unlock()
}

// mergedFamily follows the rules from a family to the one it now belongs to.
func mergedFamily(makeKey, family string) string {
	mergeMu.RLock()
	defer mergeMu.RUnlock()
	fs := modelMerges[makeKey]
	for i := 0; i < 8 && fs != nil; i++ {
		to, ok := fs[family]
		if !ok || to == family {
			break
		}
		family = to
	}
	return family
}

func currentMergeVersion() int {
	mergeMu.RLock()
	defer mergeMu.RUnlock()
	return mergeVersion
}

// ---------------------------------------------------------------- care and maintenance

// CareStat compares groups of listings (e.g. 1 owner vs 5+) by how their
// asking price sits against similar listings: same model family and model
// year, so age and model don't skew the comparison.
type CareStat struct {
	Labels []string
	Rel    []float64 // median % above (+) / below (−) similar listings; NaN = too few
	N      []int     // listings in each group that could be compared
}

// careStats works out the care and maintenance groups for listings for sale.
func careStats(act []*MarketRec, ma *marketAnalysis, today int) map[string]*CareStat {
	// what similar listings cost: same make, family and model year (3 or more)
	peers := map[string][]float64{}
	key := func(r *MarketRec) string {
		in := ma.info[r]
		return fmt.Sprintf("%s|%s|%d", in.MakeKey, in.Family, r.Year)
	}
	for _, r := range act {
		if r.Year > 0 {
			peers[key(r)] = append(peers[key(r)], r.Price)
		}
	}
	// the listing is compared with the OTHERS like it (leave itself out), so a
	// small group does not pull every listing towards ±0
	peerMedian := func(r *MarketRec) float64 {
		ps := peers[key(r)]
		if len(ps) < 4 {
			return 0
		}
		others := make([]float64, 0, len(ps)-1)
		skipped := false
		for _, p := range ps {
			if !skipped && p == r.Price {
				skipped = true
				continue
			}
			others = append(others, p)
		}
		return median(others)
	}
	type grouping struct {
		id     string
		labels []string
		of     func(r *MarketRec) int // group index, −1 = not known
	}
	groupings := []grouping{
		{"owners", []string{"1 owner", "2", "3", "4", "5 or more"}, func(r *MarketRec) int {
			if r.Owners <= 0 {
				return -1
			}
			return min(r.Owners, 5) - 1
		}},
		{"service", []string{"Service documented", "Not stated"}, func(r *MarketRec) int {
			if r.Service != "" {
				return 0
			}
			return 1
		}},
		{"condrep", []string{"With condition report", "Without"}, func(r *MarketRec) int {
			if r.DetDay == 0 {
				return -1 // ad page not read: unknown
			}
			if r.CondRep {
				return 0
			}
			return 1
		}},
		{"eu", []string{"Overdue", "Due within 3 months", "In 3–12 months", "In over a year"}, func(r *MarketRec) int {
			if r.EUNext == 0 {
				return -1
			}
			switch d := r.EUNext - today; {
			case d < 0:
				return 0
			case d < 91:
				return 1
			case d < 365:
				return 2
			default:
				return 3
			}
		}},
		{"import", []string{"Norwegian from new", "Imported used"}, func(r *MarketRec) int {
			fr := r.FirstRegNO
			if fr == 0 {
				fr = r.FirstReg
			}
			if fr == 0 || r.Year == 0 {
				return -1
			}
			if dayTime(fr).Year()-r.Year >= 2 {
				return 1
			}
			return 0
		}},
		{"ownedfor", []string{"Under 1 year", "1–2 years", "2–4 years", "4–7 years", "7 years or more"}, func(r *MarketRec) int {
			if r.OwnerSince == 0 || r.OwnerSince > today {
				return -1
			}
			y := float64(today-r.OwnerSince) / 365.25
			switch {
			case y < 1:
				return 0
			case y < 2:
				return 1
			case y < 4:
				return 2
			case y < 7:
				return 3
			}
			return 4
		}},
	}
	pm := make(map[*MarketRec]float64, len(act))
	for _, r := range act {
		if r.Year > 0 {
			pm[r] = peerMedian(r)
		}
	}
	out := map[string]*CareStat{}
	for _, g := range groupings {
		rels := make([][]float64, len(g.labels))
		for _, r := range act {
			m := pm[r]
			if m == 0 {
				continue
			}
			if i := g.of(r); i >= 0 {
				rels[i] = append(rels[i], (r.Price/m-1)*100)
			}
		}
		cs := &CareStat{Labels: g.labels, Rel: make([]float64, len(g.labels)), N: make([]int, len(g.labels))}
		groups := 0
		for i, rs := range rels {
			cs.N[i] = len(rs)
			cs.Rel[i] = math.NaN()
			if len(rs) >= 3 {
				cs.Rel[i] = median(rs)
				groups++
			}
		}
		if groups >= 2 { // a comparison needs two groups
			out[g.id] = cs
		}
	}
	return out
}
