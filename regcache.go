package main

// The register check runs beside the FINN work, in its own loop. What
// Statens vegvesen answers is kept per plate in "<category>.register.jsonl"
// next to the category's database: one line per lookup, only ever appended,
// so the collection and the register check never write the same file. A
// listing gets the answer the next time its category is loaded (also a
// relisted vehicle with the same plate, without asking again).

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// regEntry is what the register said about one plate or chassis number.
type regEntry struct {
	P   string  `json:"p"`
	D   int     `json:"d"` // day looked up
	NF  bool    `json:"nf,omitempty"`
	Bad bool    `json:"b,omitempty"`
	Mk  string  `json:"mk,omitempty"`
	Md  string  `json:"md,omitempty"`
	FR  int     `json:"fr,omitempty"`
	OS  int     `json:"os,omitempty"`
	EL  int     `json:"el,omitempty"`
	EN  int     `json:"en,omitempty"`
	KW  float64 `json:"kw,omitempty"`
	KG  int     `json:"kg,omitempty"`
	F   string  `json:"f,omitempty"`
	CC  int     `json:"cc,omitempty"`
}

func entryFrom(plate string, vi VehicleInfo, day int) regEntry {
	return regEntry{P: plate, D: day, NF: vi.NotFound, Bad: vi.BadPlate, Mk: vi.Make, Md: vi.Model, FR: vi.FirstRegNorway,
		OS: vi.RegToOwner, EL: vi.EULast, EN: vi.EUNext, KW: vi.KW, KG: vi.Weight, F: vi.Fuel, CC: vi.CC}
}

func (e regEntry) info() VehicleInfo {
	return VehicleInfo{Make: e.Mk, Model: e.Md, FirstRegNorway: e.FR, RegToOwner: e.OS, EULast: e.EL, EUNext: e.EN,
		KW: e.KW, Weight: e.KG, Fuel: e.F, CC: e.CC, NotFound: e.NF, BadPlate: e.Bad}
}

// entryOfRec turns a listing looked up before this file existed into an entry.
func entryOfRec(plate string, r *MarketRec) regEntry {
	return regEntry{P: plate, D: r.VVDay, NF: r.VVMake == "" && r.VVModel == "", Mk: r.VVMake, Md: r.VVModel, FR: r.FirstRegNO,
		OS: r.OwnerSince, EL: r.EULast, EN: r.EUNext, KW: r.VVKW, KG: r.VVKg, F: r.VVFuel}
}

type regCache struct {
	mu     sync.Mutex
	path   string
	m      map[string]regEntry
	loaded bool
}

var regCaches = struct {
	sync.Mutex
	m map[string]*regCache
}{m: map[string]*regCache{}}

func regCachePath(shardFile string) string {
	return strings.TrimSuffix(shardFile, ".json.gz") + ".register.jsonl"
}

// regCacheFor gives the (one, shared) register file of a category.
func regCacheFor(shardFile string) *regCache {
	p := regCachePath(shardFile)
	regCaches.Lock()
	defer regCaches.Unlock()
	c := regCaches.m[p]
	if c == nil {
		c = &regCache{path: p, m: map[string]regEntry{}}
		regCaches.m[p] = c
	}
	return c
}

func (c *regCache) loadLocked() {
	if c.loaded {
		return
	}
	c.loaded = true
	f, err := os.Open(c.path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var e regEntry
		if json.Unmarshal(sc.Bytes(), &e) == nil && e.P != "" { // a half-written last line is passed over
			c.m[e.P] = e
		}
	}
}

func (c *regCache) has(plate string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.loadLocked()
	_, ok := c.m[plate]
	return ok
}

// put keeps entries and appends them to the file.
func (c *regCache) put(es ...regEntry) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.loadLocked()
	f, err := os.OpenFile(c.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	for _, e := range es {
		c.m[e.P] = e
		b, _ := json.Marshal(e)
		w.Write(b)
		w.WriteByte('\n')
	}
	err = w.Flush()
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// applyTo gives the listings of db what the register said about their
// plates, and files listings looked up before this file existed.
func (c *regCache) applyTo(db *MarketDB) {
	if len(db.Plates) == 0 {
		return
	}
	c.mu.Lock()
	c.loadLocked()
	var seed []regEntry
	for id, r := range db.Recs {
		p := db.Plates[id]
		if p == "" {
			continue
		}
		e, ok := c.m[p]
		switch {
		case ok && (r.VVDay == 0 || r.VVDay < e.D):
			applyVehicleInfo(r, e.info(), e.D)
		case !ok && r.VVDay != 0:
			seed = append(seed, entryOfRec(p, r))
		}
	}
	c.mu.Unlock()
	if len(seed) > 0 {
		c.put(seed...)
	}
}

// ---------------------------------------------------------------- the loop

// vvStatus is an error answer from Statens vegvesen.
type vvStatus struct{ code int }

func (e vvStatus) Error() string {
	switch e.code {
	case 401, 403:
		return fmt.Sprintf("Statens vegvesen refused the API key (%d) – check it in Settings", e.code)
	case 429:
		return "Statens vegvesen: today's limit is reached (429)"
	}
	return fmt.Sprintf("Statens vegvesen answered %d", e.code)
}

// lookupRetry asks again after a network hiccup (3 more tries, waiting 5 s,
// 20 s and 60 s), but not after a refusal.
func lookupRetry(key, plate string, cancel <-chan struct{}) (VehicleInfo, error) {
	var vi VehicleInfo
	var err error
	for try, wait := range []time.Duration{0, 5 * time.Second, 20 * time.Second, 60 * time.Second} {
		if try > 0 {
			select {
			case <-cancel:
				return vi, errors.New("stopped")
			case <-time.After(wait):
			}
		}
		vi, err = vegvesenLookup(key, plate)
		vegvesenCalled()
		var st vvStatus
		if err == nil || errors.As(err, &st) && st.code < 500 {
			return vi, err
		}
	}
	return vi, err
}

// regBatch is how many lookups one category gets before the next category's
// turn (about 6 minutes).
const regBatch = 600

// RegisterLoop looks up plates at Statens vegvesen, beside the FINN work.
func (k *KDB) RegisterLoop() {
	time.Sleep(15 * time.Second)
	for {
		time.Sleep(k.registerRound())
	}
}

// registerRound does one batch for the category that needs it most and says
// how long to wait before the next.
func (k *KDB) registerRound() time.Duration {
	now := time.Now()
	k.mu.Lock()
	key, paused, until := strings.TrimSpace(k.Set.VegvesenKey), k.Set.Paused || k.Hold || k.fromServer(), k.regPauseUntil
	var shards []Shard
	for _, s := range k.Cat.Shards {
		if !s.hidden() && !k.Set.Off[s.ID] && (s.Market == "car" || s.Market == "mc") {
			shards = append(shards, *s)
		}
	}
	k.mu.Unlock()
	switch {
	case key == "" || paused:
		return time.Minute
	case now.Before(until):
		return until.Sub(now)
	case vegvesenCallsLeft() == 0:
		return 15 * time.Minute
	}
	pauseFor := func(err error) time.Duration {
		pause := 10 * time.Minute
		var st vvStatus
		if errors.As(err, &st) {
			switch st.code {
			case 401, 403:
				pause = time.Hour
			case 429:
				pause = 30 * time.Minute
			}
		}
		if err.Error() == "stopped" {
			pause = time.Minute
		}
		k.mu.Lock()
		k.regPauseUntil = time.Now().Add(pause)
		k.mu.Unlock()
		return pause
	}
	// the category with most plates waiting first (not counted yet = first)
	sort.SliceStable(shards, func(i, j int) bool { return waitingPlates(shards[i]) > waitingPlates(shards[j]) })
	for _, sh := range shards {
		file := k.shardFile(sh.ID)
		db, err := loadMarketDBFile(file)
		if err != nil || db == nil {
			continue
		}
		c := regCacheFor(file)
		c.applyTo(db)
		var todo []*MarketRec
		seen := map[string]bool{}
		for id, r := range db.Recs {
			p := db.Plates[id]
			if r.Gone == 0 && p != "" && !seen[p] && !c.has(p) {
				seen[p] = true
				todo = append(todo, r)
			}
		}
		k.setRegCover(sh.ID, db)
		if len(todo) == 0 {
			continue
		}
		sort.Slice(todo, func(i, j int) bool {
			return todo[i].First > todo[j].First || todo[i].First == todo[j].First && todo[i].ID > todo[j].ID
		})
		todo = todo[:min(len(todo), regBatch, vegvesenCallsLeft())]
		n, err := k.lookUpBatch(key, sh.Name, db, c, todo)
		k.setRegCover(sh.ID, db)
		if n > 0 {
			k.logf("Register check for %s: looked up %d vehicles – %d still waiting", sh.Name, n, waitingIn(db, c))
		}
		if err != nil {
			k.logf("Register check for %s paused: %v", sh.Name, err)
			return pauseFor(err)
		}
		return 2 * time.Second // next batch soon
	}
	// no new plates waiting: follow up listings that have gone (sold or withdrawn?)
	n, err := k.followUpRound(key, shards)
	if err != nil {
		k.logf("Sold-or-withdrawn checks paused: %v", err)
		return pauseFor(err)
	}
	if n > 0 {
		return 2 * time.Second
	}
	return 5 * time.Minute // nothing waiting
}

func (k *KDB) lookUpBatch(key, name string, db *MarketDB, c *regCache, todo []*MarketRec) (int, error) {
	prog := k.jobProgress(jobRegister, name, "Register check")
	defer func() { k.endJob(jobRegister); k.changed() }()
	today := dayNum(time.Now())
	done, bad := 0, 0
	var pending []regEntry
	flush := func() {
		if len(pending) > 0 {
			c.put(pending...)
			pending = nil
		}
	}
	defer flush()
	for i, r := range todo {
		if i%10 == 0 {
			prog(i, len(todo))
			k.mu.Lock()
			stop := k.Set.Paused || k.Set.VegvesenKey == "" || k.Hold // Hold: an update or shutdown is waiting
			k.mu.Unlock()
			if stop {
				return done, errors.New("stopped")
			}
		}
		plate := db.Plates[r.ID]
		vi, err := lookupRetry(key, plate, nil)
		if err != nil {
			return done, err
		}
		if vi.BadPlate {
			if bad++; bad > 50 && bad > done {
				return done, errors.New("Statens vegvesen refuses the numbers (400)")
			}
		}
		pending = append(pending, entryFrom(plate, vi, today))
		applyVehicleInfo(r, vi, today)
		done++
		if len(pending) >= 25 {
			flush()
		}
		time.Sleep(400 * time.Millisecond)
	}
	return done, nil
}

// waitingPlates: how many plates of a category wait for the register (from
// the last count; a category not counted yet comes first).
func waitingPlates(s Shard) int {
	if s.Reg == nil {
		return 1 << 30
	}
	return s.Reg.N[regWaiting]
}

func waitingIn(db *MarketDB, c *regCache) int {
	n := 0
	for id, r := range db.Recs {
		if p := db.Plates[id]; r.Gone == 0 && p != "" && !c.has(p) {
			n++
		}
	}
	return n
}

func (k *KDB) setRegCover(id string, db *MarketDB) {
	var forSale []*MarketRec
	for _, r := range db.Recs {
		if r.Gone == 0 {
			forSale = append(forSale, r)
		}
	}
	rc := regCover(forSale, db.Plates)
	k.mu.Lock()
	if s := k.shardByID(id); s != nil {
		s.Reg = &rc
	}
	k.Save()
	k.mu.Unlock()
}
