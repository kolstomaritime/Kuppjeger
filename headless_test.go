package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// slowFinn is a fake FINN with n car listings (50 a page) that answers each
// page after delay, so a scan can be stopped in the middle.
func slowFinn(n int, delay time.Duration, pages *atomic.Int64) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(delay)
		page := 1
		fmt.Sscan(r.URL.Query().Get("page"), &page)
		var docs []any
		if strings.HasPrefix(r.URL.Path, "/mobility/search/car") {
			pages.Add(1)
			for i := (page - 1) * 50; i < page*50 && i < n; i++ {
				docs = append(docs, map[string]any{"id": fmt.Sprint(100000 + i), "heading": "Volvo V70", "make": "Volvo", "model": "V70",
					"year": 2010 + i%8, "mileage": 100000 + i*100, "price": map[string]any{"amount": 90000 + i*10, "price_unit": "kr"}})
			}
		}
		match := 0
		if strings.HasPrefix(r.URL.Path, "/mobility/search/car") {
			match = n
		}
		if docs == nil {
			docs = []any{}
		}
		obj := map[string]any{"docs": docs, "filters": []any{}, "metadata": map[string]any{"result_size": map[string]any{"match_count": match}, "paging": map[string]any{"last": (match + 49) / 50}}}
		j, _ := json.Marshal(map[string]any{"queries": []any{map[string]any{"state": map[string]any{"data": obj}}}})
		w.Write([]byte(`<script type="application/json">` + base64.StdEncoding.EncodeToString(j) + `</script>`))
	}))
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func openTestEngine(t *testing.T, root string, out *syncBuf) *Headless {
	t.Helper()
	h, err := newHeadless(root, "", out)
	if err != nil {
		t.Fatal(err)
	}
	h.k.mu.Lock()
	h.k.Set.PaceMs = 20
	h.k.Set.ReadDetails = false
	h.k.Set.Off["mc"], h.k.Set.Off["boat"] = true, true
	h.k.mu.Unlock()
	return h
}

func waitFor(t *testing.T, what string, limit time.Duration, ok func() bool) {
	t.Helper()
	end := time.Now().Add(limit)
	for time.Now().Before(end) {
		if ok() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// The update cycle: the engine is stopped in the middle of a scan (SIGTERM
// from an update), keeps what it read, and the new version carries on and
// finishes the scan.
func TestHeadlessStopsAndResumes(t *testing.T) {
	var pages atomic.Int64
	srv := slowFinn(1000, 30*time.Millisecond, &pages) // 20 pages
	defer srv.Close()
	old := finnBase
	finnBase = srv.URL
	defer func() { finnBase = old }()
	root := t.TempDir()

	// version 1 runs and is stopped mid-scan
	out1 := &syncBuf{}
	h1 := openTestEngine(t, root, out1)
	h1.Start()
	waitFor(t, "the scan to be under way", 10*time.Second, func() bool {
		h1.k.mu.Lock()
		defer h1.k.mu.Unlock()
		return h1.k.Running == "car" && h1.k.Progress.Pages >= 4
	})
	t0 := time.Now()
	if !h1.Shutdown(10 * time.Second) {
		t.Fatalf("did not stop in time\n%s", out1)
	}
	if d := time.Since(t0); d > 5*time.Second {
		t.Fatalf("stopping took %v", d)
	}
	if _, err := os.Stat(h1.k.partialPath("car")); err != nil {
		t.Fatalf("no checkpoint after stopping mid-scan: %v\n%s", err, out1)
	}
	if !strings.Contains(out1.String(), "Collection stopped and saved") {
		t.Fatalf("log:\n%s", out1)
	}
	// nothing new starts after the stop
	before := pages.Load()
	time.Sleep(500 * time.Millisecond)
	if pages.Load() > before+1 {
		t.Fatalf("version 1 kept collecting after Shutdown (%d → %d pages)", before, pages.Load())
	}

	// version 2 starts on the same data and finishes the scan
	out2 := &syncBuf{}
	h2 := openTestEngine(t, root, out2)
	h2.Start()
	waitFor(t, "the scan to finish", 20*time.Second, func() bool {
		h2.k.mu.Lock()
		defer h2.k.mu.Unlock()
		s := h2.k.shardByID("car")
		return s != nil && !s.LastSweep.IsZero()
	})
	if !strings.Contains(out2.String(), "carrying on from where it stopped") {
		t.Fatalf("version 2 did not carry on from the checkpoint:\n%s", out2)
	}
	st := h2.Status()
	var car *ShardRow
	for i := range st.Categories {
		if st.Categories[i].ID == "car" {
			car = &st.Categories[i]
		}
	}
	if car == nil || car.Active != 1000 || !car.Complete {
		t.Fatalf("car after resume: %+v", car)
	}
	if _, err := os.Stat(h2.k.partialPath("car")); err == nil {
		t.Fatal("checkpoint left behind after a whole scan")
	}
	h2.Shutdown(5 * time.Second)
}

func TestHeadlessWeb(t *testing.T) {
	var pages atomic.Int64
	srv := slowFinn(60, 0, &pages)
	defer srv.Close()
	old := finnBase
	finnBase = srv.URL
	defer func() { finnBase = old }()

	engineVersion = "test123"
	defer func() { engineVersion = "dev" }()
	h, err := newHeadless(t.TempDir(), "secret-key", &syncBuf{})
	if err != nil {
		t.Fatal(err)
	}
	web := httptest.NewServer(h.Handler())
	defer web.Close()

	resp, err := http.Get(web.URL + "/health")
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	b.ReadFrom(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || strings.TrimSpace(b.String()) != "ok test123" {
		t.Fatalf("/health: %d %q", resp.StatusCode, b.String())
	}
	if code := healthCheck(strings.TrimPrefix(web.URL, "http://")); code != 0 {
		t.Fatal("healthCheck failed")
	}

	resp, err = http.Get(web.URL + "/v1/status")
	if err != nil {
		t.Fatal(err)
	}
	b.Reset()
	b.ReadFrom(resp.Body)
	resp.Body.Close()
	if strings.Contains(b.String(), "secret-key") {
		t.Fatal("the Statens vegvesen key must never be shown")
	}
	var st EngineStatus
	if err := json.Unmarshal(b.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.Version != "test123" || !st.VegvesenKey || st.PaceMs != 2000 {
		t.Fatalf("status: %+v", st)
	}
}

func TestHeadlessCategories(t *testing.T) {
	root := t.TempDir()
	out := &syncBuf{}
	h, err := newHeadless(root, "", out)
	if err != nil {
		t.Fatal(err)
	}
	h.k.mu.Lock()
	h.k.Cat.Shards = []*Shard{{ID: "car", Market: "car"}, {ID: "mc", Market: "mc"}, {ID: "boat", Market: "boat"}}
	h.k.Set.Off["boat"] = true // as in the settings brought over from the laptop
	h.k.mu.Unlock()

	h.setCategories("car, MC,boat,torget")
	h.k.mu.Lock()
	off := map[string]bool{"car": h.k.Set.Off["car"], "mc": h.k.Set.Off["mc"], "boat": h.k.Set.Off["boat"]}
	h.k.mu.Unlock()
	if off["car"] || off["mc"] || off["boat"] {
		t.Fatalf("all three should be on: %v", off)
	}
	if !strings.Contains(out.String(), "Categories on: car, mc, boat") || !strings.Contains(out.String(), "ignored): torget") {
		t.Fatalf("log:\n%s", out)
	}

	h.setCategories("car")
	h.k.mu.Lock()
	mcOff, boatOff := h.k.Set.Off["mc"], h.k.Set.Off["boat"]
	h.k.mu.Unlock()
	if !mcOff || !boatOff {
		t.Fatal("mc and boat should be off when only car is listed")
	}
	// it is kept: a restart without the setting keeps what was set
	h2, err := newHeadless(root, "", &syncBuf{})
	if err != nil {
		t.Fatal(err)
	}
	if !h2.k.Set.Off["boat"] || h2.k.Set.Off["car"] {
		t.Fatalf("not saved: %v", h2.k.Set.Off)
	}
}
