//go:build windows

package main

import (
	"fmt"
	"math"
	"strings"
	"unsafe"
)

// paintMarket draws a collected category: comparison chips, number tiles and
// the chosen charts – or, in a chart window, one chart filling the window.
func (c *StatsCanvas) paintMarket(hdc uintptr, W, H int) {
	a := c.a
	t := a.theme
	px := a.px
	p := newPainter(hdc)
	d := &drawCtx{a: a, t: t, hdc: hdc, p: p}
	c.hits = nil
	defer func() { c.hovers = d.hovers }()
	top := 0

	if c.single == "" {
		// comparison chips
		if c.chips != nil {
			cx, cy := 0, 0
			chipH := px(26)
			d.text("Compare:", cx, cy, px(70), chipH, t.Muted, a.font, DT_SINGLELINE|DT_VCENTER)
			cx += px(72)
			chip := func(label string, fg, bg uint32, fn func()) {
				w := a.textW(label, a.font) + px(20)
				if cx+w > W {
					return
				}
				fillRect(hdc, RECT{int32(cx), int32(cy), int32(cx + w), int32(cy + chipH)}, bg)
				d.text(label, cx, cy, w, chipH, fg, a.font, DT_SINGLELINE|DT_VCENTER|DT_CENTER)
				c.hits = append(c.hits, hitArea{RECT{int32(cx), int32(cy), int32(cx + w), int32(cy + chipH)}, fn})
				cx += w + px(8)
			}
			for _, ch := range c.chips {
				chip(ch.label, ch.fg, ch.bg, ch.fn)
			}
			top = chipH + px(10)
		}
		// number tiles: one value per series
		tiles := c.numberTiles(false)
		gap := px(12)
		tileW := (W - gap*(len(tiles)-1)) / len(tiles)
		tileH := px(84)
		for i, tl := range tiles {
			c.drawNumTile(d, tl, i*(tileW+gap), top, tileW, tileH)
		}
		top += tileH + gap
	}

	ids := c.charts
	if c.single != "" {
		ids = []string{c.single}
	}
	var dss []dataset
	var dsIDs []string
	for _, mc := range chartList() {
		if !containsStr(ids, mc.ID) {
			continue
		}
		dss = append(dss, c.chartDataset(mc))
		dsIDs = append(dsIDs, mc.ID)
	}
	gap := px(12)
	cols := 3
	if len(dss) <= 4 && len(dss) != 3 {
		cols = 2
	}
	if len(dss) == 1 {
		cols = 1
	}
	rows := (len(dss) + cols - 1) / max(1, cols)
	cw := (W - (cols-1)*gap) / cols
	ch := (H - top - (rows-1)*gap) / max(1, rows)
	if ch < px(120) {
		ch = px(120)
	}
	for i := range dss {
		x, y := (i%cols)*(cw+gap), top+(i/cols)*(ch+gap)
		c.drawChartCard(d, dsIDs[i], &dss[i], x, y, cw, ch)
	}
	p.close()
	for _, f := range d.texts {
		f()
	}
	c.drawTip(d, W, H)
}

// numTile is one number tile: a label, one value per series, a note.
type numTile struct {
	id, label string
	vals      []string
	sub       string
}

// numberTiles are the key numbers of what is shown (all = also the extra
// ones only the dashboard offers).
func (c *StatsCanvas) numberTiles(all bool) []numTile {
	ss := c.series
	multi := len(ss) > 1
	val := func(f func(v *SweepView) string) []string {
		var out []string
		for i := range ss {
			out = append(out, f(&ss[i].V))
		}
		return out
	}
	money := func(x float64) string {
		if x <= 0 || math.IsNaN(x) {
			return "–"
		}
		if multi {
			return shortKr(x)
		}
		return kr(x)
	}
	v0 := ss[0].V
	medianSub := ""
	if v0.MedianNow > 0 && v0.MedianStart > 0 {
		ch := (v0.MedianNow - v0.MedianStart) / v0.MedianStart * 100
		medianSub = fmt.Sprintf("%+.0f%% in the period", ch)
		if math.Abs(ch) < 0.5 {
			medianSub = "unchanged in the period"
		}
	}
	soldSub := "needs two or more sweeps"
	if v0.SoldMedian > 0 {
		soldSub = fmt.Sprintf("median of %d that went", v0.GoneSum)
	}
	tiles := []numTile{
		{"n:forsale", "For sale now", val(func(v *SweepView) string { return countFmt(float64(v.ActiveNow)) }), c.title},
		{"n:new", "New listings", val(func(v *SweepView) string { return countFmt(float64(v.NewSum)) }), "in the period"},
		{"n:gone", "Sold or removed", val(func(v *SweepView) string { return countFmt(float64(v.GoneSum)) }), "in the period"},
		{"n:median", "Median asking price", val(func(v *SweepView) string { return money(v.MedianNow) }), medianSub},
		{"n:days", "Time on FINN", val(func(v *SweepView) string {
			if v.AvgDays <= 0 {
				return "–"
			}
			if multi {
				return fmt.Sprintf("%.0f d", v.AvgDays)
			}
			return fmt.Sprintf("%.1f days", v.AvgDays)
		}), "average before gone"},
		{"n:sold", "Last price before gone", val(func(v *SweepView) string { return money(v.SoldMedian) }), soldSub},
	}
	if !all {
		return tiles
	}
	pct := func(n, of int) string {
		if of <= 0 {
			return "–"
		}
		return fmt.Sprintf("%.0f %%", 100*float64(n)/float64(of))
	}
	return append(tiles,
		numTile{"n:register", "Checked against the register", val(func(v *SweepView) string { return pct(v.Reg.Checked(), v.Reg.Checkable()) }), "Statens vegvesen"},
		numTile{"n:private", "Sold by private sellers", val(func(v *SweepView) string {
			return pct(int(v.Mix[2]), int(v.Mix[0]+v.Mix[1]+v.Mix[2]))
		}), "of those for sale now"},
		numTile{"n:cheapest", "Cheapest for sale", val(func(v *SweepView) string {
			if len(v.Cheapest) == 0 {
				return "–"
			}
			return money(v.Cheapest[0].Price)
		}), "after the filters"},
	)
}

// drawNumTile draws one number tile.
func (c *StatsCanvas) drawNumTile(d *drawCtx, tl numTile, x, y, w, h int) {
	a, t, px := c.a, c.a.theme, c.a.px
	fillRect(d.hdc, RECT{int32(x), int32(y), int32(x + w), int32(y + h)}, t.Line)
	fillRect(d.hdc, RECT{int32(x + 1), int32(y + 1), int32(x + w - 1), int32(y + h - 1)}, t.Panel)
	d.text(tl.label, x+px(14), y+px(10), w-px(20), px(20), t.Muted, a.font, DT_SINGLELINE|DT_END_ELLIPSIS)
	if len(tl.vals) == 1 {
		vy := y + px(30)
		if h > px(110) { // a tall tile: the number in the middle
			vy = y + (h-px(30))/2
		}
		d.text(tl.vals[0], x+px(14), vy, w-px(20), px(30), t.Text, a.big, DT_SINGLELINE|DT_END_ELLIPSIS)
		if vy+px(50) <= y+h {
			d.text(tl.sub, x+px(14), vy+px(30), w-px(20), px(20), t.Muted, a.font, DT_SINGLELINE|DT_END_ELLIPSIS)
		}
		return
	}
	// one coloured value per series, two per line
	for j, s := range tl.vals {
		cw := (w - px(24)) / 2
		vx, vy := x+px(14)+(j%2)*cw, y+px(32)+(j/2)*px(22)
		d.text(s, vx, vy, cw, px(22), c.series[j].Color, a.bold, DT_SINGLELINE|DT_END_ELLIPSIS)
	}
}

// chartDataset works out one chart of what is shown.
func (c *StatsCanvas) chartDataset(mc marketChart) dataset {
	ds := marketDataset(mc.ID, c.series, c.a.theme)
	c.attachClick(mc.ID, &ds)
	if mc.VehicleOnly && !c.series[0].V.Vehicle {
		ds.Forms, ds.Series, ds.Points, ds.Rows, ds.Empty = []string{fBars}, nil, nil, nil, "Only for vehicles."
	}
	return ds
}

// drawChartCard draws one chart in a card: title, note, conclusion, buttons.
func (c *StatsCanvas) drawChartCard(d *drawCtx, id string, ds *dataset, x, y, cw, ch int) {
	a, t, px, hdc := c.a, c.a.theme, c.a.px, d.hdc
	fillRect(hdc, RECT{int32(x), int32(y), int32(x + cw), int32(y + ch)}, t.Line)
	fillRect(hdc, RECT{int32(x + 1), int32(y + 1), int32(x + cw - 1), int32(y + ch - 1)}, t.Panel)
	form := c.formFor(id, ds)
	// top right: [form ▾] [open ↗]
	bx := x + cw - px(10)
	if c.single == "" && c.onOpen != nil {
		bw := px(24)
		bx -= bw
		r := RECT{int32(bx), int32(y + px(8)), int32(bx + bw), int32(y + px(30))}
		d.text("⧉", bx, y+px(8), bw, px(22), t.Muted, a.bold, DT_SINGLELINE|DT_CENTER|DT_VCENTER)
		id := id
		c.hits = append(c.hits, hitArea{r, func() { c.onOpen(id) }})
		bx -= px(4)
	}
	if len(ds.Forms) > 1 || scalable(form) && c.setScale != nil {
		label := formNames[form] + " ▾"
		bw := a.textW(label, a.font) + px(14)
		bx -= bw
		r := RECT{int32(bx), int32(y + px(8)), int32(bx + bw), int32(y + px(30))}
		fillRect(hdc, r, mix(t.Panel, t.Line, 0.5))
		d.text(label, bx, y+px(8), bw, px(22), t.Text, a.font, DT_SINGLELINE|DT_CENTER|DT_VCENTER)
		id, forms := id, ds.Forms
		c.hits = append(c.hits, hitArea{r, func() { c.pickForm(id, forms, r) }})
	}
	titleW := bx - x - px(20)
	d.text(ds.Title, x+px(14), y+px(10), titleW, px(20), t.Text, a.bold, DT_SINGLELINE|DT_END_ELLIPSIS)
	noteY := y + px(30)
	if ds.Legend && len(ds.Series) > 1 {
		lx := x + px(14)
		for _, s := range ds.Series {
			w := a.textW(s.Name, a.font) + px(28)
			if lx+w > x+cw-px(10) {
				break
			}
			fillRect(hdc, RECT{int32(lx), int32(noteY + px(5)), int32(lx + px(10)), int32(noteY + px(15))}, s.Color)
			d.text(s.Name, lx+px(14), noteY, w, px(20), t.Muted, a.font, DT_SINGLELINE)
			lx += w
		}
	} else if ds.Note != "" {
		d.text(ds.Note, x+px(14), noteY, cw-px(28), px(18), t.Muted, a.font, DT_SINGLELINE|DT_END_ELLIPSIS)
	}
	extra := 0
	if ds.Insight != "" { // the chart's conclusion in words
		d.text("→ "+ds.Insight, x+px(14), noteY+px(19), cw-px(28), px(18), t.Accent, a.font, DT_SINGLELINE|DT_END_ELLIPSIS)
		extra = px(18)
	}
	plotX, plotY := x+px(74), y+px(58)+extra
	plotW, plotH := cw-px(74)-px(18), ch-px(58)-px(30)-extra
	if plotH < px(30) {
		return
	}
	d.scale = ChartScale{}
	if c.getScale != nil && scalable(form) {
		d.scale = c.getScale(id)
	}
	d.render(ds, form, plotX, plotY, plotW, plotH)
}

// drawTip draws the hover tip near the mouse, kept inside the canvas.
func (c *StatsCanvas) drawTip(d *drawCtx, W, H int) {
	if c.tip == "" {
		return
	}
	a := c.a
	lines := strings.Split(c.tip, "\n")
	w := 0
	for i, l := range lines {
		f := a.font
		if i == 0 {
			f = a.bold // the first line is drawn bold
		}
		w = max(w, a.textW(l, f))
	}
	lh := a.px(19)
	w += a.px(20)
	h := len(lines)*lh + a.px(10)
	x, y := int(c.tipX)+a.px(14), int(c.tipY)+a.px(16)
	if x+w > W {
		x = int(c.tipX) - w - a.px(8)
	}
	if y+h > H {
		y = int(c.tipY) - h - a.px(8)
	}
	x, y = max(0, x), max(0, y)
	fillRect(d.hdc, RECT{int32(x), int32(y), int32(x + w), int32(y + h)}, a.theme.Line)
	fillRect(d.hdc, RECT{int32(x + 1), int32(y + 1), int32(x + w - 1), int32(y + h - 1)}, mix(a.theme.Panel, a.theme.Bg, 0.3))
	for i, l := range lines {
		col, font := a.theme.Text, a.font
		if i == 0 {
			font = a.bold
		}
		if strings.HasPrefix(l, "(") {
			col = a.theme.Muted
		}
		d.text(l, x+a.px(10), y+a.px(5)+i*lh, w-a.px(14), lh, col, font, DT_SINGLELINE|DT_VCENTER)
	}
}

// hoverAt finds the hover spot under a point.
func (c *StatsCanvas) hoverAt(x, y int32) *hoverArea {
	for i := len(c.hovers) - 1; i >= 0; i-- { // later spots (inner) win
		r := c.hovers[i].r
		if x >= r.Left && x < r.Right && y >= r.Top && y < r.Bottom {
			return &c.hovers[i]
		}
	}
	return nil
}

// attachClick says what clicking a chart's bars, slices or cells filters on.
func (c *StatsCanvas) attachClick(id string, ds *dataset) {
	if c.onFilter == nil {
		return
	}
	switch id {
	case "year", "range":
		labels := ds.Labels
		ds.Click = func(i, _ int) { c.onFilter("year", fmt.Sprint(yearOf(labels[i]))) }
	case "heat":
		rows := ds.HeatRows
		ds.Click = func(r, _ int) { c.onFilter("year", rows[r]) }
	default:
		if !strings.HasPrefix(id, "u:") {
			return
		}
		fallthrough
	case "mix", "top":
		if len(ds.Keys) == len(ds.Labels) && len(ds.Keys) > 0 {
			keys := ds.Keys
			ds.Click = func(i, _ int) {
				if keys[i] == "" {
					return
				}
				kind, val, _ := strings.Cut(keys[i], ":")
				if kind == "f" || kind == "v" {
					kind, val = "model", keys[i]
				}
				c.onFilter(kind, val)
			}
		}
	}
}

// formFor gives the form a chart is drawn in (the user's choice if allowed).
func (c *StatsCanvas) formFor(id string, ds *dataset) string {
	f := ""
	if c.getForm != nil {
		f = c.getForm(id)
	}
	if f != "" && containsStr(ds.Forms, f) {
		return f
	}
	if len(ds.Forms) > 0 {
		return ds.Forms[0]
	}
	return fBars
}

// pickForm shows the form menu under the chart's form button.
func (c *StatsCanvas) pickForm(id string, forms []string, r RECT) {
	m, _, _ := pCreatePopupMenu.Call()
	defer pDestroyMenu.Call(m)
	cur := c.formFor(id, &dataset{Forms: forms})
	if len(forms) > 1 {
		for i, f := range forms {
			flags := uintptr(MF_STRING)
			if f == cur {
				flags |= MF_CHECKED
			}
			pAppendMenuW.Call(m, flags, uintptr(i+1), uintptr(unsafe.Pointer(u16(formNames[f]))))
		}
	}
	// the value axis
	var sc ChartScale
	if c.getScale != nil {
		sc = c.getScale(id)
	}
	if scalable(cur) && c.setScale != nil {
		if len(forms) > 1 {
			pAppendMenuW.Call(m, MF_SEPARATOR, 0, 0)
		}
		for i, it := range []struct{ mode, text string }{
			{"", "Scale: automatic"}, {"zero", "Scale: start at zero"}, {"zoom", "Scale: zoom to the data"},
			{"log", "Scale: logarithmic (good for prices far apart)"}, {"fixed", "Scale: my own min and max…"},
		} {
			flags := uintptr(MF_STRING)
			if sc.Mode == it.mode {
				flags |= MF_CHECKED
			}
			pAppendMenuW.Call(m, flags, uintptr(100+i), uintptr(unsafe.Pointer(u16(it.text))))
		}
	}
	if _, mine := userStat(id); mine && c.single == "" {
		pAppendMenuW.Call(m, MF_SEPARATOR, 0, 0)
		pAppendMenuW.Call(m, MF_STRING, 200, uintptr(unsafe.Pointer(u16("Change this statistic…"))))
		pAppendMenuW.Call(m, MF_STRING, 201, uintptr(unsafe.Pointer(u16("Delete this statistic"))))
	}
	pt := POINT{r.Left, r.Bottom}
	pClientToScreen.Call(c.h, uintptr(unsafe.Pointer(&pt)))
	cmd, _, _ := pTrackPopupMenu.Call(m, TPM_RIGHTBUTTON|TPM_RETURNCMD, uintptr(pt.X), uintptr(pt.Y), 0, c.h, 0)
	switch cmd {
	case 200:
		c.a.editUserStat(id)
		return
	case 201:
		c.a.deleteUserStat(id)
		return
	}
	if cmd >= 100 && cmd <= 104 {
		modes := []string{"", "zero", "zoom", "log", "fixed"}
		sc.Mode = modes[cmd-100]
		if sc.Mode == "fixed" {
			root, _, _ := pGetAncestor.Call(c.h, 2)
			vals, ok := c.a.askNumbers(root, "Scale", "The lowest and highest value on the chart's axis. You can write 250k for 250 000.", []string{"Lowest", "Highest"}, []float64{sc.Min, sc.Max})
			if !ok || vals[1] <= vals[0] {
				return
			}
			sc.Min, sc.Max = vals[0], vals[1]
		}
		c.setScale(id, sc)
		pInvalidateRect.Call(c.h, 0, 0)
		return
	}
	if cmd == 0 || int(cmd) > len(forms) {
		return
	}
	if c.setForm != nil {
		c.setForm(id, forms[cmd-1])
	}
	pInvalidateRect.Call(c.h, 0, 0)
}

// hitAt finds the clickable spot under a point (canvas coordinates).
func (c *StatsCanvas) hitAt(x, y int32) *hitArea {
	for i := range c.hits {
		r := c.hits[i].r
		if x >= r.Left && x < r.Right && y >= r.Top && y < r.Bottom {
			return &c.hits[i]
		}
	}
	return nil
}

// chip is one comparison chip (or the "add" chip).
type chip struct {
	label  string
	fg, bg uint32
	fn     func()
}

// ---------------------------------------------------------------- chart windows

// chartWin is one chart in its own window.
type chartWin struct {
	a      *App
	h      uintptr
	canvas *StatsCanvas
	src    chartSource
}

// chartSource is what a chart window shows, so it can follow new collections.
type chartSource struct {
	shard string
	f     StatFilter
	days  int
	specs []SeriesSpec
	stamp string
}

var chartWinClass = "MarkedsloggenChart"

// openChartWindow opens a chart in its own window, with the series shown now.
func (a *App) openChartWindow(id string, series []seriesView, title string, src chartSource) {
	cw := &chartWin{a: a, src: src}
	creating = cw
	name := id
	for _, mc := range chartList() {
		if mc.ID == id {
			name = mc.Title
		}
	}
	var labels []string
	for _, s := range series {
		labels = append(labels, s.Label)
	}
	wt := "Markedsloggen – " + name + " – " + strings.Join(labels, " vs ")
	if title != "" && len(series) == 1 {
		wt = "Markedsloggen – " + name + " – " + title
	}
	n := len(a.chartWins)
	h, _, _ := pCreateWindowExW.Call(0, uintptr(unsafe.Pointer(u16(chartWinClass))), uintptr(unsafe.Pointer(u16(wt))),
		WS_OVERLAPPEDWINDOW, uintptr(a.px(80+30*(n%8))), uintptr(a.px(80+30*(n%8))), uintptr(a.px(760)), uintptr(a.px(500)), 0, 0, hInstance, 0)
	creating = nil
	if h == 0 {
		return
	}
	cw.h = h
	setTitleBarDark(h, a.theme.Dark)
	cv := &StatsCanvas{a: a}
	creating = cv
	ch, _, _ := pCreateWindowExW.Call(0, uintptr(unsafe.Pointer(u16(canvasClass))), 0, WS_CHILD|WS_VISIBLE, 0, 0, 10, 10, h, 0, hInstance, 0)
	creating = nil
	cv.h = ch
	cv.single, cv.series, cv.title = id, series, title
	cv.getScale, cv.setScale = a.chartScaleGet, func(id string, sc ChartScale) {
		a.chartScaleSet(id, sc)
		if a.canvas != nil {
			pInvalidateRect.Call(a.canvas.h, 0, 0)
		}
	}
	cv.getForm, cv.setForm = a.chartFormGet, func(id, f string) {
		a.chartFormSet(id, f)
		if a.canvas != nil {
			pInvalidateRect.Call(a.canvas.h, 0, 0)
		}
	}
	cw.canvas = cv
	a.chartWins = append(a.chartWins, cw)
	showWin(h, SW_SHOWNORMAL)
	cw.layout()
}

func (cw *chartWin) layout() {
	r := clientRect(cw.h)
	m := cw.a.px(12)
	moveWin(cw.canvas.h, m, m, int(r.Right)-2*m, int(r.Bottom)-2*m)
	pInvalidateRect.Call(cw.canvas.h, 0, 0)
}

func (cw *chartWin) proc(h uintptr, msg uint32, w, l uintptr) (uintptr, bool) {
	switch msg {
	case WM_SIZE:
		if cw.canvas != nil {
			cw.layout()
		}
		return 0, true
	case WM_ERASEBKGND:
		var r RECT
		pGetClientRect.Call(h, uintptr(unsafe.Pointer(&r)))
		fillRect(w, r, cw.a.theme.Bg)
		return 1, true
	case WM_DESTROY:
		for i, x := range cw.a.chartWins {
			if x == cw {
				cw.a.chartWins = append(cw.a.chartWins[:i], cw.a.chartWins[i+1:]...)
				break
			}
		}
		delete(handlers, h)
		return 0, true
	}
	return 0, false
}

// closeChartWindows closes all chart windows (on exit).
func (a *App) closeChartWindows() {
	if a.dash != nil {
		pDestroyWindow.Call(a.dash.h) // not a close by the user: it opens again next start
	}
	for _, cw := range append([]*chartWin(nil), a.chartWins...) {
		pDestroyWindow.Call(cw.h)
	}
}

// chartFormGet / chartFormSet keep the chosen form per chart in builder.json.
func (a *App) chartFormGet(id string) string {
	if a.b == nil {
		return ""
	}
	a.b.k.mu.Lock()
	defer a.b.k.mu.Unlock()
	return a.b.k.Set.Forms[id]
}

func (a *App) chartFormSet(id, f string) {
	if a.b == nil {
		return
	}
	a.b.k.mu.Lock()
	if a.b.k.Set.Forms == nil {
		a.b.k.Set.Forms = map[string]string{}
	}
	a.b.k.Set.Forms[id] = f
	a.b.k.Save()
	a.b.k.mu.Unlock()
}

// chartScaleGet / chartScaleSet keep each chart's value axis in builder.json.
func (a *App) chartScaleGet(id string) ChartScale {
	if a.b == nil {
		return ChartScale{}
	}
	a.b.k.mu.Lock()
	defer a.b.k.mu.Unlock()
	return a.b.k.Set.Scales[id]
}

func (a *App) chartScaleSet(id string, sc ChartScale) {
	if a.b == nil {
		return
	}
	a.b.k.mu.Lock()
	if a.b.k.Set.Scales == nil {
		a.b.k.Set.Scales = map[string]ChartScale{}
	}
	if sc.Mode == "" {
		delete(a.b.k.Set.Scales, id)
	} else {
		a.b.k.Set.Scales[id] = sc
	}
	a.b.k.Save()
	a.b.k.mu.Unlock()
}
