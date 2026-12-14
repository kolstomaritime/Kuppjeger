//go:build windows

package main

import (
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

const (
	mainClass = "KuppjegerMain"
	dlgClass  = "KuppjegerDialog"

	msgRefresh     = WM_APP + 1
	msgShow        = WM_APP + 2
	msgEvents      = WM_APP + 3
	msgUpdateReady = WM_APP + 4
	msgDlgResult   = WM_APP + 5
	msgQuitForUpd  = WM_APP + 6
	msgTray        = WM_APP + 10

	timerStatus = 1
)

const (
	pgDeals = iota
	pgSearches
	pgListings
	pgSettings
	pgLog
	pageCount
)

var (
	pRegisterWindowMessageW = user32.NewProc("RegisterWindowMessageW")
	pGetAncestor            = user32.NewProc("GetAncestor")
	pSetWindowPos           = user32.NewProc("SetWindowPos")
	pGetDC                  = user32.NewProc("GetDC")
	pReleaseDC              = user32.NewProc("ReleaseDC")
)

type handler interface {
	proc(h uintptr, msg uint32, w, l uintptr) (uintptr, bool)
}

var (
	handlers   = map[uintptr]handler{}
	creating   handler
	wndProcPtr = syscall.NewCallback(wndProc)
	taskbarMsg uint32
	hInstance  uintptr
)

func wndProc(h uintptr, msg uint32, w, l uintptr) uintptr {
	hd := handlers[h]
	if hd == nil && creating != nil {
		hd = creating
		handlers[h] = hd
		if a, ok := hd.(*App); ok && a.hwnd == 0 {
			a.hwnd = h
		}
		if d, ok := hd.(*SearchDialog); ok && d.h == 0 {
			d.h = h
		}
	}
	if hd != nil {
		if r, done := hd.proc(h, msg, w, l); done {
			return r
		}
	}
	r, _, _ := pDefWindowProcW.Call(h, uintptr(msg), w, l)
	return r
}

type App struct {
	st          *Store
	eng         *Engine
	hwnd        uintptr
	scale       float64
	font        uintptr
	bold        uintptr
	big         uintptr
	icon        uintptr
	iconBig     uintptr
	tab         uintptr
	status      uintptr
	cur         int
	pages       [pageCount][]uintptr
	lists       []*ListView
	cmds        map[uint16]func()
	nextID      uint16
	hints       map[uintptr]bool
	whiteBr     uintptr
	refreshQ    int32
	pendingEv   []Event
	pendingUp   *UpdatePackage
	balloonTo   string
	balloonIcon uintptr
	trayShown   bool
	hiddenTip   bool
	quitting    bool
	startHidden bool

	// Good buys
	dealsInfo uintptr
	deals     *ListView
	// Searches
	searchInfo uintptr
	searches   *ListView
	btnPause   uintptr
	// All listings
	filter    uintptr
	showGone  uintptr
	listInfo  uintptr
	all       *ListView
	filterIDs []string
	// Settings
	set       map[string]uintptr
	setLayout []placed
	// Log
	logEdit uintptr
	logSig  int

	layouts [pageCount]func(w, h int)
}

type placed struct {
	h           uintptr
	x, y, w, hh int
}

func (a *App) px(v int) int { return int(math.Round(float64(v) * a.scale)) }

func (a *App) id(fn func()) uint16 {
	a.nextID++
	a.cmds[a.nextID] = fn
	return a.nextID
}

// ctl creates a child control on a page (page -1 = always visible).
func (a *App) ctl(page int, class, text string, style, ex uint32, id uint16) uintptr {
	vis := uint32(0)
	if page < 0 || page == a.cur {
		vis = WS_VISIBLE
	}
	h, _, _ := pCreateWindowExW.Call(uintptr(ex), uintptr(unsafe.Pointer(u16(class))), uintptr(unsafe.Pointer(u16(text))),
		uintptr(WS_CHILD|vis|style), 0, 0, 10, 10, a.hwnd, uintptr(id), hInstance, 0)
	sendMsg(h, WM_SETFONT, a.font, 1)
	if page >= 0 {
		a.pages[page] = append(a.pages[page], h)
	}
	return h
}

func (a *App) button(page int, text string, fn func()) uintptr {
	return a.ctl(page, "BUTTON", text, WS_TABSTOP|BS_PUSHBUTTON, 0, a.id(fn))
}

func (a *App) check(page int, text string, fn func()) uintptr {
	if fn == nil {
		fn = func() {}
	}
	return a.ctl(page, "BUTTON", text, WS_TABSTOP|BS_AUTOCHECKBOX, 0, a.id(fn))
}

func (a *App) label(page int, text string, hint bool) uintptr {
	h := a.ctl(page, "STATIC", text, SS_LEFT|SS_NOTIFY, 0, 0)
	if hint {
		a.hints[h] = true
	}
	return h
}

func (a *App) edit(page int, text string, style uint32) uintptr {
	return a.ctl(page, "EDIT", text, WS_TABSTOP|ES_AUTOHSCROLL|style, WS_EX_CLIENTEDGE, 0)
}

func (a *App) cue(h uintptr, text string) {
	sendMsg(h, EM_SETCUEBANNER, 1, uintptr(unsafe.Pointer(u16(text))))
}

func makeFonts(scale float64) (normal, bold, big uintptr) {
	var ncm NONCLIENTMETRICS
	ncm.CbSize = uint32(unsafe.Sizeof(ncm))
	pSystemParametersInfoW.Call(SPI_GETNONCLIENTMETRICS, uintptr(ncm.CbSize), uintptr(unsafe.Pointer(&ncm)), 0)
	lf := ncm.MessageFont
	if lf.Height == 0 {
		lf.Height = -int32(math.Round(12 * scale))
		copy(lf.FaceName[:], syscall.StringToUTF16("Segoe UI"))
	}
	normal, _, _ = pCreateFontIndirectW.Call(uintptr(unsafe.Pointer(&lf)))
	b := lf
	b.Weight = 600
	bold, _, _ = pCreateFontIndirectW.Call(uintptr(unsafe.Pointer(&b)))
	g := b
	g.Height = int32(float64(lf.Height) * 1.35)
	big, _, _ = pCreateFontIndirectW.Call(uintptr(unsafe.Pointer(&g)))
	return
}

func loadIcon(size int) uintptr {
	dib := iconDIB(size)
	h, _, _ := pCreateIconFromResEx.Call(uintptr(unsafe.Pointer(&dib[0])), uintptr(len(dib)), 1, 0x00030000, uintptr(size), uintptr(size), 0)
	return h
}

func registerClass(name string, icon, iconSm uintptr, bg uintptr) {
	cur, _, _ := pLoadCursorW.Call(0, 32512)
	wc := WNDCLASSEX{Style: 0x3 /*CS_HREDRAW|CS_VREDRAW*/, WndProc: wndProcPtr, Instance: hInstance, Icon: icon, IconSm: iconSm,
		Cursor: cur, Background: bg, ClassName: u16(name)}
	wc.Size = uint32(unsafe.Sizeof(wc))
	pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
}

func initUI() {
	runtime.LockOSThread()
	pSetProcessDpiAwareCtx.Call(^uintptr(1)) // DPI_AWARENESS_CONTEXT_SYSTEM_AWARE (-2)
	icc := [2]uint32{8, 0x0000FFFF}
	pInitCommonControlsEx.Call(uintptr(unsafe.Pointer(&icc[0])))
	hInstance, _, _ = pGetModuleHandleW.Call(0)
	r, _, _ := pRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(u16("TaskbarCreated"))))
	taskbarMsg = uint32(r)
}

func runApp(st *Store, eng *Engine, startHidden bool, afterUpdateFrom string) {
	a := &App{st: st, eng: eng, cmds: map[uint16]func(){}, nextID: 100, hints: map[uintptr]bool{}, set: map[string]uintptr{}, startHidden: startHidden}
	dpi, _, _ := pGetDpiForSystem.Call()
	if dpi == 0 {
		dpi = 96
	}
	a.scale = float64(dpi) / 96
	a.font, a.bold, a.big = makeFonts(a.scale)
	a.icon = loadIcon(int(16 * a.scale))
	a.iconBig = loadIcon(int(32 * a.scale))
	a.whiteBr, _, _ = pGetSysColorBrush.Call(COLOR_WINDOW)
	registerClass(mainClass, a.iconBig, a.icon, COLOR_WINDOW+1)
	registerClass(dlgClass, a.iconBig, a.icon, COLOR_WINDOW+1)

	creating = a
	w, h := a.px(1120), a.px(760)
	pCreateWindowExW.Call(WS_EX_CONTROLPARENT, uintptr(unsafe.Pointer(u16(mainClass))), uintptr(unsafe.Pointer(u16("Kuppjeger – FINN bargain tracker"))),
		WS_OVERLAPPEDWINDOW|WS_CLIPCHILDREN, CW_USEDEFAULT, CW_USEDEFAULT, uintptr(w), uintptr(h), 0, 0, hInstance, 0)
	creating = nil
	if a.hwnd == 0 {
		msgBox(0, "Kuppjeger could not open its window.", "Kuppjeger", MB_ICONERROR)
		return
	}
	a.build()
	a.addTray()

	logHook = func() { a.requestRefresh() }
	eng.OnChange = func() { a.requestRefresh() }
	eng.OnEvents = func(ev []Event) {
		st.mu.Lock()
		a.pendingEv = append(a.pendingEv, ev...)
		st.mu.Unlock()
		postMsg(a.hwnd, msgEvents, 0, 0)
	}
	eng.OnUpdateReady = func(p *UpdatePackage) {
		st.mu.Lock()
		a.pendingUp = p
		st.mu.Unlock()
		postMsg(a.hwnd, msgUpdateReady, 0, 0)
	}

	if startHidden {
		showWin(a.hwnd, SW_HIDE)
	} else {
		showWin(a.hwnd, SW_SHOWNORMAL)
	}
	a.refresh()
	pSetTimer.Call(a.hwnd, timerStatus, 20000, 0)
	if afterUpdateFrom != "" {
		a.balloon("Kuppjeger updated to "+appVersion, "Your searches and price history are all kept.", "")
	}
	eng.Start()

	var m MSG
	for {
		r, _, _ := pGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		root, _, _ := pGetAncestor.Call(m.Hwnd, 2)
		if root != 0 {
			if r, _, _ := pIsDialogMessageW.Call(root, uintptr(unsafe.Pointer(&m))); r != 0 {
				continue
			}
		}
		pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		pDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	a.removeTray()
}

func (a *App) requestRefresh() {
	if atomic.CompareAndSwapInt32(&a.refreshQ, 0, 1) {
		postMsg(a.hwnd, msgRefresh, 0, 0)
	}
}

// ---------------------------------------------------------------- building

func (a *App) build() {
	a.tab = a.ctl(-1, "SysTabControl32", "", WS_TABSTOP|WS_CLIPSIBLINGS, 0, 0)
	for i, t := range []string{"  Good buys  ", "  Searches  ", "  All listings  ", "  Settings  ", "  Log  "} {
		it := TCITEM{Mask: TCIF_TEXT, Text: u16(t)}
		sendMsg(a.tab, TCM_INSERTITEMW, uintptr(i), uintptr(unsafe.Pointer(&it)))
	}
	a.status = a.ctl(-1, "msctls_statusbar32", "", SBARS_SIZEGRIP, 0, 0)

	// Good buys
	a.dealsInfo = a.label(pgDeals, "", false)
	bOpen := a.button(pgDeals, "Open ad", func() { a.openListing(a.deals.Selected()) })
	bHist := a.button(pgDeals, "Price history", func() { a.showHistory(a.deals.Selected()) })
	bHide := a.button(pgDeals, "Hide", func() { a.dismiss(a.deals.Selected()) })
	bShow := a.button(pgDeals, "Show hidden", func() { a.undismissAll() })
	bCheck := a.button(pgDeals, "Check now", func() { a.eng.CheckNow(); a.refresh() })
	a.deals = a.newListView(pgDeals, []Col{{"Found", 105, false}, {"Listing", 330, false}, {"Price", 95, true}, {"Typical", 95, true},
		{"Below", 62, true}, {"Price cut", 120, false}, {"Year", 50, true}, {"Km", 80, true}, {"Location", 110, false}, {"Search", 140, false}}, 0, true)
	a.layouts[pgDeals] = func(w, h int) {
		y := a.top()
		bw, bh, g := a.px(110), a.px(28), a.px(8)
		x := a.px(12)
		for _, b := range []uintptr{bOpen, bHist, bHide, bShow} {
			moveWin(b, x, y, bw, bh)
			x += bw + g
		}
		moveWin(bCheck, w-a.px(12)-bw, y, bw, bh)
		moveWin(a.dealsInfo, a.px(12), y+bh+a.px(8), w-a.px(24), a.px(20))
		ly := y + bh + a.px(32)
		moveWin(a.deals.h, a.px(12), ly, w-a.px(24), h-ly-a.px(8))
	}

	// Searches
	a.searchInfo = a.label(pgSearches, "", false)
	bAdd := a.button(pgSearches, "Add search…", func() { a.editSearch("") })
	bEdit := a.button(pgSearches, "Edit…", func() { a.editSearch(a.searches.Selected()) })
	a.btnPause = a.button(pgSearches, "Pause", func() { a.toggleSearch(a.searches.Selected()) })
	bDel := a.button(pgSearches, "Delete", func() { a.deleteSearch(a.searches.Selected()) })
	bList := a.button(pgSearches, "Show listings", func() { a.showListingsFor(a.searches.Selected()) })
	bWeb := a.button(pgSearches, "Open on FINN", func() {
		if s := a.st.findSearch(a.searches.Selected()); s != nil {
			shellOpen(s.URL)
		}
	})
	a.searches = a.newListView(pgSearches, []Col{{"Search", 230, false}, {"Market", 80, false}, {"Listings", 75, true}, {"Tracked", 70, true},
		{"Median", 95, true}, {"Good buy at", 85, true}, {"Price range", 140, false}, {"Status", 75, false}, {"Last checked", 120, false}, {"Problem", 220, false}}, 0, false)
	a.layouts[pgSearches] = func(w, h int) {
		y := a.top()
		bw, bh, g := a.px(110), a.px(28), a.px(8)
		x := a.px(12)
		for _, b := range []uintptr{bAdd, bEdit, a.btnPause, bDel, bList, bWeb} {
			moveWin(b, x, y, bw, bh)
			x += bw + g
		}
		moveWin(a.searchInfo, a.px(12), y+bh+a.px(8), w-a.px(24), a.px(20))
		ly := y + bh + a.px(32)
		moveWin(a.searches.h, a.px(12), ly, w-a.px(24), h-ly-a.px(8))
	}

	// All listings
	a.filter = a.ctl(pgListings, "COMBOBOX", "", WS_TABSTOP|CBS_DROPDOWNLIST|WS_VSCROLL, 0, a.id(func() { a.refreshListings() }))
	a.showGone = a.check(pgListings, "Include sold / removed", func() { a.refreshListings() })
	a.listInfo = a.label(pgListings, "", true)
	bOpen2 := a.button(pgListings, "Open ad", func() { a.openListing(a.all.Selected()) })
	bHist2 := a.button(pgListings, "Price history", func() { a.showHistory(a.all.Selected()) })
	a.all = a.newListView(pgListings, []Col{{"Listing", 320, false}, {"Price", 95, true}, {"Typical", 95, true}, {"Diff", 60, true},
		{"Year", 50, true}, {"Km", 80, true}, {"Location", 110, false}, {"Seller", 80, false}, {"First seen", 105, false}, {"Status", 120, false}}, 3, true)
	a.layouts[pgListings] = func(w, h int) {
		y := a.top()
		bh := a.px(28)
		moveWin(a.filter, a.px(12), y+a.px(2), a.px(260), a.px(300))
		moveWin(a.showGone, a.px(284), y+a.px(4), a.px(190), a.px(22))
		moveWin(bOpen2, w-a.px(12)-a.px(110)*2-a.px(8), y, a.px(110), bh)
		moveWin(bHist2, w-a.px(12)-a.px(110), y, a.px(110), bh)
		moveWin(a.listInfo, a.px(12), y+bh+a.px(8), w-a.px(24), a.px(20))
		ly := y + bh + a.px(32)
		moveWin(a.all.h, a.px(12), ly, w-a.px(24), h-ly-a.px(8))
	}

	a.buildSettings()

	// Log
	a.logEdit = a.ctl(pgLog, "EDIT", "", ES_MULTILINE|ES_READONLY|ES_AUTOVSCROLL|WS_VSCROLL|WS_TABSTOP, WS_EX_CLIENTEDGE, 0)
	bFolder := a.button(pgLog, "Open data folder", func() { shellOpen(a.st.dir) })
	a.layouts[pgLog] = func(w, h int) {
		y := a.top()
		moveWin(bFolder, a.px(12), y, a.px(140), a.px(28))
		moveWin(a.logEdit, a.px(12), y+a.px(36), w-a.px(24), h-y-a.px(44))
	}
	a.layout()
}

func (a *App) top() int { return a.px(40) }

func (a *App) buildSettings() {
	P := pgSettings
	s := a.set
	type item struct {
		key   string
		h     uintptr
		x, y  int
		w, hh int
	}
	var items []item
	add := func(key string, h uintptr, x, y, w, hh int) {
		if key != "" {
			s[key] = h
		}
		items = append(items, item{key, h, x, y, w, hh})
	}
	grp := func(text string, x, y, w, hh int) {
		g := a.ctl(P, "BUTTON", text, BS_GROUPBOX|WS_CLIPSIBLINGS, 0, 0)
		sendMsg(g, WM_SETFONT, a.bold, 1)
		add("", g, x, y, w, hh)
	}
	lbl := func(text string, x, y, w int) { add("", a.label(P, text, false), x, y+3, w, 20) }
	hint := func(text string, x, y, w, hh int) { add("", a.label(P, text, true), x, y, w, hh) }
	num := func(key string, x, y int) { add(key, a.edit(P, "", ES_NUMBER), x, y, 60, 24) }
	txt := func(key string, x, y, w int, style uint32, cue string) {
		h := a.edit(P, "", style)
		if cue != "" {
			a.cue(h, cue)
		}
		add(key, h, x, y, w, 24)
	}
	chk := func(key, text string, x, y, w int) { add(key, a.check(P, text, nil), x, y, w, 22) }
	btn := func(text string, x, y, w int, fn func()) { add("", a.button(P, text, fn), x, y, w, 28) }

	// Left column
	L, W := 12, 520
	grp("Automatic searching", L, 0, W, 214)
	lbl("Check FINN every", L+16, 28, 200)
	num("interval", L+250, 28)
	lbl("minutes (10 or more)", L+318, 28, 180)
	lbl("Pages to read per search", L+16, 60, 220)
	num("pages", L+250, 60)
	lbl("about 50 listings per page", L+318, 60, 190)
	lbl("Good buy when below typical by", L+16, 92, 230)
	num("below", L+250, 92)
	lbl("%", L+318, 92, 40)
	lbl("Alert on price cuts of at least", L+16, 124, 230)
	num("drop", L+250, 124)
	lbl("%", L+318, 124, 40)
	lbl("Similar listings needed to judge", L+16, 156, 230)
	num("samples", L+250, 156)
	chk("paused", "Pause all automatic checks", L+16, 184, 300)

	grp("Alerts", L, 226, W, 330)
	chk("popups", "Windows notification for each new find", L+16, 252, 330)
	btn("Test notification", L+360, 248, 140, func() {
		a.balloon("Kuppjeger test", "Notifications are working. Click to open FINN.", "https://www.finn.no/")
	})
	chk("email", "Email me a summary of new finds", L+16, 284, 330)
	btn("Send test email", L+360, 280, 140, func() { a.testEmail() })
	lbl("Send to", L+16, 318, 110)
	txt("to", L+130, 318, 370, 0, "you@example.com (comma-separate several)")
	lbl("Sender address", L+16, 350, 110)
	txt("from", L+130, 350, 370, 0, "usually the same as the login")
	lbl("Mail server", L+16, 382, 110)
	txt("host", L+130, 382, 230, 0, "smtp.gmail.com")
	lbl("Port", L+372, 382, 40)
	num("port", L+420, 382)
	lbl("Login", L+16, 414, 110)
	txt("user", L+130, 414, 370, 0, "your email address")
	lbl("Password", L+16, 446, 110)
	txt("pass", L+130, 446, 370, ES_PASSWORD, "")
	hint("Gmail needs an app password: Google Account → Security → 2-Step Verification → App passwords. Outlook/Hotmail: smtp-mail.outlook.com, port 587. The password is saved in settings.json in your data folder.", L+16, 480, W-32, 64)

	// Right column
	R, RW := 548, 500
	grp("Program and updates", R, 0, RW, 378)
	chk("autostart", "Start Kuppjeger with Windows (in the tray)", R+16, 26, 400)
	chk("autoinst", "Install updates automatically", R+16, 56, 400)
	chk("watchdl", "Look for update files in my Downloads folder", R+16, 86, 400)
	lbl("GitHub repository", R+16, 120, 130)
	txt("repo", R+150, 120, 330, 0, "owner/name  (optional)")
	hint("Updates must be signed with Kuppjeger's key, so other files are never installed automatically.", R+16, 150, RW-32, 36)
	btn("Check for updates now", R+16, 192, 170, func() {
		a.eng.CheckUpdatesNow()
		a.balloon("Checking for updates", "Kuppjeger will tell you if a new version is found.", "")
	})
	btn("Install update from file…", R+196, 192, 180, func() { a.installFromFile() })
	btn("Roll back to previous version", R+16, 228, 220, func() { a.rollback() })
	add("version", a.label(P, "", true), R+250, 234, 230, 20)
	add("installinfo", a.label(P, "", true), R+16, 268, RW-32, 40)
	add("installbtn", a.button(P, "Install on this PC…", func() { a.installHere() }), R+16, 312, 170, 28)
	btn("Uninstall…", R+196, 312, 120, func() { a.uninstallAsk() })

	grp("Your data", R, 390, RW, 120)
	add("datadir", a.label(P, "", true), R+16, 416, RW-32, 40)
	btn("Open data folder", R+16, 462, 150, func() { shellOpen(a.st.dir) })
	btn("Exit Kuppjeger", R+176, 462, 150, func() { a.exit() })

	saveBtn := a.ctl(P, "BUTTON", "Save settings", WS_TABSTOP|BS_DEFPUSHBUTTON, 0, a.id(func() { a.saveSettings() }))
	add("", saveBtn, L, 568, 140, 32)
	add("savemsg", a.label(P, "", true), L+156, 575, 360, 22)

	a.layouts[pgSettings] = func(w, h int) {
		y0 := a.top() + a.px(6)
		for _, it := range items {
			moveWin(it.h, a.px(it.x), y0+a.px(it.y), a.px(it.w), a.px(it.hh))
		}
	}
}

func (a *App) layout() {
	r := clientRect(a.hwnd)
	w, h := int(r.Right), int(r.Bottom)
	sendMsg(a.status, WM_SIZE, 0, 0)
	sr := clientRect(a.status)
	sbH := int(sr.Bottom)
	parts := []int32{int32(w - a.px(330)), int32(w - a.px(110)), -1}
	sendMsg(a.status, SB_SETPARTS, 3, uintptr(unsafe.Pointer(&parts[0])))
	moveWin(a.tab, a.px(8), a.px(6), w-a.px(16), a.px(28))
	for i, f := range a.layouts {
		if f != nil && (i == a.cur) {
			f(w, h-sbH)
		}
	}
}

func (a *App) showPage(p int) {
	for i := range a.pages {
		for _, h := range a.pages[i] {
			if i == p {
				showWin(h, SW_SHOW)
			} else {
				showWin(h, SW_HIDE)
			}
		}
	}
	a.cur = p
	sendMsg(a.tab, TCM_SETCURSEL, uintptr(p), 0)
	a.layout()
	if p == pgSettings {
		a.loadSettings()
	}
	a.refresh()
}

// ---------------------------------------------------------------- window procedure

func (a *App) proc(h uintptr, msg uint32, w, l uintptr) (uintptr, bool) {
	switch msg {
	case WM_SIZE:
		if a.tab != 0 {
			a.layout()
		}
		return 0, true
	case WM_GETMINMAXINFO:
		mm := (*MINMAXINFO)(unsafe.Pointer(l))
		mm.MinTrackSize = POINT{int32(a.px(1080)), int32(a.px(720))}
		return 0, true
	case WM_COMMAND:
		id := uint16(w & 0xffff)
		code := uint16(w >> 16)
		if fn := a.cmds[id]; fn != nil && (code == BN_CLICKED || code == CBN_SELCHANGE) {
			fn()
			return 0, true
		}
	case WM_NOTIFY:
		hdr := (*NMHDR)(unsafe.Pointer(l))
		if hdr.HwndFrom == a.tab && hdr.Code == TCN_SELCHANGE {
			a.showPage(int(sendMsg(a.tab, TCM_GETCURSEL, 0, 0)))
			return 0, true
		}
		for _, lv := range a.lists {
			if hdr.HwndFrom != lv.h {
				continue
			}
			switch hdr.Code {
			case NM_CUSTOMDRAW:
				return lv.customDraw((*NMLVCUSTOMDRAW)(unsafe.Pointer(l))), true
			case LVN_COLUMNCLICK:
				lv.onColumnClick(int((*NMLISTVIEW)(unsafe.Pointer(l)).SubItem))
				return 0, true
			case NM_DBLCLK:
				switch lv {
				case a.deals, a.all:
					a.openListing(lv.Selected())
				case a.searches:
					a.editSearch(lv.Selected())
				}
				return 0, true
			case NM_RCLICK:
				a.listMenu(lv)
				return 0, true
			case LVN_ITEMCHANGED:
				if lv == a.searches {
					a.updatePauseLabel()
				}
			}
		}
	case WM_CTLCOLORSTATIC, WM_CTLCOLORBTN:
		pSetBkColor.Call(w, uintptr(rgb(255, 255, 255)))
		if a.hints[l] {
			pSetTextColor.Call(w, uintptr(rgb(96, 104, 114)))
		}
		return a.whiteBr, true
	case WM_TIMER:
		a.updateStatus()
		return 0, true
	case WM_CLOSE:
		if a.quitting {
			break
		}
		showWin(h, SW_HIDE)
		if !a.hiddenTip {
			a.hiddenTip = true
			a.balloon("Kuppjeger is still watching FINN", "It keeps running in the tray. Right-click the icon to exit.", "")
		}
		return 0, true
	case WM_QUERYENDSESSION:
		a.st.mu.Lock()
		a.st.Save()
		a.st.mu.Unlock()
		return 1, true
	case WM_DESTROY:
		pPostQuitMessage.Call(0)
		return 0, true
	case msgRefresh:
		atomic.StoreInt32(&a.refreshQ, 0)
		a.refresh()
		return 0, true
	case msgShow:
		a.bringToFront()
		return 0, true
	case msgEvents:
		a.st.mu.Lock()
		ev := a.pendingEv
		a.pendingEv = nil
		popups := a.st.Config.Popups
		a.st.mu.Unlock()
		if popups && len(ev) > 0 {
			a.notifyEvents(ev)
		}
		a.refresh()
		return 0, true
	case msgUpdateReady:
		a.onUpdateReady()
		return 0, true
	case msgQuitForUpd:
		a.exit()
		return 0, true
	case msgRunFns:
		for {
			select {
			case fn := <-uiQueue:
				fn()
				continue
			default:
			}
			break
		}
		return 0, true
	case msgTray:
		ev := uint32(l & 0xffff)
		switch ev {
		case NIN_SELECT, NIN_KEYSELECT, WM_LBUTTONDBLCLK, WM_LBUTTONUP:
			a.bringToFront()
		case WM_CONTEXTMENU, WM_RBUTTONUP:
			a.trayMenu()
		case NIN_BALLOONUSERCLICK:
			if a.balloonTo == "#deals" || a.balloonTo == "" {
				a.bringToFront()
				if a.balloonTo == "#deals" {
					a.showPage(pgDeals)
				}
			} else {
				shellOpen(a.balloonTo)
			}
		}
		return 0, true
	}
	if taskbarMsg != 0 && msg == taskbarMsg {
		a.trayShown = false
		a.addTray()
		return 0, true
	}
	return 0, false
}

func (a *App) bringToFront() {
	showWin(a.hwnd, SW_SHOW)
	if r, _, _ := pIsIconic.Call(a.hwnd); r != 0 {
		showWin(a.hwnd, SW_RESTORE)
	}
	pSetForegroundWindow.Call(a.hwnd)
	a.refresh()
}

func (a *App) exit() {
	a.quitting = true
	a.st.mu.Lock()
	a.st.Save()
	a.st.mu.Unlock()
	a.removeTray()
	pDestroyWindow.Call(a.hwnd)
}

// ---------------------------------------------------------------- tray

func (a *App) trayData() NOTIFYICONDATA {
	var nd NOTIFYICONDATA
	nd.CbSize = uint32(unsafe.Sizeof(nd))
	nd.Wnd = a.hwnd
	nd.ID = 1
	return nd
}

func (a *App) addTray() {
	nd := a.trayData()
	nd.Flags = NIF_MESSAGE | NIF_ICON | NIF_TIP | NIF_SHOWTIP
	nd.CallbackMessage = msgTray
	nd.Icon = a.icon
	copy(nd.Tip[:], syscall.StringToUTF16("Kuppjeger – watching FINN"))
	r, _, _ := pShellNotifyIconW.Call(NIM_ADD, uintptr(unsafe.Pointer(&nd)))
	if r != 0 {
		nd.Version = 4
		pShellNotifyIconW.Call(NIM_SETVERSION, uintptr(unsafe.Pointer(&nd)))
		a.trayShown = true
	}
}

func (a *App) removeTray() {
	if !a.trayShown {
		return
	}
	nd := a.trayData()
	pShellNotifyIconW.Call(NIM_DELETE, uintptr(unsafe.Pointer(&nd)))
	a.trayShown = false
}

func (a *App) setTrayTip(tip string) {
	if !a.trayShown {
		return
	}
	nd := a.trayData()
	nd.Flags = NIF_TIP | NIF_SHOWTIP
	if len(tip) > 120 {
		tip = tip[:120]
	}
	copy(nd.Tip[:127], syscall.StringToUTF16(tip))
	pShellNotifyIconW.Call(NIM_MODIFY, uintptr(unsafe.Pointer(&nd)))
}

// balloon shows a Windows notification. link: URL to open on click,
// "#deals" for the Good buys tab, "" to just open the window.
func (a *App) balloon(title, text, link string) {
	if !a.trayShown {
		a.addTray()
	}
	a.balloonTo = link
	nd := a.trayData()
	nd.Flags = NIF_INFO
	nd.InfoFlags = NIIF_USER | NIIF_LARGE_ICON
	if a.balloonIcon == 0 {
		a.balloonIcon = loadIcon(int(48 * a.scale))
	}
	nd.BalloonIcon = a.balloonIcon
	tr := func(s string, n int) []uint16 {
		u := syscall.StringToUTF16(s)
		if len(u) > n-1 {
			u = append(u[:n-2], 0)
		}
		return u
	}
	copy(nd.InfoTitle[:], tr(title, 64))
	copy(nd.Info[:], tr(text, 256))
	pShellNotifyIconW.Call(NIM_MODIFY, uintptr(unsafe.Pointer(&nd)))
}

func (a *App) trayMenu() {
	m, _, _ := pCreatePopupMenu.Call()
	defer pDestroyMenu.Call(m)
	add := func(id int, text string, flags uint32) {
		pAppendMenuW.Call(m, uintptr(flags), uintptr(id), uintptr(unsafe.Pointer(u16(text))))
	}
	a.st.mu.Lock()
	paused := a.st.Config.Paused
	nDeals := len(a.st.visibleDeals(time.Now()))
	a.st.mu.Unlock()
	add(1, "Open Kuppjeger", 0)
	add(2, fmt.Sprintf("Good buys (%d)", nDeals), 0)
	add(3, "Check FINN now", 0)
	if paused {
		add(4, "Resume automatic checks", 0)
	} else {
		add(4, "Pause automatic checks", 0)
	}
	pAppendMenuW.Call(m, MF_SEPARATOR, 0, 0)
	add(5, "Exit Kuppjeger", 0)
	var pt POINT
	pGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	pSetForegroundWindow.Call(a.hwnd)
	cmd, _, _ := pTrackPopupMenu.Call(m, TPM_RIGHTBUTTON|TPM_RETURNCMD, uintptr(pt.X), uintptr(pt.Y), 0, a.hwnd, 0)
	switch cmd {
	case 1:
		a.bringToFront()
	case 2:
		a.bringToFront()
		a.showPage(pgDeals)
	case 3:
		a.eng.CheckNow()
	case 4:
		a.st.mu.Lock()
		a.st.Config.Paused = !paused
		a.st.Save()
		a.st.mu.Unlock()
		a.refresh()
	case 5:
		a.exit()
	}
}

func (a *App) notifyEvents(ev []Event) {
	if len(ev) == 1 {
		t, b := eventLine(ev[0])
		a.balloon(t, b+"\nClick to open the ad.", ev[0].Listing.URL)
		return
	}
	var names []string
	for i, e := range ev {
		if i == 3 {
			names = append(names, fmt.Sprintf("…and %d more", len(ev)-3))
			break
		}
		t, _ := eventLine(e)
		names = append(names, t)
	}
	a.balloon(fmt.Sprintf("Kuppjeger: %d new good buys", len(ev)), strings.Join(names, "\n"), "#deals")
}

// ---------------------------------------------------------------- refresh

func short(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 24*time.Hour && t.Day() == time.Now().Day():
		return "today " + t.Format("15:04")
	case d < 48*time.Hour:
		return "yesterday " + t.Format("15:04")
	}
	return t.Format("02.01 15:04")
}

func krs(v float64) string {
	if v <= 0 {
		return ""
	}
	return kr(v)
}

func kmStr(v int) string {
	if v <= 0 {
		return ""
	}
	return strings.TrimSuffix(kr(float64(v)), " kr")
}

func yearStr(y int) string {
	if y < 1900 {
		return ""
	}
	return strconv.Itoa(y)
}

func tnum(t time.Time) float64 {
	if t.IsZero() {
		return 0
	}
	return float64(t.Unix())
}

func marketOf(u string) string {
	switch {
	case strings.Contains(u, "/mobility/search/car"), strings.Contains(u, "/car/"):
		return "Car"
	case strings.Contains(u, "/boat"):
		return "Boat"
	case strings.Contains(u, "/mobility/search/mc"), strings.Contains(u, "/mc"):
		return "MC"
	case strings.Contains(u, "/realestate"):
		return "Property"
	case strings.Contains(u, "/recommerce"), strings.Contains(u, "/bap"):
		return "Torget"
	}
	return "FINN"
}

var (
	bgDeal = rgb(226, 244, 233)
	bgDrop = rgb(255, 242, 220)
	bgWarn = rgb(255, 232, 214)
)

func (a *App) refresh() {
	a.updateStatus()
	if v, _, _ := pIsWindowVisible.Call(a.hwnd); v == 0 {
		return
	}
	st := a.st
	now := time.Now()
	st.mu.Lock()
	defer st.mu.Unlock()
	names := map[string]string{}
	for _, s := range st.Searches {
		names[s.ID] = s.Name
	}
	switch a.cur {
	case pgDeals:
		var rows []Row
		for _, l := range st.visibleDeals(now) {
			cut := ""
			if l.DropPct > 0 {
				cut = fmt.Sprintf("−%.0f%% (from %s)", l.DropPct, kr(l.DropFrom))
			}
			below := ""
			if l.Typical > 0 {
				below = fmt.Sprintf("%.0f%%", l.BelowPct)
			}
			bg := bgDrop
			if l.IsDeal {
				bg = bgDeal
			}
			if l.BelowPct >= 60 {
				bg = bgWarn
			}
			title := l.Title
			if l.BelowPct >= 60 {
				title = "⚠ " + title + "  (unusually cheap – check carefully)"
			}
			rows = append(rows, Row{Key: l.Key, Bg: bg,
				Cells: []string{short(dealTime(l)), title, krs(l.Price), krs(l.Typical), below, cut, yearStr(l.Year), kmStr(l.Mileage), l.Location, names[l.SearchID]},
				Sort:  []float64{tnum(dealTime(l)), nan(), l.Price, l.Typical, l.BelowPct, l.DropPct, float64(l.Year), float64(l.Mileage), nan(), nan()}})
		}
		a.deals.SetRows(rows)
		info := fmt.Sprintf("%d good %s right now – green: at least %.0f%% under similar listings · yellow: price cut in the last 3 weeks. Double-click to open the ad.",
			len(rows), plural(len(rows), "buy", "buys"), st.Config.BelowPct)
		if len(st.Searches) == 0 {
			info = "No searches yet. Go to the Searches tab and click “Add search…” to tell Kuppjeger what to watch."
		}
		setTextIfChanged(a.dealsInfo, info)
	case pgSearches:
		var rows []Row
		tracked := map[string]int{}
		for _, l := range st.Listings {
			if l.Active {
				tracked[l.SearchID]++
			}
		}
		for _, s := range st.Searches {
			status := "On"
			if !s.Enabled {
				status = "Paused"
			}
			rng := ""
			if s.MinPrice > 0 || s.MaxPrice > 0 {
				rng = strings.TrimSpace(fmt.Sprintf("%s – %s", krs(s.MinPrice), krs(s.MaxPrice)))
			}
			below := s.BelowPct
			if below == 0 {
				below = st.Config.BelowPct
			}
			total := ""
			if s.LastTotal > 0 {
				total = strconv.Itoa(s.LastTotal)
			}
			rows = append(rows, Row{Key: s.ID, Gray: !s.Enabled,
				Cells: []string{s.Name, marketOf(s.URL), total, strconv.Itoa(tracked[s.ID]), krs(s.Median), fmt.Sprintf("%.0f%%", below), rng, status, short(s.LastRun), s.LastError},
				Sort:  []float64{nan(), nan(), float64(s.LastTotal), float64(tracked[s.ID]), s.Median, below, nan(), nan(), tnum(s.LastRun), nan()}})
			if s.LastError != "" {
				rows[len(rows)-1].Bg = bgWarn
			}
		}
		a.searches.SetRows(rows)
		setTextIfChanged(a.searchInfo, fmt.Sprintf("Each search reads the newest ~%d listings every %d minutes. Paste any FINN search address – with your own filters – when you add a search.",
			st.Config.MaxPages*50, st.Config.IntervalMin))
		a.updatePauseLabelLocked()
	case pgListings:
		a.refreshListingsLocked(names)
	case pgLog:
		lines := st.recentLog()
		if len(lines) != a.logSig {
			a.logSig = len(lines)
			for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
				lines[i], lines[j] = lines[j], lines[i]
			}
			setText(a.logEdit, strings.Join(lines, "\r\n"))
		}
	}
}

func setTextIfChanged(h uintptr, s string) {
	if getText(h) != s {
		setText(h, s)
	}
}

func (a *App) refreshListings() {
	a.st.mu.Lock()
	names := map[string]string{}
	for _, s := range a.st.Searches {
		names[s.ID] = s.Name
	}
	a.refreshListingsLocked(names)
	a.st.mu.Unlock()
}

func (a *App) refreshListingsLocked(names map[string]string) {
	st := a.st
	// keep the search filter list in step with the searches
	var ids []string
	for _, s := range st.Searches {
		ids = append(ids, s.ID)
	}
	if strings.Join(ids, ",") != strings.Join(a.filterIDs, ",") {
		sel := int(int32(sendMsg(a.filter, CB_GETCURSEL, 0, 0)))
		oldID := ""
		if sel > 0 && sel-1 < len(a.filterIDs) {
			oldID = a.filterIDs[sel-1]
		}
		sendMsg(a.filter, CB_RESETCONTENT, 0, 0)
		sendMsg(a.filter, CB_ADDSTRING, 0, uintptr(unsafe.Pointer(u16("All searches"))))
		newSel := 0
		for i, s := range st.Searches {
			sendMsg(a.filter, CB_ADDSTRING, 0, uintptr(unsafe.Pointer(u16(s.Name))))
			if s.ID == oldID {
				newSel = i + 1
			}
		}
		sendMsg(a.filter, CB_SETCURSEL, uintptr(newSel), 0)
		a.filterIDs = ids
	}
	sel := int(int32(sendMsg(a.filter, CB_GETCURSEL, 0, 0)))
	want := ""
	if sel > 0 && sel-1 < len(a.filterIDs) {
		want = a.filterIDs[sel-1]
	}
	gone := isChecked(a.showGone)
	var rows []Row
	active, sold := 0, 0
	for _, l := range st.Listings {
		if want != "" && l.SearchID != want {
			continue
		}
		if l.Active {
			active++
		} else {
			sold++
		}
		if !l.Active && !gone {
			continue
		}
		diff := ""
		if l.Typical > 0 {
			diff = fmt.Sprintf("%+.0f%%", -l.BelowPct)
		}
		status := "For sale"
		if !l.Active {
			days := l.GoneAt.Sub(l.FirstSeen).Hours() / 24
			status = fmt.Sprintf("Gone after %.0f %s", math.Max(days, 0), plural(int(math.Round(days)), "day", "days"))
		} else if l.DropPct > 0 {
			status = fmt.Sprintf("Price cut %.0f%%", l.DropPct)
		}
		r := Row{Key: l.Key, Gray: !l.Active,
			Cells: []string{l.Title, krs(l.Price), krs(l.Typical), diff, yearStr(l.Year), kmStr(l.Mileage), l.Location, l.Seller, short(l.FirstSeen), status},
			Sort:  []float64{nan(), l.Price, l.Typical, l.BelowPct, float64(l.Year), float64(l.Mileage), nan(), nan(), tnum(l.FirstSeen), nan()}}
		if l.Active && l.IsDeal {
			r.Bg = bgDeal
		} else if l.Active && l.DropPct > 0 {
			r.Bg = bgDrop
		}
		rows = append(rows, r)
	}
	a.all.SetRows(rows)
	setTextIfChanged(a.listInfo, fmt.Sprintf("%d for sale, %d sold or removed. Kuppjeger remembers listings that disappear and uses their prices to judge new ones. “Diff” is the price compared with similar listings.", active, sold))
}

func (a *App) updateStatus() {
	st := a.st
	st.mu.Lock()
	running, prog := st.Running, st.Progress
	last, next, paused := st.LastCheck, st.NextCheck, st.Config.Paused
	nDeals := len(st.visibleDeals(time.Now()))
	nSearch := len(st.Searches)
	st.mu.Unlock()
	left := ""
	switch {
	case running:
		left = prog
	case nSearch == 0:
		left = "Add a search to start watching FINN."
	case paused:
		left = "Automatic checks are paused (Settings or tray menu)."
	default:
		left = fmt.Sprintf("Watching %d %s · %d good %s", nSearch, plural(nSearch, "search", "searches"), nDeals, plural(nDeals, "buy", "buys"))
	}
	mid := "Last check: " + orStr(short(last), "not yet")
	if !running && !paused && !next.IsZero() {
		mins := int(math.Ceil(time.Until(next).Minutes()))
		if mins < 1 {
			mid += " · next in under a minute"
		} else {
			mid += fmt.Sprintf(" · next in %d min", mins)
		}
	}
	for i, s := range []string{"  " + left, "  " + mid, "  Version " + appVersion} {
		sendMsg(a.status, SB_SETTEXTW, uintptr(i), uintptr(unsafe.Pointer(u16(s))))
	}
	a.setTrayTip(fmt.Sprintf("Kuppjeger – %d good %s", nDeals, plural(nDeals, "buy", "buys")))
}

func orStr(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

func (a *App) updatePauseLabel() {
	a.st.mu.Lock()
	a.updatePauseLabelLocked()
	a.st.mu.Unlock()
}

func (a *App) updatePauseLabelLocked() {
	s := a.st.findSearch(a.searches.Selected())
	if s != nil && !s.Enabled {
		setTextIfChanged(a.btnPause, "Resume")
	} else {
		setTextIfChanged(a.btnPause, "Pause")
	}
}

// ---------------------------------------------------------------- actions

func (a *App) listMenu(lv *ListView) {
	key := lv.Selected()
	if key == "" {
		return
	}
	m, _, _ := pCreatePopupMenu.Call()
	defer pDestroyMenu.Call(m)
	add := func(id int, text string) {
		pAppendMenuW.Call(m, 0, uintptr(id), uintptr(unsafe.Pointer(u16(text))))
	}
	if lv == a.searches {
		add(1, "Edit…")
		add(2, "Show listings")
		add(3, "Open on FINN")
		add(4, "Pause / resume")
		add(5, "Delete")
	} else {
		add(11, "Open ad")
		add(12, "Price history")
		add(13, "Hide from Good buys")
	}
	var pt POINT
	pGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	cmd, _, _ := pTrackPopupMenu.Call(m, TPM_RIGHTBUTTON|TPM_RETURNCMD, uintptr(pt.X), uintptr(pt.Y), 0, a.hwnd, 0)
	switch cmd {
	case 1:
		a.editSearch(key)
	case 2:
		a.showListingsFor(key)
	case 3:
		if s := a.st.findSearch(key); s != nil {
			shellOpen(s.URL)
		}
	case 4:
		a.toggleSearch(key)
	case 5:
		a.deleteSearch(key)
	case 11:
		a.openListing(key)
	case 12:
		a.showHistory(key)
	case 13:
		a.dismiss(key)
	}
}

func (a *App) openListing(key string) {
	a.st.mu.Lock()
	l := a.st.Listings[key]
	a.st.mu.Unlock()
	if l != nil && l.URL != "" {
		shellOpen(l.URL)
	}
}

func (a *App) showHistory(key string) {
	a.st.mu.Lock()
	l := a.st.Listings[key]
	if l == nil {
		a.st.mu.Unlock()
		return
	}
	c := *l
	hist := append([]PricePoint(nil), l.History...)
	a.st.mu.Unlock()
	var b strings.Builder
	b.WriteString(c.Title + "\n")
	if c.Location != "" {
		b.WriteString(c.Location)
		if c.Seller != "" {
			b.WriteString(" · " + c.Seller)
		}
		b.WriteString("\n")
	}
	b.WriteString("\nPrice history:\n")
	for _, p := range hist {
		b.WriteString(fmt.Sprintf("   %s    %s\n", p.T.Format("02.01.2006 15:04"), kr(p.P)))
	}
	if c.Typical > 0 {
		b.WriteString(fmt.Sprintf("\nTypical price: %s, from %d similar listings (%s).\n", kr(c.Typical), c.PeerCount, c.PeerNote))
		if c.BelowPct >= 0 {
			b.WriteString(fmt.Sprintf("This one is %.0f%% below that.\n", c.BelowPct))
		} else {
			b.WriteString(fmt.Sprintf("This one is %.0f%% above that.\n", -c.BelowPct))
		}
	} else if c.PeerNote != "" {
		b.WriteString("\nTypical price: " + c.PeerNote + ".\n")
	}
	b.WriteString(fmt.Sprintf("\nFirst seen %s", c.FirstSeen.Format("02.01.2006 15:04")))
	if !c.Active && !c.GoneAt.IsZero() {
		b.WriteString(fmt.Sprintf(", gone %s", c.GoneAt.Format("02.01.2006 15:04")))
	}
	b.WriteString(".\n\nOpen the ad on FINN?")
	if msgBox(a.hwnd, b.String(), "Price history", MB_YESNO|MB_ICONINFO) == IDYES {
		shellOpen(c.URL)
	}
}

func (a *App) dismiss(key string) {
	if key == "" {
		return
	}
	a.st.mu.Lock()
	if l := a.st.Listings[key]; l != nil {
		l.Dismissed = true
	}
	a.st.Save()
	a.st.mu.Unlock()
	a.refresh()
}

func (a *App) undismissAll() {
	a.st.mu.Lock()
	for _, l := range a.st.Listings {
		l.Dismissed = false
	}
	a.st.Save()
	a.st.mu.Unlock()
	a.refresh()
}

func (a *App) toggleSearch(id string) {
	a.st.mu.Lock()
	if s := a.st.findSearch(id); s != nil {
		s.Enabled = !s.Enabled
		a.st.Save()
	}
	a.st.mu.Unlock()
	a.refresh()
}

func (a *App) deleteSearch(id string) {
	a.st.mu.Lock()
	s := a.st.findSearch(id)
	a.st.mu.Unlock()
	if s == nil {
		return
	}
	if msgBox(a.hwnd, "Delete the search “"+s.Name+"” and its price history?", "Delete search", MB_YESNO|MB_ICONQUESTION) != IDYES {
		return
	}
	a.st.mu.Lock()
	for i, x := range a.st.Searches {
		if x.ID == id {
			a.st.Searches = append(a.st.Searches[:i], a.st.Searches[i+1:]...)
			break
		}
	}
	for k, l := range a.st.Listings {
		if l.SearchID == id {
			delete(a.st.Listings, k)
		}
	}
	a.st.Save()
	a.st.mu.Unlock()
	a.st.logf("Deleted search \"%s\"", s.Name)
	a.refresh()
}

func (a *App) showListingsFor(id string) {
	a.showPage(pgListings)
	a.st.mu.Lock()
	for i, s := range a.st.Searches {
		if s.ID == id {
			sendMsg(a.filter, CB_SETCURSEL, uintptr(i+1), 0)
		}
	}
	a.st.mu.Unlock()
	a.refreshListings()
}

// ---------------------------------------------------------------- settings

func (a *App) loadSettings() {
	a.st.mu.Lock()
	c := a.st.Config
	dir := a.st.dir
	a.st.mu.Unlock()
	s := a.set
	setText(s["interval"], strconv.Itoa(c.IntervalMin))
	setText(s["pages"], strconv.Itoa(c.MaxPages))
	setText(s["below"], strconv.Itoa(int(c.BelowPct)))
	setText(s["drop"], strconv.Itoa(int(c.DropPct)))
	setText(s["samples"], strconv.Itoa(c.MinSamples))
	setChecked(s["paused"], c.Paused)
	setChecked(s["popups"], c.Popups)
	setChecked(s["email"], c.Email.Enabled)
	setText(s["to"], c.Email.To)
	setText(s["from"], c.Email.From)
	setText(s["host"], c.Email.Host)
	setText(s["port"], strconv.Itoa(c.Email.Port))
	setText(s["user"], c.Email.User)
	setText(s["pass"], "")
	if c.Email.Pass != "" {
		a.cue(s["pass"], "(saved – leave empty to keep)")
	} else {
		a.cue(s["pass"], "app password")
	}
	setChecked(s["autostart"], autostartEnabled())
	setChecked(s["autoinst"], c.Update.AutoInstall)
	setChecked(s["watchdl"], c.Update.WatchDownload)
	setText(s["repo"], c.Update.GitHubRepo)
	setText(s["version"], "This is version "+appVersion)
	if isInstalledCopy() {
		setText(s["installinfo"], "Installed in "+installDir()+". Start menu shortcut and Apps & features entry are in place.")
		enableWin(s["installbtn"], false)
	} else {
		setText(s["installinfo"], "Running from "+filepath.Dir(currentExe())+" (not installed). Install it to get shortcuts and smooth updates.")
		enableWin(s["installbtn"], true)
	}
	setText(s["datadir"], "Searches, settings and price history are plain files in:\n"+dir)
	setText(s["savemsg"], "")
}

func (a *App) saveSettings() bool {
	s := a.set
	n := func(k string, def int) int {
		v, err := strconv.Atoi(strings.TrimSpace(getText(s[k])))
		if err != nil {
			return def
		}
		return v
	}
	a.st.mu.Lock()
	c := a.st.Config
	c.IntervalMin = n("interval", c.IntervalMin)
	c.MaxPages = n("pages", c.MaxPages)
	c.BelowPct = float64(n("below", int(c.BelowPct)))
	c.DropPct = float64(n("drop", int(c.DropPct)))
	c.MinSamples = n("samples", c.MinSamples)
	c.Paused = isChecked(s["paused"])
	c.Popups = isChecked(s["popups"])
	c.Email.Enabled = isChecked(s["email"])
	c.Email.To = strings.TrimSpace(getText(s["to"]))
	c.Email.From = strings.TrimSpace(getText(s["from"]))
	c.Email.Host = strings.TrimSpace(getText(s["host"]))
	c.Email.Port = n("port", 587)
	c.Email.User = strings.TrimSpace(getText(s["user"]))
	if p := getText(s["pass"]); p != "" {
		c.Email.Pass = p
	}
	c.Update.AutoInstall = isChecked(s["autoinst"])
	c.Update.WatchDownload = isChecked(s["watchdl"])
	repo := strings.TrimSpace(getText(s["repo"]))
	if repo != c.Update.GitHubRepo {
		c.Update.LastGitHub = time.Time{}
	}
	c.Update.GitHubRepo = repo
	oldInterval := a.st.Config.IntervalMin
	a.st.Config = c
	a.st.sanitize()
	if a.st.Config.IntervalMin != oldInterval && !a.st.LastCheck.IsZero() {
		a.st.NextCheck = a.st.LastCheck.Add(time.Duration(a.st.Config.IntervalMin) * time.Minute)
	}
	a.st.Save()
	emailOn := c.Email.Enabled
	a.st.mu.Unlock()
	if want := isChecked(s["autostart"]); want != autostartEnabled() {
		if err := setAutostart(want); err != nil {
			msgBox(a.hwnd, "Could not change the start-with-Windows setting: "+err.Error(), "Kuppjeger", MB_ICONWARNING)
		}
	}
	a.loadSettings()
	msg := "Settings saved."
	if emailOn && c.Email.To == "" {
		msg = "Saved – but email needs a “Send to” address."
	}
	setText(s["savemsg"], msg)
	if repo != "" {
		a.eng.CheckUpdatesNow()
	}
	a.refresh()
	return true
}

func (a *App) testEmail() {
	a.saveSettings()
	a.st.mu.Lock()
	c := a.st.Config.Email
	a.st.mu.Unlock()
	setText(a.set["savemsg"], "Sending test email…")
	go func() {
		err := sendEmail(c, "Kuppjeger test email", `<p style="font-family:Segoe UI,Arial">This is a test from Kuppjeger. Email alerts are working.</p>`)
		if err != nil {
			a.st.logf("Test email failed: %v", err)
			postResult(a.hwnd, func() {
				setText(a.set["savemsg"], "Test email failed – see below.")
				msgBox(a.hwnd, "The test email could not be sent:\n\n"+err.Error(), "Kuppjeger", MB_ICONWARNING)
			})
		} else {
			a.st.logf("Test email sent to %s", c.To)
			postResult(a.hwnd, func() { setText(a.set["savemsg"], "Test email sent to "+c.To+".") })
		}
	}()
}

// postResult runs fn on the window thread.
var (
	uiQueue   = make(chan func(), 64)
	msgRunFns = uint32(WM_APP + 7)
)

func postResult(h uintptr, fn func()) {
	uiQueue <- fn
	postMsg(h, msgRunFns, 0, 0)
}

// ---------------------------------------------------------------- install / update

func (a *App) onUpdateReady() {
	a.st.mu.Lock()
	p := a.pendingUp
	auto := a.st.Config.Update.AutoInstall
	a.st.mu.Unlock()
	if p == nil {
		return
	}
	notes := strings.TrimSpace(p.Manifest.Notes)
	if notes == "" {
		notes = "(no notes)"
	}
	visible, _, _ := pIsWindowVisible.Call(a.hwnd)
	if auto && (visible == 0 || !a.dialogOpen()) {
		a.st.logf("Installing update %s automatically", p.Manifest.Version)
		a.doUpdate(p)
		return
	}
	if msgBox(a.hwnd, fmt.Sprintf("Kuppjeger %s is ready to install (you have %s).\n\nWhat's new:\n%s\n\nInstall now? Kuppjeger restarts in a few seconds and keeps all your searches and data.",
		p.Manifest.Version, appVersion, notes), "Update available", MB_YESNO|MB_ICONQUESTION) == IDYES {
		a.doUpdate(p)
	}
}

func (a *App) dialogOpen() bool { return activeDialog != nil }

func (a *App) doUpdate(p *UpdatePackage) {
	a.st.mu.Lock()
	a.st.Save()
	a.st.mu.Unlock()
	if err := applyUpdate(p); err != nil {
		a.st.logf("Update failed: %v", err)
		msgBox(a.hwnd, "The update could not be installed:\n\n"+err.Error()+"\n\nKuppjeger keeps running the current version.", "Kuppjeger", MB_ICONWARNING)
		return
	}
	// Move the used update file out of Downloads into the data folder.
	done := filepath.Join(a.st.dir, "updates", "installed")
	os.MkdirAll(done, 0o755)
	if err := os.Rename(p.Path, filepath.Join(done, filepath.Base(p.Path))); err != nil {
		os.Remove(p.Path)
	}
	a.st.logf("Updated from %s to %s; restarting", appVersion, p.Manifest.Version)
	releaseInstance()
	a.exit()
}

func (a *App) installFromFile() {
	buf := make([]uint16, 1024)
	ofn := OPENFILENAME{Owner: a.hwnd, Filter: &utf16Filter[0], File: &buf[0], MaxFile: uint32(len(buf)),
		Title: u16("Choose a Kuppjeger update file"), Flags: 0x00001000 | 0x00000800 /*FILEMUSTEXIST|PATHMUSTEXIST*/}
	ofn.StructSize = uint32(unsafe.Sizeof(ofn))
	if dl := knownFolder(folderDownloads); dl != "" {
		ofn.InitialDir = u16(dl)
	}
	if r, _, _ := pGetOpenFileNameW.Call(uintptr(unsafe.Pointer(&ofn))); r == 0 {
		return
	}
	path := syscall.UTF16ToString(buf)
	p, err := OpenUpdate(path)
	if err != nil {
		msgBox(a.hwnd, "This file can't be used:\n\n"+err.Error(), "Kuppjeger", MB_ICONWARNING)
		return
	}
	msg := fmt.Sprintf("Install Kuppjeger %s? (You have %s.)\n\n%s", p.Manifest.Version, appVersion, p.Manifest.Notes)
	flags := uint32(MB_YESNO | MB_ICONQUESTION)
	if !p.Signed {
		msg = fmt.Sprintf("WARNING: this update file is NOT signed with Kuppjeger's key, so it can't be confirmed to be genuine.\n\nOnly continue if you made it yourself or got it directly from Claude in your own chat.\n\nInstall Kuppjeger %s anyway?", p.Manifest.Version)
		flags = MB_YESNO | MB_ICONWARNING
	} else if compareVersions(p.Manifest.Version, appVersion) <= 0 {
		msg = fmt.Sprintf("This file contains version %s, which is not newer than the one you have (%s). Install it anyway?", p.Manifest.Version, appVersion)
	}
	if msgBox(a.hwnd, msg, "Install update", flags) == IDYES {
		a.doUpdate(p)
	}
}

var utf16Filter = utf16z("Kuppjeger update (*.kjup)\x00*.kjup\x00All files\x00*.*\x00\x00")

func utf16z(s string) []uint16 {
	r := make([]uint16, 0, len(s))
	for _, c := range s {
		r = append(r, uint16(c))
	}
	return r
}

func (a *App) rollback() {
	prev := filepath.Join(filepath.Dir(currentExe()), "Kuppjeger.previous.exe")
	if !fileExists(prev) {
		msgBox(a.hwnd, "There is no earlier version saved on this PC yet. One is kept automatically after the first update.", "Roll back", MB_ICONINFO)
		return
	}
	if msgBox(a.hwnd, "Go back to the version you had before the last update? Your data is kept.", "Roll back", MB_YESNO|MB_ICONQUESTION) != IDYES {
		return
	}
	a.st.mu.Lock()
	a.st.Save()
	a.st.mu.Unlock()
	if err := rollback(); err != nil {
		msgBox(a.hwnd, "Could not roll back: "+err.Error(), "Kuppjeger", MB_ICONWARNING)
		return
	}
	releaseInstance()
	a.exit()
}

func (a *App) installHere() {
	if msgBox(a.hwnd, "Install Kuppjeger on this PC?\n\n• Installed just for you in "+installDir()+" (no admin rights needed)\n• Start menu and desktop shortcuts\n• Listed in Settings → Apps, so it can be uninstalled normally\n• Starts with Windows so it keeps watching FINN\n\nYour searches and data stay where they are.",
		"Install Kuppjeger", MB_YESNO|MB_ICONQUESTION) != IDYES {
		return
	}
	if err := install(true, true); err != nil {
		msgBox(a.hwnd, "Installation failed: "+err.Error(), "Kuppjeger", MB_ICONERROR)
		return
	}
	a.st.logf("Installed to %s", installDir())
	a.st.mu.Lock()
	a.st.Save()
	a.st.mu.Unlock()
	releaseInstance()
	exec.Command(installedExe()).Start()
	a.exit()
}

func (a *App) uninstallAsk() {
	r := msgBox(a.hwnd, "Uninstall Kuppjeger?\n\nThe program, shortcuts and start-with-Windows entry are removed. Your searches and price history in "+a.st.dir+" are kept, so you can pick up where you left off if you install it again.",
		"Uninstall Kuppjeger", MB_YESNO|MB_ICONQUESTION)
	if r != IDYES {
		return
	}
	msgBox(a.hwnd, "Kuppjeger will now be removed. Your data folder is kept:\n"+a.st.dir, "Kuppjeger", MB_ICONINFO)
	uninstall(false, a.st.dir)
	a.exit()
}

// sortedSearches returns searches by name (for menus).
func sortedSearches(st *Store) []*Search {
	out := append([]*Search(nil), st.Searches...)
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}
