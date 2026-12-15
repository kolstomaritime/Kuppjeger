//go:build windows

package main

// Markedsloggen's statistics controls: a filter row (new/used, year, km,
// price, include left-out ads), a chart picker and saved views. Everything is
// kept in builder.json in the database folder.

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unsafe"
)

type statControls struct {
	combine             uintptr // "Combine…" (model families of a make)
	lastMake            string  // the make and model list shown last (for Combine…)
	lastModels          []GroupCount
	lastModel           string
	typ                 uintptr // MC type, boat class, car class › body type
	typWanted           string  // type from a saved filter, kept until the list holds it
	seg                 uintptr
	yFrom, yTo, km      uintptr
	pFrom, pTo          uintptr
	excl, exclLbl       uintptr
	keepDups            bool // "count repeat ads" (in the Charts… menu)
	lYear, lDash, lKm   uintptr
	lPrice, lDash2, lKr uintptr
	charts              uintptr
	dashBtn             uintptr // opens the dashboard window
	arrange, fold       uintptr // edit the tiles; fold the filter row away
	views               uintptr
	saveView, delView   uintptr
	filling             bool   // setting the boxes from code: ignore change notices
	wantMake, wantModel string // from a saved view, used once the category is shown
	wantSet             bool
	vehicle, shard      bool // what the page shows now
}

// buildStatControls makes the filter row and the chart/view controls.
func (a *App) buildStatControls() {
	b := a.b
	c := &b.sc
	c.typ = a.combo(bpStats, -1, []string{"All types"}, func() {
		sendMsg(a.statMake, CB_SETCURSEL, 0, 0)
		sendMsg(a.statModel, CB_SETCURSEL, 0, 0)
		a.statFilterChanged()
	})
	sendMsg(c.typ, CB_SETDROPPEDWIDTH, uintptr(a.px(260)), 0)
	c.seg = a.combo(bpStats, -1, segmentNames, func() { a.statFilterChanged() })
	sendMsg(c.seg, CB_SETDROPPEDWIDTH, uintptr(a.px(200)), 0)
	c.lYear = a.label(bpStats, "Year", true)
	c.yFrom = a.edit(bpStats, -1, ES_NUMBER)
	c.lDash = a.label(bpStats, "–", true)
	c.yTo = a.edit(bpStats, -1, ES_NUMBER)
	c.lKm = a.label(bpStats, "Km under", true)
	c.km = a.edit(bpStats, -1, ES_NUMBER)
	c.lPrice = a.label(bpStats, "Price", true)
	c.pFrom = a.edit(bpStats, -1, ES_NUMBER)
	c.lDash2 = a.label(bpStats, "–", true)
	c.pTo = a.edit(bpStats, -1, ES_NUMBER)
	c.lKr = a.label(bpStats, "kr", true)
	a.cue(c.yFrom, "from")
	a.cue(c.yTo, "to")
	a.cue(c.km, "any")
	a.cue(c.pFrom, "from")
	a.cue(c.pTo, "to")
	for _, h := range []uintptr{c.yFrom, c.yTo, c.km, c.pFrom, c.pTo} {
		a.editFns[h] = func() {
			if !b.sc.filling {
				pSetTimer.Call(a.hwnd, timerStatFilter, 700, 0)
			}
		}
	}
	c.excl, c.exclLbl = a.checkbox(bpStats, -1, "Include left-out ads", func() { a.statFilterChanged() })
	c.charts = a.button(bpStats, "Charts…", func() { a.chartsMenu() })
	c.dashBtn = a.button(bpStats, "Dashboard", func() { a.openDashboard() })
	c.arrange = a.button(bpStats, "Arrange", func() { a.arrangeStats() })
	c.fold = a.button(bpStats, "▴ Fewer filters", func() { a.foldStatFilters() })
	c.combine = a.button(bpStats, "Combine…", func() { a.combineMenu() })
	c.views = a.combo(bpStats, -1, []string{"Saved views"}, func() { a.applySavedView() })
	sendMsg(c.views, CB_SETDROPPEDWIDTH, uintptr(a.px(380)), 0)
	c.saveView = a.button(bpStats, "Save view", func() { a.saveStatView() })
	c.delView = a.button(bpStats, "Delete", func() { a.deleteStatView() })
	a.loadStatFilter()
	a.fillViewsCombo("")
}

// layoutStatControls places the filter row at y and the view controls on the
// info line at iy (right-aligned within width w). Returns the info label width.
func (a *App) layoutStatControls(y, iy, w int) int {
	c := &a.b.sc
	px := a.px
	x := px(14)
	place := func(h uintptr, width, dy, hh int) {
		moveWin(h, x, y+dy, width, hh)
		x += width + px(6)
	}
	place(c.seg, px(176), px(2), px(300))
	x += px(8)
	place(c.lYear, a.textW("Year", a.font)+px(4), px(6), px(20))
	place(c.yFrom, px(50), px(2), px(26))
	place(c.lDash, px(10), px(6), px(20))
	place(c.yTo, px(50), px(2), px(26))
	x += px(8)
	place(c.lKm, a.textW("Km under", a.font)+px(4), px(6), px(20))
	place(c.km, px(66), px(2), px(26))
	x += px(8)
	place(c.lPrice, a.textW("Price", a.font)+px(4), px(6), px(20))
	place(c.pFrom, px(72), px(2), px(26))
	place(c.lDash2, px(10), px(6), px(20))
	place(c.pTo, px(72), px(2), px(26))
	place(c.lKr, px(18), px(6), px(20))
	x += px(8)
	place(c.excl, px(18), px(6), px(20))
	place(c.exclLbl, a.textW("Include 9 999 left-out ads", a.font)+px(4), px(7), px(20))
	place(c.combine, px(96), px(1), px(28))

	// right side of the info line: Charts… | views | Save view | Delete
	rx := w - px(14)
	put := func(h uintptr, width, hh int) {
		rx -= width
		moveWin(h, rx, iy, width, hh)
		rx -= px(6)
	}
	put(c.delView, px(70), px(28))
	put(c.saveView, px(92), px(28))
	put(c.views, px(180), px(400))
	put(c.charts, px(86), px(28))
	put(c.arrange, px(80), px(28))
	put(c.dashBtn, px(96), px(28))
	put(c.fold, px(118), px(28))
	return rx - px(14) - px(8)
}

// showStatControls shows the filter boxes that make sense for what is on screen.
func (a *App) showStatControls(shard, vehicle bool) {
	c := &a.b.sc
	c.shard, c.vehicle = shard, vehicle
	folded := a.statsFolded()
	a.setHidden(c.typ, !(shard && vehicle))
	for _, h := range []uintptr{c.seg, c.lYear, c.yFrom, c.lDash, c.yTo, c.lKm, c.km} {
		a.setHidden(h, !(shard && vehicle) || folded)
	}
	for _, h := range []uintptr{c.lPrice, c.pFrom, c.lDash2, c.pTo, c.lKr, c.excl, c.exclLbl} {
		a.setHidden(h, !shard || folded)
	}
	a.setHidden(c.charts, !shard)
	a.setHidden(c.arrange, !(shard && vehicle))
	a.setHidden(c.combine, !(shard && vehicle && c.lastMake != "") || folded)
	setTextIfChanged(c.fold, map[bool]string{true: "▾ More filters", false: "▴ Fewer filters"}[folded])
}

func numBox(h uintptr) int {
	s := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, getText(h))
	n, _ := strconv.Atoi(s)
	return n
}

func setNum(h uintptr, n int) {
	if n > 0 {
		setTextIfChanged(h, fmt.Sprint(n))
	} else {
		setTextIfChanged(h, "")
	}
}

// readStatFilter reads the filter boxes.
func (a *App) readStatFilter() StatFilter {
	c := &a.b.sc
	f := StatFilter{
		YearFrom: numBox(c.yFrom), YearTo: numBox(c.yTo), KmMax: numBox(c.km),
		PriceFrom: float64(numBox(c.pFrom)), PriceTo: float64(numBox(c.pTo)),
		ShowExcluded: isChecked(c.excl), KeepDuplicates: c.keepDups,
	}
	if i := cbSel(c.seg); i >= 0 && i < len(segmentKeys) {
		f.Segment = segmentKeys[i]
	}
	f.Type = a.comboKey(c.typ)
	if f.Type == "" && c.typWanted != "" {
		f.Type = c.typWanted // from a saved filter, before the list is filled
	}
	f.Custom = append([]CustomStat(nil), userStats...)
	if f.YearFrom > 0 && f.YearFrom < 1900 || f.YearTo > 0 && f.YearTo < 1900 { // still typing
		f.YearFrom, f.YearTo = 0, 0
	}
	return f
}

// setStatFilter puts a filter into the boxes.
func (a *App) setStatFilter(f StatFilter) {
	c := &a.b.sc
	c.filling = true
	defer func() { c.filling = false }()
	seg := 0
	for i, k := range segmentKeys {
		if k == f.Segment {
			seg = i
		}
	}
	sendMsg(c.seg, CB_SETCURSEL, uintptr(seg), 0)
	c.typWanted = f.Type
	setNum(c.yFrom, f.YearFrom)
	setNum(c.yTo, f.YearTo)
	setNum(c.km, f.KmMax)
	setNum(c.pFrom, int(f.PriceFrom))
	setNum(c.pTo, int(f.PriceTo))
	setChecked(c.excl, f.ShowExcluded)
	c.keepDups = f.KeepDuplicates
}

func (a *App) loadStatFilter() {
	b := a.b
	b.k.mu.Lock()
	f := b.k.Set.StatFilter
	b.k.mu.Unlock()
	a.setStatFilter(f)
}

// statFilterChanged saves the filter and redraws.
func (a *App) statFilterChanged() {
	b := a.b
	if b.sc.filling {
		return
	}
	f := a.readStatFilter()
	b.k.mu.Lock()
	b.k.Set.StatFilter = f
	b.k.Save()
	b.k.mu.Unlock()
	a.svKey = ""
	a.refreshBuilderStats(true)
}

// currentCharts gives the chosen charts for vehicles or other categories.
func (a *App) currentCharts(vehicle bool) []string {
	b := a.b
	b.k.mu.Lock()
	defer b.k.mu.Unlock()
	ids := b.k.Set.ChartsOther
	if vehicle {
		ids = b.k.Set.ChartsVehicle
	}
	if len(ids) == 0 {
		if vehicle {
			return defaultVehicleCharts
		}
		return defaultOtherCharts
	}
	return append([]string(nil), ids...)
}

func (a *App) setCharts(vehicle bool, ids []string) {
	b := a.b
	b.k.mu.Lock()
	if vehicle {
		b.k.Set.ChartsVehicle = ids
	} else {
		b.k.Set.ChartsOther = ids
	}
	b.k.Save()
	b.k.mu.Unlock()
}

// chartsMenu lets the user tick which charts to show (up to nine).
func (a *App) chartsMenu() {
	c := &a.b.sc
	vehicle := c.vehicle
	ids := a.currentCharts(vehicle)
	m, _, _ := pCreatePopupMenu.Call()
	defer pDestroyMenu.Call(m)
	var list []marketChart
	for _, mc := range chartList() {
		if mc.VehicleOnly && !vehicle {
			continue
		}
		list = append(list, mc)
	}
	for i, mc := range list {
		flags := uintptr(MF_STRING)
		if containsStr(ids, mc.ID) {
			flags |= MF_CHECKED
		}
		pAppendMenuW.Call(m, flags, uintptr(i+1), uintptr(unsafe.Pointer(u16(mc.Title))))
	}
	pAppendMenuW.Call(m, MF_SEPARATOR, 0, 0)
	if vehicle {
		pAppendMenuW.Call(m, MF_STRING, 960, uintptr(unsafe.Pointer(u16("New chart (choose X and Y)…"))))
	}
	pAppendMenuW.Call(m, MF_STRING, 900, uintptr(unsafe.Pointer(u16("Show the standard six"))))
	if vehicle {
		pAppendMenuW.Call(m, MF_STRING, 970, uintptr(unsafe.Pointer(u16("Reset the layout (numbers and charts in rows)"))))
	}
	pAppendMenuW.Call(m, MF_STRING, 901, uintptr(unsafe.Pointer(u16(fmt.Sprintf("Show the first %d", maxCharts)))))
	if vehicle {
		pAppendMenuW.Call(m, MF_SEPARATOR, 0, 0)
		flags := uintptr(MF_STRING)
		if c.keepDups {
			flags |= MF_CHECKED
		}
		pAppendMenuW.Call(m, flags, 950, uintptr(unsafe.Pointer(u16("Count the same used vehicle in several ads more than once"))))
	}
	var r RECT
	pGetWindowRect.Call(c.charts, uintptr(unsafe.Pointer(&r)))
	cmd, _, _ := pTrackPopupMenu.Call(m, TPM_RIGHTBUTTON|TPM_RETURNCMD, uintptr(r.Left), uintptr(r.Bottom), 0, a.hwnd, 0)
	switch {
	case cmd == 0:
		return
	case cmd == 970:
		a.resetStatsLayout()
		return
	case cmd == 950:
		c.keepDups = !c.keepDups
		a.statFilterChanged()
		return
	case cmd == 960:
		a.editUserStat("")
		return
	case cmd == 900:
		ids = nil
	case cmd == 901:
		ids = nil
		for _, mc := range list[:min(maxCharts, len(list))] {
			ids = append(ids, mc.ID)
		}
	case int(cmd) <= len(list):
		id := list[cmd-1].ID
		if containsStr(ids, id) {
			if len(ids) == 1 {
				return // keep at least one
			}
			var keep []string
			for _, x := range ids {
				if x != id {
					keep = append(keep, x)
				}
			}
			ids = keep
		} else {
			if len(ids) >= maxCharts {
				a.b.k.logf("Up to %d charts fit – untick one first.", maxCharts)
				setTextIfChanged(a.sweepInfo, fmt.Sprintf("Up to %d charts fit on the page – untick one before adding another.", maxCharts))
				return
			}
			ids = append(ids, id)
		}
	}
	a.setCharts(vehicle, ids)
	a.svKey = ""
	a.refreshBuilderStats(true)
}

// ---------------------------------------------------------------- saved views

func (a *App) fillViewsCombo(sel string) {
	b := a.b
	b.k.mu.Lock()
	views := append([]StatView(nil), b.k.Set.Views...)
	b.k.mu.Unlock()
	head := "Saved views"
	if len(views) == 0 {
		head = "Saved views (none yet)"
	}
	h := b.sc.views
	sendMsg(h, CB_RESETCONTENT, 0, 0)
	sendMsg(h, CB_ADDSTRING, 0, uintptr(unsafe.Pointer(u16(head))))
	cur := 0
	for i, v := range views {
		sendMsg(h, CB_ADDSTRING, 0, uintptr(unsafe.Pointer(u16(v.Name))))
		if v.Name == sel {
			cur = i + 1
		}
	}
	sendMsg(h, CB_SETCURSEL, uintptr(cur), 0)
	a.setDisabled(b.sc.delView, cur == 0)
}

func (a *App) setDisabled(h uintptr, off bool) {
	if off {
		pEnableWindow.Call(h, 0)
	} else {
		pEnableWindow.Call(h, 1)
	}
}

// currentStatView describes what is on the page now.
func (a *App) currentStatView() StatView {
	b := a.b
	v := StatView{Period: max(0, cbSel(a.statPeriod)), Filter: a.readStatFilter()}
	if i := cbSel(a.statSearch); i >= 0 && i < len(b.statKeys) {
		v.Source = b.statKeys[i]
	}
	if b.sc.shard && b.sc.vehicle {
		v.Make, v.Model = a.comboKey(a.statMake), a.comboKey(a.statModel)
	}
	if b.sc.shard {
		v.Charts = a.currentCharts(b.sc.vehicle)
		v.Series = append([]SeriesSpec(nil), b.compare...)
	}
	// a name that says what it is: "MC · Yamaha MT-07 · used – private sellers · 2018–2022"
	parts := []string{strings.TrimSpace(a.comboText(a.statSearch))}
	if v.Filter.Type != "" {
		parts = append(parts, strings.TrimSpace(stripCount(a.comboText(b.sc.typ))))
	}
	if len(b.compare) > 0 {
		var ls []string
		for _, sp := range b.compare {
			ls = append(ls, sp.Label)
		}
		parts = append(parts, strings.Join(ls, " vs "))
	} else if v.Make != "" {
		parts = append(parts, strings.TrimSpace(stripCount(a.comboText(a.statMake))+" "+strings.TrimSuffix(strings.TrimSpace(stripCount(a.comboText(a.statModel))), " (plain)")))
		parts[len(parts)-1] = strings.TrimSpace(strings.TrimSuffix(parts[len(parts)-1], "All models"))
	}
	if b.sc.shard {
		if d := v.Filter.describe(b.sc.vehicle); d != "" {
			parts = append(parts, d)
		}
	}
	v.Name = strings.Join(parts, " · ")
	return v
}

func (a *App) saveStatView() {
	b := a.b
	v := a.currentStatView()
	b.k.mu.Lock()
	replaced := false
	for i := range b.k.Set.Views {
		if b.k.Set.Views[i].Name == v.Name {
			b.k.Set.Views[i], replaced = v, true
		}
	}
	if !replaced {
		b.k.Set.Views = append(b.k.Set.Views, v)
	}
	b.k.Save()
	b.k.mu.Unlock()
	a.fillViewsCombo(v.Name)
	b.k.logf("Saved the statistics view “%s”", v.Name)
}

func (a *App) deleteStatView() {
	b := a.b
	i := cbSel(b.sc.views) - 1
	b.k.mu.Lock()
	if i >= 0 && i < len(b.k.Set.Views) {
		b.k.Set.Views = append(b.k.Set.Views[:i], b.k.Set.Views[i+1:]...)
		b.k.Save()
	}
	b.k.mu.Unlock()
	a.fillViewsCombo("")
}

// applySavedView puts a saved view on the page.
func (a *App) applySavedView() {
	b := a.b
	i := cbSel(b.sc.views) - 1
	b.k.mu.Lock()
	if i < 0 || i >= len(b.k.Set.Views) {
		b.k.mu.Unlock()
		a.setDisabled(b.sc.delView, true)
		return
	}
	v := b.k.Set.Views[i]
	b.k.Set.StatFilter = v.Filter
	b.k.mu.Unlock()
	a.setDisabled(b.sc.delView, false)
	for j, k := range b.statKeys {
		if k == v.Source {
			sendMsg(a.statSearch, CB_SETCURSEL, uintptr(j), 0)
		}
	}
	sendMsg(a.statPeriod, CB_SETCURSEL, uintptr(max(0, min(3, v.Period))), 0)
	a.setStatFilter(v.Filter)
	if len(v.Charts) > 0 && strings.HasPrefix(v.Source, "shard:") {
		vehicle := false
		for _, r := range a.builderRows() {
			if "shard:"+r.ID == v.Source {
				vehicle = r.Market != "torget"
			}
		}
		a.setCharts(vehicle, v.Charts)
	}
	b.sc.wantMake, b.sc.wantModel, b.sc.wantSet = v.Make, v.Model, true
	b.compare, b.compareIn, b.seriesKey = append([]SeriesSpec(nil), v.Series...), strings.TrimPrefix(v.Source, "shard:"), ""
	a.svKey = ""
	a.refreshBuilderStats(true)
}

// statInfo is the line under the controls: what's shown and what was left out.
func statInfo(row *ShardRow, sv *SweepView, f StatFilter) string {
	var parts []string
	if row != nil {
		parts = append(parts, fmt.Sprintf("%s stored, collected %s", groupDigits(fmt.Sprint(row.Records), false), orStr(short(row.LastSweep), "not completely yet")))
	}
	out := 0
	for _, n := range sv.Excluded {
		out += n
	}
	if out > 0 {
		parts = append(parts, fmt.Sprintf("%d left out: %s", out, topReasons(sv.Excluded)))
	}
	if sv.Dups > 0 {
		parts = append(parts, fmt.Sprintf("%d repeat ads merged", sv.Dups))
	}
	if sv.Relists > 0 {
		parts = append(parts, fmt.Sprintf("%d reposts linked", sv.Relists))
	}
	return strings.Join(parts, " · ")
}

// setExclLabel shows how many ads the "include left-out ads" box would bring back.
func (a *App) setExclLabel(sv *SweepView) {
	out := 0
	for _, n := range sv.Excluded {
		out += n
	}
	txt := "Include left-out ads"
	if out > 0 {
		txt = fmt.Sprintf("Include %s left-out ads", groupDigits(fmt.Sprint(out), false))
	}
	setTextIfChanged(a.b.sc.exclLbl, txt)
}

func topReasons(m map[string]int) string {
	short := map[string]string{
		"leasing, rent or monthly price":                       "leasing/rent",
		"toy or children's vehicle":                            "toys",
		"far below similar (deposit, monthly price or parts?)": "odd low prices",
		"far above similar (typo or wrong model?)":             "odd high prices",
		"price too low to be real":                             "odd low prices",
		"wanted ad, not for sale":                              "wanted ads",
		"no price":                                             "no price",
	}
	seen := map[string]int{}
	var order []string
	for k, n := range m {
		s := orStr(short[k], k)
		if seen[s] == 0 {
			order = append(order, s)
		}
		seen[s] += n
	}
	for i := 0; i < len(order); i++ {
		for j := i + 1; j < len(order); j++ {
			if seen[order[j]] > seen[order[i]] {
				order[i], order[j] = order[j], order[i]
			}
		}
	}
	return strings.Join(order, ", ")
}

// ---------------------------------------------------------------- comparison

// setMarketSeries puts the current selection – or the compared selections –
// on the canvas, with the comparison chips.
func (a *App) setMarketSeries(shardID string, db *MarketDB, sv *SweepView, f StatFilter, days int, now time.Time, cur SeriesSpec, vehicle bool) {
	b := a.b
	c := a.canvas
	if b.compareIn != shardID {
		b.compare, b.compareIn = nil, shardID
	}
	if cur.Label == "" {
		cur.Label = "All"
	}
	if len(b.compare) == 0 {
		c.series = []seriesView{{Spec: cur, Label: cur.Label, Color: a.theme.Accent, V: *sv}}
	} else {
		key := fmt.Sprintf("%s|%d|%d|%d|%+v|%+v|m%d", shardID, len(db.Recs), days, dayNum(now), f, b.compare, currentMergeVersion())
		if key != b.seriesKey {
			var out []seriesView
			for i, sp := range b.compare {
				f2 := f
				f2.Type = sp.Type
				out = append(out, seriesView{Spec: sp, Label: sp.Label, Color: compareColors[i%len(compareColors)], V: db.View(sp.Make, sp.Model, f2, days, now)})
			}
			b.seriesKey, b.seriesCache = key, out
		}
		c.series = b.seriesCache
	}
	c.getForm, c.setForm = a.chartFormGet, func(id, form string) {
		a.chartFormSet(id, form)
		pInvalidateRect.Call(c.h, 0, 0)
	}
	c.getScale, c.setScale = a.chartScaleGet, func(id string, sc ChartScale) {
		a.chartScaleSet(id, sc)
		pInvalidateRect.Call(c.h, 0, 0)
	}
	title := c.title
	specs := []SeriesSpec{cur}
	if len(b.compare) > 0 {
		specs = append([]SeriesSpec(nil), b.compare...)
	}
	stamp := dbStamp(db, now)
	c.onOpen = func(id string) {
		a.openChartWindow(id, append([]seriesView(nil), c.series...), title, chartSource{shard: shardID, f: f, days: days, specs: specs, stamp: stamp})
	}
	c.onFilter = func(kind, val string) { a.chartClicked(kind, val, cur) }
	// chart windows on this category follow new collections
	for _, cw := range a.chartWins {
		if cw.src.shard != shardID || cw.src.stamp == stamp {
			continue
		}
		var out []seriesView
		for i, sp := range cw.src.specs {
			f2 := cw.src.f
			f2.Type = sp.Type
			out = append(out, seriesView{Spec: sp, Label: sp.Label, Color: cw.canvas.series[min(i, len(cw.canvas.series)-1)].Color, V: db.View(sp.Make, sp.Model, f2, cw.src.days, now)})
		}
		cw.canvas.series, cw.src.stamp = out, stamp
		pInvalidateRect.Call(cw.canvas.h, 0, 0)
	}
	// chips: the compared selections (click to remove), then "+ add"
	c.chips = nil
	if !vehicle {
		return
	}
	inList := false
	for i, sp := range b.compare {
		i := i
		col := compareColors[i%len(compareColors)]
		inList = inList || sp == cur
		c.chips = append(c.chips, chip{label: sp.Label + "   ✕", fg: a.theme.Text, bg: mix(a.theme.Panel, col, 0.35), fn: func() {
			b.compare = append(b.compare[:i:i], b.compare[i+1:]...)
			b.seriesKey = ""
			a.refreshBuilderStats(true)
		}})
	}
	if !inList && len(b.compare) < len(compareColors) {
		label := "+ Add " + cur.Label
		if len(b.compare) == 0 {
			label = "+ Add " + cur.Label + " to compare"
		}
		c.chips = append(c.chips, chip{label: label, fg: a.theme.Text, bg: mix(a.theme.Panel, a.theme.Line, 0.6), fn: func() {
			b.compare = append(b.compare, cur)
			b.seriesKey = ""
			a.refreshBuilderStats(true)
		}})
	}
	if len(b.compare) > 0 {
		c.chips = append(c.chips, chip{label: "Clear", fg: a.theme.Muted, bg: a.theme.Bg, fn: func() {
			b.compare, b.seriesKey = nil, ""
			a.refreshBuilderStats(true)
		}})
	}
	if f.YearFrom > 0 || f.YearTo > 0 || f.KmMax > 0 || f.PriceFrom > 0 || f.PriceTo > 0 {
		c.chips = append(c.chips, chip{label: "✕ Clear year, km and price", fg: a.theme.Muted, bg: a.theme.Bg, fn: func() {
			g := a.readStatFilter()
			g.YearFrom, g.YearTo, g.KmMax, g.PriceFrom, g.PriceTo = 0, 0, 0, 0, 0
			a.setStatFilter(g)
			a.statFilterChanged()
		}})
	}
}

// dbStamp changes when a category's data changes (a new collection, a new day).
func dbStamp(db *MarketDB, now time.Time) string {
	return fmt.Sprintf("%p|%d|%d|%d|m%d", db, len(db.Recs), len(db.Runs), dayNum(now), currentMergeVersion())
}

// chartClicked filters the page on what was clicked in a chart.
func (a *App) chartClicked(kind, val string, cur SeriesSpec) {
	b := a.b
	switch kind {
	case "year":
		f := a.readStatFilter()
		y, _ := strconv.Atoi(val)
		f.YearFrom, f.YearTo = y, y
		a.setStatFilter(f)
		a.statFilterChanged()
	case "seg":
		f := a.readStatFilter()
		f.Segment = val
		a.setStatFilter(f)
		a.statFilterChanged()
	case "make":
		b.sc.wantMake, b.sc.wantModel, b.sc.wantSet = val, "", true
		a.svKey = ""
		a.refreshBuilderStats(true)
	case "model":
		b.sc.wantMake, b.sc.wantModel, b.sc.wantSet = cur.Make, val, true
		a.svKey = ""
		a.refreshBuilderStats(true)
	}
}

// ---------------------------------------------------------------- combining models

// combineMenu lets the user put the chosen model family into another one
// of the same make (or split earlier combinations).
func (a *App) combineMenu() {
	b := a.b
	c := &b.sc
	mk := c.lastMake
	if mk == "" {
		return
	}
	cur := ""
	if strings.HasPrefix(c.lastModel, "f:") {
		cur = c.lastModel[2:]
	} else if strings.HasPrefix(c.lastModel, "v:") {
		cur, _, _ = strings.Cut(c.lastModel[2:], "|")
		cur = mergedFamily(mk, cur)
	}
	names := map[string]string{}
	var fams []GroupCount
	for _, g := range c.lastModels {
		if g.Level == 0 && strings.HasPrefix(g.Key, "f:") {
			names[g.Key[2:]] = g.Name
			if g.Key[2:] != cur {
				fams = append(fams, g)
			}
		}
	}
	m, _, _ := pCreatePopupMenu.Call()
	defer pDestroyMenu.Call(m)
	add := func(id int, flags uintptr, text string) {
		pAppendMenuW.Call(m, MF_STRING|flags, uintptr(id), uintptr(unsafe.Pointer(u16(text))))
	}
	if cur == "" {
		add(0, 0x1 /*MF_GRAYED*/, "Pick a model first, then Combine… puts it into another")
	} else {
		add(0, 0x1, "Put “"+names[cur]+"” into:")
		for i, g := range fams {
			if i >= 40 {
				break
			}
			add(1000+i, 0, fmt.Sprintf("      %s  (%d)", g.Name, g.Count))
		}
	}
	// earlier combinations for this make, to split again
	b.k.mu.Lock()
	rules := map[string]string{}
	for from, to := range b.k.Set.ModelMerges[mk] {
		rules[from] = to
	}
	mnames := map[string]string{}
	for k, v := range b.k.Set.MergeNames {
		mnames[k] = v
	}
	b.k.mu.Unlock()
	var froms []string
	for from := range rules {
		froms = append(froms, from)
	}
	sort.Strings(froms)
	if len(froms) > 0 {
		pAppendMenuW.Call(m, MF_SEPARATOR, 0, 0)
		add(0, 0x1, "Combined earlier – click to split again:")
		for i, from := range froms {
			to := rules[from]
			add(2000+i, 0, fmt.Sprintf("      %s  (now in %s)", orStr(mnames[mk+"|"+from], from), orStr(mnames[mk+"|"+to], orStr(names[to], to))))
		}
	}
	var r RECT
	pGetWindowRect.Call(c.combine, uintptr(unsafe.Pointer(&r)))
	cmd, _, _ := pTrackPopupMenu.Call(m, TPM_RIGHTBUTTON|TPM_RETURNCMD, uintptr(r.Left), uintptr(r.Bottom), 0, a.hwnd, 0)
	switch {
	case cmd >= 1000 && cmd < 2000 && int(cmd-1000) < len(fams):
		to := fams[cmd-1000].Key[2:]
		a.combineModels(mk, cur, to, names[cur], names[to])
	case cmd >= 2000 && int(cmd-2000) < len(froms):
		a.splitModel(mk, froms[cmd-2000], orStr(mnames[mk+"|"+froms[cmd-2000]], froms[cmd-2000]))
	}
}

// combineModels makes family `from` count as `to` (same make) from now on.
func (a *App) combineModels(mk, cur, to, curName, toName string) {
	b := a.b
	c := &b.sc
	{
		b.k.mu.Lock()
		if b.k.Set.ModelMerges == nil {
			b.k.Set.ModelMerges = map[string]map[string]string{}
		}
		if b.k.Set.ModelMerges[mk] == nil {
			b.k.Set.ModelMerges[mk] = map[string]string{}
		}
		if b.k.Set.MergeNames == nil {
			b.k.Set.MergeNames = map[string]string{}
		}
		b.k.Set.ModelMerges[mk][cur] = to
		b.k.Set.MergeNames[mk+"|"+cur], b.k.Set.MergeNames[mk+"|"+to] = curName, toName
		setModelMerges(b.k.Set.ModelMerges)
		b.k.Save()
		b.k.mu.Unlock()
		b.k.logf("Combined %s into %s", curName, toName)
		c.wantMake, c.wantModel, c.wantSet = mk, "f:"+to, true
	}
	a.svKey, b.seriesKey = "", ""
	a.refreshBuilderStats(true)
}

// splitModel undoes a combination.
func (a *App) splitModel(mk, from, name string) {
	b := a.b
	b.k.mu.Lock()
	delete(b.k.Set.ModelMerges[mk], from)
	setModelMerges(b.k.Set.ModelMerges)
	b.k.Save()
	b.k.mu.Unlock()
	b.k.logf("Split %s out again", name)
	b.sc.wantMake, b.sc.wantModel, b.sc.wantSet = mk, "f:"+from, true
	a.svKey, b.seriesKey = "", ""
	a.refreshBuilderStats(true)
}

// ---------------------------------------------------------------- your own statistics

// builtInRecipe: a built-in chart as a recipe, for "Edit a copy" (false = the
// chart is drawn in its own way and can't be rebuilt from Y and X).
func builtInRecipe(id string) (CustomStat, bool) {
	switch id {
	case "year":
		return CustomStat{Measure: "price", Split: "year", Name: "Median asking price by model year"}, true
	case "median":
		return CustomStat{Measure: "price", Split: "month", Name: "Median asking price by month listed"}, true
	case "km":
		return CustomStat{Measure: "price", Split: "x:km", Name: "Price and kilometres"}, true
	case "kmband":
		return CustomStat{Measure: "price", Split: "kmband", Name: "Median price by kilometres"}, true
	case "mix":
		return CustomStat{Measure: "count", Split: "seller", Name: "Who is selling"}, true
	case "top":
		return CustomStat{Measure: "count", Split: "model", Name: "Most listed models"}, true
	case "owners":
		return CustomStat{Measure: "price", Split: "owners", Name: "Price by number of owners"}, true
	case "dom":
		return CustomStat{Measure: "days", Split: "year", Name: "Days on FINN by model year"}, true
	}
	return CustomStat{}, false
}

// editUserStat makes a new chart (chartID "") or changes one of the user's
// ("u:…"). copyOf, if given, starts a new one from that chart (a built-in or
// one of the user's), keeping the original. owner is the window to show over.
func (a *App) editUserStat(chartID string, owner ...uintptr) {
	a.editRecipe(chartID, "", owner...)
}

func (a *App) editRecipe(chartID, copyOf string, owner ...uintptr) {
	sp, old := userStat(chartID)
	switch {
	case old:
	case copyOf != "":
		if u, ok := userStat(copyOf); ok {
			sp = u
			sp.Name = u.Name + " (copy)"
		} else if b, ok := builtInRecipe(copyOf); ok {
			sp = b
		}
		sp.ID = ""
	default:
		sp = CustomStat{Measure: "price", Split: "x:km"}
	}
	xs := append(append([]statChoice(nil), customSplits...), numericSplits...)
	var mNames, xNames []string
	mi, xi := 0, 0
	for i, c := range customMeasures {
		mNames = append(mNames, c.Name)
		if c.Key == sp.Measure {
			mi = i
		}
	}
	for i, c := range xs {
		xNames = append(xNames, c.Name)
		if c.Key == sp.Split {
			xi = i
		}
	}
	formOpts := []string{"Automatic", "Dots (one per listing)", "Line", "Bars", "Bars sideways", "Table", "Pie"}
	formKeys := []string{"", fDots, fLine, fBars, fHBars, fTable, fPie}
	fi := 0
	if old {
		for i, f := range formKeys {
			if f != "" && f == a.chartFormGet(chartID) {
				fi = i
			}
		}
	}
	sc := a.chartScaleGet(chartID)
	num := func(f float64) string {
		if f == 0 {
			return ""
		}
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	yLo, yHi := "", ""
	if sc.Mode == "fixed" {
		yLo, yHi = num(sc.Min), num(sc.Max)
	}
	help := func(vals []string) string {
		m, _ := strconv.Atoi(vals[0])
		x, _ := strconv.Atoi(vals[1])
		m, x = max(0, min(m, len(customMeasures)-1)), max(0, min(x, len(xs)-1))
		h := "Y: " + customMeasures[m].Help
		if isNumericSplit(xs[x].Key) {
			if perListing(customMeasures[m].Key) {
				h += " X is a number of each listing: shown as dots with a trend line, or in intervals as bars or a line."
			} else {
				h += " X is a number of each listing, put into intervals (this measure is for groups, so no dots)."
			}
		}
		return h + " Leave the from/to boxes empty to fit the data."
	}
	title := "New chart"
	switch {
	case old:
		title = "Edit chart"
	case copyOf != "":
		title = "Edit a copy"
	}
	own := a.hwnd
	if len(owner) > 0 && owner[0] != 0 {
		own = owner[0]
	}
	name := ""
	if old || copyOf != "" {
		name = sp.Name
	}
	vals, ok := a.askFields(own, title, help([]string{strconv.Itoa(mi), strconv.Itoa(xi)}), []askField{
		{Label: "Y – measure", Options: mNames, Value: strconv.Itoa(mi)},
		{Label: "X – split by", Options: xNames, Value: strconv.Itoa(xi)},
		{Label: "Chart form", Options: formOpts, Value: strconv.Itoa(fi)},
		{Label: "X from", Value: num(sp.XMin)},
		{Label: "X to", Value: num(sp.XMax)},
		{Label: "Y from", Value: yLo},
		{Label: "Y to", Value: yHi},
		{Label: "Name (optional)", Value: name},
	}, help)
	if !ok {
		return
	}
	pnum := func(s string) float64 {
		f, _ := parseAmount(s)
		return f
	}
	m, _ := strconv.Atoi(vals[0])
	x, _ := strconv.Atoi(vals[1])
	f, _ := strconv.Atoi(vals[2])
	newName := strings.TrimSpace(vals[7])
	oldDefault := defaultStatName(sp.Measure, sp.Split)
	sp.Measure = customMeasures[max(0, min(m, len(customMeasures)-1))].Key
	sp.Split = xs[max(0, min(x, len(xs)-1))].Key
	sp.XMin, sp.XMax = pnum(vals[3]), pnum(vals[4])
	if sp.XMax <= sp.XMin {
		sp.XMin, sp.XMax = 0, 0
	}
	if newName == "" || newName == oldDefault {
		newName = defaultStatName(sp.Measure, sp.Split)
	}
	sp.Name = newName
	b := a.b
	b.k.mu.Lock()
	if old {
		for i := range b.k.Set.CustomStats {
			if b.k.Set.CustomStats[i].ID == sp.ID {
				b.k.Set.CustomStats[i] = sp
			}
		}
	} else {
		sp.ID = strconv.FormatInt(time.Now().UnixMilli(), 36)
		b.k.Set.CustomStats = append(b.k.Set.CustomStats, sp)
	}
	setUserStats(b.k.Set.CustomStats)
	b.k.Save()
	b.k.mu.Unlock()
	id := "u:" + sp.ID
	if form := formKeys[max(0, min(f, len(formKeys)-1))]; form != "" {
		a.chartFormSet(id, form)
	} else if old {
		a.chartFormSet(id, "")
	}
	ylo, yhi := pnum(vals[5]), pnum(vals[6])
	switch {
	case yhi > ylo:
		a.chartScaleSet(id, ChartScale{Mode: "fixed", Min: ylo, Max: yhi})
	case old && sc.Mode == "fixed":
		a.chartScaleSet(id, ChartScale{})
	}
	if !old && own != a.dashOwner() { // show it straight away (the dashboard adds its own tile)
		ids := a.currentCharts(true)
		if copyOf != "" { // in place of nothing: next to the original
			for i, c := range ids {
				if c == copyOf {
					ids = append(ids[:i+1], append([]string{id}, ids[i+1:]...)...)
					break
				}
			}
			if !containsStr(ids, id) {
				ids = append(ids, id)
			}
		} else {
			ids = append(ids, id)
		}
		if len(ids) > maxCharts {
			ids = ids[len(ids)-maxCharts:]
		}
		a.setCharts(true, ids)
	}
	a.svKey = ""
	a.refreshBuilderStats(true)
}

// dashOwner is the dashboard window (0 when closed).
func (a *App) dashOwner() uintptr {
	if a.dash == nil {
		return 0
	}
	return a.dash.h
}

// deleteUserStat removes one of the user's statistics.
func (a *App) deleteUserStat(chartID string) {
	sp, ok := userStat(chartID)
	if !ok {
		return
	}
	if r, _, _ := pMessageBoxW.Call(a.hwnd, uintptr(unsafe.Pointer(u16("Delete the chart “"+sp.Name+"” for good?"))), uintptr(unsafe.Pointer(u16("Markedsloggen"))), MB_YESNO|MB_ICONQUESTION); r != IDYES {
		return
	}
	b := a.b
	b.k.mu.Lock()
	var keep []CustomStat
	for _, s := range b.k.Set.CustomStats {
		if s.ID != sp.ID {
			keep = append(keep, s)
		}
	}
	b.k.Set.CustomStats = keep
	setUserStats(keep)
	b.k.mu.Unlock()
	var ids []string
	for _, id := range a.currentCharts(true) {
		if id != chartID {
			ids = append(ids, id)
		}
	}
	a.setCharts(true, ids)
	a.svKey = ""
	a.refreshBuilderStats(true)
}

func (a *App) statsFolded() bool {
	a.b.k.mu.Lock()
	defer a.b.k.mu.Unlock()
	return a.b.k.Set.StatsFold
}

// foldStatFilters hides or shows the second row of filters, giving the charts its room.
func (a *App) foldStatFilters() {
	k := a.b.k
	k.mu.Lock()
	k.Set.StatsFold = !k.Set.StatsFold
	k.Save()
	k.mu.Unlock()
	c := &a.b.sc
	a.showStatControls(c.shard, c.vehicle)
	a.layout()
}
