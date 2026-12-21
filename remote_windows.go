//go:build windows

package main

// The Windows program as a viewer of the home server's data: the server
// collects, this PC fetches the changed files every so often and shows them.

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"time"
)

const defaultServer = "192.168.10.12:8080"

// fetchChoices: minutes between fetches; 0 = only with "Fetch now".
var fetchChoices = []int{15, 60, 180, 720, 0}

var fetchNames = []string{"every 15 minutes", "every hour", "every 3 hours", "every 12 hours", "only when I press “Fetch now”"}

// serverClient gives up quickly when the server can't be reached, but lets a
// big file take its time over a slow line.
func serverClient(whole time.Duration) *http.Client {
	d := &net.Dialer{Timeout: 10 * time.Second}
	return &http.Client{Timeout: whole, Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           func(ctx context.Context, n, addr string) (net.Conn, error) { return d.DialContext(ctx, n, addr) },
		ResponseHeaderTimeout: 30 * time.Second,
		MaxIdleConns:          4,
		IdleConnTimeout:       90 * time.Second,
	}}
}

// useServerByDefault: the home server became the collector on 21 Dec 2026, so
// a copy that never chose gets its data from there.
func useServerByDefault(k *KDB) {
	if uiTestDir != "" || previewMode {
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.Set.Source == "" {
		k.Set.Source, k.Set.Server, k.Set.FetchMins = "server", defaultServer, 60
		k.Save()
		k.logf("The home server collects now: this PC fetches its data from %s and collects nothing itself.", defaultServer)
	}
}

func (a *App) pokeServer() {
	select {
	case a.b.serverPoke <- struct{}{}:
	default:
	}
}

// serverLoop fetches from the home server when it is due.
func (a *App) serverLoop() {
	files, small := serverClient(20*time.Minute), serverClient(20*time.Second)
	for {
		k := a.b.k
		k.mu.Lock()
		remote, server, every := k.fromServer(), k.Set.Server, k.Set.FetchMins
		r := k.Remote
		now := false
		if a.b.fetchAsked {
			now, a.b.fetchAsked = true, false
		}
		k.mu.Unlock()
		if remote {
			// what the engine is doing: often while someone looks, seldom otherwise
			look := time.Duration(15) * time.Minute
			if v, _, _ := pIsWindowVisible.Call(a.hwnd); v != 0 && (a.cur == bpCollect || a.cur == bpOverview) {
				look = 30 * time.Second
			}
			if now || time.Since(r.StatusAt) >= look {
				st, err := fetchServerStatus(small, server)
				k.mu.Lock()
				k.Remote.StatusAt = time.Now()
				if err == nil {
					k.Remote.Status = &st
				} else if k.Remote.Status != nil && time.Since(k.Remote.Last) > time.Hour {
					k.Remote.Status = nil // too old to show as "now"
				}
				k.mu.Unlock()
				k.changed()
			}
			retry := time.Duration(every) * time.Minute
			if r.Err != "" {
				retry = min(retry, 5*time.Minute) // after a failed try, again soon
			}
			due := every > 0 && time.Since(r.LastTry) >= retry
			if now || due || r.Last.IsZero() && time.Since(r.LastTry) > 5*time.Minute {
				a.fetchFromServer(files, server)
			}
		}
		select {
		case <-time.After(20 * time.Second):
		case <-a.b.serverPoke:
		}
	}
}

func (a *App) fetchFromServer(hc *http.Client, server string) {
	k := a.b.k
	k.mu.Lock()
	k.Remote.Busy, k.Remote.LastTry = true, time.Now()
	prevErr := k.Remote.Err
	k.mu.Unlock()
	k.changed()

	res, err := syncFromServer(k.Root, server, hc, nil)

	shards := map[string]bool{}
	catalog := false
	for _, p := range res.Changed {
		switch {
		case p == "catalog.json":
			catalog = true
		case strings.HasPrefix(p, "shards/"):
			name := strings.TrimPrefix(p, "shards/")
			id := name[:strings.Index(name, ".")]
			shards[id] = true
			if strings.HasSuffix(p, ".register.jsonl") {
				dropRegCache(filepath.Join(k.Root, "shards", id+".json.gz"))
			}
		}
	}
	if catalog {
		k.reloadCatalog()
	}
	k.mu.Lock()
	k.Remote.Busy = false
	if err != nil {
		k.Remote.Err = err.Error()
	} else {
		k.Remote.Err, k.Remote.Last, k.Remote.Got, k.Remote.Bytes = "", time.Now(), len(res.Changed), res.Bytes
	}
	k.mu.Unlock()
	switch {
	case err != nil && err.Error() != prevErr:
		k.logf("Could not fetch from the home server (%s): %v – showing the data fetched before.", normServer(server), err)
	case err == nil && prevErr != "":
		k.logf("The home server answers again.")
	}
	if err == nil && len(res.Changed) > 0 {
		k.logf("Fetched %d files (%s) from the home server in %s.", len(res.Changed), fileSize(res.Bytes), res.Took.Round(time.Second))
	}
	if len(shards) > 0 || catalog {
		postResult(a.hwnd, func() {
			if shards[a.b.cacheID] { // the category on screen: read the new copy
				a.b.cacheID, a.b.cacheDB = "", nil
			}
			a.svKey = ""
			a.refreshBuilderStats(true)
			a.fillTree()
		})
	}
	k.changed()
}

// fetchNow fetches straight away (the "Fetch now" button, F5).
func (a *App) fetchNow() {
	k := a.b.k
	k.mu.Lock()
	a.b.fetchAsked = true
	k.mu.Unlock()
	a.pokeServer()
}

// serverWords is the Collect page's heading and line under it.
func (a *App) serverWords() (head, line string) {
	k := a.b.k
	k.mu.Lock()
	r, server, every := k.Remote, normServer(k.Set.Server), k.Set.FetchMins
	k.mu.Unlock()
	switch {
	case r.Busy:
		head = "Fetching from the home server…"
	case r.Status == nil && r.Err != "":
		head = "The home server can't be reached"
	case r.Status != nil && r.Status.Stopping:
		head = "Home server: updating itself"
	case r.Status != nil && r.Status.Paused:
		head = "Home server: collecting is paused"
	case r.Status != nil:
		head = "Home server: " + strings.TrimSuffix(r.Status.Note, ".")
		for _, j := range r.Status.Jobs {
			if j.Job == "scan" {
				head = "Home server: scanning " + j.Cat
			}
		}
	default:
		head = "Home server"
	}
	var parts []string
	if r.Last.IsZero() {
		parts = append(parts, "Nothing fetched yet")
	} else {
		parts = append(parts, "Data fetched "+clock(r.Last))
	}
	if r.Err != "" {
		parts = append(parts, "last try "+clock(r.LastTry)+" failed: "+r.Err)
	} else if every > 0 && !r.Last.IsZero() {
		parts = append(parts, "next "+clock(r.LastTry.Add(time.Duration(every)*time.Minute)))
	}
	if r.Status != nil {
		v := r.Status.Version
		if len(v) > 7 {
			v = v[:7]
		}
		parts = append(parts, fmt.Sprintf("engine %s, %s free on the server", v, fileSize(r.Status.DiskFreeBytes)))
	}
	parts = append(parts, server)
	return head, strings.Join(parts, " · ")
}

// serverJobs fills the job rows from what the engine said.
func serverJobs(v *jobsView, st *EngineStatus) {
	v.jobs = [3]JobNow{}
	if st == nil {
		return
	}
	for _, j := range st.Jobs {
		i := map[string]int{"scan": jobScan, "details": jobDetails, "register": jobRegister}[j.Job]
		v.jobs[i] = JobNow{Cat: j.Cat, Done: j.Done, Of: j.Of, Text: j.Text}
	}
	v.paused = st.Paused || st.Stopping
	v.allowed = true
	v.backoff = st.BackoffUntil != nil && time.Now().Before(*st.BackoffUntil)
	if st.BackoffUntil != nil {
		v.backoffUntil = *st.BackoffUntil
	}
	v.callsToday, v.hasKey = st.VegvesenToday, st.VegvesenKey
	if st.PaceMs > 0 {
		v.pace = time.Duration(st.PaceMs) * time.Millisecond
	}
	v.readDetails = true
}

// setSource switches between the home server and collecting on this PC.
func (a *App) setSource(server bool) {
	k := a.b.k
	k.mu.Lock()
	was := k.fromServer()
	if server {
		k.Set.Source = "server"
		if strings.TrimSpace(k.Set.Server) == "" {
			k.Set.Server = defaultServer
		}
		if k.Set.FetchMins == 0 && !was {
			k.Set.FetchMins = 60
		}
	} else {
		k.Set.Source = "local"
	}
	k.Save()
	k.mu.Unlock()
	if server && !was {
		k.Stop() // a scan going on here stops; its checkpoint stays
		k.logf("Data source: the home server (%s). This PC collects nothing itself.", normServer(k.Set.Server))
		a.fetchNow()
	} else if !server && was {
		k.mu.Lock()
		k.Remote = RemoteNow{}
		k.mu.Unlock()
		k.logf("Data source: this PC collects itself.")
		k.Poke()
	}
	a.layout()
	a.refresh()
}

// testServer tries the address typed in Settings.
func (a *App) testServer(addr string, show func(string)) {
	show("Trying " + normServer(addr) + " …")
	safeGo("testing the server", func() {
		st, err := fetchServerStatus(serverClient(15*time.Second), addr)
		msg := ""
		if err != nil {
			msg = "No answer: " + err.Error() + "\r\nAway from home the laptop needs Tailscale switched on."
		} else {
			n := 0
			for _, c := range st.Categories {
				n += c.Active
			}
			msg = fmt.Sprintf("It answers: Markedsloggen engine %s, %s listings for sale in %d categories.", st.Version, groupDigits(fmt.Sprint(n), false), len(st.Categories))
		}
		postResult(a.hwnd, func() { show(msg) })
	})
}
