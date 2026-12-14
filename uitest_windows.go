//go:build windows

package main

import (
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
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
		{ID: "torget-1.93.3217", Market: "torget", Group: "Elektronikk og hvitevarer", Name: "Telefoner og tilbehør", URL: "https://www.finn.no/recommerce/forsale/search?sub_category=1.93.3217&trade_type=1", Expected: 900},
		{ID: "torget-1.93.3218", Market: "torget", Group: "Elektronikk og hvitevarer", Name: "Data", URL: "https://www.finn.no/recommerce/forsale/search?sub_category=1.93.3218&trade_type=1", Expected: 600},
		{ID: "torget-1.76.8", Market: "torget", Group: "Antikviteter og kunst", Name: "Malerier", URL: "https://www.finn.no/recommerce/forsale/search?sub_category=1.76.8&trade_type=1", Expected: 300},
		{ID: "car", Market: "car", Group: "Vehicles", Name: "Cars", URL: "https://www.finn.no/mobility/search/car", Expected: 1200},
		{ID: "boat", Market: "boat", Group: "Vehicles", Name: "Boats", URL: "https://www.finn.no/mobility/search/boat", Expected: 400},
	}
	k.Set.Off["boat"] = true
	// messy, seller-typed names like the real MC and boat data
	makes := []struct{ mk, md string }{{"Volvo", "V70"}, {"Volvo", "XC60"}, {"VOLVO", "XC 60 D4 *** NY SERVICE ***"}, {"Volvo", "V70 2.4 D5"},
		{"Volvo", "V70 Cross Country"}, {"Volvo", "XC60 - Kampanje!"}, {"Toyota", "RAV4"}, {"Tesla", "Model 3"}, {"Volkswagen", "Golf"}, {"Volkswagen", "Golf GTI"}}
	for si, sh := range k.Cat.Shards[:4] {
		db := &MarketDB{SweepID: sh.ID, Path: searchPath(sh.URL), Recs: map[string]*MarketRec{}}
		n := []int{900, 600, 300, 1200}[si]
		for day := 20; day >= 0; day-- {
			t := now.AddDate(0, 0, -day)
			var docs []Doc
			for i := 0; i < n; i++ {
				if (i+day)%37 == 0 { // some sell, some are new
					continue
				}
				id := fmt.Sprintf("%d%05d", si+1, i+(20-day)*3)
				base := []float64{3500, 6000, 2500, 180000}[si]
				d := Doc{ID: id, Heading: fmt.Sprintf("Sample %d", i), Price: base * (0.4 + float64((i*7919)%100)/80), PriceUnit: "kr", Location: "Bergen"}
				if sh.Market == "car" {
					m := makes[i%len(makes)]
					d.Make, d.Model, d.Year, d.Mileage = m.mk, m.md, 2006+i%18, 10000+(i*3571)%250000
					d.Price = 380000 - float64(2024-d.Year)*16000 - float64(d.Mileage)*0.4 + float64(i%13)*3000
					if d.Price < 15000 {
						d.Price = 15000
					}
					d.Heading = m.mk + " " + m.md
					d.Location = []string{"Bergen", "Oslo", "Trondheim", "Stavanger", "Tromsø"}[i%5]
					d.DealerSegment = "Privat"
					if i%3 == 0 {
						d.DealerSegment = "Forhandler"
					}
					if i%11 == 0 { // new from a dealer
						d.Year, d.Mileage, d.DealerSegment, d.Price = now.Year(), 0, "Forhandler", 520000+float64(i%7)*10000
					}
					if i%97 == 0 { // a leasing price that must be left out
						d.Heading, d.Price = m.mk+" "+m.md+" *LEASING*", 2990
					}
				}
				docs = append(docs, d)
			}
			first := len(db.Runs) == 0
			db.merge(docs, len(docs), true, t, 60)
			k.addSummary(sh.ID, db, t, first)
		}
		db.saveFile(k.shardFile(sh.ID))
		active := 0
		for _, r := range db.Recs {
			if r.Gone == 0 {
				active++
			}
		}
		st, _ := os.Stat(k.shardFile(sh.ID))
		sh.LastSweep, sh.LastTry, sh.Secs, sh.Count, sh.Active, sh.Records, sh.Complete = now, now, 300+si*60, active, active, len(db.Recs), true
		if st != nil {
			sh.Bytes = st.Size()
		}
	}
	k.Cat.Shards[2].Error = "sample problem: FINN answered 429 Too Many Requests"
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
				for _, key := range []string{"shard:car", "shard:torget-1.93.3217"} {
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
