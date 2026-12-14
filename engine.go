package main

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Engine runs the automatic checks in the background. The window is told
// about changes through the hooks, which must be safe to call from any goroutine.
type Engine struct {
	st             *Store
	now            chan struct{}
	updNow         chan struct{}
	OnChange       func()
	OnEvents       func([]Event)
	OnUpdateReady  func(*UpdatePackage)
	downloadsDir   string
	lastUpdateSeen string
	KDBRoot        string // where Markedsloggen keeps its database
	NoUpdates      bool   // preview copies never update
	NoEmail        bool
}

func newEngine(st *Store, downloads string) *Engine {
	return &Engine{st: st, now: make(chan struct{}, 1), updNow: make(chan struct{}, 1), downloadsDir: downloads}
}

func (e *Engine) changed() {
	if e.OnChange != nil {
		e.OnChange()
	}
}

func (e *Engine) CheckNow() {
	select {
	case e.now <- struct{}{}:
	default:
	}
}

func (e *Engine) CheckUpdatesNow() {
	select {
	case e.updNow <- struct{}{}:
	default:
	}
}

func (e *Engine) Start() {
	safeGo("market database", e.indexLoop)
	safeGo("automatic searching", e.searchLoop)
	if !e.NoUpdates {
		safeGo("update checks", e.updateLoop)
	}
}

func (e *Engine) searchLoop() {
	st := e.st
	st.mu.Lock()
	first := time.Now().Add(15 * time.Second)
	if !st.LastCheck.IsZero() {
		if due := st.LastCheck.Add(time.Duration(st.Config.IntervalMin) * time.Minute); due.After(first) {
			first = due
		}
	}
	st.NextCheck = first
	st.mu.Unlock()
	for {
		st.mu.Lock()
		wait := time.Until(st.NextCheck)
		st.mu.Unlock()
		if wait < 0 {
			wait = 0
		}
		forced := false
		select {
		case <-time.After(wait):
		case <-e.now:
			forced = true
		}
		st.mu.Lock()
		paused := st.Config.Paused
		st.mu.Unlock()
		if !paused || forced {
			func() {
				defer func() {
					if r := recover(); r != nil {
						reportPanic("checking FINN", r)
						st.mu.Lock()
						st.Running, st.Progress = false, ""
						st.mu.Unlock()
					}
				}()
				e.checkAll()
			}()
		}
		st.mu.Lock()
		st.NextCheck = time.Now().Add(time.Duration(st.Config.IntervalMin) * time.Minute)
		st.mu.Unlock()
		e.changed()
	}
}

func (e *Engine) checkAll() {
	st := e.st
	st.mu.Lock()
	if st.Running {
		st.mu.Unlock()
		return
	}
	st.Running = true
	var list []Search
	for _, s := range st.Searches {
		if s.Enabled {
			list = append(list, *s)
		}
	}
	maxPages := st.Config.MaxPages
	st.mu.Unlock()
	e.changed()

	var all []Event
	for i, s := range list {
		st.mu.Lock()
		st.Progress = fmt.Sprintf("Checking %d of %d: %s", i+1, len(list), s.Name)
		st.mu.Unlock()
		e.changed()
		res, err := RunSearch(s.URL, maxPages, 2500*time.Millisecond)
		now := time.Now()
		st.mu.Lock()
		cur := st.findSearch(s.ID)
		if cur == nil {
			st.mu.Unlock()
			continue
		}
		cur.LastRun = now
		if err != nil {
			cur.LastError = err.Error()
			st.mu.Unlock()
			st.logf("%s: %v", s.Name, err)
		} else {
			cur.LastError = ""
			cur.LastCount, cur.LastTotal = len(res.Docs), res.TotalCount
			var ev []Event
			func() {
				defer func() {
					if r := recover(); r != nil {
						reportPanic("judging listings for "+s.Name, r)
					}
				}()
				ev = st.applyResults(cur, res.Docs, res.TotalCount, now)
			}()
			all = append(all, ev...)
			st.Save()
			st.mu.Unlock()
			st.logf("%s: read %d of %d listings, %d new %s", s.Name, len(res.Docs), res.TotalCount, len(ev), plural(len(ev), "find", "finds"))
		}
		e.changed()
		if i < len(list)-1 {
			time.Sleep(3 * time.Second)
		}
	}
	st.mu.Lock()
	st.Running = false
	st.Progress = ""
	st.LastCheck = time.Now()
	cfg := st.Config
	st.Save()
	st.mu.Unlock()
	if len(all) > 0 {
		if e.OnEvents != nil {
			e.OnEvents(all)
		}
		if cfg.Email.Enabled && !e.NoEmail {
			subj := fmt.Sprintf("Kuppjeger: %d new %s on FINN", len(all), plural(len(all), "find", "finds"))
			if len(all) == 1 {
				subj, _ = eventLine(all[0])
			}
			if err := sendEmail(cfg.Email, subj, emailHTML(all)); err != nil {
				st.logf("Email failed: %v", err)
			} else {
				st.logf("Email sent with %d %s", len(all), plural(len(all), "find", "finds"))
			}
		}
	}
	e.changed()
}

func (e *Engine) updatesDir() string {
	d := filepath.Join(e.st.dir, "updates")
	os.MkdirAll(d, 0o755)
	return d
}

// StartUpdates runs only the update checks (used by Markedsloggen).
func (e *Engine) StartUpdates() {
	if !e.NoUpdates {
		safeGo("update checks", e.updateLoop)
	}
}

func (e *Engine) updateLoop() {
	time.Sleep(10 * time.Second)
	logged := map[string]bool{}
	for {
		e.st.mu.Lock()
		uc := e.st.Config.Update
		e.st.mu.Unlock()

		// GitHub: at most once an hour (or when asked).
		if uc.GitHubRepo != "" && time.Since(uc.LastGitHub) > time.Hour {
			path, tag, err := checkGitHub(uc.GitHubRepo, e.updatesDir())
			e.st.mu.Lock()
			e.st.Config.Update.LastGitHub = time.Now()
			e.st.Save()
			e.st.mu.Unlock()
			if err != nil {
				e.st.logf("Update check (GitHub %s): %v", uc.GitHubRepo, err)
			} else if path != "" {
				e.st.logf("Downloaded update %s from GitHub", tag)
			}
		}
		dirs := []string{e.updatesDir()}
		if uc.WatchDownload && e.downloadsDir != "" {
			dirs = append(dirs, e.downloadsDir)
		}
		pkg, rejected := findLocalUpdates(dirs)
		for _, r := range rejected {
			if !logged[r] {
				logged[r] = true
				e.st.logf("Ignored update file %s", r)
			}
		}
		if pkg != nil && pkg.Path != e.lastUpdateSeen {
			e.lastUpdateSeen = pkg.Path
			e.st.logf("Found update %s (%s)", pkg.Manifest.Version, filepath.Base(pkg.Path))
			if e.OnUpdateReady != nil {
				e.OnUpdateReady(pkg)
			}
		}
		select {
		case <-time.After(2 * time.Minute):
		case <-e.updNow:
			e.st.mu.Lock()
			e.st.Config.Update.LastGitHub = time.Time{}
			e.st.mu.Unlock()
			e.lastUpdateSeen = ""
		}
	}
}

// indexLoop keeps the vehicle price index up to date with Markedsloggen's database.
func (e *Engine) indexLoop() {
	stamp := ""
	for {
		if e.KDBRoot != "" {
			if now := vehicleIndexStamp(e.KDBRoot); now != stamp {
				stamp = now
				if n := LoadVehicleIndex(e.KDBRoot); n > 0 {
					e.st.logf("Using the market database for typical prices (%d vehicles)", n)
				}
			}
		}
		time.Sleep(time.Hour)
	}
}
