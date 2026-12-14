package main

// Dashboards: chosen charts and number tiles placed freely on a grid of 12
// columns, in a window of their own. Saved in builder.json.

import (
	"fmt"
	"sort"
)

const dashCols = 12

// DashTile is one tile, in grid cells.
type DashTile struct {
	ID string `json:"id"` // a chart id ("year", "u:…") or a number ("n:forsale")
	X  int    `json:"x"`
	Y  int    `json:"y"`
	W  int    `json:"w"`
	H  int    `json:"h"`
}

// Dashboard is a named layout and, if set, what it shows.
type Dashboard struct {
	Name  string     `json:"name"`
	Shows string     `json:"shows,omitempty"` // "shard:<id>" or "view:<saved view>"; "" = what Statistics shows
	Tiles []DashTile `json:"tiles"`
}

func defaultDashboard(name string) Dashboard {
	return Dashboard{Name: name, Tiles: []DashTile{
		{"n:forsale", 0, 0, 2, 2}, {"n:median", 2, 0, 2, 2}, {"n:new", 4, 0, 2, 2},
		{"n:gone", 6, 0, 2, 2}, {"n:days", 8, 0, 2, 2}, {"n:register", 10, 0, 2, 2},
		{"median", 0, 2, 6, 4}, {"year", 6, 2, 6, 4},
		{"km", 0, 6, 4, 4}, {"kmband", 4, 6, 4, 4}, {"mix", 8, 6, 4, 4},
	}}
}

// tileSize is the size a new tile starts with.
func tileSize(id string) (w, h int) {
	if len(id) > 2 && id[:2] == "n:" {
		return 2, 2
	}
	return 4, 4
}

func (t DashTile) overlaps(o DashTile) bool {
	return t.X < o.X+o.W && o.X < t.X+t.W && t.Y < o.Y+o.H && o.Y < t.Y+t.H
}

func clampTile(t DashTile) DashTile {
	t.W = max(1, min(t.W, dashCols))
	t.H = max(1, min(t.H, 24))
	t.X = max(0, min(t.X, dashCols-t.W))
	t.Y = max(0, t.Y)
	return t
}

// placeTile puts tile i where it is and moves the tiles it lands on further
// down, so no two tiles overlap. The others keep their order top to bottom.
func placeTile(tiles []DashTile, i int) []DashTile {
	out := append([]DashTile(nil), tiles...)
	out[i] = clampTile(out[i])
	placed := []int{i}
	var rest []int
	for j := range out {
		if j != i {
			rest = append(rest, j)
		}
	}
	sort.SliceStable(rest, func(a, b int) bool {
		ta, tb := out[rest[a]], out[rest[b]]
		if ta.Y != tb.Y {
			return ta.Y < tb.Y
		}
		return ta.X < tb.X
	})
	for _, j := range rest {
		out[j] = clampTile(out[j])
		for moved := true; moved; {
			moved = false
			for _, k := range placed {
				if out[j].overlaps(out[k]) {
					out[j].Y = out[k].Y + out[k].H
					moved = true
				}
			}
		}
		placed = append(placed, j)
	}
	return out
}

// freeSpot finds the first place (top to bottom, left to right) a w×h tile fits.
func freeSpot(tiles []DashTile, w, h int) (int, int) {
	for y := 0; y < 200; y++ {
		for x := 0; x+w <= dashCols; x++ {
			c := DashTile{X: x, Y: y, W: w, H: h}
			ok := true
			for _, t := range tiles {
				if c.overlaps(t) {
					ok = false
					break
				}
			}
			if ok {
				return x, y
			}
		}
	}
	return 0, dashBottom(tiles)
}

func dashBottom(tiles []DashTile) int {
	b := 0
	for _, t := range tiles {
		b = max(b, t.Y+t.H)
	}
	return b
}

// uniqueDashName gives "name", or "name 2", "name 3"… if taken.
func uniqueDashName(list []Dashboard, name string) string {
	taken := map[string]bool{}
	for _, d := range list {
		taken[d.Name] = true
	}
	if !taken[name] {
		return name
	}
	for i := 2; ; i++ {
		if n := fmt.Sprintf("%s %d", name, i); !taken[n] {
			return n
		}
	}
}
