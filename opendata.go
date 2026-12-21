package main

// Open statistics beside FINN, fetched by the engine and kept in
// <data>/openstats.json:
//
//   - SSB table 14700: consumer price index by month (2025=100) → prices in
//     today's kroner
//   - SSB table 12578: average km a year per passenger car by fuel and age
//     → "your km compared with normal for its age"
//   - OFV's monthly press release (NTB newsroom): owner changes of passenger
//     cars → what share of used-car sales go through FINN
//
// The owner-change figure is read from the release's own sentence ("Det ble
// registrert 47 199 eierskifter av personbiler i oktober"). If OFV changes
// its wording, figures can be added by hand in <data>/ofv-owner-changes.json
// ({"2026-10": 47199}); those win.
//
// Each source is fetched again when it is due; a failure keeps the old
// figures and is shown in /v1/status.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ssbBase         = "https://data.ssb.no/api/pxwebapi/v2/tables"
	ofvNewsroom     = "https://kommunikasjon.ntb.no/presserom/17848801/ofv"
	ntbBase         = "https://kommunikasjon.ntb.no"
	openDataClient  = &http.Client{Timeout: 45 * time.Second}
	openDataAgent   = "Markedsloggen engine (private use, a few requests a day)"
	openDataEvery   = map[string]time.Duration{"cpi": 24 * time.Hour, "km": 7 * 24 * time.Hour, "ofv": 24 * time.Hour}
	openDataRetry   = 2 * time.Hour
	openStatsMu     sync.Mutex
	errNoOwnerFigur = errors.New("no owner-change figure found in OFV's newest releases")
)

type OpenStats struct {
	CPI          map[string]float64            `json:"cpi"`          // "2026M11" → index (2025=100)
	KmByAge      map[string]map[string]float64 `json:"kmByAge"`      // fuel code → age band → km a year (passenger cars)
	KmYear       string                        `json:"kmYear"`       // the year of those figures
	OwnerChanges map[string]int                `json:"ownerChanges"` // "2026-10" → passenger-car owner changes (OFV)
	Fetched      map[string]time.Time          `json:"fetched"`      // source → last successful fetch
	Tried        map[string]time.Time          `json:"tried"`        // source → last try
	Errors       map[string]string             `json:"errors"`       // source → last error ("" = fine)
}

func (k *KDB) openStatsPath() string { return filepath.Join(k.Root, "openstats.json") }

func loadOpenStats(root string) OpenStats {
	openStatsMu.Lock()
	defer openStatsMu.Unlock()
	var s OpenStats
	if b, err := os.ReadFile(filepath.Join(root, "openstats.json")); err == nil {
		json.Unmarshal(b, &s)
	}
	if s.CPI == nil {
		s.CPI = map[string]float64{}
	}
	if s.KmByAge == nil {
		s.KmByAge = map[string]map[string]float64{}
	}
	if s.OwnerChanges == nil {
		s.OwnerChanges = map[string]int{}
	}
	if s.Fetched == nil {
		s.Fetched = map[string]time.Time{}
	}
	if s.Tried == nil {
		s.Tried = map[string]time.Time{}
	}
	if s.Errors == nil {
		s.Errors = map[string]string{}
	}
	// figures added by hand win
	if b, err := os.ReadFile(filepath.Join(root, "ofv-owner-changes.json")); err == nil {
		var manual map[string]int
		if json.Unmarshal(b, &manual) == nil {
			for m, n := range manual {
				s.OwnerChanges[m] = n
			}
		}
	}
	return s
}

func saveOpenStats(root string, s OpenStats) error {
	openStatsMu.Lock()
	defer openStatsMu.Unlock()
	b, _ := json.MarshalIndent(s, "", " ")
	p := filepath.Join(root, "openstats.json")
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// OpenDataLoop fetches the open statistics when they are due.
func (h *Headless) OpenDataLoop() {
	time.Sleep(90 * time.Second)
	for {
		h.refreshOpenData(time.Now())
		time.Sleep(30 * time.Minute)
	}
}

func (h *Headless) refreshOpenData(now time.Time) {
	h.k.mu.Lock()
	hold := h.k.Hold
	h.k.mu.Unlock()
	if hold {
		return
	}
	s := loadOpenStats(h.k.Root)
	changed := false
	for _, src := range []string{"cpi", "km", "ofv"} {
		due := now.Sub(s.Fetched[src]) >= openDataEvery[src] && now.Sub(s.Tried[src]) >= openDataRetry
		if !due {
			continue
		}
		s.Tried[src] = now
		changed = true
		var err error
		switch src {
		case "cpi":
			var cpi map[string]float64
			if cpi, err = fetchCPI(); err == nil {
				for m, v := range cpi {
					s.CPI[m] = v
				}
				h.logf("Open data: consumer price index to %s (SSB)", lastKey(s.CPI))
			}
		case "km":
			var km map[string]map[string]float64
			var year string
			if km, year, err = fetchKmByAge(); err == nil {
				s.KmByAge, s.KmYear = km, year
				h.logf("Open data: km driven a year by age and fuel, %s (SSB)", year)
			}
		case "ofv":
			var oc map[string]int
			if oc, err = fetchOwnerChanges(now); err == nil {
				for m, n := range oc {
					s.OwnerChanges[m] = n
				}
				h.logf("Open data: passenger-car owner changes to %s (OFV)", lastKey(s.OwnerChanges))
			}
		}
		if err != nil {
			s.Errors[src] = err.Error()
			h.logf("Open data (%s): %v – keeping the figures we have", src, err)
		} else {
			s.Errors[src] = ""
			s.Fetched[src] = now
		}
	}
	if changed {
		// figures typed by hand are not stored in openstats.json; they are read each time
		saveOpenStats(h.k.Root, withoutManual(h.k.Root, s))
	}
}

func withoutManual(root string, s OpenStats) OpenStats {
	b, err := os.ReadFile(filepath.Join(root, "ofv-owner-changes.json"))
	if err != nil {
		return s
	}
	var manual map[string]int
	if json.Unmarshal(b, &manual) != nil {
		return s
	}
	oc := map[string]int{}
	for m, n := range s.OwnerChanges {
		if _, typed := manual[m]; !typed {
			oc[m] = n
		}
	}
	s.OwnerChanges = oc
	return s
}

func lastKey[V any](m map[string]V) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(keys) == 0 {
		return "–"
	}
	return keys[len(keys)-1]
}

func openGet(url string) ([]byte, error) {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", openDataAgent)
	resp, err := openDataClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 20<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("%s answered %d", strings.SplitN(strings.TrimPrefix(strings.TrimPrefix(url, "https://"), "http://"), "/", 2)[0], resp.StatusCode)
	}
	return b, nil
}

// ---------------------------------------------------------------- SSB (JSON-stat 2)

type jsonStat struct {
	ID        []string               `json:"id"`
	Size      []int                  `json:"size"`
	Dimension map[string]jsonStatDim `json:"dimension"`
	Value     []*float64             `json:"value"`
}

type jsonStatDim struct {
	Category struct {
		Index json.RawMessage `json:"index"`
	} `json:"category"`
}

// codes gives a dimension's codes in order (index may be an object or a list).
func (d jsonStatDim) codes() ([]string, error) {
	var list []string
	if json.Unmarshal(d.Category.Index, &list) == nil {
		return list, nil
	}
	var obj map[string]int
	if err := json.Unmarshal(d.Category.Index, &obj); err != nil {
		return nil, err
	}
	list = make([]string, len(obj))
	for c, i := range obj {
		if i < 0 || i >= len(list) {
			return nil, fmt.Errorf("bad index for %s", c)
		}
		list[i] = c
	}
	return list, nil
}

// cells turns a JSON-stat 2 answer into code combination → value (codes
// joined by "|" in the order of id). Missing figures are left out.
func (js jsonStat) cells() (map[string]float64, error) {
	if len(js.ID) == 0 || len(js.ID) != len(js.Size) {
		return nil, errors.New("not a JSON-stat answer")
	}
	codes := make([][]string, len(js.ID))
	total := 1
	for i, id := range js.ID {
		c, err := js.Dimension[id].codes()
		if err != nil || len(c) != js.Size[i] {
			return nil, fmt.Errorf("dimension %s does not match its size", id)
		}
		codes[i] = c
		total *= js.Size[i]
	}
	if len(js.Value) != total {
		return nil, fmt.Errorf("%d values for %d cells", len(js.Value), total)
	}
	out := map[string]float64{}
	pos := make([]int, len(js.ID))
	for n := 0; n < total; n++ {
		if v := js.Value[n]; v != nil {
			parts := make([]string, len(pos))
			for i, p := range pos {
				parts[i] = codes[i][p]
			}
			out[strings.Join(parts, "|")] = *v
		}
		for i := len(pos) - 1; i >= 0; i-- { // the last dimension runs fastest
			if pos[i]++; pos[i] < js.Size[i] {
				break
			}
			pos[i] = 0
		}
	}
	return out, nil
}

func ssbData(table, query string) (jsonStat, error) {
	b, err := openGet(fmt.Sprintf("%s/%s/data?lang=en&outputformat=json-stat2&%s", ssbBase, table, query))
	if err != nil {
		return jsonStat{}, fmt.Errorf("SSB %s: %w", table, err)
	}
	var js jsonStat
	if err := json.Unmarshal(b, &js); err != nil {
		return jsonStat{}, fmt.Errorf("SSB %s: %w", table, err)
	}
	return js, nil
}

// fetchCPI: the consumer price index (all items) by month, from 2015.
func fetchCPI() (map[string]float64, error) {
	js, err := ssbData("14700", "valueCodes[VareTjenesteGrp]=00&valueCodes[ContentsCode]=KpiIndMnd&valueCodes[Tid]=*")
	if err != nil {
		return nil, err
	}
	cells, err := js.cells()
	if err != nil {
		return nil, fmt.Errorf("SSB 14700: %w", err)
	}
	ti := dimIndex(js.ID, "Tid")
	if ti < 0 {
		return nil, errors.New("SSB 14700: no month dimension")
	}
	out := map[string]float64{}
	for key, v := range cells {
		m := strings.Split(key, "|")[ti]
		if m >= "2015" && v > 0 {
			out[m] = v
		}
	}
	if len(out) == 0 {
		return nil, errors.New("SSB 14700: no figures")
	}
	return out, nil
}

// fetchKmByAge: average km a year per passenger car by fuel and age band, the newest year.
func fetchKmByAge() (map[string]map[string]float64, string, error) {
	js, err := ssbData("12578", "valueCodes[Kjoretoytype]=15&valueCodes[DrivstoffType]=0,1,2,18,14,15&valueCodes[Alder]=*&valueCodes[ContentsCode]=GjsnittKjorelengde&valueCodes[Tid]=top(1)")
	if err != nil {
		return nil, "", err
	}
	cells, err := js.cells()
	if err != nil {
		return nil, "", fmt.Errorf("SSB 12578: %w", err)
	}
	fi, ai, ti := dimIndex(js.ID, "DrivstoffType"), dimIndex(js.ID, "Alder"), dimIndex(js.ID, "Tid")
	if fi < 0 || ai < 0 || ti < 0 {
		return nil, "", errors.New("SSB 12578: unexpected dimensions")
	}
	out := map[string]map[string]float64{}
	year := ""
	for key, v := range cells {
		p := strings.Split(key, "|")
		if v <= 0 {
			continue
		}
		if out[p[fi]] == nil {
			out[p[fi]] = map[string]float64{}
		}
		out[p[fi]][p[ai]] = v
		year = p[ti]
	}
	if len(out["0"]) == 0 {
		return nil, "", errors.New("SSB 12578: no figures for all fuels")
	}
	return out, year, nil
}

func dimIndex(list []string, s string) int {
	for i, v := range list {
		if v == s {
			return i
		}
	}
	return -1
}

// ---------------------------------------------------------------- OFV

var (
	norMonths = map[string]int{"januar": 1, "februar": 2, "mars": 3, "april": 4, "mai": 5, "juni": 6, "juli": 7,
		"august": 8, "september": 9, "oktober": 10, "november": 11, "desember": 12}
	reReleaseLink = regexp.MustCompile(`href="((?:https://kommunikasjon\.ntb\.no)?/pressemelding/\d+/[^"?#]+)`)
	reOwnerFigure = regexp.MustCompile(`(?i)registrert\s+([0-9][0-9\s\x{00a0}\x{202f}.]*[0-9])\s+eierskifter\s+av\s+personbiler\s+i\s+(januar|februar|mars|april|mai|juni|juli|august|september|oktober|november|desember)`)
	reReleaseDate = regexp.MustCompile(`\b(\d{2})\.(\d{2})\.(\d{4})\b`)
	reTags        = regexp.MustCompile(`<[^>]+>`)
)

// ownerFigure reads "registrert 47 199 eierskifter av personbiler i oktober"
// from a release; the year comes from the release date.
func ownerFigure(page string, fallbackYear int) (month string, n int, ok bool) {
	text := strings.NewReplacer("&nbsp;", " ", "&#160;", " ", "&#8239;", " ").Replace(reTags.ReplaceAllString(page, " "))
	m := reOwnerFigure.FindStringSubmatch(text)
	if m == nil {
		return "", 0, false
	}
	digits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, m[1])
	n, err := strconv.Atoi(digits)
	if err != nil || n < 1000 || n > 500000 {
		return "", 0, false
	}
	mon := norMonths[strings.ToLower(m[2])]
	year, relMonth := fallbackYear, 0
	if d := reReleaseDate.FindStringSubmatch(text); d != nil {
		year, _ = strconv.Atoi(d[3])
		relMonth, _ = strconv.Atoi(d[2])
	}
	if relMonth != 0 && mon > relMonth { // December's figure published in January
		year--
	}
	return fmt.Sprintf("%04d-%02d", year, mon), n, true
}

// fetchOwnerChanges reads OFV's newest releases for the monthly figure.
func fetchOwnerChanges(now time.Time) (map[string]int, error) {
	b, err := openGet(ofvNewsroom)
	if err != nil {
		return nil, fmt.Errorf("OFV newsroom: %w", err)
	}
	seen := map[string]bool{}
	var links []string
	for _, m := range reReleaseLink.FindAllStringSubmatch(string(b), -1) {
		u := m[1]
		if strings.HasPrefix(u, "/") {
			u = ntbBase + u
		}
		if !seen[u] {
			seen[u] = true
			links = append(links, u)
		}
		if len(links) == 12 {
			break
		}
	}
	if len(links) == 0 {
		return nil, errors.New("OFV newsroom: no releases found (the page may have changed)")
	}
	out := map[string]int{}
	for _, u := range links {
		page, err := openGet(u)
		if err != nil {
			continue
		}
		if m, n, ok := ownerFigure(string(page), now.Year()); ok {
			out[m] = n
		}
		time.Sleep(time.Second)
	}
	if len(out) == 0 {
		return nil, errNoOwnerFigur
	}
	return out, nil
}

// ---------------------------------------------------------------- using it

// cpiAt: the index for a month ("2026M11"), or the nearest earlier one.
func (s OpenStats) cpiAt(month string) (float64, string) {
	if v, ok := s.CPI[month]; ok {
		return v, month
	}
	best := ""
	for m := range s.CPI {
		if m <= month && m > best {
			best = m
		}
	}
	if best == "" {
		return 0, ""
	}
	return s.CPI[best], best
}

// kmFuel maps Statens vegvesen's / FINN's fuel text to SSB's fuel codes.
func kmFuel(fuel string) (code, name string) {
	f := strings.ToLower(strings.TrimSpace(fuel))
	el := strings.Contains(f, "elektris") || f == "el" || strings.HasPrefix(f, "el ") || strings.Contains(f, "elbil")
	plug := strings.Contains(f, "plug") || strings.Contains(f, "ladbar")
	petrol, diesel := strings.Contains(f, "bensin"), strings.Contains(f, "diesel")
	switch {
	case f == "":
		return "0", "all fuels"
	case petrol && plug:
		return "14", "plug-in petrol hybrids"
	case petrol && strings.Contains(f, "hybrid"):
		return "15", "petrol hybrids"
	case petrol && el: // "Bensin + Elektrisitet" in the register: mostly plug-ins
		return "14", "plug-in petrol hybrids"
	case diesel && (el || plug || strings.Contains(f, "hybrid")):
		return "0", "all fuels"
	case el:
		return "18", "electric cars"
	case diesel:
		return "2", "diesel cars"
	case petrol:
		return "1", "petrol cars"
	}
	return "0", "all fuels"
}

func ageBand(age int) string {
	switch {
	case age < 5:
		return "00-04"
	case age < 10:
		return "05-09"
	case age < 15:
		return "10-14"
	case age < 20:
		return "15-19"
	case age < 25:
		return "20-24"
	}
	return "25+"
}

// NormalKm: about how far a passenger car of this model year and fuel has
// been driven by now, adding up SSB's average for each year of its age.
func (s OpenStats) NormalKm(year int, fuel string, now time.Time) (km int, basis string, ok bool) {
	code, name := kmFuel(fuel)
	table := s.KmByAge[code]
	if len(table) == 0 {
		code, name, table = "0", "all fuels", s.KmByAge["0"]
	}
	if len(table) == 0 || year <= 1950 {
		return 0, "", false
	}
	// age in years, counted to today (a car from this year counts as part of a year)
	ageYears := float64(now.Year()-year) + float64(now.YearDay())/365 - 0.5
	if ageYears < 0.25 {
		ageYears = 0.25
	}
	total := 0.0
	for a := 0.0; a < ageYears; a++ {
		part := 1.0
		if ageYears-a < 1 {
			part = ageYears - a
		}
		v := table[ageBand(int(a))]
		if v == 0 {
			v = table["Ialt"]
		}
		total += v * part
	}
	if total <= 0 {
		return 0, "", false
	}
	return int(total/1000+0.5) * 1000, fmt.Sprintf("SSB %s, passenger cars, %s", s.KmYear, name), true
}

// OpenDataInfo: how fresh the open statistics are (in /v1/status).
type OpenDataInfo struct {
	CPIMonth       string               `json:"cpiMonth"`
	KmYear         string               `json:"kmYear"`
	OwnerChangesTo string               `json:"ownerChangesTo"`
	Fetched        map[string]time.Time `json:"fetched"`
	Errors         map[string]string    `json:"errors,omitempty"`
}

func openDataInfo(s OpenStats) OpenDataInfo {
	errs := map[string]string{}
	for k, v := range s.Errors {
		if v != "" {
			errs[k] = v
		}
	}
	return OpenDataInfo{CPIMonth: lastKey(s.CPI), KmYear: s.KmYear, OwnerChangesTo: lastKey(s.OwnerChanges), Fetched: s.Fetched, Errors: errs}
}
