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
	"sort"
	"strings"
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
	NotFound       bool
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
	case resp.StatusCode == 401 || resp.StatusCode == 403:
		return vi, fmt.Errorf("Statens vegvesen refused the API key (%d) – check it in Settings", resp.StatusCode)
	case resp.StatusCode == 429:
		return vi, fmt.Errorf("Statens vegvesen: today's limit is reached (429)")
	case resp.StatusCode != 200:
		return vi, fmt.Errorf("Statens vegvesen answered %d", resp.StatusCode)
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
func lookUpVehicles(key string, db *MarketDB, cancel <-chan struct{}, note func(string), save func()) (int, error) {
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
	done := 0
	for i, r := range todo {
		select {
		case <-cancel:
			return done, fmt.Errorf("stopped")
		default:
		}
		if i%20 == 0 {
			note(fmt.Sprintf("Looking up vehicles at Statens vegvesen: %d of %d", i, len(todo)))
		}
		vi, err := vegvesenLookup(key, db.Plates[r.ID])
		if err != nil {
			return done, err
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

var regLabels = [regKinds]string{"Checked – found in the register", "Checked – not found", "Plate known – waiting for lookup",
	"Ad page not read yet", "No plate in the ad", "New, leasing or rent – not checked"}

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
