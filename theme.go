//go:build windows

package main

import (
	"syscall"
	"unsafe"
)

// Theme is the set of colours the window is drawn with.
type Theme struct {
	Dark                                bool
	Bg, Panel, Input, Text, Muted, Line uint32
	Accent, AccentText                  uint32
	Deal, Drop, Warn                    uint32
	bgBrush, panelBrush, inputBrush     uintptr
}

type accentPreset struct {
	Name  string
	Light uint32
	Dark  uint32
}

var accentPresets = []accentPreset{
	{"Blue", rgb(0, 95, 184), rgb(96, 165, 250)},
	{"Teal", rgb(0, 124, 128), rgb(45, 200, 190)},
	{"Green", rgb(16, 124, 65), rgb(74, 205, 120)},
	{"Purple", rgb(110, 64, 190), rgb(170, 140, 245)},
	{"Orange", rgb(196, 90, 10), rgb(250, 160, 70)},
	{"Red", rgb(190, 40, 45), rgb(245, 110, 110)},
	{"Graphite", rgb(70, 78, 90), rgb(170, 178, 190)},
}

func systemIsDark() bool {
	v, ok := regGetDWORD(`Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, "AppsUseLightTheme")
	return ok && v == 0
}

func makeTheme(l Appearance) *Theme {
	dark := l.Theme == "dark" || (l.Theme == "system" && systemIsDark())
	t := &Theme{Dark: dark}
	if dark {
		t.Bg, t.Panel, t.Input = rgb(32, 32, 32), rgb(43, 43, 43), rgb(45, 45, 45)
		t.Text, t.Muted, t.Line = rgb(240, 240, 240), rgb(196, 196, 196), rgb(70, 70, 70)
		t.Deal, t.Drop, t.Warn = rgb(28, 72, 46), rgb(88, 66, 22), rgb(100, 44, 34)
	} else {
		t.Bg, t.Panel, t.Input = rgb(255, 255, 255), rgb(244, 246, 248), rgb(255, 255, 255)
		t.Text, t.Muted, t.Line = rgb(29, 39, 51), rgb(96, 104, 114), rgb(222, 226, 231)
		t.Deal, t.Drop, t.Warn = rgb(222, 243, 230), rgb(255, 240, 214), rgb(255, 226, 212)
	}
	t.Accent = accentPresets[0].Light
	if dark {
		t.Accent = accentPresets[0].Dark
	}
	if l.Accent != 0 {
		t.Accent = l.Accent
		for _, p := range accentPresets {
			if l.Accent == p.Light && dark {
				t.Accent = p.Dark
			}
		}
	}
	if l.DealColor != 0 {
		t.Deal = l.DealColor
	}
	if l.DropColor != 0 {
		t.Drop = l.DropColor
	}
	if l.WarnColor != 0 {
		t.Warn = l.WarnColor
	}
	t.bgBrush, _, _ = pCreateSolidBrush.Call(uintptr(t.Bg))
	t.panelBrush, _, _ = pCreateSolidBrush.Call(uintptr(t.Panel))
	t.inputBrush, _, _ = pCreateSolidBrush.Call(uintptr(t.Input))
	return t
}

func (t *Theme) free() {
	for _, b := range []uintptr{t.bgBrush, t.panelBrush, t.inputBrush} {
		if b != 0 {
			pDeleteObject.Call(b)
		}
	}
}

// Undocumented but widely used uxtheme functions (Windows 10 1809+ / 11)
// that switch scrollbars, menus and common controls to dark mode.
var (
	darkSetPreferredAppMode uintptr
	darkAllowForWindow      uintptr
	darkFlushMenuThemes     uintptr
)

func initDarkAPI() {
	if err := uxtheme.Load(); err != nil {
		return
	}
	h := uxtheme.Handle()
	get := func(ord uintptr) uintptr {
		r, _, _ := pGetProcAddress.Call(h, ord)
		return r
	}
	darkAllowForWindow = get(133)
	darkSetPreferredAppMode = get(135)
	darkFlushMenuThemes = get(136)
}

func setAppDark(dark bool) {
	if darkSetPreferredAppMode != 0 {
		mode := uintptr(3) // ForceLight
		if dark {
			mode = 2 // ForceDark
		}
		syscall.SyscallN(darkSetPreferredAppMode, mode)
	}
	if darkFlushMenuThemes != 0 {
		syscall.SyscallN(darkFlushMenuThemes)
	}
}

func allowDark(h uintptr, dark bool) {
	if darkAllowForWindow != 0 {
		v := uintptr(0)
		if dark {
			v = 1
		}
		syscall.SyscallN(darkAllowForWindow, h, v)
	}
}

func setTitleBarDark(h uintptr, dark bool) {
	v := uint32(0)
	if dark {
		v = 1
	}
	pDwmSetWindowAttr.Call(h, 20, uintptr(unsafe.Pointer(&v)), 4)
}

func setTheme(h uintptr, name string) {
	if name == "" {
		pSetWindowTheme.Call(h, 0, 0)
		return
	}
	pSetWindowTheme.Call(h, uintptr(unsafe.Pointer(u16(name))), 0)
}

// Control kinds, for theming.
const (
	kStatic = iota
	kButton
	kCheck
	kEdit
	kCombo
	kList
	kTree
	kNav
	kSwatch
	kCanvas
)

// themeControl applies the theme to one control.
func themeControl(h uintptr, kind int, t *Theme) {
	allowDark(h, t.Dark)
	switch kind {
	case kButton, kCheck:
		if t.Dark {
			setTheme(h, "DarkMode_Explorer")
		} else {
			setTheme(h, "Explorer")
		}
	case kEdit, kCombo:
		if t.Dark {
			setTheme(h, "DarkMode_CFD")
		} else {
			setTheme(h, "")
		}
	case kList:
		if t.Dark {
			setTheme(h, "DarkMode_Explorer")
		} else {
			setTheme(h, "Explorer")
		}
		sendMsg(h, LVM_SETBKCOLOR, 0, uintptr(t.Bg))
		sendMsg(h, LVM_SETTEXTBKCOLOR, 0, uintptr(t.Bg))
		sendMsg(h, LVM_SETTEXTCOLOR, 0, uintptr(t.Text))
		if hdr := sendMsg(h, LVM_GETHEADER, 0, 0); hdr != 0 {
			allowDark(hdr, t.Dark)
			if t.Dark {
				setTheme(hdr, "DarkMode_ItemsView")
			} else {
				setTheme(hdr, "ItemsView")
			}
			sendMsg(hdr, WM_THEMECHANGED, 0, 0)
		}
	case kTree:
		if t.Dark {
			setTheme(h, "DarkMode_Explorer")
		} else {
			setTheme(h, "Explorer")
		}
		sendMsg(h, TVM_SETBKCOLOR, 0, uintptr(t.Input))
		sendMsg(h, TVM_SETTEXTCOLOR, 0, uintptr(t.Text))
		sendMsg(h, TVM_SETLINECOLOR, 0, uintptr(t.Line))
	}
	sendMsg(h, WM_THEMECHANGED, 0, 0)
	pInvalidateRect.Call(h, 0, 1)
}

// mix blends two colours; f = 0 gives a, 1 gives b.
func mix(a, b uint32, f float64) uint32 {
	ch := func(x, y uint32) uint32 { return uint32(float64(x)*(1-f) + float64(y)*f) }
	return ch(a&0xff, b&0xff) | ch(a>>8&0xff, b>>8&0xff)<<8 | ch(a>>16&0xff, b>>16&0xff)<<16
}

// pickColor shows Windows' colour picker.
func pickColor(owner uintptr, start uint32) (uint32, bool) {
	var custom [16]uint32
	cc := CHOOSECOLOR{Owner: owner, Result: start, CustColors: &custom, Flags: 0x1 | 0x2 /*CC_RGBINIT|CC_FULLOPEN*/}
	cc.StructSize = uint32(unsafe.Sizeof(cc))
	if r, _, _ := pChooseColorW.Call(uintptr(unsafe.Pointer(&cc))); r == 0 {
		return 0, false
	}
	return cc.Result, true
}
