package main

// Sold or withdrawn: when a listing disappears from FINN, Statens vegvesen is
// asked again about its plate 3, 14 and 28 days later. If the vehicle has
// been registered on a new owner since it was listed, it was **sold** (and
// the new owner's date says roughly when); if nothing has changed after four
// weeks it was **withdrawn** (often: priced too high); if the register no
// longer knows the plate it was deregistered (scrapped, exported) and is left
// out of the price statistics.
//
// The answers are kept per listing in "<category>.outcome.jsonl" beside the
// category (one line per check, the last line of a listing counts), with the
// owner date from when it was listed – the plate cache (regcache.go) always
// holds the newest answer, so it cannot be compared against.
//
// The checks run in the register loop when no new plates are waiting, and
// leave room in the daily quota for new listings.

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// days after a listing disappeared on which its plate is checked again
var outcomeCheckDays = [3]int{3, 14, 28}

const (
	outcomeWindow  = 45   // listings gone longer ago than this are not followed up
	outcomeReserve = 5000 // daily lookups kept for new listings
)

type outcome struct {
	I   string `json:"i"`             // FINN id
	G   int    `json:"g"`             // the day it was found gone (a listing can go, come back and go again)
	O0  int    `json:"o0"`            // registered on its owner, when it was listed
	N   int    `json:"n"`             // check steps passed (0–3)
	L   int    `json:"l"`             // day of the last check
	NF  int    `json:"nf,omitempty"`  // checks that found no registration
	Out string `json:"out,omitempty"` // "sold", "withdrawn", "unregistered"
	D   int    `json:"d,omitempty"`   // sold: the day the new owner was registered
}

const (
	outSold         = "sold"
	outWithdrawn    = "withdrawn"
	outUnregistered = "unregistered"
)

type outcomeStore struct {
	mu     sync.Mutex
	path   string
	m      map[string]outcome
	loaded bool
}

var outcomeStores = struct {
	sync.Mutex
	m map[string]*outcomeStore
}{m: map[string]*outcomeStore{}}

func outcomePath(shardFile string) string {
	return strings.TrimSuffix(shardFile, ".json.gz") + ".outcome.jsonl"
}

func outcomesFor(shardFile string) *outcomeStore {
	p := outcomePath(shardFile)
	outcomeStores.Lock()
	defer outcomeStores.Unlock()
	s := outcomeStores.m[p]
	if s == nil {
		s = &outcomeStore{path: p, m: map[string]outcome{}}
		outcomeStores.m[p] = s
	}
	return s
}

func (s *outcomeStore) loadLocked() {
	if s.loaded {
		return
	}
	s.loaded = true
	f, err := os.Open(s.path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var o outcome
		if json.Unmarshal(sc.Bytes(), &o) == nil && o.I != "" { // a half-written last line is passed over
			s.m[o.I] = o
		}
	}
}

func (s *outcomeStore) get(id string) (outcome, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	o, ok := s.m[id]
	return o, ok
}

func (s *outcomeStore) put(os_ ...outcome) error {
	if len(os_) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	f, err := os.OpenFile(s.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	w := bufio.NewWriter(f)
	for _, o := range os_ {
		b, _ := json.Marshal(o)
		w.Write(b)
		w.WriteByte('\n')
		s.m[o.I] = o
	}
	return w.Flush()
}

// applyTo marks the listings of a category with what became of them.
func (s *outcomeStore) applyTo(db *MarketDB) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	for id, r := range db.Recs {
		r.Out, r.OutDay = "", 0
		if o, ok := s.m[id]; ok && r.Gone != 0 && o.G == r.Gone && o.Out != "" {
			r.Out, r.OutDay = o.Out, o.D
		}
	}
}

// stepsPassed: how many of the check days lie behind a listing gone on day gone.
func stepsPassed(gone, today int) int {
	n := 0
	for _, d := range outcomeCheckDays {
		if today-gone >= d {
			n++
		}
	}
	return n
}

// outcomeDue: is a check due for this listing today?
func outcomeDue(r *MarketRec, o outcome, have bool, today int) bool {
	if r.Gone == 0 || today-r.Gone > outcomeWindow || today-r.Gone < outcomeCheckDays[0] {
		return false
	}
	if !have || o.G != r.Gone { // not followed yet (or gone again since)
		return true
	}
	return o.Out == "" && stepsPassed(r.Gone, today) > o.N
}

// decideOutcome works out the state after one more answer from the register.
func decideOutcome(o outcome, vi VehicleInfo, today int) outcome {
	o.L = today
	o.N = stepsPassed(o.G, today)
	switch {
	case vi.NotFound:
		if o.NF++; o.NF >= 2 || o.N >= len(outcomeCheckDays) {
			o.Out = outUnregistered
		}
	case vi.RegToOwner != 0 && vi.RegToOwner > o.O0:
		o.Out, o.D = outSold, vi.RegToOwner
	case o.N >= len(outcomeCheckDays):
		o.Out = outWithdrawn
	}
	return o
}

// followUpRound checks gone listings of the car and MC categories when no new
// plates are waiting. It returns how many were looked up.
func (k *KDB) followUpRound(key string, shards []Shard) (int, error) {
	left := vegvesenCallsLeft() - outcomeReserve
	if left <= 0 {
		return 0, nil
	}
	today := dayNum(time.Now())
	for _, sh := range shards {
		file := k.shardFile(sh.ID)
		db, err := loadMarketDBFile(file)
		if err != nil || db == nil {
			continue
		}
		c := regCacheFor(file)
		c.applyTo(db)
		st := outcomesFor(file)
		var todo []*MarketRec
		for id, r := range db.Recs {
			if db.Plates[id] == "" || r.OwnerSince == 0 { // no owner date to compare with
				continue
			}
			o, have := st.get(id)
			if outcomeDue(r, o, have, today) {
				todo = append(todo, r)
			}
		}
		if len(todo) == 0 {
			continue
		}
		// the oldest first: they are closest to falling out of the window
		sort.Slice(todo, func(i, j int) bool {
			return todo[i].Gone < todo[j].Gone || todo[i].Gone == todo[j].Gone && todo[i].ID < todo[j].ID
		})
		todo = todo[:min(len(todo), regBatch, left)]
		n, sold, err := k.followUpBatch(key, sh.Name, db, c, st, todo, today)
		if n > 0 {
			k.logf("Sold or withdrawn, %s: checked %d gone listings again – %d sold so far in this round", sh.Name, n, sold)
		}
		return n, err
	}
	return 0, nil
}

func (k *KDB) followUpBatch(key, name string, db *MarketDB, c *regCache, st *outcomeStore, todo []*MarketRec, today int) (done, sold int, err error) {
	prog := k.jobProgress(jobRegister, name, "Sold or withdrawn")
	defer func() { k.endJob(jobRegister); k.changed() }()
	var pendingReg []regEntry
	var pendingOut []outcome
	flush := func() {
		if len(pendingReg) > 0 {
			c.put(pendingReg...)
			pendingReg = nil
		}
		st.put(pendingOut...)
		pendingOut = nil
	}
	defer flush()
	for i, r := range todo {
		if i%10 == 0 {
			prog(i, len(todo))
			k.mu.Lock()
			stop := k.Set.Paused || k.Set.VegvesenKey == "" || k.Hold
			k.mu.Unlock()
			if stop {
				return done, sold, errors.New("stopped")
			}
		}
		plate := db.Plates[r.ID]
		o, have := st.get(r.ID)
		if !have || o.G != r.Gone {
			o = outcome{I: r.ID, G: r.Gone, O0: r.OwnerSince}
		}
		vi, lerr := lookupRetry(key, plate, nil)
		if lerr != nil {
			return done, sold, lerr
		}
		if vi.BadPlate {
			o.N, o.L = len(outcomeCheckDays), today // nothing to learn from this plate
		} else {
			o = decideOutcome(o, vi, today)
			pendingReg = append(pendingReg, entryFrom(plate, vi, today))
		}
		if o.Out == outSold {
			sold++
		}
		pendingOut = append(pendingOut, o)
		done++
		if len(pendingOut) >= 25 {
			flush()
		}
		time.Sleep(400 * time.Millisecond)
	}
	return done, sold, nil
}

// OutcomeStats: what became of the listings of a category.
type OutcomeStats struct {
	Sold30        int     `json:"sold30"`        // sold, new owner registered in the last 30 days
	Withdrawn30   int     `json:"withdrawn30"`   // gone in the last 30 days, owner unchanged after 4 weeks
	Pending       int     `json:"pending"`       // gone in the last 45 days, not decided yet
	SoldShare     float64 `json:"soldShare"`     // of the decided ones gone in the last 90 days: share sold
	DaysToSell    float64 `json:"daysToSell"`    // median days from first seen to the new owner (sold in the last 90 days)
	SoldPriceDrop float64 `json:"soldPriceDrop"` // median drop from the first to the last asking price of sold ones (0.05 = 5 %)
}

func outcomeStats(db *MarketDB, today int) OutcomeStats {
	var s OutcomeStats
	var days, drops []float64
	sold90, decided90 := 0, 0
	for _, r := range db.Recs {
		if r.Gone == 0 {
			continue
		}
		age := today - r.Gone
		switch r.Out {
		case outSold:
			if today-r.OutDay <= 30 {
				s.Sold30++
			}
			if age <= 90 {
				sold90++
				decided90++
				if r.First > 0 && r.OutDay >= r.First {
					days = append(days, float64(r.OutDay-r.First))
				}
				if len(r.Hist) > 0 && r.Hist[0][1] > 0 && r.Price > 0 {
					drops = append(drops, 1-r.Price/float64(r.Hist[0][1]))
				}
			}
		case outWithdrawn:
			if age <= 30 {
				s.Withdrawn30++
			}
			if age <= 90 {
				decided90++
			}
		case "":
			if age <= outcomeWindow {
				s.Pending++
			}
		}
	}
	if decided90 > 0 {
		s.SoldShare = float64(sold90) / float64(decided90)
	}
	s.DaysToSell = median(days)
	s.SoldPriceDrop = median(drops)
	return s
}
