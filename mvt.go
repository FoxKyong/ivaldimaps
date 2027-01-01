// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"encoding/binary"
	"math"
)

// Writing of vector tiles (MVT 2.1), lines only.

const (
	extent = 4096
	buffer = 64 // units kept beyond the tile border, so that thick lines have no gaps there
)

type point struct{ x, y float64 }
type line []point

type prop struct {
	key string
	val any // string or int
}

type layer struct {
	name  string
	keys  map[string]uint64
	vals  map[any]uint64
	keyb  []byte
	valb  []byte
	feats []byte
	count int
}

func newLayer(name string) *layer {
	return &layer{name: name, keys: map[string]uint64{}, vals: map[any]uint64{}}
}

func field(b []byte, num int, data []byte) []byte {
	b = binary.AppendUvarint(b, uint64(num)<<3|2)
	b = binary.AppendUvarint(b, uint64(len(data)))
	return append(b, data...)
}

func zigzag(v int64) uint64 { return uint64(v<<1) ^ uint64(v>>63) }

// add stores lines given in tile units as one feature; lines shorter than a unit disappear.
func (l *layer) add(props []prop, lines []line) {
	var geo []byte
	var cx, cy int64
	for _, ln := range lines {
		var pts [][2]int64
		for _, p := range ln {
			q := [2]int64{int64(math.Round(p.x)), int64(math.Round(p.y))}
			if len(pts) == 0 || pts[len(pts)-1] != q {
				pts = append(pts, q)
			}
		}
		if len(pts) < 2 {
			continue
		}
		for i, q := range pts {
			switch i {
			case 0:
				geo = binary.AppendUvarint(geo, 1|1<<3)
			case 1:
				geo = binary.AppendUvarint(geo, 2|uint64(len(pts)-1)<<3)
			}
			geo = binary.AppendUvarint(geo, zigzag(q[0]-cx))
			geo = binary.AppendUvarint(geo, zigzag(q[1]-cy))
			cx, cy = q[0], q[1]
		}
	}
	if len(geo) == 0 {
		return
	}
	var tags []byte
	for _, p := range props {
		k, ok := l.keys[p.key]
		if !ok {
			k = uint64(len(l.keys))
			l.keys[p.key] = k
			l.keyb = field(l.keyb, 3, []byte(p.key))
		}
		v, ok := l.vals[p.val]
		if !ok {
			v = uint64(len(l.vals))
			l.vals[p.val] = v
			var b []byte
			switch t := p.val.(type) {
			case string:
				b = field(nil, 1, []byte(t))
			case int:
				b = binary.AppendUvarint([]byte{6 << 3}, zigzag(int64(t)))
			default:
				panic("unsupported property type")
			}
			l.valb = field(l.valb, 4, b)
		}
		tags = binary.AppendUvarint(binary.AppendUvarint(tags, k), v)
	}
	f := field(nil, 2, tags)
	f = append(f, 3<<3, 2) // type LINESTRING
	f = field(f, 4, geo)
	l.feats = field(l.feats, 2, f)
	l.count++
}

// encode returns the layer as a field of a tile: tiles are joined by putting such pieces one after another.
func (l *layer) encode() []byte {
	if l.count == 0 {
		return nil
	}
	b := []byte{15 << 3, 2}
	b = field(b, 1, []byte(l.name))
	b = append(b, l.feats...)
	b = append(b, l.keyb...)
	b = append(b, l.valb...)
	b = append(b, 5<<3)
	b = binary.AppendUvarint(b, extent)
	return field(nil, 3, b)
}

// clip cuts a line to a rectangle; the result can have several pieces.
func clip(ln line, x0, y0, x1, y1 float64) []line {
	var out []line
	var cur line
	for i := 1; i < len(ln); i++ {
		a, b := ln[i-1], ln[i]
		t0, t1 := 0.0, 1.0
		dx, dy := b.x-a.x, b.y-a.y
		ok := true
		for _, e := range [4][2]float64{{-dx, a.x - x0}, {dx, x1 - a.x}, {-dy, a.y - y0}, {dy, y1 - a.y}} {
			p, q := e[0], e[1]
			switch {
			case p == 0:
				ok = ok && q >= 0
			case p < 0:
				t0 = max(t0, q/p)
			default:
				t1 = min(t1, q/p)
			}
		}
		if !ok || t0 > t1 {
			if len(cur) > 1 {
				out = append(out, cur)
			}
			cur = nil
			continue
		}
		if t0 > 0 || cur == nil {
			if len(cur) > 1 {
				out = append(out, cur)
			}
			// float64() rounds the product first. Without it arm64 and riscv64 do both steps
			// in one, and a point on the edge of the tile comes out next to it.
			cur = line{{a.x + float64(t0*dx), a.y + float64(t0*dy)}}
		}
		if t1 < 1 {
			out = append(out, append(cur, point{a.x + float64(t1*dx), a.y + float64(t1*dy)}))
			cur = nil
		} else {
			cur = append(cur, b)
		}
	}
	if len(cur) > 1 {
		out = append(out, cur)
	}
	return out
}

// simplify leaves out points closer than tol to the rest of the line (Douglas-Peucker). Ends stay.
func simplify(ln line, tol float64) line {
	if len(ln) < 3 {
		return ln
	}
	keep := make([]bool, len(ln))
	keep[0], keep[len(ln)-1] = true, true
	stack := [][2]int{{0, len(ln) - 1}}
	for len(stack) > 0 {
		s := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		a, b := ln[s[0]], ln[s[1]]
		dx, dy := b.x-a.x, b.y-a.y
		d2 := dx*dx + dy*dy
		far, at := tol*tol, -1
		for i := s[0] + 1; i < s[1]; i++ {
			px, py := ln[i].x-a.x, ln[i].y-a.y
			if d2 > 0 {
				t := min(1, max(0, (px*dx+py*dy)/d2))
				px, py = px-t*dx, py-t*dy
			}
			if d := px*px + py*py; d > far {
				far, at = d, i
			}
		}
		if at >= 0 {
			keep[at] = true
			stack = append(stack, [2]int{s[0], at}, [2]int{at, s[1]})
		}
	}
	out := make(line, 0, len(ln))
	for i, k := range keep {
		if k {
			out = append(out, ln[i])
		}
	}
	return out
}

func bounds(ln line) (x0, y0, x1, y1 float64) {
	x0, y0, x1, y1 = math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for _, p := range ln {
		x0, y0, x1, y1 = min(x0, p.x), min(y0, p.y), max(x1, p.x), max(y1, p.y)
	}
	return
}
