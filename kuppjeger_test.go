package main

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fakeDocs(page int, priceOf func(i int) float64, ts func(i int) int64) []map[string]any {
	var out []map[string]any
	for i := 0; i < 10; i++ {
		id := page*100 + i
		out = append(out, map[string]any{
			"id": fmt.Sprint(id), "ad_id": id, "heading": fmt.Sprintf("Volvo V70 #%d", id), "location": "Bergen",
			"canonical_url": fmt.Sprintf("https://www.finn.no/mobility/item/%d", id),
			"price":         map[string]any{"amount": priceOf(id), "currency_code": "NOK", "price_unit": "kr"},
			"year":          2014, "mileage": 190000 + i*1000, "dealer_segment": "Privat", "timestamp": ts(id),
		})
	}
	return out
}

func page(docs []map[string]any, last, total int, b64 bool) string {
	inner := map[string]any{"docs": docs, "metadata": map[string]any{"result_size": map[string]any{"match_count": total}, "paging": map[string]any{"last": last}}}
	j, _ := json.Marshal(map[string]any{"queries": []any{map[string]any{"state": map[string]any{"data": inner}}}})
	body := string(j)
	if b64 {
		body = base64.StdEncoding.EncodeToString(j)
	}
	return `<html><script type="application/json">eyJmb28iOjF9</script><script type="application/json">` + body + `</script></html>`
}

func TestTrackingFlow(t *testing.T) {
	price := map[int]float64{}
	gone := map[int]bool{}
	for i := 0; i < 2000; i++ {
		price[i] = 90000
	}
	price[105] = 55000
	ts := func(i int) int64 { return int64(1_800_000_000_000 - i*1000) }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := 1
		fmt.Sscan(r.URL.Query().Get("page"), &p)
		docs := fakeDocs(p, func(i int) float64 { return price[i] }, ts)
		var keep []map[string]any
		for _, d := range docs {
			var id int
			fmt.Sscan(d["id"].(string), &id)
			if !gone[id] {
				keep = append(keep, d)
			}
		}
		w.Write([]byte(page(keep, 2, 20, p == 1)))
	}))
	defer srv.Close()

	res, err := RunSearch(srv.URL+"/s", 5, 0)
	if err != nil || len(res.Docs) != 20 {
		t.Fatalf("fetch: %v %d", err, len(res.Docs))
	}
	st := newStore(t.TempDir())
	sr := &Search{ID: "s1", Name: "Volvo", Enabled: true}
	st.Searches = []*Search{sr}
	ev := st.applyResults(sr, res.Docs, res.TotalCount, time.Now())
	if len(ev) != 1 || ev[0].Kind != "deal" || ev[0].Listing.ID != "105" {
		t.Fatalf("expected deal 105, got %+v", ev)
	}
	if ev := st.applyResults(sr, res.Docs, res.TotalCount, time.Now()); len(ev) != 0 {
		t.Fatalf("repeat alerts: %d", len(ev))
	}
	price[203] = 80000
	gone[107] = true
	res, _ = RunSearch(srv.URL+"/s", 5, 0)
	ev = st.applyResults(sr, res.Docs, res.TotalCount, time.Now())
	if len(ev) != 1 || ev[0].Kind != "drop" || ev[0].Listing.ID != "203" {
		t.Fatalf("expected drop 203, got %+v", ev)
	}
	if l := st.Listings["s1:107"]; l == nil || l.Active || l.GoneAt.IsZero() {
		t.Fatalf("107 should be marked gone: %+v", l)
	}
	if l := st.Listings["s1:203"]; l.Typical == 0 || l.PeerCount < 18 {
		t.Fatalf("typical should include the sold listing too: %+v", l)
	}
	if d := st.visibleDeals(time.Now()); len(d) != 2 {
		t.Fatalf("visible deals %d", len(d))
	}
}

func TestNotGoneWhenBeyondPagesRead(t *testing.T) {
	st := newStore(t.TempDir())
	sr := &Search{ID: "s", Name: "x"}
	st.Searches = []*Search{sr}
	now := time.Now()
	old := Doc{ID: "1", Heading: "old", Price: 100, Timestamp: 1000}
	newer := Doc{ID: "2", Heading: "new", Price: 100, Timestamp: 5000}
	st.applyResults(sr, []Doc{newer, old}, 500, now)
	// Next time only the newest page is read; "old" is beyond it (published earlier).
	st.applyResults(sr, []Doc{newer}, 500, now)
	if !st.Listings["s:1"].Active {
		t.Fatal("listing beyond the pages read must not be marked gone")
	}
}

func TestMigrateFromBrowserVersion(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"intervalMin":30,"maxPages":3,"belowPct":20,"dropPct":5,"minSamples":6,"toast":false,"email":{"enabled":true,"host":"smtp.gmail.com","port":587,"to":"a@b.no"},"port":8765}`), 0o644)
	os.WriteFile(filepath.Join(dir, "searches.json"), []byte(`[{"id":"s1","name":"Båt","url":"https://www.finn.no/mobility/search/boat?q=snekke","enabled":true}]`), 0o644)
	st := newStore(dir)
	st.Load()
	c := st.Config
	if c.DataVersion != currentDataVersion || c.Popups || c.IntervalMin != 15 || c.BelowPct != 20 || !c.Email.Enabled || !c.Update.AutoInstall || len(st.Searches) != 1 {
		t.Fatalf("migration wrong: %+v searches %d", c, len(st.Searches))
	}
}

func TestUpdateSigning(t *testing.T) {
	kb, err := os.ReadFile("keys/kuppjeger-signing.key")
	if err != nil {
		t.Skip("no key")
	}
	lines := strings.Split(strings.TrimSpace(string(kb)), "\n")
	seed, _ := base64.StdEncoding.DecodeString(lines[len(lines)-1])
	dir := t.TempDir()
	exe := []byte("MZ fake program 9.9.9")
	good := filepath.Join(dir, "Kuppjeger-9.9.9.kjup")
	if err := BuildUpdate(good, exe, "9.9.9", "test", seed); err != nil {
		t.Fatal(err)
	}
	p, err := OpenUpdate(good)
	if err != nil || !p.Signed || p.Manifest.Version != "9.9.9" {
		t.Fatalf("good update rejected: %v %+v", err, p)
	}
	// unsigned
	BuildUpdate(filepath.Join(dir, "Kuppjeger-9.9.10.kjup"), exe, "9.9.10", "x", nil)
	// tampered exe
	b, _ := os.ReadFile(good)
	zr, _ := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, f := range zr.File {
		rc, _ := f.Open()
		var c bytes.Buffer
		c.ReadFrom(rc)
		w, _ := zw.Create(f.Name)
		if f.Name == "Kuppjeger.exe" {
			w.Write([]byte("evil"))
		} else {
			w.Write(c.Bytes())
		}
	}
	zw.Close()
	os.WriteFile(filepath.Join(dir, "Kuppjeger-9.9.11.kjup"), buf.Bytes(), 0o644)
	best, rejected := findLocalUpdates([]string{dir})
	if best == nil || best.Manifest.Version != "9.9.9" {
		t.Fatalf("expected 9.9.9 to be chosen, got %+v", best)
	}
	if len(rejected) != 2 {
		t.Fatalf("expected unsigned + tampered rejected, got %v", rejected)
	}
	t.Logf("rejected: %v", rejected)
	if compareVersions("1.10.0", "1.9.3") != 1 || compareVersions("v1.0.0", "1.0") != 0 {
		t.Fatal("version compare")
	}
}

func TestIconBuilds(t *testing.T) {
	if b := iconFile(); len(b) < 1000 {
		t.Fatal("icon too small")
	}
}

func TestOpenBuiltPackage(t *testing.T) {
	p := os.Getenv("KJ_PKG")
	if p == "" {
		t.Skip()
	}
	u, err := OpenUpdate(p)
	if err != nil || !u.Signed {
		t.Fatalf("built package not accepted: %v", err)
	}
	t.Logf("ok: %s signed=%v", u.Manifest.Version, u.Signed)
}

func TestGitHubFolderUpdate(t *testing.T) {
	kb, err := os.ReadFile("keys/kuppjeger-signing.key")
	if err != nil {
		t.Skip("no key")
	}
	lines := strings.Split(strings.TrimSpace(string(kb)), "\n")
	seed, _ := base64.StdEncoding.DecodeString(lines[len(lines)-1])
	src := t.TempDir()
	BuildUpdate(filepath.Join(src, "Kuppjeger-9.0.0.kjup"), []byte("MZ new"), "9.0.0", "n", seed)
	pkg, _ := os.ReadFile(filepath.Join(src, "Kuppjeger-9.0.0.kjup"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/kolstomaritime/Kuppjeger/HEAD/updates/latest.json":
			w.Write([]byte(`{"version":"9.0.0","file":"Kuppjeger-9.0.0.kjup"}`))
		case "/kolstomaritime/Kuppjeger/HEAD/updates/Kuppjeger-9.0.0.kjup":
			w.Write(pkg)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	old := rawBase
	rawBase = srv.URL + "/"
	defer func() { rawBase = old }()
	dir := t.TempDir()
	path, ver, err := checkGitHubFolder("kolstomaritime/Kuppjeger", dir)
	if err != nil || ver != "9.0.0" || path == "" {
		t.Fatalf("folder update: %v %s %s", err, ver, path)
	}
	best, _ := findLocalUpdates([]string{dir})
	if best == nil || !best.Signed {
		t.Fatal("downloaded update not accepted")
	}
	if _, v, err := checkGitHubFolder("someone/else", dir); err == nil || v != "" {
		t.Fatal("missing folder should be an error")
	}
	st := newStore(t.TempDir())
	if st.Config.Update.GitHubRepo != defaultRepo {
		t.Fatal("default repo not set")
	}
}
