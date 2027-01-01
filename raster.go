// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"cmp"
	"context"
	"image"
	"image/color"
	"math"
	"slices"
	"strings"

	"github.com/paulmach/orb"
	"golang.org/x/sync/errgroup"
)

// Pictures are drawn in sheets of 8 x 8 tiles, so that names can go over the borders of tiles. They stay inside of
// their sheet, because the next one does not know about them.

const (
	pictureSize = 256
	sheetZooms  = 3
)

type mapName struct {
	text string
	at   line // one point, or the line along which it is written
	look textLook
	dot  uint32 // colour of a symbol, 0: none
	top  bool   // a summit
}

type summit struct {
	name string
	ele  float64
	at   point
}

// summits collects the summits of the whole map, because the overviews of the base map do not have them.
func (s *source) summits(ctx context.Context, jobs int) ([]summit, error) {
	blocks := s.blocks(min(13, int(s.head.MaxZoom)))
	found := make([][]summit, len(blocks))
	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(jobs)
	for i, q := range blocks {
		g.Go(func() error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			layers, err := s.tile(q)
			if err != nil {
				return err
			}
			ox, oy, _, _ := q.rect()
			for _, l := range layers {
				if l.Name != "pois" {
					continue
				}
				unit := math.Ldexp(extent/float64(max(1, l.Extent)), worldZoom-q.z)
				for _, f := range l.Features {
					p, ok := f.Geometry.(orb.Point)
					if !ok || !isSummit(f.Properties) || p[0] < 0 || p[1] < 0 || p[0] >= float64(l.Extent) || p[1] >= float64(l.Extent) {
						continue
					}
					ele, _ := number(f.Properties["elevation"])
					found[i] = append(found[i], summit{propText(f.Properties["name"]), ele, point{ox + p[0]*unit, oy + p[1]*unit}})
				}
			}
			return nil
		})
	}
	err := g.Wait()
	return slices.Concat(found...), err
}

// sheet is a part of the map as a picture.
type sheet struct {
	*canvas
	texts *writer
	z     int
	boxes [][4]float64 // places that are taken by names
	count []int32      // of pixels with a colour, for picture
	index []uint8      // of a colour in the palette
}

// lines joins lines that meet, mostly at the borders of tiles, so that dashes and names go on.
func (s *sheet) lines(in []line) []line {
	shapes := make([]shape, len(in))
	for i, ln := range in {
		shapes[i].pts = ln
	}
	out := make([]line, 0, len(in))
	for _, m := range mergeLines(shapes, 0.25) {
		out = append(out, m.pts)
	}
	return out
}

// drawSheet draws the sheet at q, its tiles have the zoom z.
func drawSheet(src *source, w *writer, want content, summits []summit, q quad, z int) (*sheet, error) {
	n := pictureSize << (z - q.z)
	s := &sheet{canvas: newCanvas(n, n), texts: w, z: z}
	s.clear(emptyColor)
	from := min(max(z-1, q.z, int(src.head.MinZoom)), int(src.head.MaxZoom)) // the base map is made for tiles of 512 pixels
	left, top, right, _ := q.rect()
	scale := float64(n) / (right - left)

	areas := map[int][][]line{}
	var earth, water, buildings [][]line
	lines := map[string][]line{}
	type mark struct {
		color uint32
		i, n  int
		ln    line
	}
	var marks []mark
	var names []mapName
	type road struct{ pen, text string }
	along := map[road][]line{}

	var tiles []quad
	if from < q.z {
		tiles = []quad{{from, q.x >> (q.z - from), q.y >> (q.z - from)}}
	} else {
		k := 1 << (from - q.z)
		for y := range k {
			for x := range k {
				tiles = append(tiles, quad{from, q.x*k + x, q.y*k + y})
			}
		}
	}
	for _, t := range tiles {
		layers, err := src.tile(t)
		if err != nil {
			return nil, err
		}
		ox, oy, ex, ey := t.rect()
		// what is outside of the tile belongs to the next one; at the border of the sheet it is needed for wide lines
		x0, y0, x1, y1 := max(0, (ox-left)*scale), max(0, (oy-top)*scale), min(float64(n), (ex-left)*scale), min(float64(n), (ey-top)*scale)
		const more = 24
		bx0, by0, bx1, by1 := x0, y0, x1, y1
		if x0 == 0 {
			bx0 = -more
		}
		if y0 == 0 {
			by0 = -more
		}
		if x1 == float64(n) {
			bx1 += more
		}
		if y1 == float64(n) {
			by1 += more
		}
		for _, l := range layers {
			unit := math.Ldexp(extent/float64(max(1, l.Extent)), worldZoom-t.z) * scale
			dx, dy := (ox-left)*scale, (oy-top)*scale
			convert := func(in []orb.Point) line {
				ln := make(line, len(in))
				for i, p := range in {
					ln[i] = point{dx + p[0]*unit, dy + p[1]*unit}
				}
				return ln
			}
			for _, f := range l.Features {
				if want.drops(l.Name, f.Properties) {
					continue
				}
				kind, detail := propText(f.Properties["kind"]), propText(f.Properties["kind_detail"])
				name := propText(f.Properties["name"])
				var parts []line
				var polygons []orb.Polygon
				var points []orb.Point
				switch g := f.Geometry.(type) {
				case orb.LineString:
					parts = clip(simplify(convert(g), 0.1), bx0, by0, bx1, by1)
				case orb.MultiLineString:
					for _, p := range g {
						parts = append(parts, clip(simplify(convert(p), 0.1), bx0, by0, bx1, by1)...)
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
				if len(parts) > 0 {
					if l.Name == "hiking" {
						for _, ln := range parts {
							marks = append(marks, mark{markColor(propText(f.Properties["color"])), whole(f.Properties["i"]), max(1, whole(f.Properties["n"])), ln})
						}
						continue
					}
					pen := penOf(l.Name, f.Properties)
					if pen == "path" && want.thin && isFootway(detail) && from <= int(src.head.MaxZoom)-2 {
						continue
					}
					lines[pen] = append(lines[pen], parts...)
					text := name
					switch {
					case pen == "contour-main" && z >= 13:
						text = propText(f.Properties["ele"])
					case pen == "contour" || l.Name == "earth" || l.Name == "boundaries":
						text = ""
					case l.Name == "roads" && (pen == "highway" || pen == "major") && (text == "" || z < 15):
						text = propText(f.Properties["ref"])
					}
					if text != "" {
						along[road{pen, text}] = append(along[road{pen, text}], parts...)
					}
				}
				if len(polygons) > 0 {
					var rings []line
					for _, p := range polygons {
						for i, r := range p {
							ln := convert(r)
							if a0, b0, a1, b1 := bounds(ln); a1 < x0 || a0 > x1 || b1 < y0 || b0 > y1 {
								continue
							}
							ln = clipRing(ln, x0, y0, x1, y1)
							if len(ln) < 3 {
								continue
							}
							if (area(ln) < 0) != (i > 0) { // holes go the other way
								slices.Reverse(ln)
							}
							rings = append(rings, ln)
						}
					}
					if len(rings) > 0 {
						switch l.Name {
						case "earth":
							earth = append(earth, rings)
						case "water":
							water = append(water, rings)
						case "buildings":
							if z >= 14 {
								buildings = append(buildings, rings)
							}
						case "landuse", "landcover":
							if k := areaKinds[kind]; k > 0 && (l.Name == "landuse" || z < 9) {
								areas[k] = append(areas[k], rings)
							}
						}
					}
				}
				for _, p := range convert(points) {
					if more := 5.0; l.Name == "pois" && (x0 == 0 && p.x < 0 && p.x > -more || x1 == float64(n) && p.x >= x1 && p.x < x1+more || p.x >= x0 && p.x < x1) &&
						(y0 == 0 && p.y < 0 && p.y > -more || y1 == float64(n) && p.y >= y1 && p.y < y1+more || p.y >= y0 && p.y < y1) {
						// the symbol of a neighbour reaches into the sheet
					} else if p.x < x0 || p.x >= x1 || p.y < y0 || p.y >= y1 {
						continue
					}
					m := mapName{text: name, at: line{p}}
					switch l.Name {
					case "places":
						var ok bool
						if m.look, ok = placeLook(f.Properties); !ok || name == "" || z < m.look.from {
							continue
						}
					case "water":
						m.look = textLook{size: 12, color: 0x2060a0, halo: 1.5, rank: 45, from: 12}
						if name == "" || z < m.look.from {
							continue
						}
					case "pois":
						var ok bool
						if m.look, m.dot, ok = poiLook(kind, z); !ok || isSummit(f.Properties) {
							continue
						}
						if z < m.look.from {
							m.text = ""
						}
					default:
						continue
					}
					names = append(names, m)
				}
			}
		}
	}

	if z >= 12 {
		for _, t := range summits {
			p := point{(t.at.x - left) * scale, (t.at.y - top) * scale}
			if p.x < -5 || p.x >= float64(n)+5 || p.y < -5 || p.y >= float64(n)+5 {
				continue
			}
			m := mapName{text: t.name, at: line{p}, top: true, look: textLook{size: 11.5, color: 0x6a3a10, halo: 1.5, rank: 35 - t.ele/1000}}
			if t.ele != 0 {
				m.text = strings.TrimSpace(t.name + "\n" + propText(math.Round(t.ele)))
			}
			names = append(names, m)
		}
	}

	fill := func(in [][]line, color uint32) {
		for _, rings := range in {
			for _, r := range rings {
				s.polygon(r...)
			}
		}
		s.paint(color, 1)
	}
	fill(earth, paperColor)
	for _, a := range areaLooks {
		if c, ok := lighter[a.kind]; ok {
			a.color = c
		}
		fill(areas[a.kind], a.color)
	}
	fill(water, waterColor)

	draw := func(p pen, edges bool) {
		in := lines[p.name]
		if len(in) == 0 || z < p.from {
			return
		}
		width := p.width.at(z)
		if edges {
			for _, ln := range in {
				s.stroke(ln, width+1.8, 0, true)
			}
			s.paint(p.edge, 1)
			return
		}
		if p.dash != nil {
			in = s.lines(in)
			for _, ln := range in {
				for _, d := range dashed(ln, p.dash) {
					s.stroke(d, width, 0, false)
				}
			}
		} else {
			for _, ln := range in {
				s.stroke(ln, width, 0, true)
			}
		}
		s.paint(p.color, p.alpha)
		if p.name == "rail" && width > 1.8 {
			for _, ln := range s.lines(in) {
				for _, d := range dashed(ln, []float64{6, 6}) {
					s.stroke(d, width-1.3, 0, false)
				}
			}
			s.paint(0xffffff, 1)
		}
	}
	for i := 0; i < len(pens); i++ {
		if pens[i].name == "aeroway" && len(buildings) > 0 {
			for _, rings := range buildings {
				for _, r := range rings {
					s.polygon(r...)
				}
			}
			s.paint(0xc4b4a4, 1)
			if z >= 15 {
				for _, rings := range buildings {
					for _, r := range rings {
						s.stroke(append(slices.Clip(r), r[0]), 0.8, 0, false)
					}
				}
				s.paint(0x907c68, 1)
			}
		}
		if pens[i].edge == 0 {
			draw(pens[i], false)
			continue
		}
		k := i
		for ; k < len(pens) && pens[k].edge != 0; k++ {
			if pens[k].width.at(z) > 1.5 {
				draw(pens[k], true)
			}
		}
		for ; i < k; i++ {
			draw(pens[i], false)
		}
		i--
	}

	slices.SortStableFunc(marks, func(a, b mark) int { return cmp.Compare(a.color, b.color) })
	width := markWidth.at(z)
	for i, m := range marks {
		s.stroke(m.ln, width, width*(float64(m.i)-float64(m.n-1)/2), m.n == 1)
		if i+1 == len(marks) || marks[i+1].color != m.color {
			s.paint(m.color, 0.85)
		}
	}

	for k, in := range along {
		look := textLook{size: 11.5, color: 0x40403c, halo: 1.4, rank: 50, from: 15}
		switch k.pen {
		case "river", "stream":
			look.color, look.rank, look.from = 0x2060a0, 46, 13
		case "highway", "major":
			look.rank, look.from = 44, 12
		case "contour-main":
			look.size, look.color, look.rank = 10, 0x805020, 65
			look.from = 13
		case "street":
		case "path", "track", "service", "cycleway":
			look.rank, look.from = 55, 16
		default:
			continue
		}
		if z < look.from || k.pen == "contour-main" && z < 15 && !strings.HasSuffix(k.text, "00") {
			continue
		}
		for _, ln := range s.lines(in) {
			names = append(names, mapName{text: k.text, at: ln, look: look})
		}
	}
	// the same order in every run, longer lines first
	size := make(map[*point]float64, len(names))
	for _, m := range names {
		if len(m.at) > 1 {
			size[&m.at[0]] = length(m.at)
		}
	}
	slices.SortFunc(names, func(a, b mapName) int {
		return cmp.Or(cmp.Compare(a.look.rank, b.look.rank), cmp.Compare(size[&b.at[0]], size[&a.at[0]]), strings.Compare(a.text, b.text),
			cmp.Compare(a.at[0].x, b.at[0].x), cmp.Compare(a.at[0].y, b.at[0].y))
	})
	for _, m := range names {
		if len(m.at) > 1 {
			s.nameAlong(m)
		} else {
			s.nameAt(m)
		}
	}
	return s, nil
}

func area(ln line) (a float64) {
	for i, p := range ln {
		q := ln[(i+1)%len(ln)]
		a += p.x*q.y - q.x*p.y
	}
	return a / 2
}

func markColor(name string) uint32 {
	switch name {
	case "red":
		return colorRed
	case "blue":
		return colorBlue
	case "green":
		return colorGreen
	case "yellow":
		return colorYellow
	case "black":
		return 0x202020
	case "orange":
		return 0xf07800
	case "brown":
		return 0x8a4b14
	case "white":
		return 0xf8f8f8
	}
	return colorOther
}

// take reserves places for a name, or tells that one of them is not free.
func (s *sheet) take(boxes ...[4]float64) bool {
	n := float64(s.w)
	for _, b := range boxes {
		if b[0] < 1 || b[1] < 1 || b[2] > n-1 || b[3] > n-1 {
			return false
		}
	}
	return s.free(boxes...)
}

func (s *sheet) free(boxes ...[4]float64) bool {
	for _, b := range boxes {
		for _, o := range s.boxes {
			if b[0] < o[2] && b[2] > o[0] && b[1] < o[3] && b[3] > o[1] {
				return false
			}
		}
	}
	s.boxes = append(s.boxes, boxes...)
	return true
}

func (s *sheet) nameAt(m mapName) {
	p := m.at[0]
	n := float64(s.w)
	const r = 2.6
	symbol := [4]float64{p.x - r - 1, p.y - r - 1, p.x + r + 1, p.y + r + 1}
	if m.dot != 0 || m.top {
		if !s.free(symbol) {
			return
		}
		if m.top {
			tri := []point{{p.x - 4.2, p.y + 3.2}, {p.x, p.y - 4.2}, {p.x + 4.2, p.y + 3.2}}
			s.stroke(line{tri[0], tri[1], tri[2], tri[0]}, 2.4, 0, true)
			s.paint(0xffffff, 1)
			s.polygon(tri...)
			s.paint(m.look.color, 1)
		} else {
			s.disk(p, r+1)
			s.paint(0xffffff, 1)
			s.disk(p, r)
			s.paint(m.dot, 1)
		}
	}
	if m.text == "" || p.x < 0 || p.y < 0 || p.x >= n || p.y >= n {
		return
	}
	rows, ok := s.texts.wrap(m.text, m.look.size, m.look.bold, 8*m.look.size)
	if !ok {
		return
	}
	step := math.Round(m.look.size * 1.15)
	var width float64
	for _, r := range rows {
		width = max(width, r.width)
	}
	height := step * float64(len(rows))
	if width > n-4 || height > n-4 {
		return
	}
	// names may move a little to stay on the sheet
	x := max(width/2+3, min(n-width/2-3, p.x))
	y := max(2, min(n-height-2, p.y-height/2))
	places := []float64{y}
	if m.dot != 0 || m.top { // below the symbol or above it
		places = []float64{p.y + r + 1.5, p.y - r - 2.5 - height}
	}
	if !slices.ContainsFunc(places, func(v float64) bool {
		y = v
		return s.take([4]float64{x - width/2 - 2, y, x + width/2 + 2, y + height})
	}) {
		return
	}
	for _, halo := range []float64{m.look.halo, 0} {
		for i, row := range rows {
			at := point{math.Round(x - row.width/2), math.Round(y + step*float64(i) + 0.9*m.look.size)}
			for _, g := range row.glyphs {
				s.letter(g, at, 0, 1, halo)
				at.x += g.width
			}
		}
		if halo > 0 {
			s.paint(0xffffff, 0.85)
		} else {
			s.paint(m.look.color, 1)
		}
	}
}

// nameAlong writes a name along its line, again and again if the line is long.
func (s *sheet) nameAlong(m mapName) {
	o, ok := s.texts.word(m.text, m.look.size, false)
	if !ok {
		return
	}
	total := length(m.at)
	if total < o.width+8 {
		return
	}
	dist := make([]float64, len(m.at))
	for i := 1; i < len(m.at); i++ {
		dist[i] = dist[i-1] + math.Hypot(m.at[i].x-m.at[i-1].x, m.at[i].y-m.at[i-1].y)
	}
	at := func(d float64) (point, float64) { // place and angle
		i, _ := slices.BinarySearch(dist, d)
		i = max(1, min(len(dist)-1, i))
		for i < len(dist)-1 && dist[i] == dist[i-1] {
			i++
		}
		a, b := m.at[i-1], m.at[i]
		t := (d - dist[i-1]) / max(1e-9, dist[i]-dist[i-1])
		return point{a.x + t*(b.x-a.x), a.y + t*(b.y-a.y)}, math.Atan2(b.y-a.y, b.x-a.x)
	}
	every := 420.0
	if m.look.rank > 60 {
		every = 700 // contour lines
	}
	type placed struct {
		p        point
		sin, cos float64
	}
	try := func(start float64) bool {
		if start < 2 || start+o.width > total-2 {
			return false
		}
		a, _ := at(start)
		b, _ := at(start + o.width)
		if math.Hypot(b.x-a.x, b.y-a.y) < 0.85*o.width {
			return false
		}
		back := b.x < a.x
		letters := make([]placed, len(o.glyphs))
		var boxes [][4]float64
		d, last := start, math.NaN()
		for i, g := range o.glyphs {
			mid := d + g.width/2
			if back {
				mid = 2*start + o.width - mid
			}
			p, angle := at(mid)
			p0, _ := at(max(0, mid-3))
			p1, _ := at(min(total, mid+3))
			angle = math.Atan2(p1.y-p0.y, p1.x-p0.x) // a little smoother than the line
			if back {
				angle += math.Pi
			}
			if !math.IsNaN(last) {
				if turn := math.Abs(math.Remainder(angle-last, 2*math.Pi)); turn > 0.5 {
					return false
				}
			}
			last = angle
			sin, cos := math.Sincos(angle)
			base := 0.34 * m.look.size // the middle of the letters is on the line
			letters[i] = placed{point{p.x - cos*g.width/2 - sin*base, p.y - sin*g.width/2 + cos*base}, sin, cos}
			r := 0.55 * m.look.size
			boxes = append(boxes, [4]float64{p.x - r, p.y - r, p.x + r, p.y + r})
			d += g.width
		}
		if !s.take(boxes...) {
			return false
		}
		for _, halo := range []float64{m.look.halo, 0} {
			for i, g := range o.glyphs {
				s.letter(g, letters[i].p, letters[i].sin, letters[i].cos, halo)
			}
			if halo > 0 {
				s.paint(0xffffff, 0.8)
			} else {
				s.paint(m.look.color, 1)
			}
		}
		return true
	}
	parts := max(1, int(math.Round(total/every)))
	for i := range parts {
		middle := (float64(i)+0.5)*total/float64(parts) - o.width/2
		for _, shift := range []float64{0, 30, -30, 70, -70, 120, -120} {
			if math.Abs(shift) < total/float64(parts)/2 && try(middle+shift) {
				break
			}
		}
	}
}

// picture cuts one tile out. The colours are those that a display with 16 bits can show, which makes the files smaller.
func (s *sheet) picture(x, y int) image.Image {
	var colors [256]uint16
	if s.count == nil {
		s.count, s.index = make([]int32, 1<<16), make([]uint8, 1<<16)
	}
	count, index := s.count, s.index
	var used []uint16
	px := make([]uint16, pictureSize*pictureSize)
	for j := range pictureSize {
		row := s.pix[3*((y*pictureSize+j)*s.w+x*pictureSize):]
		for i := range pictureSize {
			r, g, b := int(row[3*i]), int(row[3*i+1]), int(row[3*i+2])
			v := uint16(min(31, (r+4)>>3)<<11 | min(63, (g+2)>>2)<<5 | min(31, (b+4)>>3))
			px[j*pictureSize+i] = v
			if count[v] == 0 {
				used = append(used, v)
			}
			count[v]++
		}
	}
	slices.SortFunc(used, func(a, b uint16) int { return cmp.Or(int(count[b]-count[a]), int(a)-int(b)) })
	split := func(v uint16) (r, g, b int) { return int(v>>11) << 3, int(v>>5&63) << 2, int(v&31) << 3 }
	n := min(256, len(used))
	copy(colors[:], used[:n])
	for i, v := range used {
		count[v] = 0
		if i < n {
			index[v] = uint8(i)
			continue
		}
		r, g, b := split(v)
		best, far := 0, math.MaxInt
		for k := range n {
			r1, g1, b1 := split(colors[k])
			if d := 3*(r-r1)*(r-r1) + 4*(g-g1)*(g-g1) + 2*(b-b1)*(b-b1); d < far {
				best, far = k, d
			}
		}
		index[v] = uint8(best)
	}
	palette := make(color.Palette, max(n, 17)) // never less than 8 bits for a pixel, which every decoder can read
	for i := range palette {
		v := colors[i]
		r, g, b := uint8(v>>11), uint8(v>>5&63), uint8(v&31)
		palette[i] = color.RGBA{r<<3 | r>>2, g<<2 | g>>4, b<<3 | b>>2, 255}
	}
	m := image.NewPaletted(image.Rect(0, 0, pictureSize, pictureSize), palette)
	for i, v := range px {
		m.Pix[i] = index[v]
	}
	return m
}
