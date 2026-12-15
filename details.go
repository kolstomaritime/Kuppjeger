package main

// Reading each used listing's ad page once, for what the search results
// don't carry: number of owners, price without the re-registration fee,
// condition report, registration number (MC, caravans), EU-kontroll dates,
// first registration and warranty (cars).

import (
	"fmt"
	"html"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

var adField = regexp.MustCompile(`(?s)<dt[^>]*>(.*?)</dt>\s*<dd[^>]*>(.*?)</dd>`)
var tagRe = regexp.MustCompile(`<[^>]+>`)

// adFields reads the "name: value" list from an ad page.
func adFields(page string) map[string]string {
	out := map[string]string{}
	for _, m := range adField.FindAllStringSubmatch(page, -1) {
		clean := func(s string) string {
			s = html.UnescapeString(tagRe.ReplaceAllString(s, " "))
			s = strings.ReplaceAll(s, " ", " ")
			return strings.Join(strings.Fields(s), " ")
		}
		k := clean(m[1])
		// "Rekkevidde (WLTP) WLTP er …" → keep the name only
		if i := strings.Index(k, " ("); i > 0 {
			k = k[:i]
		}
		if _, ok := out[k]; !ok {
			out[k] = clean(m[2])
		}
	}
	return out
}

// numberIn reads the first whole number in a text ("91 500 kr" → 91500).
func numberIn(s string) float64 {
	var b strings.Builder
	started := false
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
			started = true
		case r == ' ' && started:
		default:
			if started {
				f, _ := strconv.ParseFloat(b.String(), 64)
				return f
			}
		}
	}
	f, _ := strconv.ParseFloat(b.String(), 64)
	return f
}

// dateDay reads "30.11.2026" as a day number (0 if it isn't a date).
func dateDay(s string) int {
	t, err := time.ParseInLocation("02.01.2006", strings.TrimSpace(s), time.Local)
	if err != nil {
		return 0
	}
	return dayNum(t)
}

// applyAdFields stores what an ad page says on a listing.
func applyAdFields(db *MarketDB, r *MarketRec, f map[string]string, today int) {
	if v := f["Eiere"]; v != "" {
		r.Owners = int(numberIn(v))
	}
	if v := f["Pris ekskl. omreg."]; v != "" {
		r.PriceEx = numberIn(v)
	}
	if v := f["Tilstandsrapport"]; v != "" {
		r.CondRep = strings.EqualFold(v, "Ja")
	}
	if v := f["Sist EU-godkjent"]; v != "" {
		r.EULast = dateDay(v)
	}
	if v := f["Neste frist for EU-kontroll"]; v != "" {
		r.EUNext = dateDay(v)
	}
	if v := f["1. gang registrert"]; v != "" {
		r.FirstReg = dateDay(v)
	}
	if v := f["Garanti"]; v != "" {
		r.Warranty = v
	}
	// the weight the seller gives (the register's own comes later, for cars and MC)
	if v := f["Vekt"]; v != "" {
		r.AdKg = int(numberIn(v))
	}
	if r.HP == 0 {
		if v := orStr(f["Effekt"], f["Motorstørrelse"]); strings.Contains(strings.ToLower(v), "hk") {
			r.HP = int(numberIn(v))
		}
	}
	// boats
	if v := f["Motorfabrikant"]; v != "" {
		r.Engine = v
	}
	if v := f["Byggemateriale"]; v != "" {
		r.Material = v
	}
	if v := f["Motor inkludert"]; v != "" {
		r.NoEngine = strings.EqualFold(strings.TrimSpace(v), "Nei")
	}
	plate := strings.ToUpper(strings.ReplaceAll(f["Registreringsnummer"], " ", ""))
	if plate == "" {
		plate = strings.ToUpper(strings.TrimSpace(orStr(f["Chassis nr."], f["Chassis nr. (VIN)"]))) // FINN says "Chassis nr." on MC and cars
	}
	if plate != "" {
		if db.Plates == nil {
			db.Plates = map[string]string{}
		}
		db.Plates[r.ID] = plate
		if r.IDH == "" {
			r.IDH = fingerprint(plate)
		}
	}
	r.DetDay = today
}

// detailBudget is how many ad pages a market's run may read (the rest wait
// for the next run, newest listings first).
var detailBudget = map[string]int{"mc": 3000, "caravan": 1500, "car": 800, "boat": 1500}

// readDetails reads ad pages for listings that haven't been read yet.
func readDetails(market string, db *MarketDB, pace time.Duration, cancel <-chan struct{}, prog func(done, of int), save func()) (int, error) {
	return readDetailsN(db, detailBudget[market], pace, cancel, prog, save)
}

// DetCover: ad pages read and still to read, of the listings for sale.
type DetCover struct {
	Read int `json:"read"`
	Left int `json:"left"`
}

func detailsCover(db *MarketDB) DetCover {
	var c DetCover
	thisYear := time.Now().Year()
	for _, r := range db.Recs {
		if r.Gone != 0 || r.Sale == "new" || r.Sale == "wanted" || r.Sale == "rent" || r.Sale == "" && r.Year >= thisYear && r.Km <= 500 {
			continue
		}
		if r.DetDay != 0 {
			c.Read++
		} else {
			c.Left++
		}
	}
	return c
}

// unreadDetails counts the listings whose ad page is still to be read.
func unreadDetails(db *MarketDB) int {
	n := 0
	thisYear := time.Now().Year()
	for _, r := range db.Recs {
		if r.Gone != 0 || r.DetDay != 0 || r.Sale == "new" || r.Sale == "wanted" || r.Sale == "rent" {
			continue
		}
		if r.Sale == "" && r.Year >= thisYear && r.Km <= 500 {
			continue
		}
		n++
	}
	return n
}

// readDetailsN reads up to budget ad pages, newest listings first.
func readDetailsN(db *MarketDB, budget int, pace time.Duration, cancel <-chan struct{}, prog func(done, of int), save func()) (int, error) {
	if budget == 0 {
		return 0, nil
	}
	today := dayNum(time.Now())
	thisYear := time.Now().Year()
	var todo []*MarketRec
	for _, r := range db.Recs {
		if r.Gone != 0 || r.DetDay != 0 || r.Sale == "new" || r.Sale == "wanted" || r.Sale == "rent" {
			continue
		}
		if r.Sale == "" && r.Year >= thisYear && r.Km <= 500 { // most likely new: no plate yet
			continue
		}
		todo = append(todo, r)
	}
	sort.Slice(todo, func(i, j int) bool { // newest first
		if todo[i].First != todo[j].First {
			return todo[i].First > todo[j].First
		}
		return todo[i].ID > todo[j].ID
	})
	if len(todo) > budget {
		todo = todo[:budget]
	}
	done, fails := 0, 0
	for i, r := range todo {
		select {
		case <-cancel:
			return done, fmt.Errorf("stopped")
		default:
		}
		if i%5 == 0 {
			prog(i, len(todo))
		}
		page, err := fetchPage(finnBase + "/mobility/item/" + r.ID)
		if err != nil {
			msg := err.Error()
			if strings.Contains(msg, "429") || strings.Contains(msg, "403") {
				return done, err // FINN pushes back: stop for now
			}
			if strings.Contains(msg, "404") || strings.Contains(msg, "410") {
				r.DetDay = today // the ad is gone; nothing to read
			} else if fails++; fails > 20 {
				return done, err
			}
			time.Sleep(pace)
			continue
		}
		applyAdFields(db, r, adFields(page), today)
		done++
		if done%200 == 0 {
			save()
		}
		time.Sleep(pace)
	}
	return done, nil
}

// detailsVersion goes up when reading ad pages learns something new; pages
// read before that are read once more. 2: "Chassis nr." (MC and cars), and
// the boat facts.
const detailsVersion = 2

func (db *MarketDB) upgradeDetails() {
	if db.DetVer >= detailsVersion {
		return
	}
	for id, r := range db.Recs {
		if r.Gone == 0 && r.DetDay != 0 && db.Plates[id] == "" { // read, but no plate or chassis number found
			r.DetDay = 0
		}
	}
	db.DetVer = detailsVersion
}
