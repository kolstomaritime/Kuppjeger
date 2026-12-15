//go:build windows

package main

// Tools › Best value finder: criteria, a ranking, and the listings that come
// out on top – with a chart of where they sit among the rest.

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unsafe"
)

type finderUI struct {
	market, make_, model, yFrom, yTo, kmMax, pFrom, pTo, hpMin uintptr
	fuel, gear, seller, rank, saved                            uintptr
	find, save, del, info                                      uintptr
	labels                                                     []uintptr
	canvas                                                     *StatsCanvas
	res                                                        *FinderResult
	q                                                          FinderQuery
	busy                                                       bool
	scroll                                                     int
}

var (
	finderMarkets = []statChoice{{"car", "Cars", ""}, {"mc", "MC", ""}, {"boat", "Boats", ""}}
	finderFuels   = []statChoice{{"", "Any fuel", ""}, {"bensin", "Petrol", ""}, {"diesel", "Diesel", ""}, {"el", "Electric", ""}, {"hybrid", "Hybrid", ""}}
	finderGears   = []statChoice{{"", "Any gearbox", ""}, {"auto", "Automatic", ""}, {"manual", "Manual", ""}}
	finderSellers = []statChoice{{"", "Used – all sellers", ""}, {"private", "Used – private", ""}, {"dealer", "Used – dealer", ""}, {"new", "New", ""}}
)

func choiceNames(list []statChoice) []string {
	var out []string
	for _, c := range list {
		out = append(out, c.Name)
	}
	return out
}

func choiceIndex(list []statChoice, key string) int {
	for i, c := range list {
		if c.Key == key {
			return i
		}
	}
	return 0
}

func (a *App) buildFinder() {
	f := &finderUI{}
	a.b.find = f
	l := func(text string) uintptr {
		h := a.tLabel(1, text, false)
		f.labels = append(f.labels, h)
		return h
	}
	head := a.tLabel(1, "Best value finder", false)
	a.role(head, roleHeading)
	sub := a.tLabel(1, "Set what you are looking for and how to rank it, and press Find. Empty boxes mean any.", true)
	f.labels = append(f.labels, head, sub)
	l("Category")
	f.market = a.combo(bpTools, 1, choiceNames(finderMarkets), nil)
	l("Make")
	f.make_ = a.tEdit(1, 0)
	l("Model")
	f.model = a.tEdit(1, 0)
	l("Model year")
	f.yFrom = a.tEdit(1, ES_NUMBER)
	l("–")
	f.yTo = a.tEdit(1, ES_NUMBER)
	l("Max km")
	f.kmMax = a.tEdit(1, 0)
	l("Price")
	f.pFrom = a.tEdit(1, 0)
	l("–")
	f.pTo = a.tEdit(1, 0)
	l("Min hp")
	f.hpMin = a.tEdit(1, ES_NUMBER)
	f.fuel = a.combo(bpTools, 1, choiceNames(finderFuels), nil)
	f.gear = a.combo(bpTools, 1, choiceNames(finderGears), nil)
	f.seller = a.combo(bpTools, 1, choiceNames(finderSellers), nil)
	l("Rank by")
	f.rank = a.combo(bpTools, 1, choiceNames(finderRanks), nil)
	f.find = a.tButton(1, "Find", func() { a.finderRun() })
	f.saved = a.combo(bpTools, 1, []string{"Saved finders (none yet)"}, func() { a.finderLoad() })
	f.save = a.tButton(1, "Save finder", func() { a.finderSave() })
	f.del = a.tButton(1, "Delete", func() { a.finderDelete() })
	f.info = a.tLabel(1, "", true)
	f.canvas = a.tCanvas(1)
	f.canvas.custom = a.paintFinder
	a.finderFillSaved("")
}

func (a *App) layoutFinder(x, y, w, h int) {
	f, px := a.b.find, a.px
	ls := f.labels
	moveWin(ls[0], x, y, w-2*x, px(26))
	moveWin(ls[1], x, y+px(28), w-2*x, px(20))
	y += px(56)
	cx := x
	put := func(lbl, ctl uintptr, lw, cw int) {
		if lbl != 0 {
			moveWin(lbl, cx, y+px(4), lw, px(20))
			cx += lw
		}
		h := px(28)
		if k := a.info[ctl]; k != nil && k.kind == kCombo {
			h = px(300)
		}
		moveWin(ctl, cx, y, cw, h)
		cx += cw + px(14)
	}
	// labels in creation order: Category, Make, Model, Model year, –, Max km, Price, –, Min hp, Rank by
	put(ls[2], f.market, px(70), px(100))
	put(ls[3], f.make_, px(42), px(120))
	put(ls[4], f.model, px(46), px(120))
	put(ls[5], f.yFrom, px(82), px(58))
	cx -= px(8)
	put(ls[6], f.yTo, px(14), px(58))
	y += px(38)
	cx = x
	put(ls[7], f.kmMax, px(70), px(100))
	put(ls[8], f.pFrom, px(42), px(90))
	cx -= px(8)
	put(ls[9], f.pTo, px(14), px(90))
	put(ls[10], f.hpMin, px(52), px(60))
	put(0, f.fuel, 0, px(110))
	put(0, f.gear, 0, px(120))
	put(0, f.seller, 0, px(150))
	y += px(38)
	cx = x
	put(ls[11], f.rank, px(70), px(330))
	moveWin(f.find, cx, y, px(90), px(30))
	cx += px(104)
	put(0, f.saved, 0, px(220))
	moveWin(f.save, cx, y, px(100), px(30))
	moveWin(f.del, cx+px(108), y, px(80), px(30))
	y += px(40)
	moveWin(f.info, x, y, w-2*x, px(20))
	y += px(26)
	moveWin(f.canvas.h, x, y, w-2*x, h-y-px(12))
}

// finderQuery reads the criteria.
func (a *App) finderQuery() FinderQuery {
	f := a.b.find
	n := func(h uintptr) float64 {
		v, _ := parseAmount(getText(h))
		return v
	}
	idx := func(h uintptr, list []statChoice) string {
		i := cbSel(h)
		if i < 0 || i >= len(list) {
			return list[0].Key
		}
		return list[i].Key
	}
	return FinderQuery{Market: idx(f.market, finderMarkets), Make: strings.TrimSpace(getText(f.make_)), Model: strings.TrimSpace(getText(f.model)),
		YearFrom: int(n(f.yFrom)), YearTo: int(n(f.yTo)), KmMax: int(n(f.kmMax)), PriceFrom: n(f.pFrom), PriceTo: n(f.pTo), HPMin: int(n(f.hpMin)),
		Fuel: idx(f.fuel, finderFuels), Gear: idx(f.gear, finderGears), Seller: idx(f.seller, finderSellers), Rank: idx(f.rank, finderRanks)}
}

// finderShow puts a query in the boxes.
func (a *App) finderShow(q FinderQuery) {
	f := a.b.find
	num := func(v float64) string {
		if v == 0 {
			return ""
		}
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	sendMsg(f.market, CB_SETCURSEL, uintptr(choiceIndex(finderMarkets, q.Market)), 0)
	setText(f.make_, q.Make)
	setText(f.model, q.Model)
	setText(f.yFrom, num(float64(q.YearFrom)))
	setText(f.yTo, num(float64(q.YearTo)))
	setText(f.kmMax, num(float64(q.KmMax)))
	setText(f.pFrom, num(q.PriceFrom))
	setText(f.pTo, num(q.PriceTo))
	setText(f.hpMin, num(float64(q.HPMin)))
	sendMsg(f.fuel, CB_SETCURSEL, uintptr(choiceIndex(finderFuels, q.Fuel)), 0)
	sendMsg(f.gear, CB_SETCURSEL, uintptr(choiceIndex(finderGears, q.Gear)), 0)
	sendMsg(f.seller, CB_SETCURSEL, uintptr(choiceIndex(finderSellers, q.Seller)), 0)
	sendMsg(f.rank, CB_SETCURSEL, uintptr(choiceIndex(finderRanks, q.Rank)), 0)
}

func (a *App) finderRun() {
	f := a.b.find
	if f.busy {
		return
	}
	q := a.finderQuery()
	f.busy = true
	setText(f.info, "Searching the collected listings …")
	k := a.b.k
	safeGo("finder", func() {
		var res FinderResult
		db, err := loadMarketDBFile(k.shardFile(q.Market))
		if err != nil {
			res.Err = "Nothing collected in this category yet."
		} else {
			res = findBest(db, q, time.Now())
		}
		postResult(a.hwnd, func() {
			f.busy, f.res, f.q, f.scroll = false, &res, q, 0
			switch {
			case res.Err != "":
				setText(f.info, res.Err)
			default:
				note := fmt.Sprintf("%s for sale fit · showing the top %d", groupDigits(strconv.Itoa(res.Matched), false), len(res.Rows))
				if q.Rank == "value" && res.Rated < res.Matched {
					note += fmt.Sprintf(" · %s of them have enough similar listings to be rated", groupDigits(strconv.Itoa(res.Rated), false))
				}
				setText(f.info, note)
			}
			pInvalidateRect.Call(f.canvas.h, 0, 0)
		})
	})
}

// ---------------------------------------------------------------- saved finders

func (a *App) finderFillSaved(sel string) {
	f := a.b.find
	a.b.k.mu.Lock()
	list := append([]FinderQuery(nil), a.b.k.Set.Finders...)
	a.b.k.mu.Unlock()
	sendMsg(f.saved, CB_RESETCONTENT, 0, 0)
	first := "Saved finders (none yet)"
	if len(list) > 0 {
		first = "Saved finders…"
	}
	sendMsg(f.saved, CB_ADDSTRING, 0, uintptr(unsafe.Pointer(u16(first))))
	cur := 0
	for i, q := range list {
		sendMsg(f.saved, CB_ADDSTRING, 0, uintptr(unsafe.Pointer(u16(q.Name))))
		if q.Name == sel {
			cur = i + 1
		}
	}
	sendMsg(f.saved, CB_SETCURSEL, uintptr(cur), 0)
}

func (a *App) finderLoad() {
	f := a.b.find
	i := cbSel(f.saved) - 1
	a.b.k.mu.Lock()
	list := a.b.k.Set.Finders
	var q FinderQuery
	ok := i >= 0 && i < len(list)
	if ok {
		q = list[i]
	}
	a.b.k.mu.Unlock()
	if ok {
		a.finderShow(q)
		a.finderRun()
	}
}

func (a *App) finderSave() {
	q := a.finderQuery()
	name := ""
	if i := cbSel(a.b.find.saved) - 1; i >= 0 {
		a.b.k.mu.Lock()
		if i < len(a.b.k.Set.Finders) {
			name = a.b.k.Set.Finders[i].Name
		}
		a.b.k.mu.Unlock()
	}
	if name == "" {
		parts := []string{choiceName(finderMarkets, q.Market)}
		if q.Make != "" {
			parts = append(parts, calmCaps(q.Make)+" "+q.Model)
		}
		if q.PriceTo > 0 {
			parts = append(parts, "under "+shortKr(q.PriceTo))
		}
		name = strings.Join(parts, " ")
	}
	vals, ok := a.askStrings(a.hwnd, "Save finder", "A name for these criteria and ranking. The same name replaces the old one.", []string{"Name"}, []string{name})
	if !ok || strings.TrimSpace(vals[0]) == "" {
		return
	}
	q.Name = strings.TrimSpace(vals[0])
	k := a.b.k
	k.mu.Lock()
	replaced := false
	for i := range k.Set.Finders {
		if k.Set.Finders[i].Name == q.Name {
			k.Set.Finders[i], replaced = q, true
		}
	}
	if !replaced {
		k.Set.Finders = append(k.Set.Finders, q)
	}
	k.Save()
	k.mu.Unlock()
	a.finderFillSaved(q.Name)
}

func (a *App) finderDelete() {
	i := cbSel(a.b.find.saved) - 1
	k := a.b.k
	k.mu.Lock()
	if i >= 0 && i < len(k.Set.Finders) {
		k.Set.Finders = append(k.Set.Finders[:i:i], k.Set.Finders[i+1:]...)
		k.Save()
	}
	k.mu.Unlock()
	a.finderFillSaved("")
}

// ---------------------------------------------------------------- the result

func (a *App) paintFinder(hdc uintptr, W, H int) {
	t, px := a.theme, a.px
	f := a.b.find
	c := f.canvas
	fillRect(hdc, RECT{0, 0, int32(W), int32(H)}, t.Bg)
	pSetBkMode.Call(hdc, TRANSPARENT)
	p := newPainter(hdc)
	d := &drawCtx{a: a, t: t, hdc: hdc, p: p}
	c.hits, c.cards = nil, nil
	defer func() {
		p.close()
		for _, fn := range d.texts {
			fn()
		}
	}()
	r := f.res
	if r == nil || len(r.Rows) == 0 {
		d.text("The listings that come out on top show here.", 0, px(10), W, px(24), t.Muted, a.font, DT_SINGLELINE)
		return
	}
	// the chart: everything that fits (grey) and the top 10 (marked)
	chartH := min(px(220), H/3)
	cw := W
	fillRect(hdc, RECT{0, 0, int32(cw), int32(chartH)}, t.Line)
	fillRect(hdc, RECT{1, 1, int32(cw - 1), int32(chartH - 1)}, t.Panel)
	xName := "km"
	if f.q.Market == "boat" {
		xName = "model year"
	}
	d.text("Where the top 10 sit among all that fit", px(14), px(8), cw-px(28), px(22), t.Text, a.bold, DT_SINGLELINE)
	d.text("grey: all that fit · blue: the top 10 · price against "+xName, px(14), px(30), cw-px(28), px(18), t.Muted, a.font, DT_SINGLELINE)
	var top []ScatterPoint
	for i, row := range r.Rows {
		if i >= 10 {
			break
		}
		x := float64(row.Rec.Km)
		if f.q.Market == "boat" {
			x = float64(row.Rec.Year)
		}
		top = append(top, ScatterPoint{x, row.Rec.Price})
	}
	ds := dataset{Points: [][]ScatterPoint{r.All, top}, PointColors: []uint32{mix(t.Muted, t.Panel, 0.45), t.Accent}, Fmt: shortKr, Money: true, Empty: "Too few to draw."}
	if f.q.Market == "boat" {
		ds.XFmt = func(v float64) string { return fmt.Sprintf("%.0f", v) }
	}
	cx, cy, cwi, chi := px(70), px(54), cw-px(90), chartH-px(80)
	d.dotForm(&ds, cx, cy, cwi, chi)
	y := chartH + px(14)
	// the list
	cols := []struct {
		title string
		w     float64
		right bool
	}{{"#", 0.04, false}, {"Listing", 0.34, false}, {"Year", 0.07, true}, {"Km", 0.09, true}, {"Price", 0.1, true}, {"Expected", 0.1, true}, {"under ← → over", 0.14, false}, {map[string]string{"drop": "Dropped", "days": "On FINN"}[f.q.Rank], 0.12, true}}
	drawRow := func(cells []string, color uint32, font uintptr, ry int) {
		x := 0
		for i, s := range cells {
			w := int(float64(W) * cols[i].w)
			flags := uint32(DT_SINGLELINE | DT_END_ELLIPSIS | DT_VCENTER)
			if cols[i].right {
				flags |= DT_RIGHT
			}
			d.text(s, x, ry, w-px(8), px(22), color, font, flags)
			x += w
		}
	}
	var head []string
	for _, col := range cols {
		head = append(head, col.title)
	}
	if head[7] == "" {
		head[7] = "vs expected"
	}
	drawRow(head, t.Muted, a.font, y)
	y += px(24)
	rowH := px(24)
	barX := 0
	for i := 0; i < 6; i++ {
		barX += int(float64(W) * cols[i].w)
	}
	barW := int(float64(W)*cols[6].w) - px(12)
	for i, row := range r.Rows {
		if y+rowH > H {
			break
		}
		rec := row.Rec
		exp := "–"
		if row.Expected > 0 {
			exp = shortKr(row.Expected)
		}
		why := ""
		switch f.q.Rank {
		case "drop":
			why = fmt.Sprintf("−%.0f %% since listed", row.Drop*100)
		case "days":
			why = fmt.Sprintf("%d days", row.Days)
		default:
			if row.Expected > 0 {
				why = fmt.Sprintf("%+.0f %%", row.Diff*100)
			}
		}
		km := "–"
		if rec.Km > 0 {
			km = shortNum(float64(rec.Km)) + " km"
		}
		if i%2 == 1 {
			fillRect(hdc, RECT{0, int32(y), int32(W), int32(y + rowH)}, mix(t.Bg, t.Panel, 0.6))
		}
		link := "https://www.finn.no/" + rec.ID
		c.hits = append(c.hits, hitArea{RECT{0, int32(y), int32(W), int32(y + rowH)}, func() { shellOpen(link) }})
		drawRow([]string{strconv.Itoa(i + 1), rec.Title, strconv.Itoa(rec.Year), km, shortKr(rec.Price), exp, "", why}, t.Text, a.font, y)
		// the value bar: how far under (green) or over (red) the expected price
		if row.Expected > 0 {
			mid := barX + barW/2
			fillRect(hdc, RECT{int32(barX), int32(y + px(11)), int32(barX + barW), int32(y + px(13))}, t.Line)
			span := int(math.Min(1, math.Abs(row.Diff)/0.4) * float64(barW/2))
			green, red := rgb(30, 150, 70), rgb(200, 60, 50)
			if t.Dark {
				green, red = rgb(90, 200, 120), rgb(240, 110, 100)
			}
			col := green
			if row.Diff > 0 {
				col = red
				fillRect(hdc, RECT{int32(mid), int32(y + px(7)), int32(mid + span), int32(y + px(17))}, col)
			} else {
				fillRect(hdc, RECT{int32(mid - span), int32(y + px(7)), int32(mid), int32(y + px(17))}, col)
			}
			fillRect(hdc, RECT{int32(mid), int32(y + px(4)), int32(mid + 1), int32(y + px(20))}, t.Muted)
		}
		y += rowH
	}
	if len(r.Rows) > 0 {
		d.text("Click a row to open the listing on FINN.", 0, min(y+px(6), H-px(20)), W, px(18), t.Muted, a.font, DT_SINGLELINE)
	}
}
