package main

import (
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
 "godkjenning":{"tekniskGodkjenning":{"tekniskeData":{"generelt":{"merke":[{"merke":"KTM","merkeKode":"7771"}],"handelsbetegnelse":["690 ENDURO R"]}}}}}]}`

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
