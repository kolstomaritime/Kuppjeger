//go:build windows

package main

// The tile grid shared by the dashboard and the Statistics page: number
// tiles and charts on 12 columns, moved and resized by dragging in edit mode.

import (
	"sort"
	"strings"
)

type gridState struct {
	edit bool
	get  func() []DashTile
	set  func([]DashTile)
	// a drag in progress (edit mode)
	drag     int // tile index, -1 = none
	resize   bool
	sx, sy   int32
	orig     DashTile
	preview  []DashTile // the layout while dragging
	colW     float64    // grid cell size in the last paint
	rowH     int
	gridTop  int
	scroll   int
	contentH int
	minRow   int // the smallest row height (px); the grid scrolls when taller than the canvas
}

// paintGrid draws the tiles from top down.
func (c *StatsCanvas) paintGrid(d *drawCtx, top, W, H int) {
	a, t, px, hdc, g := c.a, c.a.theme, c.a.px, d.hdc, c.grid
	tiles := g.get()
	if g.drag >= 0 && g.preview != nil {
		tiles = g.preview
	}
	gap := px(10)
	rows := max(dashBottom(tiles), 10)
	if g.edit {
		rows = max(rows, dashBottom(tiles)+2) // room to drop below
	}
	availH := H - top
	minRow := px(34)
	if g.minRow > 0 {
		minRow = g.minRow
	}
	rowH := max(minRow, (availH+gap)/max(dashBottom(tiles), 1))
	if g.edit || dashBottom(tiles) < 10 {
		rowH = max(minRow, (availH+gap)/rows)
	}
	colW := float64(W+gap) / dashCols
	g.colW, g.rowH, g.gridTop = colW, rowH, top
	g.contentH = rows * rowH
	g.scroll = max(0, min(g.scroll, g.contentH-availH))
	oy := top - g.scroll
	rectOf := func(tl DashTile) (int, int, int, int) {
		return int(float64(tl.X) * colW), oy + tl.Y*rowH, int(float64(tl.W)*colW) - gap, tl.H*rowH - gap
	}
	if g.edit { // the grid cells, faintly
		for r := 0; r < rows; r++ {
			for col := 0; col < dashCols; col++ {
				x, y := int(float64(col)*colW), oy+r*rowH
				fillRect(hdc, RECT{int32(x), int32(y), int32(x + int(colW) - gap), int32(y + rowH - gap)}, mix(t.Bg, t.Line, 0.35))
			}
		}
	}
	nums := map[string]numTile{}
	for _, n := range c.numberTiles(true) {
		nums[n.id] = n
	}
	charts := map[string]marketChart{}
	for _, mc := range chartList() {
		charts[mc.ID] = mc
	}
	for i, tl := range tiles {
		x, y, w, h := rectOf(tl)
		if y+h < top || y > H {
			continue
		}
		if n, ok := nums[tl.ID]; ok {
			c.drawNumTile(d, n, x, y, w, h)
		} else if mc, ok := charts[tl.ID]; ok {
			ds := c.chartDataset(mc)
			c.drawChartCard(d, tl.ID, &ds, x, y, w, h)
		} else { // a chart that was deleted
			fillRect(hdc, RECT{int32(x), int32(y), int32(x + w), int32(y + h)}, t.Panel)
			d.text("This chart no longer exists – remove it in edit mode.", x+px(14), y+px(10), w-px(20), h-px(20), t.Muted, a.font, DT_WORDBREAK)
		}
		if g.edit {
			col := t.Line
			if i == g.drag {
				col = t.Accent
			}
			for _, r := range []RECT{{int32(x), int32(y), int32(x + w), int32(y + 2)}, {int32(x), int32(y + h - 2), int32(x + w), int32(y + h)},
				{int32(x), int32(y), int32(x + 2), int32(y + h)}, {int32(x + w - 2), int32(y), int32(x + w), int32(y + h)}} {
				fillRect(hdc, r, col)
			}
			// ✕ and the resize grip
			xr := RECT{int32(x + w - px(28)), int32(y + px(4)), int32(x + w - px(4)), int32(y + px(28))}
			fillRect(hdc, xr, mix(t.Panel, t.Line, 0.7))
			d.text("✕", int(xr.Left), int(xr.Top), px(24), px(24), t.Text, a.bold, DT_SINGLELINE|DT_CENTER|DT_VCENTER)
			idx := i
			c.hits = append(c.hits, hitArea{xr, func() { c.removeTile(idx) }})
			gs := px(14)
			for k := 0; k < 3; k++ {
				o := k * px(4)
				fillRect(hdc, RECT{int32(x + w - gs + o), int32(y + h - px(4) - o), int32(x + w - px(3)), int32(y + h - px(3) - o)}, t.Accent)
			}
		}
	}
}

// tileAt finds the tile under a point: its index, and whether the point is on
// its resize corner.
func (c *StatsCanvas) tileAt(x, y int32) (int, bool) {
	g := c.grid
	if g == nil || g.colW == 0 {
		return -1, false
	}
	gap := c.a.px(10)
	for i, tl := range g.get() {
		tx := int32(float64(tl.X) * g.colW)
		ty := int32(g.gridTop - g.scroll + tl.Y*g.rowH)
		tw, th := int32(float64(tl.W)*g.colW)-int32(gap), int32(tl.H*g.rowH-gap)
		if x >= tx && x < tx+tw && y >= ty && y < ty+th {
			k := int32(c.a.px(22))
			return i, x >= tx+tw-k && y >= ty+th-k
		}
	}
	return -1, false
}

// dashMouseDown starts a move or resize in edit mode. True = handled.
func (c *StatsCanvas) dashMouseDown(x, y int32) bool {
	g := c.grid
	if g == nil || !g.edit || c.hitAt(x, y) != nil {
		return false
	}
	i, corner := c.tileAt(x, y)
	if i < 0 {
		return false
	}
	tiles := g.get()
	g.drag, g.resize = i, corner
	g.sx, g.sy, g.orig = x, y, tiles[i]
	g.preview = append([]DashTile(nil), tiles...)
	pSetCapture.Call(c.h)
	return true
}

func (c *StatsCanvas) dashMouseMove(x, y int32) bool {
	g := c.grid
	if g == nil || g.drag < 0 {
		return false
	}
	dx := int(float64(x-g.sx)/g.colW + 0.5*sign(float64(x-g.sx)))
	dy := int(float64(y-g.sy)/float64(g.rowH) + 0.5*sign(float64(y-g.sy)))
	t := g.orig
	if g.resize {
		t.W, t.H = t.W+dx, t.H+dy
	} else {
		t.X, t.Y = t.X+dx, t.Y+dy
	}
	tiles := append([]DashTile(nil), g.get()...)
	tiles[g.drag] = t
	g.preview = placeTile(tiles, g.drag)
	pInvalidateRect.Call(c.h, 0, 0)
	return true
}

func (c *StatsCanvas) dashMouseUp() bool {
	g := c.grid
	if g == nil || g.drag < 0 {
		return false
	}
	pReleaseCapture.Call()
	if g.preview != nil {
		g.set(g.preview)
	}
	g.drag, g.preview = -1, nil
	pInvalidateRect.Call(c.h, 0, 0)
	return true
}

func sign(f float64) float64 {
	if f < 0 {
		return -1
	}
	return 1
}

// dashWheel scrolls a grid taller than its canvas. False = not a grid.
func (c *StatsCanvas) dashWheel(delta int) bool {
	g := c.grid
	if g == nil {
		return false
	}
	g.scroll -= delta * g.rowH / 120
	pInvalidateRect.Call(c.h, 0, 0)
	return true
}

// dashCursor: the cursor over the grid in edit mode (0 = the usual one).
func (c *StatsCanvas) dashCursor(x, y int32) uintptr {
	g := c.grid
	if g == nil || !g.edit || c.hitAt(x, y) != nil {
		return 0
	}
	if g.drag >= 0 {
		if g.resize {
			return 32642 // IDC_SIZENWSE
		}
		return 32646 // IDC_SIZEALL
	}
	if i, corner := c.tileAt(x, y); i >= 0 {
		if corner {
			return 32642
		}
		return 32646
	}
	return 0
}

// ---------------------------------------------------------------- the Statistics page as tiles

var statsNumberIDs = []string{"n:forsale", "n:new", "n:gone", "n:median", "n:days", "n:sold"}

// defaultStatsTiles: the six numbers in a row, then the charts three across.
func defaultStatsTiles(charts []string) []DashTile {
	var t []DashTile
	for i, id := range statsNumberIDs {
		t = append(t, DashTile{id, i * 2, 0, 2, 2})
	}
	for i, id := range charts {
		t = append(t, DashTile{id, (i % 3) * 4, 2 + (i/3)*5, 4, 5})
	}
	return t
}

// statsTiles: the saved layout, kept in step with the charts ticked under
// Charts… (new ones placed where there is room, unticked ones taken off).
func (a *App) statsTiles() []DashTile {
	charts := a.currentCharts(true)
	a.b.k.mu.Lock()
	saved := append([]DashTile(nil), a.b.k.Set.StatsTiles...)
	a.b.k.mu.Unlock()
	if len(saved) == 0 {
		return defaultStatsTiles(charts)
	}
	var out []DashTile
	have := map[string]bool{}
	for _, t := range saved {
		if strings.HasPrefix(t.ID, "n:") || containsStr(charts, t.ID) {
			out = append(out, t)
			have[t.ID] = true
		}
	}
	for _, id := range charts {
		if !have[id] {
			x, y := freeSpot(out, 4, 5)
			out = append(out, DashTile{id, x, y, 4, 5})
		}
	}
	return out
}

// setStatsTiles keeps a layout and which charts it holds.
func (a *App) setStatsTiles(tiles []DashTile) {
	var ids []string
	sorted := append([]DashTile(nil), tiles...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Y != sorted[j].Y {
			return sorted[i].Y < sorted[j].Y
		}
		return sorted[i].X < sorted[j].X
	})
	for _, t := range sorted {
		if !strings.HasPrefix(t.ID, "n:") {
			ids = append(ids, t.ID)
		}
	}
	a.b.k.mu.Lock()
	a.b.k.Set.StatsTiles = tiles
	a.b.k.mu.Unlock()
	a.setCharts(true, ids) // saves
}

func (a *App) statsGrid() *gridState {
	return &gridState{drag: -1, minRow: a.px(30), get: a.statsTiles, set: a.setStatsTiles}
}

// arrangeStats turns the Statistics page's edit mode on or off.
func (a *App) arrangeStats() {
	g := a.canvas.grid
	if g == nil {
		return
	}
	g.edit = !g.edit
	setText(a.b.sc.arrange, map[bool]string{true: "Done", false: "Arrange"}[g.edit])
	pInvalidateRect.Call(a.canvas.h, 0, 0)
}

// resetStatsLayout puts the numbers and charts back in rows.
func (a *App) resetStatsLayout() {
	a.b.k.mu.Lock()
	a.b.k.Set.StatsTiles = nil
	a.b.k.Save()
	a.b.k.mu.Unlock()
	pInvalidateRect.Call(a.canvas.h, 0, 0)
}
