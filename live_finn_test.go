package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode"
)

// KJ_LIVE=<out dir> go test -run TestLiveFinnShape – runs on the Windows test
// machine (which can reach FINN) and writes what FINN sends for each vehicle market.
func TestLiveFinnShape(t *testing.T) {
	out := os.Getenv("KJ_LIVE")
	if out == "" {
		t.Skip()
	}
	os.MkdirAll(out, 0o755)
	for _, m := range []string{"car", "mc", "boat", "caravan"} {
		u := "https://www.finn.no/mobility/search/" + m
		html, err := fetchPage(u)
		if err != nil {
			t.Logf("%s: %v", m, err)
			continue
		}
		var b strings.Builder
		info, err := parseSearchInfo(html)
		if err != nil {
			fmt.Fprintf(&b, "parseSearchInfo: %v\n", err)
		} else {
			fmt.Fprintf(&b, "%s: %d hits\n", m, info.Total)
			for _, f := range info.Filters {
				fmt.Fprintf(&b, "\nFILTER %q name=%q type=%s\n", f.Display, f.Name, f.Type)
				var walk func(items []FilterItem, depth int)
				walk = func(items []FilterItem, depth int) {
					for i, it := range items {
						if depth > 0 && i >= 12 {
							fmt.Fprintf(&b, "%s…\n", strings.Repeat("  ", depth+1))
							break
						}
						fmt.Fprintf(&b, "%s- %s  name=%s value=%s hits=%d\n", strings.Repeat("  ", depth+1), it.Display, it.Name, it.Value, it.Hits)
						if depth < 1 && f.Name != "make" && f.Name != "location" {
							walk(it.Items, depth+1)
						}
					}
				}
				walk(f.Items, 0)
			}
		}
		os.WriteFile(filepath.Join(out, m+"-filters.txt"), []byte(b.String()), 0o644)
		// two raw listings, every field FINN sends
		for _, blk := range scriptJSON.FindAllStringSubmatch(html, -1) {
			v := decodeBlock(blk[1])
			obj := findSearchObject(v, 0)
			if obj == nil {
				continue
			}
			if docs, ok := obj["docs"].([]any); ok && len(docs) > 1 {
				js, _ := json.MarshalIndent(docs[:2], "", "  ")
				os.WriteFile(filepath.Join(out, m+"-docs.json"), js, 0o644)
				break
			}
		}
	}
}

// KJ_LIVE=<dir> go test -run TestLiveMCSort – a real MC collection with sorting by type and new/used.
func TestLiveMCSort(t *testing.T) {
	out := os.Getenv("KJ_LIVE")
	if out == "" {
		t.Skip()
	}
	u := "https://www.finn.no/mobility/search/mc"
	start := time.Now()
	docs, total, complete, err := RunSweep(u, 700*time.Millisecond, nil, func(SweepProgress) {})
	var b strings.Builder
	fmt.Fprintf(&b, "sweep: %d of %d listings, complete %v, err %v, %s\n", len(docs), total, complete, err, time.Since(start).Round(time.Second))
	db := &MarketDB{Path: "/mobility/search/mc", Recs: map[string]*MarketRec{}}
	db.merge(docs, total, complete, time.Now(), 1)
	done := tagState{}
	start = time.Now()
	n, err := tagMarket("mc", u, db, done, 700*time.Millisecond, nil, func(s string) { fmt.Fprintf(&b, "  %s\n", s) })
	fmt.Fprintf(&b, "sorted %d, err %v, done %v, %s\n", n, err, done, time.Since(start).Round(time.Second))
	cls, sale := map[string]int{}, map[string]int{}
	for _, r := range db.Recs {
		cls[orStr(r.Cls, "(none)")]++
		sale[orStr(r.Sale, "(none)")]++
	}
	fmt.Fprintf(&b, "types %v\nnew/used %v\n", cls, sale)
	// second pass: should only read the newest page of each value
	start = time.Now()
	n, err = tagMarket("mc", u, db, done, 700*time.Millisecond, nil, func(string) {})
	fmt.Fprintf(&b, "second pass sorted %d, err %v, %s\n", n, err, time.Since(start).Round(time.Second))
	v := db.View("", "", StatFilter{Segment: "used"}, 30, time.Now())
	fmt.Fprintf(&b, "used for sale %d median %.0f, left out %v, types %d\n", v.ActiveNow, v.MedianNow, v.Excluded, len(v.Types))
	os.WriteFile(filepath.Join(out, "mc-live-sort.txt"), []byte(b.String()), 0o644)
	t.Log(b.String())
}

// KJ_LIVE=<dir> go test -run TestLiveAdPages – saves a few ad pages to learn their layout.
func TestLiveAdPages(t *testing.T) {
	out := os.Getenv("KJ_LIVE")
	if out == "" {
		t.Skip()
	}
	for _, id := range []string{"307497825", "271413928", "482065534", "482883786", "469859556"} {
		html, err := fetchPage("https://www.finn.no/mobility/item/" + id)
		if err != nil {
			t.Logf("%s: %v", id, err)
			continue
		}
		os.WriteFile(filepath.Join(out, "ad-"+id+".html"), []byte(html), 0o644)
		time.Sleep(time.Second)
	}
}

// KJ_LIVE=<dir> go test -run TestLiveDetails – reads 10 real used-MC ad pages.
func TestLiveDetails(t *testing.T) {
	out := os.Getenv("KJ_LIVE")
	if out == "" {
		t.Skip()
	}
	res, err := RunSearch("https://www.finn.no/mobility/search/mc?mc_condition=2&sort=PUBLISHED_DESC", 1, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	db := &MarketDB{Path: "/mobility/search/mc", Recs: map[string]*MarketRec{}}
	db.merge(res.Docs, res.TotalCount, false, time.Now(), 1)
	for _, r := range db.Recs {
		r.Sale = "used"
	}
	old := detailBudget["mc"]
	detailBudget["mc"] = 10
	defer func() { detailBudget["mc"] = old }()
	n, err := readDetails("mc", db, 800*time.Millisecond, nil, func(int, int) {}, func() {})
	var b strings.Builder
	fmt.Fprintf(&b, "read %d, err %v\n", n, err)
	for id, r := range db.Recs {
		if r.DetDay != 0 {
			fmt.Fprintf(&b, "%s %s: owners %d, price ex fee %.0f (total %.0f), condition report %v, plate set %v\n", id, r.Title, r.Owners, r.PriceEx, r.Price, r.CondRep, db.Plates[id] != "")
		}
	}
	os.WriteFile(filepath.Join(out, "mc-live-details.txt"), []byte(b.String()), 0o644)
}

// KJ_LIVE=<dir> go test -run TestLiveAdLabels – which facts the ad pages of
// used boats, MC and cars hold (labels, and example values; numbers that
// identify a vehicle are written only as their pattern, e.g. "AAA999").
func TestLiveAdLabels(t *testing.T) {
	out := os.Getenv("KJ_LIVE")
	if out == "" {
		t.Skip()
	}
	pattern := func(s string) string {
		var b strings.Builder
		for _, c := range s {
			switch {
			case c >= '0' && c <= '9':
				b.WriteRune('9')
			case unicode.IsLetter(c):
				b.WriteRune('A')
			default:
				b.WriteRune(c)
			}
		}
		return b.String()
	}
	var b strings.Builder
	for _, m := range []struct{ name, url string }{
		{"boat", "https://www.finn.no/mobility/search/boat?sales_form=120&sort=PUBLISHED_DESC"},
		{"mc", "https://www.finn.no/mobility/search/mc?mc_condition=2&sort=PUBLISHED_DESC"},
		{"car", "https://www.finn.no/mobility/search/car?registration_class=1&sales_form=1&sort=PUBLISHED_DESC"},
	} {
		res, err := RunSearch(m.url, 1, time.Second)
		if err != nil {
			fmt.Fprintf(&b, "%s: %v\n", m.name, err)
			continue
		}
		count := map[string]int{}
		example := map[string]string{}
		n := 0
		for _, d := range res.Docs {
			if n >= 12 {
				break
			}
			html, err := fetchPage("https://www.finn.no/mobility/item/" + d.ID)
			time.Sleep(1500 * time.Millisecond)
			if err != nil {
				continue
			}
			n++
			for k, v := range adFields(html) {
				count[k]++
				lk := strings.ToLower(k)
				if strings.Contains(lk, "regist") && strings.Contains(lk, "nummer") || strings.Contains(lk, "chassis") || strings.Contains(lk, "understell") || strings.Contains(lk, "vin") || strings.Contains(lk, "kallesignal") || strings.Contains(lk, "skrog") {
					v = pattern(v)
				}
				if len(v) > 60 {
					v = v[:60] + "…"
				}
				if example[k] == "" {
					example[k] = v
				}
			}
		}
		keys := make([]string, 0, len(count))
		for k := range count {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		fmt.Fprintf(&b, "== %s: %d ad pages\n", m.name, n)
		for _, k := range keys {
			fmt.Fprintf(&b, "%3d  %-40s %s\n", count[k], k, example[k])
		}
	}
	os.WriteFile(filepath.Join(out, "ad-labels.txt"), []byte(b.String()), 0o644)
}
