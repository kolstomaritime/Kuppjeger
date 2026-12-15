//go:build windows

package main

var textSizes = []int{90, 100, 110, 125, 150}
var densities = []string{"compact", "normal", "roomy"}
var themes = []string{"system", "light", "dark"}

func indexOf[T string | int](list []T, v T, def int) int {
	for i, x := range list {
		if x == v {
			return i
		}
	}
	return def
}

func (a *App) loadLook() {
	l := a.look()
	s := a.set
	sendMsg(s["theme"], CB_SETCURSEL, uintptr(indexOf(themes, l.Theme, 0)), 0)
	acc := 0
	if l.Accent != 0 {
		acc = len(accentPresets) // custom
		for i, p := range accentPresets {
			if p.Light == l.Accent {
				acc = i
			}
		}
	}
	sendMsg(s["accent"], CB_SETCURSEL, uintptr(acc), 0)
	sendMsg(s["textsize"], CB_SETCURSEL, uintptr(indexOf(textSizes, l.TextSize, 1)), 0)
	sendMsg(s["density"], CB_SETCURSEL, uintptr(indexOf(densities, l.Density, 1)), 0)
	setChecked(s["grid"], l.Grid)
	st := l.StartTab
	if st < 0 { // "where I left off": the last item
		st = int(sendMsg(s["starttab"], CB_GETCOUNT, 0, 0)) - 1
	}
	sendMsg(s["starttab"], CB_SETCURSEL, uintptr(st), 0)
	for _, k := range []string{"accentsw", "dealsw", "dropsw", "warnsw"} {
		pInvalidateRect.Call(s[k], 0, 1)
	}
}

func cbSel(h uintptr) int { return int(int32(sendMsg(h, CB_GETCURSEL, 0, 0))) }

// lookChanged reads the Appearance controls, saves and applies them at once.
func (a *App) lookChanged() {
	s := a.set
	accIdx := cbSel(s["accent"])
	a.st.mu.Lock()
	l := &a.st.Config.Look
	if i := cbSel(s["theme"]); i >= 0 && i < len(themes) {
		l.Theme = themes[i]
	}
	if accIdx >= 0 && accIdx < len(accentPresets) {
		l.Accent = accentPresets[accIdx].Light
		if accIdx == 0 {
			l.Accent = 0
		}
	}
	if i := cbSel(s["textsize"]); i >= 0 && i < len(textSizes) {
		l.TextSize = textSizes[i]
	}
	if i := cbSel(s["density"]); i >= 0 && i < len(densities) {
		l.Density = densities[i]
	}
	l.Grid = isChecked(s["grid"])
	if i := cbSel(s["starttab"]); i >= 0 {
		l.StartTab = i
		if a.b != nil && i == int(sendMsg(s["starttab"], CB_GETCOUNT, 0, 0))-1 {
			l.StartTab = -1 // where I left off
		}
	}
	a.st.Save()
	needCustom := accIdx == len(accentPresets) && !isCustomAccent(l.Accent)
	a.st.mu.Unlock()
	a.applyLook()
	a.loadLook()
	if needCustom {
		a.pickLookColor("accent")
	}
}

func isCustomAccent(c uint32) bool {
	if c == 0 {
		return false
	}
	for _, p := range accentPresets {
		if p.Light == c {
			return false
		}
	}
	return true
}

func (a *App) pickLookColor(which string) {
	t := a.theme
	start := map[string]uint32{"accent": t.Accent, "deal": t.Deal, "drop": t.Drop, "warn": t.Warn}[which]
	c, ok := pickColor(a.hwnd, start)
	if !ok {
		a.loadLook()
		return
	}
	if c == 0 {
		c = 1 // 0 means "default"; nudge pure black
	}
	a.st.mu.Lock()
	l := &a.st.Config.Look
	switch which {
	case "accent":
		l.Accent = c
	case "deal":
		l.DealColor = c
	case "drop":
		l.DropColor = c
	case "warn":
		l.WarnColor = c
	}
	a.st.Save()
	a.st.mu.Unlock()
	a.applyLook()
	a.loadLook()
}

func (a *App) resetColors() {
	a.st.mu.Lock()
	l := &a.st.Config.Look
	l.Accent, l.DealColor, l.DropColor, l.WarnColor = 0, 0, 0, 0
	a.st.Save()
	a.st.mu.Unlock()
	a.applyLook()
	a.loadLook()
}
