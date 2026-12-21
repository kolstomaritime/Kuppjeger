package main

import (
	"compress/gzip"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// A Sweep reads every listing that matches a FINN search (or a whole market)
// and adds them to a permanent market database.
type Sweep struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	URL       string    `json:"url"`
	Hour      int       `json:"hour"` // run every night at this hour; -1 = only when started by hand
	Created   time.Time `json:"created"`
	LastRun   time.Time `json:"lastRun"`
	LastSecs  int       `json:"lastSecs"`
	LastCount int       `json:"lastCount"`
	LastTotal int       `json:"lastTotal"`
	LastError string    `json:"lastError"`
	Complete  bool      `json:"complete"`
}

// MarketRec is one listing in the market database.
type MarketRec struct {
	ID     string     `json:"i"`
	Title  string     `json:"t"`
	Make   string     `json:"mk,omitempty"`
	Model  string     `json:"md,omitempty"`
	Year   int        `json:"y,omitempty"`
	Km     int        `json:"km,omitempty"`
	Loc    string     `json:"l,omitempty"`
	Seller string     `json:"s,omitempty"`
	Price  float64    `json:"p"`
	Hist   [][2]int64 `json:"h"`  // [day, price]
	First  int        `json:"f"`  // day first seen
	Last   int        `json:"ls"` // day last seen
	Gone   int        `json:"g"`  // day it was found gone; 0 = still for sale

	Cls   string  `json:"cl,omitempty"` // sub-category: registration class, MC type, boat class
	Sale  string  `json:"sa,omitempty"` // used, new, leasing, auction, rent, wanted ("" = not known)
	Fuel  string  `json:"fu,omitempty"`
	Gear  string  `json:"ge,omitempty"`
	Spec  string  `json:"sp,omitempty"`
	Body  string  `json:"bo,omitempty"` // car body type (from FINN's filter)
	CC    int     `json:"cc,omitempty"`
	HP    int     `json:"hp,omitempty"`
	Len   float64 `json:"ln,omitempty"` // feet
	Motor string  `json:"mt,omitempty"`
	IDH   string  `json:"ih,omitempty"` // fingerprint of the registration/chassis number

	// from the ad page (read once, see details.go)
	Owners   int     `json:"ow,omitempty"` // number of owners so far
	PriceEx  float64 `json:"px,omitempty"` // price without the re-registration fee
	CondRep  bool    `json:"cr,omitempty"` // has a condition report (tilstandsrapport)
	Service  string  `json:"sv,omitempty"` // what the ad says about service ("" = nothing)
	DetDay   int     `json:"dd,omitempty"` // day the ad page was read (0 = not yet)
	EULast   int     `json:"el,omitempty"` // day of the last approved EU-kontroll
	EUNext   int     `json:"en,omitempty"` // day the next EU-kontroll is due
	FirstReg int     `json:"fr,omitempty"` // day first registered
	Warranty string  `json:"wa,omitempty"`

	// from Statens vegvesen's register (see vegvesen.go)
	VVDay      int    `json:"vd,omitempty"` // day looked up (0 = not yet)
	VVMake     string `json:"vm,omitempty"`
	VVModel    string `json:"vo,omitempty"` // "handelsbetegnelse"
	FirstRegNO int    `json:"fn,omitempty"` // first registered in Norway
	OwnerSince int    `json:"os,omitempty"` // registered on the current owner

	// what became of it after it went (outcome.go; not stored in the category file)
	Out      string  `json:"-"`            // "sold", "withdrawn", "unregistered", "" = not known
	OutDay   int     `json:"-"`            // sold: the day the new owner was registered
	VVKW     float64 `json:"vk,omitempty"` // engine power from the register, kW
	VVKg     int     `json:"vw,omitempty"` // kerb weight from the register, kg
	VVFuel   string  `json:"vf,omitempty"` // fuel from the register
	AdKg     int     `json:"aw,omitempty"` // weight the ad gives, kg
	Engine   string  `json:"em,omitempty"` // boats: engine make and model ("Volvo Penta MD2B")
	Material string  `json:"bm,omitempty"` // boats: hull material
	NoEngine bool    `json:"ne,omitempty"` // boats: the price is without an engine
}

// saleOf reads FINN's sales form for a listing ("" when FINN doesn't say).
func saleOf(path string, d Doc) string {
	switch {
	case strings.Contains(path, "/car"):
		switch d.SalesForm {
		case 1:
			return "used"
		case 2:
			return "new"
		case 5:
			return "leasing"
		case 7:
			return "auction"
		}
	case strings.Contains(path, "/boat"):
		switch d.AdType {
		case 120:
			return "used"
		case 121:
			return "new"
		case 122:
			return "rent"
		case 77:
			return "wanted"
		}
	case strings.Contains(path, "/caravan"):
		if d.SalesForm == 2 {
			return "rent"
		}
	}
	return ""
}

type SweepRun struct {
	Day      int  `json:"day"`
	Count    int  `json:"count"`
	Total    int  `json:"total"`
	Complete bool `json:"complete"`
	Secs     int  `json:"secs"`
}

type MarketDB struct {
	SweepID  string                `json:"sweep"`
	Path     string                `json:"path"` // FINN market path, e.g. /mobility/search/car
	FirstDay int                   `json:"firstDay"`
	Runs     []SweepRun            `json:"runs"`
	Recs     map[string]*MarketRec `json:"recs"`
	DetVer   int                   `json:"detVer,omitempty"` // which version of the ad-page reading the listings were read with

	// registration/chassis numbers by listing id, kept in their own file next
	// to the category (<shard>.plates.json) so they are easy to remove
	Plates map[string]string `json:"-"`
}

func platesPath(p string) string { return strings.TrimSuffix(p, ".json.gz") + ".plates.json" }

var dayEpoch = time.Date(2020, 1, 1, 0, 0, 0, 0, time.Local)

func dayNum(t time.Time) int {
	y, m, d := t.Date()
	return int(time.Date(y, m, d, 12, 0, 0, 0, time.Local).Sub(dayEpoch).Hours() / 24)
}

func dayTime(n int) time.Time { return dayEpoch.AddDate(0, 0, n) }

func groupKey(make_, model string) string { return strings.TrimSpace(make_ + " " + model) }

// ---------------------------------------------------------------- running a sweep

type SweepProgress struct {
	Pages    int
	Listings int
	Total    int
	Note     string
}

const sweepMaxPages = 9000 // about 450 000 listings in one category

// RunSweep reads all listings for a search, splitting by price where FINN's
// 50-page limit would otherwise cut it short.
func RunSweep(searchURL string, pause time.Duration, cancel <-chan struct{}, progress func(SweepProgress)) (docs []Doc, total int, complete bool, err error) {
	return RunSweepResume(searchURL, pause, cancel, progress, nil, nil)
}

// SweepCheckpoint is how far an unfinished pass got, so a restart (an update,
// a crash, a PC that went to sleep) carries on instead of starting over.
type SweepCheckpoint struct {
	URL        string    `json:"url"`
	Started    time.Time `json:"started"`
	Total      int       `json:"total"`
	Pages      int       `json:"pages"`
	Done       []string  `json:"done"`       // price ranges ("lo-hi") read in full
	Incomplete bool      `json:"incomplete"` // a range FINN would not split was cut short
	Docs       []Doc     `json:"docs"`
}

// RunSweepResume is RunSweep that carries on from cp (nil = from the start)
// and hands a checkpoint to save as price ranges are finished.
func RunSweepResume(searchURL string, pause time.Duration, cancel <-chan struct{}, progress func(SweepProgress), cp *SweepCheckpoint, save func(*SweepCheckpoint)) (docs []Doc, total int, complete bool, err error) {
	base, err := url.Parse(searchURL)
	if err != nil {
		return nil, 0, false, err
	}
	q := base.Query()
	q.Del("page")
	q.Set("sort", "PUBLISHED_DESC")
	var lo0, hi0 float64
	fmt.Sscan(q.Get("price_from"), &lo0)
	fmt.Sscan(q.Get("price_to"), &hi0)
	seen := map[string]bool{}
	pages := 0
	complete = true
	done := map[string]bool{}
	if cp == nil {
		cp = &SweepCheckpoint{URL: searchURL, Started: time.Now()}
	} else {
		for _, d := range cp.Docs {
			if !seen[d.ID] {
				seen[d.ID] = true
				docs = append(docs, d)
			}
		}
		for _, k := range cp.Done {
			done[k] = true
		}
		total, pages, complete = cp.Total, cp.Pages, !cp.Incomplete
	}
	lastSave := time.Now()
	finished := func(key string) {
		done[key] = true
		cp.Done = append(cp.Done, key)
		if save != nil && time.Since(lastSave) > 20*time.Second {
			lastSave = time.Now()
			cp.Total, cp.Pages, cp.Incomplete, cp.Docs = total, pages, !complete, docs
			save(cp)
		}
	}
	stopped := func() bool {
		select {
		case <-cancel:
			return true
		default:
			return false
		}
	}
	fetch := func(lo, hi float64, page int) ([]Doc, int, int, error) {
		qq := url.Values{}
		for k, v := range q {
			qq[k] = append([]string(nil), v...)
		}
		qq.Del("price_from")
		qq.Del("price_to")
		if lo > 0 {
			qq.Set("price_from", fmt.Sprintf("%.0f", lo))
		}
		if hi > 0 {
			qq.Set("price_to", fmt.Sprintf("%.0f", hi))
		}
		if page > 1 {
			qq.Set("page", fmt.Sprint(page))
		}
		u := *base
		u.RawQuery = qq.Encode()
		if pages > 0 {
			select {
			case <-time.After(pause):
			case <-cancel:
				return nil, 0, 0, errors.New("stopped")
			}
		}
		pages++
		html, err := fetchPage(u.String())
		if err != nil {
			// one retry after a pause
			select {
			case <-time.After(5 * pause):
			case <-cancel:
				return nil, 0, 0, errors.New("stopped")
			}
			html, err = fetchPage(u.String())
			if err != nil {
				return nil, 0, 0, err
			}
		}
		return parseSearchHTML(html)
	}
	add := func(ds []Doc) {
		for _, d := range ds {
			if !seen[d.ID] {
				seen[d.ID] = true
				docs = append(docs, d)
			}
		}
	}
	var slice func(lo, hi float64, depth int) error
	slice = func(lo, hi float64, depth int) error {
		key := fmt.Sprintf("%.0f-%.0f", lo, hi)
		if done[key] {
			return nil // read before a restart
		}
		if stopped() {
			return errors.New("stopped")
		}
		if pages >= sweepMaxPages {
			complete = false
			return nil
		}
		first, n, last, err := fetch(lo, hi, 1)
		if err != nil {
			return err
		}
		if depth == 0 {
			total = n
		}
		per := len(first)
		if per == 0 {
			return nil
		}
		tooMany := n > per*50 || (last >= 50 && n > per*last)
		canSplit := depth < 24 && (hi == 0 || hi-lo >= 2)
		if tooMany && canSplit {
			l := math.Max(lo, 1)
			h := hi
			if h == 0 {
				h = 100_000_000
			}
			mid := math.Round(math.Sqrt(l * h))
			if mid <= lo {
				mid = lo + math.Max(1, math.Round((h-lo)/2))
			}
			progress(SweepProgress{Pages: pages, Listings: len(docs), Total: total, Note: fmt.Sprintf("splitting %s – %s kr", shortKr(lo), shortKr(h))})
			if err := slice(lo, mid, depth+1); err != nil {
				return err
			}
			if err := slice(mid+1, hi, depth+1); err != nil {
				return err
			}
			finished(key)
			return nil
		}
		if tooMany {
			complete = false // can't split further; read what FINN allows
		}
		add(first)
		if last > 50 {
			last = 50
		}
		for p := 2; p <= last; p++ {
			ds, _, _, err := fetch(lo, hi, p)
			if err != nil {
				return err
			}
			if len(ds) == 0 {
				break
			}
			add(ds)
			progress(SweepProgress{Pages: pages, Listings: len(docs), Total: total})
			if pages >= sweepMaxPages {
				complete = false
				return nil
			}
		}
		progress(SweepProgress{Pages: pages, Listings: len(docs), Total: total})
		finished(key)
		return nil
	}
	err = slice(lo0, hi0, 0)
	if err != nil && save != nil { // keep what was read for the next try
		cp.Total, cp.Pages, cp.Incomplete, cp.Docs = total, pages, !complete, docs
		save(cp)
	}
	if err != nil {
		complete = false
	}
	return docs, total, complete, err
}

// ---------------------------------------------------------------- the market database

var dbMu sync.RWMutex // guards every MarketDB and the price index

func dbPath(dir, id string) string { return filepath.Join(dir, "sweeps", id+".json.gz") }

func loadMarketDB(dir, id string) (*MarketDB, error) { return loadMarketDBFile(dbPath(dir, id)) }

func loadMarketDBFile(path string) (*MarketDB, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	var db MarketDB
	if err := json.NewDecoder(zr).Decode(&db); err != nil {
		return nil, err
	}
	if db.Recs == nil {
		db.Recs = map[string]*MarketRec{}
	}
	db.Plates = map[string]string{}
	if b, err := os.ReadFile(platesPath(path)); err == nil {
		json.Unmarshal(b, &db.Plates)
	}
	regCacheFor(path).applyTo(&db) // what the register check has found since
	db.upgradeDetails()
	return &db, nil
}

// save writes the database; call with dbMu held (read lock is enough).
func (db *MarketDB) save(dir string) error { return db.saveFile(dbPath(dir, db.SweepID)) }

func (db *MarketDB) saveFile(p string) error {
	os.MkdirAll(filepath.Dir(p), 0o755)
	f, err := os.Create(p + ".tmp")
	if err != nil {
		return err
	}
	zw := gzip.NewWriter(f)
	if err := json.NewEncoder(zw).Encode(db); err != nil {
		f.Close()
		return err
	}
	if err := zw.Close(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	os.Remove(p)
	if err := os.Rename(p+".tmp", p); err != nil {
		return err
	}
	if len(db.Plates) > 0 {
		if b, err := json.Marshal(db.Plates); err == nil {
			os.WriteFile(platesPath(p)+".tmp", b, 0o644)
			os.Remove(platesPath(p))
			os.Rename(platesPath(p)+".tmp", platesPath(p))
		}
	}
	return nil
}

// merge adds a sweep's results. When the sweep was complete, listings it no
// longer saw are marked as gone. Call with dbMu held for writing.
func (db *MarketDB) merge(docs []Doc, total int, complete bool, now time.Time, secs int) (added, gone int) {
	today := dayNum(now)
	if db.Recs == nil {
		db.Recs = map[string]*MarketRec{}
	}
	if db.FirstDay == 0 {
		db.FirstDay = today
	}
	seen := map[string]bool{}
	for _, d := range docs {
		if !comparable(d) {
			continue
		}
		seen[d.ID] = true
		r := db.Recs[d.ID]
		if r == nil {
			r = &MarketRec{ID: d.ID, First: today}
			db.Recs[d.ID] = r
			added++
		}
		r.Title, r.Make, r.Model, r.Year, r.Km, r.Loc, r.Seller = d.Heading, d.Make, d.Model, d.Year, d.Mileage, d.Location, d.DealerSegment
		if d.Class != "" {
			r.Cls = d.Class
		}
		if s := saleOf(db.Path, d); s != "" {
			r.Sale = s
		}
		r.Fuel, r.Gear, r.Spec, r.Motor = orStr(d.Fuel, r.Fuel), orStr(d.Gear, r.Gear), orStr(d.Spec, r.Spec), orStr(d.MotorType, r.Motor)
		if d.CC > 0 {
			r.CC = d.CC
		}
		if d.HP > 0 {
			r.HP = d.HP
		}
		if d.LengthFt > 0 {
			r.Len = d.LengthFt
		}
		if d.IDHash != "" {
			r.IDH = d.IDHash
		}
		if d.Service != "" {
			r.Service = d.Service
		}
		if d.Plate != "" {
			if db.Plates == nil {
				db.Plates = map[string]string{}
			}
			db.Plates[d.ID] = d.Plate
		}
		if n := len(r.Hist); n == 0 || r.Hist[n-1][1] != int64(d.Price) {
			if n > 0 && r.Hist[n-1][0] == int64(today) {
				r.Hist[n-1][1] = int64(d.Price)
			} else {
				r.Hist = append(r.Hist, [2]int64{int64(today), int64(d.Price)})
			}
		}
		r.Price = d.Price
		r.Last = today
		r.Gone = 0
	}
	if complete {
		for id, r := range db.Recs {
			if r.Gone == 0 && !seen[id] && r.Last < today {
				r.Gone = today
				gone++
			}
		}
	}
	db.Runs = append(db.Runs, SweepRun{Day: today, Count: len(seen), Total: total, Complete: complete, Secs: secs})
	if len(db.Runs) > 2000 {
		db.Runs = db.Runs[len(db.Runs)-2000:]
	}
	return
}

// priceAt is the listing's asking price on a given day (0 if not for sale then).
func (r *MarketRec) priceAt(day int) float64 {
	if day < r.First || (r.Gone != 0 && day >= r.Gone) {
		return 0
	}
	p := 0.0
	for _, h := range r.Hist {
		if int(h[0]) <= day {
			p = float64(h[1])
		}
	}
	return p
}

// ---------------------------------------------------------------- views for the Statistics tab

type GroupCount struct {
	Name   string
	Count  int
	Key    string // make key, or "f:family" / "v:variant" for models
	Level  int    // 1 = a variant listed under its model family
	Median float64
}

type YearPoint struct {
	Year     int
	Median   float64
	Count    int
	P10, P25 float64 // price range of that model year (for sale now)
	P75, P90 float64
}

// quantile reads a sorted slice at q (0–1), interpolating.
func quantile(sorted []float64, q float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	pos := q * float64(len(sorted)-1)
	i := int(pos)
	if i >= len(sorted)-1 {
		return sorted[len(sorted)-1]
	}
	return sorted[i] + (sorted[i+1]-sorted[i])*(pos-float64(i))
}

type ScatterPoint struct{ X, Y float64 }

// SweepView extends StatsView with market-wide charts.
type SweepView struct {
	StatsView
	TotalRecs  int
	ByYear     []YearPoint
	Weekday    [7]float64     // new listings per weekday (Mon…Sun) in the period
	Scatter    []ScatterPoint // km vs price, listings for sale
	Makes      []GroupCount
	Models     []GroupCount // families, each followed by its variants (Level 1)
	MakeName   string       // the chosen make and model as they read
	ModelName  string
	LastRun    string
	Vehicle    bool
	Types      []GroupCount             // types for sale (MC type, boat class, car class › body type)
	Care       map[string]*CareStat     // care and maintenance comparisons (see careStats)
	Reg        RegCover                 // how much of the selection is checked against Statens vegvesen
	Custom     map[string]*CustomResult // the user's own statistics, by CustomStat.ID
	Heat       [][]float64              // median price per model year (rows, as HeatYears) × km band (columns, as KmLabels); 0 = too few
	HeatYears  []int
	Excluded   map[string]int // left out of the statistics, by reason (for the current selection)
	Dups       int            // ads counted once because the same vehicle was in several
	Relists    int            // reposted ads linked to their earlier ad
	Mix        [3]float64     // for sale now: new, used from dealers, used from private sellers
	MixMedian  [3]float64
	KmBands    []float64 // median price per km band (NaN = too few)
	KmBandN    []int     // listings behind each km band
	AgeN       []int     // listings behind each age in KeptByAge
	Same       SameCar   // the price of the same kind of car over the period (vehicles)
	KmLabels   []string
	Top        []GroupCount // most listed makes / models / variants in the selection, with median price
	TopWhat    string
	KeptByAge  []float64 // median price at each age as % of the newest age with data
	AgeLabels  []string
	Cheapest   []MarketRec // cheapest for sale in the selection (copies)
	SoldMedian float64     // last asking price of listings that went in the period
}

// View builds the charts over the last `days` days for one make (a make key,
// "" = all) and one model ("f:family", "v:variant" or "" = all models), with
// the user's filter. Call with dbMu held (read).
func (db *MarketDB) View(make_, model string, f StatFilter, days int, now time.Time) SweepView {
	v := SweepView{}
	v.OneSearch = true
	ma := analyse(db)
	vehicle := isVehicleDB(db)
	v.Vehicle = vehicle
	today := dayNum(now)
	start := today - days + 1
	// sample at most 60 points
	step := 1
	if days > 60 {
		step = int(math.Ceil(float64(days) / 60))
	}
	var pts []int
	for d := start; d <= today; d += step {
		pts = append(pts, d)
	}
	if pts[len(pts)-1] != today {
		pts = append(pts, today)
	}
	nan := math.NaN()
	v.Days = make([]string, len(pts))
	v.Active = make([]float64, len(pts))
	v.Median = make([]float64, len(pts))
	prices := make([][]float64, len(pts))
	for i, d := range pts {
		v.Days[i] = dayTime(d).Format(dayFmt)
		v.Active[i] = nan
		v.Median[i] = nan
	}
	v.New = make([]float64, len(pts))
	v.Gone = make([]float64, len(pts))
	bucket := func(day int) int {
		if day < start || day > today {
			return -1
		}
		i := (day - start) / step
		if i >= len(pts) {
			i = len(pts) - 1
		}
		return i
	}

	// make and model lists (listings that count, for sale now, any segment)
	makes := map[string]int{}
	makeNames := nameCounter{}
	allRaw, activeRaw := map[string]int{}, map[string]int{}
	countsAny := func(r *MarketRec, in *recInfo) bool {
		return (in.Excl == "" || f.ShowExcluded) && (in.DupOf == nil || f.KeepDuplicates)
	}
	typeCls := map[string]map[string]int{}
	for _, r := range db.Recs {
		in := ma.info[r]
		if vehicle && r.Gone == 0 && countsAny(r, in) && in.segmentOK(f.Segment) {
			c := orStr(r.Cls, "Not sorted yet")
			if typeCls[c] == nil {
				typeCls[c] = map[string]int{}
			}
			b := ""
			if strings.Contains(db.Path, "/car") {
				b = orStr(r.Body, "Not sorted yet")
			}
			typeCls[c][b]++
		}
		if r.Make == "" || vehicle && !f.typeOK(r) {
			continue
		}
		if r.Gone == 0 && countsAny(r, in) {
			makes[in.MakeKey]++
			makeNames.add(in.MakeKey, r.Make, 1)
		}
		if make_ != "" && in.MakeKey == make_ && r.model() != "" {
			allRaw[r.model()]++
			if r.Gone == 0 && countsAny(r, in) && in.segmentOK(f.Segment) {
				activeRaw[r.model()]++
			}
		}
	}
	var ms *ModelSet
	if make_ != "" {
		ms = newModelSet(make_, allRaw)
	}
	inSelection := func(r *MarketRec, in *recInfo) bool {
		if make_ == "" {
			return true
		}
		if in.MakeKey != make_ {
			return false
		}
		if model == "" {
			return true
		}
		fk, vk := ms.keys(r.model())
		return model == "f:"+fk || model == "v:"+vk
	}

	var act, goneRecs []*MarketRec
	years := map[int][]float64{}
	ages := map[int][]float64{}
	var dom, sold []float64
	var bandEdges []int
	if strings.Contains(db.Path, "/car") {
		bandEdges, v.KmLabels = []int{0, 50000, 100000, 150000, 200000, 250000}, []string{"<50k", "50–100k", "100–150k", "150–200k", "200–250k", "250k+"}
	} else if strings.Contains(db.Path, "/boat") {
		bandEdges, v.KmLabels = nil, nil
	} else {
		bandEdges, v.KmLabels = []int{0, 5000, 10000, 20000, 35000, 60000}, []string{"<5k", "5–10k", "10–20k", "20–35k", "35–60k", "60k+"}
	}
	bands := make([][]float64, len(bandEdges))
	heat := map[[2]int][]float64{}
	mixP := [3][]float64{}
	top := map[string]int{}
	topP := map[string][]float64{}
	topName := nameCounter{}
	v.Excluded = map[string]int{}
	thisYear := now.Year()
	for _, r := range db.Recs {
		in := ma.info[r]
		if !inSelection(r, in) {
			continue
		}
		// counts of what is left out, for the selection and segment
		if !vehicle || in.segmentOK(f.Segment) {
			if in.Excl != "" && !f.ShowExcluded && (r.Gone == 0 || bucket(r.Gone) >= 0) {
				v.Excluded[in.Excl]++
			}
			if in.DupOf != nil && !f.KeepDuplicates && r.Gone == 0 {
				v.Dups++
			}
		}
		// who is selling (ignores the segment choice)
		if r.Gone == 0 && vehicle && countsAny(r, in) {
			seg := 0
			if !in.New {
				seg = 2
				if in.Dealer {
					seg = 1
				}
			}
			v.Mix[seg]++
			mixP[seg] = append(mixP[seg], r.Price)
		}
		if !f.passes(r, in, vehicle) {
			continue
		}
		v.TotalRecs++
		for i, d := range pts {
			if d < db.FirstDay {
				continue
			}
			if p := r.priceAt(d); p > 0 {
				prices[i] = append(prices[i], p)
			}
		}
		if r.First != db.FirstDay && in.RelistOf == nil {
			if i := bucket(r.First); i >= 0 {
				v.New[i]++
				v.NewSum++
				v.Weekday[(int(dayTime(r.First).Weekday())+6)%7]++
			}
		}
		if in.RelistOf != nil && bucket(r.First) >= 0 {
			v.Relists++
		}
		if r.Gone != 0 && in.RelistedAs == nil {
			if i := bucket(r.Gone); i >= 0 {
				v.Gone[i]++
				v.GoneSum++
				sold = append(sold, r.Price)
				goneRecs = append(goneRecs, r)
				if fc := ma.firstOfChain(r); fc != db.FirstDay {
					dom = append(dom, float64(r.Gone-fc))
				}
			}
		}
		if r.Gone != 0 {
			continue
		}
		// for sale now
		act = append(act, r)
		v.ActiveNow++
		v.Prices = append(v.Prices, r.Price)
		if r.Year > 1900 {
			years[r.Year] = append(years[r.Year], r.Price)
			if !in.New && r.Year <= thisYear {
				age := max(0, thisYear-r.Year)
				ages[age] = append(ages[age], r.Price)
			}
		}
		if r.Km > 0 {
			v.Scatter = append(v.Scatter, ScatterPoint{float64(r.Km), r.Price})
			for b := len(bandEdges) - 1; b >= 0; b-- {
				if r.Km >= bandEdges[b] {
					bands[b] = append(bands[b], r.Price)
					if r.Year > 1900 {
						heat[[2]int{r.Year, b}] = append(heat[[2]int{r.Year, b}], r.Price)
					}
					break
				}
			}
		}
		var tk, tn string
		switch {
		case make_ == "":
			tk, tn, v.TopWhat = in.MakeKey, r.Make, "makes"
		case model == "":
			tk, v.TopWhat = familyOf2(ms, r.model()), "models"
			tn = modelOf(make_, r.model()).FamilyName
		default:
			tk, v.TopWhat = in.Variant, "variants"
			tn = modelOf(make_, r.model()).VariantName
		}
		if !vehicle {
			tk = ""
		}
		if tk != "" {
			top[tk]++
			topP[tk] = append(topP[tk], r.Price)
			topName.add(tk, tn, 1)
		}
		v.Cheapest = append(v.Cheapest, *r)
	}
	for i, d := range pts {
		if d >= db.FirstDay && d <= today {
			v.Active[i] = float64(len(prices[i]))
			if len(prices[i]) > 0 {
				v.Median[i] = median(prices[i])
			}
		}
	}
	if vehicle {
		v.Care = careStats(act, ma, today)
		v.Reg = regCover(act, db.Plates)
		if len(f.Custom) > 0 {
			v.Custom = customStats(f.Custom, act, goneRecs, ma, now, bandEdges, v.KmLabels)
		}
	}
	v.DaysOnMkt = dom
	v.MedianDays = median(dom)
	v.MedianN = make([]int, len(pts))
	for i := range pts {
		v.MedianN[i] = len(prices[i])
	}
	v.WeekChange, v.WeekSteady, v.WeekOK = weekChange(v.Median, step)
	if vehicle && !f.NoSameCar {
		// like with like: each listing against its own model, year and km
		exp := expectedFor(ma, func(r *MarketRec, in *recInfo) bool {
			return inSelection(r, in) && f.passes(r, in, vehicle) && (r.Gone == 0 || r.Gone >= start) && !in.New && in.DupOf == nil
		})
		var sel []*MarketRec
		for r := range exp {
			sel = append(sel, r)
		}
		v.Same = sameCarIndex(sel, exp, pts)
	}
	if len(sold) > 0 {
		v.SoldMedian = median(sold)
	}
	v.MedianNow = median(v.Prices)
	for _, m := range v.Median {
		if !math.IsNaN(m) {
			v.MedianStart = m
			break
		}
	}
	for y, ps := range years {
		if len(ps) >= 3 {
			sort.Float64s(ps)
			v.ByYear = append(v.ByYear, YearPoint{Year: y, Median: median(ps), Count: len(ps),
				P10: quantile(ps, 0.1), P25: quantile(ps, 0.25), P75: quantile(ps, 0.75), P90: quantile(ps, 0.9)})
		}
	}
	sort.Slice(v.ByYear, func(i, j int) bool { return v.ByYear[i].Year < v.ByYear[j].Year })
	if len(v.ByYear) > 20 {
		v.ByYear = v.ByYear[len(v.ByYear)-20:]
	}
	for _, yp := range v.ByYear { // price map rows follow the model years shown
		if len(bandEdges) == 0 {
			break
		}
		row := make([]float64, len(bandEdges))
		for b := range row {
			if ps := heat[[2]int{yp.Year, b}]; len(ps) >= 2 {
				row[b] = median(ps)
			}
		}
		v.Heat = append(v.Heat, row)
		v.HeatYears = append(v.HeatYears, yp.Year)
	}
	for i := range bands {
		v.KmBandN = append(v.KmBandN, len(bands[i]))
		if len(bands[i]) >= 3 {
			v.KmBands = append(v.KmBands, median(bands[i]))
		} else {
			v.KmBands = append(v.KmBands, 0)
		}
	}
	for i := range mixP {
		if len(mixP[i]) > 0 {
			v.MixMedian[i] = median(mixP[i])
		}
	}
	// value kept by age: median at each age (3+ listings) against the youngest age with data
	base := 0.0
	for age := 0; age <= 15; age++ {
		ps := ages[age]
		if len(ps) < 3 {
			if base > 0 {
				v.KeptByAge = append(v.KeptByAge, 0)
				v.AgeLabels = append(v.AgeLabels, fmt.Sprint(age))
				v.AgeN = append(v.AgeN, len(ps))
			}
			continue
		}
		m := median(ps)
		if base == 0 {
			base = m
		}
		v.KeptByAge = append(v.KeptByAge, m/base*100)
		v.AgeLabels = append(v.AgeLabels, fmt.Sprint(age))
		v.AgeN = append(v.AgeN, len(ps))
	}
	for len(v.KeptByAge) > 0 && v.KeptByAge[len(v.KeptByAge)-1] == 0 {
		v.KeptByAge, v.AgeLabels, v.AgeN = v.KeptByAge[:len(v.KeptByAge)-1], v.AgeLabels[:len(v.AgeLabels)-1], v.AgeN[:len(v.AgeN)-1]
	}
	for k, c := range top {
		v.Top = append(v.Top, GroupCount{Name: topName.best(k), Count: c, Key: k, Median: median(topP[k])})
	}
	sort.Slice(v.Top, func(i, j int) bool {
		if v.Top[i].Count != v.Top[j].Count {
			return v.Top[i].Count > v.Top[j].Count
		}
		return v.Top[i].Name < v.Top[j].Name
	})
	if len(v.Top) > 10 {
		v.Top = v.Top[:10]
	}
	sort.Slice(v.Cheapest, func(i, j int) bool { return v.Cheapest[i].Price < v.Cheapest[j].Price })
	if len(v.Cheapest) > 8 {
		v.Cheapest = v.Cheapest[:8]
	}
	if len(v.Scatter) > 3000 { // thin out for drawing
		k := len(v.Scatter) / 3000
		var thin []ScatterPoint
		for i := 0; i < len(v.Scatter); i += k {
			thin = append(thin, v.Scatter[i])
		}
		v.Scatter = thin
	}

	for k, c := range makes {
		v.Makes = append(v.Makes, GroupCount{Name: makeNames.best(k), Count: c, Key: k})
	}
	sort.Slice(v.Makes, func(i, j int) bool {
		if v.Makes[i].Count != v.Makes[j].Count {
			return v.Makes[i].Count > v.Makes[j].Count
		}
		return v.Makes[i].Name < v.Makes[j].Name
	})
	if ms != nil {
		for _, g := range ms.group(activeRaw) {
			v.Models = append(v.Models, GroupCount{Name: g.Name, Count: g.Count, Key: "f:" + g.Key})
			for i, vr := range g.Variants {
				v.Models = append(v.Models, GroupCount{Name: vr.Name, Count: vr.Count, Key: "v:" + g.VarKeys[i], Level: 1})
			}
		}
		v.MakeName = makeNames.best(make_)
		for _, g := range v.Models {
			if g.Key == model {
				v.ModelName = strings.TrimSuffix(g.Name, " (plain)")
			}
		}
	}
	if len(typeCls) > 1 || len(typeCls) == 1 && typeCls["Not sorted yet"] == nil {
		v.Types = typeGroups(typeCls)
	}
	if n := len(db.Runs); n > 0 {
		r := db.Runs[n-1]
		v.LastRun = fmt.Sprintf("%s: %d listings%s", dayTime(r.Day).Format("02.01.2006"), r.Count, map[bool]string{true: "", false: " (incomplete)"}[r.Complete])
	}
	return v
}

func familyOf2(ms *ModelSet, raw string) string {
	f, _ := ms.keys(raw)
	return f
}

// ---------------------------------------------------------------- typical prices from the market database

type priceIndex map[string][]*MarketRec // "path|make|model" → records

var marketIndex priceIndex

// rebuildIndex indexes all databases by market and make/model. Call with dbMu held for writing.
func rebuildIndex(dbs map[string]*MarketDB) {
	idx := priceIndex{}
	for _, db := range dbs {
		ma := analyse(db)
		for _, r := range db.Recs {
			in := ma.info[r]
			if r.Make == "" || in.Excl != "" || in.DupOf != nil {
				continue // odd prices and second copies of the same vehicle don't set the typical price
			}
			k := db.Path + "|" + in.MakeKey + "|" + in.Family + "|" + map[bool]string{true: "new", false: "used"}[in.New]
			idx[k] = append(idx[k], r)
		}
	}
	marketIndex = idx
}

// marketTypical judges a listing against the market database: same make and
// model, new against new and used against used, similar year and mileage,
// for sale within the last 90 days.
func marketTypical(path string, d Doc, minSamples int, now time.Time) (float64, int, string) {
	if d.Make == "" {
		return 0, 0, ""
	}
	dbMu.RLock()
	mk := makeKey(d.Make)
	want := modelOf(mk, d.Model)
	isNew := d.Year >= now.Year() && d.Mileage <= 500 // new vehicles are judged against new ones, used against used
	recs := marketIndex[path+"|"+mk+"|"+mergedFamily(mk, want.Family)+"|"+map[bool]string{true: "new", false: "used"}[isNew]]
	dbMu.RUnlock()
	if len(recs) == 0 {
		return 0, 0, ""
	}
	cutoff := dayNum(now) - 90
	seen := map[string]bool{}
	sameVariant := func(r *MarketRec) bool { return modelOf(mk, r.model()).Variant == want.Variant }
	pick := func(keep func(r *MarketRec) bool) []float64 {
		// the same variant (MT-09 SP) if there are enough of them, else the whole family (MT-09)
		for _, strict := range []bool{true, false} {
			var p []float64
			for _, r := range recs {
				if r.ID == d.ID || seen[r.ID] || (r.Gone != 0 && r.Gone < cutoff) || r.Last < cutoff {
					continue
				}
				if keep(r) && (!strict || sameVariant(r)) {
					p = append(p, r.Price)
				}
			}
			if len(p) >= minSamples || !strict {
				return p
			}
		}
		return nil
	}
	if d.Year > 1900 && d.Mileage > 0 {
		lo, hi := float64(d.Mileage)*0.7-10000, float64(d.Mileage)*1.3+10000
		p := pick(func(r *MarketRec) bool {
			return abs(r.Year-d.Year) <= 1 && r.Km > 0 && float64(r.Km) >= lo && float64(r.Km) <= hi
		})
		if len(p) >= minSamples {
			return median(p), len(p), "market sweep: same model, year ±1, similar km"
		}
	}
	if d.Year > 1900 {
		if p := pick(func(r *MarketRec) bool { return abs(r.Year-d.Year) <= 1 }); len(p) >= minSamples {
			return median(p), len(p), "market sweep: same model, year ±1"
		}
	}
	return 0, 0, ""
}

// ---------------------------------------------------------------- export

// exportCSV writes the database as a spreadsheet-friendly CSV file. Call with dbMu held (read).
func (db *MarketDB) exportCSV(path string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	f.Write([]byte{0xEF, 0xBB, 0xBF}) // UTF-8 marker so Excel shows æøå
	w := csv.NewWriter(f)
	w.Comma = ';'
	w.Write([]string{"FINN id", "Title", "Make", "Model (seller)", "Model (register)", "Model family", "Variant", "Year", "Km", "Location", "Seller", "Price now", "First price", "First seen", "Last seen", "Gone", "Days on FINN", "Fuel", "Power (hp)", "Weight (kg)", "Engine (cm3)", "Link"})
	ids := make([]string, 0, len(db.Recs))
	for id := range db.Recs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		r := db.Recs[id]
		first := ""
		if len(r.Hist) > 0 {
			first = fmt.Sprint(r.Hist[0][1])
		}
		gone, days := "", ""
		end := r.Last
		if r.Gone != 0 {
			gone = dayTime(r.Gone).Format("2006-01-02")
			end = r.Gone
		}
		days = fmt.Sprint(end - r.First)
		yr, km := "", ""
		if r.Year > 0 {
			yr = fmt.Sprint(r.Year)
		}
		if r.Km > 0 {
			km = fmt.Sprint(r.Km)
		}
		mi := modelOf(makeKey(r.Make), r.model())
		opt := func(n int) string {
			if n <= 0 {
				return ""
			}
			return fmt.Sprint(n)
		}
		w.Write([]string{r.ID, r.Title, r.Make, r.Model, r.VVModel, mi.FamilyName, mi.VariantName, yr, km, r.Loc, r.Seller, fmt.Sprintf("%.0f", r.Price), first,
			dayTime(r.First).Format("2006-01-02"), dayTime(r.Last).Format("2006-01-02"), gone, days, r.Fuel, opt(r.HP), opt(r.VVKg), opt(r.CC), "https://www.finn.no/" + r.ID})
	}
	w.Flush()
	return w.Error()
}

func shortKr(v float64) string {
	switch {
	case math.Abs(v) >= 1e6:
		return strings.TrimSuffix(strings.TrimSuffix(fmt.Sprintf("%.2f", v/1e6), "0"), ".0") + " mill"
	case math.Abs(v) >= 10000:
		return fmt.Sprintf("%.0fk", v/1000)
	}
	return fmt.Sprintf("%.0f", v)
}

// model is the model to group a listing by: the register's when known
// (it doesn't depend on how the seller typed it), else the seller's.
func (r *MarketRec) model() string {
	if r.VVModel != "" {
		return r.VVModel
	}
	return r.Model
}
