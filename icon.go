package main

import (
	"bytes"
	"encoding/binary"
	"math"
)

// The app icon is drawn in code: a navy tile with a magnifying glass and a
// green down-arrow (a price going down).

type rgba struct{ r, g, b, a float64 }

func iconPixel(x, y float64) rgba {
	// x, y in 0..1
	navy := rgba{15, 42, 68, 255}
	white := rgba{255, 255, 255, 255}
	green := rgba{34, 197, 94, 255}
	// rounded square
	rr := 0.2
	dx := math.Max(math.Max(rr-x, x-(1-rr)), 0)
	dy := math.Max(math.Max(rr-y, y-(1-rr)), 0)
	if dx*dx+dy*dy > rr*rr {
		return rgba{}
	}
	c := navy
	cx, cy, r := 0.43, 0.42, 0.25
	d := math.Hypot(x-cx, y-cy)
	// handle
	hx, hy := 0.62, 0.61
	ex, ey := 0.82, 0.81
	t := ((x-hx)*(ex-hx) + (y-hy)*(ey-hy)) / ((ex-hx)*(ex-hx) + (ey-hy)*(ey-hy))
	if t >= 0 && t <= 1 {
		px, py := hx+t*(ex-hx), hy+t*(ey-hy)
		if math.Hypot(x-px, y-py) < 0.065 {
			c = white
		}
	}
	if d < r+0.055 && d > r-0.055 {
		c = white
	}
	// down arrow inside the lens
	if d < r-0.055 {
		ax, ay := cx, cy
		// stem
		if math.Abs(x-ax) < 0.045 && y > ay-0.15 && y < ay+0.02 {
			c = green
		}
		// head (triangle pointing down)
		if y >= ay-0.01 && y <= ay+0.14 {
			half := 0.12 * (ay + 0.14 - y) / 0.15
			if math.Abs(x-ax) <= half {
				c = green
			}
		}
	}
	return c
}

// iconDIB returns one icon image in the format CreateIconFromResourceEx and
// .ico files use: BITMAPINFOHEADER + 32-bit BGRA rows (bottom-up) + AND mask.
func iconDIB(size int) []byte {
	var buf bytes.Buffer
	hdr := struct {
		Size                   uint32
		Width, Height          int32
		Planes, BitCount       uint16
		Compression, SizeImage uint32
		XPels, YPels           int32
		ClrUsed, ClrImportant  uint32
	}{40, int32(size), int32(size * 2), 1, 32, 0, 0, 0, 0, 0, 0}
	binary.Write(&buf, binary.LittleEndian, hdr)
	const ss = 4
	for row := size - 1; row >= 0; row-- {
		for col := 0; col < size; col++ {
			var acc rgba
			for sy := 0; sy < ss; sy++ {
				for sx := 0; sx < ss; sx++ {
					p := iconPixel((float64(col)+(float64(sx)+0.5)/ss)/float64(size), (float64(row)+(float64(sy)+0.5)/ss)/float64(size))
					acc.r += p.r * p.a
					acc.g += p.g * p.a
					acc.b += p.b * p.a
					acc.a += p.a
				}
			}
			n := float64(ss * ss)
			a := acc.a / n
			var r, g, b float64
			if acc.a > 0 {
				r, g, b = acc.r/acc.a, acc.g/acc.a, acc.b/acc.a
			}
			buf.Write([]byte{byte(b), byte(g), byte(r), byte(a)})
		}
	}
	maskRow := ((size + 31) / 32) * 4
	buf.Write(make([]byte, maskRow*size))
	return buf.Bytes()
}

// iconFile builds a multi-size .ico file.
func iconFile() []byte {
	sizes := []int{16, 20, 24, 32, 40, 48, 64, 256}
	var imgs [][]byte
	for _, s := range sizes {
		imgs = append(imgs, iconDIB(s))
	}
	var buf bytes.Buffer
	binary.Write(&buf, binary.LittleEndian, [3]uint16{0, 1, uint16(len(sizes))})
	offset := 6 + 16*len(sizes)
	for i, s := range sizes {
		w := byte(s)
		if s >= 256 {
			w = 0
		}
		buf.Write([]byte{w, w, 0, 0})
		binary.Write(&buf, binary.LittleEndian, [2]uint16{1, 32})
		binary.Write(&buf, binary.LittleEndian, [2]uint32{uint32(len(imgs[i])), uint32(offset)})
		offset += len(imgs[i])
	}
	for _, im := range imgs {
		buf.Write(im)
	}
	return buf.Bytes()
}
