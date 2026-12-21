package main

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// an engine with a car category: 120 Volvo V90 (30 of them gone, sold 7 %
// under the line), 60 BMW 530e, 40 Audi A6
func appTestEngine(t *testing.T, now time.Time) *Headless {
	t.Helper()
	h, err := newHeadless(t.TempDir(), "key", &syncBuf{})
	if err != nil {
		t.Fatal(err)
	}
	db := &MarketDB{Path: "/mobility/search/car", Recs: map[string]*MarketRec{}}
	rng := rand.New(rand.NewSource(3))
	var docs []Doc
	add := func(id, make_, model string, base float64, n int) {
		for i := 0; i < n; i++ {
			year := 2017 + rng.Intn(7)
			km := 30000 + rng.Intn(150000)
			p := base * math.Pow(1.10, float64(year-2020)) * math.Exp(-0.03*float64(km-100000)/10000) * (1 + 0.04*rng.NormFloat64())
			docs = append(docs, Doc{ID: fmt.Sprintf("%s%d", id, i), Heading: make_ + " " + model, Make: make_, Model: model, Year: year, Mileage: km,
				Price: math.Round(p), DealerSegment: "Privat", Fuel: "Plug-in Bensin"})
		}
	}
	add("v", "Volvo", "V90", 400000, 120)
	add("b", "BMW", "530e", 430000, 60)
	add("a", "Audi", "A6", 380000, 40)
	db.merge(docs, len(docs), true, now, 1)
	today := dayNum(now)
	n := 0
	for _, r := range db.Recs {
		r.Body, r.HP, r.Sale = "Stasjonsvogn", 300, "used"
		if r.Make == "Volvo" && n < 30 {
			r.Gone, r.Price = today-10, math.Round(r.Price*0.93)
			n++
		}
	}
	if err := db.saveFile(h.k.shardFile("car")); err != nil {
		t.Fatal(err)
	}
	h.k.mu.Lock()
	h.k.Cat.Shards = []*Shard{{ID: "car", Market: "car", Name: "Cars", LastSweep: now.Add(-time.Hour)}}
	h.k.mu.Unlock()
	return h
}

func TestAppPrices(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	h := appTestEngine(t, now)
	p, err := h.ModelPrices("car", 8)
	if err != nil {
		t.Fatal(err)
	}
	if len(p) != 3 || !strings.HasPrefix(p[0].Model, "Volvo V90") || p[0].Count != 90 || p[1].Count != 60 || p[2].Count != 40 {
		t.Fatalf("models: %+v", p)
	}
	// the typical V90 for sale: 2017–2023, around 400 000 at 2020 → a median in the hundreds of thousands
	if p[0].Median < 250000 || p[0].Median > 550000 || p[0].Mean <= 0 {
		t.Fatalf("V90 prices: %+v", p[0])
	}
	if _, err := h.ModelPrices("boat", 8); err == nil {
		t.Fatal("no boats collected: should say so")
	}
}

func TestAppValueByPlate(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	h := appTestEngine(t, now)
	var asked string
	old := lookupPlate
	lookupPlate = func(key, plate string) (VehicleInfo, error) {
		asked = plate
		switch plate {
		case "EV12345":
			return VehicleInfo{Make: "VOLVO", Model: "V90", ModelYear: 2020, Class: "M1", Fuel: "Bensin + Elektrisitet", KW: 250, Weight: 2000}, nil
		case "ZZ99999":
			return VehicleInfo{NotFound: true}, nil
		}
		return VehicleInfo{}, fmt.Errorf("refused the API key (403)")
	}
	defer func() { lookupPlate = old }()

	v := h.Value("ev 12345", "", "", 0, 100000, now)
	if asked != "EV12345" {
		t.Fatalf("plate sent as %q", asked)
	}
	if v.Error != "" {
		t.Fatal(v.Error)
	}
	if !v.FromRegister || v.Market != "car" || v.Year != 2020 || !strings.Contains(v.Vehicle, "Volvo") {
		t.Fatalf("vehicle: %+v", v)
	}
	if math.Abs(float64(v.ListingPrice)-400000)/400000 > 0.05 {
		t.Fatalf("listing %d, want about 400 000", v.ListingPrice)
	}
	if v.SaleBasedOn < 10 || math.Abs(float64(v.ExpectedSale)/float64(v.ListingPrice)-0.93) > 0.03 {
		t.Fatalf("sale %d from %d", v.ExpectedSale, v.SaleBasedOn)
	}
	if v.Low >= v.ListingPrice || v.High <= v.ListingPrice || v.ComparableAds < 45 || len(v.OtherModels) == 0 {
		t.Fatalf("range/comps/others: %+v", v)
	}

	if v := h.Value("ZZ99999", "", "", 0, 1000, now); !strings.Contains(v.Error, "isn't in the vehicle register") {
		t.Fatalf("not found: %q", v.Error)
	}
	if v := h.Value("XX11111", "", "", 0, 1000, now); !strings.Contains(v.Error, "Statens vegvesen") {
		t.Fatalf("lookup error: %q", v.Error)
	}
	// without a plate
	if v := h.Value("", "Volvo", "V90", 2020, 100000, now); v.Error != "" || v.FromRegister || v.ListingPrice == 0 {
		t.Fatalf("by make/model: %+v", v)
	}
	if v := h.Value("", "Tesla", "Model 3", 2020, 100000, now); v.Error == "" {
		t.Fatal("no Teslas collected: should say so")
	}
	// no key on the server
	h.k.mu.Lock()
	h.k.Set.VegvesenKey = ""
	h.k.mu.Unlock()
	if v := h.Value("EV12345", "", "", 0, 1000, now); !strings.Contains(v.Error, "no Statens vegvesen key") {
		t.Fatalf("no key: %q", v.Error)
	}
}

func TestAppWeb(t *testing.T) {
	now := time.Now()
	h := appTestEngine(t, now)
	old := lookupPlate
	lookupPlate = func(key, plate string) (VehicleInfo, error) {
		return VehicleInfo{Make: "VOLVO", Model: "V90", ModelYear: 2020, Class: "M1"}, nil
	}
	defer func() { lookupPlate = old }()
	web := httptest.NewServer(h.Handler())
	defer web.Close()

	get := func(path string, want int, into any) {
		t.Helper()
		resp, err := http.Get(web.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("%s: %d, want %d", path, resp.StatusCode, want)
		}
		if into != nil {
			if err := json.NewDecoder(resp.Body).Decode(into); err != nil {
				t.Fatalf("%s: %v", path, err)
			}
		}
	}

	var st AppStatus
	get("/v1/app/status", 200, &st)
	if !st.Running || st.NewToday != 190 || len(st.Categories) != 1 || st.LastSweep.IsZero() || st.Warnings == nil {
		t.Fatalf("status: %+v", st)
	}
	var pr struct {
		Market string          `json:"market"`
		Models []AppModelPrice `json:"models"`
	}
	get("/v1/app/prices?market=car&n=2", 200, &pr)
	if pr.Market != "car" || len(pr.Models) != 2 {
		t.Fatalf("prices: %+v", pr)
	}
	get("/v1/app/prices?market=torget", 404, nil)

	var v AppValue
	get("/v1/app/value?plate=EV12345&km=100000", 200, &v)
	if v.Error != "" || v.ListingPrice == 0 {
		t.Fatalf("value: %+v", v)
	}
	get("/v1/app/value?plate=EV12345", 400, nil)
	get("/v1/app/value?km=1000", 400, nil)
}
