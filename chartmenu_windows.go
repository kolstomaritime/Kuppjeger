//go:build windows

package main

// The chart menu: right-click on any chart (or its ▾ button) on the
// Statistics page, the dashboard and in a chart window.

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unsafe"
)

var (
	pEmptyClipboard   = user32.NewProc("EmptyClipboard")
	pSetClipboardData = user32.NewProc("SetClipboardData")
	pUpdateWindow     = user32.NewProc("UpdateWindow")
	pGetSaveFileNameW = comdlg32.NewProc("GetSaveFileNameW")
)

const (
	cfBitmap  = 2
	srcCopy   = 0x00CC0020
	wmRButton = 0x0205 // WM_RBUTTONUP
)

// cardHit is where a chart card was drawn (for right-clicks).
type cardHit struct {
	r     RECT
	id    string
	forms []string
	title string
}

func (c *StatsCanvas) cardAt(x, y int32) *cardHit {
	for i := range c.cards {
		r := c.cards[i].r
		if x >= r.Left && x < r.Right && y >= r.Top && y < r.Bottom {
			return &c.cards[i]
		}
	}
	return nil
}

// chartMenu shows the menu for one chart at a screen point.
func (c *StatsCanvas) chartMenu(id string, forms []string, card RECT, pt POINT) {
	a := c.a
	m, _, _ := pCreatePopupMenu.Call()
	defer pDestroyMenu.Call(m)
	item := func(menu uintptr, cmd int, text string, checked bool) {
		flags := uintptr(MF_STRING)
		if checked {
			flags |= MF_CHECKED
		}
		pAppendMenuW.Call(menu, flags, uintptr(cmd), uintptr(unsafe.Pointer(u16(text))))
	}
	sep := func() { pAppendMenuW.Call(m, MF_SEPARATOR, 0, 0) }
	_, mine := userStat(id)
	_, recipe := builtInRecipe(id)
	switch {
	case mine:
		item(m, 1000, "Edit chart…", false)
		item(m, 1001, "Duplicate and edit…", false)
	case recipe:
		item(m, 1001, "Edit a copy…", false)
	}
	// form and scale
	cur := c.formFor(id, &dataset{Forms: forms})
	if len(forms) > 1 {
		sub, _, _ := pCreatePopupMenu.Call()
		for i, f := range forms {
			item(sub, i+1, formNames[f], f == cur)
		}
		pAppendMenuW.Call(m, mfPopup, sub, uintptr(unsafe.Pointer(u16("Chart form"))))
	}
	var sc ChartScale
	if c.getScale != nil {
		sc = c.getScale(id)
	}
	if scalable(cur) && c.setScale != nil {
		sub, _, _ := pCreatePopupMenu.Call()
		for i, it := range []struct{ mode, text string }{
			{"", "Automatic"}, {"zero", "Start at zero"}, {"zoom", "Zoom to the data"},
			{"log", "Logarithmic (good for prices far apart)"}, {"fixed", "My own min and max…"},
		} {
			item(sub, 100+i, it.text, sc.Mode == it.mode)
		}
		pAppendMenuW.Call(m, mfPopup, sub, uintptr(unsafe.Pointer(u16("Scale"))))
	}
	sep()
	if c.single == "" && c.onOpen != nil {
		item(m, 1002, "Open in its own window", false)
	}
	item(m, 1003, "Copy as picture", false)
	item(m, 1004, "Save as picture…", false)
	sep()
	switch {
	case c.single != "":
		item(m, 1005, "Close this window", false)
	case c.dash != nil:
		item(m, 1005, "Remove from this dashboard", false)
	default:
		item(m, 1005, "Remove from this page", false)
	}
	if mine {
		item(m, 1006, "Delete this chart for good", false)
	}
	cmd, _, _ := pTrackPopupMenu.Call(m, TPM_RIGHTBUTTON|TPM_RETURNCMD, uintptr(pt.X), uintptr(pt.Y), 0, c.h, 0)
	root, _, _ := pGetAncestor.Call(c.h, 2)
	switch {
	case cmd == 0:
	case cmd == 1000:
		a.editRecipe(id, "", root)
	case cmd == 1001:
		before := len(userStats)
		a.editRecipe("", id, root)
		if len(userStats) > before && c.dash != nil { // on the dashboard: the copy goes there
			a.addTile("u:" + userStats[len(userStats)-1].ID)
		}
	case cmd >= 100 && cmd <= 104:
		modes := []string{"", "zero", "zoom", "log", "fixed"}
		sc.Mode = modes[cmd-100]
		if sc.Mode == "fixed" {
			vals, ok := a.askNumbers(root, "Scale", "The lowest and highest value on the chart's axis. You can write 250k for 250 000.", []string{"Lowest", "Highest"}, []float64{sc.Min, sc.Max})
			if !ok || vals[1] <= vals[0] {
				return
			}
			sc.Min, sc.Max = vals[0], vals[1]
		}
		c.setScale(id, sc)
	case cmd == 1002:
		c.onOpen(id)
	case cmd == 1003, cmd == 1004:
		pUpdateWindow.Call(c.h) // the menu is gone: the card is drawn again under it
		img, hbm := c.capture(card)
		if hbm == 0 {
			return
		}
		if cmd == 1003 {
			if r, _, _ := pOpenClipboard.Call(c.h); r != 0 {
				pEmptyClipboard.Call()
				if r, _, _ := pSetClipboardData.Call(cfBitmap, hbm); r != 0 {
					hbm = 0 // the clipboard owns it now
				}
				pCloseClipboard.Call()
			}
		} else {
			c.savePicture(img, id)
		}
		if hbm != 0 {
			pDeleteObject.Call(hbm)
		}
	case cmd == 1005:
		c.removeChart(id)
	case cmd == 1006:
		a.deleteUserStat(id)
	case int(cmd) >= 1 && int(cmd) <= len(forms):
		if c.setForm != nil {
			c.setForm(id, forms[cmd-1])
		}
	}
	pInvalidateRect.Call(c.h, 0, 0)
}

// removeChart takes a chart off what this canvas shows.
func (c *StatsCanvas) removeChart(id string) {
	a := c.a
	switch {
	case c.single != "":
		root, _, _ := pGetAncestor.Call(c.h, 2)
		pDestroyWindow.Call(root)
	case c.dash != nil:
		db := a.dashboard()
		for i, t := range db.Tiles {
			if t.ID == id {
				c.removeTile(i)
				return
			}
		}
	default:
		vehicle := len(c.series) > 0 && c.series[0].V.Vehicle
		var ids []string
		for _, x := range a.currentCharts(vehicle) {
			if x != id {
				ids = append(ids, x)
			}
		}
		a.setCharts(vehicle, ids)
		a.refreshBuilderStats(false)
	}
}

// capture copies a part of the canvas into a bitmap (and an image for PNG).
func (c *StatsCanvas) capture(r RECT) (*image.RGBA, uintptr) {
	w, h := int(r.Right-r.Left), int(r.Bottom-r.Top)
	if w <= 0 || h <= 0 {
		return nil, 0
	}
	wdc, _, _ := pGetDC.Call(c.h)
	defer pReleaseDC.Call(c.h, wdc)
	mdc, _, _ := pCreateCompatibleDC.Call(wdc)
	defer pDeleteDC.Call(mdc)
	hbm, _, _ := pCreateCompatibleBmp.Call(wdc, uintptr(w), uintptr(h))
	if hbm == 0 {
		return nil, 0
	}
	old, _, _ := pSelectObject.Call(mdc, hbm)
	pBitBlt.Call(mdc, 0, 0, uintptr(w), uintptr(h), wdc, uintptr(r.Left), uintptr(r.Top), srcCopy)
	pSelectObject.Call(mdc, old)
	// the pixels, top row first, 32 bits each
	bi := struct {
		Size                         uint32
		Width, Height                int32
		Planes, BitCount             uint16
		Compression, SizeImage       uint32
		XPels, YPels, ClrUsed, ClrIm uint32
	}{Size: 40, Width: int32(w), Height: -int32(h), Planes: 1, BitCount: 32}
	buf := make([]byte, w*h*4)
	pGetDIBits.Call(mdc, hbm, 0, uintptr(h), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&bi)), 0)
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < w*h; i++ { // BGRA → RGBA
		img.Pix[i*4], img.Pix[i*4+1], img.Pix[i*4+2], img.Pix[i*4+3] = buf[i*4+2], buf[i*4+1], buf[i*4], 255
	}
	return img, hbm
}

// savePicture asks where, saves a PNG and opens the folder.
func (c *StatsCanvas) savePicture(img *image.RGBA, id string) {
	if img == nil {
		return
	}
	name := id
	for _, mc := range chartList() {
		if mc.ID == id {
			name = mc.Title
		}
	}
	name = strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == ' ' || r == '-' || r == '_' {
			return r
		}
		return -1
	}, name)
	name = strings.TrimSpace(name) + " " + time.Now().Format("2006-01-02") + ".png"
	dir := filepath.Join(c.a.b.k.Root, "exports")
	os.MkdirAll(dir, 0o755)
	buf := make([]uint16, 1024)
	copy(buf, u16slice(name))
	filter := u16slice("PNG picture (*.png)\x00*.png\x00\x00")
	root, _, _ := pGetAncestor.Call(c.h, 2)
	ofn := OPENFILENAME{Owner: root, Filter: &filter[0], File: &buf[0], MaxFile: uint32(len(buf)), InitialDir: u16(dir),
		Title: u16("Save the chart as a picture"), DefExt: u16("png"), Flags: 0x00000002 | 0x00000800 /*OVERWRITEPROMPT|PATHMUSTEXIST*/}
	ofn.StructSize = uint32(unsafe.Sizeof(ofn))
	if r, _, _ := pGetSaveFileNameW.Call(uintptr(unsafe.Pointer(&ofn))); r == 0 {
		return
	}
	path := fromU16(buf)
	f, err := os.Create(path)
	if err != nil {
		msgBox(root, "Could not save the picture: "+err.Error(), "Markedsloggen", MB_ICONERROR)
		return
	}
	err = png.Encode(f, img)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		msgBox(root, "Could not save the picture: "+err.Error(), "Markedsloggen", MB_ICONERROR)
		return
	}
	c.a.b.k.logf("Saved the chart as %s", path)
}

func u16slice(s string) []uint16 { return append(utf16z(s), 0) }

func fromU16(b []uint16) string { return syscall.UTF16ToString(b) }
