package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const sampleRegister = `{"kjoretoydataListe":[{"kjoretoyId":{"kjennemerke":"BV 3520"},
 "forstegangsregistrering":{"registrertForstegangNorgeDato":"2017-04-12"},
 "registrering":{"registrertForstegangPaEierskap":"2023-06-01T00:00:00"},
 "periodiskKjoretoyKontroll":{"kontrollfrist":"2027-04-30","sistGodkjent":"2025-04-02"},
 "godkjenning":{"tekniskGodkjenning":{"tekniskeData":{"generelt":{"merke":[{"merke":"KTM","merkeKode":"7771"}],"handelsbetegnelse":["690 ENDURO R"]},
   "motorOgDrivverk":{"motor":[{"slagvolum":693,"drivstoff":[{"drivstoffKode":{"kodeBeskrivelse":"Bensin","kodeVerdi":"1"},"maksNettoEffekt":55.0}]}]},
   "vekter":{"egenvekt":168,"tillattTotalvekt":350}}}}}]}`

func TestVegvesenLookup(t *testing.T) {
	var gotAuth, gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotQuery = r.Header.Get("SVV-Authorization"), r.URL.RawQuery
		switch r.URL.Query().Get("kjennemerke") {
		case "BV3520":
			w.Write([]byte(sampleRegister))
		case "ZZ00000":
			w.WriteHeader(204)
		case "D-AB12":
			w.WriteHeader(400)
		default:
			w.WriteHeader(403)
		}
	}))
	defer srv.Close()
	old := vegvesenURL
	vegvesenURL = srv.URL
	defer func() { vegvesenURL = old }()

	vi, err := vegvesenLookup(" key123 ", "BV3520")
	if err != nil || gotAuth != "Apikey key123" || !strings.Contains(gotQuery, "kjennemerke=BV3520") {
		t.Fatalf("request: %v %q %q", err, gotAuth, gotQuery)
	}
	if vi.Make != "KTM" || vi.Model != "690 ENDURO R" || vi.FirstRegNorway == 0 || vi.EUNext == 0 || vi.EULast == 0 || vi.RegToOwner == 0 {
		t.Fatalf("info: %+v", vi)
	}
	if vi, err := vegvesenLookup("k", "ZZ00000"); err != nil || !vi.NotFound {
		t.Fatalf("not found: %+v %v", vi, err)
	}
	if _, err := vegvesenLookup("k", "XX11111"); err == nil || !strings.Contains(err.Error(), "API key") {
		t.Fatalf("bad key should say so: %v", err)
	}
	// looked up listings group by the register's model
	db := &MarketDB{Path: "/mobility/search/mc", Recs: map[string]*MarketRec{
		"1": {ID: "1", Make: "KTM", Model: "Enduro R", Year: 2017, Price: 90000, First: 3},
		"2": {ID: "2", Make: "KTM", Model: "690 Enduro R", Year: 2018, Price: 95000, First: 3},
		"3": {ID: "3", Make: "BMW", Model: "R 1250", Year: 2020, Price: 150000, First: 9},
	}, Plates: map[string]string{"1": "BV3520", "3": "D-AB12"}}
	before := VegvesenCallsToday()
	n, err := lookUpVehicles("key123", db, nil, func(int, int) {}, func() {})
	if VegvesenCallsToday()-before != 2 {
		t.Fatalf("calls counted: %d", VegvesenCallsToday()-before)
	}
	if db.Recs["3"].VVDay == 0 { // a refused plate is checked and passed over, it doesn't stop the rest
		t.Fatalf("refused plate not passed over: %+v", db.Recs["3"])
	}
	if err != nil || n != 2 || db.Recs["1"].VVModel != "690 ENDURO R" || db.Recs["1"].OwnerSince == 0 {
		t.Fatalf("lookups: %d %v %+v", n, err, db.Recs["1"])
	}
	v := db.View("ktm", "", StatFilter{Segment: "all"}, 30, time.Now())
	if len(v.Models) != 1 || v.Models[0].Count != 2 {
		t.Fatalf("both should now be one model: %+v", v.Models)
	}
}

func TestRegCover(t *testing.T) {
	recs := []*MarketRec{
		{ID: "1", VVDay: 10, VVMake: "Yamaha", VVModel: "MT-07", Make: "Yamaha", Model: "MT07"},
		{ID: "2", VVDay: 10, VVMake: "Honda", VVModel: "CB650R", Make: "Honda", Model: "Hornet"},
		{ID: "3", VVDay: 10},
		{ID: "4"},
		{ID: "5", Year: 2010},
		{ID: "6", DetDay: 5, Year: 2010},
		{ID: "7", Sale: "new"},
	}
	c := regCover(recs, map[string]string{"4": "AB12345"})
	want := [regKinds]int{2, 1, 1, 1, 1, 1}
	if c.N != want || c.Differs != 1 || c.Checked() != 3 || c.Checkable() != 6 || c.LastCheck != 10 {
		t.Fatalf("got %+v", c)
	}
}

func TestRegisterFields(t *testing.T) {
	var doc map[string]any
	if err := json.Unmarshal([]byte(sampleRegister), &doc); err != nil {
		t.Fatal(err)
	}
	vi := vehicleInfoFrom(doc)
	if vi.KW != 55 || vi.Weight != 168 || vi.Fuel != "Bensin" || vi.CC != 693 {
		t.Fatalf("fields: %+v", vi)
	}
	r := &MarketRec{}
	applyVehicleInfo(r, vi, 100)
	if r.HP != 75 || r.VVKg != 168 || r.Fuel != "Bensin" || r.CC != 693 {
		t.Fatalf("applied: %+v", r)
	}
}

func TestRegisterLoop(t *testing.T) {
	calls, drops := 0, 1
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Query().Get("kjennemerke") == "AB10003" && drops > 0 { // one network drop: tried again
			drops--
			hj, _ := w.(http.Hijacker)
			conn, _, _ := hj.Hijack()
			conn.Close()
			return
		}
		if r.URL.Query().Get("kjennemerke") == "AB10009" {
			w.WriteHeader(204)
			return
		}
		w.Write([]byte(sampleRegister))
	}))
	defer srv.Close()
	old := vegvesenURL
	vegvesenURL = srv.URL
	defer func() { vegvesenURL = old }()

	k, err := OpenKDB(t.TempDir(), func(string, ...any) {})
	if err != nil {
		t.Fatal(err)
	}
	k.Cat.Shards = []*Shard{{ID: "car", Market: "car", Name: "Cars"}}
	db := &MarketDB{Path: "/mobility/search/car", Recs: map[string]*MarketRec{}, Plates: map[string]string{}}
	for i := 0; i < 10; i++ {
		id := fmt.Sprint(1000 + i)
		db.Recs[id] = &MarketRec{ID: id, Make: "KTM", Model: "690", Year: 2017, Price: 90000, First: i}
		db.Plates[id] = fmt.Sprintf("AB1%04d", i)
	}
	db.Recs["1005"].Gone = 5 // gone: not looked up
	file := k.shardFile("car")
	if err := db.saveFile(file); err != nil {
		t.Fatal(err)
	}
	k.Set.VegvesenKey = "key"
	if wait := k.registerRound(); wait > 5*time.Second {
		t.Fatalf("a batch was done; next soon, not in %v", wait)
	}
	if calls != 10 { // 9 for sale + 1 retry
		t.Fatalf("calls %d", calls)
	}
	back, err := loadMarketDBFile(file) // the collection's next load picks the answers up
	if err != nil {
		t.Fatal(err)
	}
	if r := back.Recs["1003"]; r.VVModel != "690 ENDURO R" || r.VVKg != 168 {
		t.Fatalf("not applied after retry: %+v", r)
	}
	if r := back.Recs["1009"]; r.VVDay == 0 || r.VVModel != "" {
		t.Fatalf("not-found plate: %+v", r)
	}
	if back.Recs["1005"].VVDay != 0 {
		t.Fatal("a gone listing was looked up")
	}
	if sh := k.shardByID("car"); sh.Reg == nil || sh.Reg.Checked() != 9 {
		t.Fatalf("coverage: %+v", sh.Reg)
	}
	// after a restart: the register file is read again, nothing asked twice
	regCaches.Lock()
	regCaches.m = map[string]*regCache{}
	regCaches.Unlock()
	calls = 0
	if wait := k.registerRound(); wait < time.Minute || calls != 0 {
		t.Fatalf("second round: wait %v, calls %d", wait, calls)
	}
}
