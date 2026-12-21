package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestDecideOutcome(t *testing.T) {
	o0 := 20000 // registered on the seller
	gone := 21000
	// 3 days after: a new owner since the listing → sold
	o := decideOutcome(outcome{I: "1", G: gone, O0: o0}, VehicleInfo{RegToOwner: gone - 1}, gone+3)
	if o.Out != outSold || o.D != gone-1 || o.N != 1 {
		t.Fatalf("sold: %+v", o)
	}
	// unchanged at 3 and 14 days: still open; at 28: withdrawn
	o = decideOutcome(outcome{I: "2", G: gone, O0: o0}, VehicleInfo{RegToOwner: o0}, gone+3)
	if o.Out != "" || o.N != 1 {
		t.Fatalf("3 days: %+v", o)
	}
	o = decideOutcome(o, VehicleInfo{RegToOwner: o0}, gone+14)
	if o.Out != "" || o.N != 2 {
		t.Fatalf("14 days: %+v", o)
	}
	o = decideOutcome(o, VehicleInfo{RegToOwner: o0}, gone+28)
	if o.Out != outWithdrawn || o.N != 3 {
		t.Fatalf("28 days: %+v", o)
	}
	// first checked long after it went: decided in one go
	if o := decideOutcome(outcome{I: "3", G: gone, O0: o0}, VehicleInfo{RegToOwner: o0}, gone+40); o.Out != outWithdrawn {
		t.Fatalf("late check: %+v", o)
	}
	// gone from the register twice → deregistered
	o = decideOutcome(outcome{I: "4", G: gone, O0: o0}, VehicleInfo{NotFound: true}, gone+3)
	if o.Out != "" || o.NF != 1 {
		t.Fatalf("one not-found: %+v", o)
	}
	if o = decideOutcome(o, VehicleInfo{NotFound: true}, gone+14); o.Out != outUnregistered {
		t.Fatalf("two not-found: %+v", o)
	}
}

func TestOutcomeDue(t *testing.T) {
	today := 21100
	r := func(gone int) *MarketRec { return &MarketRec{ID: "x", Gone: gone} }
	cases := []struct {
		r    *MarketRec
		o    outcome
		have bool
		want bool
	}{
		{&MarketRec{ID: "x"}, outcome{}, false, false},                                   // for sale
		{r(today - 1), outcome{}, false, false},                                          // gone yesterday: too early
		{r(today - 3), outcome{}, false, true},                                           // 3 days
		{r(today - 60), outcome{}, false, false},                                         // too long ago
		{r(today - 5), outcome{I: "x", G: today - 5, N: 1}, true, false},                 // checked, next at 14
		{r(today - 15), outcome{I: "x", G: today - 15, N: 1}, true, true},                // 14 days passed
		{r(today - 30), outcome{I: "x", G: today - 30, N: 3, Out: outSold}, true, false}, // decided
		{r(today - 5), outcome{I: "x", G: today - 40, N: 3, Out: outSold}, true, true},   // came back and went again
	}
	for i, c := range cases {
		if got := outcomeDue(c.r, c.o, c.have, today); got != c.want {
			t.Errorf("case %d: due %v, want %v", i, got, c.want)
		}
	}
}

// a whole round: gone listings looked up again at a fake Statens vegvesen
func TestFollowUpRound(t *testing.T) {
	now := time.Now()
	today := dayNum(now)
	ownerDay := func(d int) string { return dayTime(d).Format("2006-01-02") + "T00:00:00" }
	o0 := today - 400
	owners := map[string]string{ // plate → registered on the owner now ("" = not in the register)
		"SOLD001": ownerDay(today - 2), "KEEP001": ownerDay(o0), "OLDW001": ownerDay(o0),
		"SCRP001": "", "LATE001": ownerDay(o0), "NEWX001": ownerDay(o0), "FARX001": ownerDay(o0), "LIVE001": ownerDay(o0),
	}
	var mu sync.Mutex
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Query().Get("kjennemerke")
		mu.Lock()
		asked = append(asked, p)
		mu.Unlock()
		d, ok := owners[p]
		if !ok || d == "" {
			w.WriteHeader(204)
			return
		}
		w.Write([]byte(strings.Replace(sampleRegister, "2023-06-01T00:00:00", d, 1)))
	}))
	defer srv.Close()
	old := vegvesenURL
	vegvesenURL = srv.URL
	defer func() { vegvesenURL = old }()

	root := t.TempDir()
	k, err := OpenKDB(root, func(string, ...any) {})
	if err != nil {
		t.Fatal(err)
	}
	k.Set.VegvesenKey = "key"
	db := &MarketDB{Path: "/mobility/search/car", Recs: map[string]*MarketRec{}, Plates: map[string]string{}}
	add := func(id, plate string, gone int) {
		db.Recs[id] = &MarketRec{ID: id, Make: "Volvo", Model: "V70", Year: 2015, Price: 100000, First: today - 50,
			Gone: gone, OwnerSince: o0, VVDay: today - 50, Hist: [][2]int64{{int64(today - 50), 110000}}}
		db.Plates[id] = plate
	}
	add("1", "SOLD001", today-5)  // new owner 2 days ago → sold
	add("2", "KEEP001", today-5)  // unchanged, 5 days → open
	add("3", "OLDW001", today-30) // unchanged, 30 days → withdrawn
	add("4", "SCRP001", today-30) // not in the register at 30 days → deregistered
	add("5", "LATE001", today-1)  // gone yesterday → not yet
	add("6", "FARX001", today-80) // too long ago
	add("7", "LIVE001", 0)        // for sale
	add("8", "NEWX001", today-20)
	file := k.shardFile("car")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := db.saveFile(file); err != nil {
		t.Fatal(err)
	}
	// listing 8 was checked once already (at 5 days); 14 days have passed since
	outcomesFor(file).put(outcome{I: "8", G: today - 20, O0: o0, N: 1, L: today - 15})

	shards := []Shard{{ID: "car", Market: "car", Name: "Cars"}}
	n, err := k.followUpRound("key", shards)
	if err != nil {
		t.Fatal(err)
	}
	if n != 5 {
		t.Fatalf("looked up %d, want 5 (asked %v)", n, asked)
	}
	for _, p := range asked {
		if p == "LATE001" || p == "FARX001" || p == "LIVE001" {
			t.Fatalf("%s should not be looked up", p)
		}
	}
	st := outcomesFor(file)
	want := map[string]string{"1": outSold, "2": "", "3": outWithdrawn, "4": outUnregistered, "8": ""}
	for id, w := range want {
		o, _ := st.get(id)
		if o.Out != w {
			t.Errorf("listing %s: %q, want %q (%+v)", id, o.Out, w, o)
		}
	}
	if o, _ := st.get("8"); o.N != 2 {
		t.Errorf("listing 8 should have passed 2 steps: %+v", o)
	}
	if o, _ := st.get("1"); o.D != today-2 {
		t.Errorf("sold day %d, want %d", o.D, today-2)
	}
	// the answers are kept: read back from the file
	fresh := &outcomeStore{path: outcomePath(file), m: map[string]outcome{}}
	if o, _ := fresh.get("3"); o.Out != outWithdrawn {
		t.Fatalf("not saved: %+v", o)
	}
	// the same day again: nothing is due
	mu.Lock()
	asked = nil
	mu.Unlock()
	if n, _ := k.followUpRound("key", shards); n != 0 {
		t.Fatalf("second round looked up %d (%v)", n, asked)
	}

	// statistics
	db2, _ := loadMarketDBFile(file)
	st.applyTo(db2)
	s := outcomeStats(db2, today)
	if s.Sold30 != 1 || s.Withdrawn30 != 1 || s.Pending != 3 || s.DaysToSell != 48 {
		t.Fatalf("stats: %+v", s)
	}
	if s.SoldShare != 0.5 || s.SoldPriceDrop < 0.09 || s.SoldPriceDrop > 0.1 {
		t.Fatalf("share/drop: %+v", s)
	}
}

// a withdrawn listing does not pull the likely sale price down
func TestValuationLeavesOutWithdrawn(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	h := appTestEngine(t, now)
	db, err := loadMarketDBFile(h.k.shardFile("car"))
	if err != nil {
		t.Fatal(err)
	}
	q := ValueQuery{Make: "VOLVO", Model: "V90", Year: 2020, Km: 100000}
	before := valueOf(db, q, now)
	for _, r := range db.Recs {
		if r.Gone != 0 {
			r.Out = outWithdrawn
		}
	}
	after := valueOf(db, q, now)
	if before.SaleN < 10 || after.SaleN != 0 {
		t.Fatalf("sale based on %d before, %d after marking all gone ones withdrawn", before.SaleN, after.SaleN)
	}
}
