package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const sampleAd = `<dl><div><dt class="x">Omregistrering</dt><dd class="t4">591&nbsp;kr <span>( avgifter )</span></dd></div>
<div><dt>Pris ekskl. omreg.</dt><dd>91&nbsp;500&nbsp;kr</dd></div>
<div><dt>Kilometerstand</dt><dd>19 281 km</dd></div>
<div><dt>Sist EU-godkjent</dt><dd>30.11.2026</dd></div>
<div><dt>Neste frist for EU-kontroll</dt><dd>06.05.2028</dd></div>
<div><dt>Rekkevidde   (WLTP)   WLTP er et måltall</dt><dd>496 km</dd></div>
<div><dt>Registreringsnummer</dt><dd>BV 3520</dd></div>
<div><dt>1. gang registrert</dt><dd>30.08.2012</dd></div>
<div><dt>Eiere</dt><dd>7</dd></div><div><dt>Tilstandsrapport</dt><dd>Ja</dd></div>
<div><dt>Garanti</dt><dd>Bruktbilgaranti</dd></div></dl>`

func TestAdFields(t *testing.T) {
	f := adFields(sampleAd)
	if f["Eiere"] != "7" || f["Rekkevidde"] != "496 km" || f["Pris ekskl. omreg."] != "91 500 kr" {
		t.Fatalf("fields: %#v", f)
	}
	db := &MarketDB{}
	r := &MarketRec{ID: "1"}
	applyAdFields(db, r, f, 100)
	if r.Owners != 7 || r.PriceEx != 91500 || !r.CondRep || r.EUNext != dateDay("06.05.2028") || r.FirstReg == 0 || r.Warranty != "Bruktbilgaranti" || db.Plates["1"] != "BV3520" || r.IDH == "" || r.DetDay != 100 {
		t.Fatalf("applied: %+v plates %v", r, db.Plates)
	}
}

func TestReadDetails(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if strings.HasSuffix(r.URL.Path, "/gone") {
			w.WriteHeader(404)
			return
		}
		w.Write([]byte(sampleAd))
	}))
	defer srv.Close()
	old := finnBase
	finnBase = srv.URL
	defer func() { finnBase = old }()
	db := &MarketDB{Recs: map[string]*MarketRec{
		"a":    {ID: "a", Year: 2017, Km: 19000, Sale: "used", First: 5},
		"b":    {ID: "b", Year: 2017, Km: 30000, First: 6},
		"new":  {ID: "new", Year: time.Now().Year(), Sale: "new"},
		"done": {ID: "done", Year: 2015, DetDay: 3},
		"sold": {ID: "sold", Year: 2015, Gone: 9},
		"gone": {ID: "gone", Year: 2016, First: 4},
	}}
	n, err := readDetails("mc", db, time.Millisecond, nil, func(int, int) {}, func() {})
	if err != nil || n != 2 || hits != 3 {
		t.Fatalf("read %d (%d requests) %v", n, hits, err)
	}
	if db.Recs["a"].Owners != 7 || db.Recs["new"].DetDay != 0 || db.Recs["gone"].DetDay == 0 {
		t.Fatalf("records: %+v", db.Recs)
	}
	if n, _ := readDetails("boat", db, time.Millisecond, nil, func(int, int) {}, func() {}); n != 0 {
		t.Fatal("boats have nothing to read")
	}
}

func TestBoatAdFields(t *testing.T) {
	db := &MarketDB{Recs: map[string]*MarketRec{}}
	r := &MarketRec{ID: "1"}
	applyAdFields(db, r, map[string]string{"Motorfabrikant": "Volvo Penta MD2B", "Motorstørrelse": "25 hk", "Byggemateriale": "Glassfiber",
		"Motor inkludert": "Nei", "Vekt": "1 600 kg", "Registreringsnummer": "ABC 123"}, 10)
	if r.Engine != "Volvo Penta MD2B" || r.HP != 25 || r.Material != "Glassfiber" || !r.NoEngine || r.AdKg != 1600 || db.Plates["1"] != "ABC123" || r.IDH == "" {
		t.Fatalf("%+v plates %v", r, db.Plates)
	}
	if m := engineMake("Volvo Penta MD2B"); m != "Volvo Penta" {
		t.Fatal(m)
	}
	if m := engineMake("Yamaha F100 BETL"); m != "Yamaha" {
		t.Fatal(m)
	}
	r2 := &MarketRec{ID: "2"}
	applyAdFields(db, r2, map[string]string{"Chassis nr.": "JS1DM11B000123456"}, 10)
	if db.Plates["2"] != "JS1DM11B000123456" {
		t.Fatal("chassis number not kept")
	}
}
