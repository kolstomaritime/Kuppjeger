//go:build windows

package main

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unsafe"
)

// Window test mode: Kuppjeger.exe --ui-test <folder> [--databuilder]
//
// Fills the program with sample data, steps through every screen in light and
// dark mode, saves a PNG of each, and writes report.txt. Used by the Windows
// test machine on GitHub. Never contacts FINN except the search window's one
// request for FINN's filter list.

var (
	uiTestDir string
	uiTestLog []string
)

const timerUITest = 9

var (
	pPrintWindow = user32.NewProc("PrintWindow")
	pGetDIBits   = gdi32.NewProc("GetDIBits")
)

func uiNote(format string, a ...any) {
	line := time.Now().Format("15:04:05") + "  " + fmt.Sprintf(format, a...)
	uiTestLog = append(uiTestLog, line)
	if uiTestDir != "" {
		os.WriteFile(filepath.Join(uiTestDir, "report.txt"), []byte(strings.Join(uiTestLog, "\r\n")+"\r\n"), 0o644)
	}
}

// captureWindow saves a picture of a window (as Windows itself draws it).
func captureWindow(h uintptr, name string) {
	var r RECT
	pGetWindowRect.Call(h, uintptr(unsafe.Pointer(&r)))
	capture(name, int(r.Right-r.Left), int(r.Bottom-r.Top), func(mem uintptr, w, ht int) bool {
		ok, _, _ := pPrintWindow.Call(h, mem, 2 /*PW_RENDERFULLCONTENT*/)
		return ok != 0
	})
}

// captureScreen takes the whole screen, so open dropdown lists show too.
func captureScreen(name string) {
	w, _, _ := pGetSystemMetrics.Call(0)
	ht, _, _ := pGetSystemMetrics.Call(1)
	capture(name, int(w), int(ht), func(mem uintptr, w, ht int) bool {
		screen, _, _ := pGetDC.Call(0)
		ok, _, _ := pBitBlt.Call(mem, 0, 0, uintptr(w), uintptr(ht), screen, 0, 0, 0x00CC0020 /*SRCCOPY*/)
		pReleaseDC.Call(0, screen)
		return ok != 0
	})
}

func capture(name string, w, ht int, draw func(mem uintptr, w, ht int) bool) {
	if w <= 0 || ht <= 0 {
		uiNote("capture %s: window has no size", name)
		return
	}
	screen, _, _ := pGetDC.Call(0)
	mem, _, _ := pCreateCompatibleDC.Call(screen)
	bmp, _, _ := pCreateCompatibleBmp.Call(screen, uintptr(w), uintptr(ht))
	old, _, _ := pSelectObject.Call(mem, bmp)
	ok := draw(mem, w, ht)
	type bih struct {
		Size                   uint32
		Width, Height          int32
		Planes, BitCount       uint16
		Compression, SizeImage uint32
		XPels, YPels           int32
		ClrUsed, ClrImportant  uint32
	}
	info := bih{Size: 40, Width: int32(w), Height: -int32(ht), Planes: 1, BitCount: 32}
	buf := make([]byte, w*ht*4)
	pSelectObject.Call(mem, old)
	pGetDIBits.Call(mem, bmp, 0, uintptr(ht), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&info)), 0)
	pDeleteObject.Call(bmp)
	pDeleteDC.Call(mem)
	pReleaseDC.Call(0, screen)
	img := image.NewRGBA(image.Rect(0, 0, w, ht))
	for i := 0; i < w*ht; i++ {
		img.Pix[i*4], img.Pix[i*4+1], img.Pix[i*4+2], img.Pix[i*4+3] = buf[i*4+2], buf[i*4+1], buf[i*4], 255
	}
	f, err := os.Create(filepath.Join(uiTestDir, name+".png"))
	if err != nil {
		uiNote("capture %s: %v", name, err)
		return
	}
	png.Encode(f, img)
	f.Close()
	uiNote("captured %s (%dx%d)%s", name, w, ht, map[bool]string{true: "", false: " – capture failed"}[ok])
}

// ---------------------------------------------------------------- sample data

func seedMainStore(st *Store) {
	now := time.Now()
	st.Searches = []*Search{
		{ID: "t1", Name: "Volvo V70 diesel (sample)", URL: "https://www.finn.no/mobility/search/car?variant=0.818&sort=PUBLISHED_DESC", Enabled: true, Created: now.AddDate(0, 0, -25)},
		{ID: "t2", Name: "Påhengsmotor 15–30 hk (sample)", URL: "https://www.finn.no/recommerce/forsale/search?q=p%C3%A5hengsmotor&sort=PUBLISHED_DESC", Enabled: true, MinPrice: 3000, Created: now.AddDate(0, 0, -25)},
		{ID: "t3", Name: "Snekke (sample, paused)", URL: "https://www.finn.no/mobility/search/boat?q=snekke&sort=PUBLISHED_DESC", Enabled: false, Created: now.AddDate(0, 0, -25)},
	}
	for day := 20; day >= 0; day-- {
		t := now.AddDate(0, 0, -day)
		for si, sr := range st.Searches[:2] {
			var docs []Doc
			for i := 0; i < 30; i++ {
				id := fmt.Sprintf("%d%03d", si+1, i+day/4) // a few new ones every 4 days, old ones drop off
				price := 80000 + float64((i*7919)%50)*1000
				if si == 1 {
					price = 9000 + float64((i*31)%20)*500
				}
				if i%9 == 0 {
					price *= 0.6 // good buys
				}
				if i%7 == 3 && day < 6 {
					price *= 0.9 // price cuts lately
				}
				d := Doc{ID: id, Heading: fmt.Sprintf("%s nr %d", strings.Split(sr.Name, " (")[0], i), Location: []string{"Bergen", "Florø", "Ålesund", "Oslo"}[i%4],
					URL: "https://www.finn.no/" + id, Price: price, PriceUnit: "kr", Timestamp: t.UnixMilli() - int64(i)*1000}
				if si == 0 {
					d.Year, d.Mileage, d.Make, d.Model = 2008+i%10, 90000+i*7000, "Volvo", "V70"
				}
				docs = append(docs, d)
			}
			sr.LastRun, sr.LastCount, sr.LastTotal = t, len(docs), len(docs)
			st.applyResults(sr, docs, len(docs), t)
		}
	}
	st.LastCheck = now
	st.Config.Paused = true
}

func seedKDB(k *KDB) {
	now := time.Now()
	k.Cat.Discovered = now
	k.Set.Paused = true
	k.Cat.Shards = []*Shard{
		{ID: "car", Market: "car", Group: "Vehicles", Name: "Cars", URL: "https://www.finn.no/mobility/search/car", Expected: 1200},
		{ID: "mc", Market: "mc", Group: "Vehicles", Name: "MC", URL: "https://www.finn.no/mobility/search/mc", Expected: 900},
		{ID: "boat", Market: "boat", Group: "Vehicles", Name: "Boats", URL: "https://www.finn.no/mobility/search/boat", Expected: 600},
		{ID: "caravan", Market: "caravan", Group: "Vehicles", Name: "Caravans", URL: "https://www.finn.no/mobility/search/caravan", Expected: 300},
	}
	k.Set.Off["caravan"] = true
	// messy, seller-typed names like the real MC and boat data
	makes := []struct{ mk, md string }{{"Volvo", "V70"}, {"Volvo", "XC60"}, {"VOLVO", "XC 60 D4 *** NY SERVICE ***"}, {"Volvo", "V70 2.4 D5"},
		{"Volvo", "V70 Cross Country"}, {"Volvo", "XC60 - Kampanje!"}, {"Toyota", "RAV4"}, {"Tesla", "Model 3"}, {"Volkswagen", "Golf"}, {"Volkswagen", "Golf GTI"}}
	bikes := []struct{ mk, md, typ string }{{"Yamaha", "MT-07", "Classic/Nakne"}, {"Yamaha", "MT-09 SP", "Classic/Nakne"}, {"Yamaha", "Tenere 700", "Adventure"},
		{"Honda", "CB 125 R", "Lett MC"}, {"Honda", "CB125R - KAMPANJE!", "Lett MC"}, {"BMW", "R 1250 GS", "Adventure"}, {"Harley-Davidson", "FLHXS Street Glide Special", "Touring"}}
	bodies := []string{"SUV/Offroad", "Stasjonsvogn", "Kombi 5-dørs", "Sedan"}
	for si, sh := range k.Cat.Shards {
		db := &MarketDB{SweepID: sh.ID, Path: searchPath(sh.URL), Recs: map[string]*MarketRec{}}
		n := []int{1200, 900, 600, 300}[si]
		for day := 20; day >= 0; day-- {
			t := now.AddDate(0, 0, -day)
			var docs []Doc
			for i := 0; i < n; i++ {
				if (i+day)%37 == 0 { // some sell, some are new
					continue
				}
				id := fmt.Sprintf("%d%05d", si+1, i+(20-day)*3)
				d := Doc{ID: id, PriceUnit: "kr", Location: []string{"Bergen", "Oslo", "Trondheim", "Stavanger", "Tromsø"}[i%5], DealerSegment: "Privat"}
				if i%3 == 0 {
					d.DealerSegment = "Forhandler"
				}
				switch sh.Market {
				case "car":
					m := makes[i%len(makes)]
					d.Make, d.Model, d.Year, d.Mileage = m.mk, m.md, 2006+i%18, 10000+(i*3571)%250000
					d.Price = 380000 - float64(2024-d.Year)*16000 - float64(d.Mileage)*0.4 + float64(i%13)*3000
					if d.Price < 15000 {
						d.Price = 15000
					}
					d.Heading = m.mk + " " + m.md
					d.Class, d.SalesForm, d.Fuel = "Personbil", 1, []string{"Diesel", "El", "Bensin"}[i%3]
					if i%7 == 0 {
						d.Class = "Varebil"
					}
					if i%11 == 0 { // new from a dealer
						d.Year, d.Mileage, d.DealerSegment, d.Price, d.SalesForm = now.Year(), 0, "Forhandler", 520000+float64(i%7)*10000, 2
					}
					if i%97 == 0 { // a leasing price that must be left out
						d.Heading, d.Price, d.SalesForm = m.mk+" "+m.md+" *LEASING*", 2990, 5
					}
				case "mc":
					b := bikes[i%len(bikes)]
					d.Make, d.Model, d.Year, d.Mileage = b.mk, b.md, 2008+i%17, 2000+(i*1931)%60000
					d.Price = 160000 - float64(2025-d.Year)*7000 - float64(d.Mileage)*0.6 + float64(i%9)*2000
					if d.Price < 9000 {
						d.Price = 9000
					}
					d.Heading = b.mk + " " + b.md
				case "boat":
					d.Make, d.Model, d.Year = []string{"Buster", "Yamarin", "Askeladden"}[i%3], "", 1995+i%30
					d.Heading = d.Make + fmt.Sprintf(" %d", 15+i%10)
					d.Class, d.AdType = []string{"Skjærgårdsjeep/Landstedsbåt", "Daycruiser", "RIB"}[i%3], 120
					d.Price = 60000 + float64(d.Year-1995)*9000 + float64(i%11)*5000
					if i%13 == 0 {
						d.AdType = 121
					}
				default:
					d.Make, d.Model, d.Year, d.Heading = "Adria", "Altea", 2000+i%25, "Adria Altea"
					d.Price = 50000 + float64(d.Year-2000)*12000
				}
				docs = append(docs, d)
			}
			first := len(db.Runs) == 0
			db.merge(docs, len(docs), true, t, 60)
			// what FINN's filters would have sorted out
			for _, r := range db.Recs {
				i, _ := strconv.Atoi(r.ID[1:]) // not Sscan: it reads "00012" as octal
				switch sh.Market {
				case "car":
					r.Body = bodies[i%len(bodies)]
					if r.DetDay == 0 && r.Sale != "new" { // what ad pages and the register would add
						today := dayNum(now)
						r.DetDay, r.Owners, r.CondRep = today, 1+i%6, i%5 == 0
						r.Price *= 1 + 0.03*float64(3-r.Owners)
						if i%3 == 0 {
							r.Service = "Service"
							r.Price *= 1.04
						}
						r.EUNext = today + (i*37)%800 - 60
						r.FirstRegNO = dayNum(time.Date(r.Year+map[bool]int{true: 4, false: 0}[i%9 == 0], 6, 1, 0, 0, 0, 0, time.Local))
						r.OwnerSince = today - (i*53)%3000
					}
				case "mc":
					r.Cls = bikes[i%len(bikes)].typ
					r.Sale = "used"
					if r.Year >= now.Year() {
						r.Sale = "new"
					}
				}
				// what the register check would have reached so far
				if (sh.Market == "car" || sh.Market == "mc") && r.Sale != "new" && r.VVDay == 0 && day == 0 { // sample ids change model from day to day
					today := dayNum(now)
					switch m := i % 10; {
					case m < 6:
						r.DetDay, r.VVDay, r.VVMake, r.VVModel = max(r.DetDay, today), today, r.Make, r.Model
						if i%25 == 0 {
							r.VVModel = "Register name " + fmt.Sprint(i%3)
						}
					case m == 6:
						r.DetDay, r.VVDay = max(r.DetDay, today), today // not in the register
					case m < 9:
						r.DetDay = max(r.DetDay, today)
						if db.Plates == nil {
							db.Plates = map[string]string{}
						}
						db.Plates[r.ID] = fmt.Sprintf("AB%05d", i)
					default:
						r.DetDay = 0 // ad page not read yet
					}
				}
			}
			k.addSummary(sh.ID, db, t, first)
		}
		db.saveFile(k.shardFile(sh.ID))
		active := 0
		for _, r := range db.Recs {
			if r.Gone == 0 {
				active++
			}
		}
		if sh.Market == "car" || sh.Market == "mc" {
			var forSale []*MarketRec
			for _, r := range db.Recs {
				if r.Gone == 0 {
					forSale = append(forSale, r)
				}
			}
			rc := regCover(forSale, db.Plates)
			sh.Reg = &rc
			dc := detailsCover(db)
			sh.Det = &dc
		}
		st, _ := os.Stat(k.shardFile(sh.ID))
		sh.LastSweep, sh.LastTry, sh.Secs, sh.Count, sh.Active, sh.Records, sh.Complete = now, now, 300+si*60, active, active, len(db.Recs), true
		if st != nil {
			sh.Bytes = st.Size()
		}
	}
	k.Cat.Shards[2].Error = "sample problem: FINN answered 429 Too Many Requests"
	k.Cat.Shards = append(k.Cat.Shards, &Shard{ID: "torget-1.93.3217", Market: "torget", Name: "Telefoner", Group: "Elektronikk"}) // switched off: must not show
	k.Save()
}

// ---------------------------------------------------------------- the walkthrough

type uiStep struct {
	name string
	fn   func(a *App)
	wait int // ticks of 0.5 s before the next step
}

func (a *App) uiSteps() []uiStep {
	var steps []uiStep
	add := func(name string, wait int, fn func(a *App)) { steps = append(steps, uiStep{name, fn, wait}) }
	setTheme := func(theme string) func(a *App) {
		return func(a *App) {
			a.st.mu.Lock()
			a.st.Config.Look.Theme = theme
			a.st.mu.Unlock()
			a.applyLook()
		}
	}
	prefix := "kuppjeger"
	if a.b != nil {
		prefix = "builder"
	}
	for _, theme := range []string{"light", "dark"} {
		theme := theme
		add("theme "+theme, 2, setTheme(theme))
		for p := range pageNames {
			p := p
			add("page "+pageNames[p], 3, func(a *App) { a.showPage(p) })
			add("capture", 1, func(a *App) {
				captureWindow(a.hwnd, fmt.Sprintf("%s-%s-%d-%s", prefix, theme, p, strings.ReplaceAll(strings.ToLower(pageNames[p]), " ", "-")))
			})
			if a.b != nil && p == bpTools { // a valuation from the sample cars
				add("value", 1, func(a *App) {
					a.showTool(0)
					db, err := loadMarketDBFile(a.b.k.shardFile("car"))
					if err != nil {
						uiNote("ERROR: no sample cars: %v", err)
						caughtErrors.Add(1)
						return
					}
					count := map[string]int{}
					var pick *MarketRec
					for _, r := range db.Recs { // the most listed make and model
						k := r.Make + "|" + r.Model
						if count[k]++; pick == nil || count[k] > count[pick.Make+"|"+pick.Model] {
							pick = r
						}
					}
					setText(a.b.val.make_, pick.Make)
					setText(a.b.val.model, pick.Model)
					setText(a.b.val.year, fmt.Sprint(pick.Year))
					setText(a.b.val.km, fmt.Sprint(pick.Km))
					a.valueEstimate()
				})
				add("capture", 4, func(a *App) {
					captureWindow(a.hwnd, fmt.Sprintf("%s-%s-%d-tools-value", prefix, theme, p))
					if r := a.b.val.res; r == nil || r.Err != "" || r.Asking <= 0 {
						msg := "no result"
						if r != nil {
							msg = r.Err
						}
						uiNote("ERROR: valuation failed: %s", msg)
						caughtErrors.Add(1)
					} else {
						uiNote("valuation: %s %s %d %d km → list at %.0f, sale %.0f, %d comparables, %d other makes", a.b.val.res.Q.Make, a.b.val.res.Q.Model, a.b.val.res.Q.Year, a.b.val.res.Q.Km, r.Asking, r.Sale, r.N, len(r.Others))
					}
					// the finder: best value among used cars under 300 000
					a.showTool(1)
					a.finderShow(FinderQuery{Market: "car", PriceTo: 300000, Rank: "value"})
					a.finderRun()
				})
				add("capture", 4, func(a *App) {
					captureWindow(a.hwnd, fmt.Sprintf("%s-%s-%d-tools-finder", prefix, theme, p))
					if r := a.b.find.res; r == nil || r.Err != "" || len(r.Rows) == 0 {
						uiNote("ERROR: finder found nothing")
						caughtErrors.Add(1)
					} else {
						for _, row := range r.Rows {
							if row.Rec.Price > 300000 || row.Expected <= 0 {
								uiNote("ERROR: finder row outside the criteria: %+v", row.Rec)
								caughtErrors.Add(1)
								break
							}
						}
						uiNote("finder: %d fit, top %s at %.0f (%+.0f %%)", r.Matched, r.Rows[0].Rec.Title, r.Rows[0].Rec.Price, r.Rows[0].Diff*100)
					}
					a.showTool(0)
				})
			}
			if a.b != nil && p == bpCollect { // the three jobs at work
				add("jobs busy", 1, func(a *App) {
					a.b.k.mu.Lock()
					a.b.k.Jobs[jobDetails] = JobNow{Cat: "Cars", Done: 120, Of: 300}
					a.b.k.Jobs[jobRegister] = JobNow{Cat: "Cars", Done: 1200, Of: 3000}
					a.b.k.mu.Unlock()
					a.refreshBuilder()
				})
				add("capture", 1, func(a *App) {
					captureWindow(a.hwnd, fmt.Sprintf("%s-%s-%d-collect-busy", prefix, theme, p))
					a.b.k.mu.Lock()
					a.b.k.Jobs = [3]JobNow{}
					a.b.k.mu.Unlock()
					a.refreshBuilder()
				})
				// the home server as the data source: a stand-in server shares a copy of the data
				add("home server", 8, func(a *App) {
					url := uiTestServer(a.b.k.Root)
					a.b.k.mu.Lock()
					a.b.k.Set.Server = url
					a.b.k.mu.Unlock()
					a.setSource(true)
				})
				add("capture", 1, func(a *App) {
					captureWindow(a.hwnd, fmt.Sprintf("%s-%s-%d-collect-server", prefix, theme, p))
					k := a.b.k
					k.mu.Lock()
					r, remote := k.Remote, k.fromServer()
					k.mu.Unlock()
					if !remote || r.Last.IsZero() || r.Err != "" || r.Status == nil || r.Got == 0 {
						uiNote("ERROR: fetching from the home server: remote %v last %v got %d err %q status %v", remote, r.Last, r.Got, r.Err, r.Status != nil)
						caughtErrors.Add(1)
					} else {
						uiNote("home server: fetched %d files, %d bytes", r.Got, r.Bytes)
					}
					a.showPage(bpSettings)
					a.showSection(3)
				})
				add("capture", 1, func(a *App) {
					captureWindow(a.hwnd, fmt.Sprintf("%s-%s-%d-settings-server", prefix, theme, p))
					a.showSection(0)
					a.showPage(bpCollect)
					a.setSource(false)
				})
			}
			if (a.b == nil && p == pgSettings) || (a.b != nil && p == bpSettings) {
				for s := 1; s < len(a.secNav); s++ {
					s := s
					add("section", 2, func(a *App) { a.showSection(s) })
					add("capture", 1, func(a *App) {
						captureWindow(a.hwnd, fmt.Sprintf("%s-%s-%d-settings-%d", prefix, theme, p, s))
					})
				}
				add("section 0", 1, func(a *App) { a.showSection(0) })
			}
			if a.b != nil && p == bpStats {
				for _, key := range []string{"shard:car", "shard:mc", "shard:boat"} {
					key := key
					add("stats "+key, 6, func(a *App) {
						for i, k := range a.b.statKeys {
							if k == key {
								sendMsg(a.statSearch, CB_SETCURSEL, uintptr(i), 0)
							}
						}
						a.refreshBuilderStats(true)
					})
					add("stats wait", 4, func(a *App) { a.refreshBuilderStats(false) })
					add("capture", 1, func(a *App) {
						captureWindow(a.hwnd, fmt.Sprintf("%s-%s-%d-statistics-%s", prefix, theme, p, strings.ReplaceAll(key, ":", "-")))
					})
					if key == "shard:car" { // like with like: the price line follows the same kind of car
						add("same car", 1, func(a *App) {
							if len(a.canvas.series) == 0 {
								uiNote("ERROR: no statistics shown for cars")
								caughtErrors.Add(1)
								return
							}
							ds := marketDataset("median", a.canvas.series, a.theme)
							v := a.canvas.series[0].V
							uiNote("same car: %q · %q · %q · %d cars", ds.Title, ds.Note, ds.Insight, v.Same.Cars)
							if ds.Title != "Price of the same kind of car" || v.Same.Cars == 0 {
								uiNote("ERROR: the price chart is not the same kind of car")
								caughtErrors.Add(1)
							}
							captureWindow(a.hwnd, fmt.Sprintf("%s-%s-%d-statistics-samecar", prefix, theme, p))
						})
					}
					if key == "shard:mc" || key == "shard:car" {
						add("pick a type", 3, func(a *App) {
							sendMsg(a.b.sc.typ, CB_SETCURSEL, 2, 0)
							a.statFilterChanged()
							uiNote("types for %s: %s", key, strings.Join(a.comboKeys[a.b.sc.typ], ", "))
						})
						add("capture", 1, func(a *App) {
							captureWindow(a.hwnd, fmt.Sprintf("%s-%s-%d-statistics-%s-type", prefix, theme, p, strings.ReplaceAll(key, ":", "-")))
						})
						add("open type list", 2, func(a *App) { sendMsg(a.b.sc.typ, CB_SHOWDROPDOWN, 1, 0) })
						add("capture", 1, func(a *App) {
							captureScreen(fmt.Sprintf("%s-%s-%d-statistics-%s-type-list", prefix, theme, p, strings.ReplaceAll(key, ":", "-")))
							sendMsg(a.b.sc.typ, CB_SHOWDROPDOWN, 0, 0)
							sendMsg(a.b.sc.typ, CB_SETCURSEL, 0, 0)
							a.statFilterChanged()
						})
					}
				}
				add("stats make", 4, func(a *App) {
					sendMsg(a.statSearch, CB_SETCURSEL, 0, 0)
					for i, k := range a.b.statKeys {
						if k == "shard:car" {
							sendMsg(a.statSearch, CB_SETCURSEL, uintptr(i), 0)
						}
					}
					sendMsg(a.statMake, CB_SETCURSEL, 1, 0)
					a.refreshBuilderStats(true)
				})
				add("capture", 1, func(a *App) { captureWindow(a.hwnd, fmt.Sprintf("%s-%s-%d-statistics-car-make", prefix, theme, p)) })
				add("stats model", 3, func(a *App) {
					sendMsg(a.statModel, CB_SETCURSEL, 2, 0) // first variant under the biggest family
					a.refreshBuilderStats(true)
					uiNote("model list: %s", strings.Join(a.comboKeys[a.statModel], ", "))
				})
				add("open model list", 2, func(a *App) { sendMsg(a.statModel, CB_SHOWDROPDOWN, 1, 0) })
				add("capture", 1, func(a *App) {
					captureScreen(fmt.Sprintf("%s-%s-%d-statistics-model-list", prefix, theme, p))
					sendMsg(a.statModel, CB_SHOWDROPDOWN, 0, 0)
				})
				addChip := func(a *App) bool {
					for _, ch := range a.canvas.chips {
						if strings.HasPrefix(ch.label, "+ Add") {
							ch.fn()
							return true
						}
					}
					uiNote("ERROR: no add-to-compare chip")
					caughtErrors.Add(1)
					return false
				}
				pickModel := func(a *App, make_ int, family string) {
					sendMsg(a.statMake, CB_SETCURSEL, uintptr(make_), 0)
					a.refreshBuilderStats(true)
					for i, k := range a.comboKeys[a.statModel] {
						if k == family {
							sendMsg(a.statModel, CB_SETCURSEL, uintptr(i), 0)
						}
					}
					a.refreshBuilderStats(true)
				}
				add("compare 1", 2, func(a *App) { pickModel(a, 1, "f:xc60"); addChip(a) })
				add("compare 2", 2, func(a *App) { pickModel(a, 1, "f:v70"); addChip(a) })
				add("compare 3", 3, func(a *App) {
					sendMsg(a.statModel, CB_SETCURSEL, 0, 0)
					sendMsg(a.statMake, CB_SETCURSEL, 2, 0)
					a.refreshBuilderStats(true)
					addChip(a)
					uiNote("comparing %d series: %v", len(a.canvas.series), a.b.compare)
					if len(a.canvas.series) != 3 {
						uiNote("ERROR: expected 3 compared series")
						caughtErrors.Add(1)
					}
				})
				add("capture", 1, func(a *App) { captureWindow(a.hwnd, fmt.Sprintf("%s-%s-%d-compare", prefix, theme, p)) })
				add("compare charts", 3, func(a *App) {
					a.setCharts(true, []string{"median", "kept", "mix", "year", "top", "cheapest"})
					a.chartFormSet("year", "line")
					a.chartFormSet("mix", "pie")
					a.svKey = ""
					a.refreshBuilderStats(true)
				})
				add("capture", 1, func(a *App) { captureWindow(a.hwnd, fmt.Sprintf("%s-%s-%d-compare-forms", prefix, theme, p)) })
				add("chart window", 4, func(a *App) {
					a.canvas.onOpen("kept")
					if len(a.chartWins) != 1 {
						uiNote("ERROR: chart window did not open")
						caughtErrors.Add(1)
					}
				})
				add("capture", 1, func(a *App) {
					if len(a.chartWins) > 0 {
						captureWindow(a.chartWins[0].h, fmt.Sprintf("%s-%s-%d-chart-window", prefix, theme, p))
					}
				})
				add("table form in window", 3, func(a *App) {
					a.chartFormSet("kept", "table")
					for _, cw := range a.chartWins {
						pInvalidateRect.Call(cw.canvas.h, 0, 0)
					}
				})
				add("capture", 1, func(a *App) {
					if len(a.chartWins) > 0 {
						captureWindow(a.chartWins[0].h, fmt.Sprintf("%s-%s-%d-chart-window-table", prefix, theme, p))
					}
					a.closeChartWindows()
					a.chartFormSet("kept", "")
					a.chartFormSet("year", "")
					a.chartFormSet("mix", "")
				})
				add("save compare view", 2, func(a *App) {
					a.saveStatView()
					uiNote("saved: %s", a.currentStatView().Name)
					a.b.compare, a.b.seriesKey = nil, ""
					a.setCharts(true, nil)
					a.refreshBuilderStats(true)
				})
				add("apply compare view", 4, func(a *App) {
					sendMsg(a.b.sc.views, CB_SETCURSEL, 1, 0)
					a.applySavedView()
					if len(a.canvas.series) != 3 {
						uiNote("ERROR: saved comparison came back with %d series", len(a.canvas.series))
						caughtErrors.Add(1)
					}
				})
				add("capture", 1, func(a *App) { captureWindow(a.hwnd, fmt.Sprintf("%s-%s-%d-compare-view", prefix, theme, p)) })
				add("end compare", 2, func(a *App) {
					sendMsg(a.b.sc.views, CB_SETCURSEL, 1, 0)
					a.deleteStatView()
					a.b.compare, a.b.seriesKey = nil, ""
					a.setCharts(true, nil)
					sendMsg(a.statMake, CB_SETCURSEL, 0, 0)
					sendMsg(a.statModel, CB_SETCURSEL, 0, 0)
					a.refreshBuilderStats(true)
				})
				add("new charts", 3, func(a *App) {
					sendMsg(a.statMake, CB_SETCURSEL, 0, 0)
					sendMsg(a.statModel, CB_SETCURSEL, 0, 0)
					a.setCharts(true, []string{"range", "heat", "kept", "median", "mix", "dom"})
					a.svKey = ""
					a.refreshBuilderStats(true)
				})
				add("capture", 1, func(a *App) { captureWindow(a.hwnd, fmt.Sprintf("%s-%s-%d-new-charts", prefix, theme, p)) })
				add("hover", 2, func(a *App) {
					c := a.canvas
					for _, hv := range c.hovers {
						if strings.Contains(hv.tip, "middle half") {
							c.tip, c.tipX, c.tipY = hv.tip, (hv.r.Left+hv.r.Right)/2, (hv.r.Top+hv.r.Bottom)/2
							pInvalidateRect.Call(c.h, 0, 0)
							uiNote("tip: %q", hv.tip)
							return
						}
					}
					uiNote("ERROR: no hover tip on the range chart (%d spots)", len(c.hovers))
					caughtErrors.Add(1)
				})
				add("capture", 1, func(a *App) {
					captureWindow(a.hwnd, fmt.Sprintf("%s-%s-%d-hover", prefix, theme, p))
					a.canvas.tip = ""
				})
				add("click a year", 3, func(a *App) {
					for _, hv := range a.canvas.hovers {
						if hv.click != nil && strings.HasPrefix(hv.tip, "'1") {
							hv.click()
							break
						}
					}
					f := a.readStatFilter()
					uiNote("after clicking a year: %d–%d", f.YearFrom, f.YearTo)
					if f.YearFrom == 0 || f.YearFrom != f.YearTo {
						uiNote("ERROR: clicking a model year did not filter")
						caughtErrors.Add(1)
					}
				})
				add("capture", 1, func(a *App) { captureWindow(a.hwnd, fmt.Sprintf("%s-%s-%d-clicked-year", prefix, theme, p)) })
				add("click private", 3, func(a *App) {
					for _, hv := range a.canvas.hovers {
						if hv.click != nil && strings.HasPrefix(hv.tip, "Used, private") {
							hv.click()
							break
						}
					}
					if a.readStatFilter().Segment != "private" {
						uiNote("ERROR: clicking 'Used, private' did not filter")
						caughtErrors.Add(1)
					}
					for _, ch := range a.canvas.chips {
						if strings.HasPrefix(ch.label, "✕ Clear") {
							ch.fn()
						}
					}
					f := a.readStatFilter()
					f.Segment = ""
					a.setStatFilter(f)
					a.statFilterChanged()
					a.setCharts(true, nil)
					a.refreshBuilderStats(true)
				})
				add("scales", 3, func(a *App) {
					a.setCharts(true, []string{"median", "year", "range", "km", "active", "kept"})
					a.chartScaleSet("median", ChartScale{Mode: "zero"})
					a.chartScaleSet("year", ChartScale{Mode: "fixed", Min: 0, Max: 500000})
					a.chartScaleSet("range", ChartScale{Mode: "log"})
					a.chartScaleSet("km", ChartScale{Mode: "zoom"})
					sendMsg(a.statMake, CB_SETCURSEL, 0, 0)
					sendMsg(a.statModel, CB_SETCURSEL, 0, 0)
					a.svKey = ""
					a.refreshBuilderStats(true)
				})
				add("capture", 1, func(a *App) {
					captureWindow(a.hwnd, fmt.Sprintf("%s-%s-%d-scales", prefix, theme, p))
					for _, id := range []string{"median", "year", "range", "km"} {
						a.chartScaleSet(id, ChartScale{})
					}
					a.setCharts(true, nil)
				})
				add("combine models", 3, func(a *App) {
					sendMsg(a.statMake, CB_SETCURSEL, 1, 0) // Volvo
					a.refreshBuilderStats(true)
					before := map[string]int{}
					for _, g := range a.b.sc.lastModels {
						before[g.Key] = g.Count
					}
					a.combineModels(a.b.sc.lastMake, "v70", "xc60", "V70", "XC60")
					after := map[string]int{}
					for _, g := range a.b.sc.lastModels {
						after[g.Key] = g.Count
					}
					uiNote("combine V70 into XC60: before %d+%d, after xc60 %d, v70 %d", before["f:xc60"], before["f:v70"], after["f:xc60"], after["f:v70"])
					// a listing or two may change between "odd price" and normal when its model group changes
					if sum := before["f:xc60"] + before["f:v70"]; after["f:v70"] != 0 || abs(after["f:xc60"]-sum) > sum/50+1 {
						uiNote("ERROR: combining models did not add up")
						caughtErrors.Add(1)
					}
				})
				add("capture", 1, func(a *App) { captureWindow(a.hwnd, fmt.Sprintf("%s-%s-%d-combined", prefix, theme, p)) })
				add("split again", 3, func(a *App) {
					a.splitModel(a.b.sc.lastMake, "v70", "V70")
					found := false
					for _, g := range a.b.sc.lastModels {
						found = found || g.Key == "f:v70"
					}
					if !found {
						uiNote("ERROR: splitting did not bring V70 back")
						caughtErrors.Add(1)
					}
					sendMsg(a.statMake, CB_SETCURSEL, 0, 0)
					sendMsg(a.statModel, CB_SETCURSEL, 0, 0)
					a.refreshBuilderStats(true)
				})
				add("care charts", 3, func(a *App) {
					sendMsg(a.statMake, CB_SETCURSEL, 0, 0)
					sendMsg(a.statModel, CB_SETCURSEL, 0, 0)
					a.setCharts(true, []string{"owners", "service", "condrep", "eu", "import", "ownedfor"})
					a.svKey = ""
					a.refreshBuilderStats(true)
					if len(a.canvas.series) > 0 && len(a.canvas.series[0].V.Care) < 5 {
						uiNote("ERROR: care comparisons missing: %d", len(a.canvas.series[0].V.Care))
						caughtErrors.Add(1)
					}
				})
				add("capture", 1, func(a *App) {
					captureWindow(a.hwnd, fmt.Sprintf("%s-%s-%d-care", prefix, theme, p))
					a.setCharts(true, []string{"register", "active", "year"})
					a.svKey = ""
					a.refreshBuilderStats(true)
					if len(a.canvas.series) > 0 && a.canvas.series[0].V.Reg.Checked() == 0 {
						uiNote("ERROR: register coverage missing")
						caughtErrors.Add(1)
					}
				})
				add("capture", 1, func(a *App) {
					captureWindow(a.hwnd, fmt.Sprintf("%s-%s-%d-register", prefix, theme, p))
					// the user's own statistics
					a.b.k.mu.Lock()
					a.b.k.Set.CustomStats = []CustomStat{
						{ID: "t1", Measure: "perkm", Split: "year", Name: defaultStatName("perkm", "year")},
						{ID: "t2", Measure: "peryear", Split: "make", Name: defaultStatName("peryear", "make")},
						{ID: "t3", Measure: "kmyear", Split: "seller", Name: "How far they are driven"},
						{ID: "t4", Measure: "perkm", Split: "none", Name: defaultStatName("perkm", "none")},
						{ID: "t5", Measure: "price", Split: "owners", Name: defaultStatName("price", "owners")},
						{ID: "t6", Measure: "days", Split: "kmband", Name: defaultStatName("days", "kmband")},
						{ID: "t7", Measure: "price", Split: "x:km", Name: "Price against kilometres"},
						{ID: "t8", Measure: "count", Split: "x:hp", Name: "How many by horsepower"},
						{ID: "t9", Measure: "price", Split: "x:age", Name: "Price against age", XMin: 0, XMax: 20},
					}
					setUserStats(a.b.k.Set.CustomStats)
					a.b.k.mu.Unlock()
					a.setCharts(true, []string{"u:t1", "u:t2", "u:t3", "u:t4", "u:t5", "u:t6"})
					a.svKey = ""
					a.refreshBuilderStats(true)
					if len(a.canvas.series) > 0 {
						if r := a.canvas.series[0].V.Custom["t1"]; r == nil || len(r.Labels) == 0 {
							uiNote("ERROR: own statistic missing: %+v", r)
							caughtErrors.Add(1)
						}
					}
				})
				add("capture", 1, func(a *App) {
					captureWindow(a.hwnd, fmt.Sprintf("%s-%s-%d-own", prefix, theme, p))
					// X and Y: dots against km and age, intervals of horsepower
					a.setCharts(true, []string{"u:t7", "u:t9", "u:t8", "km"})
					a.svKey = ""
					a.refreshBuilderStats(true)
				})
				add("capture", 2, func(a *App) {
					captureWindow(a.hwnd, fmt.Sprintf("%s-%s-%d-xy", prefix, theme, p))
					if len(a.canvas.series) > 0 {
						if r := a.canvas.series[0].V.Custom["t7"]; r == nil || len(r.Points) < 10 || len(r.Trend) < 3 {
							uiNote("ERROR: dots chart has no dots or trend: %v", r != nil)
							caughtErrors.Add(1)
						}
					}
					// the chart menu's "picture" and "remove" (the menu itself waits for a click)
					if len(a.canvas.cards) > 0 {
						img, hbm := a.canvas.capture(a.canvas.cards[0].r)
						if img == nil || hbm == 0 {
							uiNote("ERROR: chart picture failed")
							caughtErrors.Add(1)
						} else {
							pDeleteObject.Call(hbm)
							var buf bytes.Buffer
							png.Encode(&buf, img)
							os.WriteFile(filepath.Join(uiTestDir, fmt.Sprintf("%s-%s-%d-chart-picture.png", prefix, theme, p)), buf.Bytes(), 0o644)
						}
						a.canvas.removeChart("km")
						// fold the filter row and arrange the page
						a.foldStatFilters()
						a.arrangeStats()
						if containsStr(a.currentCharts(true), "km") {
							uiNote("ERROR: remove from page did not remove the chart")
							caughtErrors.Add(1)
						}
					} else {
						uiNote("ERROR: no chart cards recorded")
						caughtErrors.Add(1)
					}
					// the dashboard, with one of the own statistics on it
					a.openDashboard()
					if a.dash == nil {
						uiNote("ERROR: dashboard did not open")
						caughtErrors.Add(1)
						return
					}
					a.addTile("u:t1")
				})
				add("drag on Statistics", 1, func(a *App) {
					captureWindow(a.hwnd, fmt.Sprintf("%s-%s-%d-stats-arrange", prefix, theme, p))
					c, g := a.canvas, a.canvas.grid
					if g == nil || !g.edit || g.colW == 0 {
						uiNote("ERROR: Statistics page not in arrange mode")
						caughtErrors.Add(1)
						return
					}
					// drag the first number tile one column right with the mouse messages
					t0 := g.get()[0]
					x := int32(float64(t0.X)*g.colW + g.colW/2)
					y := int32(g.gridTop - g.scroll + t0.Y*g.rowH + g.rowH/2)
					to := x + int32(g.colW)
					lp := func(x, y int32) uintptr { return uintptr(uint32(uint16(y))<<16 | uint32(uint16(x))) }
					sendMsg(c.h, wmLButtonDown, 1, lp(x, y))
					sendMsg(c.h, WM_MOUSEMOVE, 1, lp(to, y))
					sendMsg(c.h, WM_LBUTTONUP, 0, lp(to, y))
					if got := g.get()[0]; got.X != t0.X+1 {
						uiNote("ERROR: dragging on the Statistics page did not move the tile: %+v → %+v", t0, got)
						caughtErrors.Add(1)
					}
				})
				add("capture", 1, func(a *App) {
					captureWindow(a.hwnd, fmt.Sprintf("%s-%s-%d-stats-moved", prefix, theme, p))
					a.arrangeStats()
					a.foldStatFilters()
					a.resetStatsLayout()
				})
				add("capture", 2, func(a *App) {
					if a.dash == nil {
						return
					}
					captureWindow(a.dash.h, fmt.Sprintf("%s-%s-%d-dashboard", prefix, theme, p))
					if len(a.dash.canvas.series) == 0 {
						uiNote("ERROR: dashboard shows nothing")
						caughtErrors.Add(1)
					}
					a.dash.grid.edit = true
					pInvalidateRect.Call(a.dash.canvas.h, 0, 0)
				})
				add("drag a tile", 1, func(a *App) {
					dw := a.dash
					if dw == nil || dw.grid.colW == 0 {
						uiNote("ERROR: dashboard not painted")
						caughtErrors.Add(1)
						return
					}
					// drag "For sale now" (top left) two columns right, with the mouse messages
					t0 := a.dashboard().Tiles[0]
					x := int32(float64(t0.X)*dw.grid.colW + dw.grid.colW/2)
					y := int32(dw.grid.gridTop + dw.grid.rowH/2)
					to := x + int32(2*dw.grid.colW)
					lp := func(x, y int32) uintptr { return uintptr(uint32(uint16(y))<<16 | uint32(uint16(x))) }
					sendMsg(dw.canvas.h, wmLButtonDown, 1, lp(x, y))
					sendMsg(dw.canvas.h, WM_MOUSEMOVE, 1, lp((x+to)/2, y))
					sendMsg(dw.canvas.h, WM_MOUSEMOVE, 1, lp(to, y))
					sendMsg(dw.canvas.h, WM_LBUTTONUP, 0, lp(to, y))
					tiles := a.dashboard().Tiles
					if tiles[0].X != t0.X+2 {
						uiNote("ERROR: drag did not move the tile: %+v -> %+v", t0, tiles[0])
						caughtErrors.Add(1)
					}
					for i := range tiles {
						for j := range tiles {
							if i != j && tiles[i].overlaps(tiles[j]) {
								uiNote("ERROR: tiles overlap after drag: %+v %+v", tiles[i], tiles[j])
								caughtErrors.Add(1)
							}
						}
					}
					uiNote("dragged %s to column %d", t0.ID, tiles[0].X)
				})
				add("capture", 1, func(a *App) {
					if a.dash != nil {
						captureWindow(a.dash.h, fmt.Sprintf("%s-%s-%d-dashedit", prefix, theme, p))
						a.dash.grid.edit = false
						pDestroyWindow.Call(a.dash.h)
					}
					a.b.k.mu.Lock()
					a.b.k.Set.CustomStats, a.b.k.Set.Dashboards = nil, nil
					setUserStats(nil)
					a.b.k.mu.Unlock()
					a.setCharts(true, nil)
				})
				add("private sellers", 3, func(a *App) {
					sendMsg(a.b.sc.seg, CB_SETCURSEL, 1, 0)
					a.statFilterChanged()
					uiNote("info line: %s", getText(a.sweepInfo))
				})
				add("capture", 1, func(a *App) { captureWindow(a.hwnd, fmt.Sprintf("%s-%s-%d-statistics-private", prefix, theme, p)) })
				add("nine charts", 3, func(a *App) {
					var ids []string
					for _, mc := range marketCharts[:maxCharts] {
						ids = append(ids, mc.ID)
					}
					a.setCharts(true, ids)
					a.svKey = ""
					a.refreshBuilderStats(true)
				})
				add("capture", 1, func(a *App) { captureWindow(a.hwnd, fmt.Sprintf("%s-%s-%d-statistics-9-charts", prefix, theme, p)) })
				add("other charts", 3, func(a *App) {
					a.setCharts(true, []string{"mix", "top", "cheapest", "kept", "kmband", "weekday"})
					sendMsg(a.statModel, CB_SETCURSEL, 0, 0)
					a.svKey = ""
					a.refreshBuilderStats(true)
				})
				add("capture", 1, func(a *App) { captureWindow(a.hwnd, fmt.Sprintf("%s-%s-%d-statistics-more-charts", prefix, theme, p)) })
				add("type years", 4, func(a *App) {
					setText(a.b.sc.yFrom, "2012") // goes through the edit-box timer like typing
					setText(a.b.sc.yTo, "2018")
				})
				add("save view", 2, func(a *App) {
					a.saveStatView()
					uiNote("saved view: %s", a.currentStatView().Name)
				})
				add("reset filter", 3, func(a *App) {
					a.setStatFilter(StatFilter{})
					a.statFilterChanged()
					a.setCharts(true, nil)
					a.refreshBuilderStats(true)
				})
				add("apply saved view", 4, func(a *App) {
					sendMsg(a.b.sc.views, CB_SETCURSEL, 1, 0)
					a.applySavedView()
					f := a.readStatFilter()
					if f.YearFrom != 2012 || f.YearTo != 2018 || f.Segment != "private" {
						uiNote("ERROR: saved view did not come back: %+v", f)
						caughtErrors.Add(1)
					}
				})
				add("capture", 1, func(a *App) { captureWindow(a.hwnd, fmt.Sprintf("%s-%s-%d-statistics-saved-view", prefix, theme, p)) })
				add("clean up", 2, func(a *App) {
					sendMsg(a.b.sc.views, CB_SETCURSEL, 1, 0)
					a.deleteStatView()
					a.setStatFilter(StatFilter{})
					a.statFilterChanged()
					a.setCharts(true, nil)
					sendMsg(a.statMake, CB_SETCURSEL, 0, 0)
					a.refreshBuilderStats(true)
				})
			}
		}
		if a.b == nil {
			add("open search window", 12, func(a *App) {
				a.showPage(pgSearches)
				a.openBuilder("t1")
			})
			add("capture", 1, func(a *App) {
				if activeBuilder != nil {
					captureWindow(activeBuilder.h, fmt.Sprintf("%s-%s-search-window", prefix, theme))
				} else {
					uiNote("ERROR: the search window did not open")
					caughtErrors.Add(1)
				}
			})
			add("pick a filter", 4, func(a *App) {
				if b := activeBuilder; b != nil && len(b.filters.rows) > 1 {
					b.showEditor(b.filters.rows[1].Key)
				}
			})
			add("capture", 1, func(a *App) {
				if activeBuilder != nil {
					captureWindow(activeBuilder.h, fmt.Sprintf("%s-%s-search-window-filter", prefix, theme))
				}
			})
			add("close search window", 2, func(a *App) {
				if activeBuilder != nil {
					activeBuilder.close()
				}
			})
		}
	}
	add("text size 125%", 3, func(a *App) {
		a.st.mu.Lock()
		a.st.Config.Look.TextSize, a.st.Config.Look.Density = 125, "roomy"
		a.st.mu.Unlock()
		a.applyLook()
		a.showPage(0)
	})
	add("capture", 1, func(a *App) { captureWindow(a.hwnd, prefix+"-dark-textsize-125") })
	add("done", 1, func(a *App) {
		uiNote("walkthrough finished; caught errors: %d", caughtErrors.Load())
		a.exit()
	})
	return steps
}

// startUITest runs the walkthrough on the window's own timer.
func (a *App) startUITest() {
	steps := a.uiSteps()
	i, wait := 0, 4
	uiNote("start: %d steps, mode %s, version %s", len(steps), map[bool]string{true: "data builder", false: "kuppjeger"}[a.b != nil], appVersion)
	a.uiTick = func() {
		if wait > 0 {
			wait--
			return
		}
		if i >= len(steps) {
			return
		}
		s := steps[i]
		i++
		if s.name != "capture" {
			uiNote("step %d: %s", i, s.name)
		}
		func() {
			defer func() {
				if r := recover(); r != nil {
					reportPanic("ui test step "+s.name, r)
				}
			}()
			s.fn(a)
		}()
		wait = s.wait
	}
	pSetTimer.Call(a.hwnd, timerUITest, 500, 0)
	// hard limit: a frozen window is reported and the test ends
	go func() {
		time.Sleep(6 * time.Minute)
		buf := make([]byte, 1<<20)
		n := runtime.Stack(buf, true)
		uiNote("TIMEOUT – the walkthrough did not finish. Goroutines:\r\n%s", strings.ReplaceAll(string(buf[:n]), "\n", "\r\n"))
		os.Exit(3)
	}()
}

// finishUITest ends the process with an exit code that tells the test machine how it went.
func finishUITest() {
	code := 0
	if caughtErrors.Load() > 0 {
		code = 1
	}
	uiNote("exit code %d", code)
	os.Exit(code)
}

// uiTestServer starts a stand-in home server that shares a copy of the data
// in root (with one shard made different, so the fetch has work to do).
func uiTestServer(root string) string {
	dir, _ := os.MkdirTemp("", "ml-server-")
	for _, sub := range []string{"", "shards", "summary"} {
		os.MkdirAll(filepath.Join(dir, sub), 0o755)
		ents, _ := os.ReadDir(filepath.Join(root, sub))
		for _, e := range ents {
			if e.IsDir() || e.Name() == "builder.json" {
				continue
			}
			if b, err := os.ReadFile(filepath.Join(root, sub, e.Name())); err == nil {
				os.WriteFile(filepath.Join(dir, sub, e.Name()), b, 0o644)
			}
		}
	}
	if db, err := loadMarketDBFile(filepath.Join(dir, "shards", "car.json.gz")); err == nil {
		db.saveFile(filepath.Join(dir, "shards", "car.json.gz"))
	}
	mux := http.NewServeMux()
	remoteFileRoutes(mux, dir, "uitest1234")
	mux.HandleFunc("/v1/status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON200(w, 200, EngineStatus{Version: "uitest1234", Note: "Scans are up to date.", PaceMs: 2000, VegvesenKey: true, VegvesenToday: 4200,
			DiskFreeBytes: 90 << 30, Jobs: []EngineJob{{Job: "details", Cat: "Cars", Done: 140, Of: 300}, {Job: "register", Cat: "MC", Done: 300, Of: 600}}})
	})
	srv := httptest.NewServer(mux)
	return srv.URL
}
