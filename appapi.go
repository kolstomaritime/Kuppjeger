package main

// The phone app's API, served by the headless engine next to /v1/status:
//
//   GET /v1/app/status                     the engine and the market at a glance
//   GET /v1/app/prices?market=car&n=8      typical asking price of the most listed models
//   GET /v1/app/value?plate=AB12345&km=…   what a vehicle is listed at / likely sells for
//       (or ?make=Volvo&model=V90&year=2020&km=… without a plate)
//
// Version 1: fields are only ever added, never renamed or removed, so older
// apps keep working after the engine is updated.

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// shardCache keeps loaded categories in memory until their file changes.
// A loaded category is never changed afterwards (requests may be reading it):
// a newer one replaces it.
type shardCache struct {
	mu sync.Mutex
	m  map[string]cachedShard
}

type cachedShard struct {
	stamp, outStamp string
	loaded          time.Time
	db              *MarketDB
}

func fileStamp(p string) string {
	st, err := os.Stat(p)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d|%d", st.ModTime().UnixNano(), st.Size())
}

// shard gives a category with what became of its gone listings marked
// (outcome.go). New outcomes alone reload it at most every 10 minutes.
func (h *Headless) shard(id string) (*MarketDB, error) {
	p := h.k.shardFile(id)
	stamp := fileStamp(p)
	if stamp == "" {
		return nil, fmt.Errorf("no %s file", id)
	}
	outStamp := fileStamp(outcomePath(p))
	h.cache.mu.Lock()
	defer h.cache.mu.Unlock()
	if h.cache.m == nil {
		h.cache.m = map[string]cachedShard{}
	}
	if c, ok := h.cache.m[id]; ok && c.stamp == stamp && (c.outStamp == outStamp || time.Since(c.loaded) < 10*time.Minute) {
		return c.db, nil
	}
	db, err := loadMarketDBFile(p)
	if err != nil {
		return nil, err
	}
	outcomesFor(p).applyTo(db)
	h.cache.m[id] = cachedShard{stamp: stamp, outStamp: outStamp, loaded: time.Now(), db: db}
	return db, nil
}

// ---------------------------------------------------------------- status

type AppStatus struct {
	Running    bool          `json:"running"` // collecting (not paused, not stopping)
	Paused     bool          `json:"paused"`
	Version    string        `json:"version"`
	Now        time.Time     `json:"now"`
	LastSweep  time.Time     `json:"lastSweep"` // the newest whole scan of a category that collects
	AdsTotal   int           `json:"adsTotal"`  // listings for sale now
	NewToday   int           `json:"newToday"`  // listings first seen today
	Doing      string        `json:"doing"`     // what the engine is doing right now
	Categories []AppCategory `json:"categories"`
	Warnings   []string      `json:"warnings"`
}

type AppCategory struct {
	ID        string        `json:"id"`
	Name      string        `json:"name"`
	Active    int           `json:"active"`
	NewToday  int           `json:"newToday"`
	New7      int           `json:"new7"`
	Gone7     int           `json:"gone7"`
	Median    float64       `json:"medianPrice"`
	LastSweep time.Time     `json:"lastSweep"`
	Outcomes  *OutcomeStats `json:"outcomes,omitempty"` // sold or withdrawn (cars and MC)
}

func (h *Headless) AppStatus(now time.Time) AppStatus {
	st := h.Status()
	a := AppStatus{Running: !st.Paused && !st.Stopping, Paused: st.Paused, Version: st.Version, Now: now, Doing: st.Note,
		Categories: []AppCategory{}, Warnings: []string{}}
	today := dayNum(now)
	for _, c := range st.Categories {
		if c.Off || c.hidden() {
			continue
		}
		ac := AppCategory{ID: c.ID, Name: c.Name, Active: c.Active, New7: c.New7, Gone7: c.Gone7, Median: c.Median, LastSweep: c.LastSweep}
		if db, err := h.shard(c.ID); err == nil {
			for _, r := range db.Recs {
				if r.First == today && r.Gone == 0 {
					ac.NewToday++
				}
			}
			if c.Market == "car" || c.Market == "mc" {
				oc := outcomeStats(db, today)
				ac.Outcomes = &oc
			}
		}
		a.AdsTotal += ac.Active
		a.NewToday += ac.NewToday
		if c.LastSweep.After(a.LastSweep) {
			a.LastSweep = c.LastSweep
		}
		if c.LastSweep.IsZero() {
			if now.Sub(st.Started) > 48*time.Hour {
				a.Warnings = append(a.Warnings, c.Name+" has never been scanned whole.")
			}
		} else if now.Sub(c.LastSweep) > 48*time.Hour {
			a.Warnings = append(a.Warnings, fmt.Sprintf("%s not scanned since %s.", c.Name, c.LastSweep.In(time.Local).Format("02.01 15:04")))
		}
		a.Categories = append(a.Categories, ac)
	}
	if st.Paused {
		a.Warnings = append(a.Warnings, "Collection is paused.")
	}
	if st.BackoffUntil != nil {
		a.Warnings = append(a.Warnings, "FINN is refusing requests – waiting until "+st.BackoffUntil.In(time.Local).Format("02.01 15:04")+".")
	}
	if !st.VegvesenKey {
		a.Warnings = append(a.Warnings, "No Statens vegvesen key – plates are not looked up.")
	}
	for _, l := range st.RecentLog {
		if strings.Contains(l, "refused the API key") {
			a.Warnings = append(a.Warnings, "Statens vegvesen refuses the API key.")
			break
		}
	}
	for src, e := range st.OpenData.Errors {
		if last := st.OpenData.Fetched[src]; e != "" && now.Sub(last) > 7*24*time.Hour {
			names := map[string]string{"cpi": "SSB price index", "km": "SSB km driven", "ofv": "OFV owner changes"}
			a.Warnings = append(a.Warnings, names[src]+" could not be updated: "+e)
		}
	}
	if st.DiskFreeBytes >= 0 && st.DiskFreeBytes < 10<<30 {
		a.Warnings = append(a.Warnings, fmt.Sprintf("Only %d GB free on the server.", st.DiskFreeBytes>>30))
	}
	return a
}

// ---------------------------------------------------------------- prices

type AppModelPrice struct {
	Model  string  `json:"model"`
	Median float64 `json:"medianPrice"`
	Mean   float64 `json:"averagePrice"`
	Count  int     `json:"count"`
}

// ModelPrices: the n models with most listings for sale (used, private and
// dealers, each vehicle once), with their typical asking price.
func (h *Headless) ModelPrices(market string, n int) ([]AppModelPrice, error) {
	db, err := h.shard(market)
	if err != nil {
		return nil, fmt.Errorf("no collected %s yet", market)
	}
	ma := analyse(db)
	type grp struct {
		name   string
		prices []float64
	}
	groups := map[string]*grp{}
	for r, in := range ma.info {
		if r.Gone != 0 || in.Excl != "" || in.New || in.DupOf != nil || r.Price <= 0 || in.Family == "" {
			continue
		}
		key := in.MakeKey + "|" + in.Family
		g := groups[key]
		if g == nil {
			g = &grp{name: strings.TrimSpace(calmCaps(r.Make) + " " + modelOf(in.MakeKey, r.Model).FamilyName)}
			groups[key] = g
		}
		g.prices = append(g.prices, r.Price)
	}
	out := make([]AppModelPrice, 0, len(groups))
	for _, g := range groups {
		sort.Float64s(g.prices)
		sum := 0.0
		for _, p := range g.prices {
			sum += p
		}
		m := len(g.prices)
		med := g.prices[m/2]
		if m%2 == 0 {
			med = (g.prices[m/2-1] + g.prices[m/2]) / 2
		}
		out = append(out, AppModelPrice{Model: g.name, Median: math.Round(med), Mean: math.Round(sum / float64(m)), Count: m})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Model < out[j].Model
	})
	if n > 0 && len(out) > n {
		out = out[:n]
	}
	return out, nil
}

// ---------------------------------------------------------------- value

type AppValue struct {
	Vehicle       string          `json:"vehicle"` // "Volvo V90 2020 · Diesel"
	Make          string          `json:"make"`
	Model         string          `json:"model"`
	Year          int             `json:"year"`
	Km            int             `json:"km"`
	Market        string          `json:"market"`
	ListingPrice  int             `json:"listingPrice"` // expected asking price
	Low           int             `json:"low"`          // normal range (middle half)
	High          int             `json:"high"`
	ExpectedSale  int             `json:"expectedSalePrice"`
	SaleBasedOn   int             `json:"saleBasedOn"`   // gone listings behind the sale price (0 = a rough rule)
	ComparableAds int             `json:"comparableAds"` // similar ones for sale the estimate rests on
	GoneAds       int             `json:"goneAds"`
	YearFrom      int             `json:"yearFrom"`
	YearTo        int             `json:"yearTo"`
	Per10kKm      int             `json:"per10kKm"` // kr per 10 000 km
	PerYearPct    float64         `json:"perYearPct"`
	OtherModels   []AppOtherModel `json:"otherModels"`
	FromRegister  bool            `json:"fromRegister"`         // make/model/year came from Statens vegvesen
	NormalKm      int             `json:"normalKm,omitempty"`   // about how far such a car has been driven by now (SSB)
	KmVsNormal    float64         `json:"kmVsNormal,omitempty"` // 0.14 = 14 % more than normal
	KmBasis       string          `json:"kmBasis,omitempty"`    // "SSB 2025, passenger cars, diesel cars"
	Error         string          `json:"error,omitempty"`
}

type AppOtherModel struct {
	Name   string  `json:"name"`
	Median int     `json:"medianPrice"`
	Count  int     `json:"count"`
	Diff   float64 `json:"diff"` // 0.06 = 6 % dearer than yours
}

var lookupPlate = func(key, plate string) (VehicleInfo, error) { return lookupRetry(key, plate, nil) }

func normPlate(s string) string {
	return strings.ToUpper(strings.NewReplacer(" ", "", "-", "").Replace(strings.TrimSpace(s)))
}

func (h *Headless) Value(plate, make_, model string, year, km int, now time.Time) AppValue {
	v := AppValue{Km: km, OtherModels: []AppOtherModel{}}
	if km < 0 {
		v.Error = "Give the kilometres."
		return v
	}
	q := ValueQuery{Make: strings.TrimSpace(make_), Model: strings.TrimSpace(model), Year: year, Km: km}
	market := ""
	if p := normPlate(plate); p != "" {
		h.k.mu.Lock()
		key := strings.TrimSpace(h.k.Set.VegvesenKey)
		h.k.mu.Unlock()
		if key == "" {
			v.Error = "The server has no Statens vegvesen key – give make, model and year instead."
			return v
		}
		vi, err := lookupPlate(key, p)
		switch {
		case err != nil:
			v.Error = "Statens vegvesen: " + err.Error()
			return v
		case vi.NotFound || vi.BadPlate:
			v.Error = p + " isn't in the vehicle register – give make, model and year instead."
			return v
		}
		y := vi.ModelYear
		if y == 0 && vi.FirstRegNorway != 0 {
			y = dayTime(vi.FirstRegNorway).Year()
		}
		q = ValueQuery{Make: vi.Make, Model: vi.Model, Year: y, Km: km, Fuel: vi.Fuel, HP: int(vi.KW*1.36 + 0.5), Kg: vi.Weight}
		market = marketOfClass(vi.Class)
		v.FromRegister = true
	}
	v.Make, v.Model, v.Year = calmCaps(q.Make), q.Model, q.Year
	v.Vehicle = strings.TrimSpace(fmt.Sprintf("%s %s %d", v.Make, v.Model, v.Year))
	if q.Fuel != "" {
		v.Vehicle += " · " + q.Fuel
	}
	markets := []string{"car", "mc"}
	if market != "" {
		markets = []string{market}
	}
	var best ValueResult
	for _, m := range markets {
		db, err := h.shard(m)
		if err != nil {
			continue
		}
		r := valueOf(db, q, now)
		r.Market = m
		if best.Market == "" || best.Err != "" && r.Err == "" || r.Err == "" && r.N > best.N {
			best = r
		}
	}
	if best.Market == "" {
		v.Error = "No collected cars or MC yet."
		return v
	}
	v.Market = best.Market
	if best.Err != "" {
		v.Error = best.Err
		return v
	}
	if best.FamilyName != "" {
		v.Vehicle = strings.Replace(v.Vehicle, v.Model, best.FamilyName, 1)
	}
	v.ListingPrice, v.Low, v.High = int(math.Round(best.Asking)), int(math.Round(best.Lo)), int(math.Round(best.Hi))
	v.ExpectedSale, v.SaleBasedOn = int(math.Round(best.Sale)), best.SaleN
	v.ComparableAds, v.GoneAds = best.N, best.NGone
	v.YearFrom, v.YearTo = best.YearFrom, best.YearTo
	v.Per10kKm, v.PerYearPct = int(math.Round(best.Per10k)), math.Round(best.PerYearPct*10)/10
	if v.Market == "car" && q.Year > 0 {
		if nk, basis, ok := loadOpenStats(h.k.Root).NormalKm(q.Year, q.Fuel, now); ok {
			v.NormalKm, v.KmBasis = nk, basis
			v.KmVsNormal = math.Round((float64(km)-float64(nk))/float64(nk)*100) / 100
		}
	}
	for i, o := range best.Others {
		if i == 5 {
			break
		}
		v.OtherModels = append(v.OtherModels, AppOtherModel{Name: o.Name, Median: int(math.Round(o.Median)), Count: o.N, Diff: math.Round(o.Diff*1000) / 1000})
	}
	return v
}

// ---------------------------------------------------------------- market over time

type AppMarket struct {
	Market    string           `json:"market"`
	CPIMonth  string           `json:"cpiMonth"` // "today's kroner" = prices of this month (SSB)
	Months    []AppMarketMonth `json:"months"`
	FinnShare []AppFinnShare   `json:"finnShare"`
	Notes     []string         `json:"notes"`
}

type AppMarketMonth struct {
	Month       string  `json:"month"`       // "2026-11"
	Median      float64 `json:"median"`      // typical first asking price of listings new that month
	MedianToday float64 `json:"medianToday"` // the same in today's kroner (consumer price index)
	Count       int     `json:"count"`
}

type AppFinnShare struct {
	Month        string  `json:"month"`
	FinnSold     int     `json:"finnSold"`     // FINN listings that got a new owner that month
	OwnerChanges int     `json:"ownerChanges"` // all passenger-car owner changes (OFV)
	Share        float64 `json:"share"`        // FinnSold / OwnerChanges
	Partial      bool    `json:"partial"`      // the sold checks did not cover the whole month
}

func ym(t time.Time) string      { return t.Format("2006-01") }
func cpiKey(month string) string { return strings.Replace(month, "-", "M", 1) }
func monthStart(month string) time.Time {
	t, _ := time.Parse("2006-01", month)
	return t
}

// Market: the typical asking price of new listings month by month (also in
// today's kroner), and FINN's share of used-car sales (cars only).
func (h *Headless) Market(market string, now time.Time) (AppMarket, error) {
	db, err := h.shard(market)
	if err != nil {
		return AppMarket{}, fmt.Errorf("no collected %s yet", market)
	}
	os_ := loadOpenStats(h.k.Root)
	out := AppMarket{Market: market, Months: []AppMarketMonth{}, FinnShare: []AppFinnShare{}, Notes: []string{}}
	latest, latestMonth := os_.cpiAt(cpiKey(ym(now)))
	out.CPIMonth = latestMonth
	from := ym(now.AddDate(-2, 0, 0))
	ma := analyse(db)
	prices := map[string][]float64{}
	for r, in := range ma.info {
		if in.Excl != "" || in.New || in.DupOf != nil || r.First == 0 {
			continue
		}
		p := r.Price
		if len(r.Hist) > 0 && r.Hist[0][1] > 0 {
			p = float64(r.Hist[0][1]) // the price it was first listed at
		}
		m := ym(dayTime(r.First))
		if p > 0 && m >= from {
			prices[m] = append(prices[m], p)
		}
	}
	months := make([]string, 0, len(prices))
	for m := range prices {
		months = append(months, m)
	}
	sort.Strings(months)
	for _, m := range months {
		v := prices[m]
		if len(v) < 20 {
			continue
		}
		med := median(v)
		mm := AppMarketMonth{Month: m, Median: math.Round(med), Count: len(v)}
		if idx, _ := os_.cpiAt(cpiKey(m)); idx > 0 && latest > 0 {
			mm.MedianToday = math.Round(med * latest / idx)
		}
		out.Months = append(out.Months, mm)
	}
	if latest == 0 {
		out.Notes = append(out.Notes, "No consumer price index yet – today's kroner come when SSB has been reached.")
	}
	if market == "car" {
		sold := map[string]int{}
		for _, r := range db.Recs {
			if r.Out == outSold && r.OutDay > 0 {
				sold[ym(dayTime(r.OutDay))]++
			}
		}
		firstCheck := 0
		st := outcomesFor(h.k.shardFile(market))
		st.mu.Lock()
		st.loadLocked()
		for _, o := range st.m {
			if o.L > 0 && (firstCheck == 0 || o.L < firstCheck) {
				firstCheck = o.L
			}
		}
		st.mu.Unlock()
		var ms []string
		for m := range os_.OwnerChanges {
			ms = append(ms, m)
		}
		sort.Strings(ms)
		for _, m := range ms {
			oc := os_.OwnerChanges[m]
			if sold[m] == 0 || oc == 0 {
				continue
			}
			partial := firstCheck == 0 || !dayTime(firstCheck).Before(monthStart(m).AddDate(0, 0, -28))
			out.FinnShare = append(out.FinnShare, AppFinnShare{Month: m, FinnSold: sold[m], OwnerChanges: oc,
				Share: math.Round(float64(sold[m])/float64(oc)*1000) / 1000, Partial: partial})
		}
		out.Notes = append(out.Notes, "FINN's share counts only listings whose plate is known and that were followed up; it is a lower bound. Owner changes include trade-ins and transfers between companies.")
	}
	return out, nil
}

// ---------------------------------------------------------------- web

func writeJSON200(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.Encode(v)
}

func (h *Headless) appRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/v1/app/status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON200(w, 200, h.AppStatus(time.Now()))
	})
	mux.HandleFunc("/v1/app/prices", func(w http.ResponseWriter, r *http.Request) {
		market := r.URL.Query().Get("market")
		if market == "" {
			market = "car"
		}
		n, _ := strconv.Atoi(r.URL.Query().Get("n"))
		if n <= 0 || n > 50 {
			n = 8
		}
		p, err := h.ModelPrices(market, n)
		if err != nil {
			writeJSON200(w, 404, map[string]string{"error": err.Error()})
			return
		}
		writeJSON200(w, 200, map[string]any{"market": market, "models": p})
	})
	mux.HandleFunc("/v1/app/market", func(w http.ResponseWriter, r *http.Request) {
		market := r.URL.Query().Get("market")
		if market == "" {
			market = "car"
		}
		m, err := h.Market(market, time.Now())
		if err != nil {
			writeJSON200(w, 404, map[string]string{"error": err.Error()})
			return
		}
		writeJSON200(w, 200, m)
	})
	mux.HandleFunc("/v1/app/value", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		km, err := strconv.Atoi(strings.ReplaceAll(q.Get("km"), " ", ""))
		if err != nil {
			writeJSON200(w, 400, map[string]string{"error": "Give the kilometres (km)."})
			return
		}
		year, _ := strconv.Atoi(q.Get("year"))
		if q.Get("plate") == "" && (q.Get("make") == "" || q.Get("model") == "" || year == 0) {
			writeJSON200(w, 400, map[string]string{"error": "Give a plate, or make, model and year."})
			return
		}
		writeJSON200(w, 200, h.Value(q.Get("plate"), q.Get("make"), q.Get("model"), year, km, time.Now()))
	})
}
