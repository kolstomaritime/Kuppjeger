//go:build windows

package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unsafe"
)

var activeDialog *SearchDialog

// SearchDialog adds or edits a search.
type SearchDialog struct {
	a       *App
	h       uintptr
	id      string
	cmds    map[uint16]func()
	nextID  uint16
	hints   map[uintptr]bool
	name    uintptr
	url     uintptr
	market  uintptr
	kw      uintptr
	below   uintptr
	min     uintptr
	max     uintptr
	enabled uintptr
	result  uintptr
	testBtn uintptr
	testing bool
}

func (a *App) editSearch(id string) {
	if activeDialog != nil {
		pSetForegroundWindow.Call(activeDialog.h)
		return
	}
	a.st.mu.Lock()
	var s Search
	if cur := a.st.findSearch(id); cur != nil {
		s = *cur
	} else {
		id = ""
		s = Search{Enabled: true}
	}
	defBelow := a.st.Config.BelowPct
	a.st.mu.Unlock()

	d := &SearchDialog{a: a, id: id, cmds: map[uint16]func(){}, nextID: 100, hints: map[uintptr]bool{}}
	activeDialog = d
	title := "Add a search"
	if id != "" {
		title = "Edit search"
	}
	W, H := a.px(640), a.px(560)
	r := RECT{}
	pGetWindowRect.Call(a.hwnd, uintptr(unsafe.Pointer(&r)))
	x := int(r.Left) + (int(r.Right-r.Left)-W)/2
	y := int(r.Top) + a.px(60)
	creating = d
	pCreateWindowExW.Call(WS_EX_DLGMODALFRAME|WS_EX_CONTROLPARENT, uintptr(unsafe.Pointer(u16(dlgClass))), uintptr(unsafe.Pointer(u16(title))),
		WS_POPUP|WS_CAPTION|WS_SYSMENU|WS_CLIPCHILDREN, uintptr(x), uintptr(y), uintptr(W), uintptr(H), a.hwnd, 0, hInstance, 0)
	creating = nil

	px := a.px
	L := px(20)
	cw := int(clientRect(d.h).Right) - 2*L
	yy := px(16)
	label := func(t string, x, y, w int, hint bool) uintptr {
		h := d.ctl("STATIC", t, SS_LEFT, 0)
		moveWin(h, x, y, w, px(20))
		if hint {
			d.hints[h] = true
		}
		return h
	}
	edit := func(x, y, w int, style uint32, cue string) uintptr {
		h := d.ctl("EDIT", "", WS_TABSTOP|ES_AUTOHSCROLL|style, WS_EX_CLIENTEDGE)
		moveWin(h, x, y, w, px(24))
		if cue != "" {
			sendMsg(h, EM_SETCUEBANNER, 1, uintptr(unsafe.Pointer(u16(cue))))
		}
		return h
	}
	if id == "" {
		h := label("Easiest: set up the search on finn.no with the filters you want (area, category, year, price…), copy the address from the browser's address bar and paste it below. Or pick a market and type a few words.", L, yy, cw, true)
		moveWin(h, L, yy, cw, px(54))
		yy += px(62)
	}
	label("Name", L, yy, cw, false)
	d.name = edit(L, yy+px(20), cw, 0, "e.g. Outboard 15–30 hp")
	setText(d.name, s.Name)
	yy += px(56)
	label("FINN search address", L, yy, cw, false)
	d.url = edit(L, yy+px(20), cw, 0, "https://www.finn.no/mobility/search/boat?…")
	setText(d.url, s.URL)
	yy += px(56)
	if id == "" {
		label("…or choose a market", L, yy, px(200), false)
		d.market = d.ctl("COMBOBOX", "", WS_TABSTOP|CBS_DROPDOWNLIST|WS_VSCROLL, 0)
		moveWin(d.market, L, yy+px(20), px(200), px(200))
		for _, m := range []string{"Torget", "Boats", "Cars", "MC"} {
			sendMsg(d.market, CB_ADDSTRING, 0, uintptr(unsafe.Pointer(u16(m))))
		}
		sendMsg(d.market, CB_SETCURSEL, 0, 0)
		label("and type keywords", L+px(216), yy, cw-px(216), false)
		d.kw = edit(L+px(216), yy+px(20), cw-px(216), 0, "e.g. yamaha påhengsmotor")
		yy += px(56)
	}
	third := (cw - px(24)) / 3
	label("Good buy when below typical by (%)", L, yy, third+px(40), false)
	d.below = edit(L, yy+px(20), third, ES_NUMBER, fmt.Sprintf("%.0f (general setting)", defBelow))
	if s.BelowPct > 0 {
		setText(d.below, strconv.Itoa(int(s.BelowPct)))
	}
	label("Min price (kr)", L+third+px(12), yy, third, false)
	d.min = edit(L+third+px(12), yy+px(20), third, ES_NUMBER, "none")
	if s.MinPrice > 0 {
		setText(d.min, strconv.Itoa(int(s.MinPrice)))
	}
	label("Max price (kr)", L+2*(third+px(12)), yy, third, false)
	d.max = edit(L+2*(third+px(12)), yy+px(20), third, ES_NUMBER, "none")
	if s.MaxPrice > 0 {
		setText(d.max, strconv.Itoa(int(s.MaxPrice)))
	}
	yy += px(52)
	h := label("A min price keeps cheap spare parts and accessories from dragging the typical price down.", L, yy, cw, true)
	_ = h
	yy += px(26)
	d.enabled = d.ctl("BUTTON", "Search is on", WS_TABSTOP|BS_AUTOCHECKBOX, 0)
	moveWin(d.enabled, L, yy, px(200), px(22))
	setChecked(d.enabled, s.Enabled)
	yy += px(30)
	d.result = label("", L, yy, cw, true)
	resH := int(clientRect(d.h).Bottom) - yy - px(60)
	moveWin(d.result, L, yy, cw, resH)

	by := int(clientRect(d.h).Bottom) - px(46)
	bw := px(110)
	save := d.ctl("BUTTON", "Save", WS_TABSTOP|BS_DEFPUSHBUTTON, 0)
	d.cmds[d.idOf(save)] = d.save
	moveWin(save, L, by, bw, px(30))
	d.testBtn = d.ctl("BUTTON", "Test search", WS_TABSTOP, 0)
	d.cmds[d.idOf(d.testBtn)] = d.test
	moveWin(d.testBtn, L+bw+px(10), by, bw, px(30))
	cancel := d.ctl("BUTTON", "Cancel", WS_TABSTOP, 0)
	d.cmds[d.idOf(cancel)] = d.close
	moveWin(cancel, L+cw-bw, by, bw, px(30))

	enableWin(a.hwnd, false)
	showWin(d.h, SW_SHOW)
	pSetFocus.Call(d.name)
	if id == "" {
		pSetFocus.Call(d.url)
	}
}

func (d *SearchDialog) ctl(class, text string, style, ex uint32) uintptr {
	d.nextID++
	h, _, _ := pCreateWindowExW.Call(uintptr(ex), uintptr(unsafe.Pointer(u16(class))), uintptr(unsafe.Pointer(u16(text))),
		uintptr(WS_CHILD|WS_VISIBLE|style), 0, 0, 10, 10, d.h, uintptr(d.nextID), hInstance, 0)
	sendMsg(h, WM_SETFONT, d.a.font, 1)
	return h
}

func (d *SearchDialog) idOf(h uintptr) uint16 {
	r, _, _ := user32.NewProc("GetDlgCtrlID").Call(h)
	return uint16(r)
}

func (d *SearchDialog) proc(h uintptr, msg uint32, w, l uintptr) (uintptr, bool) {
	switch msg {
	case WM_COMMAND:
		id := uint16(w & 0xffff)
		if fn := d.cmds[id]; fn != nil && uint16(w>>16) == BN_CLICKED {
			fn()
			return 0, true
		}
		if id == IDOK { // Enter
			d.save()
			return 0, true
		}
		if id == 2 { // Esc
			d.close()
			return 0, true
		}
	case WM_CTLCOLORSTATIC, WM_CTLCOLORBTN:
		pSetBkColor.Call(w, uintptr(rgb(255, 255, 255)))
		if d.hints[l] {
			pSetTextColor.Call(w, uintptr(rgb(96, 104, 114)))
		}
		return d.a.whiteBr, true
	case WM_CLOSE:
		d.close()
		return 0, true
	case WM_DESTROY:
		delete(handlers, h)
		return 0, true
	}
	return 0, false
}

func (d *SearchDialog) close() {
	enableWin(d.a.hwnd, true)
	pDestroyWindow.Call(d.h)
	activeDialog = nil
	pSetForegroundWindow.Call(d.a.hwnd)
}

func (d *SearchDialog) num(h uintptr) float64 {
	v, _ := strconv.Atoi(strings.TrimSpace(getText(h)))
	return float64(v)
}

// address works out the search URL from the form.
func (d *SearchDialog) address() (string, error) {
	raw := strings.TrimSpace(getText(d.url))
	if raw == "" && d.kw != 0 {
		kw := strings.TrimSpace(getText(d.kw))
		if kw == "" {
			return "", fmt.Errorf("Paste a FINN search address, or choose a market and type some keywords.")
		}
		m := []string{"torget", "boat", "car", "mc"}[int(sendMsg(d.market, CB_GETCURSEL, 0, 0))&3]
		raw = QuickURL(m, kw)
	}
	if raw == "" {
		return "", fmt.Errorf("Paste a FINN search address.")
	}
	return NormalizeSearchURL(raw)
}

func (d *SearchDialog) test() {
	if d.testing {
		return
	}
	u, err := d.address()
	if err != nil {
		setText(d.result, err.Error())
		return
	}
	d.testing = true
	enableWin(d.testBtn, false)
	setText(d.result, "Reading FINN…")
	go func() {
		res, err := RunSearch(u, 1, 0)
		var msg string
		if err != nil {
			msg = "Could not read this search: " + err.Error()
		} else {
			var prices []float64
			var sample []string
			for _, doc := range res.Docs {
				if comparable(doc) {
					prices = append(prices, doc.Price)
				}
				if len(sample) < 4 {
					sample = append(sample, "•  "+doc.Heading+"  –  "+krs(doc.Price)+"  –  "+doc.Location)
				}
			}
			msg = fmt.Sprintf("Works! %d listings found on FINN (%d on the first page), median price %s.\r\n%s",
				res.TotalCount, len(res.Docs), krs(median(prices)), strings.Join(sample, "\r\n"))
			if res.TotalCount == 0 {
				msg = "The search works, but FINN has no listings for it right now. Kuppjeger will keep watching."
			}
		}
		postResult(d.a.hwnd, func() {
			d.testing = false
			if activeDialog == d {
				enableWin(d.testBtn, true)
				setText(d.result, msg)
			}
		})
	}()
}

func (d *SearchDialog) save() {
	u, err := d.address()
	if err != nil {
		setText(d.result, err.Error())
		return
	}
	name := strings.TrimSpace(getText(d.name))
	if name == "" && d.kw != 0 {
		name = strings.TrimSpace(getText(d.kw))
	}
	if name == "" {
		name = "Search " + time.Now().Format("02.01 15:04")
	}
	st := d.a.st
	st.mu.Lock()
	s := st.findSearch(d.id)
	isNew := s == nil
	if isNew {
		s = &Search{ID: newID(), Created: time.Now()}
		st.Searches = append(st.Searches, s)
	}
	if s.URL != u {
		s.LastRun, s.LastError = time.Time{}, ""
	}
	s.Name, s.URL = name, u
	s.BelowPct, s.MinPrice, s.MaxPrice = d.num(d.below), d.num(d.min), d.num(d.max)
	s.Enabled = isChecked(d.enabled)
	st.Save()
	st.mu.Unlock()
	if isNew {
		st.logf("Added search \"%s\"", name)
		d.a.eng.CheckNow()
	}
	d.close()
	d.a.refresh()
}
