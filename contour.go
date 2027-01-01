// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"maps"
	"math"
	"slices"
	"sync"

	"golang.org/x/image/webp"
	"golang.org/x/sync/errgroup"
)

// Contour lines from terrain tiles: zoom 12, 512x512 pixels, terrarium-encoded lossless WebP.

const (
	demZoom = 12
	demSize = 512
	demPad  = 10 // pixels taken from the neighbours, more than the tile buffer needs
	gridW   = demSize + 2*demPad
)

type contour struct {
	ele int
	pts line // pixels of the terrain tile, 0..512 from its left upper corner
}

// lowestZoom: overviews get only the round lines, or they would be a solid brown area.
func lowestZoom(ele, step int) int {
	switch {
	case ele%(step*10) == 0:
		return 11
	case ele%(step*5) == 0:
		return 12
	}
	return 13
}

type terrain struct {
	arc   *store
	mu    sync.Mutex
	cache map[uint64]*demTile
	order []uint64
	limit int
}

type demTile struct {
	once sync.Once
	ele  []float32 // nil when there is no such tile
	err  error
}

func (t *terrain) get(x, y int) ([]float32, error) {
	n := 1 << demZoom
	if x < 0 || y < 0 || x >= n || y >= n {
		return nil, nil
	}
	id := tileID(demZoom, x, y)
	if !t.arc.has(id) {
		return nil, nil
	}
	t.mu.Lock()
	d := t.cache[id]
	if d == nil {
		d = &demTile{}
		t.cache[id] = d
		t.order = append(t.order, id)
		if len(t.order) > t.limit {
			delete(t.cache, t.order[0])
			t.order = t.order[1:]
		}
	}
	t.mu.Unlock()
	d.once.Do(func() { d.ele, d.err = t.load(id) })
	return d.ele, d.err
}

func (t *terrain) load(id uint64) ([]float32, error) {
	b, err := t.arc.get(id)
	if err != nil {
		return nil, err
	}
	img, err := webp.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("terrain tile: %w", err)
	}
	m, ok := img.(*image.NRGBA)
	if !ok || m.Rect.Dx() != demSize || m.Rect.Dy() != demSize {
		return nil, fmt.Errorf("unexpected terrain tile (%T, %v)", img, img.Bounds())
	}
	out := make([]float32, demSize*demSize)
	for y := range demSize {
		row := m.Pix[y*m.Stride:]
		for x := range demSize {
			out[y*demSize+x] = float32(row[4*x])*256 + float32(row[4*x+1]) + float32(row[4*x+2])/256 - 32768
		}
	}
	return out, nil
}

// grid returns the tile with a margin from its neighbours. Missing neighbours repeat the border pixels.
func (t *terrain) grid(x, y int) ([]float32, error) {
	var near [3][3][]float32
	for dy := range 3 {
		for dx := range 3 {
			d, err := t.get(x+dx-1, y+dy-1)
			if err != nil {
				return nil, err
			}
			near[dy][dx] = d
		}
	}
	mid := near[1][1]
	if mid == nil {
		return nil, nil
	}
	split := func(v int) (tile, pix, clamped int) {
		v -= demPad
		switch {
		case v < 0:
			return 0, v + demSize, 0
		case v >= demSize:
			return 2, v - demSize, demSize - 1
		}
		return 1, v, v
	}
	g := make([]float32, gridW*gridW)
	for gy := range gridW {
		ty, py, cy := split(gy)
		for gx := range gridW {
			tx, px, cx := split(gx)
			if d := near[ty][tx]; d != nil {
				g[gy*gridW+gx] = d[py*demSize+px]
			} else {
				g[gy*gridW+gx] = mid[cy*demSize+cx]
			}
		}
	}
	return g, nil
}

// trace finds contour lines in a w*w grid (marching squares). Points are in grid steps.
func trace(g []float32, w, step int) []contour {
	// An edge is named by its first grid point: 2*index to the right, 2*index+1 down.
	type seg struct{ a, b int32 }
	levels := map[int][]seg{}
	st := float64(step)
	for y := 0; y+1 < w; y++ {
		for x := 0; x+1 < w; x++ {
			i := y*w + x
			a, b, c, d := g[i], g[i+1], g[i+w+1], g[i+w] // clockwise from the upper left corner
			lo, hi := min(a, b, c, d), max(a, b, c, d)
			for k := int(math.Floor(float64(lo)/st)) + 1; float64(k)*st <= float64(hi); k++ {
				v := float32(k * step)
				top, right, bottom, left := int32(2*i), int32(2*(i+1)+1), int32(2*(i+w)), int32(2*i+1)
				var cs int
				if a >= v {
					cs |= 1
				}
				if b >= v {
					cs |= 2
				}
				if c >= v {
					cs |= 4
				}
				if d >= v {
					cs |= 8
				}
				s := levels[k*step]
				switch cs {
				case 1, 14:
					s = append(s, seg{left, top})
				case 2, 13:
					s = append(s, seg{top, right})
				case 3, 12:
					s = append(s, seg{left, right})
				case 4, 11:
					s = append(s, seg{right, bottom})
				case 6, 9:
					s = append(s, seg{top, bottom})
				case 7, 8:
					s = append(s, seg{left, bottom})
				case 5, 10: // a saddle: the middle decides which corners belong together
					if ((a+b+c+d)/4 >= v) == (cs == 5) {
						s = append(s, seg{left, bottom}, seg{top, right})
					} else {
						s = append(s, seg{left, top}, seg{right, bottom})
					}
				}
				levels[k*step] = s
			}
		}
	}
	var out []contour
	for _, ele := range slices.Sorted(maps.Keys(levels)) { // in order, so that the same data give the same file
		segs := levels[ele]
		v := float32(ele)
		at := func(e int32) point {
			i := int(e / 2)
			j := i + 1
			if e%2 == 1 {
				j = i + w
			}
			t := float64((v - g[i]) / (g[j] - g[i]))
			p := point{float64(i % w), float64(i / w)}
			if e%2 == 1 {
				p.y += t
			} else {
				p.x += t
			}
			return p
		}
		// every edge has at most two segments: one from each side
		ends := make(map[int32][2]int32, len(segs)+1)
		for n, s := range segs {
			for _, e := range [2]int32{s.a, s.b} {
				p := ends[e]
				if p[0] == 0 {
					p[0] = int32(n + 1)
				} else {
					p[1] = int32(n + 1)
				}
				ends[e] = p
			}
		}
		used := make([]bool, len(segs))
		walk := func(n int, e int32) line { // from segment n through its end e
			var ln line
			for {
				ln = append(ln, at(e))
				p := ends[e]
				next := int(p[0]) - 1
				if next == n {
					next = int(p[1]) - 1
				}
				if next < 0 || used[next] {
					return ln
				}
				used[next] = true
				n = next
				if segs[n].a == e {
					e = segs[n].b
				} else {
					e = segs[n].a
				}
			}
		}
		for n, s := range segs {
			if used[n] {
				continue
			}
			used[n] = true
			fwd := walk(n, s.b)
			back := walk(n, s.a)
			ln := make(line, 0, len(fwd)+len(back))
			for i := len(back) - 1; i >= 0; i-- {
				ln = append(ln, back[i])
			}
			out = append(out, contour{ele, append(ln, fwd...)})
		}
	}
	return out
}

func length(ln line) (l float64) {
	for i := 1; i < len(ln); i++ {
		l += math.Hypot(ln[i].x-ln[i-1].x, ln[i].y-ln[i-1].y)
	}
	return
}

// contoursOf returns the lines of one terrain tile in its pixels.
func (t *terrain) contoursOf(x, y, step int) ([]contour, error) {
	g, err := t.grid(x, y)
	if g == nil || err != nil {
		return nil, err
	}
	found := trace(g, gridW, step)
	out := found[:0]
	for _, c := range found {
		if a, b := c.pts[0], c.pts[len(c.pts)-1]; math.Hypot(a.x-b.x, a.y-b.y) < 1.5 && length(c.pts) < 8 {
			continue // tiny rings are noise of the terrain model
		}
		for i := range c.pts { // values belong to the middle of a pixel
			c.pts[i].x += 0.5 - demPad
			c.pts[i].y += 0.5 - demPad
		}
		out = append(out, c)
	}
	return out, nil
}

func contourProps(ele, step int) []prop {
	idx := 0
	if ele%(step*5) == 0 {
		idx = 1
	}
	return []prop{{"ele", ele}, {"idx", idx}}
}

// contourTiles makes the tiles of one zoom 11 tile and everything below it.
func (t *terrain) contourTiles(px, py, step, maxzoom int, want cover, put func(id uint64, b []byte) error) (int, error) {
	overview, total := newLayer("contours"), 0
	for q := range 4 {
		dx, dy := q%2, q/2
		x, y := 2*px+dx, 2*py+dy
		lines, err := t.contoursOf(x, y, step)
		if err != nil {
			return 0, err
		}
		total += len(lines)
		for _, c := range lines {
			if lowestZoom(c.ele, step) > 11 {
				continue
			}
			var parts []line
			for _, ln := range clip(c.pts, 0, 0, demSize, demSize) {
				s := make(line, len(ln))
				for i, p := range ln {
					s[i] = point{(p.x + float64(dx*demSize)) * 4, (p.y + float64(dy*demSize)) * 4}
				}
				parts = append(parts, simplify(s, 8))
			}
			overview.add(contourProps(c.ele, step), parts)
		}
		for z := demZoom; z <= maxzoom; z++ {
			n := 1 << (z - demZoom)
			scale := float64(n) * extent / demSize
			layers := make([]*layer, n*n)
			for _, c := range lines {
				if lowestZoom(c.ele, step) > z {
					continue
				}
				s := make(line, len(c.pts))
				for i, p := range c.pts {
					s[i] = point{p.x * scale, p.y * scale}
				}
				s = simplify(s, max(8, scale/2)) // half a terrain pixel, at least half a screen pixel
				x0, y0, x1, y1 := bounds(s)
				for ty := max(0, int(math.Floor((y0-buffer)/extent))); ty <= min(n-1, int(math.Floor((y1+buffer)/extent))); ty++ {
					for tx := max(0, int(math.Floor((x0-buffer)/extent))); tx <= min(n-1, int(math.Floor((x1+buffer)/extent))); tx++ {
						ox, oy := float64(tx*extent), float64(ty*extent)
						parts := clip(s, ox-buffer, oy-buffer, ox+extent+buffer, oy+extent+buffer)
						if len(parts) == 0 {
							continue
						}
						for _, ln := range parts {
							for i := range ln {
								ln[i].x -= ox
								ln[i].y -= oy
							}
						}
						l := layers[ty*n+tx]
						if l == nil {
							l = newLayer("contours")
							layers[ty*n+tx] = l
						}
						l.add(contourProps(c.ele, step), parts)
					}
				}
			}
			for i, l := range layers {
				if l == nil {
					continue
				}
				id := tileID(z, x*n+i%n, y*n+i/n)
				if want.has(id) {
					if err := put(id, l.encode()); err != nil {
						return 0, err
					}
				}
			}
		}
	}
	if id := tileID(11, px, py); want.has(id) {
		return total, put(id, overview.encode())
	}
	return total, nil
}

// makeContours fills the store with contour tiles; returns the number of lines.
func makeContours(ctx context.Context, dem *store, step, maxzoom, jobs int, want cover, out *store) (int, error) {
	t := &terrain{arc: dem, cache: map[uint64]*demTile{}, limit: 16 * (jobs + 1)}
	var parents []uint64
	seen := map[uint64]bool{}
	for _, id := range want.ids(demZoom, demZoom) {
		if !dem.has(id) {
			continue
		}
		if p := parentID(id); !seen[p] {
			seen[p] = true
			parents = append(parents, p) // the order of tile ids keeps neighbours together
		}
	}
	var mu sync.Mutex
	total, ready := 0, 0
	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(jobs)
	for _, p := range parents {
		g.Go(func() error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			_, x, y := tileZXY(p)
			n, err := t.contourTiles(x, y, step, maxzoom, want, out.put)
			mu.Lock()
			total += n
			ready++
			advance("contours", int64(ready), int64(len(parents)))
			mu.Unlock()
			return err
		})
	}
	return total, g.Wait()
}
