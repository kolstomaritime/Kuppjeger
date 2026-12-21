//go:build windows

package main

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// ---------------------------------------------------------------- GDI+ helpers

var gdipOK bool

func startGDIPlus() {
	input := struct {
		Version  uint32
		Callback uintptr
		NoThread int32
		NoCodecs int32
	}{Version: 1}
	var token uintptr
	r, _, _ := pGdiplusStartup.Call(uintptr(unsafe.Pointer(&token)), uintptr(unsafe.Pointer(&input)), 0)
	gdipOK = r == 0
}

type painter struct {
	hdc uintptr
	g   uintptr
}

func argb(c uint32, alpha byte) uintptr {
	r, g, b := c&0xff, c>>8&0xff, c>>16&0xff
	return uintptr(uint32(alpha)<<24 | r<<16 | g<<8 | b)
}

func newPainter(hdc uintptr) *painter {
	p := &painter{hdc: hdc}
	if gdipOK {
		pGdipCreateFromHDC.Call(hdc, uintptr(unsafe.Pointer(&p.g)))
		if p.g != 0 {
			pGdipSetSmoothing.Call(p.g, 4) // anti-alias
		}
	}
	return p
}

func (p *painter) close() {
	if p.g != 0 {
		pGdipDeleteGraphics.Call(p.g)
		p.g = 0
	}
}

func (p *painter) lines(pts []POINT, color uint32, width float32) {
	if len(pts) < 2 {
		return
	}
	if p.g != 0 {
		var pen uintptr
		pGdipCreatePen1.Call(argb(color, 255), uintptr(math.Float32bits(width)), 2, uintptr(unsafe.Pointer(&pen)))
		pGdipDrawLinesI.Call(p.g, pen, uintptr(unsafe.Pointer(&pts[0])), uintptr(len(pts)))
		pGdipDeletePen.Call(pen)
		return
	}
	pen, _, _ := pCreatePen.Call(0, uintptr(width), uintptr(color))
	old, _, _ := pSelectObject.Call(p.hdc, pen)
	pMoveToEx.Call(p.hdc, uintptr(pts[0].X), uintptr(pts[0].Y), 0)
	for _, q := range pts[1:] {
		pLineTo.Call(p.hdc, uintptr(q.X), uintptr(q.Y))
	}
	pSelectObject.Call(p.hdc, old)
	pDeleteObject.Call(pen)
}

func (p *painter) rect(x, y, w, h int, color uint32, alpha byte) {
	if w <= 0 || h <= 0 {
		return
	}
	if p.g != 0 {
		var br uintptr
		pGdipCreateSolidFill.Call(argb(color, alpha), uintptr(unsafe.Pointer(&br)))
		pGdipFillRectI.Call(p.g, br, uintptr(x), uintptr(y), uintptr(w), uintptr(h))
		pGdipDeleteBrush.Call(br)
		return
	}
	fillRect(p.hdc, RECT{int32(x), int32(y), int32(x + w), int32(y + h)}, color)
}

func (p *painter) area(pts []POINT, baseY int, color uint32, alpha byte) {
	if p.g == 0 || len(pts) < 2 {
		return
	}
	poly := append([]POINT{{pts[0].X, int32(baseY)}}, pts...)
	poly = append(poly, POINT{pts[len(pts)-1].X, int32(baseY)})
	var br uintptr
	pGdipCreateSolidFill.Call(argb(color, alpha), uintptr(unsafe.Pointer(&br)))
	pGdipFillPolygonI.Call(p.g, br, uintptr(unsafe.Pointer(&poly[0])), uintptr(len(poly)), 0)
	pGdipDeleteBrush.Call(br)
}

func (p *painter) dot(x, y, r int, color uint32) {
	if p.g != 0 {
		var br uintptr
		pGdipCreateSolidFill.Call(argb(color, 255), uintptr(unsafe.Pointer(&br)))
		pGdipFillEllipseI.Call(p.g, br, uintptr(x-r), uintptr(y-r), uintptr(2*r), uintptr(2*r))
		pGdipDeleteBrush.Call(br)
	}
}

// ---------------------------------------------------------------- the canvas

type StatsCanvas struct {
	a       *App
	h       uintptr
	view    StatsView
	sweep   *SweepView // set when one swept category is shown
	title   string
	content func(k *chartKit, v StatsView) ([]kpi, []chartDef) // custom screens (data builder overview)
	charts  []string                                           // chart ids to show for a swept category

	// Markedsloggen market charts (see market_paint.go)
	series   []seriesView               // what is shown: one series, or up to four compared
	single   string                     // chart id when this canvas is a chart window
	chips    []chip                     // comparison chips above the number tiles
	hits     []hitArea                  // clickable spots from the last paint
	getForm  func(id string) string     // the chosen form per chart
	setForm  func(id, form string)      //
	onOpen   func(id string)            // open a chart in its own window
	onFilter func(kind, value string)   // a click on a bar/slice/cell: year, seg, make, f:/v: model
	getScale func(id string) ChartScale // the chosen value axis per chart
	setScale func(id string, sc ChartScale)
	hovers   []hoverArea // hover spots from the last paint
	tip      string      // the tip shown now, and where
	tipX     int32
	tipY     int32
	tracking bool
	dash     *dashWin                    // set when this canvas is the dashboard
	grid     *gridState                  // set when the charts are tiles (dashboard, Statistics page)
	custom   func(hdc uintptr, W, H int) // set when this canvas draws something of its own
	cards    []cardHit                   // where the chart cards are (for the right-click menu)
}

// marketChart is one chart the user can pick for a collected category.
type marketChart struct {
	ID, Title   string
	VehicleOnly bool
}

// marketCharts is the chart library, in the order charts are laid out.
var marketCharts = []marketChart{
	{"active", "Listings for sale", false},
	{"median", "Median asking price", false},
	{"newgone", "New and sold", false},
	{"spread", "Price spread", false},
	{"year", "Median price by model year", true},
	{"kept", "Value kept by age", true},
	{"range", "Price range by model year", true},
	{"km", "Price and kilometres", true},
	{"heat", "Price map: year × kilometres", true},
	{"kmband", "Median price by kilometres", true},
	{"mix", "Who is selling", true},
	{"top", "Most listed", false},
	{"cheapest", "Cheapest for sale now", false},
	{"dom", "Time on FINN", false},
	{"owners", "Price by number of owners", true},
	{"service", "Service documented", true},
	{"condrep", "Condition report", true},
	{"eu", "Next EU-kontroll", true},
	{"import", "Imported or Norwegian from new", true},
	{"ownedfor", "How long the seller has owned it", true},
	{"register", "Checked against Statens vegvesen", true},
	{"weekday", "New listings by weekday", false},
}

// chartList is the chart library plus the user's own statistics.
func chartList() []marketChart {
	out := append([]marketChart(nil), marketCharts...)
	for _, s := range userStats {
		out = append(out, marketChart{"u:" + s.ID, s.Name, true})
	}
	return out
}

var defaultVehicleCharts = []string{"active", "median", "newgone", "spread", "year", "km"}
var defaultOtherCharts = []string{"active", "median", "newgone", "spread", "weekday", "dom"}

const maxCharts = 9

// chartKit hands the chart helpers to custom screens.
type chartKit struct {
	line                          func(series []float64, color uint32, money bool) func(x, y, w, h int, p *painter) []func()
	bars                          func(a1, a2 []float64, c1, c2 uint32) func(x, y, w, h int, p *painter) []func()
	labelled                      func(vals []float64, labels []string, color uint32, valFmt func(float64) string, empty string) func(x, y, w, h int, p *painter) []func()
	hist                          func(vals, edges []float64, labels []string, color uint32, empty string) func(x, y, w, h int, p *painter) []func()
	message                       func(msg string) func(x, y, w, h int, p *painter) []func()
	accent, green, orange, purple uint32
}

func (a *App) newCanvas(page int) *StatsCanvas {
	c := &StatsCanvas{a: a}
	creating = c
	h, _, _ := pCreateWindowExW.Call(0, uintptr(unsafe.Pointer(u16(canvasClass))), 0, WS_CHILD, 0, 0, 10, 10, a.hwnd, 0, hInstance, 0)
	creating = nil
	c.h = h
	ci := &ctlInfo{h: h, kind: kCanvas, page: page, sec: -1}
	a.ctls = append(a.ctls, ci)
	a.info[h] = ci
	return c
}

func (c *StatsCanvas) proc(h uintptr, msg uint32, w, l uintptr) (uintptr, bool) {
	switch msg {
	case wmLButtonDown:
		x, y := int32(int16(l&0xffff)), int32(int16(l>>16&0xffff))
		if c.dashMouseDown(x, y) {
			return 0, true
		}
	case wmMouseWheel:
		if c.dashWheel(int(int16(w >> 16))) {
			return 0, true
		}
	case wmRButton:
		x, y := int32(int16(l&0xffff)), int32(int16(l>>16&0xffff))
		if cd := c.cardAt(x, y); cd != nil && (c.grid == nil || !c.grid.edit) {
			pt := POINT{x, y}
			pClientToScreen.Call(c.h, uintptr(unsafe.Pointer(&pt)))
			c.tip = ""
			c.chartMenu(cd.id, cd.forms, cd.r, pt)
			return 0, true
		}
	case WM_LBUTTONUP:
		x, y := int32(int16(l&0xffff)), int32(int16(l>>16&0xffff))
		if c.dashMouseUp() {
			return 0, true
		}
		if hit := c.hitAt(x, y); hit != nil {
			hit.fn()
		} else if hv := c.hoverAt(x, y); hv != nil && hv.click != nil {
			c.tip = ""
			hv.click()
		}
		return 0, true
	case WM_MOUSEMOVE:
		x, y := int32(int16(l&0xffff)), int32(int16(l>>16&0xffff))
		if c.dashMouseMove(x, y) {
			return 0, true
		}
		if !c.tracking {
			tme := struct {
				Size, Flags uint32
				Hwnd        uintptr
				Hover       uint32
			}{Flags: 2 /*TME_LEAVE*/, Hwnd: h}
			tme.Size = uint32(unsafe.Sizeof(tme))
			pTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme)))
			c.tracking = true
		}
		tip := ""
		if hv := c.hoverAt(x, y); hv != nil {
			tip = hv.tip
		}
		if tip != c.tip || tip != "" && (abs(int(x-c.tipX)) > 3 || abs(int(y-c.tipY)) > 3) {
			c.tip, c.tipX, c.tipY = tip, x, y
			pInvalidateRect.Call(h, 0, 0)
		}
		return 0, true
	case WM_MOUSELEAVE:
		c.tracking = false
		if c.tip != "" {
			c.tip = ""
			pInvalidateRect.Call(h, 0, 0)
		}
		return 0, true
	case WM_SETCURSOR:
		var pt POINT
		pGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
		pScreenToClient.Call(h, uintptr(unsafe.Pointer(&pt)))
		if cur := c.dashCursor(pt.X, pt.Y); cur != 0 {
			h, _, _ := pLoadCursorW.Call(0, cur)
			pSetCursor.Call(h)
			return 1, true
		}
		if hv := c.hoverAt(pt.X, pt.Y); c.hitAt(pt.X, pt.Y) != nil || hv != nil && hv.click != nil {
			cur, _, _ := pLoadCursorW.Call(0, 32649) // hand
			pSetCursor.Call(cur)
			return 1, true
		}
	case WM_ERASEBKGND:
		return 1, true
	case WM_PAINT:
		var ps PAINTSTRUCT
		hdc, _, _ := pBeginPaint.Call(h, uintptr(unsafe.Pointer(&ps)))
		r := clientRect(h)
		mem, _, _ := pCreateCompatibleDC.Call(hdc)
		bmp, _, _ := pCreateCompatibleBmp.Call(hdc, uintptr(r.Right), uintptr(r.Bottom))
		old, _, _ := pSelectObject.Call(mem, bmp)
		func() {
			defer func() {
				if rec := recover(); rec != nil {
					reportPanic("drawing statistics", rec)
				}
			}()
			c.paint(mem, int(r.Right), int(r.Bottom))
		}()
		pBitBlt.Call(hdc, 0, 0, uintptr(r.Right), uintptr(r.Bottom), mem, 0, 0, 0x00CC0020)
		pSelectObject.Call(mem, old)
		pDeleteObject.Call(bmp)
		pDeleteDC.Call(mem)
		pEndPaint.Call(h, uintptr(unsafe.Pointer(&ps)))
		return 0, true
	case WM_SIZE:
		pInvalidateRect.Call(h, 0, 0)
		return 0, true
	}
	return 0, false
}

type kpi struct{ label, value, sub string }

type chartDef struct {
	title, note string
	draw        func(x, y, w, h int, p *painter) []func()
	legend      [][2]any // {label string, colour uint32}
}

func (c *StatsCanvas) paint(hdc uintptr, W, H int) {
	a := c.a
	t := a.theme
	v := c.view
	if c.sweep != nil {
		v = c.sweep.StatsView
	}
	if c.dash != nil {
		c.paintDash(hdc, W, H)
		return
	}
	if c.custom != nil {
		c.custom(hdc, W, H)
		return
	}
	fillRect(hdc, RECT{0, 0, int32(W), int32(H)}, t.Bg)
	pSetBkMode.Call(hdc, TRANSPARENT)
	if len(c.series) > 0 {
		c.paintMarket(hdc, W, H)
		return
	}
	px := a.px
	text := func(s string, x, y, w, h int, color uint32, font uintptr, flags uint32) {
		old, _, _ := pSelectObject.Call(hdc, font)
		pSetTextColor.Call(hdc, uintptr(color))
		drawText(hdc, s, RECT{int32(x), int32(y), int32(x + w), int32(y + h)}, flags)
		pSelectObject.Call(hdc, old)
	}
	card := func(x, y, w, h int) {
		fillRect(hdc, RECT{int32(x), int32(y), int32(x + w), int32(y + h)}, t.Line)
		fillRect(hdc, RECT{int32(x + 1), int32(y + 1), int32(x + w - 1), int32(y + h - 1)}, t.Panel)
	}
	green := mix(t.Accent, rgb(34, 160, 90), 0.75)
	orange := mix(t.Accent, rgb(230, 120, 40), 0.85)
	purple := mix(t.Accent, rgb(140, 90, 200), 0.6)
	nDays := len(v.Days)
	xOf := func(i, x, w int) int {
		if nDays <= 1 {
			return x + w/2
		}
		return x + i*w/(nDays-1)
	}
	var texts []func()
	message := func(msg string) func(x, y, w, h int, p *painter) []func() {
		return func(x, y, w, h int, p *painter) []func() {
			return []func(){func() { text(msg, x-px(40), y+h/2-px(10), w+px(40), px(20), t.Muted, a.font, DT_CENTER|DT_SINGLELINE) }}
		}
	}
	gridY := func(x, y, w, h int, lo, hi float64, fmtv func(float64) string) {
		for k := 0; k <= 2; k++ {
			yy := y + h - k*h/2
			fillRect(hdc, RECT{int32(x), int32(yy), int32(x + w), int32(yy + 1)}, mix(t.Panel, t.Line, 0.7))
			s := fmtv(lo + (hi-lo)*float64(k)/2)
			texts = append(texts, func() { text(s, x-px(64), yy-px(9), px(58), px(18), t.Muted, a.font, DT_RIGHT|DT_SINGLELINE) })
		}
	}
	dateAxis := func(x, y, w, h int) {
		if nDays > 0 {
			d0, d1 := dayLabel(v.Days[0]), dayLabel(v.Days[nDays-1])
			texts = append(texts, func() {
				text(d0, x, y+h+px(4), px(90), px(18), t.Muted, a.font, DT_LEFT|DT_SINGLELINE)
				text(d1, x+w-px(90), y+h+px(4), px(90), px(18), t.Muted, a.font, DT_RIGHT|DT_SINGLELINE)
			})
		}
	}
	lineChart := func(series []float64, color uint32, money bool) func(x, y, w, h int, p *painter) []func() {
		return func(x, y, w, h int, p *painter) []func() {
			lo, hi := math.Inf(1), math.Inf(-1)
			for _, s := range series {
				if !math.IsNaN(s) {
					lo, hi = math.Min(lo, s), math.Max(hi, s)
				}
			}
			if math.IsInf(lo, 1) {
				return message("No data yet – it builds up over time.")(x, y, w, h, p)
			}
			if hi == lo {
				lo, hi = lo*0.9, hi*1.1+1
			}
			pad := (hi - lo) * 0.1
			lo, hi = math.Max(0, lo-pad), hi+pad
			fv := shortKr
			if !money {
				fv = func(f float64) string { return fmt.Sprintf("%.0f", f) }
			}
			gridY(x, y, w, h, lo, hi, fv)
			dateAxis(x, y, w, h)
			var seg []POINT
			flush := func() {
				if len(seg) == 1 {
					p.dot(int(seg[0].X), int(seg[0].Y), px(3), color)
				}
				p.area(seg, y+h, color, 40)
				p.lines(seg, color, float32(2*a.scale))
				seg = nil
			}
			for i, s := range series {
				if math.IsNaN(s) {
					flush()
					continue
				}
				seg = append(seg, POINT{int32(xOf(i, x, w)), int32(y + h - int(float64(h)*(s-lo)/(hi-lo)))})
			}
			flush()
			return nil
		}
	}
	barChart := func(a1, a2 []float64, c1, c2 uint32) func(x, y, w, h int, p *painter) []func() {
		return func(x, y, w, h int, p *painter) []func() {
			n := len(a1)
			if n == 0 {
				return message("No data yet.")(x, y, w, h, p)
			}
			hi := 1.0
			for i := range a1 {
				hi = math.Max(hi, math.Max(a1[i], a2[i]))
			}
			hi = math.Ceil(hi * 1.1)
			gridY(x, y, w, h, 0, hi, func(f float64) string { return fmt.Sprintf("%.0f", f) })
			dateAxis(x, y, w, h)
			slotW := float64(w) / float64(n)
			bw := int(math.Max(1, slotW*0.38))
			for i := 0; i < n; i++ {
				bx := x + int(float64(i)*slotW+slotW*0.1)
				h1, h2 := int(float64(h)*a1[i]/hi), int(float64(h)*a2[i]/hi)
				p.rect(bx, y+h-h1, bw, h1, c1, 230)
				p.rect(bx+bw, y+h-h2, bw, h2, c2, 230)
			}
			return nil
		}
	}
	labelledBars := func(vals []float64, labels []string, color uint32, valFmt func(float64) string, empty string) func(x, y, w, h int, p *painter) []func() {
		return func(x, y, w, h int, p *painter) []func() {
			if len(vals) == 0 {
				return message(empty)(x, y, w, h, p)
			}
			hi := 0.0
			for _, cnt := range vals {
				hi = math.Max(hi, cnt)
			}
			if hi == 0 {
				return message(empty)(x, y, w, h, p)
			}
			n := len(vals)
			slotW := w / n
			// show every label if they fit, otherwise every 2nd, 3rd … (always the last one)
			widest := 0
			for _, l := range labels {
				widest = max(widest, a.textW(l, a.font))
			}
			step := 1
			for step < n && widest+px(6) > slotW*step {
				step++
			}
			// numbers on the bars: every bar if they fit, else every 2nd, 3rd …
			numW := 0
			for _, cnt := range vals {
				if cnt > 0 {
					numW = max(numW, a.textW(valFmt(cnt), a.font))
				}
			}
			numStep := 1
			for numStep < n && numW+px(4) > slotW*numStep {
				numStep++
			}
			var out []func()
			for b, cnt := range vals {
				showNum := b%numStep == 0
				last := b == n-1 && b%step != 0 && (b%step)*slotW >= widest+px(6)
				showLbl := b%step == 0 || last
				bh := int(float64(h-px(20)) * cnt / hi)
				bx := x + b*slotW + slotW/8
				p.rect(bx, y+h-bh, max(1, slotW*3/4), bh, color, 220)
				lbl, num, bxx, sw, top := labels[b], valFmt(cnt), x+b*slotW, slotW, y+h-bh
				out = append(out, func() {
					if showLbl {
						text(lbl, bxx-px(30), y+h+px(4), sw+px(60), px(18), t.Muted, a.font, DT_CENTER|DT_SINGLELINE)
					}
					if cnt > 0 && showNum {
						text(num, bxx-px(10), top-px(18), sw+px(20), px(18), t.Text, a.font, DT_CENTER|DT_SINGLELINE)
					}
				})
			}
			return out
		}
	}
	histogram := func(vals, edges []float64, labels []string, color uint32, empty string) func(x, y, w, h int, p *painter) []func() {
		counts := make([]float64, len(labels))
		for _, vv := range vals {
			for b := len(edges) - 1; b >= 0; b-- {
				if vv >= edges[b] {
					counts[b]++
					break
				}
			}
		}
		if len(vals) == 0 {
			counts = nil
		}
		return labelledBars(counts, labels, color, func(f float64) string { return fmt.Sprintf("%.0f", f) }, empty)
	}
	// hbars: a ranked list with bars, using the whole card width
	hbars := func(items []GroupCount, color uint32, empty string) func(x, y, w, h int, p *painter) []func() {
		return func(x, y, w, h int, p *painter) []func() {
			if len(items) == 0 {
				return message(empty)(x, y, w, h, p)
			}
			x0, W := x-px(60), w+px(60)
			h += px(14)
			n := min(len(items), max(1, h/px(18)))
			rowH := min(h/n, px(26))
			hi := 1
			for _, it := range items[:n] {
				hi = max(hi, it.Count)
			}
			nameW, valW := W*40/100, px(104)
			var out []func()
			for i, it := range items[:n] {
				yy := y + i*rowH
				bw := max(1, (W-nameW-valW)*it.Count/hi)
				bh := min(rowH*3/5, px(14))
				p.rect(x0+nameW, yy+(rowH-bh)/2, bw, bh, color, 220)
				it, bx := it, x0+nameW+bw+px(6)
				out = append(out, func() {
					text(it.Name, x0, yy, nameW-px(8), rowH, t.Text, a.font, DT_SINGLELINE|DT_VCENTER|DT_END_ELLIPSIS)
					text(fmt.Sprintf("%s · %s", groupDigits(fmt.Sprint(it.Count), false), shortKr(it.Median)), bx, yy, valW+px(40), rowH, t.Muted, a.font, DT_SINGLELINE|DT_VCENTER)
				})
			}
			return out
		}
	}
	// cheapTable: the cheapest listings as a small table
	cheapTable := func(recs []MarketRec) func(x, y, w, h int, p *painter) []func() {
		return func(x, y, w, h int, p *painter) []func() {
			if len(recs) == 0 {
				return message("Nothing for sale.")(x, y, w, h, p)
			}
			x0, W := x-px(60), w+px(60)
			h += px(14)
			rowH := px(19)
			n := min(len(recs), max(1, h/rowH))
			cPrice, cYear, cKm, cPlace := px(46), px(40), px(62), W*22/100
			if W < px(420) { // narrow card: the title matters more than the place
				cPlace = 0
			}
			if W < px(320) {
				cKm = 0
			}
			cTitle := W - cPrice - cYear - cKm - cPlace - px(24)
			var out []func()
			for i, r := range recs[:n] {
				yy := y + i*rowH
				r := r
				out = append(out, func() {
					xx := x0
					text(shortKr(r.Price), xx, yy, cPrice, rowH, t.Text, a.bold, DT_SINGLELINE|DT_VCENTER|DT_RIGHT)
					xx += cPrice + px(8)
					text(r.Title, xx, yy, cTitle, rowH, t.Text, a.font, DT_SINGLELINE|DT_VCENTER|DT_END_ELLIPSIS)
					xx += cTitle + px(6)
					if r.Year > 0 {
						text(fmt.Sprint(r.Year), xx, yy, cYear, rowH, t.Muted, a.font, DT_SINGLELINE|DT_VCENTER)
					}
					xx += cYear + px(4)
					if r.Km > 0 && cKm > 0 {
						text(shortKr(float64(r.Km))+" km", xx, yy, cKm, rowH, t.Muted, a.font, DT_SINGLELINE|DT_VCENTER)
					}
					xx += cKm + px(6)
					if cPlace > 0 {
						text(r.Loc, xx, yy, cPlace, rowH, t.Muted, a.font, DT_SINGLELINE|DT_VCENTER|DT_END_ELLIPSIS)
					}
				})
			}
			return out
		}
	}
	scatter := func(pts []ScatterPoint, color uint32) func(x, y, w, h int, p *painter) []func() {
		return func(x, y, w, h int, p *painter) []func() {
			if len(pts) < 3 {
				return message("Not enough listings with km yet.")(x, y, w, h, p)
			}
			xs, ys := make([]float64, len(pts)), make([]float64, len(pts))
			for i, q := range pts {
				xs[i], ys[i] = q.X, q.Y
			}
			sort.Float64s(xs)
			sort.Float64s(ys)
			xhi := xs[len(xs)*97/100] * 1.05 // ignore the most extreme 3 %
			yhi := ys[len(ys)*97/100] * 1.1
			gridY(x, y, w, h, 0, yhi, shortKr)
			for _, q := range pts {
				if q.X > xhi || q.Y > yhi {
					continue
				}
				p.dot(x+int(float64(w)*q.X/xhi), y+h-int(float64(h)*q.Y/yhi), max(1, px(2)), color)
			}
			kmMax := shortKr(xhi)
			texts = append(texts, func() {
				text("0 km", x, y+h+px(4), px(80), px(18), t.Muted, a.font, DT_LEFT|DT_SINGLELINE)
				text(kmMax+" km", x+w-px(90), y+h+px(4), px(90), px(18), t.Muted, a.font, DT_RIGHT|DT_SINGLELINE)
			})
			return nil
		}
	}

	// price spread around the median
	var pEdges []float64
	pLabels := []string{"−50", "−25", "−10", "±10", "+10", "+25", "+50"}
	if len(v.Prices) > 0 {
		m := median(v.Prices)
		for _, f := range []float64{0, 0.5, 0.75, 0.9, 1.1, 1.25, 1.5} {
			pEdges = append(pEdges, m*f)
		}
	}
	domEdges := []float64{0, 1, 3, 7, 14, 30}
	domLabels := []string{"<1 d", "1–3", "3–7", "1–2 w", "2–4 w", ">4 w"}

	medianSub, medianVal := "", "–"
	if v.MedianNow > 0 {
		medianVal = kr(v.MedianNow)
		if v.MedianStart > 0 {
			ch := (v.MedianNow - v.MedianStart) / v.MedianStart * 100
			if math.Abs(ch) < 0.5 {
				medianSub = "unchanged in the period"
			} else {
				medianSub = fmt.Sprintf("%+.0f%% in the period", ch)
			}
		}
	}
	avg := "–"
	if v.MedianDays > 0 {
		avg = fmt.Sprintf("%.1f days", v.MedianDays)
	}

	var kpis []kpi
	var charts []chartDef
	if c.content != nil && c.sweep == nil {
		kpis, charts = c.content(&chartKit{line: lineChart, bars: barChart, labelled: labelledBars, hist: histogram, message: message,
			accent: t.Accent, green: green, orange: orange, purple: purple}, v)
	} else if sv := c.sweep; sv != nil {
		soldVal, soldSub := "–", "needs two or more sweeps"
		if sv.SoldMedian > 0 {
			soldVal, soldSub = kr(sv.SoldMedian), fmt.Sprintf("median of %d that went", v.GoneSum)
		}
		kpis = []kpi{
			{"For sale now", groupDigits(fmt.Sprint(v.ActiveNow), false), c.title},
			{"New listings", groupDigits(fmt.Sprint(v.NewSum), false), "in the period"},
			{"Sold or removed", groupDigits(fmt.Sprint(v.GoneSum), false), "in the period"},
			{"Median asking price", medianVal, medianSub},
			{"Time on FINN", avg, "average before gone"},
			{"Last price before gone", soldVal, soldSub},
		}
		var yv []float64
		var yl []string
		for _, yp := range sv.ByYear {
			yv = append(yv, yp.Median)
			yl = append(yl, fmt.Sprintf("'%02d", yp.Year%100))
		}
		count := func(f float64) string { return groupDigits(fmt.Sprintf("%.0f", f), false) }
		var wd []float64
		if sv.NewSum > 0 {
			wd = sv.Weekday[:]
		}
		mixNote := "for sale now, whatever is chosen above"
		if sv.MixMedian[0]+sv.MixMedian[1]+sv.MixMedian[2] > 0 {
			mixNote = fmt.Sprintf("median %s · %s · %s kr", shortKr(sv.MixMedian[0]), shortKr(sv.MixMedian[1]), shortKr(sv.MixMedian[2]))
		}
		lib := map[string]chartDef{
			"active":  {title: "Listings for sale", note: "from each sweep", draw: lineChart(v.Active, t.Accent, false)},
			"median":  {title: "Median asking price", note: "of listings for sale", draw: lineChart(v.Median, green, true)},
			"newgone": {title: "New and sold", draw: barChart(v.New, v.Gone, t.Accent, orange), legend: [][2]any{{"new", t.Accent}, {"sold/removed", orange}}},
			"spread":  {title: "Price spread now", note: "% under / over the median", draw: histogram(v.Prices, pEdges, pLabels, purple, "No prices yet.")},
			"year":    {title: "Median price by model year", note: "for sale, 3 or more per year", draw: labelledBars(yv, yl, green, shortKr, "No model years in this data.")},
			"kept": {title: "Value kept by age, %", note: "used · age in years · 100 = youngest with data",
				draw: labelledBars(sv.KeptByAge, sv.AgeLabels, green, func(f float64) string { return fmt.Sprintf("%.0f", f) }, "Needs 3 or more used listings per age.")},
			"km":     {title: "Price and kilometres", note: "each dot is a listing for sale", draw: scatter(sv.Scatter, purple)},
			"kmband": {title: "Median price by kilometres", note: "for sale, 3 or more per band", draw: labelledBars(sv.KmBands, sv.KmLabels, purple, shortKr, "No kilometres given in these listings.")},
			"mix": {title: "Who is selling", note: mixNote,
				draw: labelledBars(sv.Mix[:], []string{"New", "Used, dealer", "Used, private"}, t.Accent, count, "Nothing for sale.")},
			"top":      {title: "Most listed " + orStr(sv.TopWhat, "makes"), note: "for sale now · count · median price", draw: hbars(sv.Top, t.Accent, "Nothing for sale.")},
			"cheapest": {title: "Cheapest for sale now", note: "price · listing · year · km · place", draw: cheapTable(sv.Cheapest)},
			"dom": {title: "Time on FINN", note: "for listings that went in the period",
				draw: histogram(v.DaysOnMkt, domEdges, domLabels, t.Accent, "Nothing has gone yet – needs two or more sweeps.")},
			"weekday": {title: "New listings by weekday", note: "which days sellers post", draw: labelledBars(wd, []string{"Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"}, green, count, "No new listings in the period yet.")},
		}
		ids := c.charts
		if len(ids) == 0 {
			ids = defaultVehicleCharts
			if !sv.Vehicle {
				ids = defaultOtherCharts
			}
		}
		for _, mc := range marketCharts {
			if !containsStr(ids, mc.ID) {
				continue
			}
			cd := lib[mc.ID]
			if mc.VehicleOnly && !sv.Vehicle {
				cd.draw = message("Only for vehicles.")
			}
			charts = append(charts, cd)
		}
	} else {
		kpis = []kpi{
			{"For sale now", fmt.Sprint(v.ActiveNow), "tracked listings"},
			{"New listings", fmt.Sprint(v.NewSum), "in the period"},
			{"Sold or removed", fmt.Sprint(v.GoneSum), "in the period"},
			{"Median price", medianVal, medianSub},
			{"Time on FINN", avg, "average before gone"},
			{"Good buys found", fmt.Sprint(v.DealsSum), fmt.Sprintf("+ %d price cuts", v.DropsSum)},
		}
		if !v.OneSearch {
			kpis[3].value, kpis[3].sub = "–", "pick one search"
		}
		deals := make([]float64, nDays)
		drops := make([]float64, nDays)
		func() {
			a.st.mu.Lock()
			defer a.st.mu.Unlock()
			idx := map[string]int{}
			for i, d := range v.Days {
				idx[d] = i
			}
			want := c.searchKey()
			for _, sr := range a.st.Searches {
				if v.OneSearch && sr.ID != want {
					continue
				}
				for _, d := range a.st.Stats[sr.ID] {
					if i, ok := idx[d.Day]; ok {
						deals[i] += float64(d.Deals)
						drops[i] += float64(d.Drops)
					}
				}
			}
		}()
		pick := message("Choose one search above to see prices.")
		charts = []chartDef{
			{title: "Listings for sale", note: "per day", draw: lineChart(v.Active, t.Accent, false)},
			{title: "Median price", note: "of listings for sale", draw: pick},
			{title: "New and sold per day", draw: barChart(v.New, v.Gone, t.Accent, orange), legend: [][2]any{{"new", t.Accent}, {"sold/removed", orange}}},
			{title: "Price spread now", note: "% under / over the median", draw: pick},
			{title: "Time on FINN", note: "for listings that went in the period", draw: histogram(v.DaysOnMkt, domEdges, domLabels, t.Accent, "Nothing has sold or been removed in this period yet.")},
			{title: "Good buys and price cuts", draw: barChart(deals, drops, green, orange), legend: [][2]any{{"good buys", green}, {"price cuts", orange}}},
		}
		if v.OneSearch {
			charts[1].draw = lineChart(v.Median, green, true)
			charts[3].draw = histogram(v.Prices, pEdges, pLabels, purple, "No prices yet.")
		}
	}

	if len(kpis) == 0 {
		return
	}
	gap := px(12)
	tileW := (W - gap*(len(kpis)-1)) / len(kpis)
	tileH := px(84)
	for i, k := range kpis {
		x := i * (tileW + gap)
		card(x, 0, tileW, tileH)
		text(k.label, x+px(14), px(10), tileW-px(20), px(20), t.Muted, a.font, DT_SINGLELINE|DT_END_ELLIPSIS)
		text(k.value, x+px(14), px(30), tileW-px(20), px(30), t.Text, a.big, DT_SINGLELINE|DT_END_ELLIPSIS)
		text(k.sub, x+px(14), px(60), tileW-px(20), px(20), t.Muted, a.font, DT_SINGLELINE|DT_END_ELLIPSIS)
	}
	top := tileH + gap
	cols := 3
	if len(charts) <= 4 && len(charts) != 3 {
		cols = 2
	}
	if len(charts) == 1 {
		cols = 1
	}
	rows := (len(charts) + cols - 1) / cols
	cw := (W - (cols-1)*gap) / cols
	ch := (H - top - (rows-1)*gap) / max(1, rows)
	if ch < px(120) {
		ch = px(120)
	}
	slot := func(i int) (int, int) { return (i % cols) * (cw + gap), top + (i/cols)*(ch+gap) }
	p := newPainter(hdc)
	var later []func()
	for i, cd := range charts {
		x, y := slot(i)
		card(x, y, cw, ch)
		title, note, legend := cd.title, cd.note, cd.legend
		later = append(later, func() {
			legW := 0
			for _, l := range legend {
				legW += a.textW(l[0].(string), a.font) + px(28)
			}
			ly, noteW := y+px(10), cw-px(28)
			if len(legend) > 0 && a.textW(title, a.bold)+legW+px(12) > cw-px(28) {
				ly = y + px(30) // no room beside the title: legend goes on the second line
				noteW -= legW
			}
			text(title, x+px(14), y+px(10), cw-px(28), px(20), t.Text, a.bold, DT_SINGLELINE|DT_END_ELLIPSIS)
			if note != "" && noteW > px(40) {
				text(note, x+px(14), y+px(30), noteW, px(18), t.Muted, a.font, DT_SINGLELINE|DT_END_ELLIPSIS)
			}
			xx := x + cw - px(14)
			for j := len(legend) - 1; j >= 0; j-- {
				s, col := legend[j][0].(string), legend[j][1].(uint32)
				w := a.textW(s, a.font)
				xx -= w
				text(s, xx, ly, w+px(4), px(20), t.Muted, a.font, DT_SINGLELINE)
				xx -= px(16)
				fillRect(hdc, RECT{int32(xx), int32(ly + px(5)), int32(xx + px(10)), int32(ly + px(15))}, col)
				xx -= px(12)
			}
		})
		plotX, plotY := x+px(74), y+px(58)
		plotW, plotH := cw-px(74)-px(18), ch-px(58)-px(30)
		if plotH < px(30) || cd.draw == nil {
			continue
		}
		later = append(later, cd.draw(plotX, plotY, plotW, plotH, p)...)
	}
	p.close()
	for _, f := range texts {
		f()
	}
	for _, f := range later {
		f()
	}
}

func dayLabel(d string) string {
	t, err := time.Parse(dayFmt, d)
	if err != nil {
		return d
	}
	return t.Format("2 Jan")
}

// searchKey is the selected search ("" = all searches).
func (c *StatsCanvas) searchKey() string {
	a := c.a
	sel := cbSel(a.statSearch)
	if sel > 0 && sel-1 < len(a.statIDs) {
		return a.statIDs[sel-1]
	}
	return ""
}

// refreshStats rebuilds the search list and the chart data (Kuppjeger's own statistics).
func (a *App) refreshStats() {
	if appMode == modeBuilder {
		a.refreshBuilderStats(false)
		return
	}
	a.st.mu.Lock()
	var ids, names []string
	for _, s := range a.st.Searches {
		ids, names = append(ids, s.ID), append(names, s.Name)
	}
	a.st.mu.Unlock()
	if strings.Join(ids, ",") != strings.Join(a.statIDs, ",") {
		old := a.canvas.searchKey()
		sendMsg(a.statSearch, CB_RESETCONTENT, 0, 0)
		sendMsg(a.statSearch, CB_ADDSTRING, 0, uintptr(unsafe.Pointer(u16("All searches"))))
		sel := 0
		for i, n := range names {
			sendMsg(a.statSearch, CB_ADDSTRING, 0, uintptr(unsafe.Pointer(u16(n))))
			if ids[i] == old {
				sel = i + 1
			}
		}
		sendMsg(a.statSearch, CB_SETCURSEL, uintptr(sel), 0)
		a.statIDs = ids
	}
	days := []int{7, 30, 90, 365}[max(0, min(3, cbSel(a.statPeriod)))]
	a.canvas.sweep = nil
	a.st.mu.Lock()
	a.canvas.view = a.st.buildStats(a.canvas.searchKey(), days, time.Now())
	a.st.mu.Unlock()
	pInvalidateRect.Call(a.canvas.h, 0, 0)
}

func stripCount(s string) string {
	if i := strings.LastIndex(s, "  ("); i > 0 {
		return s[:i]
	}
	return s
}

func (a *App) comboText(h uintptr) string {
	i := cbSel(h)
	if i < 0 {
		return ""
	}
	n := sendMsg(h, CB_GETLBTEXTLEN, uintptr(i), 0)
	if int(int32(n)) < 0 {
		return ""
	}
	buf := make([]uint16, n+1)
	sendMsg(h, CB_GETLBTEXT, uintptr(i), uintptr(unsafe.Pointer(&buf[0])))
	return syscall.UTF16ToString(buf)
}

// fillGroupCombo lists makes or models with their counts, keeping the choice.
func (a *App) fillGroupCombo(h uintptr, all string, groups []GroupCount, cur string) {
	items := []string{all}
	sel := 0
	for i, g := range groups {
		if i >= 150 {
			break
		}
		items = append(items, fmt.Sprintf("%s  (%d)", g.Name, g.Count))
		if g.Name == cur {
			sel = len(items) - 1
		}
	}
	sig := strings.Join(items, "\x1f")
	if a.comboSig[h] == sig {
		return
	}
	a.comboSig[h] = sig
	sendMsg(h, CB_RESETCONTENT, 0, 0)
	for _, it := range items {
		sendMsg(h, CB_ADDSTRING, 0, uintptr(unsafe.Pointer(u16(it))))
	}
	sendMsg(h, CB_SETCURSEL, uintptr(sel), 0)
}

// fillKeyCombo lists groups (makes, or model families with their variants
// indented below) and remembers the key behind each line, keeping the choice.
func (a *App) fillKeyCombo(h uintptr, all string, groups []GroupCount, cur string) {
	items, keys := []string{all}, []string{""}
	sel := 0
	for _, g := range groups {
		if len(items) > 400 {
			break
		}
		indent := ""
		if g.Level > 0 {
			indent = "      "
		}
		items = append(items, fmt.Sprintf("%s%s  (%d)", indent, g.Name, g.Count))
		keys = append(keys, g.Key)
		if g.Key == cur {
			sel = len(items) - 1
		}
	}
	sig := strings.Join(items, "\x1f")
	a.comboKeys[h] = keys
	if a.comboSig[h] == sig {
		if cbSel(h) != sel {
			sendMsg(h, CB_SETCURSEL, uintptr(sel), 0)
		}
		return
	}
	a.comboSig[h] = sig
	sendMsg(h, CB_RESETCONTENT, 0, 0)
	for _, it := range items {
		sendMsg(h, CB_ADDSTRING, 0, uintptr(unsafe.Pointer(u16(it))))
	}
	sendMsg(h, CB_SETCURSEL, uintptr(sel), 0)
}

// comboKey gives the key behind the chosen line of a fillKeyCombo list.
func (a *App) comboKey(h uintptr) string {
	i, ks := cbSel(h), a.comboKeys[h]
	if i < 0 || i >= len(ks) {
		return ""
	}
	return ks[i]
}

func (a *App) showStatsFor(id string) {
	a.showPage(pgStats)
	for i, sid := range a.statIDs {
		if sid == id {
			sendMsg(a.statSearch, CB_SETCURSEL, uintptr(i+1), 0)
		}
	}
	a.refreshStats()
}

func safeFileName(s string) string {
	var b strings.Builder
	for _, r := range s {
		if strings.ContainsRune(`<>:"/\|?*`, r) || r < 32 {
			b.WriteRune('-')
		} else {
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}
