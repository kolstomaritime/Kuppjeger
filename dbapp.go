//go:build windows

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unsafe"
)

// Markedsloggen: the same program started with --databuilder.

const (
	bpOverview = iota
	bpCollect
	bpStats
	bpTools
	bpSettings
	bpLog
)

var builderPages = []string{"Overview", "Collect", "Statistics", "Tools", "Settings", "Log"}

type builderUI struct {
	k *KDB

	// the home server as the data source
	serverPoke chan struct{}
	fetchAsked bool           // "Fetch now" was pressed (with k.mu)
	localOnly  []uintptr      // Collect page controls for collecting on this PC
	serverOnly []uintptr      // … and for the home server
	ovLocal    []uintptr      // Overview buttons that collect here
	updWait    *UpdatePackage // an update waiting for the category being collected
	val        *valueUI       // Tools › Value
	find       *finderUI      // Tools › Best value finder

	ov     *ListView
	ovInfo uintptr

	tree        uintptr
	treeIDs     []string // index (tree lParam) → shard id
	groupKids   map[uintptr][]uintptr
	groupOf     map[uintptr]uintptr // shard node → group node
	building    bool
	colStatus   uintptr
	colNext     uintptr
	jobs        *StatsCanvas // the Scan / Details / Register check rows
	awake       uintptr
	btnPause    uintptr
	pace        uintptr
	anyTime     uintptr
	details     uintptr
	fromH, toH  uintptr
	refreshH    uintptr
	statKeys    []string
	cacheID     string
	cacheDB     *MarketDB
	loadingID   string
	rows        []ShardRow
	rowsAt      time.Time
	rowsSig     string
	exeStamp    time.Time
	sc          statControls
	compare     []SeriesSpec // compared selections (in the category compareIn)
	compareIn   string
	seriesKey   string // cache for the compared series
	seriesCache []seriesView
	restartWait bool
}

var paceChoices = []int{1000, 2000, 3000, 4000, 6000}
var refreshChoices = []int{12, 24, 48, 72, 168}

func (a *App) buildBuilder() {
	b := a.b
	for i, name := range pageNames {
		i := i
		a.nav = append(a.nav, a.ctl(-1, -1, kNav, "BUTTON", name, BS_OWNERDRAW, 0, a.id(func() { a.showPage(i) })))
	}
	a.statusL = a.role(a.ctl(-1, -1, kStatic, "STATIC", "", SS_LEFT|SS_CENTERIMAGE|SS_ENDELLIPSIS, 0, 0), rolePanel)
	a.statusM = a.role(a.ctl(-1, -1, kStatic, "STATIC", "", SS_LEFT|SS_CENTERIMAGE|SS_ENDELLIPSIS, 0, 0), rolePanel)
	a.statusR = a.role(a.ctl(-1, -1, kStatic, "STATIC", "", SS_RIGHT|SS_CENTERIMAGE, 0, 0), rolePanel)

	row := func(w int, left, right []uintptr, bw int) int {
		y := a.top()
		x := a.px(14)
		for _, h := range left {
			moveWin(h, x, y, a.px(bw), a.px(30))
			x += a.px(bw) + a.px(8)
		}
		rx := w - a.px(14)
		for i := len(right) - 1; i >= 0; i-- {
			rx -= a.px(bw)
			moveWin(right[i], rx, y, a.px(bw), a.px(30))
			rx -= a.px(8)
		}
		return y + a.px(30)
	}

	// Overview
	b.ovInfo = a.label(bpOverview, "", true)
	bStat := a.button(bpOverview, "Statistics", func() { a.builderStatsFor(b.ov.Selected()) })
	bNow := a.button(bpOverview, "Collect now", func() { a.collectNow(b.ov.Selected()) })
	b.ovLocal = []uintptr{bNow}
	bExp := a.button(bpOverview, "Export to CSV", func() { a.exportShard(b.ov.Selected()) })
	bFolder := a.button(bpOverview, "Open data folder", func() { shellOpen(b.k.Root) })
	bCols := a.button(bpOverview, "Columns…", func() { a.columnsMenu(b.ov) })
	b.ov = a.newListView(bpOverview, "builder", []Col{{"Category", 230, false}, {"Group", 170, false}, {"For sale", 80, true}, {"Register checked", 150, true}, {"New 7 d", 70, true},
		{"Sold 7 d", 70, true}, {"Median", 90, true}, {"Days on FINN", 90, true}, {"Collected", 120, false}, {"Time", 60, true}, {"Size", 70, true}, {"Status", 180, false}}, 2, true)
	a.layouts[bpOverview] = func(w, h int) {
		a.serverMode()
		y := row(w, []uintptr{bStat, bNow, bExp}, []uintptr{bFolder, bCols}, 130)
		moveWin(b.ovInfo, a.px(14), y+a.px(8), w-a.px(28), a.px(22))
		ly := y + a.px(36)
		moveWin(b.ov.h, a.px(14), ly, w-a.px(28), h-ly-a.px(10))
	}

	// Collect
	b.tree = a.ctl(bpCollect, -1, kTree, "SysTreeView32", "", WS_TABSTOP|WS_VSCROLL|TVS_HASBUTTONS|TVS_LINESATROOT|TVS_SHOWSELALWAYS|TVS_FULLROWSELECT, WS_EX_CLIENTEDGE, 0)
	style, _, _ := pGetWindowLongPtrW.Call(b.tree, ^uintptr(15))
	pSetWindowLongPtrW.Call(b.tree, ^uintptr(15), style|TVS_CHECKBOXES)
	sendMsg(b.tree, TVM_SETEXTENDEDSTYLE, TVS_EX_DOUBLEBUFFER, TVS_EX_DOUBLEBUFFER)
	themeControl(b.tree, kTree, a.theme)
	treeHint := a.label(bpCollect, "Tick the categories to collect. New categories FINN adds are collected automatically.", true)
	bAll := a.button(bpCollect, "Tick all", func() { a.tickAll(true) })
	bNone := a.button(bpCollect, "Untick all", func() { a.tickAll(false) })
	bDisc := a.button(bpCollect, "Refresh category list", func() {
		safeGo("reading categories", func() {
			if err := b.k.Discover(); err != nil {
				b.k.logf("%v", err)
			}
			postResult(a.hwnd, func() { a.fillTree() })
		})
	})
	b.colStatus = a.ctl(bpCollect, -1, kStatic, "STATIC", "", SS_LEFT|SS_ENDELLIPSIS, 0, 0)
	sendMsg(b.colStatus, WM_SETFONT, a.big, 1)
	a.role(b.colStatus, roleHeading)
	b.colNext = a.label(bpCollect, "", true)
	b.jobs = a.newCanvas(bpCollect)
	b.jobs.custom = a.paintJobs
	b.btnPause = a.button(bpCollect, "Pause collecting", func() { a.togglePause() })
	bSkip := a.button(bpCollect, "Skip this category", func() { b.k.Skip() })
	bSel := a.button(bpCollect, "Scan selected now", func() { a.collectNow(a.treeSelected()) })
	lPace := a.label(bpCollect, "Read one page every", false)
	b.pace = a.combo(bpCollect, -1, []string{"1 second (fast)", "2 seconds (normal)", "3 seconds", "4 seconds (gentle)", "6 seconds"}, func() { a.builderSettingsChanged() })
	var anyLbl uintptr
	b.anyTime, anyLbl = a.checkbox(bpCollect, -1, "Collect at any time of day", func() { a.builderSettingsChanged() })
	var detLbl uintptr
	b.details, detLbl = a.checkbox(bpCollect, -1, "Details: read each used listing's ad page once (owners, EU-kontroll, plate number)", func() { a.builderSettingsChanged() })
	var awakeLbl uintptr
	b.awake, awakeLbl = a.checkbox(bpCollect, -1, "Keep the PC awake while collecting (the screen may still turn off; closing a laptop lid still sleeps it)", func() { a.builderSettingsChanged() })
	lFrom := a.label(bpCollect, "Otherwise only from", false)
	var hours []string
	for h := 0; h < 24; h++ {
		hours = append(hours, fmt.Sprintf("%02d:00", h))
	}
	b.fromH = a.combo(bpCollect, -1, hours, func() { a.builderSettingsChanged() })
	lTo := a.label(bpCollect, "to", false)
	b.toH = a.combo(bpCollect, -1, hours, func() { a.builderSettingsChanged() })
	lRef := a.label(bpCollect, "Scan each category again", false)
	b.refreshH = a.combo(bpCollect, -1, []string{"every 12 hours", "every day", "every 2 days", "every 3 days", "every week"}, func() { a.builderSettingsChanged() })
	bFetch := a.button(bpCollect, "Fetch now", func() { a.fetchNow() })
	bSrvPage := a.button(bpCollect, "Open the server's status page", func() {
		b.k.mu.Lock()
		addr := b.k.Set.Server
		b.k.mu.Unlock()
		shellOpen(normServer(addr) + "/v1/status")
	})
	bSrvSet := a.button(bpCollect, "Data source settings…", func() { a.showPage(bpSettings); a.showSection(3) })
	srvHint := a.label(bpCollect, "The home server collects day and night: scans, ad pages and register checks. This PC fetches the new data and keeps a copy, so statistics, tools and the dashboard work as before – also when the server can't be reached. Your charts, dashboards and settings stay on this PC. Which categories the server collects is set on the server.", true)
	b.serverOnly = []uintptr{bFetch, bSrvPage, bSrvSet, srvHint}
	b.localOnly = []uintptr{treeHint, b.tree, bAll, bNone, bDisc, b.btnPause, bSkip, bSel, lPace, b.pace, b.anyTime, anyLbl, lFrom, b.fromH, lTo, b.toH, lRef, b.refreshH, b.details, detLbl, b.awake, awakeLbl}
	a.layouts[bpCollect] = func(w, h int) {
		y := a.top()
		tw := a.px(430)
		if a.serverMode() { // nothing to tick or tune here: the server collects
			x, rw := a.px(14), w-a.px(28)
			moveWin(b.colStatus, x, y, rw, a.px(30))
			moveWin(b.colNext, x, y+a.px(36), rw, a.px(22))
			moveWin(b.jobs.h, x, y+a.px(62), min(rw, a.px(860)), a.px(3*jobRowH+2*jobGap))
			by := y + a.px(62+3*jobRowH+2*jobGap+12)
			moveWin(bFetch, x, by, a.px(130), a.px(30))
			moveWin(bSrvPage, x+a.px(138), by, a.px(240), a.px(30))
			moveWin(bSrvSet, x+a.px(386), by, a.px(190), a.px(30))
			moveWin(srvHint, x, by+a.px(44), min(rw, a.px(860)), a.px(70))
			return
		}
		moveWin(treeHint, a.px(14), y, tw, a.px(40))
		moveWin(b.tree, a.px(14), y+a.px(44), tw, h-y-a.px(44)-a.px(52))
		moveWin(bAll, a.px(14), h-a.px(44), a.px(110), a.px(30))
		moveWin(bNone, a.px(132), h-a.px(44), a.px(110), a.px(30))
		moveWin(bDisc, a.px(250), h-a.px(44), a.px(194), a.px(30))
		x := a.px(14) + tw + a.px(28)
		rw := w - x - a.px(14)
		moveWin(b.colStatus, x, y, rw, a.px(30))
		moveWin(b.colNext, x, y+a.px(36), rw, a.px(22))
		moveWin(b.jobs.h, x, y+a.px(62), min(rw, a.px(760)), a.px(3*jobRowH+2*jobGap))
		by := y + a.px(62+3*jobRowH+2*jobGap+12)
		moveWin(b.btnPause, x, by, a.px(170), a.px(30))
		moveWin(bSkip, x+a.px(178), by, a.px(170), a.px(30))
		moveWin(bSel, x+a.px(356), by, a.px(190), a.px(30))
		sy := by + a.px(46)
		moveWin(lPace, x, sy+a.px(4), a.px(200), a.px(22))
		moveWin(b.pace, x+a.px(210), sy, a.px(220), a.px(300))
		moveWin(b.anyTime, x, sy+a.px(44), a.px(18), a.px(20))
		moveWin(anyLbl, x+a.px(24), sy+a.px(45), a.px(300), a.px(20))
		moveWin(lFrom, x, sy+a.px(80), a.px(200), a.px(22))
		moveWin(b.fromH, x+a.px(210), sy+a.px(76), a.px(100), a.px(300))
		moveWin(lTo, x+a.px(320), sy+a.px(80), a.px(30), a.px(22))
		moveWin(b.toH, x+a.px(350), sy+a.px(76), a.px(100), a.px(300))
		moveWin(lRef, x, sy+a.px(120), a.px(200), a.px(22))
		moveWin(b.refreshH, x+a.px(210), sy+a.px(116), a.px(220), a.px(300))
		moveWin(b.details, x, sy+a.px(156), a.px(18), a.px(20))
		moveWin(detLbl, x+a.px(24), sy+a.px(157), min(rw-a.px(24), a.px(620)), a.px(20))
		moveWin(b.awake, x, sy+a.px(184), a.px(18), a.px(20))
		moveWin(awakeLbl, x+a.px(24), sy+a.px(185), min(rw-a.px(24), a.px(620)), a.px(20))
	}

	// Statistics
	a.statSearch = a.combo(bpStats, -1, nil, func() {
		sendMsg(a.statMake, CB_SETCURSEL, 0, 0)
		sendMsg(a.statModel, CB_SETCURSEL, 0, 0)
		sendMsg(b.sc.typ, CB_SETCURSEL, 0, 0)
		b.sc.typWanted = ""
		a.statFilterChanged()
	})
	a.statPeriod = a.combo(bpStats, -1, []string{"Last 7 days", "Last 30 days", "Last 90 days", "Last 12 months"}, func() { a.refreshBuilderStats(true) })
	sendMsg(a.statPeriod, CB_SETCURSEL, 1, 0)
	a.statMake = a.combo(bpStats, -1, []string{"All makes"}, func() {
		sendMsg(a.statModel, CB_SETCURSEL, 0, 0)
		a.refreshBuilderStats(true)
	})
	a.statModel = a.combo(bpStats, -1, []string{"All models"}, func() { a.refreshBuilderStats(true) })
	sendMsg(a.statModel, CB_SETDROPPEDWIDTH, uintptr(a.px(360)), 0) // variant names are long
	a.setHidden(a.statMake, true)
	a.setHidden(a.statModel, true)
	a.sweepInfo = a.role(a.ctl(bpStats, -1, kStatic, "STATIC", "", SS_LEFT|SS_ENDELLIPSIS|SS_NOTIFY, 0, 0), roleHint)
	a.canvas = a.newCanvas(bpStats)
	a.canvas.grid = a.statsGrid()
	a.buildStatControls()
	a.layouts[bpStats] = func(w, h int) {
		y := a.top()
		moveWin(a.statSearch, a.px(14), y+a.px(2), a.px(210), a.px(400))
		moveWin(a.statPeriod, a.px(232), y+a.px(2), a.px(140), a.px(200))
		moveWin(b.sc.typ, a.px(380), y+a.px(2), a.px(200), a.px(500))
		moveWin(a.statMake, a.px(588), y+a.px(2), a.px(196), a.px(400))
		moveWin(a.statModel, a.px(792), y+a.px(2), a.px(210), a.px(400))
		iy := y + a.px(76)
		if a.statsFolded() { // the filter row is folded away: the rest moves up
			iy = y + a.px(38)
		}
		infoW := a.layoutStatControls(y+a.px(38), iy, w)
		moveWin(a.sweepInfo, a.px(14), iy+a.px(5), infoW, a.px(22))
		cy := iy + a.px(38)
		moveWin(a.canvas.h, a.px(14), cy, w-a.px(28), h-cy-a.px(10))
	}

	a.buildBuilderSettings()

	// Log
	a.logEdit = a.ctl(bpLog, -1, kEdit, "EDIT", "", ES_MULTILINE|ES_READONLY|ES_AUTOVSCROLL|WS_VSCROLL|WS_TABSTOP, WS_EX_CLIENTEDGE, 0)
	bF := a.button(bpLog, "Open data folder", func() { shellOpen(b.k.Root) })
	a.layouts[bpLog] = func(w, h int) {
		y := row(w, []uintptr{bF}, nil, 150)
		moveWin(a.logEdit, a.px(14), y+a.px(10), w-a.px(28), h-y-a.px(20))
	}
	a.buildTools()
	a.fillTree()
	a.loadBuilderControls()
	if st, err := os.Stat(currentExe()); err == nil {
		b.exeStamp = st.ModTime()
	}
}

func (a *App) buildBuilderSettings() {
	P := bpSettings
	names := []string{"Appearance", "Program", "Vehicle register", "Data source"}
	for i, name := range names {
		i := i
		a.secNav = append(a.secNav, a.ctl(P, -1, kNav, "BUTTON", name, BS_OWNERDRAW, 0, a.id(func() { a.showSection(i) })))
	}
	s := a.set
	var sec int
	add := func(key string, h uintptr, x, y, w, hh int) {
		if key != "" {
			s[key] = h
		}
		a.secItems[sec] = append(a.secItems[sec], placed{h, x, y, w, hh})
	}
	head := func(text string, y int) {
		h := a.ctl(P, sec, kStatic, "STATIC", text, SS_LEFT, 0, 0)
		sendMsg(h, WM_SETFONT, a.big, 1)
		a.role(h, roleHeading)
		add("", h, 0, y, 640, 32)
	}
	lbl := func(text string, x, y, w int) {
		add("", a.ctl(P, sec, kStatic, "STATIC", text, SS_LEFT, 0, 0), x, y+4, w, 20)
	}
	hint := func(key, text string, x, y, w, hh int) {
		add(key, a.role(a.ctl(P, sec, kStatic, "STATIC", text, SS_LEFT, 0, 0), roleHint), x, y, w, hh)
	}
	cmb := func(key string, x, y, w int, items []string, fn func()) {
		add(key, a.combo(P, sec, items, fn), x, y, w, 300)
	}
	chk := func(key, text string, x, y, w int, fn func()) {
		box, l := a.checkbox(P, sec, text, fn)
		s[key] = box
		a.secItems[sec] = append(a.secItems[sec], placed{box, x, y + 2, 18, 20}, placed{l, x + 24, y + 3, w - 24, 20})
	}
	btn := func(text string, x, y, w int, fn func()) {
		add("", a.ctl(P, sec, kButton, "BUTTON", text, WS_TABSTOP|BS_PUSHBUTTON, 0, a.id(fn)), x, y, w, 30)
	}
	swatch := func(key string, x, y int, get func() uint32, pick func()) {
		h := a.ctl(P, sec, kSwatch, "BUTTON", "", BS_OWNERDRAW|WS_TABSTOP, 0, a.id(pick))
		a.swatches[h] = get
		add(key, h, x, y, 64, 26)
	}

	sec = 0
	head("Appearance", 0)
	hint("", "Changes apply straight away.", 0, 34, 400, 20)
	lbl("Theme", 0, 66, 180)
	cmb("theme", 190, 64, 220, []string{"Follow Windows", "Light", "Dark"}, func() { a.lookChanged() })
	lbl("Accent colour", 0, 104, 180)
	var accentNames []string
	for _, p := range accentPresets {
		accentNames = append(accentNames, p.Name)
	}
	cmb("accent", 190, 102, 220, append(accentNames, "Custom"), func() { a.lookChanged() })
	swatch("accentsw", 420, 102, func() uint32 { return a.theme.Accent }, func() { a.pickLookColor("accent") })
	lbl("Text size", 0, 144, 180)
	cmb("textsize", 190, 142, 220, []string{"90%", "100%", "110%", "125%", "150%"}, func() { a.lookChanged() })
	lbl("Row spacing in lists", 0, 182, 180)
	cmb("density", 190, 180, 220, []string{"Compact", "Normal", "Roomy"}, func() { a.lookChanged() })
	chk("grid", "Show grid lines in lists", 0, 220, 400, func() { a.lookChanged() })
	lbl("Open on start", 0, 258, 180)
	cmb("starttab", 190, 256, 220, append(append([]string(nil), pageNames[:4]...), "Where I left off"), func() { a.lookChanged() })
	// keys loadLook expects but the builder has no use for
	for _, k := range []string{"dealsw", "dropsw", "warnsw"} {
		s[k] = 0
	}

	sec = 1
	head("Program", 0)
	chk("bautostart", "Start Markedsloggen with Windows (in the tray), so it keeps collecting", 0, 50, 620, func() {
		if err := setBuilderAutostart(isChecked(s["bautostart"])); err != nil {
			msgBox(a.hwnd, "Could not change this: "+err.Error(), "Markedsloggen", MB_ICONWARNING)
		}
	})
	hint("dbroot", "", 0, 92, 620, 44)
	btn("Open data folder", 0, 142, 170, func() { shellOpen(a.b.k.Root) })
	btn("Open Kuppjeger add-on", 180, 142, 190, func() { openKuppjeger() })
	hint("kjhint", "Kuppjeger watches your own FINN searches and alerts you to good buys, judged against the prices collected here.", 0, 180, 620, 40)
	hint("bversion", "", 0, 230, 600, 20)
	btn("Check for updates now", 0, 262, 190, func() {
		if a.eng != nil {
			a.eng.CheckUpdatesNow()
			a.balloon("Checking for updates", "Markedsloggen will tell you if a new version is found.", "")
		}
	})
	btn("Install update file…", 200, 262, 170, func() { a.installFromFile() })
	btn("Exit Markedsloggen", 0, 310, 190, func() { a.exit() })

	sec = 2
	head("Statens vegvesen", 0)
	hint("", "With your own API key, Markedsloggen looks up each vehicle with a registration number once in Statens vegvesen's register: the exact make and model, when it was first registered in Norway, when it came to its current owner, and EU-kontroll dates. The register's model then groups the listing instead of the seller's text. The data stays on this PC.", 0, 46, 620, 84)
	lbl("API key", 0, 142, 120)
	keyBox := a.edit(P, sec, ES_PASSWORD)
	add("vvkey", keyBox, 130, 140, 360, 28)
	btn("Save key", 500, 139, 110, func() { a.saveVegvesenKey() })
	btn("Test key", 0, 186, 130, func() { a.testVegvesenKey() })
	btn("Show / hide key", 140, 186, 150, func() {
		on := sendMsg(keyBox, EM_GETPASSWORDCHAR, 0, 0) != 0
		if on {
			sendMsg(keyBox, EM_SETPASSWORDCHAR, 0, 0)
		} else {
			sendMsg(keyBox, EM_SETPASSWORDCHAR, '●', 0)
		}
		pInvalidateRect.Call(keyBox, 0, 1)
	})
	hint("vvstatus", "", 0, 230, 620, 120)
	hint("", "Get a key: vegvesen.no → “API for tekniske kjøretøyopplysninger” → Bestill API-nøkkel, log in with BankID as a private person. The key is kept in builder.json in the database folder.", 0, 356, 620, 44)

	sec = 3
	head("Where the data comes from", 0)
	hint("", "Since 21 December the home server collects FINN day and night. This PC then only fetches the server's new data and keeps a copy, so everything works as before – also offline, with the data fetched last.", 0, 40, 620, 60)
	lbl("Data source", 0, 112, 180)
	cmb("srcmode", 190, 110, 430, []string{"The home server (it collects, this PC fetches)", "This PC collects itself"}, func() {
		a.setSource(cbSel(s["srcmode"]) == 0)
		a.loadBuilderSettingsPage()
	})
	lbl("Server address", 0, 154, 180)
	addrBox := a.edit(P, sec, 0)
	add("srvaddr", addrBox, 190, 152, 300, 28)
	btn("Save", 500, 151, 120, func() { a.saveServerAddr() })
	hint("", "The same address works at home and away: Tailscale on the laptop reaches the home network from anywhere.", 190, 186, 430, 40)
	lbl("Fetch new data", 0, 238, 180)
	cmb("fetchmins", 190, 236, 300, fetchNames, func() {
		if i := cbSel(s["fetchmins"]); i >= 0 && i < len(fetchChoices) {
			a.b.k.mu.Lock()
			a.b.k.Set.FetchMins = fetchChoices[i]
			a.b.k.Save()
			a.b.k.mu.Unlock()
			a.pokeServer()
		}
	})
	hint("", "A fetch brings only what changed – usually a few MB, mostly the car file. Over a ship's connection “every 3 hours” or “only when I press” saves data.", 190, 270, 430, 40)
	btn("Test connection", 0, 322, 160, func() {
		a.testServer(getText(addrBox), func(m string) { setText(a.set["srvstatus"], m) })
	})
	btn("Fetch now", 170, 322, 120, func() { a.fetchNow(); setText(a.set["srvstatus"], "Fetching – see the Collect page.") })
	hint("srvstatus", "", 0, 364, 620, 60)
	hint("srclocal", "Collecting on this PC as well as on the server makes FINN see both. Choose it only if the server is gone for good.", 0, 430, 620, 40)

	saveMsg := a.label(P, "", true)
	a.set["savemsg"] = saveMsg
	a.layouts[bpSettings] = func(w, h int) {
		y0 := a.top() + a.px(4)
		navW := a.px(190)
		for i, bb := range a.secNav {
			moveWin(bb, a.px(14), y0+i*a.px(38), navW, a.px(34))
		}
		x0 := a.px(14) + navW + a.px(32)
		for _, it := range a.secItems[a.sec] {
			moveWin(it.h, x0+a.px(it.x), y0+a.px(it.y), a.px(it.w), a.px(it.hh))
		}
		moveWin(saveMsg, x0, h-a.px(44), a.px(420), a.px(22))
	}
}

func (a *App) loadBuilderSettingsPage() {
	s := a.set
	setChecked(s["bautostart"], builderAutostartEnabled())
	setText(s["dbroot"], "The database is in "+a.b.k.Root+". It is plain files: one compressed file per category, plus daily summaries. Back up the folder to keep the history.")
	extra := ""
	if previewMode {
		extra = " (preview copy)"
	}
	setText(s["bversion"], "Markedsloggen version "+appVersion+extra)
	a.b.k.mu.Lock()
	key := a.b.k.Set.VegvesenKey
	a.b.k.mu.Unlock()
	setText(s["vvkey"], key)
	a.b.k.mu.Lock()
	remote, server, every := a.b.k.fromServer(), a.b.k.Set.Server, a.b.k.Set.FetchMins
	a.b.k.mu.Unlock()
	if remote {
		sendMsg(s["srcmode"], CB_SETCURSEL, 0, 0)
	} else {
		sendMsg(s["srcmode"], CB_SETCURSEL, 1, 0)
	}
	if server == "" {
		server = defaultServer
	}
	setText(s["srvaddr"], server)
	sendMsg(s["fetchmins"], CB_SETCURSEL, uintptr(indexOf(fetchChoices, every, 1)), 0)
	a.setHidden(s["srclocal"], remote)
	if key == "" {
		setText(s["vvstatus"], "No key yet.")
	} else if getText(s["vvstatus"]) == "" || getText(s["vvstatus"]) == "No key yet." {
		setText(s["vvstatus"], "A key is saved. Use “Test key” to check it.")
	}
	a.loadLook()
}

func (a *App) loadBuilderControls() {
	b := a.b
	b.k.mu.Lock()
	set := b.k.Set
	b.k.mu.Unlock()
	sendMsg(b.pace, CB_SETCURSEL, uintptr(indexOf(paceChoices, set.PaceMs, 1)), 0)
	setChecked(b.anyTime, set.AnyTime)
	setChecked(b.details, set.ReadDetails)
	setChecked(b.awake, !set.LetSleep)
	sendMsg(b.fromH, CB_SETCURSEL, uintptr(set.FromHour), 0)
	sendMsg(b.toH, CB_SETCURSEL, uintptr(set.ToHour), 0)
	sendMsg(b.refreshH, CB_SETCURSEL, uintptr(indexOf(refreshChoices, set.RefreshHours, 1)), 0)
	enableWin(b.fromH, !set.AnyTime)
	enableWin(b.toH, !set.AnyTime)
	if set.Paused {
		setText(b.btnPause, "Resume collecting")
	} else {
		setText(b.btnPause, "Pause collecting")
	}
}

func (a *App) builderSettingsChanged() {
	b := a.b
	b.k.mu.Lock()
	s := &b.k.Set
	if i := cbSel(b.pace); i >= 0 && i < len(paceChoices) {
		s.PaceMs = paceChoices[i]
	}
	s.AnyTime = isChecked(b.anyTime)
	s.ReadDetails = isChecked(b.details)
	s.LetSleep = !isChecked(b.awake)
	if i := cbSel(b.fromH); i >= 0 {
		s.FromHour = i
	}
	if i := cbSel(b.toH); i >= 0 {
		s.ToHour = i
	}
	if i := cbSel(b.refreshH); i >= 0 && i < len(refreshChoices) {
		s.RefreshHours = refreshChoices[i]
	}
	trace("builder settings: pace %d ms, any time %v, %02d–%02d, refresh %d h", s.PaceMs, s.AnyTime, s.FromHour, s.ToHour, s.RefreshHours)
	b.k.Save()
	b.k.mu.Unlock()
	a.loadBuilderControls()
	b.k.Poke()
	a.refresh()
}

func (a *App) togglePause() {
	b := a.b
	b.k.mu.Lock()
	b.k.Set.Paused = !b.k.Set.Paused
	paused := b.k.Set.Paused
	b.k.Save()
	b.k.mu.Unlock()
	if paused {
		b.k.Stop()
		b.k.logf("Collecting paused")
	} else {
		b.k.logf("Collecting resumed")
	}
	b.k.Poke()
	a.loadBuilderControls()
	a.refresh()
}

func (a *App) collectNow(id string) {
	b := a.b
	if id == "" {
		msgBox(a.hwnd, "Select a category first.", "Collect now", MB_ICONINFO)
		return
	}
	b.k.mu.Lock()
	sh := b.k.shardByID(id)
	if sh != nil {
		sh.Rush, sh.Error, sh.SkipUntil = true, "", time.Time{} // first in line
		delete(b.k.Set.Off, id)
		b.k.Set.Paused = false
		b.k.Save()
	}
	running := b.k.Running
	b.k.mu.Unlock()
	if sh == nil {
		return
	}
	if running != "" && running != id {
		b.k.Stop() // finish the current one early; it is read again later
	}
	b.k.Poke()
	a.loadBuilderControls()
	a.fillTree()
	a.refresh()
}

func (a *App) exportShard(id string) {
	b := a.b
	b.k.mu.Lock()
	sh := b.k.shardByID(id)
	var name string
	if sh != nil {
		name = sh.Name
	}
	b.k.mu.Unlock()
	if sh == nil {
		msgBox(a.hwnd, "Select a category first.", "Export", MB_ICONINFO)
		return
	}
	db, err := b.k.LoadShard(id)
	if err == nil && db == nil {
		err = fmt.Errorf("nothing has been collected in this category yet")
	}
	path := filepath.Join(b.k.Root, "exports", safeFileName(name)+" "+time.Now().Format("2006-01-02")+".csv")
	if err == nil {
		os.MkdirAll(filepath.Dir(path), 0o755)
		err = db.exportCSV(path)
	}
	if err != nil {
		msgBox(a.hwnd, "Export failed: "+err.Error(), "Export", MB_ICONWARNING)
		return
	}
	b.k.logf("Exported %s", path)
	shellOpen(filepath.Dir(path))
}

// ---------------------------------------------------------------- category tree

func (a *App) fillTree() {
	b := a.b
	b.k.mu.Lock()
	var shards []Shard
	for _, s := range b.k.Cat.Shards {
		if !s.hidden() {
			shards = append(shards, *s)
		}
	}
	off := map[string]bool{}
	for k, v := range b.k.Set.Off {
		off[k] = v
	}
	b.k.mu.Unlock()
	var groups []string
	byGroup := map[string][]Shard{}
	for _, s := range shards {
		if _, ok := byGroup[s.Group]; !ok {
			groups = append(groups, s.Group)
		}
		byGroup[s.Group] = append(byGroup[s.Group], s)
	}
	sort.SliceStable(groups, func(i, j int) bool {
		if (groups[i] == "Vehicles") != (groups[j] == "Vehicles") {
			return groups[i] == "Vehicles"
		}
		return groups[i] < groups[j]
	})
	b.building = true
	sendMsg(b.tree, 0x000B, 0, 0)
	sendMsg(b.tree, TVM_DELETEITEM, 0, tviRoot)
	b.treeIDs = nil
	b.groupKids = map[uintptr][]uintptr{}
	b.groupOf = map[uintptr]uintptr{}
	insert := func(parent uintptr, text string, param uintptr, checked bool) uintptr {
		ins := TVINSERTSTRUCT{Parent: parent, InsertAfter: tviLast, Item: TVITEMEX{Mask: TVIF_TEXT | TVIF_PARAM | TVIF_STATE,
			Text: u16(text), LParam: param, StateMask: TVIS_STATEIMAGEMASK, State: 1 << 12}}
		if checked {
			ins.Item.State = 2 << 12
		}
		return sendMsg(b.tree, TVM_INSERTITEMW, 0, uintptr(unsafe.Pointer(&ins)))
	}
	for gi, g := range groups {
		list := byGroup[g]
		allOn, total := true, 0
		for _, s := range list {
			if off[s.ID] {
				allOn = false
			}
			n := s.Active
			if n == 0 {
				n = s.Expected
			}
			total += n
		}
		label := fmt.Sprintf("%s  (%d %s, ~%s listings)", g, len(list), map[bool]string{true: "category", false: "categories"}[len(list) == 1], groupDigits(fmt.Sprint(total), false))
		if g == "Vehicles" {
			label = fmt.Sprintf("Vehicles  (~%s listings)", groupDigits(fmt.Sprint(total), false))
		}
		gh := insert(tviRoot, label, uintptr(1<<30|gi), allOn)
		for _, s := range list {
			n := s.Active
			prefix := ""
			if n == 0 {
				n, prefix = s.Expected, "~"
			}
			idx := len(b.treeIDs)
			b.treeIDs = append(b.treeIDs, s.ID)
			h := insert(gh, fmt.Sprintf("%s  (%s%s)", s.Name, prefix, groupDigits(fmt.Sprint(n), false)), uintptr(idx), !off[s.ID])
			b.groupKids[gh] = append(b.groupKids[gh], h)
			b.groupOf[h] = gh
		}
		if g == "Vehicles" {
			sendMsg(b.tree, TVM_EXPAND, TVE_EXPAND, gh)
		}
	}
	sendMsg(b.tree, 0x000B, 1, 0)
	pInvalidateRect.Call(b.tree, 0, 1)
	b.building = false
}

func setTreeCheck(tree, item uintptr, on bool) {
	it := TVITEMEX{Mask: TVIF_STATE, HItem: item, StateMask: TVIS_STATEIMAGEMASK, State: 1 << 12}
	if on {
		it.State = 2 << 12
	}
	sendMsg(tree, TV_FIRST+63 /*TVM_SETITEMW*/, 0, uintptr(unsafe.Pointer(&it)))
}

func treeChecked(tree, item uintptr) bool {
	return sendMsg(tree, TVM_GETITEMSTATE, item, TVIS_STATEIMAGEMASK)>>12 == 2
}

// onTreeCheck reacts to a ticked or unticked category.
func (a *App) onTreeCheck(nm *NMTVITEMCHANGE) {
	b := a.b
	if b.building || nm.StateNew&TVIS_STATEIMAGEMASK == nm.StateOld&TVIS_STATEIMAGEMASK {
		return
	}
	on := nm.StateNew&TVIS_STATEIMAGEMASK == 2<<12
	b.building = true
	defer func() { b.building = false }()
	var ids []string
	if kids, isGroup := b.groupKids[nm.HItem]; isGroup {
		for _, k := range kids {
			setTreeCheck(b.tree, k, on)
		}
		for _, kh := range kids {
			var it TVITEMEX
			it.Mask, it.HItem = TVIF_PARAM, kh
			sendMsg(b.tree, TV_FIRST+62 /*TVM_GETITEMW*/, 0, uintptr(unsafe.Pointer(&it)))
			if int(it.LParam) < len(b.treeIDs) {
				ids = append(ids, b.treeIDs[it.LParam])
			}
		}
	} else {
		i := int(nm.LParam)
		if i >= 0 && i < len(b.treeIDs) {
			ids = append(ids, b.treeIDs[i])
		}
		if g := b.groupOf[nm.HItem]; g != 0 {
			all := true
			for _, k := range b.groupKids[g] {
				if !treeChecked(b.tree, k) {
					all = false
				}
			}
			setTreeCheck(b.tree, g, all)
		}
	}
	b.k.mu.Lock()
	for _, id := range ids {
		if on {
			delete(b.k.Set.Off, id)
		} else {
			b.k.Set.Off[id] = true
		}
	}
	b.k.Save()
	running := b.k.Running
	b.k.mu.Unlock()
	if !on {
		for _, id := range ids {
			if id == running {
				b.k.Stop()
			}
		}
	}
	trace("categories %v on=%v", ids, on)
	b.k.Poke()
}

func (a *App) tickAll(on bool) {
	b := a.b
	b.k.mu.Lock()
	for _, s := range b.k.Cat.Shards {
		if on {
			delete(b.k.Set.Off, s.ID)
		} else {
			b.k.Set.Off[s.ID] = true
		}
	}
	b.k.Save()
	b.k.mu.Unlock()
	if !on {
		b.k.Stop()
	}
	a.fillTree()
	b.k.Poke()
}

func (a *App) treeSelected() string {
	b := a.b
	sel := sendMsg(b.tree, TV_FIRST+10 /*TVM_GETNEXTITEM*/, 9 /*TVGN_CARET*/, 0)
	if sel == 0 {
		return ""
	}
	var it TVITEMEX
	it.Mask, it.HItem = TVIF_PARAM, sel
	sendMsg(b.tree, TV_FIRST+62, 0, uintptr(unsafe.Pointer(&it)))
	if it.LParam < uintptr(len(b.treeIDs)) {
		return b.treeIDs[it.LParam]
	}
	return ""
}

// ---------------------------------------------------------------- refreshing

func (a *App) builderRows() []ShardRow {
	b := a.b
	b.k.mu.Lock()
	var sig strings.Builder
	for _, s := range b.k.Cat.Shards {
		fmt.Fprintf(&sig, "%s%d%d;", s.ID, s.LastTry.Unix(), s.Records)
	}
	b.k.mu.Unlock()
	if sig.String() != b.rowsSig || time.Since(b.rowsAt) > 2*time.Minute {
		b.rows = b.k.Rows()
		b.rowsSig, b.rowsAt = sig.String(), time.Now()
	}
	return b.rows
}

func (a *App) refreshBuilder() {
	a.updateStatus()
	if a.dash != nil && a.cur != bpStats { // the dashboard follows new collections
		a.refreshBuilderStats(false)
	}
	if v, _, _ := pIsWindowVisible.Call(a.hwnd); v == 0 {
		return
	}
	b := a.b
	switch a.cur {
	case bpOverview:
		rows := a.builderRows()
		b.k.mu.Lock()
		running, jobsNow := b.k.Running, b.k.Jobs
		b.k.mu.Unlock()
		var out []Row
		totalRec, totalAct, cats, on := 0, 0, 0, 0
		var size int64
		var regTot RegCover
		for _, r := range rows {
			cats++
			if !r.Off {
				on++
			}
			totalRec += r.Records
			totalAct += r.Active
			size += r.Bytes
			status := ""
			switch {
			case r.ID == running && jobsNow[jobScan].Cat != "":
				status = "Scanning now…"
			case r.ID == running && jobsNow[jobDetails].Cat != "":
				status = "Details now…"
			case r.ID == running:
				status = "Register check now…"
			case r.Rush:
				status = "Next in line"
			case r.Off:
				status = "Not collected (unticked)"
			case r.Error != "":
				status = "Problem: " + r.Error
			case r.LastSweep.IsZero() && r.Records > 0:
				status = "Partly collected"
			case r.LastSweep.IsZero():
				status = "Waiting"
			case !r.Complete:
				status = "Incomplete"
			default:
				status = "OK"
			}
			collected := ""
			if !r.LastSweep.IsZero() {
				collected = short(r.LastSweep)
			}
			days := ""
			if r.AvgDays > 0 {
				days = fmt.Sprintf("%.1f", r.AvgDays)
			}
			mins := ""
			if r.Secs > 0 {
				mins = fmt.Sprintf("%d min", (r.Secs+59)/60)
			}
			sizeS := ""
			if r.Bytes > 0 {
				sizeS = fmt.Sprintf("%.1f MB", float64(r.Bytes)/1e6)
			}
			regS, regF := "", nan()
			if c := r.Reg; c != nil && c.Checkable() > 0 {
				regF = float64(c.Checked()) / float64(c.Checkable())
				regS = fmt.Sprintf("%.0f %%  (%s of %s)", 100*regF, groupDigits(fmt.Sprint(c.Checked()), false), groupDigits(fmt.Sprint(c.Checkable()), false))
				regTot.N[regFound] += c.Checked()
				regTot.N[regWaiting] += c.N[regWaiting]
				regTot.N[regNoAdYet] += c.N[regNoAdYet]
				regTot.N[regNoPlate] += c.N[regNoPlate]
			}
			row := Row{Key: r.ID, Gray: r.Off,
				Cells: []string{r.Name, r.Group, groupDigits(fmt.Sprint(r.Active), false), regS, fmt.Sprint(r.New7), fmt.Sprint(r.Gone7), krs(r.Median), days, collected, mins, sizeS, status},
				Sort:  []float64{nan(), nan(), float64(r.Active), regF, float64(r.New7), float64(r.Gone7), r.Median, r.AvgDays, tnum(r.LastSweep), float64(r.Secs), float64(r.Bytes), nan()}}
			if r.ID == running {
				row.Bg = a.theme.Deal
			} else if r.Error != "" {
				row.Bg = a.theme.Warn
			}
			out = append(out, row)
		}
		b.ov.SetRows(out)
		info := fmt.Sprintf("%d categories (%d collected) · %s listings in the database, %s for sale · %s in %s",
			cats, on, groupDigits(fmt.Sprint(totalRec), false), groupDigits(fmt.Sprint(totalAct), false), fileSize(size), b.k.Root)
		if regTot.Checkable() > 0 {
			info = fmt.Sprintf("Statens vegvesen: %.0f %% of vehicles for sale checked · ", 100*float64(regTot.Checked())/float64(regTot.Checkable())) + info
		}
		setTextIfChanged(b.ovInfo, info)
	case bpCollect:
		b.k.mu.Lock()
		note, jobs := b.k.Note, b.k.Jobs
		cats, on := 0, 0
		for _, s := range b.k.Cat.Shards {
			if s.hidden() {
				continue
			}
			cats++
			if !b.k.Set.Off[s.ID] {
				on++
			}
		}
		b.k.mu.Unlock()
		head := note
		switch {
		case jobs[jobScan].Cat != "":
			head = "Scanning " + jobs[jobScan].Cat
		case jobs[jobDetails].Cat != "":
			head = "Details: " + jobs[jobDetails].Cat
		case jobs[jobRegister].Cat != "":
			head = "Register check: " + jobs[jobRegister].Cat
		}
		line := fmt.Sprintf("%d of %d categories ticked.", on, cats)
		if a.serverMode() {
			head, line = a.serverWords()
		}
		setTextIfChanged(b.colStatus, head)
		setTextIfChanged(b.colNext, line)
		pInvalidateRect.Call(b.jobs.h, 0, 0)
	case bpStats:
		a.refreshBuilderStats(false)
	case bpLog:
		lines := a.st.recentLog()
		if len(lines) != a.logSig {
			a.logSig = len(lines)
			for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
				lines[i], lines[j] = lines[j], lines[i]
			}
			setText(a.logEdit, strings.Join(lines, "\r\n"))
		}
	}
}

func shardTitle(s Shard) string {
	if s.Group == "Vehicles" || s.Group == s.Name {
		return s.Name
	}
	return s.Group + " › " + s.Name
}

func (a *App) updateBuilderStatus() {
	b := a.b
	defer a.updateWhenIdle()
	b.k.mu.Lock()
	note, jobs := b.k.Note, b.k.Jobs
	b.k.mu.Unlock()
	left := note
	for i, label := range []string{"Scanning", "Details:", "Register check:"} {
		if j := jobs[i]; j.Cat != "" {
			left = label + " " + j.Cat
			if j.Of > 0 {
				left += fmt.Sprintf(" – %s of %s", groupDigits(fmt.Sprint(j.Done), false), groupDigits(fmt.Sprint(j.Of), false))
			}
			break
		}
	}
	if b.updWait != nil {
		left += " · update " + b.updWait.Manifest.Version + " installs when this is done"
	}
	c1 := setTextIfChanged(a.statusL, left)
	rec := 0
	for _, r := range b.rows {
		rec += r.Records
	}
	c2 := setTextIfChanged(a.statusM, fmt.Sprintf("Database: %s listings", groupDigits(fmt.Sprint(rec), false)))
	if setTextIfChanged(a.statusR, "Markedsloggen "+appVersion) || c1 || c2 {
		a.layoutStatus()
	}
	tip := "Markedsloggen – " + left
	a.setTrayTip(tip)
}

// ---------------------------------------------------------------- statistics

func (a *App) builderStatsFor(id string) {
	if id == "" {
		return
	}
	a.showPage(bpStats)
	for i, k := range a.b.statKeys {
		if k == "shard:"+id {
			sendMsg(a.statSearch, CB_SETCURSEL, uintptr(i), 0)
		}
	}
	a.refreshBuilderStats(true)
}

func (a *App) refreshBuilderStats(force bool) {
	b := a.b
	defer a.dashFollow()
	rows := a.builderRows()
	// choice list: all of FINN, Torget, each Torget group with its categories, vehicles
	var keys, names []string
	keys, names = append(keys, "all"), append(names, "All vehicles")
	if torgetEnabled {
		keys, names = append(keys, "market:torget"), append(names, "Torget – all categories")
	}
	groups := map[string][]ShardRow{}
	var gnames []string
	for _, r := range rows {
		if r.Market == "torget" {
			if _, ok := groups[r.Group]; !ok {
				gnames = append(gnames, r.Group)
			}
			groups[r.Group] = append(groups[r.Group], r)
		}
	}
	sort.Strings(gnames)
	for _, g := range gnames {
		keys, names = append(keys, "group:"+g), append(names, "Torget › "+g)
		for _, r := range groups[g] {
			keys, names = append(keys, "shard:"+r.ID), append(names, "      "+r.Name)
		}
	}
	for _, r := range rows {
		if r.Market != "torget" {
			keys, names = append(keys, "shard:"+r.ID), append(names, r.Name)
		}
	}
	if strings.Join(keys, "|") != strings.Join(b.statKeys, "|") {
		old := ""
		if i := cbSel(a.statSearch); i >= 0 && i < len(b.statKeys) {
			old = b.statKeys[i]
		}
		sendMsg(a.statSearch, CB_RESETCONTENT, 0, 0)
		sel := 0
		for i, n := range names {
			sendMsg(a.statSearch, CB_ADDSTRING, 0, uintptr(unsafe.Pointer(u16(n))))
			if keys[i] == old {
				sel = i
			}
		}
		sendMsg(a.statSearch, CB_SETCURSEL, uintptr(sel), 0)
		b.statKeys = keys
	}
	key := "all"
	if i := cbSel(a.statSearch); i >= 0 && i < len(b.statKeys) {
		key = b.statKeys[i]
	}
	days := []int{7, 30, 90, 365}[max(0, min(3, cbSel(a.statPeriod)))]
	now := time.Now()

	if strings.HasPrefix(key, "shard:") {
		id := key[6:]
		var row *ShardRow
		for i := range rows {
			if rows[i].ID == id {
				row = &rows[i]
			}
		}
		if b.cacheID != id || force && b.cacheDB == nil {
			if b.loadingID != id {
				b.loadingID = id
				safeGo("loading a category", func() {
					db, err := b.k.LoadShard(id)
					postResult(a.hwnd, func() {
						b.loadingID = ""
						if err != nil {
							b.k.logf("Could not read %s: %v", id, err)
						}
						b.cacheID, b.cacheDB = id, db
						a.svKey = ""
						a.refreshBuilderStats(false)
					})
				})
			}
			a.canvas.sweep = nil
			a.canvas.series, a.canvas.chips = nil, nil
			a.canvas.content = func(k *chartKit, v StatsView) ([]kpi, []chartDef) {
				return []kpi{{"Loading", "…", "reading stored listings"}}, []chartDef{{title: "Loading", draw: k.message("Reading the stored listings for this category…")}}
			}
			a.setHidden(a.statMake, true)
			a.setHidden(a.statModel, true)
			a.showStatControls(false, false)
			setTextIfChanged(a.sweepInfo, "Loading…")
			pInvalidateRect.Call(a.canvas.h, 0, 0)
			return
		}
		db := b.cacheDB
		if db == nil {
			a.canvas.sweep = nil
			a.canvas.series, a.canvas.chips = nil, nil
			a.canvas.content = func(k *chartKit, v StatsView) ([]kpi, []chartDef) {
				return []kpi{{"For sale", "–", "not collected yet"}}, []chartDef{{title: "Nothing collected yet", draw: k.message("This category hasn't been collected yet. Use “Collect now” on the Overview tab.")}}
			}
			a.showStatControls(false, false)
			setTextIfChanged(a.sweepInfo, "Not collected yet.")
			pInvalidateRect.Call(a.canvas.h, 0, 0)
			return
		}
		vehicle := row != nil && row.Market != "torget"
		a.setHidden(a.statMake, !vehicle)
		a.setHidden(a.statModel, !vehicle)
		a.showStatControls(true, vehicle)
		mk, md := a.comboKey(a.statMake), a.comboKey(a.statModel)
		if b.sc.wantSet { // from a saved view
			mk, md = b.sc.wantMake, b.sc.wantModel
			b.sc.wantSet = false
		}
		if !vehicle {
			mk, md = "", ""
		}
		if mk == "" {
			md = ""
		}
		f := a.readStatFilter()
		charts := a.currentCharts(vehicle)
		if f.Type != "" { // a type this category doesn't have (left from another category or view)
			probe := db.View("", "", StatFilter{Segment: f.Segment, ShowExcluded: f.ShowExcluded, KeepDuplicates: f.KeepDuplicates, NoSameCar: true}, days, now)
			found := false
			for _, g := range probe.Types {
				found = found || g.Key == f.Type
			}
			if !found {
				f.Type, b.sc.typWanted = "", ""
			}
		}
		ck := fmt.Sprintf("%s|%s|%s|%d|%d|%d|%+v|m%d", id, mk, md, days, len(db.Recs), dayNum(now), f, currentMergeVersion())
		var sv SweepView
		if ck == a.svKey && a.canvas.sweep != nil {
			sv = *a.canvas.sweep
		} else {
			sv = db.View(mk, md, f, days, now)
			a.svKey = ck
		}
		a.canvas.charts = charts
		if vehicle {
			a.fillKeyCombo(b.sc.typ, "All types", sv.Types, f.Type)
			a.setHidden(b.sc.typ, len(sv.Types) == 0)
			if f.Type != "" && a.comboKey(b.sc.typ) == f.Type {
				b.sc.typWanted = ""
			}
			a.fillKeyCombo(a.statMake, "All makes", sv.Makes, mk)
			a.fillKeyCombo(a.statModel, "All models", sv.Models, md)
			b.sc.lastMake, b.sc.lastModels, b.sc.lastModel = mk, sv.Models, md
			a.setHidden(b.sc.combine, mk == "")
		}
		title := ""
		if row != nil {
			title = row.Name
		}
		if f.Type != "" {
			title = strings.TrimSpace(stripCount(a.comboText(b.sc.typ)))
		}
		if mk != "" {
			title = strings.TrimSpace(sv.MakeName + " " + sv.ModelName)
		}
		a.canvas.title = title
		a.canvas.sweep = &sv
		a.canvas.content = nil
		a.setMarketSeries(id, db, &sv, f, days, now, SeriesSpec{Type: f.Type, Make: mk, Model: md, Label: title}, vehicle)
		setTextIfChanged(a.sweepInfo, statInfo(row, &sv, f))
		a.setExclLabel(&sv)
		pInvalidateRect.Call(a.canvas.h, 0, 0)
		return
	}

	// several categories added up from the daily summaries
	a.setHidden(a.statMake, true)
	a.setHidden(a.statModel, true)
	a.showStatControls(false, false)
	a.canvas.charts = nil
	a.canvas.series, a.canvas.chips = nil, nil
	var sel []ShardRow
	for _, r := range rows {
		switch {
		case key == "all",
			key == "market:torget" && r.Market == "torget",
			strings.HasPrefix(key, "group:") && r.Market == "torget" && r.Group == key[6:]:
			sel = append(sel, r)
		}
	}
	var ids []string
	for _, r := range sel {
		ids = append(ids, r.ID)
	}
	v, records := b.k.Aggregate(ids, days, now)
	a.canvas.sweep = nil
	a.canvas.view = v
	a.canvas.content = func(k *chartKit, v StatsView) ([]kpi, []chartDef) {
		recNow, goneW, daysW := 0, 0.0, 0.0
		for _, r := range sel {
			recNow += r.Records
			if r.AvgDays > 0 {
				goneW += float64(r.Gone7 + 1)
				daysW += r.AvgDays * float64(r.Gone7+1)
			}
		}
		avg := "–"
		if goneW > 0 {
			avg = fmt.Sprintf("%.1f days", daysW/goneW)
		}
		kp := []kpi{
			{"For sale now", groupDigits(fmt.Sprint(v.ActiveNow), false), "in the database"},
			{"New listings", groupDigits(fmt.Sprint(v.NewSum), false), "in the period"},
			{"Sold or removed", groupDigits(fmt.Sprint(v.GoneSum), false), "in the period"},
			{"Categories", fmt.Sprint(len(sel)), ""},
			{"Stored listings", groupDigits(fmt.Sprint(recNow), false), "everything ever seen"},
			{"Time on FINN", avg, "typical days before gone, across categories"},
		}
		top := func(score func(r ShardRow) float64, keep func(r ShardRow) bool, n int, asc bool) ([]float64, []string) {
			list := []ShardRow{}
			for _, r := range sel {
				if keep(r) {
					list = append(list, r)
				}
			}
			sort.Slice(list, func(i, j int) bool {
				if asc {
					return score(list[i]) < score(list[j])
				}
				return score(list[i]) > score(list[j])
			})
			if len(list) > n {
				list = list[:n]
			}
			var vals []float64
			var labels []string
			for _, r := range list {
				vals = append(vals, score(r))
				name := r.Name
				if rs := []rune(name); len(rs) > 9 {
					name = string(rs[:8]) + "…"
				}
				labels = append(labels, name)
			}
			return vals, labels
		}
		bigV, bigL := top(func(r ShardRow) float64 { return float64(r.Active) }, func(r ShardRow) bool { return r.Active > 0 }, 7, false)
		fastV, fastL := top(func(r ShardRow) float64 { return r.AvgDays }, func(r ShardRow) bool { return r.AvgDays > 0 && r.Active >= 30 }, 7, true)
		newV, newL := top(func(r ShardRow) float64 { return float64(r.New7) }, func(r ShardRow) bool { return r.New7 > 0 }, 7, false)
		num := func(f float64) string { return shortKr(f) }
		ch := []chartDef{
			{title: "Listings for sale", note: "added up over the categories", draw: k.line(v.Active, k.accent, false)},
			{title: "Listings stored", note: "the database growing over time", draw: k.line(records, k.purple, false)},
			{title: "New and sold per day", draw: k.bars(v.New, v.Gone, k.accent, k.orange), legend: [][2]any{{"new", k.accent}, {"sold/removed", k.orange}}},
			{title: "Biggest categories", note: "listings for sale now", draw: k.labelled(bigV, bigL, k.accent, num, "Nothing collected yet.")},
			{title: "Quickest to sell", note: "median days on FINN", draw: k.labelled(fastV, fastL, k.green, func(f float64) string { return fmt.Sprintf("%.1f", f) }, "Needs at least two collections per category.")},
			{title: "Most new listings", note: "last 7 days", draw: k.labelled(newV, newL, k.orange, num, "Needs at least two collections per category.")},
		}
		return kp, ch
	}
	label := map[bool]string{true: "All of FINN that has been collected", false: ""}[key == "all"]
	if label == "" {
		label = names[max(0, cbSel(a.statSearch))]
	}
	setTextIfChanged(a.sweepInfo, strings.TrimSpace(label)+fmt.Sprintf(" – %d categories. Pick one category in the list for detailed price charts.", len(sel)))
	pInvalidateRect.Call(a.canvas.h, 0, 0)
}

// ---------------------------------------------------------------- updates and autostart

// checkForNewVersion restarts the builder when Kuppjeger has installed a new version.
// checkForNewVersion restarts this window when the other program (or an
// update file) has replaced the program file. Used by both programs.
func (a *App) checkForNewVersion() {
	if previewMode || exeStampAtStart.IsZero() || uiTestDir != "" {
		return
	}
	st, err := os.Stat(currentExe())
	if err != nil || st.ModTime().Equal(exeStampAtStart) {
		return
	}
	if b := a.b; b != nil {
		b.k.mu.Lock()
		running := b.k.Running
		b.k.mu.Unlock()
		if running != "" {
			if !b.restartWait {
				b.restartWait = true
				b.k.logf("A new version is installed – finishing up so Markedsloggen can restart")
				b.k.Stop()
			}
			return
		}
		b.k.logf("Restarting to use the new version")
		releaseInstance()
		exec.Command(currentExe(), "--background", "--after-update", appVersion).Start()
		a.exit()
		return
	}
	a.st.logf("A new version is installed – restarting Kuppjeger")
	a.st.mu.Lock()
	a.st.Save()
	a.st.mu.Unlock()
	releaseInstance()
	exec.Command(currentExe(), "--kuppjeger", "--background", "--after-update", appVersion).Start()
	a.exit()
}

// exeStampAtStart is the program file's time when this process started.
var exeStampAtStart = func() time.Time {
	if st, err := os.Stat(currentExe()); err == nil {
		return st.ModTime()
	}
	return time.Time{}
}()

const builderRunName = "KuppjegerDataBuilder"

func builderAutostartEnabled() bool { return regGetString(runKey, builderRunName) != "" }

func setBuilderAutostart(on bool) error {
	if !on {
		regDeleteValue(runKey, builderRunName)
		return nil
	}
	exe := currentExe()
	if !previewMode && fileExists(installedExe()) {
		exe = installedExe()
	}
	return regSetString(runKey, builderRunName, `"`+exe+`" --background`)
}

func (a *App) builderTrayMenu() {
	b := a.b
	m, _, _ := pCreatePopupMenu.Call()
	defer pDestroyMenu.Call(m)
	add := func(id int, text string) {
		pAppendMenuW.Call(m, 0, uintptr(id), uintptr(unsafe.Pointer(u16(text))))
	}
	b.k.mu.Lock()
	paused := b.k.Set.Paused
	b.k.mu.Unlock()
	add(1, "Open Markedsloggen")
	add(2, "Statistics")
	if paused {
		add(3, "Resume collecting")
	} else {
		add(3, "Pause collecting")
	}
	add(7, "Dashboard")
	add(4, "Open Kuppjeger add-on")
	if b.updWait != nil {
		add(6, "Install update "+b.updWait.Manifest.Version+" now (collecting carries on after)")
	}
	pAppendMenuW.Call(m, MF_SEPARATOR, 0, 0)
	add(5, "Exit Markedsloggen")
	var pt POINT
	pGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	pSetForegroundWindow.Call(a.hwnd)
	cmd, _, _ := pTrackPopupMenu.Call(m, TPM_RIGHTBUTTON|TPM_RETURNCMD, uintptr(pt.X), uintptr(pt.Y), 0, a.hwnd, 0)
	switch cmd {
	case 1:
		a.bringToFront()
	case 2:
		a.bringToFront()
		a.showPage(bpStats)
	case 3:
		a.togglePause()
	case 4:
		openKuppjeger()
	case 7:
		a.openDashboard()
	case 5:
		a.exit()
	case 6:
		a.b.k.logf("Stopping the collection to install the update – it carries on from here after the restart")
		a.b.k.Stop() // the pass is saved; the update installs when it has stopped
	}
}

// updateWhenIdle installs a waiting update once no category is being collected.
func (a *App) updateWhenIdle() {
	b := a.b
	if b == nil || b.updWait == nil {
		return
	}
	b.k.mu.Lock()
	running := b.k.Running
	b.k.mu.Unlock()
	if running != "" {
		return
	}
	p := b.updWait
	b.updWait = nil
	a.st.mu.Lock()
	a.pendingUp = p
	a.st.mu.Unlock()
	a.onUpdateReady()
	b.k.mu.Lock() // still here: the update was declined or failed
	b.k.Hold = false
	b.k.mu.Unlock()
	b.k.Poke()
}

// fileSize writes a byte count the way Explorer does: KB, MB or GB.
func fileSize(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 10<<20:
		return fmt.Sprintf("%.0f MB", float64(n)/(1<<20))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	default:
		return fmt.Sprintf("%d KB", (n+1023)/1024)
	}
}

func (a *App) storeVegvesenKey(key string) {
	a.b.k.mu.Lock()
	a.b.k.Set.VegvesenKey = key
	a.b.k.Save()
	a.b.k.mu.Unlock()
}

func (a *App) saveVegvesenKey() {
	key := strings.TrimSpace(getText(a.set["vvkey"]))
	a.storeVegvesenKey(key)
	if key == "" {
		setText(a.set["vvstatus"], "Key removed – no more lookups.")
		return
	}
	setText(a.set["vvstatus"], "Key saved. Lookups start after each category's next collection. Use “Test key” to check it now.")
}

// testVegvesenKey looks up one registration number and shows what came back.
func (a *App) testVegvesenKey() {
	key := strings.TrimSpace(getText(a.set["vvkey"]))
	if key == "" {
		setText(a.set["vvstatus"], "Paste your key in the box first.")
		return
	}
	plate := ""
	for _, id := range []string{"car", "mc", "caravan"} { // a registration number from your own data
		if b, err := os.ReadFile(platesPath(a.b.k.shardFile(id))); err == nil {
			var m map[string]string
			if json.Unmarshal(b, &m) == nil {
				for _, p := range m {
					if len(p) <= 7 {
						plate = p
						break
					}
				}
			}
		}
		if plate != "" {
			break
		}
	}
	if plate == "" {
		vals, ok := a.askStrings(a.hwnd, "Test key", "No registration numbers collected yet. Type one to look up (e.g. your own car's).", []string{"Registration no."}, []string{""})
		if !ok || strings.TrimSpace(vals[0]) == "" {
			return
		}
		plate = strings.ToUpper(strings.ReplaceAll(vals[0], " ", ""))
	}
	setText(a.set["vvstatus"], "Looking up "+plate+" …")
	safeGo("testing the vegvesen key", func() {
		vi, err := vegvesenLookup(key, plate)
		postResult(a.hwnd, func() {
			switch {
			case err != nil:
				setText(a.set["vvstatus"], "✕ "+err.Error())
			case vi.NotFound:
				setText(a.set["vvstatus"], "✓ The key works, but "+plate+" wasn't found in the register.")
			default:
				d := func(n int) string {
					if n == 0 {
						return "–"
					}
					return dayTime(n).Format("02.01.2006")
				}
				a.storeVegvesenKey(key) // it works: keep it
				setText(a.set["vvstatus"], fmt.Sprintf("✓ The key works and is saved. %s: %s %s · first registered in Norway %s · current owner since %s · EU-kontroll last %s, next due %s",
					plate, vi.Make, vi.Model, d(vi.FirstRegNorway), d(vi.RegToOwner), d(vi.EULast), d(vi.EUNext)))
			}
		})
	})
}

// serverMode: the data comes from the home server. It also shows the right
// controls for it on the Collect and Overview pages.
func (a *App) serverMode() bool {
	b := a.b
	b.k.mu.Lock()
	on := b.k.fromServer()
	b.k.mu.Unlock()
	for _, h := range b.localOnly {
		a.setHidden(h, on)
	}
	for _, h := range b.serverOnly {
		a.setHidden(h, !on)
	}
	for _, h := range b.ovLocal {
		a.setHidden(h, on)
	}
	return on
}

func (a *App) saveServerAddr() {
	addr := strings.TrimSpace(getText(a.set["srvaddr"]))
	if addr == "" {
		addr = defaultServer
	}
	a.b.k.mu.Lock()
	a.b.k.Set.Server = addr
	a.b.k.Save()
	a.b.k.mu.Unlock()
	setText(a.set["srvstatus"], "Saved: "+normServer(addr))
	a.fetchNow()
}
