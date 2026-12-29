// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/paulmach/orb"
	"github.com/paulmach/orb/encoding/mvt"
	"golang.org/x/sync/errgroup"
)

// Conversion of a PMTiles map made by ivaldi into a Garmin map.
//
// The map is cut into tiles of zoom 10, each is a Garmin map of its own in the same file. A Garmin map has a few
// levels of detail, each takes its data from one zoom of the source. Every level is divided into rectangles.

const (
	blockZoom = 10
	worldZoom = 15 // lines are handled in units of this zoom
	worldSize = float64(extent) * (1 << worldZoom)
)

// garminLevels: source zoom and bits of the coordinates below the most detailed level.
var garminLevels = [][2]int{{14, 23}, {13, 22}, {12, 20}, {10, 18}, {8, 16}}

type quad struct{ z, x, y int }

func (q quad) rect() (x0, y0, x1, y1 float64) {
	s := math.Ldexp(extent, worldZoom-q.z)
	return float64(q.x) * s, float64(q.y) * s, float64(q.x+1) * s, float64(q.y+1) * s
}

func (q quad) parts() [4]quad {
	return [4]quad{{q.z + 1, 2 * q.x, 2 * q.y}, {q.z + 1, 2*q.x + 1, 2 * q.y}, {q.z + 1, 2 * q.x, 2*q.y + 1}, {q.z + 1, 2*q.x + 1, 2*q.y + 1}}
}

// source reads the tiles of a map file.
type source struct {
	read    ranger
	head    header
	entries []entry
}

func openSource(read ranger, size int64) (*source, error) {
	b, err := read(0, headerSize)
	if err != nil {
		return nil, errors.New("not a PMTiles file, version 3")
	}
	h, err := readHeader(b)
	if err != nil {
		return nil, err
	}
	if h.TileType != typeMvt || h.TileComp != compressGzip && h.TileComp != compressNone {
		return nil, errors.New("only maps with vector tiles can be converted")
	}
	s := &source{head: h}
	s.read = func(off, n uint64) ([]byte, error) {
		if off+n < off || off+n > uint64(size) {
			return nil, errors.New("the PMTiles file is damaged or not complete")
		}
		return read(off, n)
	}
	var walk func(off, n uint64, depth int) error
	walk = func(off, n uint64, depth int) error {
		b, err := s.read(off, n)
		if err != nil {
			return err
		}
		es, err := decodeEntries(b, h.Internal)
		if err != nil {
			return err
		}
		for _, e := range es {
			if e.run > 0 {
				s.entries = append(s.entries, e)
			} else if depth > 3 {
				return errors.New("damaged PMTiles directory")
			} else if err := walk(h.LeavesOffset+e.off, uint64(e.length), depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(h.RootOffset, h.RootLength, 0); err != nil {
		return nil, err
	}
	slices.SortFunc(s.entries, func(a, b entry) int { return cmp.Compare(a.id, b.id) })
	return s, nil
}

func (s *source) find(id uint64) (entry, bool) {
	i, ok := slices.BinarySearchFunc(s.entries, id, func(e entry, id uint64) int { return cmp.Compare(e.id, id) })
	if !ok {
		i--
	}
	if i < 0 || id >= s.entries[i].id+uint64(s.entries[i].run) {
		return entry{}, false
	}
	return s.entries[i], true
}

func (s *source) tile(q quad) (mvt.Layers, error) {
	e, ok := s.find(tileID(q.z, q.x, q.y))
	if !ok {
		return nil, nil
	}
	b, err := s.read(s.head.DataOffset+e.off, uint64(e.length))
	if err == nil {
		b, err = unpack(b, s.head.TileComp)
	}
	if err != nil {
		return nil, err
	}
	l, err := mvt.Unmarshal(b)
	if err != nil {
		return nil, fmt.Errorf("tile %d/%d/%d is damaged: %w", q.z, q.x, q.y, err)
	}
	return l, nil
}

// blocks lists the tiles of zoom z that have tiles of the most detailed zoom in them.
func (s *source) blocks(z int) (out []quad) {
	top := int(s.head.MaxZoom)
	seen := map[quad]bool{}
	size := uint64(1) << (2 * (top - z))
	for _, e := range s.entries {
		lo, hi := max(e.id, firstID(top)), min(e.id+uint64(e.run), firstID(top+1))
		for id := lo; id < hi; { // the numbers of the tiles inside a tile follow each other
			_, x, y := tileZXY(id)
			seen[quad{z, x >> (top - z), y >> (top - z)}] = true
			id = firstID(top) + ((id-firstID(top))/size+1)*size
		}
	}
	for q := range seen {
		out = append(out, q)
	}
	slices.SortFunc(out, func(a, b quad) int { return cmp.Or(a.y-b.y, a.x-b.x) })
	return
}

// shape is one object, in units of the world.
type shape struct {
	group, kind int
	label       string
	marks       []int // line types that take turns
	pts         line
}

// half cuts a ring at one side of a rectangle: axis 0 is x, side -1 keeps what is below the limit.
func half(ring line, axis int, limit float64, side float64) line {
	at := func(p point) float64 {
		if axis == 0 {
			return (p.x - limit) * side
		}
		return (p.y - limit) * side
	}
	var out line
	for i, b := range ring {
		a := ring[(i+len(ring)-1)%len(ring)]
		da, db := at(a), at(b)
		if da < 0 != (db < 0) {
			t := da / (da - db)
			c := point{a.x + t*(b.x-a.x), a.y + t*(b.y-a.y)}
			if axis == 0 { // exact, so that neighbours fit together
				c.x = limit
			} else {
				c.y = limit
			}
			out = append(out, c)
		}
		if db >= 0 {
			out = append(out, b)
		}
	}
	return out
}

func clipRing(ring line, x0, y0, x1, y1 float64) line {
	a0, b0, a1, b1 := bounds(ring)
	if a1 <= x0 || a0 >= x1 || b1 <= y0 || b0 >= y1 {
		return nil
	}
	if a0 < x0 {
		ring = half(ring, 0, x0, 1)
	}
	if a1 > x1 {
		ring = half(ring, 0, x1, -1)
	}
	if b0 < y0 {
		ring = half(ring, 1, y0, 1)
	}
	if b1 > y1 {
		ring = half(ring, 1, y1, -1)
	}
	return ring
}

// joinHoles makes one outline of a polygon with holes: each hole is connected by a cut to the outline on its right.
// Garmin areas have no holes. Rings are given without the repeated last point.
func joinHoles(outer line, holes []line) line {
	type hole struct {
		ring line
		at   int
	}
	var hs []hole
	for _, h := range holes {
		if len(h) < 3 {
			continue
		}
		at := 0
		for i, p := range h {
			if p.x > h[at].x {
				at = i
			}
		}
		hs = append(hs, hole{h, at})
	}
	slices.SortStableFunc(hs, func(a, b hole) int { return cmp.Compare(b.ring[b.at].x, a.ring[a.at].x) })
	for _, h := range hs {
		p := h.ring[h.at]
		best, bx := -1, math.Inf(1)
		for i, b := range outer {
			a := outer[(i+len(outer)-1)%len(outer)]
			if a.y <= p.y == (b.y <= p.y) {
				continue
			}
			if x := a.x + (p.y-a.y)/(b.y-a.y)*(b.x-a.x); x >= p.x && x < bx {
				best, bx = i, x
			}
		}
		if best < 0 {
			continue // outside of the outline
		}
		cut := point{bx, p.y}
		ring := make(line, 0, len(outer)+len(h.ring)+3)
		ring = append(append(ring, outer[:best]...), cut)
		ring = append(append(append(ring, h.ring[h.at:]...), h.ring[:h.at]...), p, cut)
		outer = append(ring, outer[best:]...)
	}
	return outer
}

// mergeLines connects lines of the same kind where exactly two ends meet: at the borders of tiles, mostly.
func mergeLines(in []shape, grid float64) []shape {
	type key struct {
		kind  int
		label string
		marks string
		x, y  int64
	}
	end := func(s *shape, p point) key {
		return key{s.kind, s.label, fmt.Sprint(s.marks), int64(math.Round(p.x / grid)), int64(math.Round(p.y / grid))}
	}
	ends := map[key][]int{}
	for i := range in {
		s := &in[i]
		a, b := end(s, s.pts[0]), end(s, s.pts[len(s.pts)-1])
		ends[a] = append(ends[a], i)
		ends[b] = append(ends[b], i)
	}
	used := make([]bool, len(in))
	grow := func(s *shape, pts line) line {
		for {
			k := end(s, pts[len(pts)-1])
			at := ends[k]
			if len(at) != 2 {
				return pts
			}
			next := at[0]
			if used[next] {
				next = at[1]
			}
			if used[next] {
				return pts
			}
			used[next] = true
			add := slices.Clone(in[next].pts)
			if end(s, add[0]) != k {
				slices.Reverse(add)
			}
			pts = append(pts, add[1:]...)
		}
	}
	var out []shape
	for i := range in {
		if used[i] {
			continue
		}
		used[i] = true
		s := in[i]
		pts := grow(&s, slices.Clone(s.pts))
		slices.Reverse(pts)
		pts = grow(&s, pts)
		slices.Reverse(pts)
		s.pts = pts
		out = append(out, s)
	}
	return out
}

// builder makes one Garmin map.
type builder struct {
	src    *source
	zooms  []int // source zoom of each level, the least detailed one first
	tile   *garminTile
	cached quad // the last tile read; neighbouring rectangles often need the same one
	layers mvt.Layers
}

func (b *builder) load(q quad) (mvt.Layers, error) {
	if b.layers == nil || b.cached != q {
		l, err := b.src.tile(q)
		if err != nil {
			return nil, err
		}
		b.cached, b.layers = q, l
	}
	return b.layers, nil
}

// collect returns the objects of a source tile inside a rectangle. level counts from the most detailed one.
func (b *builder) collect(t, area quad, level int, out []shape) ([]shape, error) {
	layers, err := b.load(t)
	if err != nil {
		return nil, err
	}
	x0, y0, x1, y1 := t.rect()
	if area.z > t.z {
		x0, y0, x1, y1 = area.rect()
	}
	ox, oy, _, _ := t.rect()
	add := func(s shape) {
		if s.label != "" {
			s.label, _ = b.tile.page.encode(s.label)
		}
		out = append(out, s)
	}
	paper := false
	for _, l := range layers {
		paper = true
		scale := math.Ldexp(extent/float64(max(1, l.Extent)), worldZoom-t.z)
		convert := func(in []orb.Point) line {
			ln := make(line, len(in))
			for i, p := range in {
				ln[i] = point{ox + p[0]*scale, oy + p[1]*scale}
			}
			return ln
		}
		lines := func(f orb.Geometry) (out []line) {
			switch g := f.(type) {
			case orb.LineString:
				out = clip(convert(g), x0, y0, x1, y1)
			case orb.MultiLineString:
				for _, p := range g {
					out = append(out, clip(convert(p), x0, y0, x1, y1)...)
				}
			}
			return
		}
		ring := func(r orb.Ring) line {
			if len(r) > 1 && r[0] == r[len(r)-1] {
				r = r[:len(r)-1]
			}
			return convert(r)
		}
		for i := 0; i < len(l.Features); i++ {
			f := l.Features[i]
			if l.Name == "hiking" {
				// the marks of one way follow each other and have the same line
				marks := []int{markLine(propText(f.Properties["color"]))}
				for n := whole(f.Properties["n"]); len(marks) < n && i+1 < len(l.Features); i++ {
					next := l.Features[i+1]
					if whole(next.Properties["i"]) != len(marks) || !orb.Equal(next.Geometry, f.Geometry) {
						break
					}
					marks = append(marks, markLine(propText(next.Properties["color"])))
				}
				slices.Sort(marks)
				marks = slices.Compact(marks)
				if level > 2 {
					for i := range marks {
						marks[i] += farMark
					}
				}
				kind := marks[0]
				if level <= 2 && len(marks) == 2 && pairLine(marks[0], marks[1]) > 0 {
					kind = pairLine(marks[0], marks[1])
					marks = nil
				} else if len(marks) == 1 {
					marks = nil
				}
				for _, ln := range lines(f.Geometry) {
					add(shape{group: groupLines, kind: kind, marks: marks, pts: ln})
				}
				continue
			}
			var points []orb.Point
			var polygons []orb.Polygon
			switch g := f.Geometry.(type) {
			case orb.Point:
				points = []orb.Point{g}
			case orb.MultiPoint:
				points = g
			case orb.LineString, orb.MultiLineString:
				if kind, label := lineKind(l.Name, f.Properties, level); kind > 0 {
					for _, ln := range lines(g) {
						add(shape{group: groupLines, kind: kind, label: label, pts: ln})
					}
				}
			case orb.Polygon:
				polygons = []orb.Polygon{g}
			case orb.MultiPolygon:
				polygons = g
			}
			if points != nil {
				if kind, label := pointKind(l.Name, f.Properties, level); kind > 0 {
					for _, p := range convert(points) {
						if p.x >= x0 && p.x < x1 && p.y >= y0 && p.y < y1 {
							add(shape{group: groupPoints, kind: kind, label: label, pts: line{p}})
						}
					}
				}
			}
			if polygons != nil {
				kind, label := areaKind(l.Name, f.Properties, level)
				if kind == 0 {
					continue
				}
				for _, p := range polygons {
					if len(p) == 0 {
						continue
					}
					var holes []line
					for _, h := range p[1:] {
						r := ring(h)
						if a0, b0, a1, b1 := bounds(r); a1 > x0 && a0 < x1 && b1 > y0 && b0 < y1 {
							holes = append(holes, r)
						}
					}
					if r := clipRing(joinHoles(ring(p[0]), holes), x0, y0, x1, y1); len(r) > 2 {
						add(shape{group: groupAreas, kind: kind, label: label, pts: r})
					}
				}
			}
		}
	}
	if paper {
		add(shape{group: groupAreas, kind: areaPaper, pts: line{{x0, y0}, {x1, y0}, {x1, y1}, {x0, y1}}})
	}
	return out, nil
}

func ringArea(r [][2]int) (a int) {
	for i, p := range r {
		q := r[(i+len(r)-1)%len(r)]
		a += q[0]*p[1] - p[0]*q[1]
	}
	return max(a, -a) / 2
}

func rounded(ln line) (out [][2]int) {
	for _, p := range ln {
		q := [2]int{int(math.Round(p.x)), int(math.Round(p.y))}
		if len(out) == 0 || out[len(out)-1] != q {
			out = append(out, q)
		}
	}
	return
}

// divide makes the subdivisions for a rectangle at one level, the first level is 0 here.
func (b *builder) divide(level int, area quad) ([]*subdivision, error) {
	zoom := b.zooms[level]
	detail := len(b.zooms) - 1 - level
	if area.z >= zoom-1 {
		s, err := b.fill(level, area)
		if err != nil {
			return nil, err
		}
		if !s.full() {
			if detail > 0 {
				if s.children, err = b.divide(level+1, area); err != nil {
					return nil, err
				}
			}
			return []*subdivision{s}, nil
		}
		if area.z >= worldZoom+6 {
			return nil, errors.New("too many objects at one place for a Garmin map")
		}
	}
	var out []*subdivision
	for _, p := range area.parts() {
		s, err := b.divide(level, p)
		if err != nil {
			return nil, err
		}
		out = append(out, s...)
	}
	return out, nil
}

func (b *builder) empty(bits int, area quad) *subdivision {
	x0, y0, x1, y1 := area.rect()
	a, c := worldToUnits(point{x0 / worldSize, y1 / worldSize}), worldToUnits(point{x1 / worldSize, y0 / worldSize})
	unit := float64(int(1) << (24 - bits))
	mid := func(v, w float64) int { return int(math.Round((v+w)/2/unit) * unit) }
	s := &subdivision{x: mid(a.x, c.x), y: mid(a.y, c.y)}
	reach := func(mid int, v, w float64) int {
		return min(0x7fff, int(math.Ceil(max(math.Abs(v-float64(mid)), math.Abs(w-float64(mid)))/unit)))
	}
	s.w, s.h = reach(s.x, a.x, c.x), reach(s.y, a.y, c.y)
	return s
}

func (b *builder) fill(level int, area quad) (*subdivision, error) {
	zoom := b.zooms[level]
	detail := len(b.zooms) - 1 - level
	bits := b.tile.bits[level+1]
	s := b.empty(bits, area)
	var shapes []shape
	var err error
	if area.z >= zoom {
		d := area.z - zoom
		shapes, err = b.collect(quad{zoom, area.x >> d, area.y >> d}, area, detail, nil)
	} else {
		n := 1 << (zoom - area.z)
		for i := range n * n {
			if shapes, err = b.collect(quad{zoom, area.x*n + i%n, area.y*n + i/n}, area, detail, shapes); err != nil {
				break
			}
		}
	}
	if err != nil {
		return nil, err
	}
	unit := float64(int(1) << (24 - bits))
	local := func(ln line) line {
		out := make(line, len(ln))
		for i, p := range ln {
			q := worldToUnits(point{p.x / worldSize, p.y / worldSize})
			out[i] = point{(q.x - float64(s.x)) / unit, (q.y - float64(s.y)) / unit}
		}
		return out
	}
	used := func(group, kind int) {
		k := b.tile.kinds[group]
		if l, ok := k[kind]; !ok || l < detail {
			k[kind] = detail
		}
	}
	tolerance, smallest := 0.7, 3
	if detail == 0 {
		tolerance, smallest = 0.4, 1
	}
	var lines []shape
	for _, o := range shapes {
		switch o.group {
		case groupPoints:
			p := local(o.pts)[0]
			s.addPoint(o.kind, b.tile.labels.add(o.label), int(math.Round(p.x)), int(math.Round(p.y)))
			used(groupPoints, o.kind)
		case groupLines:
			lines = append(lines, o)
		case groupAreas:
			ring := local(o.pts)
			closed := simplify(append(ring, ring[0]), tolerance)
			var put func(r line, depth int)
			put = func(r line, depth int) {
				pts := rounded(r)
				if n := len(pts); n > 1 && pts[0] == pts[n-1] {
					pts = pts[:n-1]
				}
				if len(pts) < 3 || ringArea(pts) < smallest {
					return
				}
				if len(pts) <= maxPoints || depth > 20 {
					if len(pts) > maxPoints {
						return
					}
					s.addShape(groupAreas, o.kind, b.tile.labels.add(o.label), pts)
					used(groupAreas, o.kind)
					return
				}
				x0, y0, x1, y1 := bounds(r)
				axis, limit := 0, math.Round((x0+x1)/2)
				if y1-y0 > x1-x0 {
					axis, limit = 1, math.Round((y0+y1)/2)
				}
				put(half(r, axis, limit, -1), depth+1)
				put(half(r, axis, limit, 1), depth+1)
			}
			put(closed[:len(closed)-1], 0)
		}
	}
	if detail > 1 {
		lines = thinOut(lines)
	}
	for _, o := range mergeLines(lines, unit*4) { // the world has 8 units per map unit
		pts := simplify(local(o.pts), tolerance)
		pieces := []shape{{kind: o.kind, pts: pts}}
		if o.marks != nil {
			pieces = takeTurns(pts, o.marks, 20)
		}
		label := b.tile.labels.add(o.label)
		for _, piece := range pieces {
			r := rounded(piece.pts)
			for len(r) > 1 {
				n := min(len(r), maxPoints)
				s.addShape(groupLines, piece.kind, label, r[:n])
				used(groupLines, piece.kind)
				r = r[n-1:]
			}
		}
	}
	return s, nil
}

// thinOut leaves out paths and service roads where they are so dense that an overview would show one dark area:
// in cemeteries, parks and on parking places. Hiking marks are lines of their own and stay.
func thinOut(in []shape) []shape {
	const cell = extent / 4 // in units of worldZoom: about 200 m in Central Europe
	const limit = 4 * cell  // length of the lines in a cell
	small := func(s shape) bool { return s.kind == linePath || s.kind == lineService }
	walk := func(pts line, visit func(c [2]int, length float64)) {
		for i := 1; i < len(pts); i++ {
			a, b := pts[i-1], pts[i]
			length := math.Hypot(b.x-a.x, b.y-a.y)
			n := max(1, int(math.Ceil(4*length/cell)))
			for k := range n {
				f := (float64(k) + 0.5) / float64(n)
				visit([2]int{int(math.Floor((a.x + f*(b.x-a.x)) / cell)), int(math.Floor((a.y + f*(b.y-a.y)) / cell))}, length/float64(n))
			}
		}
	}
	total := map[[2]int]float64{}
	for _, s := range in {
		if small(s) {
			walk(s.pts, func(c [2]int, length float64) { total[c] += length })
		}
	}
	var out []shape
	for _, s := range in {
		if small(s) {
			var all, dense float64
			walk(s.pts, func(c [2]int, length float64) {
				all += length
				if total[c] > limit {
					dense += length
				}
			})
			if dense > all/2 {
				continue
			}
		}
		out = append(out, s)
	}
	return out
}

// takeTurns cuts a line into pieces of the given length whose types take turns.
func takeTurns(pts line, kinds []int, length float64) (out []shape) {
	cur, left, k := line{pts[0]}, length, 0
	for i := 1; i < len(pts); i++ {
		a, b := pts[i-1], pts[i]
		d := math.Hypot(b.x-a.x, b.y-a.y)
		for d > left {
			t := left / d
			a = point{a.x + t*(b.x-a.x), a.y + t*(b.y-a.y)}
			out = append(out, shape{kind: kinds[k%len(kinds)], pts: append(cur, a)})
			cur, d, left = line{a}, d-left, length
			k++
		}
		left -= d
		cur = append(cur, b)
	}
	return append(out, shape{kind: kinds[k%len(kinds)], pts: cur})
}

func (s *source) garminTile(q quad, id int, page *codepage, credit string) (*garminTile, error) {
	b := &builder{src: s, zooms: []int{int(s.head.MaxZoom)}}
	bits := []int{24}
	for _, l := range garminLevels {
		if l[0] < b.zooms[len(b.zooms)-1] && l[0] >= int(s.head.MinZoom) {
			b.zooms, bits = append(b.zooms, l[0]), append(bits, l[1])
		}
	}
	bits = append(bits, bits[len(bits)-1]-1) // an empty level at the top
	slices.Reverse(b.zooms)
	slices.Reverse(bits)
	x0, y0, x1, y1 := q.rect()
	sw, ne := worldToUnits(point{x0 / worldSize, y1 / worldSize}), worldToUnits(point{x1 / worldSize, y0 / worldSize})
	t := &garminTile{id: id, bits: bits, labels: newLabels(), page: page, credit: credit,
		north: int(math.Ceil(ne.y)), east: int(math.Ceil(ne.x)), south: int(math.Floor(sw.y)), west: int(math.Floor(sw.x))}
	for i := range t.kinds {
		t.kinds[i] = map[int]int{}
	}
	b.tile = t
	t.top = b.empty(bits[0], q)
	var err error
	t.top.children, err = b.divide(0, q)
	return t, err
}

// choosePage finds the code page that can write most of the names.
func (s *source) choosePage(ctx context.Context) (*codepage, error) {
	lost := make([]int, len(codepages))
	n := 0
	for _, q := range s.blocks(blockZoom) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		layers, err := s.tile(q)
		if err != nil {
			return nil, err
		}
		for _, l := range layers {
			if l.Name != "places" {
				continue
			}
			for _, f := range l.Features {
				n++
				for i, p := range codepages {
					_, k := p.encode(propText(f.Properties["name"]))
					lost[i] += k
				}
			}
		}
	}
	best := 0
	for i := range lost {
		if lost[i] < lost[best] {
			best = i
		}
	}
	return codepages[best], nil
}

type garminOptions struct {
	in, out, name string
	style         string
	page          int // 0: choose
	jobs          int
	force         bool
}

func convertGarmin(ctx context.Context, o garminOptions) (err error) {
	if err := checkStyle(o.style); err != nil {
		return err
	}
	if _, err := os.Stat(o.out); err == nil && !o.force {
		return fmt.Errorf("%s exists; use --force to replace it", o.out)
	}
	in, err := os.Open(o.in)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	src, err := openSource(func(off, n uint64) ([]byte, error) {
		b := make([]byte, n)
		_, err := in.ReadAt(b, int64(off))
		return b, err
	}, st.Size())
	if err != nil {
		return fmt.Errorf("%s: %w", o.in, err)
	}
	if z := int(src.head.MaxZoom); z < blockZoom+1 || z > worldZoom {
		return fmt.Errorf("%s: a map with a most detailed zoom of %d to %d is needed, this one has %d", o.in, blockZoom+1, worldZoom, z)
	}
	var page *codepage
	if o.page == 0 {
		if page, err = src.choosePage(ctx); err != nil {
			return err
		}
	} else if i := slices.IndexFunc(codepages, func(p *codepage) bool { return p.number == o.page }); i >= 0 {
		page = codepages[i]
	} else {
		return errors.New("--code-page must be 1250, 1251, 1252, 1253, 1254 or 1257")
	}
	// The same name gives the same numbers, so that a new version replaces the old one on the device.
	h := fnv.New32a()
	h.Write([]byte(o.name))
	family := 1000 + int(h.Sum32()%9000)
	title, _ := page.encode(o.name)
	credit := "Map data (c) OpenStreetMap contributors, ODbL. Made with ivaldimaps."
	if meta, err := readMeta(src.head, src.read); err != nil {
		return fmt.Errorf("%s: %w", o.in, err)
	} else if strings.Contains(propText(meta["attribution"]), "Mapterhorn") {
		credit += " Contour lines (c) Mapterhorn."
	}
	now := time.Now()
	blocks := src.blocks(blockZoom)
	say("Garmin: %d map tiles, code page %d, family %d", len(blocks), page.number, family)

	if err := os.MkdirAll(filepath.Dir(o.out), 0o755); err != nil {
		return err
	}
	tmp, err := os.Create(o.out + ".tiles")
	if err != nil {
		return err
	}
	defer func() { tmp.Close(); os.Remove(tmp.Name()) }()
	img := &imgFile{tmp: tmp}
	var ids []int
	var mu sync.Mutex
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(o.jobs)
	done := map[int][]*garminTile{} // finished tiles that wait for their turn, so that the file is always the same
	turn := 0
	var work func(q quad) ([]*garminTile, error)
	work = func(q quad) ([]*garminTile, error) {
		if gctx.Err() != nil {
			return nil, gctx.Err()
		}
		t, err := src.garminTile(q, 0, page, credit)
		if err != nil {
			return nil, err
		}
		_, err = t.encode(now)
		if !errors.Is(err, errTooLarge) {
			return []*garminTile{t}, err
		}
		if q.z >= blockZoom+4 {
			return nil, err
		}
		var out []*garminTile
		for _, p := range q.parts() {
			ts, err := work(p)
			if err != nil {
				return nil, err
			}
			out = append(out, ts...)
		}
		return out, nil
	}
	for i, q := range blocks {
		g.Go(func() error {
			ts, err := work(q)
			if err != nil {
				return err
			}
			mu.Lock()
			defer mu.Unlock()
			for done[i] = ts; done[turn] != nil; turn++ {
				for _, t := range done[turn] {
					t.id = family*10000 + len(ids)
					ids = append(ids, t.id)
					files, err := t.encode(now)
					if err != nil {
						return err
					}
					for _, f := range files {
						if err := img.add(f); err != nil {
							return err
						}
					}
				}
				delete(done, turn)
			}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return err
	}
	if len(ids) > 10000 {
		return errors.New("too many map tiles for one Garmin file; choose a smaller area")
	}
	if len(ids) == 0 {
		return errors.New("the map is empty")
	}
	look := subfile{fmt.Sprintf("%08d", family), "TYP", typFile(family, o.style, page, now)}
	for _, f := range []subfile{{"MAKEGMAP", "MPS", mpsFile(family, title, ids)}, look} {
		if err := img.add(f); err != nil {
			return err
		}
	}
	part := o.out + ".part"
	f, err := os.Create(part)
	if err != nil {
		return err
	}
	defer func() { f.Close(); os.Remove(part) }()
	n, err := img.write(f, title, now)
	if err == nil {
		err = f.Sync()
	}
	if err == nil {
		err = f.Close()
	}
	if err != nil {
		return err
	}
	if err := os.Rename(part, o.out); err != nil {
		return err
	}
	say("done: %s, %s", o.out, size(n))
	if n > 1<<31-1 {
		say("note: older devices such as the Oregon series may not read files over 2 GB")
	}
	return nil
}
