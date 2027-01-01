// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	_ "embed"
	"math"
	"strings"
	"unicode"

	"golang.org/x/image/font"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

// Drawing of smooth areas, lines and texts into a picture.

//go:embed fonts/NotoSans-Regular.ttf
var fontRegular []byte

//go:embed fonts/NotoSans-Bold.ttf
var fontBold []byte

// canvas collects edges of closed shapes. paint then fills what is inside of them, all shapes together as one: where
// they overlap, nothing is drawn twice.
type canvas struct {
	w, h   int
	pix    []uint8   // red, green, blue
	cover  []float32 // change of the covered part from one pixel to the next one
	lo, hi []int     // the part of each row that has edges
	top    int       // rows with edges
	bottom int
}

func newCanvas(w, h int) *canvas {
	c := &canvas{w: w, h: h, pix: make([]uint8, 3*w*h), cover: make([]float32, (w+2)*h), lo: make([]int, h), hi: make([]int, h)}
	for y := range h {
		c.lo[y] = w + 2
		c.hi[y] = -1
	}
	c.top, c.bottom = h, -1
	return c
}

func (c *canvas) clear(color uint32) {
	for i := 0; i < len(c.pix); i += 3 {
		c.pix[i], c.pix[i+1], c.pix[i+2] = uint8(color>>16), uint8(color>>8), uint8(color)
	}
}

// edge adds one edge. The covered part of a pixel is the sum of all changes up to it.
func (c *canvas) edge(a, b point) {
	if a.y == b.y {
		return
	}
	dir := 1.0
	if a.y > b.y {
		a, b, dir = b, a, -1
	}
	if b.y <= 0 || a.y >= float64(c.h) {
		return
	}
	slope := (b.x - a.x) / (b.y - a.y)
	x := a.x
	if a.y < 0 {
		x -= a.y * slope
		a.y = 0
	}
	y0, y1 := int(a.y), min(c.h, int(math.Ceil(b.y)))
	c.top, c.bottom = min(c.top, y0), max(c.bottom, y1-1)
	width := float64(c.w)
	for y := y0; y < y1; y++ {
		dy := min(float64(y+1), b.y) - max(float64(y), a.y)
		next := x + slope*dy
		d := dy * dir
		l, r := min(x, next), max(x, next)
		x = next
		l, r = max(0, min(width, l)), max(0, min(width, r))
		row := c.cover[y*(c.w+2) : (y+1)*(c.w+2)]
		first, last := int(l), int(math.Ceil(r))
		if last <= first+1 { // inside one pixel
			m := (l+r)/2 - float64(first)
			row[first] += float32(d * (1 - m))
			row[first+1] += float32(d * m)
			last = first + 1
		} else {
			s := 1 / (r - l)
			lf := l - float64(first)
			a0 := 0.5 * s * (1 - lf) * (1 - lf)
			rf := r - float64(last) + 1
			am := 0.5 * s * rf * rf
			row[first] += float32(d * a0)
			if last == first+2 {
				row[first+1] += float32(d * (1 - a0 - am))
			} else {
				a1 := s * (1.5 - lf)
				row[first+1] += float32(d * (a1 - a0))
				for i := first + 2; i < last-1; i++ {
					row[i] += float32(d * s)
				}
				a2 := a1 + float64(last-first-3)*s
				row[last-1] += float32(d * (1 - a2 - am))
			}
			row[last] += float32(d * am)
		}
		c.lo[y], c.hi[y] = min(c.lo[y], first), max(c.hi[y], last)
	}
}

func (c *canvas) polygon(pts ...point) {
	for i, p := range pts {
		c.edge(p, pts[(i+1)%len(pts)])
	}
}

// paint fills the shapes that were added and forgets them.
func (c *canvas) paint(color uint32, alpha float64) {
	red, green, blue := float32(color>>16&255), float32(color>>8&255), float32(color&255)
	opacity := float32(alpha)
	for y := c.top; y <= c.bottom; y++ {
		lo, hi := c.lo[y], c.hi[y]
		if hi < 0 {
			continue
		}
		row := c.cover[y*(c.w+2) : (y+1)*(c.w+2)]
		pix := c.pix[3*y*c.w : 3*(y+1)*c.w]
		var sum float32
		for x := lo; x < c.w; x++ {
			if x <= hi {
				sum += row[x]
			} else if sum > -0.004 && sum < 0.004 {
				break
			}
			a := sum
			if a < 0 {
				a = -a
			}
			if a < 0.004 {
				continue
			}
			a = min(a, 1) * opacity
			p := pix[3*x : 3*x+3]
			if a > 0.996 {
				p[0], p[1], p[2] = uint8(red), uint8(green), uint8(blue)
				continue
			}
			p[0] += uint8(int(a*(red-float32(p[0])) + 256.5))
			p[1] += uint8(int(a*(green-float32(p[1])) + 256.5))
			p[2] += uint8(int(a*(blue-float32(p[2])) + 256.5))
		}
		clear(row[lo:min(hi+1, len(row))])
		c.lo[y], c.hi[y] = c.w+2, -1
	}
	c.top, c.bottom = c.h, -1
}

func (c *canvas) disk(p point, r float64) {
	n := 8
	if r > 3 {
		n = 16
	}
	pts := make([]point, n)
	for i := range pts {
		s, k := math.Sincos(2 * math.Pi * float64(i) / float64(n))
		pts[i] = point{p.x + r*k, p.y - r*s} // the same direction as the pieces of a line
	}
	c.polygon(pts...)
}

// stroke adds a line. offset moves it to the side. Its pieces share their corners, so that thin lines have no dark
// spots where pieces meet.
func (c *canvas) stroke(in line, width, offset float64, round bool) {
	pts := make(line, 0, len(in))
	for _, p := range in {
		if n := len(pts); n == 0 || math.Hypot(p.x-pts[n-1].x, p.y-pts[n-1].y) > 0.05 {
			pts = append(pts, p)
		}
	}
	if len(pts) < 2 {
		return
	}
	half := width / 2
	normal := func(i int) point {
		dx, dy := pts[i+1].x-pts[i].x, pts[i+1].y-pts[i].y
		d := math.Hypot(dx, dy)
		return point{-dy / d, dx / d}
	}
	side := func(p, n point, d float64) point { return point{p.x + n.x*d, p.y + n.y*d} }
	n := normal(0)
	start := n
	if round && half > 1 {
		c.disk(side(pts[0], n, offset), half)
	}
	for i := 0; i+1 < len(pts); i++ {
		end, next := n, n
		if i+2 < len(pts) {
			m := normal(i + 1)
			if dot := n.x*m.x + n.y*m.y; dot > 0.2 {
				end = point{(n.x + m.x) / (1 + dot), (n.y + m.y) / (1 + dot)}
				next = end
			} else {
				next = m
				if half > 0.6 && offset == 0 {
					c.disk(pts[i+1], half)
				}
			}
			n = m
		} else if round && half > 1 {
			c.disk(side(pts[i+1], n, offset), half)
		}
		a, b := pts[i], pts[i+1]
		c.polygon(side(a, start, offset-half), side(a, start, offset+half), side(b, end, offset+half), side(b, end, offset-half))
		start = next
	}
}

// dashed cuts a line into dashes; pattern has the lengths of dashes and gaps.
func dashed(in line, pattern []float64) (out []line) {
	i, left, on := 0, pattern[0], true
	cur := line{in[0]}
	for k := 1; k < len(in); k++ {
		a, b := in[k-1], in[k]
		d := math.Hypot(b.x-a.x, b.y-a.y)
		at := 0.0
		for d-at > left {
			at += left
			p := point{a.x + (b.x-a.x)*at/d, a.y + (b.y-a.y)*at/d}
			if on {
				out = append(out, append(cur, p))
			}
			cur = line{p}
			on = !on
			i = (i + 1) % len(pattern)
			left = pattern[i]
		}
		left -= d - at
		if on {
			cur = append(cur, b)
		}
	}
	if on && len(cur) > 1 {
		out = append(out, cur)
	}
	return
}

// Texts.

type glyph struct {
	outline []line
	width   float64
}

type glyphKey struct {
	r    rune
	bold bool
	size float64
}

// writer draws texts. It is not for several goroutines at once.
type writer struct {
	regular, bold *sfnt.Font
	buf           sfnt.Buffer
	glyphs        map[glyphKey]*glyph
}

func newWriter() (*writer, error) {
	r, err := sfnt.Parse(fontRegular)
	if err != nil {
		return nil, err
	}
	b, err := sfnt.Parse(fontBold)
	return &writer{regular: r, bold: b, glyphs: map[glyphKey]*glyph{}}, err
}

// glyph returns nil for a letter that the font does not have.
func (w *writer) glyph(k glyphKey) *glyph {
	if g, ok := w.glyphs[k]; ok {
		return g
	}
	f := w.regular
	if k.bold {
		f = w.bold
	}
	w.glyphs[k] = nil
	i, err := f.GlyphIndex(&w.buf, k.r)
	if err != nil || i == 0 {
		return nil
	}
	const fine = 16 // the outline is read larger, because its coordinates have only 1/64
	ppem := fixed.Int26_6(math.Round(k.size * 64 * fine))
	adv, err := f.GlyphAdvance(&w.buf, i, ppem, font.HintingNone)
	if err != nil {
		return nil
	}
	segs, err := f.LoadGlyph(&w.buf, i, ppem, nil)
	if err != nil {
		return nil
	}
	pt := func(p fixed.Point26_6) point { return point{float64(p.X) / 64 / fine, float64(p.Y) / 64 / fine} }
	g := &glyph{width: float64(adv) / 64 / fine}
	var cur line
	for _, s := range segs {
		switch s.Op {
		case sfnt.SegmentOpMoveTo:
			if len(cur) > 2 {
				g.outline = append(g.outline, cur)
			}
			cur = line{pt(s.Args[0])}
		case sfnt.SegmentOpLineTo:
			cur = append(cur, pt(s.Args[0]))
		case sfnt.SegmentOpQuadTo:
			a, b, e := cur[len(cur)-1], pt(s.Args[0]), pt(s.Args[1])
			for _, t := range []float64{0.33, 0.67, 1} {
				u := 1 - t
				cur = append(cur, point{u*u*a.x + 2*u*t*b.x + t*t*e.x, u*u*a.y + 2*u*t*b.y + t*t*e.y})
			}
		}
	}
	if len(cur) > 2 {
		g.outline = append(g.outline, cur)
	}
	w.glyphs[k] = g
	return g
}

// word is a text with its letters, ready to be drawn.
type word struct {
	glyphs []*glyph
	width  float64
}

func (w *writer) word(text string, size float64, bold bool) (o word, ok bool) {
	for _, r := range text {
		g := w.glyph(glyphKey{r, bold, size})
		if g == nil {
			if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Cf, r) {
				continue
			}
			return o, false
		}
		o.glyphs = append(o.glyphs, g)
		o.width += g.width
	}
	return o, len(o.glyphs) > 0
}

// letter adds a letter with its origin at p, turned by the angle with these sine and cosine.
func (c *canvas) letter(g *glyph, p point, sin, cos, halo float64) {
	for _, ln := range g.outline {
		out := make(line, len(ln))
		for i, q := range ln {
			out[i] = point{p.x + q.x*cos - q.y*sin, p.y + q.x*sin + q.y*cos}
		}
		if halo == 0 {
			c.polygon(out...)
			continue
		}
		for i, a := range out {
			b := out[(i+1)%len(out)]
			dx, dy := b.x-a.x, b.y-a.y
			d := math.Hypot(dx, dy)
			if d < 1e-6 {
				continue
			}
			nx, ny := -dy/d*halo, dx/d*halo
			c.polygon(point{a.x - nx, a.y - ny}, point{a.x + nx, a.y + ny}, point{b.x + nx, b.y + ny}, point{b.x - nx, b.y - ny})
			c.disk(a, halo)
		}
	}
}

// wrap breaks a text into lines that are not much longer than width.
func (w *writer) wrap(text string, size float64, bold bool, width float64) (out []word, ok bool) {
	for part := range strings.SplitSeq(text, "\n") {
		cur := ""
		for _, s := range strings.Fields(part) {
			next := strings.TrimSpace(cur + " " + s)
			if o, good := w.word(next, size, bold); !good {
				return nil, false
			} else if cur != "" && o.width > width {
				o, _ = w.word(cur, size, bold)
				out = append(out, o)
				next = s
			}
			cur = next
		}
		if cur != "" {
			o, good := w.word(cur, size, bold)
			if !good {
				return nil, false
			}
			out = append(out, o)
		}
	}
	return out, len(out) > 0
}
