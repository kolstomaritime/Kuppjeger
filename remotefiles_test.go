package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestServerFileShare(t *testing.T) {
	srvRoot, pcRoot := t.TempDir(), t.TempDir()
	put := func(root, p, s string) {
		f := filepath.Join(root, filepath.FromSlash(p))
		os.MkdirAll(filepath.Dir(f), 0o755)
		if err := os.WriteFile(f, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put(srvRoot, "catalog.json", `{"shards":[]}`)
	put(srvRoot, "builder.json", `{"vegvesenKey":"SECRET"}`)
	put(srvRoot, "engine-log.txt", "log")
	put(srvRoot, "shards/car.json.gz", "CARS-1")
	put(srvRoot, "shards/car.plates.json", `{}`)
	put(srvRoot, "shards/car.register.jsonl", "{\"p\":\"AB1\"}\n")
	put(srvRoot, "shards/car.partial.json.gz", "half a pass")
	put(srvRoot, "summary/car.json", `[]`)
	// the PC's own settings must survive
	put(pcRoot, "builder.json", `{"dashboards":[{"name":"mine"}]}`)

	mux := http.NewServeMux()
	remoteFileRoutes(mux, srvRoot, "test-1")
	srv := httptest.NewServer(mux)
	defer srv.Close()
	hc := &http.Client{Timeout: 10 * time.Second}

	// nothing secret or unfinished can be fetched
	for _, p := range []string{"builder.json", "engine-log.txt", "shards/car.partial.json.gz", "../builder.json", "shards/../builder.json", "%2e%2e/builder.json"} {
		resp, err := hc.Get(srv.URL + "/v1/files/" + p)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode == 200 {
			t.Fatalf("%s was shared", p)
		}
	}

	res, err := syncFromServer(pcRoot, srv.URL, hc, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Changed) != 5 || res.Version != "test-1" {
		t.Fatalf("first fetch: %+v", res)
	}
	read := func(p string) string {
		b, _ := os.ReadFile(filepath.Join(pcRoot, filepath.FromSlash(p)))
		return string(b)
	}
	if read("shards/car.json.gz") != "CARS-1" || read("builder.json") != `{"dashboards":[{"name":"mine"}]}` {
		t.Fatalf("copy wrong: %q / settings %q", read("shards/car.json.gz"), read("builder.json"))
	}
	if _, err := os.Stat(filepath.Join(pcRoot, "shards", "car.partial.json.gz")); err == nil {
		t.Fatal("an unfinished pass was copied")
	}

	// nothing changed: nothing fetched
	if res, err = syncFromServer(pcRoot, srv.URL, hc, nil); err != nil || len(res.Changed) != 0 {
		t.Fatalf("second fetch: %+v %v", res, err)
	}

	// the register file grows, the shard is rewritten
	f, _ := os.OpenFile(filepath.Join(srvRoot, "shards", "car.register.jsonl"), os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString("{\"p\":\"CD2\"}\n")
	f.Close()
	time.Sleep(20 * time.Millisecond)
	put(srvRoot, "shards/car.json.gz", "CARS-2-longer")
	res, err = syncFromServer(pcRoot, srv.URL, hc, nil)
	if err != nil || len(res.Changed) != 2 {
		t.Fatalf("third fetch: %+v %v", res, err)
	}
	if got := read("shards/car.register.jsonl"); got != "{\"p\":\"AB1\"}\n{\"p\":\"CD2\"}\n" {
		t.Fatalf("register file: %q", got)
	}
	if res.Bytes != int64(len("{\"p\":\"CD2\"}\n")+len("CARS-2-longer")) {
		t.Fatalf("the register file should come as its new end only: %d bytes", res.Bytes)
	}
	if read("shards/car.json.gz") != "CARS-2-longer" {
		t.Fatal("shard not replaced")
	}

	// the server can't be reached: an error, and the copy is kept
	srv.Close()
	if _, err := syncFromServer(pcRoot, srv.URL, hc, nil); err == nil {
		t.Fatal("no error with the server gone")
	}
	if read("shards/car.json.gz") != "CARS-2-longer" {
		t.Fatal("the copy was lost")
	}
}

func TestNormServer(t *testing.T) {
	for in, want := range map[string]string{
		"192.168.10.12":              "http://192.168.10.12:8080",
		"http://192.168.10.12:8080/": "http://192.168.10.12:8080",
		" server.home.arpa ":         "http://server.home.arpa:8080",
		"https://x.ts.net":           "https://x.ts.net",
		"":                           "",
	} {
		if got := normServer(in); got != want {
			t.Errorf("%q → %q, want %q", in, got, want)
		}
	}
}

// The engine's own web port shares the data but never the key.
func TestEngineSharesNoKey(t *testing.T) {
	dir := t.TempDir()
	h, err := newHeadless(dir, "THE-KEY", io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	h.k.mu.Lock()
	h.k.Save() // builder.json now holds the key
	h.k.mu.Unlock()
	srv := httptest.NewServer(h.Handler())
	defer srv.Close()
	for _, p := range []string{"/v1/files", "/v1/files/builder.json", "/v1/files/catalog.json"} {
		resp, err := http.Get(srv.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if strings.Contains(string(b), "THE-KEY") {
			t.Fatalf("%s gave away the key", p)
		}
		if p == "/v1/files/builder.json" && resp.StatusCode != 404 {
			t.Fatalf("builder.json: %d", resp.StatusCode)
		}
		if p == "/v1/files" && (resp.StatusCode != 200 || !strings.Contains(string(b), "catalog.json")) {
			t.Fatalf("file list: %d %s", resp.StatusCode, b)
		}
	}
}
