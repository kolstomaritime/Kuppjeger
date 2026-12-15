//go:build windows

package main

// The dashboard window: number tiles and charts placed on a 12-column grid.
// It shows what the Statistics page shows (or a category / saved view it is
// tied to), follows new collections, and is rearranged by dragging.

import (
	"fmt"
	"strings"
	"unsafe"
)

var (
	pSetCapture     = user32.NewProc("SetCapture")
	pReleaseCapture = user32.NewProc("ReleaseCapture")
	pIsZoomed       = user32.NewProc("IsZoomed")
)

const (
	wmLButtonDown = 0x0201
	wmMouseWheel  = 0x020A
	wmKeyDown     = 0x0100
	mfPopup       = 0x10
)

type dashWin struct {
	a      *App
	h      uintptr
	canvas *StatsCanvas
	edit   bool

	// a drag in progress (edit mode)
	drag     int // tile index, -1 = none
	resize   bool
	sx, sy   int32
	orig     DashTile
	preview  []DashTile // the layout while dragging
	colW     float64    // grid cell size in the last paint
	rowH     int
	gridTop  int
	scroll   int
	contentH int
}

// dashboard is the dashboard shown now (from builder.json).
func (a *App) dashboard() Dashboard {
	k := a.b.k
	k.mu.Lock()
	defer k.mu.Unlock()
	if len(k.Set.Dashboards) == 0 {
		k.Set.Dashboards = []Dashboard{defaultDashboard("My dashboard")}
	}
	for _, d := range k.Set.Dashboards {
		if d.Name == k.Set.DashCur {
			return d
		}
	}
	return k.Set.Dashboards[0]
}

// saveDashboard stores d under its name (or as cur, if renamed).
func (a *App) saveDashboard(cur string, d Dashboard) {
	k := a.b.k
	k.mu.Lock()
	found := false
	for i := range k.Set.Dashboards {
		if k.Set.Dashboards[i].Name == cur {
			k.Set.Dashboards[i], found = d, true
		}
	}
	if !found {
		k.Set.Dashboards = append(k.Set.Dashboards, d)
	}
	k.Set.DashCur = d.Name
	k.Save()
	k.mu.Unlock()
	a.dashRepaint()
}

// openDashboard opens the dashboard window, or brings it forward.
func (a *App) openDashboard() {
	if a.dash != nil {
		if ic, _, _ := pIsIconic.Call(a.dash.h); ic != 0 {
			showWin(a.dash.h, 9 /*SW_RESTORE*/)
		}
		pSetForegroundWindow.Call(a.dash.h)
		return
	}
	dw := &dashWin{a: a, drag: -1}
	a.b.k.mu.Lock()
	place := a.b.k.Set.DashPlace
	a.b.k.Set.DashOpen = true
	a.b.k.Save()
	a.b.k.mu.Unlock()
	x, y, w, h := a.px(60), a.px(60), a.px(1280), a.px(820)
	if place[2] > 200 && place[3] > 150 {
		x, y, w, h = place[0], place[1], place[2], place[3]
	}
	creating = dw
	hw, _, _ := pCreateWindowExW.Call(0, uintptr(unsafe.Pointer(u16(chartWinClass))), uintptr(unsafe.Pointer(u16("Markedsloggen – Dashboard"))),
		WS_OVERLAPPEDWINDOW, uintptr(x), uintptr(y), uintptr(w), uintptr(h), 0, 0, hInstance, 0)
	creating = nil
	if hw == 0 {
		return
	}
	dw.h = hw
	setTitleBarDark(hw, a.theme.Dark)
	cv := &StatsCanvas{a: a, dash: dw}
	creating = cv
	ch, _, _ := pCreateWindowExW.Call(0, uintptr(unsafe.Pointer(u16(canvasClass))), 0, WS_CHILD|WS_VISIBLE, 0, 0, 10, 10, hw, 0, hInstance, 0)
	creating = nil
	cv.h = ch
	dw.canvas = cv
	a.dash = dw
	if place[4] == 1 {
		showWin(hw, 3 /*SW_SHOWMAXIMIZED*/)
	} else {
		showWin(hw, SW_SHOWNORMAL)
	}
	dw.layout()
	if d := a.dashboard(); d.Shows != "" {
		a.dashShow(d.Shows)
	}
	a.svKey = ""
	a.refreshBuilderStats(true)
}

func (dw *dashWin) layout() {
	r := clientRect(dw.h)
	m := dw.a.px(12)
	moveWin(dw.canvas.h, m, m, int(r.Right)-2*m, int(r.Bottom)-2*m)
	pInvalidateRect.Call(dw.canvas.h, 0, 0)
}

func (dw *dashWin) savePlace() {
	var r RECT
	pGetWindowRect.Call(dw.h, uintptr(unsafe.Pointer(&r)))
	z, _, _ := pIsZoomed.Call(dw.h)
	ic, _, _ := pIsIconic.Call(dw.h)
	if ic != 0 {
		return
	}
	k := dw.a.b.k
	k.mu.Lock()
	if z != 0 {
		k.Set.DashPlace[4] = 1
	} else {
		k.Set.DashPlace = [5]int{int(r.Left), int(r.Top), int(r.Right - r.Left), int(r.Bottom - r.Top), 0}
	}
	k.mu.Unlock()
}

func (dw *dashWin) proc(h uintptr, msg uint32, w, l uintptr) (uintptr, bool) {
	switch msg {
	case WM_SIZE:
		if dw.canvas != nil {
			dw.layout()
		}
		return 0, true
	case WM_ERASEBKGND:
		var r RECT
		pGetClientRect.Call(h, uintptr(unsafe.Pointer(&r)))
		fillRect(w, r, dw.a.theme.Bg)
		return 1, true
	case WM_CLOSE: // closed by the user: don't open it at the next start
		dw.savePlace()
		k := dw.a.b.k
		k.mu.Lock()
		k.Set.DashOpen = false
		k.Save()
		k.mu.Unlock()
		pDestroyWindow.Call(h)
		return 0, true
	case WM_DESTROY:
		dw.savePlace()
		dw.a.b.k.mu.Lock()
		dw.a.b.k.Save()
		dw.a.b.k.mu.Unlock()
		if dw.a.dash == dw {
			dw.a.dash = nil
		}
		delete(handlers, h)
		return 0, true
	}
	return 0, false
}

// dashFollow gives the dashboard what the Statistics page shows now.
func (a *App) dashFollow() {
	dw := a.dash
	if dw == nil || a.canvas == nil {
		return
	}
	c, s := dw.canvas, a.canvas
	c.series, c.title, c.chips = s.series, s.title, s.chips
	c.getForm, c.setForm, c.getScale, c.setScale = s.getForm, s.setForm, s.getScale, s.setScale
	c.onOpen, c.onFilter = s.onOpen, s.onFilter
	pInvalidateRect.Call(c.h, 0, 0)
}

func (a *App) dashRepaint() {
	if a.dash != nil {
		pInvalidateRect.Call(a.dash.canvas.h, 0, 0)
	}
}

// dashShow points the Statistics page (and so the dashboard) at a category
// ("shard:<id>") or a saved view ("view:<name>").
func (a *App) dashShow(shows string) {
	b := a.b
	if name, ok := strings.CutPrefix(shows, "view:"); ok {
		b.k.mu.Lock()
		idx := -1
		for i, v := range b.k.Set.Views {
			if v.Name == name {
				idx = i
			}
		}
		b.k.mu.Unlock()
		if idx >= 0 {
			sendMsg(b.sc.views, CB_SETCURSEL, uintptr(idx+1), 0)
			a.applySavedView()
		}
		return
	}
	if len(b.statKeys) == 0 {
		a.refreshBuilderStats(false) // fills the category list
	}
	for j, k := range b.statKeys {
		if k == shows {
			sendMsg(a.statSearch, CB_SETCURSEL, uintptr(j), 0)
			sendMsg(a.statMake, CB_SETCURSEL, 0, 0)
			sendMsg(a.statModel, CB_SETCURSEL, 0, 0)
			b.compare, b.seriesKey = nil, ""
			a.svKey = ""
			a.refreshBuilderStats(true)
		}
	}
}

// ---------------------------------------------------------------- painting

func (c *StatsCanvas) paintDash(hdc uintptr, W, H int) {
	a, t, px := c.a, c.a.theme, c.a.px
	dw := c.dash
	fillRect(hdc, RECT{0, 0, int32(W), int32(H)}, t.Bg)
	pSetBkMode.Call(hdc, TRANSPARENT)
	p := newPainter(hdc)
	d := &drawCtx{a: a, t: t, hdc: hdc, p: p}
	c.hits, c.cards = nil, nil
	defer func() { c.hovers = d.hovers }()
	db := a.dashboard()

	// header: [name ▾]  Shows: [what ▾]  …  [+ Add tile] [Edit layout]
	hh := px(30)
	x := 0
	button := func(label string, bold bool, fill uint32, fn func(r RECT)) int {
		f := a.font
		if bold {
			f = a.bold
		}
		w := a.textW(label, f) + px(20)
		r := RECT{int32(x), 0, int32(x + w), int32(hh)}
		fillRect(hdc, r, fill)
		d.text(label, x, 0, w, hh, t.Text, f, DT_SINGLELINE|DT_VCENTER|DT_CENTER)
		c.hits = append(c.hits, hitArea{r, func() { fn(r) }})
		x += w + px(8)
		return w
	}
	btnFill := mix(t.Panel, t.Line, 0.5)
	button(db.Name+"  ▾", true, btnFill, func(r RECT) { c.dashMenu(r) })
	x += px(8)
	d.text("Shows:", x, 0, px(56), hh, t.Muted, a.font, DT_SINGLELINE|DT_VCENTER)
	x += px(58)
	shows := "Pick a category"
	if len(c.series) > 0 {
		var labels []string
		for _, s := range c.series {
			labels = append(labels, s.Label)
		}
		shows = c.title
		if len(c.series) > 1 || labels[0] != "All" && labels[0] != c.title {
			shows += " – " + strings.Join(labels, " vs ")
		}
	}
	if v, ok := strings.CutPrefix(db.Shows, "view:"); ok {
		shows = v + " (saved view)"
	}
	button(shows+"  ▾", false, btnFill, func(r RECT) { c.showsMenu(r) })
	// right side
	editLabel := "Edit layout"
	editFill := btnFill
	if dw.edit {
		editLabel, editFill = "Done", mix(t.Panel, t.Accent, 0.45)
	}
	ew := a.textW(editLabel, a.font) + px(20)
	aw := a.textW("+ Add tile", a.font) + px(20)
	x = max(x, W-ew-aw-px(8))
	button("+ Add tile", false, btnFill, func(r RECT) { c.addTileMenu(r) })
	button(editLabel, false, editFill, func(RECT) {
		dw.edit = !dw.edit
		pInvalidateRect.Call(c.h, 0, 0)
	})
	top := hh + px(8)
	if dw.edit {
		d.text("Drag a tile to move it · drag its lower right corner to change its size · ✕ removes it", 0, top, W, px(20), t.Accent, a.font, DT_SINGLELINE)
		top += px(24)
	}
	if len(c.series) == 0 {
		d.text("Choose what the dashboard shows with “Shows ▾” above – a collected category such as Car or MC, or a saved view.", 0, top+px(20), W, px(40), t.Muted, a.font, DT_WORDBREAK)
		p.close()
		for _, f := range d.texts {
			f()
		}
		return
	}

	// grid
	tiles := db.Tiles
	if dw.drag >= 0 && dw.preview != nil {
		tiles = dw.preview
	}
	gap := px(10)
	rows := max(dashBottom(tiles), 10)
	if dw.edit {
		rows = max(rows, dashBottom(tiles)+2) // room to drop below
	}
	availH := H - top
	rowH := max(px(34), (availH+gap)/rows)
	colW := float64(W+gap) / dashCols
	dw.colW, dw.rowH, dw.gridTop = colW, rowH, top
	dw.contentH = rows * rowH
	dw.scroll = max(0, min(dw.scroll, dw.contentH-availH))
	oy := top - dw.scroll
	rectOf := func(tl DashTile) (int, int, int, int) {
		return int(float64(tl.X) * colW), oy + tl.Y*rowH, int(float64(tl.W)*colW) - gap, tl.H*rowH - gap
	}
	if dw.edit { // the grid cells, faintly
		for r := 0; r < rows; r++ {
			for col := 0; col < dashCols; col++ {
				x, y := int(float64(col)*colW), oy+r*rowH
				fillRect(hdc, RECT{int32(x), int32(y), int32(x + int(colW) - gap), int32(y + rowH - gap)}, mix(t.Bg, t.Line, 0.35))
			}
		}
	}
	nums := map[string]numTile{}
	for _, n := range c.numberTiles(true) {
		nums[n.id] = n
	}
	charts := map[string]marketChart{}
	for _, mc := range chartList() {
		charts[mc.ID] = mc
	}
	for i, tl := range tiles {
		x, y, w, h := rectOf(tl)
		if y+h < top || y > H {
			continue
		}
		if n, ok := nums[tl.ID]; ok {
			c.drawNumTile(d, n, x, y, w, h)
		} else if mc, ok := charts[tl.ID]; ok {
			ds := c.chartDataset(mc)
			c.drawChartCard(d, tl.ID, &ds, x, y, w, h)
		} else { // a statistic that was deleted
			fillRect(hdc, RECT{int32(x), int32(y), int32(x + w), int32(y + h)}, t.Panel)
			d.text("This chart no longer exists – remove it in Edit layout.", x+px(14), y+px(10), w-px(20), h-px(20), t.Muted, a.font, DT_WORDBREAK)
		}
		if dw.edit {
			col := t.Line
			if i == dw.drag {
				col = t.Accent
			}
			for _, r := range []RECT{{int32(x), int32(y), int32(x + w), int32(y + 2)}, {int32(x), int32(y + h - 2), int32(x + w), int32(y + h)},
				{int32(x), int32(y), int32(x + 2), int32(y + h)}, {int32(x + w - 2), int32(y), int32(x + w), int32(y + h)}} {
				fillRect(hdc, r, col)
			}
			// ✕ and the resize grip
			xr := RECT{int32(x + w - px(28)), int32(y + px(4)), int32(x + w - px(4)), int32(y + px(28))}
			fillRect(hdc, xr, mix(t.Panel, t.Line, 0.7))
			d.text("✕", int(xr.Left), int(xr.Top), px(24), px(24), t.Text, a.bold, DT_SINGLELINE|DT_CENTER|DT_VCENTER)
			idx := i
			c.hits = append(c.hits, hitArea{xr, func() { c.removeTile(idx) }})
			gs := px(14)
			for k := 0; k < 3; k++ {
				o := k * px(4)
				fillRect(hdc, RECT{int32(x + w - gs + o), int32(y + h - px(4) - o), int32(x + w - px(3)), int32(y + h - px(3) - o)}, t.Accent)
			}
		}
	}
	p.close()
	for _, f := range d.texts {
		f()
	}
	if !dw.edit {
		c.drawTip(d, W, H)
	}
}

// ---------------------------------------------------------------- editing

// dashMouseDown starts a move or resize in edit mode. True = handled.
func (c *StatsCanvas) dashMouseDown(x, y int32) bool {
	dw := c.dash
	if dw == nil || !dw.edit || c.hitAt(x, y) != nil || dw.colW == 0 {
		return false
	}
	db := c.a.dashboard()
	gap := c.a.px(10)
	for i, tl := range db.Tiles {
		tx := int32(float64(tl.X) * dw.colW)
		ty := int32(dw.gridTop - dw.scroll + tl.Y*dw.rowH)
		tw, th := int32(float64(tl.W)*dw.colW)-int32(gap), int32(tl.H*dw.rowH-gap)
		if x >= tx && x < tx+tw && y >= ty && y < ty+th {
			g := int32(c.a.px(22))
			dw.drag, dw.resize = i, x >= tx+tw-g && y >= ty+th-g
			dw.sx, dw.sy, dw.orig = x, y, tl
			dw.preview = append([]DashTile(nil), db.Tiles...)
			pSetCapture.Call(c.h)
			return true
		}
	}
	return false
}

func (c *StatsCanvas) dashMouseMove(x, y int32) bool {
	dw := c.dash
	if dw == nil || dw.drag < 0 {
		return false
	}
	dx := int(float64(x-dw.sx)/dw.colW + 0.5*sign(float64(x-dw.sx)))
	dy := int(float64(y-dw.sy)/float64(dw.rowH) + 0.5*sign(float64(y-dw.sy)))
	t := dw.orig
	if dw.resize {
		t.W, t.H = t.W+dx, t.H+dy
	} else {
		t.X, t.Y = t.X+dx, t.Y+dy
	}
	db := c.a.dashboard()
	tiles := append([]DashTile(nil), db.Tiles...)
	tiles[dw.drag] = t
	dw.preview = placeTile(tiles, dw.drag)
	pInvalidateRect.Call(c.h, 0, 0)
	return true
}

func (c *StatsCanvas) dashMouseUp() bool {
	dw := c.dash
	if dw == nil || dw.drag < 0 {
		return false
	}
	pReleaseCapture.Call()
	db := c.a.dashboard()
	if dw.preview != nil {
		db.Tiles = dw.preview
	}
	dw.drag, dw.preview = -1, nil
	c.a.saveDashboard(db.Name, db)
	return true
}

func sign(f float64) float64 {
	if f < 0 {
		return -1
	}
	return 1
}

func (c *StatsCanvas) removeTile(i int) {
	db := c.a.dashboard()
	if i < 0 || i >= len(db.Tiles) {
		return
	}
	db.Tiles = append(db.Tiles[:i:i], db.Tiles[i+1:]...)
	c.a.saveDashboard(db.Name, db)
}

// addTile adds a number or chart where there is room.
func (a *App) addTile(id string) {
	db := a.dashboard()
	w, h := tileSize(id)
	x, y := freeSpot(db.Tiles, w, h)
	db.Tiles = append(db.Tiles, DashTile{id, x, y, w, h})
	a.saveDashboard(db.Name, db)
}

// ---------------------------------------------------------------- menus

func popupAt(owner uintptr, m uintptr, r RECT) uintptr {
	pt := POINT{r.Left, r.Bottom}
	pClientToScreen.Call(owner, uintptr(unsafe.Pointer(&pt)))
	cmd, _, _ := pTrackPopupMenu.Call(m, TPM_RIGHTBUTTON|TPM_RETURNCMD, uintptr(pt.X), uintptr(pt.Y), 0, owner, 0)
	return cmd
}

func menuItem(m uintptr, id int, text string, checked bool) {
	flags := uintptr(MF_STRING)
	if checked {
		flags |= MF_CHECKED
	}
	pAppendMenuW.Call(m, flags, uintptr(id), uintptr(unsafe.Pointer(u16(text))))
}

// addTileMenu lists the numbers and charts not on the dashboard yet.
func (c *StatsCanvas) addTileMenu(r RECT) {
	a := c.a
	db := a.dashboard()
	on := map[string]bool{}
	for _, t := range db.Tiles {
		on[t.ID] = true
	}
	m, _, _ := pCreatePopupMenu.Call()
	defer pDestroyMenu.Call(m)
	nums, _, _ := pCreatePopupMenu.Call()
	charts, _, _ := pCreatePopupMenu.Call()
	own, _, _ := pCreatePopupMenu.Call()
	var ids []string
	if len(c.series) > 0 {
		for _, n := range c.numberTiles(true) {
			if !on[n.id] {
				ids = append(ids, n.id)
				menuItem(nums, len(ids), n.label, false)
			}
		}
	}
	nOwn := 0
	for _, mc := range chartList() {
		if on[mc.ID] {
			continue
		}
		ids = append(ids, mc.ID)
		if strings.HasPrefix(mc.ID, "u:") {
			menuItem(own, len(ids), mc.Title, false)
			nOwn++
		} else {
			menuItem(charts, len(ids), mc.Title, false)
		}
	}
	pAppendMenuW.Call(m, mfPopup, nums, uintptr(unsafe.Pointer(u16("Numbers"))))
	pAppendMenuW.Call(m, mfPopup, charts, uintptr(unsafe.Pointer(u16("Charts"))))
	if nOwn > 0 {
		pAppendMenuW.Call(m, mfPopup, own, uintptr(unsafe.Pointer(u16("Your own statistics"))))
	} else {
		pDestroyMenu.Call(own)
	}
	pAppendMenuW.Call(m, MF_SEPARATOR, 0, 0)
	menuItem(m, 900, "New chart (choose X and Y)…", false)
	cmd := int(popupAt(c.h, m, r))
	switch {
	case cmd == 900:
		before := len(userStats)
		a.editUserStat("", a.dash.h)
		if len(userStats) > before {
			a.addTile("u:" + userStats[len(userStats)-1].ID)
		}
	case cmd >= 1 && cmd <= len(ids):
		a.addTile(ids[cmd-1])
	}
}

// dashMenu: switch, make, rename, copy or delete dashboards.
func (c *StatsCanvas) dashMenu(r RECT) {
	a := c.a
	cur := a.dashboard()
	a.b.k.mu.Lock()
	list := append([]Dashboard(nil), a.b.k.Set.Dashboards...)
	a.b.k.mu.Unlock()
	m, _, _ := pCreatePopupMenu.Call()
	defer pDestroyMenu.Call(m)
	for i, d := range list {
		menuItem(m, 1+i, d.Name, d.Name == cur.Name)
	}
	pAppendMenuW.Call(m, MF_SEPARATOR, 0, 0)
	menuItem(m, 900, "New dashboard…", false)
	menuItem(m, 901, "Copy this dashboard…", false)
	menuItem(m, 902, "Rename…", false)
	if len(list) > 1 {
		menuItem(m, 903, "Delete this dashboard", false)
	}
	pAppendMenuW.Call(m, MF_SEPARATOR, 0, 0)
	menuItem(m, 904, "Reset this dashboard to the standard layout", false)
	cmd := int(popupAt(c.h, m, r))
	ask := func(title, def string) (string, bool) {
		v, ok := a.askStrings(a.dash.h, title, "Name of the dashboard", []string{"Name"}, []string{def})
		if !ok || strings.TrimSpace(v[0]) == "" {
			return "", false
		}
		return strings.TrimSpace(v[0]), true
	}
	switch {
	case cmd >= 1 && cmd <= len(list):
		a.b.k.mu.Lock()
		a.b.k.Set.DashCur = list[cmd-1].Name
		a.b.k.Save()
		a.b.k.mu.Unlock()
		if s := list[cmd-1].Shows; s != "" {
			a.dashShow(s)
		}
		a.dashRepaint()
	case cmd == 900:
		if n, ok := ask("New dashboard", uniqueDashName(list, "Dashboard")); ok {
			d := defaultDashboard(uniqueDashName(list, n))
			a.saveDashboard(d.Name, d)
		}
	case cmd == 901:
		if n, ok := ask("Copy dashboard", uniqueDashName(list, cur.Name+" copy")); ok {
			d := cur
			d.Name = uniqueDashName(list, n)
			d.Tiles = append([]DashTile(nil), cur.Tiles...)
			a.saveDashboard(d.Name, d)
		}
	case cmd == 902:
		if n, ok := ask("Rename dashboard", cur.Name); ok && n != cur.Name {
			old := cur.Name
			cur.Name = uniqueDashName(list, n)
			a.saveDashboard(old, cur)
		}
	case cmd == 903:
		if msgBox(a.dash.h, "Delete the dashboard “"+cur.Name+"”?", "Markedsloggen", MB_YESNO|MB_ICONQUESTION) != IDYES {
			return
		}
		a.b.k.mu.Lock()
		var keep []Dashboard
		for _, d := range a.b.k.Set.Dashboards {
			if d.Name != cur.Name {
				keep = append(keep, d)
			}
		}
		a.b.k.Set.Dashboards = keep
		a.b.k.Set.DashCur = keep[0].Name
		a.b.k.Save()
		a.b.k.mu.Unlock()
		a.dashRepaint()
	case cmd == 904:
		d := defaultDashboard(cur.Name)
		d.Shows = cur.Shows
		a.saveDashboard(cur.Name, d)
	}
}

// showsMenu: what the dashboard shows.
func (c *StatsCanvas) showsMenu(r RECT) {
	a := c.a
	cur := a.dashboard()
	m, _, _ := pCreatePopupMenu.Call()
	defer pDestroyMenu.Call(m)
	var keys []string
	add := func(key, label string) {
		keys = append(keys, key)
		menuItem(m, len(keys), label, cur.Shows == key)
	}
	add("", "Whatever the Statistics page shows")
	pAppendMenuW.Call(m, MF_SEPARATOR, 0, 0)
	for _, row := range a.builderRows() {
		if row.Market != "torget" && row.Records > 0 {
			add("shard:"+row.ID, row.Name)
		}
	}
	a.b.k.mu.Lock()
	views := append([]StatView(nil), a.b.k.Set.Views...)
	a.b.k.mu.Unlock()
	if len(views) > 0 {
		pAppendMenuW.Call(m, MF_SEPARATOR, 0, 0)
		for _, v := range views {
			add("view:"+v.Name, "Saved view: "+v.Name)
		}
	}
	pAppendMenuW.Call(m, MF_SEPARATOR, 0, 0)
	menuItem(m, 900, "Open the Statistics page (filters, make, model, compare)", false)
	cmd := int(popupAt(c.h, m, r))
	switch {
	case cmd == 900:
		a.bringToFront()
		a.showPage(bpStats)
	case cmd >= 1 && cmd <= len(keys):
		cur.Shows = keys[cmd-1]
		a.saveDashboard(cur.Name, cur)
		if cur.Shows != "" {
			a.dashShow(cur.Shows)
		}
	}
}

// dashWheel scrolls a dashboard taller than its window.
func (c *StatsCanvas) dashWheel(delta int) {
	dw := c.dash
	dw.scroll -= delta * dw.rowH / 120
	pInvalidateRect.Call(c.h, 0, 0)
}

var _ = fmt.Sprint

// dashCursor: the cursor over the dashboard in edit mode (0 = the usual one).
func (c *StatsCanvas) dashCursor(x, y int32) uintptr {
	dw := c.dash
	if dw == nil || !dw.edit || dw.colW == 0 || c.hitAt(x, y) != nil {
		return 0
	}
	if dw.drag >= 0 {
		if dw.resize {
			return 32642 // IDC_SIZENWSE
		}
		return 32646 // IDC_SIZEALL
	}
	gap := c.a.px(10)
	for _, tl := range c.a.dashboard().Tiles {
		tx := int32(float64(tl.X) * dw.colW)
		ty := int32(dw.gridTop - dw.scroll + tl.Y*dw.rowH)
		tw, th := int32(float64(tl.W)*dw.colW)-int32(gap), int32(tl.H*dw.rowH-gap)
		if x >= tx && x < tx+tw && y >= ty && y < ty+th {
			g := int32(c.a.px(22))
			if x >= tx+tw-g && y >= ty+th-g {
				return 32642
			}
			return 32646
		}
	}
	return 0
}
