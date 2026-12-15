//go:build windows

package main

// Tools › Value: type a registration number and kilometres (or make, model
// and model year) and see what the vehicle is listed at, what similar ones
// went for, and what the same class from other makes costs.

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

type valueUI struct {
	plate, km, make_, model, year uintptr
	lookup, estimate, info        uintptr
	canvas                        *StatsCanvas
	vi                            VehicleInfo // the last register answer
	res                           *ValueResult
	busy                          bool
}

// tool controls: label, edit, button and canvas in a section of the Tools page
func (a *App) tLabel(sec int, text string, hint bool) uintptr {
	h := a.ctl(bpTools, sec, kStatic, "STATIC", text, SS_LEFT|SS_NOTIFY, 0, 0)
	if hint {
		a.role(h, roleHint)
	}
	return h
}

func (a *App) tEdit(sec int, style uint32) uintptr {
	return a.ctl(bpTools, sec, kEdit, "EDIT", "", WS_TABSTOP|ES_AUTOHSCROLL|style, WS_EX_CLIENTEDGE, 0)
}

func (a *App) tButton(sec int, text string, fn func()) uintptr {
	return a.ctl(bpTools, sec, kButton, "BUTTON", text, WS_TABSTOP|BS_PUSHBUTTON, 0, a.id(fn))
}

func (a *App) tCanvas(sec int) *StatsCanvas {
	c := a.newCanvas(bpTools)
	a.info[c.h].sec = sec
	return c
}

func (a *App) showTool(i int) {
	a.toolSec = i
	if uiTestDir == "" {
		a.b.k.mu.Lock()
		a.b.k.Set.ToolSec = i
		a.b.k.mu.Unlock()
	}
	a.applyVisibility()
	a.layout()
}

func (a *App) buildTools() {
	v := &valueUI{}
	a.b.val = v
	bVal := a.tButton(-1, "Value of a vehicle", func() { a.showTool(0) })
	bFind := a.tButton(-1, "Best value finder", func() { a.showTool(1) })
	a.buildFinder()
	head := a.tLabel(0, "Value of a vehicle", false)
	a.role(head, roleHeading)
	sub := a.tLabel(0, "Type a registration number and the kilometres, and press Look up. Or type make, model and model year yourself.", true)
	lPlate := a.tLabel(0, "Registration number", false)
	v.plate = a.tEdit(0, ES_UPPERCASE)
	lKm := a.tLabel(0, "Kilometres", false)
	v.km = a.tEdit(0, 0)
	v.lookup = a.tButton(0, "Look up", func() { a.valueLookup() })
	lMake := a.tLabel(0, "Make", false)
	v.make_ = a.tEdit(0, 0)
	lModel := a.tLabel(0, "Model", false)
	v.model = a.tEdit(0, 0)
	lYear := a.tLabel(0, "Model year", false)
	v.year = a.tEdit(0, ES_NUMBER)
	v.estimate = a.tButton(0, "Estimate value", func() { a.valueEstimate() })
	v.info = a.tLabel(0, "", true)
	v.canvas = a.tCanvas(0)
	v.canvas.custom = a.paintValue
	a.layouts[bpTools] = func(w, h int) {
		px := a.px
		x, y := px(18), a.top()
		// the switch between the two tools: the one shown is marked
		moveWin(bVal, x, y, px(170), px(30))
		moveWin(bFind, x+px(178), y, px(170), px(30))
		setTextIfChanged(bVal, map[bool]string{true: "● Value of a vehicle", false: "Value of a vehicle"}[a.toolSec == 0])
		setTextIfChanged(bFind, map[bool]string{true: "● Best value finder", false: "Best value finder"}[a.toolSec == 1])
		y += px(42)
		if a.toolSec == 1 {
			a.layoutFinder(x, y, w, h)
			return
		}
		moveWin(head, x, y, w-2*x, px(26))
		moveWin(sub, x, y+px(28), w-2*x, px(20))
		y += px(60)
		put := func(lbl, ctl uintptr, cx, lw, cw int) int {
			moveWin(lbl, cx, y+px(4), lw, px(20))
			moveWin(ctl, cx+lw, y, cw, px(28))
			return cx + lw + cw + px(16)
		}
		cx := put(lPlate, v.plate, x, px(140), px(110))
		cx = put(lKm, v.km, cx, px(80), px(100))
		moveWin(v.lookup, cx, y, px(100), px(28))
		y += px(38)
		cx = put(lMake, v.make_, x, px(140), px(130))
		cx = put(lModel, v.model, cx, px(56), px(160))
		cx = put(lYear, v.year, cx, px(86), px(64))
		moveWin(v.estimate, cx, y, px(130), px(28))
		y += px(38)
		moveWin(v.info, x, y, w-2*x, px(20))
		y += px(26)
		moveWin(v.canvas.h, x, y, w-2*x, h-y-px(12))
	}
}

// valueLookup asks Statens vegvesen about the plate and fills in the fields.
func (a *App) valueLookup() {
	v := a.b.val
	plate := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(getText(v.plate)), " ", ""))
	if plate == "" {
		setText(v.info, "Type a registration number first.")
		return
	}
	a.b.k.mu.Lock()
	key := strings.TrimSpace(a.b.k.Set.VegvesenKey)
	a.b.k.mu.Unlock()
	if key == "" {
		setText(v.info, "No Statens vegvesen key yet (Settings › Vehicle register) – type make, model and model year instead.")
		return
	}
	setText(v.info, "Looking up "+plate+" at Statens vegvesen …")
	safeGo("value lookup", func() {
		vi, err := lookupRetry(key, plate, nil)
		postResult(a.hwnd, func() {
			switch {
			case err != nil:
				setText(v.info, "✕ "+err.Error())
				return
			case vi.NotFound:
				setText(v.info, plate+" isn't in the register – type make, model and model year instead.")
				return
			}
			v.vi = vi
			setText(v.make_, calmCaps(vi.Make))
			setText(v.model, vi.Model)
			year := vi.ModelYear
			if year == 0 && vi.FirstRegNorway != 0 {
				year = dayTime(vi.FirstRegNorway).Year()
			}
			if year > 0 {
				setText(v.year, strconv.Itoa(year))
			}
			facts := []string{calmCaps(vi.Make) + " " + vi.Model}
			if year > 0 {
				if vi.ModelYear == 0 {
					facts = append(facts, fmt.Sprintf("first registered %d (check the model year)", year))
				} else {
					facts = append(facts, strconv.Itoa(year))
				}
			}
			if vi.Fuel != "" {
				facts = append(facts, vi.Fuel)
			}
			if vi.KW > 0 {
				facts = append(facts, fmt.Sprintf("%.0f hp", vi.KW*1.36))
			}
			if vi.Weight > 0 {
				facts = append(facts, groupDigits(strconv.Itoa(vi.Weight), false)+" kg")
			}
			setText(v.info, strings.Join(facts, " · ")+" – from Statens vegvesen")
			if strings.TrimSpace(getText(v.km)) != "" {
				a.valueEstimate()
			}
		})
	})
}

// valueEstimate works the value out from the fields.
func (a *App) valueEstimate() {
	v := a.b.val
	if v.busy {
		return
	}
	km, ok := parseAmount(getText(v.km))
	year, _ := strconv.Atoi(strings.TrimSpace(getText(v.year)))
	q := ValueQuery{Make: strings.TrimSpace(getText(v.make_)), Model: strings.TrimSpace(getText(v.model)), Year: year, Km: int(km)}
	if !ok || q.Make == "" || q.Model == "" || year < 1950 {
		setText(v.info, "Give kilometres, make, model and model year (or look the plate up).")
		return
	}
	if strings.EqualFold(q.Make, v.vi.Make) && strings.EqualFold(q.Model, v.vi.Model) { // the register's facts too
		q.Fuel, q.HP, q.Kg = v.vi.Fuel, int(v.vi.KW*1.36+0.5), v.vi.Weight
	}
	market := marketOfClass(v.vi.Class)
	v.busy = true
	setText(v.info, "Working it out from the collected listings …")
	k := a.b.k
	safeGo("value estimate", func() {
		var best ValueResult
		markets := []string{"car", "mc"}
		if market != "" {
			markets = []string{market}
		}
		for _, m := range markets {
			db, err := loadMarketDBFile(k.shardFile(m))
			if err != nil {
				continue
			}
			r := valueOf(db, q, time.Now())
			r.Market = m
			if best.Market == "" || best.Err != "" && r.Err == "" || r.Err == "" && r.N > best.N {
				best = r
			}
		}
		if best.Market == "" {
			best.Err = "No collected cars or MC yet."
		}
		postResult(a.hwnd, func() {
			v.busy = false
			v.res = &best
			if best.Err != "" {
				setText(v.info, best.Err)
			} else {
				setText(v.info, fmt.Sprintf("Based on %d similar %s %s for sale (model years %d–%d) and %d that went in the last 4 months.",
					best.N, calmCaps(q.Make), best.FamilyName, best.YearFrom, best.YearTo, best.NGone))
			}
			pInvalidateRect.Call(v.canvas.h, 0, 0)
		})
	})
}

// paintValue draws the result: three numbers, your vehicle among similar
// ones, the nearest for sale, and the same class from other makes.
func (a *App) paintValue(hdc uintptr, W, H int) {
	t, px := a.theme, a.px
	v := a.b.val
	c := v.canvas
	fillRect(hdc, RECT{0, 0, int32(W), int32(H)}, t.Bg)
	pSetBkMode.Call(hdc, TRANSPARENT)
	p := newPainter(hdc)
	d := &drawCtx{a: a, t: t, hdc: hdc, p: p}
	c.hits, c.cards = nil, nil
	defer func() {
		p.close()
		for _, f := range d.texts {
			f()
		}
	}()
	r := v.res
	if r == nil || r.Err != "" {
		d.text("The result shows here.", 0, px(10), W, px(24), t.Muted, a.font, DT_SINGLELINE)
		return
	}
	// three numbers
	gap := px(12)
	tw := (min(W, px(900)) - 2*gap) / 3
	tile := func(i int, label, val, sub string) {
		x := i * (tw + gap)
		fillRect(hdc, RECT{int32(x), 0, int32(x + tw), int32(px(84))}, t.Line)
		fillRect(hdc, RECT{int32(x + 1), 1, int32(x + tw - 1), int32(px(84) - 1)}, t.Panel)
		d.text(label, x+px(14), px(10), tw-px(20), px(20), t.Muted, a.font, DT_SINGLELINE)
		d.text(val, x+px(14), px(30), tw-px(20), px(30), t.Text, a.big, DT_SINGLELINE)
		d.text(sub, x+px(14), px(60), tw-px(20), px(20), t.Muted, a.font, DT_SINGLELINE|DT_END_ELLIPSIS)
	}
	round := func(f float64) string { return kr(math.Round(f/1000) * 1000) }
	tile(0, "List it at", round(r.Asking), fmt.Sprintf("normal range %s–%s", shortKr(r.Lo), shortKr(r.Hi)))
	saleSub := fmt.Sprintf("last price of %d similar that went", r.SaleN)
	if r.SaleN == 0 {
		saleSub = "rough: 5 % under – too few have gone yet"
	}
	tile(1, "Likely sale price", round(r.Sale), saleSub)
	tile(2, "What changes the price", fmt.Sprintf("%s per 10 000 km", kr(math.Round(math.Abs(r.Per10k)/100)*100)),
		fmt.Sprintf("a year newer: %+.0f %%", r.PerYearPct))
	y := px(100)
	// the chart: similar ones for sale (dots), those that went (hollow), the line, you
	chartH := min(px(260), max(px(160), (H-y)/2))
	ds := dataset{Title: "Your vehicle among similar ones", Points: [][]ScatterPoint{r.Points, r.GonePts},
		PointColors: []uint32{mix(t.Accent, t.Panel, 0.25), mix(t.Muted, t.Panel, 0.3)}, Trend: [][]ScatterPoint{r.Curve},
		Fmt: shortKr, Money: true, Forms: []string{fDots}, Empty: "Too few to draw."}
	cw := min(W, px(900))
	fillRect(hdc, RECT{0, int32(y), int32(cw), int32(y + chartH)}, t.Line)
	fillRect(hdc, RECT{1, int32(y + 1), int32(cw - 1), int32(y + chartH - 1)}, t.Panel)
	d.text(ds.Title, px(14), y+px(8), cw-px(28), px(22), t.Text, a.bold, DT_SINGLELINE)
	d.text(fmt.Sprintf("model years %d–%d · blue: for sale · grey: went · line: expected at your model year · orange: you", r.YearFrom, r.YearTo),
		px(14), y+px(30), cw-px(28), px(18), t.Muted, a.font, DT_SINGLELINE|DT_END_ELLIPSIS)
	cx, cy, cwi, chi := px(70), y+px(56), cw-px(90), chartH-px(84)
	d.dotForm(&ds, cx, cy, cwi, chi)
	// you: on the same axes as the dots (dotForm's ranges)
	var xs, ys []float64
	for _, pts := range ds.Points {
		for _, q := range pts {
			xs, ys = append(xs, q.X), append(ys, q.Y)
		}
	}
	if len(xs) >= 3 {
		sort.Float64s(xs)
		sort.Float64s(ys)
		xlo, xhi := math.Min(0, xs[0]), xs[len(xs)*97/100]*1.05
		ax := d.axis(ys[len(ys)*3/100], ys[len(ys)*97/100], true)
		yx := cx + int(float64(cwi)*(float64(r.Q.Km)-xlo)/(xhi-xlo))
		if yx >= cx && yx <= cx+cwi {
			yy := ax.yOf(math.Max(ax.lo, math.Min(ax.hi, r.Asking)), cy, chi)
			p.dot(yx, yy, px(6), t.Warn)
			d.later("you", yx+px(9), yy-px(18), px(40), px(18), t.Text, a.bold, DT_SINGLELINE)
		}
	}
	y += chartH + px(14)
	// two tables: the nearest for sale, and other makes
	colW := (cw - gap) / 2
	table := func(x int, title string, head []string, rows [][]string, widths []float64, links []string) {
		d.text(title, x, y, colW, px(22), t.Text, a.bold, DT_SINGLELINE)
		ry := y + px(26)
		draw := func(cells []string, color uint32, font uintptr) {
			cxx := x
			for i, s := range cells {
				w := int(float64(colW) * widths[i])
				flags := uint32(DT_SINGLELINE | DT_END_ELLIPSIS)
				if i > 0 {
					flags |= DT_RIGHT
				}
				d.text(s, cxx, ry, w-px(6), px(20), color, font, flags)
				cxx += w
			}
			ry += px(22)
		}
		draw(head, t.Muted, a.font)
		for i, row := range rows {
			if ry+px(20) > H {
				break
			}
			if i < len(links) && links[i] != "" {
				link := links[i]
				c.hits = append(c.hits, hitArea{RECT{int32(x), int32(ry), int32(x + colW), int32(ry + px(20))}, func() { shellOpen(link) }})
				draw(row, t.Accent, a.font)
			} else {
				draw(row, t.Text, a.font)
			}
		}
	}
	var rows [][]string
	var links []string
	for _, cp := range r.Comps {
		rows = append(rows, []string{cp.Rec.Title, strconv.Itoa(cp.Rec.Year), shortNum(float64(cp.Rec.Km)) + " km", shortKr(cp.Rec.Price), shortKr(cp.Adj)})
		links = append(links, "https://www.finn.no/"+cp.Rec.ID)
	}
	table(0, "Nearest for sale (click to open on FINN)", []string{"Listing", "Year", "Km", "Price", "At yours"}, rows, []float64{0.46, 0.12, 0.14, 0.14, 0.14}, links)
	rows = nil
	for _, o := range r.Others {
		rows = append(rows, []string{o.Name, shortKr(o.Median), fmt.Sprintf("%+.0f %%", o.Diff*100), strconv.Itoa(o.N)})
	}
	if len(rows) == 0 {
		rows = [][]string{{"None with enough listings yet", "", "", ""}}
	}
	table(colW+gap, "Same class, other makes (at your year and km)", []string{"Model", "Median", "vs yours", "Listings"}, rows, []float64{0.46, 0.2, 0.17, 0.17}, nil)
}
