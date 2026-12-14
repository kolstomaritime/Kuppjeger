package main

import (
	"fmt"
	"os"
	"testing"
	"time"
)

func TestModelFamilies(t *testing.T) {
	cases := map[string]string{
		"CB 125 R": "cb125", "CB125R": "cb125", "CB 125F": "cb125", "MT-09 SP": "mt09", "MT-09 Y-AMT": "mt09",
		"Ténéré 700 World Raid": "tenere700", "Tenere 700": "tenere700", "NC 750X": "nc750", "NC750X": "nc750",
		"GL 1800 Goldwing": "gl1800", "GL1800 Goldwing": "gl1800", "FLHXS Street Glide Special": "streetglide",
		"FLHX Street Glide": "streetglide", "XL 883N Iron": "xl883", "SOFTAIL DEUCE": "softaildeuce",
		"VRSCAW V-Rod *** MEGET PEN ***": "vrod", "125 Duke": "125duke", "125 SX": "125sx", "1290 Super Duke R": "1290superduke",
		"MT-07 - 73 HK - ARROW EKSOS": "mt07", "Tracer 9 *** SERVICE/GARANTI ***": "tracer9", "FXSTB / I Softail Night Train": "softailnight",
		"Golf 1.6 TDI": "golf", "V70": "v70", "XC 90": "xc90", "XC90": "xc90", "Model 3": "model3",
	}
	for raw, want := range cases {
		if got := modelOf("", raw).Family; got != want {
			t.Errorf("%q: family %q, want %q", raw, got, want)
		}
	}
	if modelOf("", "CB 125 R").Variant != modelOf("", "CB125R").Variant {
		t.Error("spellings of the same variant differ")
	}
	p := os.Getenv("KJ_SHARD")
	if p == "" {
		return
	}
	db, err := loadMarketDBFile(p)
	if err != nil {
		t.Fatal(err)
	}
	byMake := map[string]map[string]int{}
	for _, r := range db.Recs {
		k := makeKey(r.Make)
		if byMake[k] == nil {
			byMake[k] = map[string]int{}
		}
		byMake[k][r.Model]++
	}
	for _, mk := range []string{"harleydavidson", "yamaha", "honda", "bmw", "ktm"} {
		raw := byMake[mk]
		gs := groupModels(mk, raw)
		fmt.Printf("\n== %s: %d spellings → %d families\n", mk, len(raw), len(gs))
		for i, g := range gs {
			if i >= 14 {
				break
			}
			fmt.Printf("  %-26s %3d", g.Name, g.Count)
			for j, v := range g.Variants {
				if j >= 5 {
					fmt.Print(" …")
					break
				}
				fmt.Printf(" | %s (%d)", v.Name, v.Count)
			}
			fmt.Println()
		}
	}
}

func TestViewGroupsModels(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	db := &MarketDB{Path: "/mobility/search/car", Recs: map[string]*MarketRec{}}
	names := []struct{ mk, md string }{{"Volvo", "XC60"}, {"VOLVO", "XC 60 D4 *** NY SERVICE ***"}, {"Volvo", "XC60 - Kampanje!"},
		{"Volvo", "V70"}, {"Volvo", "V70 2.4 D5"}, {"Volkswagen", "Golf"}, {"Volkswagen", "Golf GTI"}}
	var docs []Doc
	for i := 0; i < 70; i++ {
		n := names[i%len(names)]
		docs = append(docs, Doc{ID: fmt.Sprint(1000 + i), Make: n.mk, Model: n.md, Price: 100000, Year: 2015, Mileage: 100000})
	}
	db.merge(docs, len(docs), true, now, 60)
	v := db.View("", "", StatFilter{Segment: "all", KeepDuplicates: true}, 30, now)
	if len(v.Makes) != 2 || v.Makes[0].Key != "volvo" || v.Makes[0].Count != 50 || v.Makes[0].Name != "Volvo" {
		t.Fatalf("makes: %+v", v.Makes)
	}
	v = db.View("volvo", "", StatFilter{Segment: "all", KeepDuplicates: true}, 30, now)
	got := map[string]int{}
	for _, g := range v.Models {
		got[g.Key] = g.Count
	}
	if got["f:xc60"] != 30 || got["f:v70"] != 20 || got["v:xc60|d4"] != 10 || got["v:xc60|"] != 20 {
		t.Fatalf("models: %+v", v.Models)
	}
	if v = db.View("volvo", "f:xc60", StatFilter{Segment: "all", KeepDuplicates: true}, 30, now); v.ActiveNow != 30 || v.ModelName != "XC60" {
		t.Fatalf("xc60 family: %d %q", v.ActiveNow, v.ModelName)
	}
	if v = db.View("volkswagen", "f:golf", StatFilter{Segment: "all", KeepDuplicates: true}, 30, now); v.ActiveNow != 20 {
		t.Fatalf("Golf GTI should be under Golf: %d", v.ActiveNow)
	}
}
