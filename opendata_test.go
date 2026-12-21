package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const cpiAnswer = `{"version":"2.0","class":"dataset","label":"14700: Konsumprisindeks","source":"Statistics Norway",
 "id":["VareTjenesteGrp","ContentsCode","Tid"],"size":[1,1,4],
 "dimension":{"VareTjenesteGrp":{"category":{"index":{"00":0},"label":{"00":"Total"}}},
   "ContentsCode":{"category":{"index":{"KpiIndMnd":0}}},
   "Tid":{"category":{"index":{"2024M12":0,"2025M06":1,"2026M10":2,"2026M11":3}}}},
 "value":[97.0,100.0,103.5,104.0], "status":{"0":"."}}`

// km answer: fuels 0 and 2, ages Ialt/00-04/05-09, one year; index as lists; one figure missing
const kmAnswer = `{"version":"2.0","class":"dataset",
 "id":["Kjoretoytype","DrivstoffType","Alder","ContentsCode","Tid"],"size":[1,2,3,1,1],
 "dimension":{"Kjoretoytype":{"category":{"index":["15"]}},
   "DrivstoffType":{"category":{"index":["0","2"]}},
   "Alder":{"category":{"index":["Ialt","00-04","05-09"]}},
   "ContentsCode":{"category":{"index":["GjsnittKjorelengde"]}},
   "Tid":{"category":{"index":["2025"]}}},
 "value":[11000,13000,12000, 14000,16000,null], "status":["","","","","",".."]}`

func TestJSONStatCells(t *testing.T) {
	var js jsonStat
	if err := json.Unmarshal([]byte(kmAnswer), &js); err != nil {
		t.Fatal(err)
	}
	c, err := js.cells()
	if err != nil {
		t.Fatal(err)
	}
	if c["15|2|00-04|GjsnittKjorelengde|2025"] != 16000 || c["15|0|05-09|GjsnittKjorelengde|2025"] != 12000 {
		t.Fatalf("cells: %v", c)
	}
	if _, ok := c["15|2|05-09|GjsnittKjorelengde|2025"]; ok {
		t.Fatal("a missing figure must be left out")
	}
	js.Value = js.Value[:5]
	if _, err := js.cells(); err == nil {
		t.Fatal("too few values should be an error")
	}
}

func TestKmFuel(t *testing.T) {
	for in, want := range map[string]string{
		"Diesel": "2", "diesel": "2", "Bensin": "1", "El": "18", "Elektrisitet": "18",
		"Plug-in Bensin": "14", "Bensin + Elektrisitet": "14", "Hybrid Bensin": "15",
		"Diesel + Elektrisitet": "0", "": "0", "Hydrogen": "0",
	} {
		if got, _ := kmFuel(in); got != want {
			t.Errorf("%q → %s, want %s", in, got, want)
		}
	}
}

func TestNormalKm(t *testing.T) {
	s := OpenStats{KmYear: "2025", KmByAge: map[string]map[string]float64{
		"0": {"Ialt": 11000, "00-04": 13000, "05-09": 12000, "10-14": 10000},
		"2": {"Ialt": 14000, "00-04": 16000, "05-09": 14000},
	}}
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	// 2020, mid-December 2026: about 6.47 years → 5 × 16 000 + 1.47 × 14 000 ≈ 100 600 → 101 000
	km, basis, ok := s.NormalKm(2020, "Diesel", now)
	if !ok || km != 101000 || basis != "SSB 2025, passenger cars, diesel cars" {
		t.Fatalf("diesel 2020: %d %q", km, basis)
	}
	// no table for electric: all fuels
	if km, basis, _ := s.NormalKm(2020, "El", now); km != 83000 || !strings.Contains(basis, "all fuels") {
		t.Fatalf("electric falls back: %d %q", km, basis)
	}
	// a brand new car: a few months' driving
	if km, _, _ := s.NormalKm(2026, "", now); km < 3000 || km > 13000 {
		t.Fatalf("2026: %d", km)
	}
	if _, _, ok := (OpenStats{}).NormalKm(2020, "", now); ok {
		t.Fatal("no table: no answer")
	}
}

const ofvRelease = `<html><body><h1>Elbilen størst i bruktbilmarkedet</h1>
<p class="date">10.11.2026 13:14:07 CET | Pressemelding</p>
<p>Det ble registrert 47&nbsp;199 eierskifter av personbiler i <b>oktober</b>, 2,7 prosent færre enn i oktober i fjor.</p></body></html>`

func TestOwnerFigure(t *testing.T) {
	m, n, ok := ownerFigure(ofvRelease, 2000)
	if !ok || m != "2026-10" || n != 47199 {
		t.Fatalf("got %s %d %v", m, n, ok)
	}
	// December's figure, published in January
	jan := strings.NewReplacer("10.11.2026", "09.01.2027", "oktober</b>", "desember</b>", "47&nbsp;199", "52 004").Replace(ofvRelease)
	if m, n, _ := ownerFigure(jan, 2000); m != "2026-12" || n != 52004 {
		t.Fatalf("january release: %s %d", m, n)
	}
	// a release about new cars has no figure
	if _, _, ok := ownerFigure("<p>Det ble registrert 10 000 nye personbiler i oktober</p>", 2026); ok {
		t.Fatal("new-car release must not count")
	}
}

// fake SSB and NTB servers
func openDataServers(t *testing.T, fail *atomic.Bool) func() {
	t.Helper()
	var hits atomic.Int64
	ssb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if fail.Load() {
			w.WriteHeader(503)
			return
		}
		q := r.URL.Query()
		switch {
		case strings.HasSuffix(r.URL.Path, "/14700/data") && q.Get("valueCodes[VareTjenesteGrp]") == "00" && q.Get("outputformat") == "json-stat2":
			w.Write([]byte(cpiAnswer))
		case strings.HasSuffix(r.URL.Path, "/12578/data") && q.Get("valueCodes[Kjoretoytype]") == "15" && q.Get("valueCodes[Tid]") == "top(1)":
			w.Write([]byte(kmAnswer))
		default:
			w.WriteHeader(400)
		}
	}))
	ntb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			w.WriteHeader(503)
			return
		}
		switch r.URL.Path {
		case "/presserom/17848801/ofv":
			w.Write([]byte(`<a href="/pressemelding/2/nybilsalget-i-november">x</a> <a href="/pressemelding/1/elbilen-storst">y</a> <a href="/pressemelding/1/elbilen-storst">dup</a>`))
		case "/pressemelding/1/elbilen-storst":
			w.Write([]byte(ofvRelease))
		case "/pressemelding/2/nybilsalget-i-november":
			w.Write([]byte(`<p>01.12.2026</p><p>Det ble registrert 9 000 nye personbiler i november.</p>`))
		default:
			w.WriteHeader(404)
		}
	}))
	oldS, oldO, oldN := ssbBase, ofvNewsroom, ntbBase
	ssbBase, ofvNewsroom, ntbBase = ssb.URL+"/api/pxwebapi/v2/tables", ntb.URL+"/presserom/17848801/ofv", ntb.URL
	return func() {
		ssb.Close()
		ntb.Close()
		ssbBase, ofvNewsroom, ntbBase = oldS, oldO, oldN
	}
}

func TestRefreshOpenData(t *testing.T) {
	var fail atomic.Bool
	defer openDataServers(t, &fail)()
	out := &syncBuf{}
	h, err := newHeadless(t.TempDir(), "", out)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	h.refreshOpenData(now)
	s := loadOpenStats(h.k.Root)
	if s.CPI["2026M11"] != 104 || s.KmYear != "2025" || s.KmByAge["2"]["00-04"] != 16000 || s.OwnerChanges["2026-10"] != 47199 {
		t.Fatalf("stored: %+v", s)
	}
	if len(s.OwnerChanges) != 1 {
		t.Fatalf("only the used-car release has a figure: %v", s.OwnerChanges)
	}
	// nothing is due again the same day
	before := out.String()
	h.refreshOpenData(now.Add(time.Hour))
	if out.String() != before {
		t.Fatalf("fetched again too soon:\n%s", strings.TrimPrefix(out.String(), before))
	}
	// a day later SSB/NTB are down: the figures stay, the error is shown
	fail.Store(true)
	h.refreshOpenData(now.Add(25 * time.Hour))
	s = loadOpenStats(h.k.Root)
	if s.CPI["2026M11"] != 104 || s.OwnerChanges["2026-10"] != 47199 || s.Errors["cpi"] == "" {
		t.Fatalf("after a failure: %+v", s)
	}
	info := h.Status().OpenData
	if info.CPIMonth != "2026M11" || info.Errors["cpi"] == "" {
		t.Fatalf("status: %+v", info)
	}
	// a figure typed by hand wins, and is not copied into openstats.json
	os.WriteFile(filepath.Join(h.k.Root, "ofv-owner-changes.json"), []byte(`{"2026-10": 47200, "2026-11": 45000}`), 0o644)
	s = loadOpenStats(h.k.Root)
	if s.OwnerChanges["2026-10"] != 47200 || s.OwnerChanges["2026-11"] != 45000 {
		t.Fatalf("manual figures: %v", s.OwnerChanges)
	}
	fail.Store(false)
	h.refreshOpenData(now.Add(50 * time.Hour))
	b, _ := os.ReadFile(filepath.Join(h.k.Root, "openstats.json"))
	if strings.Contains(string(b), "47200") || strings.Contains(string(b), "45000") {
		t.Fatal("typed figures should stay in their own file")
	}
}

func TestMarketAndKm(t *testing.T) {
	var fail atomic.Bool
	defer openDataServers(t, &fail)()
	now := time.Now()
	h := appTestEngine(t, now)
	h.refreshOpenData(now)
	month := ym(now)

	// the sold checks have run: 12 V90s sold this month
	file := h.k.shardFile("car")
	db, _ := loadMarketDBFile(file)
	var outs []outcome
	n := 0
	for id, r := range db.Recs {
		if r.Gone != 0 && n < 12 {
			outs = append(outs, outcome{I: id, G: r.Gone, O0: 1, N: 1, L: dayNum(now) - 70, Out: outSold, D: dayNum(now)})
			n++
		}
	}
	outcomesFor(file).put(outs...)
	os.WriteFile(filepath.Join(h.k.Root, "ofv-owner-changes.json"), []byte(fmt.Sprintf(`{%q: 48}`, month)), 0o644)

	m, err := h.Market("car", now)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Months) != 1 || m.Months[0].Month != month || m.Months[0].Count < 190 {
		t.Fatalf("months: %+v", m.Months)
	}
	// today's kroner: the newest index over this month's (the same month here, or the newest before it)
	if mm := m.Months[0]; mm.MedianToday == 0 || math.Abs(mm.MedianToday/mm.Median-1) > 0.08 {
		t.Fatalf("today's kroner: %+v (cpi %s)", mm, m.CPIMonth)
	}
	if len(m.FinnShare) != 1 || m.FinnShare[0].FinnSold != 12 || m.FinnShare[0].OwnerChanges != 48 || m.FinnShare[0].Share != 0.25 || m.FinnShare[0].Partial {
		t.Fatalf("share: %+v", m.FinnShare)
	}

	// value check with km compared with normal
	old := lookupPlate
	lookupPlate = func(key, plate string) (VehicleInfo, error) {
		return VehicleInfo{Make: "VOLVO", Model: "V90", ModelYear: now.Year() - 6, Class: "M1", Fuel: "Bensin + Elektrisitet"}, nil
	}
	defer func() { lookupPlate = old }()
	v := h.Value("EV12345", "", "", 0, 150000, now)
	if v.Error != "" || v.NormalKm < 80000 || v.NormalKm > 120000 || v.KmVsNormal <= 0.2 || !strings.Contains(v.KmBasis, "SSB 2025, passenger cars") {
		t.Fatalf("km vs normal: normal %d, %+.2f, %q (%s)", v.NormalKm, v.KmVsNormal, v.KmBasis, v.Error)
	}
}
