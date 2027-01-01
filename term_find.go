// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"cmp"
	"context"
	"math"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"

	"github.com/paulmach/orb"
	"github.com/paulmach/orb/encoding/mvt"
	"golang.org/x/sync/errgroup"
	"golang.org/x/text/unicode/norm"
)

// Search for places and summits. Their names are collected from the tiles of one zoom when they are needed first.

type found struct {
	name, plain string // plain: for comparing
	what        string
	at          point
	rank        float64 // smaller is more important
}

type gazetteer struct {
	mu          sync.Mutex
	all         []found
	err         error
	total, done atomic.Int64
}

// plainText makes small letters without accents, so that "snezka" finds Sněžka.
func plainText(s string) string {
	var b strings.Builder
	for _, r := range norm.NFD.String(strings.ToLower(s)) {
		switch {
		case unicode.Is(unicode.Mn, r):
		case r == 'ł':
			b.WriteByte('l')
		case r == 'đ':
			b.WriteByte('d')
		case r == 'ø':
			b.WriteByte('o')
		case r == 'ß':
			b.WriteString("ss")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// someLayers keeps only the named layers of a tile, because reading all of them takes much longer.
func someLayers(tile []byte, names ...string) ([]byte, error) {
	var out []byte
	err := eachField(tile, func(num, _ int, whole, data []byte) error {
		if num != 3 {
			return nil
		}
		keep := false
		if err := eachField(data, func(num, _ int, _, d []byte) error {
			keep = keep || num == 1 && slices.Contains(names, string(d))
			return nil
		}); err != nil {
			return err
		}
		if keep {
			out = append(out, whole...)
		}
		return nil
	})
	return out, err
}

func (s *source) named(q quad) (out []found, err error) {
	e, ok := s.find(tileID(q.z, q.x, q.y))
	if !ok {
		return nil, nil
	}
	b, err := s.read(s.head.DataOffset+e.off, uint64(e.length))
	if err == nil {
		b, err = unpack(b, s.head.TileComp)
	}
	if err == nil {
		b, err = someLayers(b, "places", "pois")
	}
	if err != nil || len(b) == 0 {
		return nil, err
	}
	layers, err := mvt.Unmarshal(b)
	if err != nil {
		return nil, err
	}
	ox, oy, _, _ := q.rect()
	for _, l := range layers {
		unit := math.Ldexp(extent/float64(max(1, l.Extent)), worldZoom-q.z)
		for _, f := range l.Features {
			p, ok := f.Geometry.(orb.Point)
			name := propText(f.Properties["name"])
			if !ok || name == "" || p[0] < 0 || p[1] < 0 || p[0] >= float64(l.Extent) || p[1] >= float64(l.Extent) {
				continue
			}
			n := found{name: name, plain: plainText(name), at: point{ox + p[0]*unit, oy + p[1]*unit}}
			switch {
			case l.Name == "places":
				look, ok := placeLook(f.Properties)
				if !ok {
					continue
				}
				n.rank, n.what = look.rank, cmp.Or(propText(f.Properties["kind_detail"]), propText(f.Properties["kind"]))
			case isSummit(f.Properties):
				ele, _ := number(f.Properties["elevation"])
				n.rank, n.what = 35-ele/1000, "summit"
				if ele != 0 {
					n.what += " " + propText(math.Round(ele)) + " m"
				}
			default:
				kind := propText(f.Properties["kind"])
				look, _, ok := poiLook(kind, closest)
				if !ok {
					continue
				}
				n.rank, n.what = look.rank, readable(kind)
			}
			out = append(out, n)
		}
	}
	return out, nil
}

func readable(s string) string { return strings.ReplaceAll(s, "_", " ") }

// collect reads the names of the whole map. news is called from time to time.
func (g *gazetteer) collect(ctx context.Context, s *source, news func()) {
	blocks := s.blocks(min(13, int(s.head.MaxZoom)))
	g.total.Store(int64(len(blocks)))
	e, ctx := errgroup.WithContext(ctx)
	e.SetLimit(max(1, runtime.NumCPU()/2)) // the map stays quick
	for _, q := range blocks {
		e.Go(func() error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			f, err := s.named(q)
			if err != nil {
				return err
			}
			g.mu.Lock()
			g.all = append(g.all, f...)
			g.mu.Unlock()
			if n := g.done.Add(1); n%256 == 0 {
				news()
			}
			return nil
		})
	}
	err := e.Wait()
	g.mu.Lock()
	g.err = err
	g.mu.Unlock()
	news()
}

var coordinates = regexp.MustCompile(`^\s*(-?\d{1,2}(?:[.,]\d+)?)\s*°?\s*([NS]?)\s*[,;\s]\s*(-?\d{1,3}(?:[.,]\d+)?)\s*°?\s*([EW]?)\s*$`)

// parsePosition reads latitude and longitude in degrees.
func parsePosition(s string) (lat, lon float64, ok bool) {
	m := coordinates.FindStringSubmatch(strings.ToUpper(s))
	if m == nil {
		return
	}
	lat, _ = strconv.ParseFloat(strings.Replace(m[1], ",", ".", 1), 64)
	lon, _ = strconv.ParseFloat(strings.Replace(m[3], ",", ".", 1), 64)
	if m[2] == "S" {
		lat = -lat
	}
	if m[4] == "W" {
		lon = -lon
	}
	return lat, lon, math.Abs(lat) <= 85 && math.Abs(lon) <= 180
}

// search lists the best matches. Names that begin with the text come first, then the more important and the nearer ones.
func (g *gazetteer) search(text string, from point, limit int) (out []found) {
	if lat, lon, ok := parsePosition(text); ok {
		return []found{{name: strings.TrimSpace(text), what: "position", at: worldPoint(lon, lat)}}
	}
	t := strings.TrimSpace(plainText(text))
	if t == "" {
		return nil
	}
	type hit struct {
		found
		class int
		far   float64
	}
	var hits []hit
	g.mu.Lock()
	for _, f := range g.all {
		if !strings.Contains(f.plain, t) {
			continue
		}
		class := 3
		if strings.Contains(f.plain, " "+t) {
			class = 2
		}
		for n := range strings.SplitSeq(f.plain, "/") { // at borders there are names in two languages
			if n = strings.TrimSpace(n); n == t {
				class = 0
			} else if strings.HasPrefix(n, t) {
				class = min(class, 1)
			}
		}
		hits = append(hits, hit{f, class, math.Hypot(f.at.x-from.x, f.at.y-from.y)})
	}
	g.mu.Unlock()
	slices.SortFunc(hits, func(a, b hit) int {
		return cmp.Or(a.class-b.class, cmp.Compare(math.Floor(a.rank), math.Floor(b.rank)), cmp.Compare(a.far, b.far), strings.Compare(a.name, b.name))
	})
	for _, h := range hits[:min(limit, len(hits))] {
		out = append(out, h.found)
	}
	return out
}

// worldPoint is the place of a position in units of worldZoom, and position the other way round.
func worldPoint(lon, lat float64) point {
	p := project(lon, lat)
	return point{p.x * worldSize, p.y * worldSize}
}

func position(p point) (lon, lat float64) {
	return (p.x/worldSize - 0.5) * 360, math.Atan(math.Sinh(math.Pi*(1-2*p.y/worldSize))) * 180 / math.Pi
}

// metres is the length of a unit of worldZoom at a place.
func metres(p point) float64 {
	_, lat := position(p)
	return 40075016.686 * math.Cos(lat*math.Pi/180) / worldSize
}
