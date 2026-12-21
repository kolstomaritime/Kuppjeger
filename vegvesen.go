package main

// Lookups in Statens vegvesen's vehicle register (API for tekniske
// kjøretøyopplysninger, free with your own API key). Each vehicle with a
// registration number is looked up once; the register's make and model
// ("handelsbetegnelse") then group it instead of the seller's text.
//
// Fields are found by name anywhere in the answer, so small changes in the
// format don't break the reading.

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

var vegvesenURL = "https://www.vegvesen.no/ws/no/vegvesen/kjoretoy/felles/datautlevering/enkeltoppslag/kjoretoydata"

// VehicleInfo is what the register says about one vehicle.
type VehicleInfo struct {
	Make, Model    string
	FirstRegNorway int // day numbers (0 = not given)
	RegToOwner     int
	EULast, EUNext int
	KW             float64 // engine power, kW (the largest the register gives)
	Weight         int     // kerb weight, kg (egenvekt)
	Fuel           string  // e.g. "Diesel", "Bensin + Elektrisitet"
	CC             int     // engine volume, cm³
	Class          string  // technical class: "M1" car, "N1" van, "L3e" motorcycle …
	ModelYear      int     // if the register gives one
	NotFound       bool
	BadPlate       bool           // the register did not accept the number as a plate or chassis number
	Raw            map[string]any `json:"-"`
}

// vegvesenLookup asks the register about one registration (or chassis) number.
func vegvesenLookup(key, plate string) (VehicleInfo, error) {
	var vi VehicleInfo
	param := "kjennemerke"
	if len(plate) > 7 {
		param = "understellsnummer"
	}
	req, _ := http.NewRequest("GET", vegvesenURL+"?"+param+"="+url.QueryEscape(plate), nil)
	req.Header.Set("SVV-Authorization", "Apikey "+strings.TrimSpace(key))
	req.Header.Set("Accept", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return vi, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	switch {
	case resp.StatusCode == 204 || resp.StatusCode == 404:
		vi.NotFound = true
		return vi, nil
	case resp.StatusCode == 400: // the register won't take this number (a foreign plate, a typo in the ad…)
		vi.NotFound, vi.BadPlate = true, true
		return vi, nil
	case resp.StatusCode != 200:
		return vi, vvStatus{resp.StatusCode}
	}
	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil {
		return vi, fmt.Errorf("could not read Statens vegvesen's answer: %v", err)
	}
	vi = vehicleInfoFrom(doc)
	return vi, nil
}

// vehicleInfoFrom picks the fields out of an answer, by name.
func vehicleInfoFrom(doc map[string]any) VehicleInfo {
	vi := VehicleInfo{Raw: doc}
	if l, ok := doc["kjoretoydataListe"].([]any); ok {
		if len(l) == 0 {
			vi.NotFound = true
			return vi
		}
		if first, ok := l[0].(map[string]any); ok {
			doc = first
		}
	}
	found := map[string][]any{}
	var walk func(v any, depth int)
	walk = func(v any, depth int) {
		if depth > 14 {
			return
		}
		switch t := v.(type) {
		case map[string]any:
			keys := make([]string, 0, len(t))
			for k := range t {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				found[k] = append(found[k], t[k])
				walk(t[k], depth+1)
			}
		case []any:
			for _, x := range t {
				walk(x, depth+1)
			}
		}
	}
	walk(doc, 0)
	str := func(v any) string {
		switch t := v.(type) {
		case string:
			return strings.TrimSpace(t)
		case []any:
			for _, x := range t {
				if s, ok := x.(string); ok && strings.TrimSpace(s) != "" {
					return strings.TrimSpace(s)
				}
			}
		}
		return ""
	}
	first := func(name string) string {
		for _, v := range found[name] {
			if s := str(v); s != "" {
				return s
			}
		}
		return ""
	}
	day := func(s string) int {
		if len(s) >= 10 {
			if t, err := time.ParseInLocation("2006-01-02", s[:10], time.Local); err == nil {
				return dayNum(t)
			}
		}
		return 0
	}
	vi.Make = first("merke")
	vi.Model = first("handelsbetegnelse")
	vi.FirstRegNorway = day(first("registrertForstegangNorgeDato"))
	vi.EUNext = day(first("kontrollfrist"))
	vi.EULast = day(first("sistGodkjent"))
	num := func(name string) float64 {
		best := 0.0
		for _, v := range found[name] {
			if f, ok := v.(float64); ok && f > best {
				best = f
			}
		}
		return best
	}
	vi.KW = num("maksNettoEffekt")
	if vi.KW == 0 {
		vi.KW = num("maksEffektPrTime") // electric motors
	}
	vi.Weight = int(num("egenvekt"))
	vi.CC = int(num("slagvolum"))
	var fuels []string
	for _, v := range found["drivstoffKode"] {
		if m, ok := v.(map[string]any); ok {
			name := str(m["kodeBeskrivelse"])
			if name == "" {
				name = str(m["kodeNavn"])
			}
			if name != "" && !containsStr(fuels, name) {
				fuels = append(fuels, name)
			}
		}
	}
	vi.Fuel = strings.Join(fuels, " + ")
	for _, v := range found["tekniskKode"] {
		if m, ok := v.(map[string]any); ok && vi.Class == "" {
			vi.Class = str(m["kodeVerdi"])
		}
	}
	for k := range found { // the model year, under whatever name the register uses
		if lk := strings.ToLower(k); strings.Contains(lk, "arsmodell") || strings.Contains(lk, "modellar") {
			if y := int(num(k)); y > 1900 {
				vi.ModelYear = y
			}
		}
	}
	// the date the vehicle came to its current owner (name differs between versions)
	for k := range found {
		lk := strings.ToLower(k)
		if strings.Contains(lk, "eier") && vi.RegToOwner == 0 { // a date under an owner-ish name
			vi.RegToOwner = day(first(k))
		}
	}
	return vi
}

// vegvesenBudget is how many vehicles one run looks up (the daily limit
// is 50 000 per key; one category's run stays well below).
var vegvesenBudget = 3000

// lookUpVehicles looks up listings with a registration number that haven't
// been looked up yet, newest first.
func lookUpVehicles(key string, db *MarketDB, cancel <-chan struct{}, prog func(done, of int), save func()) (int, error) {
	if strings.TrimSpace(key) == "" || len(db.Plates) == 0 {
		return 0, nil
	}
	today := dayNum(time.Now())
	var todo []*MarketRec
	for id, r := range db.Recs {
		if r.Gone == 0 && r.VVDay == 0 && db.Plates[id] != "" {
			todo = append(todo, r)
		}
	}
	sort.Slice(todo, func(i, j int) bool { return todo[i].First > todo[j].First })
	if len(todo) > vegvesenBudget {
		todo = todo[:vegvesenBudget]
	}
	if left := vegvesenCallsLeft(); len(todo) > left {
		todo = todo[:left]
		if left == 0 {
			return 0, nil // today's share is used; tomorrow carries on
		}
	}
	done, bad := 0, 0
	for i, r := range todo {
		select {
		case <-cancel:
			return done, fmt.Errorf("stopped")
		default:
		}
		if i%10 == 0 {
			prog(i, len(todo))
		}
		vi, err := vegvesenLookup(key, db.Plates[r.ID])
		vegvesenCalled()
		if err != nil {
			return done, err
		}
		if vi.BadPlate {
			if bad++; bad > 50 && bad > done { // nearly everything refused: something is wrong, not the plates
				return done, fmt.Errorf("Statens vegvesen refuses the numbers (400) – lookups paused")
			}
		}
		applyVehicleInfo(r, vi, today)
		done++
		if done%200 == 0 {
			save()
		}
		time.Sleep(400 * time.Millisecond)
	}
	return done, nil
}

// applyVehicleInfo stores the register's answer on a listing.
func applyVehicleInfo(r *MarketRec, vi VehicleInfo, today int) {
	r.VVDay = today
	if vi.NotFound {
		return
	}
	r.VVMake, r.VVModel = vi.Make, vi.Model
	if vi.FirstRegNorway != 0 {
		r.FirstRegNO = vi.FirstRegNorway
		if r.FirstReg == 0 {
			r.FirstReg = vi.FirstRegNorway
		}
	}
	if vi.RegToOwner != 0 {
		r.OwnerSince = vi.RegToOwner
	}
	if vi.EUNext != 0 {
		r.EUNext = vi.EUNext
	}
	if vi.EULast != 0 {
		r.EULast = vi.EULast
	}
	if vi.KW > 0 {
		r.VVKW = vi.KW
		if r.HP == 0 {
			r.HP = int(vi.KW*1.36 + 0.5) // hk
		}
	}
	if vi.Weight > 0 {
		r.VVKg = vi.Weight
	}
	if vi.Fuel != "" {
		r.VVFuel = vi.Fuel
		if r.Fuel == "" {
			r.Fuel = vi.Fuel
		}
	}
	if vi.CC > 0 && r.CC == 0 {
		r.CC = vi.CC
	}
}

// ---------------------------------------------------------------- coverage

// Where a listing stands with the register check, for the coverage chart.
const (
	regFound      = iota // looked up and found
	regNotFound          // looked up, the register did not know the plate
	regWaiting           // plate known, lookup not done yet
	regNoAdYet           // ad page not read yet, so no plate known
	regNoPlate           // ad page read, but no registration number in it
	regNotChecked        // new, leasing, rent or wanted: never looked up
	regKinds
)

var regLabels = [regKinds]string{"Found in register", "Not in register", "Waiting for lookup",
	"Ad page not read", "No plate in ad", "New/leasing (skipped)"}

// RegCover counts listings by register-check status.
type RegCover struct {
	N         [regKinds]int
	Differs   int // found, and the register's make or model name differs from the seller's
	LastCheck int // day of the latest lookup
}

// Checked and Checkable: looked up, out of those that can be.
func (c RegCover) Checked() int { return c.N[regFound] + c.N[regNotFound] }
func (c RegCover) Checkable() int {
	t := 0
	for i, n := range c.N {
		if i != regNotChecked {
			t += n
		}
	}
	return t
}

func regStatus(r *MarketRec, plate string, thisYear int) int {
	switch {
	case r.VVDay != 0 && (r.VVMake != "" || r.VVModel != ""):
		return regFound
	case r.VVDay != 0:
		return regNotFound
	case plate != "":
		return regWaiting
	case r.Sale == "new" || r.Sale == "wanted" || r.Sale == "rent" || r.Sale == "leasing" || r.Sale == "auction":
		return regNotChecked
	case r.Sale == "" && r.Year >= thisYear && r.Km <= 500:
		return regNotChecked // most likely new
	case r.DetDay == 0:
		return regNoAdYet
	}
	return regNoPlate
}

// regCover counts the listings given.
func regCover(recs []*MarketRec, plates map[string]string) RegCover {
	var c RegCover
	thisYear := time.Now().Year()
	for _, r := range recs {
		s := regStatus(r, plates[r.ID], thisYear)
		c.N[s]++
		if s == regFound && (nameDiffers(r.Make, r.VVMake) || nameDiffers(r.Model, r.VVModel)) {
			c.Differs++
		}
		c.LastCheck = max(c.LastCheck, r.VVDay)
	}
	return c
}

// nameDiffers: two names are the same when one holds the other once spaces,
// dashes and case are ignored ("MT-07" = "mt07", "Golf" in "Golf Variant").
func nameDiffers(seller, reg string) bool {
	norm := func(s string) string {
		var b strings.Builder
		for _, c := range strings.ToLower(s) {
			if unicode.IsLetter(c) || unicode.IsDigit(c) {
				b.WriteRune(c)
			}
		}
		return b.String()
	}
	a, b := norm(seller), norm(reg)
	if a == "" || b == "" {
		return false
	}
	return !strings.Contains(a, b) && !strings.Contains(b, a)
}

// ---------------------------------------------------------------- daily limit

// Statens vegvesen allows 50 000 lookups a day per key; we stay below that.
const vegvesenDaily = 45000

var vv struct {
	sync.Mutex
	day   string
	calls int
	path  string // where the count is kept between restarts ("" = memory only)
}

func vegvesenLoadCount(path string) {
	vv.Lock()
	defer vv.Unlock()
	vv.path = path
	var c struct {
		Day   string `json:"day"`
		Calls int    `json:"calls"`
	}
	if b, err := os.ReadFile(path); err == nil && json.Unmarshal(b, &c) == nil {
		vv.day, vv.calls = c.Day, c.Calls
	}
}

func vegvesenCallsLeft() int {
	vv.Lock()
	defer vv.Unlock()
	if today := time.Now().Format("2006-01-02"); vv.day != today {
		vv.day, vv.calls = today, 0
	}
	return max(0, vegvesenDaily-vv.calls)
}

// VegvesenCallsToday is how many lookups were made today.
func VegvesenCallsToday() int {
	vv.Lock()
	defer vv.Unlock()
	if vv.day != time.Now().Format("2006-01-02") {
		return 0
	}
	return vv.calls
}

func vegvesenCalled() {
	vv.Lock()
	defer vv.Unlock()
	if today := time.Now().Format("2006-01-02"); vv.day != today {
		vv.day, vv.calls = today, 0
	}
	vv.calls++
	if vv.path != "" && vv.calls%50 == 0 {
		b, _ := json.Marshal(map[string]any{"day": vv.day, "calls": vv.calls})
		os.WriteFile(vv.path, b, 0o644)
	}
}

// vegvesenSaveCount writes today's count now (on shutdown, so a restart keeps
// counting against the daily limit).
func vegvesenSaveCount() {
	vv.Lock()
	defer vv.Unlock()
	if vv.path != "" && vv.day != "" {
		b, _ := json.Marshal(map[string]any{"day": vv.day, "calls": vv.calls})
		os.WriteFile(vv.path, b, 0o644)
	}
}
