//go:build windows

package main

import (
	"strings"
	"syscall"
	"unsafe"
)

// Kuppjeger draws buttons, dropdown boxes and list headers itself, so that
// every bit of text follows the theme (white/light in dark mode).

const (
	BM_SETSTYLE        = 0x00F4
	WM_MEASUREITEM     = 0x002C
	CBS_OWNERDRAWFIXED = 0x0010
	CBS_HASSTRINGS     = 0x0200
	CB_GETLBTEXT       = 0x0148
	CB_GETLBTEXTLEN    = 0x0149
	CB_SETITEMHEIGHT   = 0x0153
	ODT_COMBOBOX       = 3
	ODT_BUTTON         = 4
	ODS_DISABLED       = 0x4
	ODS_COMBOBOXEDIT   = 0x1000
	WM_GETFONT         = 0x0031
)

type MEASUREITEMSTRUCT struct {
	CtlType    uint32
	CtlID      uint32
	ItemID     uint32
	ItemWidth  uint32
	ItemHeight uint32
	ItemData   uintptr
}

type NMCUSTOMDRAW struct {
	Hdr       NMHDR
	DrawStage uint32
	Hdc       uintptr
	Rc        RECT
	ItemSpec  uintptr
	ItemState uint32
	LParam    uintptr
}

var (
	curTheme           *Theme
	pSetWindowSubclass = comctl32.NewProc("SetWindowSubclass")
	pDefSubclassProc   = comctl32.NewProc("DefSubclassProc")
	listSubclassProc   = syscall.NewCallback(listSubclass)
	buttonStyles       = map[uintptr]uint32{} // original push-button style
)

// listSubclass colours the column header text of list views.
func listSubclass(h uintptr, msg uint32, w, l, id, ref uintptr) (ret uintptr) {
	defer func() {
		if r := recover(); r != nil {
			reportPanic("list header drawing", r)
			ret, _, _ = pDefSubclassProc.Call(h, uintptr(msg), w, l)
		}
	}()
	if msg == WM_NOTIFY && curTheme != nil && curTheme.Dark {
		hdr := (*NMHDR)(unsafe.Pointer(l))
		if hdr.Code == NM_CUSTOMDRAW && hdr.HwndFrom == sendMsg(h, LVM_GETHEADER, 0, 0) {
			cd := (*NMCUSTOMDRAW)(unsafe.Pointer(l))
			switch cd.DrawStage {
			case CDDS_PREPAINT:
				return CDRF_NOTIFYITEMDRAW
			case CDDS_ITEMPREPAINT:
				pSetTextColor.Call(cd.Hdc, uintptr(curTheme.Text))
				return CDRF_DODEFAULT
			}
		}
	}
	r, _, _ := pDefSubclassProc.Call(h, uintptr(msg), w, l)
	return r
}

func subclassList(h uintptr) {
	pSetWindowSubclass.Call(h, listSubclassProc, 1, 0)
}

// styleButton switches a push button between native (light) and self-drawn (dark).
func styleButton(h uintptr, t *Theme) {
	base, ok := buttonStyles[h]
	if !ok {
		return
	}
	if t.Dark {
		sendMsg(h, BM_SETSTYLE, BS_OWNERDRAW, 1)
	} else {
		sendMsg(h, BM_SETSTYLE, uintptr(base), 1)
	}
	pInvalidateRect.Call(h, 0, 1)
}

func registerButton(h uintptr, style uint32, t *Theme) {
	buttonStyles[h] = style & 0xF
	styleButton(h, t)
}

func drawButton(d *DRAWITEMSTRUCT, t *Theme, font uintptr, scale float64) {
	r := d.RcItem
	primary := buttonStyles[d.HwndItem] == BS_DEFPUSHBUTTON
	bg := mix(t.Bg, t.Text, 0.12)
	fg := t.Text
	if primary {
		bg, fg = t.Accent, rgb(255, 255, 255)
		if !t.Dark || isLight(t.Accent) {
			fg = rgb(20, 20, 20)
		}
	}
	if d.ItemState&ODS_SELECTED != 0 {
		bg = mix(bg, t.Text, 0.15)
	}
	if d.ItemState&ODS_DISABLED != 0 {
		fg = mix(t.Bg, t.Text, 0.45)
	}
	fillRect(d.Hdc, r, t.Bg)
	fillRect(d.Hdc, r, mix(t.Bg, t.Text, 0.28))
	inner := RECT{r.Left + 1, r.Top + 1, r.Right - 1, r.Bottom - 1}
	fillRect(d.Hdc, inner, bg)
	if d.ItemState&ODS_FOCUS != 0 {
		f := RECT{r.Left + 3, r.Top + 3, r.Right - 3, r.Bottom - 3}
		top := f
		top.Bottom = top.Top + 1
		bot := f
		bot.Top = bot.Bottom - 1
		fillRect(d.Hdc, top, mix(bg, fg, 0.5))
		fillRect(d.Hdc, bot, mix(bg, fg, 0.5))
	}
	pSetBkMode.Call(d.Hdc, TRANSPARENT)
	pSetTextColor.Call(d.Hdc, uintptr(fg))
	f := sendMsg(d.HwndItem, WM_GETFONT, 0, 0)
	if f == 0 {
		f = font
	}
	old, _, _ := pSelectObject.Call(d.Hdc, f)
	drawText(d.Hdc, getText(d.HwndItem), r, DT_CENTER|DT_VCENTER|DT_SINGLELINE)
	pSelectObject.Call(d.Hdc, old)
}

func isLight(c uint32) bool {
	r, g, b := float64(c&0xff), float64(c>>8&0xff), float64(c>>16&0xff)
	return 0.299*r+0.587*g+0.114*b > 150
}

// drawComboItem paints one line of a dropdown box (the box itself or its list).
func drawComboItem(d *DRAWITEMSTRUCT, t *Theme) {
	r := d.RcItem
	bg, fg := t.Input, t.Text
	if d.ItemState&ODS_SELECTED != 0 && d.ItemState&ODS_COMBOBOXEDIT == 0 {
		bg = t.Accent
		fg = rgb(255, 255, 255)
		if isLight(t.Accent) {
			fg = rgb(20, 20, 20)
		}
	}
	if d.ItemState&ODS_DISABLED != 0 {
		fg = t.Muted
	}
	fillRect(d.Hdc, r, bg)
	if int32(d.ItemID) < 0 {
		return
	}
	n := sendMsg(d.HwndItem, CB_GETLBTEXTLEN, uintptr(d.ItemID), 0)
	if int(int32(n)) < 0 {
		return
	}
	buf := make([]uint16, n+1)
	sendMsg(d.HwndItem, CB_GETLBTEXT, uintptr(d.ItemID), uintptr(unsafe.Pointer(&buf[0])))
	pSetBkMode.Call(d.Hdc, TRANSPARENT)
	pSetTextColor.Call(d.Hdc, uintptr(fg))
	f := sendMsg(d.HwndItem, WM_GETFONT, 0, 0)
	old, _, _ := pSelectObject.Call(d.Hdc, f)
	r.Left += 6
	s := syscall.UTF16ToString(buf)
	if d.ItemState&ODS_COMBOBOXEDIT != 0 {
		s = strings.TrimLeft(s, " ") // indentation is for the open list only
	}
	drawText(d.Hdc, s, r, DT_LEFT|DT_VCENTER|DT_SINGLELINE|DT_END_ELLIPSIS)
	pSelectObject.Call(d.Hdc, old)
}

// setComboHeights keeps dropdown boxes the right height for the text size.
func setComboHeights(h uintptr, px int) {
	sendMsg(h, CB_SETITEMHEIGHT, ^uintptr(0), uintptr(px))
	sendMsg(h, CB_SETITEMHEIGHT, 0, uintptr(px))
}

// ownerDraw handles WM_DRAWITEM for self-drawn buttons and dropdowns. Returns true if handled.
func ownerDraw(d *DRAWITEMSTRUCT, t *Theme, font uintptr, scale float64) bool {
	switch d.CtlType {
	case ODT_COMBOBOX:
		drawComboItem(d, t)
		return true
	case ODT_BUTTON:
		if _, ok := buttonStyles[d.HwndItem]; ok {
			drawButton(d, t, font, scale)
			return true
		}
	}
	return false
}
