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
}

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
			return slice(mid+1, hi, depth+1)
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
		return nil
	}
	err = slice(lo0, hi0, 0)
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
	return os.Rename(p+".tmp", p)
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
	Name  string
	Count int
	Key   string // make key, or "f:family" / "v:variant" for models
	Level int    // 1 = a variant listed under its model family
}

type YearPoint struct {
	Year   int
	Median float64
	Count  int
}

type ScatterPoint struct{ X, Y float64 }

// SweepView extends StatsView with market-wide charts.
type SweepView struct {
	StatsView
	TotalRecs int
	ByYear    []YearPoint
	Weekday   [7]float64     // new listings per weekday (Mon…Sun) in the period
	Scatter   []ScatterPoint // km vs price, listings for sale
	Makes     []GroupCount
	Models    []GroupCount // families, each followed by its variants (Level 1)
	MakeName  string       // the chosen make and model as they read
	ModelName string
	LastRun   string
}

// View builds the charts over the last `days` days for one make (a make key,
// "" = all) and one model ("f:family", "v:variant" or "" = all models).
// Call with dbMu held (read).
func (db *MarketDB) View(make_, model string, days int, now time.Time) SweepView {
	v := SweepView{}
	v.OneSearch = true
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
	// New/gone per point bucket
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
	makes := map[string]int{}
	makeNames := nameCounter{}
	mkOf := map[string]string{} // raw make → key
	keyOf := func(raw string) string {
		k, ok := mkOf[raw]
		if !ok {
			k = makeKey(raw)
			mkOf[raw] = k
		}
		return k
	}
	allRaw, activeRaw := map[string]int{}, map[string]int{}
	for _, r := range db.Recs {
		if r.Make == "" {
			continue
		}
		k := keyOf(r.Make)
		if r.Gone == 0 {
			makes[k]++
			makeNames.add(k, r.Make, 1)
		}
		if make_ != "" && k == make_ && r.Model != "" {
			allRaw[r.Model]++
			if r.Gone == 0 {
				activeRaw[r.Model]++
			}
		}
	}
	var ms *ModelSet
	if make_ != "" {
		ms = newModelSet(make_, allRaw)
	}
	match := func(r *MarketRec) bool {
		if make_ == "" {
			return true
		}
		if keyOf(r.Make) != make_ {
			return false
		}
		if model == "" {
			return true
		}
		f, vk := ms.keys(r.Model)
		return model == "f:"+f || model == "v:"+vk
	}
	years := map[int][]float64{}
	var dom []float64
	for _, r := range db.Recs {
		if !match(r) {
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
		if r.First != db.FirstDay {
			if i := bucket(r.First); i >= 0 {
				v.New[i]++
				v.NewSum++
				v.Weekday[(int(dayTime(r.First).Weekday())+6)%7]++
			}
		}
		if r.Gone != 0 {
			if i := bucket(r.Gone); i >= 0 {
				v.Gone[i]++
				v.GoneSum++
				if r.First != db.FirstDay {
					dom = append(dom, float64(r.Gone-r.First))
				}
			}
		} else {
			v.ActiveNow++
			v.Prices = append(v.Prices, r.Price)
			if r.Year > 1900 {
				years[r.Year] = append(years[r.Year], r.Price)
			}
			if r.Km > 0 {
				v.Scatter = append(v.Scatter, ScatterPoint{float64(r.Km), r.Price})
			}
		}
	}
	for i, d := range pts {
		if d >= db.FirstDay && d <= today {
			v.Active[i] = float64(len(prices[i]))
			if len(prices[i]) > 0 {
				v.Median[i] = median(prices[i])
			}
		}
	}
	v.DaysOnMkt = dom
	if len(dom) > 0 {
		s := 0.0
		for _, d := range dom {
			s += d
		}
		v.AvgDays = s / float64(len(dom))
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
			v.ByYear = append(v.ByYear, YearPoint{y, median(ps), len(ps)})
		}
	}
	sort.Slice(v.ByYear, func(i, j int) bool { return v.ByYear[i].Year < v.ByYear[j].Year })
	if len(v.ByYear) > 20 {
		v.ByYear = v.ByYear[len(v.ByYear)-20:]
	}
	if len(v.Scatter) > 3000 { // thin out for drawing
		k := len(v.Scatter) / 3000
		var thin []ScatterPoint
		for i := 0; i < len(v.Scatter); i += k + 1 {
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
				v.ModelName = g.Name
			}
		}
	}
	if n := len(db.Runs); n > 0 {
		r := db.Runs[n-1]
		v.LastRun = fmt.Sprintf("%s: %d listings%s", dayTime(r.Day).Format("02.01.2006"), r.Count, map[bool]string{true: "", false: " (incomplete)"}[r.Complete])
	}
	return v
}

// ---------------------------------------------------------------- typical prices from the market database

type priceIndex map[string][]*MarketRec // "path|make|model" → records

var marketIndex priceIndex

// rebuildIndex indexes all databases by market and make/model. Call with dbMu held for writing.
func rebuildIndex(dbs map[string]*MarketDB) {
	idx := priceIndex{}
	for _, db := range dbs {
		for _, r := range db.Recs {
			if r.Make == "" || r.Price <= 0 {
				continue
			}
			mk := makeKey(r.Make)
			k := db.Path + "|" + mk + "|" + modelOf(mk, r.Model).Family
			idx[k] = append(idx[k], r)
		}
	}
	marketIndex = idx
}

// marketTypical judges a listing against the market database: same make and
// model, similar year and mileage, for sale within the last 90 days.
func marketTypical(path string, d Doc, minSamples int, now time.Time) (float64, int, string) {
	if d.Make == "" {
		return 0, 0, ""
	}
	dbMu.RLock()
	mk := makeKey(d.Make)
	want := modelOf(mk, d.Model)
	recs := marketIndex[path+"|"+mk+"|"+want.Family]
	dbMu.RUnlock()
	if len(recs) == 0 {
		return 0, 0, ""
	}
	cutoff := dayNum(now) - 90
	seen := map[string]bool{}
	sameVariant := func(r *MarketRec) bool { return modelOf(mk, r.Model).Variant == want.Variant }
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
	w.Write([]string{"FINN id", "Title", "Make", "Model", "Model family", "Variant", "Year", "Km", "Location", "Seller", "Price now", "First price", "First seen", "Last seen", "Gone", "Days on FINN", "Link"})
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
		mi := modelOf(makeKey(r.Make), r.Model)
		w.Write([]string{r.ID, r.Title, r.Make, r.Model, mi.FamilyName, mi.VariantName, yr, km, r.Loc, r.Seller, fmt.Sprintf("%.0f", r.Price), first,
			dayTime(r.First).Format("2006-01-02"), dayTime(r.Last).Format("2006-01-02"), gone, days, "https://www.finn.no/" + r.ID})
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
