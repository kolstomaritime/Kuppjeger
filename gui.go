//go:build windows

package main

import (
	"fmt"
	"math"
	"runtime"
	"sync/atomic"
	"syscall"
	"unsafe"
)

var (
	mainClass   = "KuppjegerMain"
	dlgClass    = "KuppjegerDialog"
	canvasClass = "KuppjegerCanvas"
	previewMode bool
)

const (
	msgRefresh     = WM_APP + 1
	msgShow        = WM_APP + 2
	msgEvents      = WM_APP + 3
	msgUpdateReady = WM_APP + 4
	msgQuitForUpd  = WM_APP + 6
	msgTray        = WM_APP + 10

	timerStatus     = 1
	timerBeat       = 2
	timerStatFilter = 12 // short pause after typing in a statistics filter box
)

const (
	pgDeals = iota
	pgSearches
	pgListings
	pgStats
	pgSettings
	pgLog
	pageCount
)

var pageNames = []string{"Good buys", "Searches", "All listings", "Statistics", "Settings", "Log"}

const (
	modeMain = iota
	modeBuilder
)

// appMode says whether this process is Kuppjeger or Markedsloggen.
var appMode = modeMain

const (
	secSearching = iota
	secAlerts
	secLook
	secUpdates
	secData
	secCount
)

var sectionNames = []string{"Searching", "Alerts", "Appearance", "Updates", "Program and data"}

// control roles, for colouring
const (
	roleNormal = iota
	roleHint
	roleHeading
	rolePanel
	roleInput
)

var (
	pRegisterWindowMessageW = user32.NewProc("RegisterWindowMessageW")
	pGetAncestor            = user32.NewProc("GetAncestor")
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

func wndProc(h uintptr, msg uint32, w, l uintptr) (ret uintptr) {
	defer func() {
		if r := recover(); r != nil {
			reportPanic(fmt.Sprintf("window message 0x%X", msg), r)
			ret = 0
		}
	}()
	hd := handlers[h]
	if hd == nil && creating != nil {
		hd = creating
		handlers[h] = hd
		switch x := hd.(type) {
		case *App:
			if x.hwnd == 0 {
				x.hwnd = h
			}
		case *Builder:
			if x.h == 0 {
				x.h = h
			}
		case *StatsCanvas:
			if x.h == 0 {
				x.h = h
			}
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

type ctlInfo struct {
	h      uintptr
	kind   int
	page   int // -1 = always visible
	sec    int // settings section, -1 = all
	role   int
	hidden bool // hidden for now, even on its page
}

type placed struct {
	h           uintptr
	x, y, w, hh int
}

type App struct {
	st          *Store
	eng         *Engine
	hwnd        uintptr
	dpi         float64
	scale       float64
	font        uintptr
	bold        uintptr
	big         uintptr
	icon        uintptr
	iconBig     uintptr
	balloonIcon uintptr
	theme       *Theme
	ctls        []*ctlInfo
	info        map[uintptr]*ctlInfo
	cur         int
	sec         int
	nav         []uintptr
	secNav      []uintptr
	swatches    map[uintptr]func() uint32
	toggles     map[uintptr]uintptr // label → checkbox
	lists       []*ListView
	cmds        map[uint16]func()
	nextID      uint16
	refreshQ    int32
	pendingEv   []Event
	pendingUp   *UpdatePackage
	balloonTo   string
	trayShown   bool
	hiddenTip   bool
	quitting    bool
	loadingSet  bool

	statusL, statusM, statusR uintptr

	dealsInfo                                         uintptr
	deals                                             *ListView
	searchInfo                                        uintptr
	searches                                          *ListView
	btnPause                                          uintptr
	filter                                            uintptr
	showGone                                          uintptr
	listInfo                                          uintptr
	all                                               *ListView
	filterIDs                                         []string
	statSearch                                        uintptr
	statPeriod                                        uintptr
	statIDs                                           []string
	statMake                                          uintptr
	statModel                                         uintptr
	sweepInfo                                         uintptr
	comboSig                                          map[uintptr]string
	comboKeys                                         map[uintptr][]string // key behind each combo line
	editFns                                           map[uintptr]func()   // called when an edit box changes
	svKey                                             string
	btnEditSweep, btnRunSweep, btnDelSweep, btnExport uintptr
	canvas                                            *StatsCanvas
	set                                               map[string]uintptr
	secItems                                          [secCount][]placed
	logEdit                                           uintptr
	logSig                                            int

	layouts   [pageCount]func(w, h int)
	b         *builderUI  // set in Markedsloggen mode
	uiTick    func()      // window test mode
	chartWins []*chartWin // charts opened in their own windows
	dash      *dashWin    // the dashboard window, when open
	toolSec   int         // Tools: 0 Value, 1 Finder
}

func (a *App) px(v int) int { return int(math.Round(float64(v) * a.scale)) }

func (a *App) look() Appearance {
	a.st.mu.Lock()
	defer a.st.mu.Unlock()
	return a.st.Config.Look
}

func (a *App) fontPx() int {
	var lf LOGFONT
	r, _, _ := pGetObjectW.Call(a.font, unsafe.Sizeof(lf), uintptr(unsafe.Pointer(&lf)))
	if r == 0 {
		return a.px(16)
	}
	h := int(lf.Height)
	if h < 0 {
		h = -h
	}
	return h
}

var pGetObjectW = gdi32.NewProc("GetObjectW")

func (a *App) id(fn func()) uint16 {
	a.nextID++
	a.cmds[a.nextID] = fn
	return a.nextID
}

// ctl creates a child control. page -1 = always visible; sec = settings section or -1.
func (a *App) ctl(page, sec, kind int, class, text string, style, ex uint32, id uint16) uintptr {
	if class == "STATIC" {
		style |= SS_NOPREFIX // show "&" as it is (addresses, category names)
	}
	h, _, _ := pCreateWindowExW.Call(uintptr(ex), uintptr(unsafe.Pointer(u16(class))), uintptr(unsafe.Pointer(u16(text))),
		uintptr(WS_CHILD|style), 0, 0, 10, 10, a.hwnd, uintptr(id), hInstance, 0)
	sendMsg(h, WM_SETFONT, a.font, 1)
	ci := &ctlInfo{h: h, kind: kind, page: page, sec: sec}
	if kind == kEdit {
		ci.role = roleInput
	}
	if kind == kButton && a.theme != nil {
		registerButton(h, style, a.theme)
	}
	if kind == kCombo {
		setComboHeights(h, a.fontPx()+a.px(8))
	}
	a.ctls = append(a.ctls, ci)
	a.info[h] = ci
	if a.theme != nil && kind != kList {
		themeControl(h, kind, a.theme)
	}
	if a.visible(ci) {
		showWin(h, SW_SHOW)
	}
	return h
}

func (a *App) visible(ci *ctlInfo) bool {
	if ci.hidden {
		return false
	}
	if ci.page < 0 {
		return true
	}
	sec := a.sec
	if a.b != nil && ci.page == bpTools {
		sec = a.toolSec // Value or Finder
	}
	return ci.page == a.cur && (ci.sec < 0 || ci.sec == sec)
}

func (a *App) setHidden(h uintptr, hidden bool) {
	if ci := a.info[h]; ci != nil && ci.hidden != hidden {
		ci.hidden = hidden
		if a.visible(ci) {
			showWin(h, SW_SHOW)
		} else {
			showWin(h, SW_HIDE)
		}
	}
}

func (a *App) role(h uintptr, r int) uintptr {
	if ci := a.info[h]; ci != nil {
		ci.role = r
	}
	return h
}

func (a *App) button(page int, text string, fn func()) uintptr {
	return a.ctl(page, -1, kButton, "BUTTON", text, WS_TABSTOP|BS_PUSHBUTTON, 0, a.id(fn))
}

func (a *App) label(page int, text string, hint bool) uintptr {
	h := a.ctl(page, -1, kStatic, "STATIC", text, SS_LEFT|SS_NOTIFY, 0, 0)
	if hint {
		a.role(h, roleHint)
	}
	return h
}

func (a *App) edit(page, sec int, style uint32) uintptr {
	return a.ctl(page, sec, kEdit, "EDIT", "", WS_TABSTOP|ES_AUTOHSCROLL|style, WS_EX_CLIENTEDGE, 0)
}

func (a *App) combo(page, sec int, items []string, fn func()) uintptr {
	if fn == nil {
		fn = func() {}
	}
	h := a.ctl(page, sec, kCombo, "COMBOBOX", "", WS_TABSTOP|CBS_DROPDOWNLIST|CBS_OWNERDRAWFIXED|CBS_HASSTRINGS|WS_VSCROLL, 0, a.id(fn))
	for _, s := range items {
		sendMsg(h, CB_ADDSTRING, 0, uintptr(unsafe.Pointer(u16(s))))
	}
	sendMsg(h, CB_SETCURSEL, 0, 0)
	return h
}

// checkbox makes a box plus a separate label (so the text follows the theme
// colours in dark mode). Clicking the label toggles the box.
func (a *App) checkbox(page, sec int, text string, fn func()) (box, lbl uintptr) {
	if fn == nil {
		fn = func() {}
	}
	box = a.ctl(page, sec, kCheck, "BUTTON", "", WS_TABSTOP|BS_AUTOCHECKBOX, 0, a.id(fn))
	var b uintptr
	lid := a.id(func() {
		setChecked(b, !isChecked(b))
		fn()
	})
	b = box
	lbl = a.ctl(page, sec, kStatic, "STATIC", text, SS_LEFT|SS_NOTIFY, 0, lid)
	a.toggles[lbl] = box
	return
}

func (a *App) cue(h uintptr, text string) {
	sendMsg(h, EM_SETCUEBANNER, 1, uintptr(unsafe.Pointer(u16(text))))
}

func makeFonts(textScale float64) (normal, bold, big uintptr) {
	var ncm NONCLIENTMETRICS
	ncm.CbSize = uint32(unsafe.Sizeof(ncm))
	pSystemParametersInfoW.Call(SPI_GETNONCLIENTMETRICS, uintptr(ncm.CbSize), uintptr(unsafe.Pointer(&ncm)), 0)
	lf := ncm.MessageFont
	if lf.Height == 0 {
		lf.Height = -12
		copy(lf.FaceName[:], syscall.StringToUTF16("Segoe UI"))
	}
	lf.Height = int32(math.Round(float64(lf.Height) * textScale))
	lf.Quality = 5 // ClearType
	normal, _, _ = pCreateFontIndirectW.Call(uintptr(unsafe.Pointer(&lf)))
	b := lf
	b.Weight = 600
	bold, _, _ = pCreateFontIndirectW.Call(uintptr(unsafe.Pointer(&b)))
	g := b
	g.Height = int32(float64(lf.Height) * 1.45)
	big, _, _ = pCreateFontIndirectW.Call(uintptr(unsafe.Pointer(&g)))
	return
}

func loadIcon(size int) uintptr {
	dib := iconDIB(size)
	h, _, _ := pCreateIconFromResEx.Call(uintptr(unsafe.Pointer(&dib[0])), uintptr(len(dib)), 1, 0x00030000, uintptr(size), uintptr(size), 0)
	return h
}

func registerClass(name string, icon, iconSm uintptr) {
	cur, _, _ := pLoadCursorW.Call(0, 32512)
	wc := WNDCLASSEX{Style: 0x3 | 0x8 /*CS_HREDRAW|CS_VREDRAW|CS_DBLCLKS*/, WndProc: wndProcPtr, Instance: hInstance, Icon: icon, IconSm: iconSm,
		Cursor: cur, Background: 0, ClassName: u16(name)}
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
	initDarkAPI()
	startGDIPlus()
}

func runApp(st *Store, eng *Engine, kdb *KDB, startHidden bool, afterUpdateFrom string) {
	if appMode == modeBuilder {
		pageNames = builderPages
	}
	a := &App{st: st, eng: eng, cmds: map[uint16]func(){}, nextID: 100, info: map[uintptr]*ctlInfo{},
		set: map[string]uintptr{}, swatches: map[uintptr]func() uint32{}, toggles: map[uintptr]uintptr{}, comboSig: map[uintptr]string{}, comboKeys: map[uintptr][]string{}, editFns: map[uintptr]func(){}}
	dpi, _, _ := pGetDpiForSystem.Call()
	if dpi == 0 {
		dpi = 96
	}
	a.dpi = float64(dpi) / 96
	look := a.look()
	a.scale = a.dpi * float64(look.TextSize) / 100
	a.font, a.bold, a.big = makeFonts(float64(look.TextSize) / 100)
	a.theme = makeTheme(look)
	curTheme = a.theme
	setAppDark(a.theme.Dark)
	a.icon = loadIcon(int(16 * a.dpi))
	a.iconBig = loadIcon(int(32 * a.dpi))
	registerClass(mainClass, a.iconBig, a.icon)
	registerClass(dlgClass, a.iconBig, a.icon)
	registerClass(canvasClass, 0, 0)
	registerClass(chartWinClass, a.iconBig, a.icon)

	creating = a
	w, h := int(1180*a.dpi), int(780*a.dpi)
	title := "Kuppjeger – bargain alerts (Markedsloggen add-on)"
	if previewMode {
		title = "Kuppjeger " + appVersion + " PREVIEW – test copy, changes here don't affect your real Kuppjeger"
	}
	if appMode == modeBuilder {
		title = "Markedsloggen – the vehicle market on FINN, logged every day"
		if previewMode {
			title = "Markedsloggen " + appVersion + " (preview) – collecting FINN into " + kdb.Root
		}
	}
	pCreateWindowExW.Call(WS_EX_CONTROLPARENT, uintptr(unsafe.Pointer(u16(mainClass))), uintptr(unsafe.Pointer(u16(title))),
		WS_OVERLAPPEDWINDOW|WS_CLIPCHILDREN, CW_USEDEFAULT, CW_USEDEFAULT, uintptr(w), uintptr(h), 0, 0, hInstance, 0)
	creating = nil
	if a.hwnd == 0 {
		msgBox(0, "Kuppjeger could not open its window.", "Kuppjeger", MB_ICONERROR)
		return
	}
	allowDark(a.hwnd, a.theme.Dark)
	setTitleBarDark(a.hwnd, a.theme.Dark)
	if look.StartTab >= 0 && look.StartTab < len(pageNames) {
		a.cur = look.StartTab
	}
	if appMode == modeBuilder {
		a.b = &builderUI{k: kdb}
		a.buildBuilder()
	} else {
		a.build()
	}
	a.addTray()

	logHook = func() { a.requestRefresh() }
	if appMode == modeBuilder {
		kdb.OnChange = func() { a.requestRefresh() }
		useServerByDefault(kdb)
		a.b.serverPoke = make(chan struct{}, 1)
		safeGo("home server", a.serverLoop)
		safeGo("collecting", kdb.Loop)
		safeGo("keep awake", func() { keepAwake(kdb) })
		safeGo("register check", kdb.RegisterLoop)
		if eng != nil { // Markedsloggen looks after updates for both programs
			a.hookEngine(eng, afterUpdateFrom)
			eng.StartUpdates()
		}
	} else {
		a.hookEngine(eng, afterUpdateFrom)
	}

	if startHidden {
		showWin(a.hwnd, SW_HIDE)
	} else {
		showWin(a.hwnd, SW_SHOWNORMAL)
	}
	if appMode == modeBuilder && uiTestDir == "" && look.StartTab < 0 { // where the program was when it closed
		kdb.mu.Lock()
		if p := kdb.Set.LastPage; p >= 0 && p < len(pageNames) {
			a.cur = p
		}
		a.toolSec = max(0, min(kdb.Set.ToolSec, 1))
		kdb.mu.Unlock()
	}
	a.showPage(a.cur)
	if appMode == modeBuilder && uiTestDir == "" && (!startHidden || afterUpdateFrom != "") {
		kdb.mu.Lock()
		reopen := kdb.Set.DashOpen
		kdb.mu.Unlock()
		if reopen { // it was open when the program last closed
			a.openDashboard()
		}
	}
	pSetTimer.Call(a.hwnd, timerStatus, 20000, 0)
	pSetTimer.Call(a.hwnd, timerBeat, 2000, 0)
	startWatchdog()
	if afterUpdateFrom != "" {
		name := "Kuppjeger"
		if appMode == modeBuilder {
			name = "Markedsloggen"
		}
		a.balloon(name+" updated to "+appVersion, "Everything you collected is kept.", "")
	}
	if eng != nil && appMode == modeMain {
		eng.Start()
	}
	if uiTestDir != "" {
		a.startUITest()
	}
	a.messageLoop()
}

func (a *App) hookEngine(eng *Engine, afterUpdateFrom string) {
	st := a.st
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
}

func (a *App) messageLoop() {
	var m MSG
	for {
		r, _, _ := pGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		root, _, _ := pGetAncestor.Call(m.Hwnd, 2)
		if m.Message == wmKeyDown && root == a.hwnd && a.shortcut(m.WParam) {
			continue
		}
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

func (a *App) navH() int    { return a.px(40) }
func (a *App) statusH() int { return a.px(26) }
func (a *App) top() int     { return a.navH() + a.px(12) }

func (a *App) build() {
	for i, name := range pageNames {
		i := i
		b := a.ctl(-1, -1, kNav, "BUTTON", name, BS_OWNERDRAW, 0, a.id(func() { a.showPage(i) }))
		a.nav = append(a.nav, b)
	}
	a.statusL = a.role(a.ctl(-1, -1, kStatic, "STATIC", "", SS_LEFT|SS_CENTERIMAGE|SS_ENDELLIPSIS, 0, 0), rolePanel)
	a.statusM = a.role(a.ctl(-1, -1, kStatic, "STATIC", "", SS_LEFT|SS_CENTERIMAGE|SS_ENDELLIPSIS, 0, 0), rolePanel)
	a.statusR = a.role(a.ctl(-1, -1, kStatic, "STATIC", "", SS_RIGHT|SS_CENTERIMAGE, 0, 0), rolePanel)

	toolbar := func(w int, left []uintptr, right []uintptr, bw int) int {
		y := a.top()
		x := a.px(14)
		for _, b := range left {
			moveWin(b, x, y, a.px(bw), a.px(30))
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

	// Good buys
	a.dealsInfo = a.label(pgDeals, "", true)
	bOpen := a.button(pgDeals, "Open ad", func() { a.openListing(a.deals.Selected()) })
	bHist := a.button(pgDeals, "Price history", func() { a.showHistory(a.deals.Selected()) })
	bHide := a.button(pgDeals, "Hide", func() { a.dismiss(a.deals.Selected()) })
	bShow := a.button(pgDeals, "Show hidden", func() { a.undismissAll() })
	bCols1 := a.button(pgDeals, "Columns…", func() { a.columnsMenu(a.deals) })
	bCheck := a.button(pgDeals, "Check now", func() { a.eng.CheckNow(); a.refresh() })
	a.deals = a.newListView(pgDeals, "deals", []Col{{"Found", 105, false}, {"Listing", 330, false}, {"Price", 95, true}, {"Typical", 95, true},
		{"Below", 62, true}, {"Price cut", 130, false}, {"Year", 50, true}, {"Km", 80, true}, {"Location", 110, false}, {"Search", 140, false}}, 0, true)
	a.layouts[pgDeals] = func(w, h int) {
		y := toolbar(w, []uintptr{bOpen, bHist, bHide, bShow}, []uintptr{bCols1, bCheck}, 112)
		moveWin(a.dealsInfo, a.px(14), y+a.px(8), w-a.px(28), a.px(22))
		ly := y + a.px(36)
		moveWin(a.deals.h, a.px(14), ly, w-a.px(28), h-ly-a.px(10))
	}

	// Searches
	a.searchInfo = a.label(pgSearches, "", true)
	bAdd := a.button(pgSearches, "Add search…", func() { a.openBuilder("") })
	bEdit := a.button(pgSearches, "Edit…", func() { a.openBuilder(a.searches.Selected()) })
	a.btnPause = a.button(pgSearches, "Pause", func() { a.toggleSearch(a.searches.Selected()) })
	bDel := a.button(pgSearches, "Delete", func() { a.deleteSearch(a.searches.Selected()) })
	bList := a.button(pgSearches, "Show listings", func() { a.showListingsFor(a.searches.Selected()) })
	bStat := a.button(pgSearches, "Statistics", func() { a.showStatsFor(a.searches.Selected()) })
	bWeb := a.button(pgSearches, "Open on FINN", func() {
		if s := a.st.findSearch(a.searches.Selected()); s != nil {
			shellOpen(s.URL)
		}
	})
	bCols2 := a.button(pgSearches, "Columns…", func() { a.columnsMenu(a.searches) })
	a.searches = a.newListView(pgSearches, "searches", []Col{{"Search", 230, false}, {"Market", 80, false}, {"Listings", 75, true}, {"Tracked", 70, true},
		{"Median", 95, true}, {"Good buy at", 85, true}, {"Alert range", 140, false}, {"Status", 75, false}, {"Last checked", 120, false}, {"Problem", 220, false}}, 0, false)
	a.layouts[pgSearches] = func(w, h int) {
		y := toolbar(w, []uintptr{bAdd, bEdit, a.btnPause, bDel, bList, bStat, bWeb}, []uintptr{bCols2}, 112)
		moveWin(a.searchInfo, a.px(14), y+a.px(8), w-a.px(28), a.px(22))
		ly := y + a.px(36)
		moveWin(a.searches.h, a.px(14), ly, w-a.px(28), h-ly-a.px(10))
	}

	// All listings
	a.filter = a.combo(pgListings, -1, nil, func() { a.refreshListings() })
	a.showGone, _ = a.checkbox(pgListings, -1, "Include sold / removed", func() { a.refreshListings() })
	goneLbl := a.ctls[len(a.ctls)-1].h
	a.listInfo = a.label(pgListings, "", true)
	bOpen2 := a.button(pgListings, "Open ad", func() { a.openListing(a.all.Selected()) })
	bHist2 := a.button(pgListings, "Price history", func() { a.showHistory(a.all.Selected()) })
	bCols3 := a.button(pgListings, "Columns…", func() { a.columnsMenu(a.all) })
	a.all = a.newListView(pgListings, "listings", []Col{{"Listing", 320, false}, {"Price", 95, true}, {"Typical", 95, true}, {"Diff", 60, true},
		{"Year", 50, true}, {"Km", 80, true}, {"Location", 110, false}, {"Seller", 80, false}, {"First seen", 105, false}, {"Status", 130, false}}, 3, true)
	a.layouts[pgListings] = func(w, h int) {
		y := a.top()
		moveWin(a.filter, a.px(14), y+a.px(2), a.px(260), a.px(320))
		moveWin(a.showGone, a.px(290), y+a.px(6), a.px(18), a.px(20))
		moveWin(goneLbl, a.px(312), y+a.px(6), a.px(190), a.px(20))
		toolbar(w, nil, []uintptr{bOpen2, bHist2, bCols3}, 112)
		y += a.px(30)
		moveWin(a.listInfo, a.px(14), y+a.px(8), w-a.px(28), a.px(22))
		ly := y + a.px(36)
		moveWin(a.all.h, a.px(14), ly, w-a.px(28), h-ly-a.px(10))
	}

	// Statistics
	a.statSearch = a.combo(pgStats, -1, nil, func() { a.refreshStats() })
	a.statPeriod = a.combo(pgStats, -1, []string{"Last 7 days", "Last 30 days", "Last 90 days", "Last 12 months"}, func() { a.refreshStats() })
	sendMsg(a.statPeriod, CB_SETCURSEL, 1, 0)
	a.canvas = a.newCanvas(pgStats)
	a.layouts[pgStats] = func(w, h int) {
		y := a.top()
		moveWin(a.statSearch, a.px(14), y+a.px(2), a.px(280), a.px(400))
		moveWin(a.statPeriod, a.px(306), y+a.px(2), a.px(160), a.px(200))
		cy := y + a.px(42)
		moveWin(a.canvas.h, a.px(14), cy, w-a.px(28), h-cy-a.px(10))
	}

	a.buildSettings()

	// Log
	a.logEdit = a.ctl(pgLog, -1, kEdit, "EDIT", "", ES_MULTILINE|ES_READONLY|ES_AUTOVSCROLL|WS_VSCROLL|WS_TABSTOP, WS_EX_CLIENTEDGE, 0)
	bFolder := a.button(pgLog, "Open data folder", func() { shellOpen(a.st.dir) })
	a.layouts[pgLog] = func(w, h int) {
		y := toolbar(w, []uintptr{bFolder}, nil, 150)
		moveWin(a.logEdit, a.px(14), y+a.px(10), w-a.px(28), h-y-a.px(20))
	}
}

// ---------------------------------------------------------------- settings

func (a *App) buildSettings() {
	P := pgSettings
	for i, name := range sectionNames {
		i := i
		b := a.ctl(P, -1, kNav, "BUTTON", name, BS_OWNERDRAW, 0, a.id(func() { a.showSection(i) }))
		a.secNav = append(a.secNav, b)
	}
	saveBtn := a.ctl(P, -1, kButton, "BUTTON", "Save settings", WS_TABSTOP|BS_DEFPUSHBUTTON, 0, a.id(func() { a.saveSettings() }))
	saveMsg := a.label(P, "", true)
	a.set["savemsg"] = saveMsg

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
	hint := func(text string, x, y, w, hh int) {
		add("", a.role(a.ctl(P, sec, kStatic, "STATIC", text, SS_LEFT, 0, 0), roleHint), x, y, w, hh)
	}
	num := func(key string, x, y int) { add(key, a.edit(P, sec, ES_NUMBER), x, y, 70, 26) }
	txt := func(key string, x, y, w int, style uint32, cue string) {
		h := a.edit(P, sec, style)
		if cue != "" {
			a.cue(h, cue)
		}
		add(key, h, x, y, w, 26)
	}
	chk := func(key, text string, x, y, w int, fn func()) {
		box, l := a.checkbox(P, sec, text, fn)
		s[key] = box
		a.secItems[sec] = append(a.secItems[sec], placed{box, x, y + 2, 18, 20}, placed{l, x + 24, y + 3, w - 24, 20})
	}
	btn := func(text string, x, y, w int, fn func()) {
		add("", a.ctl(P, sec, kButton, "BUTTON", text, WS_TABSTOP|BS_PUSHBUTTON, 0, a.id(fn)), x, y, w, 30)
	}
	cmb := func(key string, x, y, w int, items []string, fn func()) {
		add(key, a.combo(P, sec, items, fn), x, y, w, 300)
	}
	swatch := func(key string, x, y int, get func() uint32, pick func()) {
		h := a.ctl(P, sec, kSwatch, "BUTTON", "", BS_OWNERDRAW|WS_TABSTOP, 0, a.id(pick))
		a.swatches[h] = get
		add(key, h, x, y, 64, 26)
	}

	sec = secSearching
	head("Automatic searching", 0)
	lbl("Check FINN every", 0, 48, 260)
	num("interval", 270, 48)
	lbl("minutes (10 or more)", 350, 48, 240)
	lbl("Pages to read per search", 0, 84, 260)
	num("pages", 270, 84)
	lbl("about 50 listings per page", 350, 84, 240)
	lbl("Good buy when below typical by", 0, 120, 260)
	num("below", 270, 120)
	lbl("%", 350, 120, 40)
	lbl("Alert on price cuts of at least", 0, 156, 260)
	num("drop", 270, 156)
	lbl("%", 350, 156, 40)
	lbl("Similar listings needed to judge", 0, 192, 260)
	num("samples", 270, 192)
	chk("paused", "Pause all automatic checks", 0, 232, 400, nil)
	hint("Typical price = the median of similar listings in the same search (same year ±1 and similar mileage for vehicles and boats), including listings that sold in the last 60 days.", 0, 272, 620, 60)

	sec = secAlerts
	head("Alerts", 0)
	chk("popups", "Windows notification for each new find", 0, 50, 380, nil)
	btn("Test notification", 420, 46, 170, func() {
		a.balloon("Kuppjeger test", "Notifications are working. Click to open FINN.", "https://www.finn.no/")
	})
	chk("email", "Email me a summary of new finds", 0, 88, 380, nil)
	btn("Send test email", 420, 84, 170, func() { a.testEmail() })
	lbl("Send to", 0, 130, 120)
	txt("to", 130, 130, 460, 0, "you@example.com (comma-separate several)")
	lbl("Sender address", 0, 166, 120)
	txt("from", 130, 166, 460, 0, "usually the same as the login")
	lbl("Mail server", 0, 202, 120)
	txt("host", 130, 202, 280, 0, "smtp.gmail.com")
	lbl("Port", 424, 202, 40)
	num("port", 470, 202)
	lbl("Login", 0, 238, 120)
	txt("user", 130, 238, 460, 0, "your email address")
	lbl("Password", 0, 274, 120)
	txt("pass", 130, 274, 460, ES_PASSWORD, "")
	hint("Gmail needs an app password: Google Account → Security → 2-Step Verification → App passwords. Outlook/Hotmail: smtp-mail.outlook.com, port 587. The password is saved in settings.json in your data folder.", 0, 316, 620, 60)

	sec = secLook
	head("Appearance", 0)
	hint("Changes apply straight away.", 0, 34, 400, 20)
	lbl("Theme", 0, 66, 180)
	cmb("theme", 190, 64, 220, []string{"Follow Windows", "Light", "Dark"}, func() { a.lookChanged() })
	lbl("Accent colour", 0, 104, 180)
	var accentNames []string
	for _, p := range accentPresets {
		accentNames = append(accentNames, p.Name)
	}
	accentNames = append(accentNames, "Custom")
	cmb("accent", 190, 102, 220, accentNames, func() { a.lookChanged() })
	swatch("accentsw", 420, 102, func() uint32 { return a.theme.Accent }, func() { a.pickLookColor("accent") })
	lbl("Good buy rows", 0, 142, 180)
	swatch("dealsw", 190, 140, func() uint32 { return a.theme.Deal }, func() { a.pickLookColor("deal") })
	lbl("Price cut rows", 0, 178, 180)
	swatch("dropsw", 190, 176, func() uint32 { return a.theme.Drop }, func() { a.pickLookColor("drop") })
	lbl("Check carefully rows", 0, 214, 180)
	swatch("warnsw", 190, 212, func() uint32 { return a.theme.Warn }, func() { a.pickLookColor("warn") })
	btn("Reset colours", 270, 176, 150, func() { a.resetColors() })
	lbl("Text size", 0, 256, 180)
	cmb("textsize", 190, 254, 220, []string{"90%", "100%", "110%", "125%", "150%"}, func() { a.lookChanged() })
	lbl("Row spacing in lists", 0, 294, 180)
	cmb("density", 190, 292, 220, []string{"Compact", "Normal", "Roomy"}, func() { a.lookChanged() })
	chk("grid", "Show grid lines in lists", 0, 332, 400, func() { a.lookChanged() })
	lbl("Open on start", 0, 370, 180)
	cmb("starttab", 190, 368, 220, pageNames[:4], func() { a.lookChanged() })
	hint("Choose which columns each list shows with the “Columns…” button above the list. Drag column edges to resize; Kuppjeger remembers the widths.", 0, 410, 620, 44)

	sec = secUpdates
	head("Updates", 0)
	chk("autoinst", "Install updates automatically", 0, 50, 420, nil)
	chk("watchdl", "Look for update files in my Downloads folder", 0, 82, 460, nil)
	lbl("GitHub repository", 0, 122, 150)
	txt("repo", 160, 120, 300, 0, "owner/name")
	hint("Markedsloggen checks the repository every hour and installs updates for both programs. Only updates signed with Kuppjeger's key are installed, so other files are never installed automatically.", 0, 156, 620, 40)
	btn("Check for updates now", 0, 206, 200, func() {
		a.eng.CheckUpdatesNow()
		a.balloon("Checking for updates", "Kuppjeger will tell you if a new version is found.", "")
	})
	btn("Install update from file…", 210, 206, 210, func() { a.installFromFile() })
	btn("Roll back to previous version", 0, 244, 250, func() { a.rollback() })
	add("version", a.role(a.ctl(P, sec, kStatic, "STATIC", "", SS_LEFT, 0, 0), roleHint), 0, 290, 600, 20)

	sec = secData
	head("Program and data", 0)
	chk("autostart", "Start Kuppjeger with Windows (in the tray)", 0, 50, 460, nil)
	add("installinfo", a.role(a.ctl(P, sec, kStatic, "STATIC", "", SS_LEFT, 0, 0), roleHint), 0, 88, 620, 40)
	add("installbtn", a.ctl(P, sec, kButton, "BUTTON", "Install on this PC…", WS_TABSTOP|BS_PUSHBUTTON, 0, a.id(func() { a.installHere() })), 0, 134, 190, 30)
	btn("Uninstall…", 200, 134, 140, func() { a.uninstallAsk() })
	add("datadir", a.role(a.ctl(P, sec, kStatic, "STATIC", "", SS_LEFT, 0, 0), roleHint), 0, 186, 620, 44)
	btn("Open data folder", 0, 236, 170, func() { shellOpen(a.st.dir) })
	btn("Exit Kuppjeger", 180, 236, 160, func() { a.exit() })
	hint("Kuppjeger is an add-on to Markedsloggen, which collects cars, MC, boats and caravans from FINN every day. Kuppjeger uses that database to judge typical prices. Updates are installed by Markedsloggen.", 0, 290, 620, 44)
	btn("Open Markedsloggen", 0, 340, 200, func() { openDataBuilder() })

	a.layouts[pgSettings] = func(w, h int) {
		y0 := a.top() + a.px(4)
		navW := a.px(190)
		for i, b := range a.secNav {
			moveWin(b, a.px(14), y0+i*a.px(38), navW, a.px(34))
		}
		x0 := a.px(14) + navW + a.px(32)
		for _, it := range a.secItems[a.sec] {
			moveWin(it.h, x0+a.px(it.x), y0+a.px(it.y), a.px(it.w), a.px(it.hh))
		}
		moveWin(saveBtn, x0, h-a.px(52), a.px(150), a.px(34))
		moveWin(saveMsg, x0+a.px(166), h-a.px(44), a.px(420), a.px(22))
	}
}

func (a *App) showSection(i int) {
	a.sec = i
	a.applyVisibility()
	a.layout()
	for _, b := range a.secNav {
		pInvalidateRect.Call(b, 0, 1)
	}
}

// ---------------------------------------------------------------- layout and pages

func (a *App) layout() {
	r := clientRect(a.hwnd)
	w, h := int(r.Right), int(r.Bottom)
	nh, sh := a.navH(), a.statusH()
	x := a.px(8)
	for _, b := range a.nav {
		bw := a.px(26) + a.textW(getText(b), a.bold)
		moveWin(b, x, 0, bw, nh)
		x += bw
	}
	a.layoutStatus()
	if f := a.layouts[a.cur]; f != nil {
		f(w, h-sh)
	}
	pInvalidateRect.Call(a.hwnd, 0, 1)
}

// layoutStatus sizes the three status-bar texts to what they say, so nothing
// gets cut off at large text sizes. Called on resize and when the texts change.
func (a *App) layoutStatus() {
	r := clientRect(a.hwnd)
	w, h := int(r.Right), int(r.Bottom)
	sh := a.statusH()
	sy := h - sh
	rw := a.textW(getText(a.statusR), a.font) + a.px(16)
	mw := a.textW(getText(a.statusM), a.font) + a.px(16)
	lw := a.textW(getText(a.statusL), a.font) + a.px(16)
	avail := w - a.px(24) - rw
	if lw+mw > avail { // narrow window or big text: the middle gives way first
		mw = max(0, min(mw, avail-lw))
		lw = avail - mw
	} else {
		lw = avail - mw - max(0, (avail-lw-mw)/2)
	}
	moveWin(a.statusL, a.px(12), sy, lw, sh)
	moveWin(a.statusM, a.px(12)+lw, sy, mw, sh)
	moveWin(a.statusR, w-a.px(12)-rw, sy, rw, sh)
	pInvalidateRect.Call(a.hwnd, uintptr(unsafe.Pointer(&RECT{0, int32(sy), int32(w), int32(h)})), 1)
}

func (a *App) textW(s string, font uintptr) int {
	dc, _, _ := pGetDC.Call(a.hwnd)
	old, _, _ := pSelectObject.Call(dc, font)
	w := textWidth(dc, s)
	pSelectObject.Call(dc, old)
	pReleaseDC.Call(a.hwnd, dc)
	return w
}

var (
	pGetDC     = user32.NewProc("GetDC")
	pReleaseDC = user32.NewProc("ReleaseDC")
)

func (a *App) applyVisibility() {
	for _, ci := range a.ctls {
		if a.visible(ci) {
			showWin(ci.h, SW_SHOW)
		} else {
			showWin(ci.h, SW_HIDE)
		}
	}
}

func (a *App) showPage(p int) {
	if p >= 0 && p < len(pageNames) {
		trace("open tab %s", pageNames[p])
	}
	a.cur = p
	if a.b != nil && uiTestDir == "" {
		a.b.k.mu.Lock()
		if a.b.k.Set.LastPage != p {
			a.b.k.Set.LastPage = p
			a.b.k.Save()
		}
		a.b.k.mu.Unlock()
	}
	a.applyVisibility()
	a.layout()
	for _, b := range a.nav {
		pInvalidateRect.Call(b, 0, 1)
	}
	if a.b != nil {
		switch p {
		case bpSettings:
			a.loadBuilderSettingsPage()
		case bpStats:
			a.refreshBuilderStats(true)
		}
		a.refresh()
		return
	}
	if p == pgSettings {
		a.loadSettings()
	}
	if p == pgStats {
		a.refreshStats()
	}
	a.refresh()
}

// ---------------------------------------------------------------- drawing

func (a *App) drawItem(d *DRAWITEMSTRUCT) bool {
	t := a.theme
	h := d.HwndItem
	if ownerDraw(d, t, a.font, a.scale) {
		return true
	}
	if get, ok := a.swatches[h]; ok {
		fillRect(d.Hdc, d.RcItem, t.Bg)
		r := d.RcItem
		r.Left += 2
		r.Top += 2
		r.Right -= 2
		r.Bottom -= 2
		fillRect(d.Hdc, r, t.Line)
		r.Left++
		r.Top++
		r.Right--
		r.Bottom--
		fillRect(d.Hdc, r, get())
		return true
	}
	isNav, isSec, idx := false, false, -1
	for i, b := range a.nav {
		if b == h {
			isNav, idx = true, i
		}
	}
	for i, b := range a.secNav {
		if b == h {
			isSec, idx = true, i
		}
	}
	if !isNav && !isSec {
		return false
	}
	sel := (isNav && idx == a.cur) || (isSec && idx == a.sec)
	bg := t.Panel
	if isSec {
		bg = t.Bg
		if sel {
			bg = mix(t.Bg, t.Accent, 0.14)
		}
	}
	fillRect(d.Hdc, d.RcItem, bg)
	pSetBkMode.Call(d.Hdc, TRANSPARENT)
	color := t.Muted
	font := a.font
	if sel {
		color = t.Text
		font = a.bold
	}
	if isNav && sel {
		color = t.Accent
	}
	pSetTextColor.Call(d.Hdc, uintptr(color))
	old, _, _ := pSelectObject.Call(d.Hdc, font)
	r := d.RcItem
	if isNav {
		drawText(d.Hdc, getText(h), r, DT_CENTER|DT_VCENTER|DT_SINGLELINE)
		if sel {
			bar := r
			bar.Top = bar.Bottom - int32(a.px(3))
			bar.Left += int32(a.px(8))
			bar.Right -= int32(a.px(8))
			fillRect(d.Hdc, bar, t.Accent)
		}
	} else {
		r.Left += int32(a.px(14))
		drawText(d.Hdc, getText(h), r, DT_LEFT|DT_VCENTER|DT_SINGLELINE)
		if sel {
			bar := d.RcItem
			bar.Right = bar.Left + int32(a.px(3))
			fillRect(d.Hdc, bar, t.Accent)
		}
	}
	pSelectObject.Call(d.Hdc, old)
	return true
}

func (a *App) eraseBackground(hdc uintptr) {
	r := clientRect(a.hwnd)
	fillRect(hdc, r, a.theme.Bg)
	nav := r
	nav.Bottom = int32(a.navH())
	fillRect(hdc, nav, a.theme.Panel)
	line := nav
	line.Top = nav.Bottom - 1
	fillRect(hdc, line, a.theme.Line)
	st := r
	st.Top = r.Bottom - int32(a.statusH())
	fillRect(hdc, st, a.theme.Panel)
	line = st
	line.Bottom = st.Top + 1
	fillRect(hdc, line, a.theme.Line)
}

// applyLook rebuilds fonts, colours and sizes after an appearance change.
func (a *App) applyLook() {
	defer func() { // chart windows follow the theme too
		if a.dash != nil {
			setTitleBarDark(a.dash.h, a.theme.Dark)
			pInvalidateRect.Call(a.dash.h, 0, 1)
			pInvalidateRect.Call(a.dash.canvas.h, 0, 0)
		}
		for _, cw := range a.chartWins {
			setTitleBarDark(cw.h, a.theme.Dark)
			pInvalidateRect.Call(cw.h, 0, 1)
			pInvalidateRect.Call(cw.canvas.h, 0, 0)
		}
	}()
	look := a.look()
	trace("appearance: theme=%s accent=%06X text=%d%% density=%s", look.Theme, look.Accent, look.TextSize, look.Density)
	old := a.theme
	a.theme = makeTheme(look)
	curTheme = a.theme
	if old != nil {
		old.free()
	}
	setAppDark(a.theme.Dark)
	allowDark(a.hwnd, a.theme.Dark)
	setTitleBarDark(a.hwnd, a.theme.Dark)
	newScale := a.dpi * float64(look.TextSize) / 100
	if math.Abs(newScale-a.scale) > 0.001 {
		a.scale = newScale
		f, b, g := makeFonts(float64(look.TextSize) / 100)
		for _, ci := range a.ctls {
			font := f
			if ci.role == roleHeading {
				font = g
			}
			sendMsg(ci.h, WM_SETFONT, font, 0)
		}
		pDeleteObject.Call(a.font)
		pDeleteObject.Call(a.bold)
		pDeleteObject.Call(a.big)
		a.font, a.bold, a.big = f, b, g
	}
	for _, ci := range a.ctls {
		if ci.kind != kList {
			themeControl(ci.h, ci.kind, a.theme)
		}
		if ci.kind == kButton {
			styleButton(ci.h, a.theme)
		}
		if ci.kind == kCombo {
			setComboHeights(ci.h, a.fontPx()+a.px(8))
		}
	}
	if activeBuilder != nil {
		activeBuilder.retheme()
	}
	for _, lv := range a.lists {
		lv.sig = ""
		a.styleList(lv)
	}
	a.layout()
	pRedrawWindow.Call(a.hwnd, 0, 0, 0x1|0x4|0x80|0x400)
	a.refresh()
}

// ---------------------------------------------------------------- window procedure

func (a *App) proc(h uintptr, msg uint32, w, l uintptr) (uintptr, bool) {
	switch msg {
	case WM_ERASEBKGND:
		if a.theme != nil {
			a.eraseBackground(w)
			return 1, true
		}
	case WM_SIZE:
		if len(a.nav) > 0 {
			a.layout()
		}
		return 0, true
	case WM_GETMINMAXINFO:
		mm := (*MINMAXINFO)(unsafe.Pointer(l))
		mm.MinTrackSize = POINT{int32(1000 * a.dpi), int32(680 * a.dpi)}
		return 0, true
	case WM_DRAWITEM:
		if a.drawItem((*DRAWITEMSTRUCT)(unsafe.Pointer(l))) {
			return 1, true
		}
	case WM_MEASUREITEM:
		mi := (*MEASUREITEMSTRUCT)(unsafe.Pointer(l))
		if mi.CtlType == ODT_COMBOBOX {
			mi.ItemHeight = uint32(a.fontPx() + a.px(8))
			return 1, true
		}
	case WM_COMMAND:
		id := uint16(w & 0xffff)
		code := uint16(w >> 16)
		if code == EN_CHANGE {
			if fn := a.editFns[l]; fn != nil {
				fn()
				return 0, true
			}
		}
		if fn := a.cmds[id]; fn != nil && (code == BN_CLICKED || code == CBN_SELCHANGE) {
			trace("click %q", getText(l))
			fn()
			return 0, true
		}
	case WM_NOTIFY:
		hdr := (*NMHDR)(unsafe.Pointer(l))
		if a.b != nil && hdr.HwndFrom == a.b.tree && hdr.Code == TVN_ITEMCHANGEDW {
			a.onTreeCheck((*NMTVITEMCHANGE)(unsafe.Pointer(l)))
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
				if a.b != nil && lv == a.b.ov {
					a.builderStatsFor(lv.Selected())
					return 0, true
				}
				switch lv {
				case a.deals, a.all:
					a.openListing(lv.Selected())
				case a.searches:
					a.openBuilder(lv.Selected())
				}
				return 0, true
			case NM_RCLICK:
				if a.b == nil {
					a.listMenu(lv)
				}
				return 0, true
			case LVN_ITEMCHANGED:
				if lv == a.searches {
					a.updatePauseLabel()
				}
			}
		}
	case WM_CTLCOLORSTATIC, WM_CTLCOLORBTN:
		t := a.theme
		ci := a.info[l]
		brush, bg, fg := t.bgBrush, t.Bg, t.Text
		if ci != nil {
			switch ci.role {
			case roleHint:
				fg = t.Muted
			case roleHeading:
				fg = t.Text
			case rolePanel:
				brush, bg, fg = t.panelBrush, t.Panel, t.Muted
			case roleInput:
				brush, bg = t.inputBrush, t.Input
			}
		}
		pSetBkColor.Call(w, uintptr(bg))
		pSetTextColor.Call(w, uintptr(fg))
		return brush, true
	case WM_CTLCOLOREDIT, WM_CTLCOLORLISTBOX:
		pSetBkColor.Call(w, uintptr(a.theme.Input))
		pSetTextColor.Call(w, uintptr(a.theme.Text))
		return a.theme.inputBrush, true
	case WM_SETTINGCHANGE:
		if l != 0 && boundedString(l, 32) == "ImmersiveColorSet" && a.look().Theme == "system" {
			a.applyLook()
		}
	case WM_TIMER:
		heartbeat()
		if w == timerBeat {
			return 0, true
		}
		if w == timerStatFilter {
			pKillTimer.Call(a.hwnd, timerStatFilter)
			if a.b != nil {
				a.statFilterChanged()
			}
			return 0, true
		}
		if w == timerUITest {
			if a.uiTick != nil {
				a.uiTick()
			}
			return 0, true
		}
		a.updateStatus()
		a.checkForNewVersion()
		if a.b != nil {
			if a.cur == bpOverview || a.cur == bpCollect {
				a.refresh()
			}
		} else if a.cur == pgStats {
			a.refreshStats()
		}
		return 0, true
	case WM_CLOSE:
		if a.quitting {
			break
		}
		a.saveWidths()
		showWin(h, SW_HIDE)
		if !a.hiddenTip {
			a.hiddenTip = true
			if a.b != nil {
				a.balloon("Markedsloggen keeps collecting", "It runs in the tray. Right-click the icon to pause or exit.", "")
			} else {
				a.balloon("Kuppjeger is still watching FINN", "It keeps running in the tray. Right-click the icon to exit.", "")
			}
		}
		return 0, true
	case WM_QUERYENDSESSION:
		a.saveWidths()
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
		if a.b == nil && a.cur == pgStats {
			a.refreshStats()
		}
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
			if a.b != nil {
				a.builderTrayMenu()
			} else {
				a.trayMenu()
			}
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

func (a *App) saveWidths() {
	a.st.mu.Lock()
	a.rememberWidths(&a.st.Config.Look)
	a.st.Save()
	a.st.mu.Unlock()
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
	a.saveWidths()
	a.closeChartWindows()
	a.removeTray()
	pDestroyWindow.Call(a.hwnd)
}

// columnsMenu lets the user choose which columns a list shows.
func (a *App) columnsMenu(lv *ListView) {
	m, _, _ := pCreatePopupMenu.Call()
	defer pDestroyMenu.Call(m)
	look := a.look()
	for i, c := range lv.cols {
		flags := uintptr(MF_STRING)
		if !look.Hidden[lv.id+":"+c.Title] {
			flags |= MF_CHECKED
		}
		pAppendMenuW.Call(m, flags, uintptr(i+1), uintptr(unsafe.Pointer(u16(c.Title))))
	}
	pAppendMenuW.Call(m, MF_SEPARATOR, 0, 0)
	pAppendMenuW.Call(m, MF_STRING, 1000, uintptr(unsafe.Pointer(u16("Reset columns"))))
	var pt POINT
	pGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	cmd, _, _ := pTrackPopupMenu.Call(m, TPM_RIGHTBUTTON|TPM_RETURNCMD, uintptr(pt.X), uintptr(pt.Y), 0, a.hwnd, 0)
	if cmd == 0 {
		return
	}
	a.st.mu.Lock()
	a.rememberWidths(&a.st.Config.Look)
	lk := &a.st.Config.Look
	if cmd == 1000 {
		for _, c := range lv.cols {
			delete(lk.Hidden, lv.id+":"+c.Title)
			delete(lk.Widths, lv.id+":"+c.Title)
		}
	} else if int(cmd) <= len(lv.cols) {
		key := lv.id + ":" + lv.cols[cmd-1].Title
		if lk.Hidden[key] {
			delete(lk.Hidden, key)
		} else {
			lk.Hidden[key] = true
		}
	}
	a.st.Save()
	a.st.mu.Unlock()
	a.styleList(lv)
}

// boundedString reads at most n UTF-16 characters from p.
func boundedString(p uintptr, n int) string {
	var s []uint16
	for i := 0; i < n; i++ {
		c := *(*uint16)(unsafe.Pointer(p + uintptr(2*i)))
		if c == 0 {
			break
		}
		s = append(s, c)
	}
	return syscall.UTF16ToString(s)
}

var pGetKeyState = user32.NewProc("GetKeyState")

// shortcut handles the keys that work anywhere in the main window:
// Ctrl+1…6 the tabs, Ctrl+D the dashboard, F5 work out again, Esc leaves
// arranging. True = handled.
func (a *App) shortcut(key uintptr) bool {
	if a.b == nil {
		return false
	}
	ctrl, _, _ := pGetKeyState.Call(0x11)
	down := int16(ctrl) < 0
	switch {
	case down && key >= '1' && key <= '9':
		if i := int(key - '1'); i < len(pageNames) {
			a.showPage(i)
			return true
		}
	case down && key == 'D':
		a.openDashboard()
		return true
	case key == 0x74: // F5
		if a.b.k != nil && (a.cur == bpCollect || a.cur == bpOverview) {
			a.b.k.mu.Lock()
			remote := a.b.k.fromServer()
			a.b.k.mu.Unlock()
			if remote {
				a.fetchNow()
				return true
			}
		}
		switch a.cur {
		case bpStats:
			a.svKey = ""
			a.refreshBuilderStats(true)
		case bpTools:
			if a.toolSec == 1 {
				a.finderRun()
			} else {
				a.valueEstimate()
			}
		default:
			a.refresh()
		}
		return true
	case key == 0x1B && a.cur == bpStats && a.canvas != nil && a.canvas.grid != nil && a.canvas.grid.edit: // Esc
		a.arrangeStats()
		return true
	}
	return false
}
