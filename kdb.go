package main

import (
	"compress/gzip"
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

// KDB is the market database built by Markedsloggen:
//
//   <root>/catalog.json            categories ("shards") and when each was swept
//   <root>/builder.json            data builder settings
//   <root>/shards/<id>.json.gz     every listing ever seen in that category, with price history
//   <root>/summary/<id>.json       one line per day: for sale, new, gone, median price …
//
// Only one shard is held in memory at a time, so the whole of FINN fits on an ordinary PC.

const defaultKDBRoot = `C:\KuppjegerData`

// finnBase is FINN's address (a variable so tests can use a fake FINN).
var finnBase = "https://www.finn.no"

type Shard struct {
	ID        string    `json:"id"`
	Market    string    `json:"market"` // torget, car, boat, mc, caravan
	Group     string    `json:"group"`  // e.g. "Elektronikk og hvitevarer" or "Vehicles"
	Name      string    `json:"name"`
	URL       string    `json:"url"`
	Expected  int       `json:"expected"` // listings FINN reported when the category was found
	LastSweep time.Time `json:"lastSweep"`
	LastTry   time.Time `json:"lastTry"`
	Secs      int       `json:"secs"`
	Count     int       `json:"count"`  // listings read in the last sweep
	Active    int       `json:"active"` // for sale in the database
	Records   int       `json:"records"`
	Bytes     int64     `json:"bytes"`
	Complete  bool      `json:"complete"`
	Error     string    `json:"error"`
	Rush      bool      `json:"rush"`           // "collect now" was pressed
	SkipUntil time.Time `json:"skipUntil"`      // skipped by hand
	Tags      tagState  `json:"tags,omitempty"` // FINN filters read in full once (see tags.go)
	Reg       *RegCover `json:"reg,omitempty"`  // register check of the listings for sale, after the last pass
	Det       *DetCover `json:"det,omitempty"`  // ad pages read / still to read, of the listings for sale
}

// torgetEnabled: Torget (everything that isn't a vehicle) is switched off for
// now. The code stays so it can come back; stored Torget data is left alone.
const torgetEnabled = false

// hidden says whether a category is switched off by the program.
func (s *Shard) hidden() bool {
	return s.Market == "torget" && !torgetEnabled || s.Market == "caravan" && !caravanEnabled
}

// caravans and motorhomes are left out for now (the file stays, unused)
const caravanEnabled = false

type Catalog struct {
	Discovered time.Time `json:"discovered"`
	Shards     []*Shard  `json:"shards"`
}

type BuilderSettings struct {
	CustomStats  []CustomStat    `json:"customStats,omitempty"` // the user's own statistics
	Finders      []FinderQuery   `json:"finders,omitempty"`     // saved Finder searches
	StatsTiles   []DashTile      `json:"statsTiles,omitempty"`  // the Statistics page's layout (vehicles)
	StatsFold    bool            `json:"statsFold,omitempty"`   // the filter row folded away
	LastPage     int             `json:"lastPage,omitempty"`    // the tab open when the program closed
	ToolSec      int             `json:"toolSec,omitempty"`     // Tools: Value or Finder
	Dashboards   []Dashboard     `json:"dashboards,omitempty"`
	DashCur      string          `json:"dashCur,omitempty"`   // the dashboard shown
	DashPlace    [5]int          `json:"dashPlace,omitempty"` // window x, y, w, h, maximized
	DashOpen     bool            `json:"dashOpen,omitempty"`  // open it again at the next start
	PaceMs       int             `json:"paceMs"`
	AnyTime      bool            `json:"anyTime"`
	FromHour     int             `json:"fromHour"`
	ToHour       int             `json:"toHour"`
	RefreshHours int             `json:"refreshHours"`
	Paused       bool            `json:"paused"`
	ReadDetails  bool            `json:"readDetails"`           // read each used listing's ad page once
	LetSleep     bool            `json:"letSleep,omitempty"`    // let the PC sleep while collecting (default: keep it awake)
	VegvesenKey  string          `json:"vegvesenKey,omitempty"` // the user's own API key for Statens vegvesen's register
	Source       string          `json:"source,omitempty"`      // "server": the data comes from the home server; "local" or "": this PC collects
	Server       string          `json:"server,omitempty"`      // the home server's address, e.g. 192.168.10.12:8080
	FetchMins    int             `json:"fetchMins,omitempty"`   // how often to fetch from the server
	Off          map[string]bool `json:"off"`                   // categories switched off (everything else is collected)

	// statistics page
	StatFilter    StatFilter                   `json:"statFilter"`
	ChartsVehicle []string                     `json:"chartsVehicle,omitempty"` // chosen charts for cars, MC, boats …
	ChartsOther   []string                     `json:"chartsOther,omitempty"`   // … and for Torget categories
	Views         []StatView                   `json:"views,omitempty"`
	Forms         map[string]string            `json:"forms,omitempty"`       // chosen form per chart (line, bars, pie …)
	Scales        map[string]ChartScale        `json:"scales,omitempty"`      // value axis per chart
	ModelMerges   map[string]map[string]string `json:"modelMerges,omitempty"` // make → model family → the family it was combined into
	MergeNames    map[string]string            `json:"mergeNames,omitempty"`  // "make|family" → how it read, for the list of combinations
}

// StatView is a saved statistics page: what is shown, filtered how, with which charts.
type StatView struct {
	Name   string       `json:"name"`
	Source string       `json:"source"` // "shard:mc", "group:…", "all"
	Make   string       `json:"make,omitempty"`
	Model  string       `json:"model,omitempty"`
	Period int          `json:"period"`
	Filter StatFilter   `json:"filter"`
	Charts []string     `json:"charts,omitempty"`
	Series []SeriesSpec `json:"series,omitempty"` // compared selections
}

func defaultBuilderSettings() BuilderSettings {
	return BuilderSettings{PaceMs: 2000, AnyTime: true, FromHour: 22, ToHour: 7, RefreshHours: 24, Off: map[string]bool{}, ReadDetails: true}
}

type DaySummary struct {
	Day     int     `json:"day"`
	Active  int     `json:"active"`
	Records int     `json:"records"`
	New     int     `json:"new"`
	Gone    int     `json:"gone"`
	Median  float64 `json:"median"`
	P25     float64 `json:"p25"`
	P75     float64 `json:"p75"`
	AvgDays float64 `json:"avgDays"`
}

type KDB struct {
	Root string
	mu   sync.Mutex
	Cat  Catalog
	Set  BuilderSettings

	Running       string               // shard being swept
	Hold          bool                 // an update is waiting: start no new category
	regPauseUntil time.Time            // the register check rests until then (after a refusal or network trouble)
	Jobs          [3]JobNow            // what scan, details and register check are doing now
	idleRest      map[string]time.Time // idle work: categories with nothing to do until then
	Note          string
	Progress      SweepProgress
	stop          chan struct{}
	skipping      bool
	poke          chan struct{}
	backoff       time.Time

	logf     func(format string, a ...any)
	OnChange func()

	// with the data coming from the home server
	Remote RemoteNow
}

// RemoteNow is what the Windows program knows about the home server.
type RemoteNow struct {
	Busy     bool      // fetching now
	Last     time.Time // the last fetch that worked
	LastTry  time.Time
	Err      string // why the last try failed
	Got      int    // files fetched last time
	Bytes    int64
	Status   *EngineStatus // what the engine said it is doing
	StatusAt time.Time
}

// fromServer: the data comes from the home server, so this PC collects nothing.
// Call with k.mu held.
func (k *KDB) fromServer() bool { return k.Set.Source == "server" }

// reloadCatalog reads the catalog again (after the server sent a new one).
func (k *KDB) reloadCatalog() {
	var c Catalog
	if readJSON(filepath.Join(k.Root, "catalog.json"), &c) != nil {
		return
	}
	k.mu.Lock()
	k.Cat = c
	k.mu.Unlock()
}

func OpenKDB(root string, logf func(string, ...any)) (*KDB, error) {
	if err := os.MkdirAll(filepath.Join(root, "shards"), 0o755); err != nil {
		return nil, err
	}
	os.MkdirAll(filepath.Join(root, "summary"), 0o755)
	vegvesenLoadCount(filepath.Join(root, "vegvesen-count.json"))
	k := &KDB{Root: root, Set: defaultBuilderSettings(), poke: make(chan struct{}, 1), logf: logf}
	readJSON(filepath.Join(root, "catalog.json"), &k.Cat)
	readJSON(filepath.Join(root, "builder.json"), &k.Set)
	if k.Set.PaceMs < 1000 {
		k.Set.PaceMs = 1000
	}
	if k.Set.RefreshHours < 1 {
		k.Set.RefreshHours = 24
	}
	if k.Set.Off == nil {
		k.Set.Off = map[string]bool{}
	}
	return k, nil
}

func (k *KDB) changed() {
	if k.OnChange != nil {
		k.OnChange()
	}
}

// Save writes the catalog and settings. Call with k.mu held.
func (k *KDB) Save() {
	if k.fromServer() { // the catalog is the server's copy: only the settings are this PC's
		writeJSON(filepath.Join(k.Root, "builder.json"), k.Set)
		return
	}
	if err := writeJSON(filepath.Join(k.Root, "catalog.json"), k.Cat); err != nil {
		k.logf("Could not save the catalog: %v", err)
	}
	writeJSON(filepath.Join(k.Root, "builder.json"), k.Set)
}

func (k *KDB) shardByID(id string) *Shard {
	for _, s := range k.Cat.Shards {
		if s.ID == id {
			return s
		}
	}
	return nil
}

func (k *KDB) shardFile(id string) string { return filepath.Join(k.Root, "shards", id+".json.gz") }
func (k *KDB) summaryFile(id string) string {
	return filepath.Join(k.Root, "summary", id+".json")
}

// LoadShard reads one category's listings.
func (k *KDB) LoadShard(id string) (*MarketDB, error) {
	db, err := loadMarketDBFile(k.shardFile(id))
	if os.IsNotExist(err) {
		return nil, nil
	}
	return db, err
}

func (k *KDB) Summaries(id string) []DaySummary {
	var s []DaySummary
	readJSON(k.summaryFile(id), &s)
	return s
}

// ---------------------------------------------------------------- finding FINN's categories

var vehicleShards = []struct{ id, name, path string }{
	{"car", "Cars", "/mobility/search/car"},
	{"mc", "MC", "/mobility/search/mc"},
	{"boat", "Boats", "/mobility/search/boat"},
	{"caravan", "Caravans and motorhomes", "/mobility/search/caravan"},
}

// Discover asks FINN for its current categories and adds any new ones to the catalog.
func (k *KDB) Discover() error {
	var found []*Shard
	var info *SearchInfo
	if torgetEnabled {
		var err error
		info, err = FetchSearchInfo(finnBase + "/recommerce/forsale/search?trade_type=1")
		if err != nil {
			return fmt.Errorf("reading Torget's categories: %v", err)
		}
	} else {
		info = &SearchInfo{}
	}
	for _, f := range info.Filters {
		if f.Name != "category" {
			continue
		}
		for _, top := range f.Items {
			if len(top.Items) == 0 {
				found = append(found, &Shard{ID: "torget-" + top.Value, Market: "torget", Group: top.Display, Name: top.Display,
					URL: torgetURL(top.Name, top.Value), Expected: top.Hits})
				continue
			}
			for _, sub := range top.Items {
				name := sub.Name
				if name == "" {
					name = "sub_category"
				}
				found = append(found, &Shard{ID: "torget-" + sub.Value, Market: "torget", Group: top.Display, Name: sub.Display,
					URL: torgetURL(name, sub.Value), Expected: sub.Hits})
			}
		}
	}
	if len(found) == 0 && torgetEnabled {
		return errors.New("FINN did not list any Torget categories")
	}
	for _, v := range vehicleShards {
		sh := &Shard{ID: v.id, Market: v.id, Group: "Vehicles", Name: v.name, URL: finnBase + v.path}
		if inf, err := FetchSearchInfo(sh.URL); err == nil {
			sh.Expected = inf.Total
		}
		found = append(found, sh)
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	added := 0
	for _, f := range found {
		if old := k.shardByID(f.ID); old != nil {
			old.Name, old.Group, old.URL, old.Expected = f.Name, f.Group, f.URL, f.Expected
		} else {
			k.Cat.Shards = append(k.Cat.Shards, f)
			added++
		}
	}
	k.Cat.Discovered = time.Now()
	k.Save()
	k.logf("Found %d categories on FINN (%d new)", len(found), added)
	return nil
}

func torgetURL(param, value string) string {
	v := url.Values{}
	v.Set(param, value)
	v.Set("trade_type", "1")
	return finnBase + "/recommerce/forsale/search?" + v.Encode()
}

// ---------------------------------------------------------------- the collecting loop

func (k *KDB) Poke() {
	select {
	case k.poke <- struct{}{}:
	default:
	}
}

// Skip stops the current category and leaves it until its next turn.
func (k *KDB) Skip() {
	k.mu.Lock()
	k.skipping = k.stop != nil
	k.mu.Unlock()
	k.Stop()
}

func (k *KDB) Stop() {
	k.mu.Lock()
	if k.stop != nil {
		close(k.stop)
		k.stop = nil
	}
	k.mu.Unlock()
}

func (k *KDB) allowedNow(now time.Time) bool {
	if k.Set.AnyTime {
		return true
	}
	h, from, to := now.Hour(), k.Set.FromHour, k.Set.ToHour
	if from == to {
		return true
	}
	if from < to {
		return h >= from && h < to
	}
	return h >= from || h < to // e.g. 22 → 07
}

// next picks the category that has gone longest without a full sweep. Call with k.mu held.
func (k *KDB) next(now time.Time) *Shard {
	var best *Shard
	for _, s := range k.Cat.Shards {
		if s.Rush && !k.Set.Off[s.ID] && !s.hidden() {
			return s
		}
	}
	for _, s := range k.Cat.Shards {
		if k.Set.Off[s.ID] || s.hidden() {
			continue
		}
		if now.Sub(s.LastSweep) < time.Duration(k.Set.RefreshHours)*time.Hour {
			continue
		}
		if s.Error != "" && now.Sub(s.LastTry) < 30*time.Minute {
			continue
		}
		if now.Before(s.SkipUntil) {
			continue
		}
		if _, err := os.Stat(k.partialPath(s.ID)); err == nil {
			return s // an unfinished pass goes first, before what it read gets old
		}
		if best == nil || s.LastSweep.Before(best.LastSweep) || (s.LastSweep.Equal(best.LastSweep) && s.Expected < best.Expected) {
			best = s
		}
	}
	return best
}

func (k *KDB) setNote(s string) {
	k.mu.Lock()
	changed := k.Note != s
	k.Note = s
	k.mu.Unlock()
	if changed {
		k.changed()
	}
}

// Loop collects forever: one category at a time, stalest first.
func (k *KDB) Loop() {
	for {
		now := time.Now()
		k.mu.Lock()
		paused, allowed, remote := k.Set.Paused, k.allowedNow(now), k.fromServer()
		needDiscover := len(k.Cat.Shards) == 0 || now.Sub(k.Cat.Discovered) > 7*24*time.Hour
		backoff := k.backoff
		k.mu.Unlock()
		switch {
		case remote:
			k.setNote("The home server collects – this PC fetches its data.")
		case paused:
			k.setNote("Paused.")
		case !allowed:
			k.setNote(fmt.Sprintf("Waiting for the allowed hours (%02d:00–%02d:00).", k.Set.FromHour, k.Set.ToHour))
		case now.Before(backoff):
			k.setNote(fmt.Sprintf("FINN asked us to slow down – resting until %s.", backoff.Format("15:04")))
		case needDiscover:
			k.setNote("Reading FINN's list of categories…")
			if err := k.Discover(); err != nil {
				k.logf("%v", err)
				k.mu.Lock()
				k.backoff = time.Now().Add(15 * time.Minute)
				k.mu.Unlock()
			}
			continue
		case k.holding():
			k.setNote("An update is ready – it installs now that collecting has stopped.")
		default:
			k.mu.Lock()
			sh := k.next(now)
			var id string
			if sh != nil {
				id = sh.ID
			}
			k.mu.Unlock()
			if id != "" {
				k.sweepShard(id)
				continue
			}
			if k.idleWork() {
				continue
			}
			k.setNote("Scans are up to date. Details and register checks are done for now.")
		}
		select {
		case <-time.After(30 * time.Second):
		case <-k.poke:
		}
	}
}

func (k *KDB) sweepShard(id string) { k.sweepShardPace(id, 0) }

// sweepShardPace sweeps one category; pace 0 = the configured pace.
func (k *KDB) sweepShardPace(id string, paceOverride time.Duration) {
	k.mu.Lock()
	sh := k.shardByID(id)
	if sh == nil {
		k.mu.Unlock()
		return
	}
	name, u, pace, market := sh.Group+" › "+sh.Name, sh.URL, time.Duration(k.Set.PaceMs)*time.Millisecond, sh.Market
	if sh.Group == sh.Name || sh.Group == "Vehicles" {
		name = sh.Name
	}
	if paceOverride > 0 {
		pace = paceOverride
	}
	stop := make(chan struct{})
	k.Running, k.stop, k.Progress = id, stop, SweepProgress{}
	k.Note = "Scanning " + name
	k.Jobs[jobScan] = JobNow{Cat: name, Of: sh.Expected}
	k.mu.Unlock()
	k.changed()
	defer k.clearJobs()
	started := time.Now()
	lastPing := time.Time{}
	// carry on from an unfinished pass (an update or a restart stopped it)
	cpPath := k.partialPath(id)
	var cp *SweepCheckpoint
	if c, ok := loadCheckpoint(cpPath); ok && c.URL == u && time.Since(c.Started) < 12*time.Hour {
		cp = c
		k.logf("Scan of %s: carrying on from where it stopped (%d listings already read)", name, len(c.Docs))
	} else if ok {
		os.Remove(cpPath) // too old: listings may have changed, start over
	}
	docs, total, complete, err := RunSweepResume(u, pace, stop, func(p SweepProgress) {
		k.mu.Lock()
		k.Progress = p
		k.Jobs[jobScan].Done, k.Jobs[jobScan].Of = p.Listings, max(p.Total, k.Jobs[jobScan].Of)
		k.mu.Unlock()
		if time.Since(lastPing) > 2*time.Second {
			lastPing = time.Now()
			k.changed()
		}
	}, cp, func(c *SweepCheckpoint) { saveCheckpoint(cpPath, c) })
	secs := int(time.Since(started).Seconds())
	stopped := err != nil && err.Error() == "stopped"
	if complete && err == nil {
		os.Remove(cpPath) // the pass is whole
	}
	now := time.Now()
	var added, gone, active, records int
	var regNow *RegCover
	var detNow *DetCover
	var size int64
	if len(docs) > 0 || (complete && err == nil) {
		db, lerr := k.LoadShard(id)
		if lerr != nil {
			k.logf("Could not read stored data for %s: %v", name, lerr)
		}
		if db == nil {
			db = &MarketDB{SweepID: id, Path: searchPath(u), Recs: map[string]*MarketRec{}}
		}
		firstSweep := len(db.Runs) == 0
		added, gone = db.merge(docs, total, complete && err == nil, now, secs)
		if complete && err == nil && len(tagDims[market]) > 0 {
			k.mu.Lock()
			done := tagState{}
			if sh := k.shardByID(id); sh != nil {
				for p, d := range sh.Tags {
					done[p] = d
				}
			}
			k.mu.Unlock()
			n, terr := tagMarket(market, u, db, done, pace, stop, func(s string) {
				k.mu.Lock()
				k.Note = s
				k.Jobs[jobScan].Text = s
				k.mu.Unlock()
				k.changed()
			})
			if terr != nil && terr.Error() != "stopped" {
				k.logf("Scan of %s: sorting by FINN's filters went wrong: %v", name, terr)
			} else if n > 0 {
				k.logf("Scan of %s: sorted %d listings by type / new-used", name, n)
			}
			k.mu.Lock()
			if sh := k.shardByID(id); sh != nil {
				sh.Tags = done
			}
			k.mu.Unlock()
		}
		stoppedNow := err != nil && err.Error() == "stopped"
		finnTrouble := err != nil && !stoppedNow // FINN pushed back or the network went: leave FINN alone for now
		k.mu.Lock()
		k.Jobs[jobScan] = JobNow{}
		k.mu.Unlock()
		if !stoppedNow && !finnTrouble && k.Set.ReadDetails && detailBudget[market] > 0 {
			db.saveFile(k.shardFile(id)) // the sweep is safe before the long part starts
			n, derr := readDetails(market, db, pace, stop, k.jobProgress(jobDetails, name, "Details"), func() { db.saveFile(k.shardFile(id)) })
			k.endJob(jobDetails)
			if n > 0 {
				k.logf("Details for %s: read %d ad pages (owners, EU-kontroll, registration numbers)", name, n)
			}
			if derr != nil && derr.Error() != "stopped" {
				k.logf("Details for %s paused: %v", name, derr)
				if strings.Contains(derr.Error(), "429") || strings.Contains(derr.Error(), "403") {
					k.mu.Lock()
					k.backoff = time.Now().Add(30 * time.Minute)
					k.mu.Unlock()
				}
			}
		}

		if serr := db.saveFile(k.shardFile(id)); serr != nil {
			k.logf("Could not save %s: %v", name, serr)
		}
		if complete && err == nil {
			k.addSummary(id, db, now, firstSweep)
		}
		var forSale []*MarketRec
		for _, r := range db.Recs {
			if r.Gone == 0 {
				active++
				forSale = append(forSale, r)
			}
		}
		if isVehicleDB(db) && market != "boat" {
			rc := regCover(forSale, db.Plates)
			regNow = &rc
		}
		if detailBudget[market] > 0 {
			dc := detailsCover(db)
			detNow = &dc
		}
		records = len(db.Recs)
		if st, e := os.Stat(k.shardFile(id)); e == nil {
			size = st.Size()
		}
	}
	k.mu.Lock()
	if sh := k.shardByID(id); sh != nil {
		sh.LastTry, sh.Secs, sh.Count, sh.Rush = now, secs, len(docs), false
		if records > 0 {
			sh.Active, sh.Records, sh.Bytes = active, records, size
		}
		if regNow != nil {
			sh.Reg = regNow
		}
		if detNow != nil {
			sh.Det = detNow
		}
		sh.Error = ""
		if err != nil && !stopped {
			sh.Error = err.Error()
		}
		if err == nil {
			// a finished pass counts even if FINN's limits kept a few listings out
			sh.LastSweep, sh.Complete = now, complete
		}
		if stopped && k.skipping {
			sh.SkipUntil = now.Add(time.Duration(k.Set.RefreshHours) * time.Hour)
		}
	}
	k.skipping = false
	if err != nil && !stopped && (strings.Contains(err.Error(), "429") || strings.Contains(err.Error(), "403")) {
		k.backoff = now.Add(30 * time.Minute)
	}
	k.Running, k.stop = "", nil
	k.Save()
	k.mu.Unlock()
	switch {
	case stopped:
		k.logf("Scan of %s stopped after %d listings (kept; it carries on next time)", name, len(docs))
	case err != nil:
		k.logf("Scan of %s: problem after %d listings: %v", name, len(docs), err)
	default:
		k.logf("Scan of %s done: %d listings in %d min – %d new, %d gone, %d in the database", name, len(docs), (secs+59)/60, added, gone, records)
	}
	k.changed()
}

// addSummary records today's numbers for a category.
func (k *KDB) addSummary(id string, db *MarketDB, now time.Time, firstSweep bool) {
	today := dayNum(now)
	s := DaySummary{Day: today, Records: len(db.Recs)}
	var prices, dom []float64
	for _, r := range db.Recs {
		if r.Gone == 0 {
			s.Active++
			prices = append(prices, r.Price)
		}
		if !firstSweep && r.First == today {
			s.New++
		}
		if r.Gone == today {
			s.Gone++
		}
		if r.Gone != 0 && r.Gone > today-30 && r.First != db.FirstDay {
			dom = append(dom, float64(r.Gone-r.First))
		}
	}
	sort.Float64s(prices)
	q := func(f float64) float64 {
		if len(prices) == 0 {
			return 0
		}
		return prices[int(math.Min(float64(len(prices)-1), f*float64(len(prices))))]
	}
	s.Median, s.P25, s.P75 = median(prices), q(0.25), q(0.75)
	if len(dom) > 0 {
		sum := 0.0
		for _, d := range dom {
			sum += d
		}
		s.AvgDays = sum / float64(len(dom))
	}
	list := k.Summaries(id)
	if n := len(list); n > 0 && list[n-1].Day == today {
		s.New += list[n-1].New // two sweeps in one day
		s.Gone += list[n-1].Gone
		list[n-1] = s
	} else {
		list = append(list, s)
	}
	writeJSON(k.summaryFile(id), list)
}

// ---------------------------------------------------------------- overview numbers

type ShardRow struct {
	Shard
	New7, Gone7 int
	Median      float64
	AvgDays     float64
	Off         bool
}

// Rows gives one line per category for the overview table.
func (k *KDB) Rows() []ShardRow {
	k.mu.Lock()
	var shards []Shard
	off := map[string]bool{}
	for _, s := range k.Cat.Shards {
		if s.hidden() {
			continue
		}
		shards = append(shards, *s)
		off[s.ID] = k.Set.Off[s.ID]
	}
	k.mu.Unlock()
	week := dayNum(time.Now()) - 7
	var rows []ShardRow
	for _, s := range shards {
		r := ShardRow{Shard: s, Off: off[s.ID]}
		sums := k.Summaries(s.ID)
		for _, d := range sums {
			if d.Day > week {
				r.New7 += d.New
				r.Gone7 += d.Gone
			}
		}
		if n := len(sums); n > 0 {
			r.Median, r.AvgDays = sums[n-1].Median, sums[n-1].AvgDays
		}
		rows = append(rows, r)
	}
	return rows
}

// Aggregate adds up the daily summaries of several categories into chart series.
func (k *KDB) Aggregate(ids []string, days int, now time.Time) (StatsView, []float64) {
	v := StatsView{}
	today := dayNum(now)
	start := today - days + 1
	n := days
	v.Days = make([]string, n)
	v.Active = make([]float64, n)
	v.New = make([]float64, n)
	v.Gone = make([]float64, n)
	records := make([]float64, n)
	has := make([]bool, n)
	for i := 0; i < n; i++ {
		v.Days[i] = dayTime(start + i).Format(dayFmt)
	}
	for _, id := range ids {
		sums := k.Summaries(id)
		// carry the last known value forward so categories swept on different days add up
		j := 0
		var last *DaySummary
		for i := 0; i < n; i++ {
			d := start + i
			for j < len(sums) && sums[j].Day <= d {
				if sums[j].Day == d {
					v.New[i] += float64(sums[j].New)
					v.Gone[i] += float64(sums[j].Gone)
				}
				last = &sums[j]
				j++
			}
			if last != nil {
				v.Active[i] += float64(last.Active)
				records[i] += float64(last.Records)
				has[i] = true
			}
		}
		if len(sums) > 0 {
			l := sums[len(sums)-1]
			v.ActiveNow += l.Active
		}
		for _, d := range sums {
			if d.Day >= start {
				v.NewSum += d.New
				v.GoneSum += d.Gone
			}
		}
	}
	for i := range has {
		if !has[i] {
			v.Active[i] = math.NaN()
			records[i] = math.NaN()
		}
	}
	return v, records
}

// ---------------------------------------------------------------- price index for Kuppjeger

// LoadVehicleIndex reads the vehicle categories from the database so Kuppjeger
// can judge typical prices against the whole market. Returns the number of listings.
func LoadVehicleIndex(root string) int {
	var set BuilderSettings // the user's model combinations count for typical prices too
	if readJSON(filepath.Join(root, "builder.json"), &set) == nil {
		setModelMerges(set.ModelMerges)
	}
	dbs := map[string]*MarketDB{}
	n := 0
	for _, v := range vehicleShards {
		db, err := loadMarketDBFile(filepath.Join(root, "shards", v.id+".json.gz"))
		if err != nil || db == nil {
			continue
		}
		if db.Path == "" {
			db.Path = v.path
		}
		dbs[v.id] = db
		n += len(db.Recs)
	}
	dbMu.Lock()
	rebuildIndex(dbs)
	dbMu.Unlock()
	return n
}

// vehicleIndexStamp changes when any vehicle file changes (to know when to reload).
func vehicleIndexStamp(root string) string {
	var b strings.Builder
	for _, v := range vehicleShards {
		if st, err := os.Stat(filepath.Join(root, "shards", v.id+".json.gz")); err == nil {
			fmt.Fprintf(&b, "%s:%d;", v.id, st.ModTime().Unix())
		}
	}
	return b.String()
}

func (k *KDB) TotalBytes() int64 {
	var n int64
	filepath.Walk(k.Root, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			n += info.Size()
		}
		return nil
	})
	return n
}

// KDBRootFromFile reads where the database lives (shared between Kuppjeger and the builder).
func KDBRoot(appData string) string {
	b, err := os.ReadFile(filepath.Join(appData, "database-location.txt"))
	if err == nil && strings.TrimSpace(string(b)) != "" {
		return strings.TrimSpace(string(b))
	}
	return defaultKDBRoot
}

// partialPath is where an unfinished pass of a category is kept.
func (k *KDB) partialPath(id string) string {
	return strings.TrimSuffix(k.shardFile(id), ".json.gz") + ".partial.json.gz"
}

func loadCheckpoint(path string) (*SweepCheckpoint, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return nil, false
	}
	var c SweepCheckpoint
	if json.NewDecoder(zr).Decode(&c) != nil {
		return nil, false
	}
	return &c, true
}

func saveCheckpoint(path string, c *SweepCheckpoint) {
	tmp := path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return
	}
	zw := gzip.NewWriter(f)
	err = json.NewEncoder(zw).Encode(c)
	if cerr := zw.Close(); err == nil {
		err = cerr
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return
	}
	os.Remove(path)
	os.Rename(tmp, path)
}

func (k *KDB) holding() bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.Hold
}

// ---------------------------------------------------------------- idle work

// idleBatch is how many ad pages are read in one go while nothing else is due
// (about 10 minutes at 2 seconds a page); then the loop checks again.
const idleBatch = 300

// idleWork uses the time between passes: while every category is up to date
// it reads ad pages that are still unread (newest first) and looks up the
// plates found at Statens vegvesen. True if it did something.
func (k *KDB) idleWork() bool {
	now := time.Now()
	k.mu.Lock()
	if !k.Set.ReadDetails {
		k.mu.Unlock()
		return false
	}
	if k.idleRest == nil {
		k.idleRest = map[string]time.Time{}
	}
	var sh *Shard
	best := -1
	for i := range k.Cat.Shards {
		s := k.Cat.Shards[i]
		if s.hidden() || k.Set.Off[s.ID] || s.LastSweep.IsZero() || detailBudget[s.Market] == 0 || now.Before(k.idleRest[s.ID]) || now.Before(s.SkipUntil) {
			continue
		}
		// Ad pages still to read. Plates matter most, but owners, EU-kontroll,
		// weight and the rest are in the pages too: a category with every
		// plate known can still have pages left.
		waiting := 1 << 20 // not counted yet: worth a look
		if s.Det != nil {
			waiting = s.Det.Left
			if s.Reg != nil {
				waiting += s.Reg.N[regNoAdYet] // plate-less ones first
			}
		} else if s.Reg != nil && s.Reg.N[regNoAdYet] > 0 {
			waiting = s.Reg.N[regNoAdYet]
		}
		if waiting > best {
			best, sh = waiting, s
		}
	}
	if sh == nil || best == 0 {
		k.mu.Unlock()
		return false
	}
	id, market, pace, readAds := sh.ID, sh.Market, time.Duration(k.Set.PaceMs)*time.Millisecond, k.Set.ReadDetails
	name := sh.Name
	stop := make(chan struct{})
	k.Running, k.stop, k.Progress = id, stop, SweepProgress{}
	k.Note = "Details: " + name
	k.mu.Unlock()
	k.changed()
	defer k.clearJobs()
	db, lerr := k.LoadShard(id)
	var read int
	var err error
	if db != nil && lerr == nil {
		save := func() { db.saveFile(k.shardFile(id)) }
		if readAds {
			read, err = readDetailsN(db, idleBatch, pace, stop, k.jobProgress(jobDetails, name, "Details"), save)
			k.endJob(jobDetails)
		}

		save()
	}
	var forSale []*MarketRec
	if db != nil {
		for _, r := range db.Recs {
			if r.Gone == 0 {
				forSale = append(forSale, r)
			}
		}
	}
	k.mu.Lock()
	if s := k.shardByID(id); s != nil && db != nil {
		if market != "boat" {
			rc := regCover(forSale, db.Plates)
			s.Reg = &rc
		}
		dc := detailsCover(db)
		s.Det = &dc
	}
	if read == 0 { // nothing left that can be read here now
		k.idleRest[id] = now.Add(6 * time.Hour)
	}
	if k.skipping { // "Skip this category" while it was reading between passes
		k.idleRest[id] = now.Add(time.Duration(k.Set.RefreshHours) * time.Hour)
		k.skipping = false
	}
	if err != nil && (strings.Contains(err.Error(), "429") || strings.Contains(err.Error(), "403")) {
		k.backoff = time.Now().Add(30 * time.Minute)
	}
	k.Running, k.stop = "", nil
	k.Save()
	k.mu.Unlock()
	if read > 0 {
		left := 0
		if db != nil {
			left = unreadDetails(db)
		}
		k.logf("Details for %s: read %d ad pages – %d still to read", name, read, left)
	}
	if err != nil && err.Error() != "stopped" && !strings.Contains(err.Error(), "429") && lerr == nil {
		k.logf("Details for %s paused: %v", name, err)
		k.mu.Lock()
		k.idleRest[id] = time.Now().Add(30 * time.Minute)
		k.mu.Unlock()
	}
	k.changed()
	return read > 0
}

// ---------------------------------------------------------------- the three jobs

// The three jobs of collecting: scan (FINN's search pages for a whole
// category), details (each listing's ad page, once) and register check
// (Statens vegvesen).
const (
	jobScan = iota
	jobDetails
	jobRegister
)

// JobNow is what one job is doing right now (Cat "" = nothing).
type JobNow struct {
	Cat      string
	Done, Of int
	Text     string // e.g. "sorting by type"
	Started  time.Time
}

// jobProgress gives a progress callback that shows on the Collect page.
func (k *KDB) jobProgress(job int, cat, label string) func(done, of int) {
	k.mu.Lock()
	k.Jobs[job] = JobNow{Cat: cat, Started: time.Now()}
	k.Note = label + ": " + cat
	k.mu.Unlock()
	k.changed()
	last := time.Time{}
	return func(done, of int) {
		k.mu.Lock()
		k.Jobs[job].Done, k.Jobs[job].Of = done, of
		k.mu.Unlock()
		if time.Since(last) > time.Second {
			last = time.Now()
			k.changed()
		}
	}
}

func (k *KDB) endJob(job int) {
	k.mu.Lock()
	k.Jobs[job] = JobNow{}
	k.mu.Unlock()
}

func (k *KDB) clearJobs() { // scan and details; the register check has its own loop
	k.mu.Lock()
	k.Jobs[jobScan], k.Jobs[jobDetails] = JobNow{}, JobNow{}
	k.mu.Unlock()
	k.changed()
}
