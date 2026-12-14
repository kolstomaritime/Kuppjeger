//go:build windows

package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unsafe"
)

var activeBuilder *Builder

var pGetFocus = user32.NewProc("GetFocus")

// Builder is the window for adding or editing a search with FINN's own filters.
type Builder struct {
	a      *App
	h      uintptr
	id     string // search being edited ("" = new)
	q      Query
	info   *SearchInfo
	gen    int
	cur    string // name of the filter being edited
	cmds   map[uint16]func()
	nextID uint16
	ctls   map[uintptr]int // control → kind (for theming)
	roles  map[uintptr]int

	name, market, keywords uintptr
	filters                *ListView
	fTitle, fHint          uintptr
	findBox, tree, clear   uintptr
	fromLbl, toLbl, unit   uintptr
	fromBox, toBox         uintptr
	count, addr            uintptr
	below, min, max        uintptr
	enabled                uintptr

	building bool
	nodes    []FilterItem
	editing  bool // suppress EN_CHANGE while filling boxes
	sweep    bool // editing a sweep instead of a search
	hourBox  uintptr
}

const timerFetch = 7

func (a *App) openBuilder(id string)      { a.openBuilderMode(id, false) }
func (a *App) openSweepBuilder(id string) { a.openBuilderMode(id, true) }

func (a *App) openBuilderMode(id string, sweep bool) {
	trace("open builder (id %q, sweep %v)", id, sweep)
	if activeBuilder != nil {
		pSetForegroundWindow.Call(activeBuilder.h)
		return
	}
	a.st.mu.Lock()
	var s Search
	hour := 3
	if sweep {
		if cur := a.st.findSweep(id); cur != nil {
			s = Search{Name: cur.Name, URL: cur.URL, Enabled: true}
			hour = cur.Hour
		} else {
			id = ""
			s = Search{Enabled: true}
		}
	} else if cur := a.st.findSearch(id); cur != nil {
		s = *cur
	} else {
		id = ""
		s = Search{Enabled: true}
	}
	defBelow := a.st.Config.BelowPct
	a.st.mu.Unlock()

	b := &Builder{a: a, id: id, sweep: sweep, cmds: map[uint16]func(){}, nextID: 100, ctls: map[uintptr]int{}, roles: map[uintptr]int{}}
	if id != "" {
		if q, err := ParseQuery(s.URL); err == nil {
			b.q = q
		}
	}
	if b.q.Values == nil {
		b.q = Query{Market: Markets[0], Values: map[string][]string{}}
	}
	activeBuilder = b

	W, H := a.px(1000), a.px(720)
	var r RECT
	pGetWindowRect.Call(a.hwnd, uintptr(unsafe.Pointer(&r)))
	x := int(r.Left) + (int(r.Right-r.Left)-W)/2
	y := int(r.Top) + a.px(40)
	if y < 0 {
		y = 0
	}
	title := "Add a search"
	if id != "" {
		title = "Edit search – " + s.Name
	}
	if sweep {
		title = "Add a sweep – reads every matching listing into the market database"
		if id != "" {
			title = "Edit sweep – " + s.Name
		}
	}
	creating = b
	pCreateWindowExW.Call(WS_EX_DLGMODALFRAME|WS_EX_CONTROLPARENT, uintptr(unsafe.Pointer(u16(dlgClass))), uintptr(unsafe.Pointer(u16(title))),
		WS_POPUP|WS_CAPTION|WS_SYSMENU|WS_CLIPCHILDREN, uintptr(x), uintptr(y), uintptr(W), uintptr(H), a.hwnd, 0, hInstance, 0)
	creating = nil
	allowDark(b.h, a.theme.Dark)
	setTitleBarDark(b.h, a.theme.Dark)

	px := a.px
	cw := int(clientRect(b.h).Right)
	chh := int(clientRect(b.h).Bottom)
	L := px(18)

	// Row 1: name, market, keywords
	b.lbl("Name", L, px(14), px(300), 0)
	b.name = b.edit(L, px(34), px(300), 0, "shown in Kuppjeger, e.g. Volvo V70 diesel")
	setText(b.name, s.Name)
	b.lbl("Market", L+px(316), px(14), px(220), 0)
	var mk []string
	for _, m := range Markets {
		mk = append(mk, m.Name)
	}
	b.market = b.ctl("COMBOBOX", "", WS_TABSTOP|CBS_DROPDOWNLIST|WS_VSCROLL, 0, kCombo, b.cmd(func() { b.marketChanged() }))
	moveWin(b.market, L+px(316), px(34), px(240), px(300))
	for _, m := range mk {
		sendMsg(b.market, CB_ADDSTRING, 0, uintptr(unsafe.Pointer(u16(m))))
	}
	sendMsg(b.market, CB_SETCURSEL, uintptr(b.marketIndex()), 0)
	kx := L + px(572)
	b.lbl("Keywords (optional)", kx, px(14), cw-kx-L, 0)
	b.keywords = b.edit(kx, px(34), cw-kx-L, 0, "e.g. diesel hengerfeste")
	setText(b.keywords, b.q.Values.Get("q"))

	// Left: list of filters
	top := px(78)
	b.lbl("Filters – pick one to set it", L, top, px(330), roleHint)
	listH := chh - top - px(24) - px(190)
	b.filters = a.newListViewOn(b.h, -1, "", []Col{{"Filter", 140, false}, {"Chosen", 175, false}}, 0, false)
	b.filters.noSort = true
	moveWin(b.filters.h, L, top+px(22), px(340), listH)

	// Right: editor for the chosen filter
	ex := L + px(360)
	ew := cw - ex - L
	b.fTitle = b.lbl("", ex, top, ew, roleHeading)
	sendMsg(b.fTitle, WM_SETFONT, a.bold, 1)
	b.fHint = b.lbl("", ex, top+px(22), ew, roleHint)
	b.findBox = b.edit(ex, top+px(46), px(260), 0, "Find in list…")
	b.clear = b.button("Clear this filter", ex+ew-px(150), top+px(44), px(150), func() { b.clearFilter() })
	b.tree = b.ctl("SysTreeView32", "", WS_TABSTOP|WS_VSCROLL|TVS_HASBUTTONS|TVS_LINESATROOT|TVS_SHOWSELALWAYS|TVS_FULLROWSELECT, WS_EX_CLIENTEDGE, kTree, 0)
	style, _, _ := pGetWindowLongPtrW.Call(b.tree, ^uintptr(15)) // GWL_STYLE (-16)
	pSetWindowLongPtrW.Call(b.tree, ^uintptr(15), style|TVS_CHECKBOXES)
	sendMsg(b.tree, TVM_SETEXTENDEDSTYLE, TVS_EX_DOUBLEBUFFER, TVS_EX_DOUBLEBUFFER)
	moveWin(b.tree, ex, top+px(80), ew, listH-px(58))
	b.fromLbl = b.lbl("From", ex, top+px(52), px(60), 0)
	b.fromBox = b.edit(ex+px(60), top+px(48), px(150), ES_NUMBER, "")
	b.toLbl = b.lbl("To", ex+px(230), top+px(52), px(40), 0)
	b.toBox = b.edit(ex+px(270), top+px(48), px(150), ES_NUMBER, "")
	b.unit = b.lbl("", ex+px(432), top+px(52), px(120), roleHint)

	// Count + address
	cy := top + px(22) + listH + px(12)
	b.count = b.lbl("Asking FINN…", L, cy, cw-2*L-px(420), roleHeading)
	sendMsg(b.count, WM_SETFONT, a.big, 1)
	moveWin(b.count, L, cy, cw-2*L-px(420), px(30))
	b.button("Open on FINN", cw-L-px(410), cy, px(130), func() { shellOpen(b.q.URL()) })
	b.button("Paste FINN address", cw-L-px(270), cy, px(160), func() { b.pasteAddress() })
	b.button("Reset all", cw-L-px(100), cy, px(100), func() { b.resetAll() })
	b.addr = b.lbl("", L, cy+px(34), cw-2*L, roleHint)

	ay := cy + px(66)
	if sweep {
		b.lbl("Run automatically every night at", L, ay+px(4), px(240), 0)
		b.hourBox = b.ctl("COMBOBOX", "", WS_TABSTOP|CBS_DROPDOWNLIST|WS_VSCROLL, 0, kCombo, b.cmd(func() {}))
		moveWin(b.hourBox, L+px(246), ay, px(220), px(300))
		sendMsg(b.hourBox, CB_ADDSTRING, 0, uintptr(unsafe.Pointer(u16("Off – only when I start it"))))
		for hr := 0; hr < 24; hr++ {
			sendMsg(b.hourBox, CB_ADDSTRING, 0, uintptr(unsafe.Pointer(u16(fmt.Sprintf("%02d:00", hr)))))
		}
		sendMsg(b.hourBox, CB_SETCURSEL, uintptr(hour+1), 0)
		b.lbl("A sweep reads all pages of the search (beyond FINN's 50-page limit, by splitting price ranges), about 1 minute per 1 500 listings. Nights are best. Tip: leave out price limits and filters you might want to compare later – the statistics can narrow down by make and model.",
			L, ay+px(36), cw-2*L, roleHint)
		moveWin(b.ctlsLast(), L, ay+px(36), cw-2*L, px(44))
		b.finish(s, chh, L, cw)
		return
	}
	// Alert settings
	b.lbl("Good buy when below typical by", L, ay+px(4), px(230), 0)
	b.below = b.edit(L+px(234), ay, px(60), ES_NUMBER, fmt.Sprintf("%.0f", defBelow))
	b.lbl("%", L+px(300), ay+px(4), px(20), 0)
	if s.BelowPct > 0 {
		setText(b.below, strconv.Itoa(int(s.BelowPct)))
	}
	b.lbl("Only alert between", L+px(340), ay+px(4), px(140), 0)
	b.min = b.edit(L+px(484), ay, px(100), ES_NUMBER, "any")
	b.lbl("and", L+px(592), ay+px(4), px(34), 0)
	b.max = b.edit(L+px(630), ay, px(100), ES_NUMBER, "any")
	b.lbl("kr", L+px(738), ay+px(4), px(30), 0)
	if s.MinPrice > 0 {
		setText(b.min, strconv.Itoa(int(s.MinPrice)))
	}
	if s.MaxPrice > 0 {
		setText(b.max, strconv.Itoa(int(s.MaxPrice)))
	}
	b.enabled = b.ctl("BUTTON", "", WS_TABSTOP|BS_AUTOCHECKBOX, 0, kCheck, b.cmd(func() {}))
	moveWin(b.enabled, L, ay+px(38), px(18), px(20))
	setChecked(b.enabled, s.Enabled)
	en := b.enabled
	el := b.ctl("STATIC", "Search is on", SS_LEFT|SS_NOTIFY, 0, kStatic, b.cmd(func() { setChecked(en, !isChecked(en)) }))
	moveWin(el, L+px(24), ay+px(39), px(200), px(20))
	b.lbl("A min price keeps cheap parts and accessories out of the typical-price comparison.", L+px(240), ay+px(39), cw-2*L-px(240), roleHint)

	b.finish(s, chh, L, cw)
}

// finish adds the Save/Cancel buttons, shows the window and asks FINN for the filters.
func (b *Builder) finish(s Search, chh, L, cw int) {
	px := b.a.px
	by := chh - px(48)
	label := "Save search"
	if b.sweep {
		label = "Save sweep"
	}
	save := b.ctl("BUTTON", label, WS_TABSTOP|BS_DEFPUSHBUTTON, 0, kButton, b.cmd(func() { b.save() }))
	moveWin(save, L, by, px(140), px(32))
	b.button("Cancel", cw-L-px(120), by, px(120), func() { b.close() })
	b.showEditor("")
	enableWin(b.a.hwnd, false)
	showWin(b.h, SW_SHOW)
	pSetFocus.Call(b.name)
	b.fetch()
}

var lastCtl uintptr

func (b *Builder) ctlsLast() uintptr { return lastCtl }

// ---------------------------------------------------------------- controls

func (b *Builder) cmd(fn func()) uint16 {
	b.nextID++
	b.cmds[b.nextID] = fn
	return b.nextID
}

func (b *Builder) ctl(class, text string, style, ex uint32, kind int, id uint16) uintptr {
	if kind == kCombo {
		style |= CBS_OWNERDRAWFIXED | CBS_HASSTRINGS
	}
	h := createChild(b.h, class, text, WS_VISIBLE|style, ex, id, b.a.font)
	lastCtl = h
	b.ctls[h] = kind
	themeControl(h, kind, b.a.theme)
	if kind == kButton {
		registerButton(h, style, b.a.theme)
	}
	if kind == kCombo {
		setComboHeights(h, b.a.fontPx()+b.a.px(8))
	}
	return h
}

// retheme follows an appearance change while the window is open.
func (b *Builder) retheme() {
	t := b.a.theme
	allowDark(b.h, t.Dark)
	setTitleBarDark(b.h, t.Dark)
	for h, kind := range b.ctls {
		if kind != kList {
			themeControl(h, kind, t)
		}
		if kind == kButton {
			styleButton(h, t)
		}
	}
	pRedrawWindow.Call(b.h, 0, 0, 0x1|0x4|0x80|0x400)
}

func (b *Builder) lbl(text string, x, y, w int, role int) uintptr {
	h := b.ctl("STATIC", text, SS_LEFT|SS_ENDELLIPSIS, 0, kStatic, 0)
	moveWin(h, x, y, w, b.a.px(20))
	b.roles[h] = role
	return h
}

func (b *Builder) edit(x, y, w int, style uint32, cue string) uintptr {
	h := b.ctl("EDIT", "", WS_TABSTOP|ES_AUTOHSCROLL|style, WS_EX_CLIENTEDGE, kEdit, b.cmd(nil))
	moveWin(h, x, y, w, b.a.px(26))
	if cue != "" {
		sendMsg(h, EM_SETCUEBANNER, 1, uintptr(unsafe.Pointer(u16(cue))))
	}
	return h
}

func (b *Builder) button(text string, x, y, w int, fn func()) uintptr {
	h := b.ctl("BUTTON", text, WS_TABSTOP|BS_PUSHBUTTON, 0, kButton, b.cmd(fn))
	moveWin(h, x, y, w, b.a.px(30))
	return h
}

func (b *Builder) marketIndex() int {
	for i, m := range Markets {
		if m.Key == b.q.Market.Key {
			return i
		}
	}
	return 0
}

// ---------------------------------------------------------------- talking to FINN

// fetch asks FINN (in the background) for the filters and hit count of the current query.
func (b *Builder) fetch() {
	b.gen++
	gen := b.gen
	u := b.q.URL()
	setText(b.count, "Asking FINN…")
	setText(b.addr, u)
	trace("builder: ask FINN %s", u)
	safeGo("reading FINN filters", func() {
		info, err := FetchSearchInfo(u)
		postResult(b.a.hwnd, func() {
			if activeBuilder != b || gen != b.gen {
				return
			}
			if err != nil {
				setText(b.count, "Could not reach FINN: "+err.Error())
				return
			}
			b.info = info
			msg := fmt.Sprintf("%s listings on FINN match", strings.TrimSuffix(kr(float64(info.Total)), " kr"))
			if b.sweep && info.Total > 0 {
				mins := float64(info.Total)/50*2.3/60 + 0.5
				msg += fmt.Sprintf(" – a sweep takes about %s", map[bool]string{true: fmt.Sprintf("%.0f min", mins), false: "a minute"}[mins >= 1.5])
				if mins >= 90 {
					msg = fmt.Sprintf("%s listings – a sweep takes about %.1f hours", strings.TrimSuffix(kr(float64(info.Total)), " kr"), mins/60)
				}
			}
			setText(b.count, msg)
			b.fillFilterList()
			if b.cur != "" && !b.isRangeCur() && sendMsg(b.tree, 0x1105 /*TVM_GETCOUNT*/, 0, 0) == 0 {
				b.showEditor(b.cur)
			}
		})
	})
}

// later schedules a fetch after the user stops typing or clicking for a moment.
func (b *Builder) later() {
	pSetTimer.Call(b.h, timerFetch, 800, 0)
	setText(b.addr, b.q.URL())
}

func (b *Builder) fillFilterList() {
	if b.info == nil {
		return
	}
	var rows []Row
	for _, f := range b.info.Filters {
		rows = append(rows, Row{Key: f.Name, Cells: []string{f.Display, b.q.Summary(f)}})
	}
	b.filters.SetRows(rows)
	if b.cur != "" {
		b.filters.Select(b.cur)
	}
}

func (b *Builder) filterByName(name string) (Filter, bool) {
	if b.info != nil {
		for _, f := range b.info.Filters {
			if f.Name == name {
				return f, true
			}
		}
	}
	return Filter{}, false
}

func (b *Builder) isRangeCur() bool {
	f, ok := b.filterByName(b.cur)
	return ok && f.IsRange()
}

// ---------------------------------------------------------------- editor

func (b *Builder) showEditor(name string) {
	trace("builder: show filter %q", name)
	b.cur = name
	f, ok := b.filterByName(name)
	listCtl := []uintptr{b.findBox, b.tree, b.clear}
	rangeCtl := []uintptr{b.fromLbl, b.fromBox, b.toLbl, b.toBox, b.unit}
	show := func(hs []uintptr, on bool) {
		for _, h := range hs {
			if on {
				showWin(h, SW_SHOW)
			} else {
				showWin(h, SW_HIDE)
			}
		}
	}
	if !ok {
		show(listCtl, false)
		show(rangeCtl, false)
		setText(b.fTitle, "Choose a filter on the left")
		setText(b.fHint, "These are the same filters as on finn.no, with live counts. Brand → model, area → municipality and categories open up when you click the arrows.")
		return
	}
	setText(b.fTitle, f.Display)
	if f.IsRange() {
		show(listCtl, false)
		show(rangeCtl, true)
		showWin(b.clear, SW_SHOW)
		b.editing = true
		setText(b.fromBox, b.q.Values.Get(f.NameFrom))
		setText(b.toBox, b.q.Values.Get(f.NameTo))
		b.editing = false
		hint := fmt.Sprintf("Leave a box empty for no limit. FINN's slider goes from %s to %s.", groupDigits(fmt.Sprint(int64(f.Min)), f.IsYear), groupDigits(fmt.Sprint(int64(f.Max)), f.IsYear))
		setText(b.fHint, hint)
		setText(b.unit, f.Unit)
		px := b.a.px
		r := clientRect(b.h)
		ex := px(18) + px(360)
		moveWin(b.clear, ex, px(78)+px(90), px(150), px(30))
		_ = r
		return
	}
	show(rangeCtl, false)
	show(listCtl, true)
	px := b.a.px
	cw := int(clientRect(b.h).Right)
	ex := px(18) + px(360)
	moveWin(b.clear, cw-px(18)-px(150), px(78)+px(44), px(150), px(30))
	setText(b.fHint, "Tick one or more. Numbers show how many listings FINN has for each choice right now.")
	b.editing = true
	setText(b.findBox, "")
	b.editing = false
	_ = ex
	b.buildTree(f, "")
}

func (b *Builder) buildTree(f Filter, find string) {
	find = strings.ToLower(strings.TrimSpace(find))
	b.building = true
	sendMsg(b.tree, 0x000B, 0, 0)
	sendMsg(b.tree, TVM_DELETEITEM, 0, tviRoot)
	b.nodes = b.nodes[:0]
	var matches func(it FilterItem) bool
	matches = func(it FilterItem) bool {
		if find == "" || strings.Contains(strings.ToLower(it.Display), find) {
			return true
		}
		for _, c := range it.Items {
			if matches(c) {
				return true
			}
		}
		return false
	}
	var add func(parent uintptr, items []FilterItem) bool
	add = func(parent uintptr, items []FilterItem) bool {
		anyChecked := false
		for _, it := range items {
			if !matches(it) {
				continue
			}
			name := it.Name
			if name == "" {
				name = f.Name
			}
			it.Name = name
			b.nodes = append(b.nodes, it)
			label := it.Display
			if it.Hits > 0 {
				label = fmt.Sprintf("%s  (%s)", it.Display, strings.TrimSuffix(kr(float64(it.Hits)), " kr"))
			}
			checked := b.q.Has(name, it.Value)
			ins := TVINSERTSTRUCT{Parent: parent, InsertAfter: tviLast, Item: TVITEMEX{Mask: TVIF_TEXT | TVIF_PARAM | TVIF_STATE,
				Text: u16(label), LParam: uintptr(len(b.nodes) - 1), StateMask: TVIS_STATEIMAGEMASK, State: 1 << 12}}
			if checked {
				ins.Item.State = 2 << 12
			}
			h := sendMsg(b.tree, TVM_INSERTITEMW, 0, uintptr(unsafe.Pointer(&ins)))
			childChecked := add(h, it.Items)
			if childChecked || (find != "" && len(it.Items) > 0) {
				sendMsg(b.tree, TVM_EXPAND, TVE_EXPAND, h)
			}
			if checked || childChecked {
				anyChecked = true
			}
		}
		return anyChecked
	}
	add(tviRoot, f.Items)
	sendMsg(b.tree, 0x000B, 1, 0)
	pInvalidateRect.Call(b.tree, 0, 1)
	b.building = false
}

func (b *Builder) clearFilter() {
	f, ok := b.filterByName(b.cur)
	if !ok {
		return
	}
	b.q.Clear(f)
	b.showEditor(b.cur)
	b.fillFilterList()
	b.later()
}

func (b *Builder) resetAll() {
	kw := b.q.Values.Get("q")
	b.q = Query{Market: b.q.Market, Values: map[string][]string{}}
	if kw != "" {
		b.q.Values.Set("q", kw)
	}
	b.showEditor(b.cur)
	b.fillFilterList()
	b.fetch()
}

func (b *Builder) marketChanged() {
	i := cbSel(b.market)
	if i < 0 || i >= len(Markets) || Markets[i].Key == b.q.Market.Key {
		return
	}
	kw := strings.TrimSpace(getText(b.keywords))
	b.q = Query{Market: Markets[i], Values: map[string][]string{}}
	if kw != "" {
		b.q.Values.Set("q", kw)
	}
	b.info = nil
	b.filters.SetRows(nil)
	b.showEditor("")
	b.fetch()
}

func (b *Builder) pasteAddress() {
	txt := strings.TrimSpace(clipboardText())
	if !strings.Contains(txt, "finn.no") {
		msgBox(b.h, "Copy a search address from finn.no first (set up the search there, then copy the address bar), and click this button again.", "Paste FINN address", MB_ICONINFO)
		return
	}
	q, err := ParseQuery(txt)
	if err != nil {
		msgBox(b.h, "That address can't be used: "+err.Error(), "Paste FINN address", MB_ICONWARNING)
		return
	}
	if q.Market.Key == "other" {
		msgBox(b.h, "Kuppjeger works with Torget, cars, boats, MC and caravans. This address is for another part of FINN, so the filters can't be shown – but Kuppjeger will still watch it.", "Paste FINN address", MB_ICONINFO)
	}
	b.q = q
	sendMsg(b.market, CB_SETCURSEL, uintptr(b.marketIndex()), 0)
	b.editing = true
	setText(b.keywords, q.Values.Get("q"))
	b.editing = false
	b.info = nil
	b.showEditor("")
	b.fetch()
}

func (b *Builder) onEditChange(h uintptr) {
	if b.editing {
		return
	}
	switch h {
	case b.keywords:
		kw := strings.TrimSpace(getText(b.keywords))
		if kw == "" {
			delete(b.q.Values, "q")
		} else {
			b.q.Values.Set("q", kw)
		}
		b.later()
	case b.fromBox, b.toBox:
		f, ok := b.filterByName(b.cur)
		if !ok || !f.IsRange() {
			return
		}
		set := func(name string, box uintptr) {
			v := strings.TrimSpace(getText(box))
			if v == "" {
				delete(b.q.Values, name)
			} else {
				b.q.Values.Set(name, v)
			}
		}
		set(f.NameFrom, b.fromBox)
		set(f.NameTo, b.toBox)
		b.fillFilterList()
		b.later()
	case b.findBox:
		if f, ok := b.filterByName(b.cur); ok && f.IsList() {
			b.buildTree(f, getText(b.findBox))
		}
	}
}

// ---------------------------------------------------------------- window procedure

func (b *Builder) proc(h uintptr, msg uint32, w, l uintptr) (uintptr, bool) {
	a := b.a
	switch msg {
	case WM_ERASEBKGND:
		fillRect(w, clientRect(h), a.theme.Bg)
		return 1, true
	case WM_COMMAND:
		id := uint16(w & 0xffff)
		code := uint16(w >> 16)
		if code == EN_CHANGE {
			b.onEditChange(l)
			return 0, true
		}
		if fn := b.cmds[id]; fn != nil && (code == BN_CLICKED || code == CBN_SELCHANGE) {
			fn()
			return 0, true
		}
		if id == IDOK { // Enter: save only from the name box or the Save button; elsewhere just update
			f, _, _ := pGetFocus.Call()
			if f == b.name || b.cmds[uint16(id)] != nil {
				b.save()
			} else if f == b.findBox {
				// already filtered as you type
			} else {
				pKillTimer.Call(h, timerFetch)
				b.fetch()
			}
			return 0, true
		}
		if id == 2 {
			b.close()
			return 0, true
		}
	case WM_NOTIFY:
		hdr := (*NMHDR)(unsafe.Pointer(l))
		if b.filters != nil && hdr.HwndFrom == b.filters.h {
			switch hdr.Code {
			case NM_CUSTOMDRAW:
				return b.filters.customDraw((*NMLVCUSTOMDRAW)(unsafe.Pointer(l))), true
			case LVN_ITEMCHANGED:
				nm := (*NMLISTVIEW)(unsafe.Pointer(l))
				if nm.NewState&LVIS_SELECTED != 0 && nm.OldState&LVIS_SELECTED == 0 {
					if key := b.filters.Selected(); key != "" && key != b.cur {
						b.showEditor(key)
					}
				}
			}
		}
		if hdr.HwndFrom == b.tree && hdr.Code == TVN_ITEMCHANGEDW && !b.building {
			nm := (*NMTVITEMCHANGE)(unsafe.Pointer(l))
			if nm.StateNew&TVIS_STATEIMAGEMASK != nm.StateOld&TVIS_STATEIMAGEMASK {
				i := int(nm.LParam)
				if i >= 0 && i < len(b.nodes) {
					it := b.nodes[i]
					b.q.Toggle(it.Name, it.Value, nm.StateNew&TVIS_STATEIMAGEMASK == 2<<12)
					b.fillFilterList()
					b.later()
				}
			}
			return 0, true
		}
	case WM_TIMER:
		if w == timerFetch {
			pKillTimer.Call(h, timerFetch)
			b.fetch()
		}
		return 0, true
	case WM_DRAWITEM:
		if ownerDraw((*DRAWITEMSTRUCT)(unsafe.Pointer(l)), a.theme, a.font, a.scale) {
			return 1, true
		}
	case WM_MEASUREITEM:
		mi := (*MEASUREITEMSTRUCT)(unsafe.Pointer(l))
		if mi.CtlType == ODT_COMBOBOX {
			mi.ItemHeight = uint32(a.fontPx() + a.px(8))
			return 1, true
		}
	case WM_CTLCOLORSTATIC, WM_CTLCOLORBTN:
		t := a.theme
		fg := t.Text
		switch b.roles[l] {
		case roleHint:
			fg = t.Muted
		}
		pSetBkColor.Call(w, uintptr(t.Bg))
		pSetTextColor.Call(w, uintptr(fg))
		return t.bgBrush, true
	case WM_CTLCOLOREDIT, WM_CTLCOLORLISTBOX:
		pSetBkColor.Call(w, uintptr(a.theme.Input))
		pSetTextColor.Call(w, uintptr(a.theme.Text))
		return a.theme.inputBrush, true
	case WM_CLOSE:
		b.close()
		return 0, true
	case WM_DESTROY:
		delete(handlers, h)
		return 0, true
	}
	return 0, false
}

func (b *Builder) close() {
	pKillTimer.Call(b.h, timerFetch)
	for i, lv := range b.a.lists {
		if lv == b.filters {
			b.a.lists = append(b.a.lists[:i], b.a.lists[i+1:]...)
			break
		}
	}
	enableWin(b.a.hwnd, true)
	pDestroyWindow.Call(b.h)
	activeBuilder = nil
	pSetForegroundWindow.Call(b.a.hwnd)
}

func (b *Builder) num(h uintptr) float64 {
	v, _ := strconv.Atoi(strings.TrimSpace(getText(h)))
	return float64(v)
}

func (b *Builder) save() {
	u := b.q.URL()
	name := strings.TrimSpace(getText(b.name))
	if name == "" {
		var fs []Filter
		if b.info != nil {
			fs = b.info.Filters
		}
		name = b.q.Describe(fs)
		if !b.sweep && name == b.q.Market.Name && len(b.q.Values) == 0 {
			if msgBox(b.h, "This search has no filters or keywords, so it will watch everything in "+b.q.Market.Name+". Save it anyway?", "Save search", MB_YESNO|MB_ICONQUESTION) != IDYES {
				return
			}
		}
	}
	st := b.a.st
	if b.sweep {
		hour := cbSel(b.hourBox) - 1
		st.mu.Lock()
		sw := st.findSweep(b.id)
		isNew := sw == nil
		if isNew {
			sw = &Sweep{ID: "w" + newID()[1:], Created: time.Now()}
			st.Sweeps = append(st.Sweeps, sw)
		}
		if sw.URL != u && !isNew {
			sw.LastError = ""
		}
		sw.Name, sw.URL, sw.Hour = name, u, hour
		st.Save()
		st.mu.Unlock()
		if isNew {
			st.logf("Added sweep \"%s\"", name)
		} else {
			st.logf("Changed sweep \"%s\"", name)
		}
		id := sw.ID
		b.close()
		a := b.a
		a.refreshStats()
		for i, sid := range a.statIDs {
			if sid == "sweep:"+id {
				sendMsg(a.statSearch, CB_SETCURSEL, uintptr(i+1), 0)
			}
		}
		a.refreshStats()
		return
	}
	st.mu.Lock()
	s := st.findSearch(b.id)
	isNew := s == nil
	if isNew {
		s = &Search{ID: newID(), Created: time.Now()}
		st.Searches = append(st.Searches, s)
	}
	if s.URL != u {
		s.LastRun, s.LastError = time.Time{}, ""
	}
	s.Name, s.URL = name, u
	s.BelowPct, s.MinPrice, s.MaxPrice = b.num(b.below), b.num(b.min), b.num(b.max)
	if getText(b.below) == "" {
		s.BelowPct = 0
	}
	s.Enabled = isChecked(b.enabled)
	st.Save()
	st.mu.Unlock()
	if isNew {
		st.logf("Added search \"%s\"", name)
	} else {
		st.logf("Changed search \"%s\"", name)
	}
	b.a.eng.CheckNow()
	b.close()
	b.a.refresh()
}
