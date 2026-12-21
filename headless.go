package main

// The headless engine: Markedsloggen's collector without windows, for the
// home server (Linux, in Docker). It runs the same code as the Data Builder –
// FINN scans, ad pages, Statens vegvesen lookups – into the same database
// format (see kdb.go), and answers on a small web port:
//
//   /health     200 "ok <version>" while the engine runs (Docker's health check)
//   /v1/status  JSON: what it is doing, every category, recent log lines
//
// Kuppjeger (searches, alerts, e-mail) is deliberately not part of it.
//
// Updates are done from outside (deploy/engine/update.sh): Docker sends
// SIGTERM, Shutdown stops collecting at a safe point (an unfinished scan is
// kept as a checkpoint and carried on by the new version), then the new
// version starts.

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// engineVersion is set at build time: -ldflags "-X main.engineVersion=<git commit>"
var engineVersion = "dev"

type Headless struct {
	k       *KDB
	started time.Time
	version string

	logMu   sync.Mutex
	recent  []string // the last log lines, newest last
	logFile string
	out     io.Writer

	stopping bool
	cache    shardCache // categories loaded for the app API
}

const headlessRecentLines = 200

// newHeadless opens (or creates) the database in root. A Statens vegvesen key
// given here (from the server's environment) replaces the stored one.
func newHeadless(root, vegvesenKey string, out io.Writer) (*Headless, error) {
	h := &Headless{started: time.Now(), version: engineVersion, out: out, logFile: filepath.Join(root, "engine-log.txt")}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, err
	}
	k, err := OpenKDB(root, h.logf)
	if err != nil {
		return nil, err
	}
	h.k = k
	if key := strings.TrimSpace(vegvesenKey); key != "" {
		k.mu.Lock()
		k.Set.VegvesenKey = key
		k.mu.Unlock()
	}
	return h, nil
}

// logf writes a time-stamped line to the output, the log file and the
// in-memory list shown in /v1/status.
func (h *Headless) logf(format string, a ...any) {
	line := time.Now().Format("2006-01-02 15:04:05") + "  " + fmt.Sprintf(format, a...)
	h.logMu.Lock()
	defer h.logMu.Unlock()
	h.recent = append(h.recent, line)
	if len(h.recent) > headlessRecentLines {
		h.recent = h.recent[len(h.recent)-headlessRecentLines:]
	}
	if h.out != nil {
		fmt.Fprintln(h.out, line)
	}
	if h.logFile != "" {
		if st, err := os.Stat(h.logFile); err == nil && st.Size() > 5<<20 { // keep one old file of 5 MB
			os.Remove(h.logFile + ".1")
			os.Rename(h.logFile, h.logFile+".1")
		}
		if f, err := os.OpenFile(h.logFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
			fmt.Fprintln(f, line)
			f.Close()
		}
	}
}

func (h *Headless) recentLog(n int) []string {
	h.logMu.Lock()
	defer h.logMu.Unlock()
	if n > len(h.recent) {
		n = len(h.recent)
	}
	return append([]string(nil), h.recent[len(h.recent)-n:]...)
}

func (h *Headless) setPaused(p bool) {
	h.k.mu.Lock()
	h.k.Set.Paused = p
	h.k.Save()
	h.k.mu.Unlock()
}

// setCategories turns on exactly the categories listed (FINN category ids
// such as "car,mc,boat") and every other one off. From
// MARKEDSLOGGEN_CATEGORIES in engine.env, applied at every start.
func (h *Headless) setCategories(list string) {
	want := map[string]bool{}
	for _, f := range strings.FieldsFunc(list, func(r rune) bool { return r == ',' || r == ' ' || r == ';' }) {
		want[strings.ToLower(f)] = true
	}
	if len(want) == 0 {
		return
	}
	k := h.k
	k.mu.Lock()
	var on, unknown []string
	known := map[string]bool{}
	for _, s := range k.Cat.Shards {
		if s.hidden() {
			continue
		}
		known[s.ID] = true
		k.Set.Off[s.ID] = !want[s.ID]
		if want[s.ID] {
			on = append(on, s.ID)
		}
	}
	for id := range want {
		if !known[id] {
			unknown = append(unknown, id)
		}
	}
	k.Save()
	k.mu.Unlock()
	sort.Strings(unknown)
	h.logf("Categories on: %s", strings.Join(on, ", "))
	if len(unknown) > 0 {
		h.logf("Not FINN categories here (ignored): %s", strings.Join(unknown, ", "))
	}
}

// Start begins collecting: FINN scans and ad pages in one loop, register
// lookups in another (as in the Data Builder).
func (h *Headless) Start() {
	h.k.mu.Lock()
	key := h.k.Set.VegvesenKey != ""
	paused := h.k.Set.Paused
	h.k.mu.Unlock()
	h.logf("Markedsloggen engine %s started (data in %s; Statens vegvesen key: %v; paused: %v)", h.version, h.k.Root, key, paused)
	go h.k.Loop()
	go h.k.RegisterLoop()
	go h.OpenDataLoop()
}

// Shutdown stops collecting at a safe point and saves. It returns true when
// everything stopped within the time given. Called on SIGTERM – which is how
// an update (or a server shutdown) begins.
func (h *Headless) Shutdown(timeout time.Duration) bool {
	k := h.k
	k.mu.Lock()
	k.Hold = true // the loops start nothing new
	h.stopping = true
	k.mu.Unlock()
	h.logf("Stopping collection (update or shutdown)…")
	deadline := time.Now().Add(timeout)
	quiet := 0
	ok := false
	for time.Now().Before(deadline) {
		k.Stop() // again each round: a scan that began just as we stopped is stopped too
		k.mu.Lock()
		busy := k.Running != "" || k.Jobs[jobRegister].Cat != ""
		k.mu.Unlock()
		if busy {
			quiet = 0
		} else if quiet++; quiet >= 3 {
			ok = true
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	k.mu.Lock()
	k.Save()
	k.mu.Unlock()
	vegvesenSaveCount()
	if ok {
		h.logf("Collection stopped and saved – an unfinished scan carries on after the restart.")
	} else {
		h.logf("Collection did not stop within %v – stopping anyway (files are written safely; an unfinished scan carries on).", timeout)
	}
	return ok
}

// EngineStatus is what /v1/status answers.
type EngineStatus struct {
	Version       string        `json:"version"`
	Started       time.Time     `json:"started"`
	UptimeSec     int64         `json:"uptimeSec"`
	Stopping      bool          `json:"stopping"`
	Paused        bool          `json:"paused"`
	Note          string        `json:"note"`
	Running       string        `json:"running"`
	Progress      SweepProgress `json:"progress"`
	Jobs          []EngineJob   `json:"jobs"`
	BackoffUntil  *time.Time    `json:"backoffUntil,omitempty"`
	VegvesenKey   bool          `json:"vegvesenKey"` // whether a key is set (never the key)
	VegvesenToday int           `json:"vegvesenCallsToday"`
	PaceMs        int           `json:"paceMs"`
	Categories    []ShardRow    `json:"categories"`
	DataBytes     int64         `json:"dataBytes"`
	DiskFreeBytes int64         `json:"diskFreeBytes"`
	OpenData      OpenDataInfo  `json:"openData"`
	RecentLog     []string      `json:"recentLog"`
}

type EngineJob struct {
	Job  string `json:"job"`
	Cat  string `json:"category"`
	Done int    `json:"done"`
	Of   int    `json:"of"`
	Text string `json:"text,omitempty"`
}

func (h *Headless) Status() EngineStatus {
	k := h.k
	k.mu.Lock()
	s := EngineStatus{
		Version: h.version, Started: h.started, UptimeSec: int64(time.Since(h.started).Seconds()),
		Stopping: h.stopping, Paused: k.Set.Paused, Note: k.Note, Running: k.Running, Progress: k.Progress,
		VegvesenKey: strings.TrimSpace(k.Set.VegvesenKey) != "", PaceMs: k.Set.PaceMs,
	}
	if k.backoff.After(time.Now()) {
		b := k.backoff
		s.BackoffUntil = &b
	}
	names := [3]string{"scan", "details", "register"}
	for i, j := range k.Jobs {
		if j.Cat != "" {
			s.Jobs = append(s.Jobs, EngineJob{Job: names[i], Cat: j.Cat, Done: j.Done, Of: j.Of, Text: j.Text})
		}
	}
	k.mu.Unlock()
	s.VegvesenToday = VegvesenCallsToday()
	s.Categories = k.Rows()
	s.DataBytes = k.TotalBytes()
	s.DiskFreeBytes = diskFree(k.Root)
	s.OpenData = openDataInfo(loadOpenStats(k.Root))
	s.RecentLog = h.recentLog(50)
	return s
}

// Handler serves /health and /v1/status.
func (h *Headless) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprintf(w, "ok %s\n", h.version)
	})
	mux.HandleFunc("/v1/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		enc.Encode(h.Status())
	})
	h.appRoutes(mux)
	remoteFileRoutes(mux, h.k.Root, h.version) // the Windows program's copy of the data
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprintf(w, "Markedsloggen engine %s\n\n/health          is it running\n/v1/status       what it is doing (JSON)\n/v1/app/status   for the phone app\n/v1/app/prices   ?market=car&n=8\n/v1/app/value    ?plate=AB12345&km=100000\n/v1/files        the data files the Windows program copies\n", h.version)
	})
	return mux
}

// healthCheck asks a running engine whether it is well; used by Docker's
// health check (the image has no shell or curl). Returns the exit code.
func healthCheck(addr string) int {
	if strings.HasPrefix(addr, ":") {
		addr = "127.0.0.1" + addr
	}
	c := &http.Client{Timeout: 5 * time.Second}
	resp, err := c.Get("http://" + addr + "/health")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	fmt.Print(string(b))
	if resp.StatusCode != 200 {
		return 1
	}
	return 0
}
