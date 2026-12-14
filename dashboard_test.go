package main

import "testing"

func TestDashLayout(t *testing.T) {
	d := defaultDashboard("x")
	for i, a := range d.Tiles {
		for j, b := range d.Tiles {
			if i != j && a.overlaps(b) {
				t.Fatalf("default overlaps: %v %v", a, b)
			}
		}
	}
	// move "median" (6) onto "year" (7): year moves down, nothing overlaps
	tiles := append([]DashTile(nil), d.Tiles...)
	tiles[6].X = 6
	out := placeTile(tiles, 6)
	if out[6].X != 6 || out[6].Y != 2 {
		t.Fatalf("moved tile not kept: %+v", out[6])
	}
	for i, a := range out {
		for j, b := range out {
			if i != j && a.overlaps(b) {
				t.Fatalf("overlap after move: %v %v", a, b)
			}
		}
	}
	if out[7].Y < 6 {
		t.Fatalf("year chart should go below: %+v", out[7])
	}
	// too wide / off the side is clamped
	tiles[0].X, tiles[0].W = 11, 5
	out = placeTile(tiles, 0)
	if out[0].X+out[0].W > dashCols {
		t.Fatalf("clamp: %+v", out[0])
	}
	x, y := freeSpot(d.Tiles, 4, 4)
	if y != 10 || x != 0 {
		t.Fatalf("free spot %d,%d", x, y)
	}
	if uniqueDashName([]Dashboard{{Name: "A"}, {Name: "A 2"}}, "A") != "A 3" {
		t.Fatal("unique name")
	}
}
