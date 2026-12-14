//go:build windows

package main

// A small box asking for a few numbers (e.g. a chart's min and max).

import (
	"strconv"
	"strings"
	"unsafe"
)

type numPrompt struct {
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
		s := strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(t), " ", ""), ",", ".")
		low := strings.ToLower(s)
		mult := 1.0
		if strings.HasSuffix(low, "k") {
			mult, low = 1000, strings.TrimSuffix(low, "k") // "250k" = 250 000
		}
		f, _ := strconv.ParseFloat(strings.TrimSuffix(low, "kr"), 64)
		out[i] = f * mult
	}
	return out, ok
}

// askStrings shows a small modal box with one text field per label.
func (a *App) askStrings(owner uintptr, title, note string, labels []string, vals []string) ([]string, bool) {
	np := &numPrompt{a: a}
	px := a.px
	w, rowH := px(360), px(34)
	h := px(80) + len(labels)*rowH + px(60)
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
	child("STATIC", note, SS_LEFT, 0, 0, px(16), px(12), w-px(40), px(40))
	for i, l := range labels {
		yy := px(56) + i*rowH
		child("STATIC", l, SS_LEFT, 0, 0, px(16), yy+px(4), px(120), px(22))
		e := child("EDIT", vals[i], WS_TABSTOP|ES_AUTOHSCROLL, WS_EX_CLIENTEDGE, 0, px(140), yy, px(180), px(26))
		themeControl(e, kEdit, a.theme)
		np.edits = append(np.edits, e)
	}
	by := px(56) + len(labels)*rowH + px(8)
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
	out := make([]string, len(np.edits))
	for i, e := range np.edits {
		out[i] = getText(e)
	}
	pEnableWindow.Call(owner, 1)
	pDestroyWindow.Call(hw)
	delete(handlers, hw)
	pSetForegroundWindow.Call(owner)
	return out, np.ok
}
