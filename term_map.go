// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"cmp"
	"math"
	"slices"
	"strings"

	"github.com/paulmach/orb"
)

// The map made of characters. A character cell has one colour for its background, which shows the areas, and one for
// the lines, which are made of small dots or blocks. Names are written over them.

const (
	dotsWide, dotsHigh = 2, 4 // dots of a cell; lengths are always given in them
	closest            = 19   // most detailed zoom of the view
)

type theme struct {
	paper, empty uint32
	areas        map[int]uint32 // by the kind in areaLooks; others are not drawn
	near         []near
	lines        map[string]uint32
	marks        map[string]uint32

	town, village, summit, water, street, height, poi uint32
	bar, barText, box, boxText, strong, mild          uint32
}

// near are the colours for terminals with 256 colours: a mix of two areas becomes one of them.
type near struct {
	color uint32
	index uint8
}

const (
	artWater    = 0x3c
	artBuilding = 0x13
	artForest   = 0x50
)

var darkTheme = theme{
	paper: 0x14181c, empty: 0x08090a,
	areas: map[int]uint32{0x03: 0x2c2a2c, 0x0c: 0x302a36, 0x04: 0x38211f, 0x0a: 0x34301f, 0x07: 0x26262e, 0x17: 0x1e2a18, 0x4f: 0x1f2c14, 0x4e: 0x24301a,
		artForest: 0x16301c, 0x51: 0x1a3230, 0x53: 0x332e20, 0x4d: 0x2c3c46, 0x1a: 0x203020, 0x19: 0x1c3a30, 0x05: 0x302e30, artWater: 0x17466e, artBuilding: 0x54483e},
	near: []near{{0x08090a, 232}, {0x14181c, 234}, {0x2c2a2c, 236}, {0x302a36, 236}, {0x1e2a18, 235}, {0x16301c, 22}, {0x17466e, 24}, {0x54483e, 239}, {0x332e20, 236}},
	lines: map[string]uint32{"stream": 0x3c7cb4, "river": 0x50a0e0, "contour": 0x4a3e2c, "contour-main": 0x6a5636, "cliff": 0x807870, "aeroway": 0x9090a8,
		"service": 0x707070, "track": 0xa88048, "path": 0xc09858, "cycleway": 0x9878d8, "steps": 0xd06848, "rail": 0x9090a0, "street": 0xb8b8b8,
		"major": 0xffd060, "highway": 0xffa040, "ferry": 0x5088c0, "county": 0x704868, "region": 0x905088, "country": 0xd068c0},
	marks: map[string]uint32{"red": 0xff3c3c, "blue": 0x5088ff, "green": 0x28c850, "yellow": 0xffd800, "black": 0x989898, "orange": 0xff9028, "brown": 0xb87840, "white": 0xffffff, "": 0xc858e8},
	town:  0xffffff, village: 0xe0e0e0, summit: 0xe8b480, water: 0x80c0f0, street: 0xc8c8c0, height: 0xa08050, poi: 0xd090e0,
	bar: 0x30363c, barText: 0xe8e8e8, box: 0x20252a, boxText: 0xe0e0e0, strong: 0xffffff, mild: 0x98a0a8,
}

var lightTheme = theme{
	paper: 0xfcfaf4, empty: 0xd0d2d6,
	areas: map[int]uint32{0x03: 0xe6e0d8, 0x0c: 0xdcd4e0, 0x04: 0xecd0c8, 0x0a: 0xeee2c4, 0x07: 0xdedee6, 0x17: 0xe0f0cc, 0x4f: 0xd4e6b8, 0x4e: 0xd4e8b4,
		artForest: 0xbce0aa, 0x51: 0xc4e0d8, 0x53: 0xece2c4, 0x4d: 0xe0f2fc, 0x1a: 0xc4d8bc, 0x19: 0xbce4cc, 0x05: 0xe8e4e8, artWater: 0x94c8f0, artBuilding: 0xc4b09c},
	near: []near{{0xd0d2d6, 252}, {0xfcfaf4, 231}, {0xe6e0d8, 254}, {0xdcd4e0, 253}, {0xe0f0cc, 194}, {0xbce0aa, 151}, {0x94c8f0, 117}, {0xc4b09c, 180}, {0xece2c4, 230}},
	lines: map[string]uint32{"stream": 0x3c88cc, "river": 0x2070c0, "contour": 0xd8bc98, "contour-main": 0xc09868, "cliff": 0x706860, "aeroway": 0x9090a8,
		"service": 0xa8a49c, "track": 0x8a6030, "path": 0x6a4420, "cycleway": 0x7048b0, "steps": 0xb03820, "rail": 0x404048, "street": 0x807c74,
		"major": 0xb88000, "highway": 0xd06000, "ferry": 0x3870b0, "county": 0xc8a0c4, "region": 0xb070a8, "country": 0xa04890},
	marks: map[string]uint32{"red": colorRed, "blue": colorBlue, "green": colorGreen, "yellow": 0xe0a000, "black": 0x101010, "orange": 0xf07800, "brown": 0x8a4b14, "white": 0xffffff, "": colorOther},
	town:  0x000000, village: 0x202020, summit: 0x6a3a10, water: 0x104c90, street: 0x404040, height: 0x805020, poi: 0x702090,
	bar: 0x30363c, barText: 0xf0f0f0, box: 0xf4f4f0, boxText: 0x202020, strong: 0x000000, mild: 0x606468,
}

// termPens in the order of importance: where lines meet in one cell, it gets the colour of the last one.
var termPens = []struct {
	name  string
	from  int
	width stops // in dots
}{
	{"contour", 15, stops{0, 1}},
	{"contour-main", 12, stops{0, 1}},
	{"county", 9, stops{0, 1}},
	{"cliff", 14, stops{0, 1}},
	{"stream", 12, stops{0, 1}},
	{"service", 16, stops{0, 1}},
	{"ferry", 8, stops{0, 1}},
	{"aeroway", 11, stops{0, 1, 14, 2}},
	{"cycleway", 13, stops{0, 1}},
	{"steps", 14, stops{0, 1}},
	{"track", 12, stops{0, 1}},
	{"path", 13, stops{0, 1}},
	{"river", 7, stops{0, 1, 13, 1, 15, 2}},
	{"region", 0, stops{0, 1}},
	{"street", 12, stops{0, 1, 16, 1, 17, 2}},
	{"rail", 9, stops{0, 1}},
	{"country", 0, stops{0, 1, 9, 2}},
	{"major", 8, stops{0, 1, 13, 1, 14, 2, 17, 3}},
	{"highway", 6, stops{0, 1, 10, 1, 11, 2, 16, 3}},
}

const markPrio = 200

// contourPrio: lines up to this one give way to all others in their cell.
const contourPrio = 2

var penPrio = func() map[string]int {
	m := map[string]int{}
	for i, p := range termPens {
		m[p.name] = i + 1
	}
	return m
}()

// The parts of the map that can be switched off.
var termLayers = []string{"hiking routes", "contour lines", "paths and tracks", "buildings", "areas", "names", "huts, stations and others"}

const (
	showHiking = iota
	showContours
	showPaths
	showBuildings
	showAreas
	showNames
	showPois
)

// art is a tile prepared for drawing, in units of worldZoom.
type art struct {
	areas  []artShape
	lines  []artShape
	points []artShape
}

type artShape struct {
	layer string
	props map[string]any
	kind  int    // of an area
	pen   string // of a line, "" for a mark
	lines []line // rings with holes the other way round, or parts of a line, or one point
	box   [4]float64
}

func boxOf(lines []line) (b [4]float64) {
	b = [4]float64{math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)}
	for _, ln := range lines {
		x0, y0, x1, y1 := bounds(ln)
		b = [4]float64{min(b[0], x0), min(b[1], y0), max(b[2], x1), max(b[3], y1)}
	}
	return
}

func (s *source) art(q quad) (*art, error) {
	layers, err := s.tile(q)
	if err != nil {
		return nil, err
	}
	a := &art{}
	ox, oy, ex, ey := q.rect()
	for _, l := range layers {
		unit := math.Ldexp(extent/float64(max(1, l.Extent)), worldZoom-q.z)
		convert := func(in []orb.Point) line {
			ln := make(line, len(in))
			for i, p := range in {
				ln[i] = point{ox + p[0]*unit, oy + p[1]*unit}
			}
			return ln
		}
		for _, f := range l.Features {
			s := artShape{layer: l.Name, props: f.Properties}
			var polygons []orb.Polygon
			var points []orb.Point
			switch g := f.Geometry.(type) {
			case orb.LineString:
				s.lines = []line{convert(g)}
			case orb.MultiLineString:
				for _, p := range g {
					s.lines = append(s.lines, convert(p))
				}
			case orb.Polygon:
				polygons = []orb.Polygon{g}
			case orb.MultiPolygon:
				polygons = g
			case orb.Point:
				points = []orb.Point{g}
			case orb.MultiPoint:
				points = g
			}
			switch {
			case len(points) > 0:
				for _, p := range convert(points) {
					if p.x >= ox && p.x < ex && p.y >= oy && p.y < ey { // otherwise it belongs to the neighbour
						s.lines = []line{{p}}
						s.box = boxOf(s.lines)
						a.points = append(a.points, s)
					}
				}
				continue
			case len(polygons) > 0:
				switch l.Name {
				case "earth":
					s.kind = areaPaper
				case "water":
					s.kind = artWater
				case "buildings":
					s.kind = artBuilding
				case "landuse", "landcover":
					s.kind = areaKinds[propText(f.Properties["kind"])]
					if l.Name == "landcover" && q.z >= 9 {
						s.kind = 0
					}
				}
				if s.kind == 0 {
					continue
				}
				for _, p := range polygons {
					for i, r := range p {
						ln := convert(r)
						if len(ln) < 3 {
							continue
						}
						if (area(ln) < 0) != (i > 0) {
							slices.Reverse(ln)
						}
						s.lines = append(s.lines, ln)
					}
				}
				s.box = boxOf(s.lines)
				a.areas = append(a.areas, s)
			case len(s.lines) > 0:
				if l.Name != "hiking" {
					if s.pen = penOf(l.Name, f.Properties); penPrio[s.pen] == 0 {
						continue
					}
				}
				s.box = boxOf(s.lines)
				a.lines = append(a.lines, s)
			}
		}
	}
	return a, nil
}

// termView is the part of the map that is shown.
type termView struct {
	src   *source
	at    point // the middle, in units of worldZoom
	z     int
	off   [7]bool // parts that are switched off
	theme *theme
	ink   int // in inks

	tiles map[quad]*art
	used  []quad // the tiles in the order of their last use
}

// scale is the number of dots for a unit.
func (v *termView) scale() float64 { return pictureSize * math.Ldexp(1, v.z) / worldSize }

const keptTiles = 96

func (v *termView) tile(q quad) (*art, error) {
	a, ok := v.tiles[q]
	if !ok {
		var err error
		if a, err = v.src.art(q); err != nil {
			return nil, err
		}
		if v.tiles == nil {
			v.tiles = map[quad]*art{}
		}
		v.tiles[q] = a
	} else if i := slices.Index(v.used, q); i >= 0 {
		v.used = slices.Delete(v.used, i, i+1)
	}
	v.used = append(v.used, q)
	return a, nil
}

// visible loads the tiles of a screen with so many cells.
func (v *termView) visible(cols, rows int) (out []*art, err error) {
	z := min(max(v.z, int(v.src.head.MinZoom)), int(v.src.head.MaxZoom))
	if v.z < z { // far away from a map without overviews
		if k := 1 << (z - v.z); k > 4 {
			return nil, nil
		}
	}
	w, h := float64(cols*dotsWide+dotsWide)/2/v.scale(), float64(rows*dotsHigh+dotsHigh)/2/v.scale()
	size, n := math.Ldexp(extent, worldZoom-z), 1<<z
	count := 0
	for y := max(0, int((v.at.y-h)/size)); y <= min(n-1, int((v.at.y+h)/size)); y++ {
		for x := max(0, int((v.at.x-w)/size)); x <= min(n-1, int((v.at.x+w)/size)); x++ {
			a, err := v.tile(quad{z, x, y})
			if err != nil {
				return nil, err
			}
			out = append(out, a)
			count++
		}
	}
	for len(v.used) > max(keptTiles, 2*count) {
		delete(v.tiles, v.used[0])
		v.used = v.used[1:]
	}
	return out, nil
}

// shows tells if an object is drawn at the present zoom.
func (v *termView) shows(s *artShape) bool {
	switch {
	case s.layer == "hiking":
		return !v.off[showHiking]
	case s.kind == areaPaper:
		return true
	case s.kind == artBuilding:
		return !v.off[showBuildings] && v.z >= 16
	case s.kind == artWater:
		return true
	case s.kind != 0:
		return !v.off[showAreas] && v.theme.areas[s.kind] != 0
	case s.pen != "":
		if p := penPrio[s.pen]; v.z < termPens[p-1].from {
			return false
		}
		switch s.pen {
		case "contour", "contour-main":
			return !v.off[showContours]
		case "path", "track", "steps", "cycleway":
			detail := propText(s.props["kind_detail"])
			return !v.off[showPaths] && (v.z >= 17 || detail != "sidewalk" && detail != "crossing") && (v.z >= 16 || !isFootway(detail))
		}
		return true
	case s.layer == "places":
		return !v.off[showNames]
	case s.layer == "pois" && isSummit(s.props):
		return !v.off[showNames] && v.z >= 11
	case s.layer == "pois":
		_, _, ok := poiLook(propText(s.props["kind"]), v.z-1)
		return ok && !v.off[showPois]
	case s.layer == "water":
		return !v.off[showNames] && v.z >= 12
	}
	return false
}

// cell is one character on the screen. r is 0 for the second half of a wide one.
type cell struct {
	r      rune
	fg, bg uint32
	bold   bool
	line   bool // a part of a line, no text
}

type board struct {
	w, h  int // in dots
	prio  []uint8
	color []uint32
}

func (b *board) dot(x, y, prio int, color uint32) {
	if x >= 0 && y >= 0 && x < b.w && y < b.h && prio >= int(b.prio[y*b.w+x]) {
		b.prio[y*b.w+x], b.color[y*b.w+x] = uint8(prio), color
	}
}

// line sets the dots along a line. width is 1 to 3 dots.
func (b *board) line(ln line, width, prio int, color uint32) {
	for i := 1; i < len(ln); i++ {
		p, q := ln[i-1], ln[i]
		dx, dy := q.x-p.x, q.y-p.y
		n := int(math.Ceil(max(math.Abs(dx), math.Abs(dy), 1)))
		flat := math.Abs(dx) >= math.Abs(dy)
		for k := 0; k <= n; k++ {
			t := float64(k) / float64(n)
			x, y := int(math.Floor(p.x+dx*t)), int(math.Floor(p.y+dy*t))
			for o := -(width - 1) / 2; o <= width/2; o++ {
				if flat {
					b.dot(x, y+o, prio, color)
				} else {
					b.dot(x+o, y, prio, color)
				}
			}
		}
	}
}

// turns returns the parts of a line that belong to colour i of n, so that routes on the same way take turns.
func turns(ln line, i, n int, length float64) []line {
	if n < 2 {
		return []line{ln}
	}
	var out []line
	var cur line
	at, left := 0, length // the colour of the present piece, and its rest
	for k := 1; k < len(ln); k++ {
		p, q := ln[k-1], ln[k]
		d := math.Hypot(q.x-p.x, q.y-p.y)
		for done := 0.0; done < d; {
			step := min(left, d-done)
			if at == i {
				a := point{p.x + (q.x-p.x)*done/d, p.y + (q.y-p.y)*done/d}
				if len(cur) == 0 {
					cur = line{a}
				}
				cur = append(cur, point{p.x + (q.x-p.x)*(done+step)/d, p.y + (q.y-p.y)*(done+step)/d})
			}
			done += step
			if left -= step; left <= 0 {
				if len(cur) > 0 {
					out, cur = append(out, cur), nil
				}
				at, left = (at+1)%n, length
			}
		}
	}
	if len(cur) > 0 {
		out = append(out, cur)
	}
	return out
}

// ink is a way to draw lines.
type ink struct {
	name string
	high int // rows in a cell
	char func(set uint8) rune
}

// inks are the ways to draw lines. Dots are the finest, but in some fonts the letters for the blind show the places
// without a dot, too, and then all look the same. Many terminals draw the blocks themselves, whatever the font is.
var inks = []ink{
	{"dots", 4, func(set uint8) (r rune) {
		for i, v := range [8]rune{0x01, 0x08, 0x02, 0x10, 0x04, 0x20, 0x40, 0x80} {
			if set>>i&1 == 1 {
				r |= v
			}
		}
		return 0x2800 + r
	}},
	{"blocks", 3, func(set uint8) rune {
		switch set { // these four are older than the others
		case 0x3f:
			return '█'
		case 0x15:
			return '▌'
		case 0x2a:
			return '▐'
		}
		r := 0x1fb00 + rune(set) - 1
		if set > 0x15 {
			r--
		}
		if set > 0x2a {
			r--
		}
		return r
	}},
	{"coarse", 2, func(set uint8) rune { return []rune(" ▘▝▀▖▌▞▛▗▚▐▜▄▙▟█")[set&15] }},
}

type termName struct {
	text  string
	x, y  int // the cell of the middle, or of the symbol
	sign  rune
	color uint32
	bold  bool
	rank  float64
}

// draw makes the picture of the map.
func (v *termView) draw(cols, rows int) ([]cell, error) {
	tiles, err := v.visible(cols, rows)
	if err != nil {
		return nil, err
	}
	scale, w, h := v.scale(), cols*dotsWide, rows*dotsHigh
	// the place in the middle is in the middle of its cell
	left, top := v.at.x-float64(cols/2*dotsWide+dotsWide/2)/scale, v.at.y-float64(rows/2*dotsHigh+dotsHigh/2)/scale
	right, bottom := left+float64(w)/scale, top+float64(h)/scale
	seen := func(s *artShape) bool {
		return s.box[2] >= left && s.box[0] <= right && s.box[3] >= top && s.box[1] <= bottom && v.shows(s)
	}

	back := newCanvas(cols, rows)
	back.clear(v.theme.empty)
	fill := func(kind int, color uint32) {
		for _, t := range tiles {
			for i := range t.areas {
				if s := &t.areas[i]; s.kind == kind && seen(s) {
					for _, r := range s.lines {
						ln := make(line, len(r))
						for k, p := range r {
							ln[k] = point{(p.x - left) * scale / dotsWide, (p.y - top) * scale / dotsHigh}
						}
						back.polygon(ln...)
					}
				}
			}
		}
		back.paint(color, 1)
	}
	fill(areaPaper, v.theme.paper)
	for _, a := range areaLooks {
		if c := v.theme.areas[a.kind]; c != 0 && a.kind != artWater && a.kind != artBuilding {
			fill(a.kind, c)
		}
	}
	fill(artWater, v.theme.areas[artWater])
	fill(artBuilding, v.theme.areas[artBuilding])

	ink := inks[v.ink]
	flat := float64(ink.high) / dotsHigh
	b := &board{w, rows * ink.high, make([]uint8, w*rows*ink.high), make([]uint32, w*rows*ink.high)}
	var names []termName
	const more = 4.0 // dots around the screen for wide lines
	along := map[string]termName{}
	size := map[string]float64{}
	for _, t := range tiles {
		for i := range t.lines {
			s := &t.lines[i]
			if !seen(s) {
				continue
			}
			prio, color, width := penPrio[s.pen], v.theme.lines[s.pen], 1
			parts := s.lines
			if s.layer == "hiking" {
				c, ok := v.theme.marks[propText(s.props["color"])]
				if !ok {
					c = v.theme.marks[""]
				}
				prio, color = markPrio, c
				if v.z >= 12 {
					width = 2
				}
				parts = nil
				for _, ln := range s.lines {
					parts = append(parts, turns(ln, whole(s.props["i"]), whole(s.props["n"]), 12/scale)...)
				}
			} else {
				width = int(math.Round(termPens[prio-1].width.at(v.z)))
			}
			text, look := v.lineName(s)
			for _, in := range parts {
				ln := make(line, len(in))
				for k, p := range in {
					ln[k] = point{(p.x - left) * scale, (p.y - top) * scale}
				}
				for _, ln := range clip(ln, -more, -more, float64(w)+more, float64(h)+more) {
					low := make(line, len(ln))
					for k, p := range ln {
						low[k] = point{p.x, p.y * flat}
					}
					b.line(low, width, prio, color)
					if text == "" {
						continue
					}
					if d := length(ln); d > size[text] && d > float64(dotsWide*len([]rune(text))) {
						m := middle(ln, d/2)
						look.text, look.x, look.y = text, int(math.Floor(m.x/dotsWide)), int(math.Floor(m.y/dotsHigh))
						along[text], size[text] = look, d
					}
				}
			}
		}
		for i := range t.points {
			s := &t.points[i]
			if !seen(s) {
				continue
			}
			if n, ok := v.pointName(s); ok {
				p := s.lines[0][0]
				n.x, n.y = int(math.Floor((p.x-left)*scale/dotsWide)), int(math.Floor((p.y-top)*scale/dotsHigh))
				names = append(names, n)
			}
		}
	}
	for _, n := range along {
		names = append(names, n)
	}

	cells := make([]cell, cols*rows)
	for y := range rows {
		for x := range cols {
			best := 0
			var fg uint32
			for j := range ink.high {
				for i := range dotsWide {
					if k := (y*ink.high+j)*w + x*dotsWide + i; int(b.prio[k]) > best {
						best, fg = int(b.prio[k]), b.color[k]
					}
				}
			}
			set := uint8(0)
			for j := range ink.high {
				for i := range dotsWide {
					if p := int(b.prio[(y*ink.high+j)*w+x*dotsWide+i]); p > 0 && (p > contourPrio || best <= contourPrio) {
						set |= 1 << (j*dotsWide + i)
					}
				}
			}
			r, line := ' ', set != 0
			if line {
				r = ink.char(set)
			}
			p := back.pix[3*(y*cols+x):]
			cells[y*cols+x] = cell{r: r, fg: fg, bg: uint32(p[0])<<16 | uint32(p[1])<<8 | uint32(p[2]), line: line}
		}
	}
	v.write(cells, cols, rows, names)
	return cells, nil
}

// middle is the point of a line after the length d.
func middle(ln line, d float64) point {
	for i := 1; i < len(ln); i++ {
		a, b := ln[i-1], ln[i]
		l := math.Hypot(b.x-a.x, b.y-a.y)
		if l >= d && l > 0 {
			return point{a.x + (b.x-a.x)*d/l, a.y + (b.y-a.y)*d/l}
		}
		d -= l
	}
	return ln[len(ln)-1]
}

// lineName tells what is written at a line.
func (v *termView) lineName(s *artShape) (string, termName) {
	if v.off[showNames] {
		return "", termName{}
	}
	name := propText(s.props["name"])
	switch s.pen {
	case "highway", "major":
		if v.z < 11 {
			return "", termName{}
		}
		if ref := propText(s.props["ref"]); ref != "" && v.z < 16 {
			name = ref
		}
		return name, termName{color: v.theme.street, rank: 44}
	case "street":
		if v.z >= 16 {
			return name, termName{color: v.theme.street, rank: 50}
		}
	case "path", "track", "service", "cycleway":
		if v.z >= 17 {
			return name, termName{color: v.theme.street, rank: 55}
		}
	case "river", "stream":
		if v.z >= 13 {
			return name, termName{color: v.theme.water, rank: 46}
		}
	case "contour-main":
		if v.z >= 13 {
			return propText(s.props["ele"]), termName{color: v.theme.height, rank: 65}
		}
	}
	return "", termName{}
}

func (v *termView) pointName(s *artShape) (n termName, ok bool) {
	n.text = propText(s.props["name"])
	switch s.layer {
	case "places":
		look, ok := placeLook(s.props)
		if !ok || v.z < look.from || n.text == "" {
			return n, false
		}
		n.rank, n.bold, n.color = look.rank, look.bold, v.theme.village
		switch {
		case look.bold:
			n.color = v.theme.town
		case look.from > 0:
			n.color = v.theme.mild
		}
	case "water":
		n.rank, n.color = 45, v.theme.water
	case "pois":
		if isSummit(s.props) {
			ele, _ := number(s.props["elevation"])
			n.sign, n.color, n.rank = '▲', v.theme.summit, 35-ele/1000
			if ele != 0 {
				n.text = strings.TrimSpace(n.text + " " + propText(math.Round(ele)))
			}
			return n, true
		}
		look, _, _ := poiLook(propText(s.props["kind"]), v.z-1)
		n.sign, n.color, n.rank = '●', v.theme.poi, look.rank
		if v.z-1 < look.from {
			n.text = ""
		}
		return n, true
	}
	return n, n.text != ""
}

// write puts the names on the map, the most important ones first, as long as there is place.
func (v *termView) write(cells []cell, cols, rows int, names []termName) {
	slices.SortFunc(names, func(a, b termName) int {
		return cmp.Or(cmp.Compare(a.rank, b.rank), strings.Compare(a.text, b.text), a.y-b.y, a.x-b.x)
	})
	used := make([]bool, cols*rows)
	free := func(x, y, n int) bool { // with some space around
		for j := max(0, y-1); j <= min(rows-1, y+1); j++ {
			for i := max(0, x-1); i < min(cols, x+n+1); i++ {
				if used[j*cols+i] && (j == y || i >= x && i < x+n) {
					return false
				}
			}
		}
		return true
	}
	for _, m := range names {
		if m.y < 0 || m.y >= rows || m.x < 0 || m.x >= cols {
			continue
		}
		rs := glyphs(m.text)
		n, x := len(rs), m.x-len(rs)/2
		if m.sign != 0 {
			if used[m.y*cols+m.x] {
				continue
			}
			x = m.x + 2
			if x+n > cols || !free(x, m.y, n) {
				x = m.x - 1 - n
			}
		}
		if fits := n > 0 && x >= 0 && x+n <= cols && free(x, m.y, n); fits {
			for i, r := range rs {
				c := &cells[m.y*cols+x+i]
				c.r, c.fg, c.bold, c.line, used[m.y*cols+x+i] = r, m.color, m.bold, false, true
			}
		} else if m.sign == 0 {
			continue
		}
		if m.sign != 0 {
			c := &cells[m.y*cols+m.x]
			c.r, c.fg, c.bold, c.line, used[m.y*cols+m.x] = m.sign, m.color, false, false, true
		}
	}
}
