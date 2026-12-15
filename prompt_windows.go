//go:build windows

package main

// A small box asking for a few numbers (e.g. a chart's min and max).

import (
	"strconv"
	"strings"
	"unsafe"
)

type numPrompt struct {
	fields  []askField
	onPick  func()
	a       *App
	h       uintptr
	edits   []uintptr
	ok      bool
	done    bool
	created []uintptr
}

func (np *numPrompt) proc(h uintptr, msg uint32, w, l uintptr) (uintptr, bool) {
	switch msg {
	case WM_COMMAND:
		if id := uint16(w & 0xffff); id >= 10 && uint16(w>>16) == CBN_SELCHANGE && np.onPick != nil {
			np.onPick()
			return 0, true
		}
		switch uint16(w & 0xffff) {
		case 1: // OK / Enter
			np.ok, np.done = true, true
			return 0, true
		case 2: // Cancel / Esc
			np.done = true
			return 0, true
		}
	case WM_CLOSE:
		np.done = true
		return 0, true
	case WM_MEASUREITEM:
		mi := (*MEASUREITEMSTRUCT)(unsafe.Pointer(l))
		if mi.CtlType == ODT_COMBOBOX {
			mi.ItemHeight = uint32(np.a.fontPx() + np.a.px(8))
			return 1, true
		}
	case WM_DRAWITEM:
		if ownerDraw((*DRAWITEMSTRUCT)(unsafe.Pointer(l)), np.a.theme, np.a.font, np.a.scale) {
			return 1, true
		}
	case WM_ERASEBKGND:
		var r RECT
		pGetClientRect.Call(h, uintptr(unsafe.Pointer(&r)))
		fillRect(w, r, np.a.theme.Bg)
		return 1, true
	case WM_CTLCOLORSTATIC, WM_CTLCOLORBTN:
		t := np.a.theme
		pSetTextColor.Call(w, uintptr(t.Text))
		pSetBkColor.Call(w, uintptr(t.Bg))
		return t.bgBrush, true
	case WM_CTLCOLOREDIT:
		t := np.a.theme
		pSetTextColor.Call(w, uintptr(t.Text))
		pSetBkColor.Call(w, uintptr(t.Input))
		return t.inputBrush, true
	}
	return 0, false
}

// askNumbers shows a small modal box with one number field per label.
// Empty fields give 0. Returns false when cancelled.
func (a *App) askNumbers(owner uintptr, title, note string, labels []string, vals []float64) ([]float64, bool) {
	init := make([]string, len(vals))
	for i, v := range vals {
		if v != 0 {
			init[i] = strconv.FormatFloat(v, 'f', -1, 64)
		}
	}
	texts, ok := a.askStrings(owner, title, note, labels, init)
	out := make([]float64, len(texts))
	for i, t := range texts {
		out[i], _ = parseAmount(t)
	}
	return out, ok
}

// parseAmount reads "250k", "250 000", "1,5" or "300 000 kr".
func parseAmount(t string) (float64, bool) {
	s := strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(t), " ", ""), ",", ".")
	low := strings.ToLower(s)
	for _, unit := range []string{"kr", "km", "kg", "hk", "hp", "ft"} {
		low = strings.TrimSuffix(low, unit)
	}
	mult := 1.0
	if strings.HasSuffix(low, "k") {
		mult, low = 1000, strings.TrimSuffix(low, "k") // "250k" = 250 000
	}
	f, err := strconv.ParseFloat(low, 64)
	return f * mult, err == nil
}

// askStrings shows a small modal box with one text field per label.
func (a *App) askStrings(owner uintptr, title, note string, labels []string, vals []string) ([]string, bool) {
	fields := make([]askField, len(labels))
	for i, l := range labels {
		fields[i] = askField{Label: l, Value: vals[i]}
	}
	return a.askFields(owner, title, note, fields, nil)
}

// askField is a text field, or a drop-down list when Options are given (its
// Value and answer are then the chosen option's number, as text).
type askField struct {
	Label   string
	Value   string
	Options []string
}

// askFields shows a small modal box with the fields. onPick, if set, is told
// when a list changes and may give a new note (the fields' current answers).
func (a *App) askFields(owner uintptr, title, note string, fields []askField, onPick func(vals []string) string) ([]string, bool) {
	np := &numPrompt{a: a}
	px := a.px
	w, rowH := px(360), px(34)
	noteH := px(40)
	if onPick != nil {
		w, noteH = px(480), px(64)
	}
	h := px(40) + noteH + len(fields)*rowH + px(60)
	var r RECT
	pGetWindowRect.Call(owner, uintptr(unsafe.Pointer(&r)))
	x, y := int(r.Left+r.Right)/2-w/2, int(r.Top+r.Bottom)/2-h/2
	creating = np
	hw, _, _ := pCreateWindowExW.Call(WS_EX_DLGMODALFRAME, uintptr(unsafe.Pointer(u16(dlgClass))), uintptr(unsafe.Pointer(u16(title))),
		WS_POPUP|WS_CAPTION|WS_SYSMENU, uintptr(x), uintptr(y), uintptr(w), uintptr(h), owner, 0, hInstance, 0)
	creating = nil
	if hw == 0 {
		return nil, false
	}
	np.h = hw
	setTitleBarDark(hw, a.theme.Dark)
	child := func(class, text string, style uint32, ex uint32, id uint16, cx, cy, cw, ch int) uintptr {
		c := createChild(hw, class, text, WS_VISIBLE|style, ex, id, a.font)
		moveWin(c, cx, cy, cw, ch)
		return c
	}
	noteC := child("STATIC", note, SS_LEFT, 0, 0, px(16), px(12), w-px(40), noteH)
	ew := w - px(180)
	for i, f := range fields {
		yy := px(16) + noteH + i*rowH
		child("STATIC", f.Label, SS_LEFT, 0, 0, px(16), yy+px(4), px(120), px(22))
		var e uintptr
		if len(f.Options) > 0 {
			e = child("COMBOBOX", "", WS_TABSTOP|CBS_DROPDOWNLIST|CBS_OWNERDRAWFIXED|CBS_HASSTRINGS|WS_VSCROLL, 0, uint16(10+i), px(140), yy, ew, px(400))
			for _, o := range f.Options {
				sendMsg(e, CB_ADDSTRING, 0, uintptr(unsafe.Pointer(u16(o))))
			}
			sel, _ := strconv.Atoi(f.Value)
			sendMsg(e, CB_SETCURSEL, uintptr(sel), 0)
			themeControl(e, kCombo, a.theme)
		} else {
			e = child("EDIT", f.Value, WS_TABSTOP|ES_AUTOHSCROLL, WS_EX_CLIENTEDGE, 0, px(140), yy, ew, px(26))
			themeControl(e, kEdit, a.theme)
		}
		np.edits = append(np.edits, e)
	}
	np.fields = fields
	if onPick != nil {
		np.onPick = func() { setText(noteC, onPick(np.values())) }
	}
	by := px(16) + noteH + len(fields)*rowH + px(8)
	okB := child("BUTTON", "OK", WS_TABSTOP|BS_DEFPUSHBUTTON, 0, 1, w-px(220), by, px(90), px(30))
	cB := child("BUTTON", "Cancel", WS_TABSTOP|BS_PUSHBUTTON, 0, 2, w-px(120), by, px(90), px(30))
	themeControl(okB, kButton, a.theme)
	themeControl(cB, kButton, a.theme)
	registerButton(okB, BS_DEFPUSHBUTTON, a.theme)
	registerButton(cB, BS_PUSHBUTTON, a.theme)
	pEnableWindow.Call(owner, 0)
	showWin(hw, SW_SHOWNORMAL)
	if len(np.edits) > 0 {
		pSetFocus.Call(np.edits[0])
	}
	var m MSG
	for !np.done {
		rr, _, _ := pGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(rr) <= 0 {
			break
		}
		if rr, _, _ := pIsDialogMessageW.Call(hw, uintptr(unsafe.Pointer(&m))); rr != 0 {
			continue
		}
		pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		pDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	out := np.values()
	pEnableWindow.Call(owner, 1)
	pDestroyWindow.Call(hw)
	delete(handlers, hw)
	pSetForegroundWindow.Call(owner)
	return out, np.ok
}

// values reads the fields: text, or the chosen option's number.
func (np *numPrompt) values() []string {
	out := make([]string, len(np.edits))
	for i, e := range np.edits {
		if i < len(np.fields) && len(np.fields[i].Options) > 0 {
			out[i] = strconv.Itoa(cbSel(e))
		} else {
			out[i] = getText(e)
		}
	}
	return out
}
