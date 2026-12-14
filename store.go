package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// currentDataVersion is bumped whenever the saved file format changes.
// migrate() upgrades older files so every later version keeps all data.
const currentDataVersion = 3

// defaultRepo is where updates are published.
const defaultRepo = "kolstomaritime/Kuppjeger"

type EmailConfig struct {
	Enabled bool   `json:"enabled"`
	Host    string `json:"host"`
	Port    int    `json:"port"`
	User    string `json:"user"`
	Pass    string `json:"pass"`
	From    string `json:"from"`
	To      string `json:"to"`
}

type UpdateConfig struct {
	AutoInstall   bool      `json:"autoInstall"`   // install verified updates without asking
	WatchDownload bool      `json:"watchDownload"` // look for update files in Downloads
	GitHubRepo    string    `json:"githubRepo"`    // "owner/name"; empty = off
	LastGitHub    time.Time `json:"lastGitHub"`
}

// Appearance holds the look of the window.
type Appearance struct {
	Theme     string `json:"theme"`     // "system", "light" or "dark"
	Accent    uint32 `json:"accent"`    // COLORREF (0x00BBGGRR); 0 = default blue
	DealColor uint32 `json:"dealColor"` // row colours; 0 = default for the theme
	DropColor uint32 `json:"dropColor"`
	WarnColor uint32 `json:"warnColor"`
	TextSize  int    `json:"textSize"` // percent, 90–150
	Density   string `json:"density"`  // "compact", "normal" or "roomy"
	Grid      bool   `json:"grid"`
	StartTab  int    `json:"startTab"`
	// Hidden columns and widths per list, keyed "list:column title".
	Hidden map[string]bool `json:"hidden"`
	Widths map[string]int  `json:"widths"`
}

type Config struct {
	DataVersion int          `json:"dataVersion"`
	IntervalMin int          `json:"intervalMin"`
	MaxPages    int          `json:"maxPages"`
	BelowPct    float64      `json:"belowPct"`
	DropPct     float64      `json:"dropPct"`
	MinSamples  int          `json:"minSamples"`
	Popups      bool         `json:"popups"`
	Email       EmailConfig  `json:"email"`
	Update      UpdateConfig `json:"update"`
	Paused      bool         `json:"paused"`
	Look        Appearance   `json:"appearance"`
}

func defaultConfig() Config {
	return Config{DataVersion: currentDataVersion, IntervalMin: 15, MaxPages: 3, BelowPct: 25, DropPct: 5, MinSamples: 6,
		Popups: true, Email: EmailConfig{Host: "smtp.gmail.com", Port: 587},
		Update: UpdateConfig{AutoInstall: true, WatchDownload: true, GitHubRepo: defaultRepo},
		Look:   Appearance{Theme: "system", TextSize: 100, Density: "normal"}}
}

type Search struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	URL       string    `json:"url"`
	Enabled   bool      `json:"enabled"`
	BelowPct  float64   `json:"belowPct"`
	MinPrice  float64   `json:"minPrice"`
	MaxPrice  float64   `json:"maxPrice"`
	Created   time.Time `json:"created"`
	LastRun   time.Time `json:"lastRun"`
	LastCount int       `json:"lastCount"`
	LastTotal int       `json:"lastTotal"`
	LastError string    `json:"lastError"`
	Median    float64   `json:"median"`
}

type PricePoint struct {
	T time.Time `json:"t"`
	P float64   `json:"p"`
}

type Listing struct {
	Key        string       `json:"key"`
	ID         string       `json:"id"`
	SearchID   string       `json:"searchId"`
	Title      string       `json:"title"`
	URL        string       `json:"url"`
	Image      string       `json:"image"`
	Location   string       `json:"location"`
	Seller     string       `json:"seller"`
	Year       int          `json:"year"`
	Mileage    int          `json:"mileage"`
	Price      float64      `json:"price"`
	History    []PricePoint `json:"history"`
	Published  int64        `json:"published"`
	FirstSeen  time.Time    `json:"firstSeen"`
	LastSeen   time.Time    `json:"lastSeen"`
	Active     bool         `json:"active"`
	GoneAt     time.Time    `json:"goneAt"`
	Comparable bool         `json:"comparable"`

	Typical   float64 `json:"typical"`
	BelowPct  float64 `json:"belowPct"`
	PeerCount int     `json:"peerCount"`
	PeerNote  string  `json:"peerNote"`

	IsDeal    bool      `json:"isDeal"`
	DealSince time.Time `json:"dealSince"`
	DropFrom  float64   `json:"dropFrom"`
	DropPct   float64   `json:"dropPct"`
	DropAt    time.Time `json:"dropAt"`

	AlertedDeal      bool    `json:"alertedDeal"`
	AlertedDropPrice float64 `json:"alertedDropPrice"`
	Dismissed        bool    `json:"dismissed"`
}

type Store struct {
	mu        sync.Mutex
	dir       string
	Config    Config
	Searches  []*Search
	Listings  map[string]*Listing
	Stats     map[string][]DayStat
	Sweeps    []*Sweep
	DBs       map[string]*MarketDB // guarded by dbMu
	Sweeping  string               // id of the sweep running now
	SweepNote string
	sweepStop chan struct{}
	LastCheck time.Time
	NextCheck time.Time
	Running   bool
	Progress  string
	logLines  []string
}

type runState struct {
	LastCheck time.Time `json:"lastCheck"`
}

func newStore(dir string) *Store {
	return &Store{dir: dir, Config: defaultConfig(), Listings: map[string]*Listing{}, DBs: map[string]*MarketDB{}}
}

func (s *Store) path(name string) string { return filepath.Join(s.dir, name) }

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (s *Store) Load() {
	cfg := defaultConfig()
	cfg.DataVersion = 0
	err := readJSON(s.path("settings.json"), &cfg)
	if os.IsNotExist(err) {
		cfg.DataVersion = currentDataVersion
	} else if err != nil {
		s.logf("Could not read settings.json (%v); using defaults", err)
		cfg = defaultConfig()
	}
	s.Config = cfg
	if err := readJSON(s.path("searches.json"), &s.Searches); err != nil && !os.IsNotExist(err) {
		s.logf("Could not read searches.json: %v", err)
	}
	var ls []*Listing
	if err := readJSON(s.path("listings.json"), &ls); err != nil && !os.IsNotExist(err) {
		s.logf("Could not read listings.json: %v", err)
	}
	for _, l := range ls {
		s.Listings[l.Key] = l
	}
	if err := readJSON(s.path("sweeps.json"), &s.Sweeps); err != nil && !os.IsNotExist(err) {
		s.logf("Could not read sweeps.json: %v", err)
	}
	if err := readJSON(s.path("stats.json"), &s.Stats); err != nil && !os.IsNotExist(err) {
		s.logf("Could not read stats.json: %v", err)
	}
	var rs runState
	if readJSON(s.path("state.json"), &rs) == nil {
		s.LastCheck = rs.LastCheck
	}
	s.migrate()
	s.sanitize()
}

// migrate upgrades data written by older versions. Add a step per new DataVersion.
func (s *Store) migrate() {
	from := s.Config.DataVersion
	if from >= currentDataVersion {
		return
	}
	if from < 1 {
		// Version 0 = the first browser-based Kuppjeger: "toast" became "popups".
		var old struct {
			Toast *bool `json:"toast"`
		}
		if readJSON(s.path("settings.json"), &old) == nil && old.Toast != nil {
			s.Config.Popups = *old.Toast
		}
		s.Config.Update = defaultConfig().Update
		if s.Config.IntervalMin == 30 {
			s.Config.IntervalMin = 15
		}
	}
	if from < 2 {
		// 1.0.1: updates come from the Kuppjeger GitHub repository by default.
		if strings.TrimSpace(s.Config.Update.GitHubRepo) == "" {
			s.Config.Update.GitHubRepo = defaultRepo
		}
		s.Config.Update.LastGitHub = time.Time{}
	}
	if from < 3 {
		// 1.1.0: statistics and appearance settings.
		s.Config.Look = defaultConfig().Look
		s.backfillStats()
	}
	s.logf("Data upgraded from format %d to %d", from, currentDataVersion)
	s.Config.DataVersion = currentDataVersion
	s.Save()
}

func (s *Store) sanitize() {
	d := defaultConfig()
	c := &s.Config
	if c.IntervalMin < 10 {
		c.IntervalMin = 10
	}
	if c.MaxPages < 1 {
		c.MaxPages = d.MaxPages
	}
	if c.MaxPages > 20 {
		c.MaxPages = 20
	}
	if c.MinSamples < 3 {
		c.MinSamples = 3
	}
	if c.BelowPct <= 0 {
		c.BelowPct = d.BelowPct
	}
	if c.DropPct <= 0 {
		c.DropPct = d.DropPct
	}
	if c.Email.Port == 0 {
		c.Email.Port = 587
	}
	l := &c.Look
	if l.TextSize < 80 || l.TextSize > 175 {
		l.TextSize = 100
	}
	if l.Theme != "light" && l.Theme != "dark" {
		l.Theme = "system"
	}
	if l.Density != "compact" && l.Density != "roomy" {
		l.Density = "normal"
	}
	if l.Hidden == nil {
		l.Hidden = map[string]bool{}
	}
	if l.Widths == nil {
		l.Widths = map[string]int{}
	}
}

// Save writes everything; call with s.mu held.
func (s *Store) Save() {
	if err := writeJSON(s.path("settings.json"), s.Config); err != nil {
		s.logf("Save settings failed: %v", err)
	}
	if err := writeJSON(s.path("searches.json"), s.Searches); err != nil {
		s.logf("Save searches failed: %v", err)
	}
	ls := make([]*Listing, 0, len(s.Listings))
	for _, l := range s.Listings {
		ls = append(ls, l)
	}
	if err := writeJSON(s.path("listings.json"), ls); err != nil {
		s.logf("Save listings failed: %v", err)
	}
	writeJSON(s.path("state.json"), runState{LastCheck: s.LastCheck})
	if s.Sweeps != nil {
		if err := writeJSON(s.path("sweeps.json"), s.Sweeps); err != nil {
			s.logf("Save sweeps failed: %v", err)
		}
	}
	if s.Stats != nil {
		if err := writeJSON(s.path("stats.json"), s.Stats); err != nil {
			s.logf("Save statistics failed: %v", err)
		}
	}
}

func (s *Store) findSweep(id string) *Sweep {
	for _, x := range s.Sweeps {
		if x.ID == id {
			return x
		}
	}
	return nil
}

// loadMarketDBs reads every sweep's database (can take a few seconds for big markets).
func (s *Store) loadMarketDBs() {
	s.mu.Lock()
	sweeps := append([]*Sweep(nil), s.Sweeps...)
	s.mu.Unlock()
	dbs := map[string]*MarketDB{}
	for _, sw := range sweeps {
		db, err := loadMarketDB(s.dir, sw.ID)
		if err != nil {
			if !os.IsNotExist(err) {
				s.logf("Could not read the market data for sweep \"%s\": %v", sw.Name, err)
			}
			continue
		}
		dbs[sw.ID] = db
	}
	dbMu.Lock()
	s.DBs = dbs
	rebuildIndex(dbs)
	dbMu.Unlock()
}

func (s *Store) findSearch(id string) *Search {
	for _, x := range s.Searches {
		if x.ID == id {
			return x
		}
	}
	return nil
}

var logMu sync.Mutex

// logHook is called after each log line (the window uses it to refresh).
var logHook func()

func (s *Store) logf(format string, a ...any) {
	line := time.Now().Format("2006-01-02 15:04") + "  " + fmt.Sprintf(format, a...)
	logMu.Lock()
	s.logLines = append(s.logLines, line)
	if len(s.logLines) > 400 {
		s.logLines = s.logLines[len(s.logLines)-400:]
	}
	f, err := os.OpenFile(s.path("log.txt"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err == nil {
		f.WriteString(line + "\r\n")
		f.Close()
	}
	logMu.Unlock()
	if logHook != nil {
		logHook()
	}
}

func (s *Store) recentLog() []string {
	logMu.Lock()
	defer logMu.Unlock()
	return append([]string(nil), s.logLines...)
}

func newID() string { return fmt.Sprintf("s%d", time.Now().UnixNano()) }
