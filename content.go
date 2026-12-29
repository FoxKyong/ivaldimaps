// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/paulmach/orb"
	"github.com/paulmach/orb/encoding/mvt"
)

// What a map contains: parts of the base map can be left out.

var contentParts = []string{"addresses", "buildings", "paths", "pois", "service", "tracks"}

type content struct {
	without map[string]bool
	thin    bool // fewer paths in the overviews
}

func parseContent(without, thin string, thinDefault bool) (c content, err error) {
	switch thin {
	case "":
		c.thin = thinDefault
	case "on":
		c.thin = true
	case "off":
	default:
		return c, errors.New("--thin-paths must be on or off")
	}
	if without == "" {
		return c, nil
	}
	c.without = map[string]bool{}
	for p := range strings.SplitSeq(without, ",") {
		p = strings.TrimSpace(p)
		if !slices.Contains(contentParts, p) {
			return c, fmt.Errorf("--without accepts only %s", strings.Join(contentParts, ", "))
		}
		c.without[p] = true
	}
	return c, nil
}

func (c content) list() string {
	var out []string
	for _, p := range contentParts {
		if c.without[p] {
			out = append(out, p)
		}
	}
	return strings.Join(out, ",")
}

// describe notes in the metadata what is missing.
func (c content) describe(meta map[string]any) {
	if l := c.list(); l != "" {
		meta["without"] = l
	}
	if c.without["buildings"] {
		layers, _ := meta["vector_layers"].([]any)
		meta["vector_layers"] = slices.DeleteFunc(layers, func(l any) bool {
			m, _ := l.(map[string]any)
			return m["id"] == "buildings"
		})
	}
}

func isService(detail string) bool {
	return detail == "service" || detail == "driveway" || detail == "parking_aisle"
}

// isFootway: ways that are dense in towns, parks and cemeteries.
func isFootway(detail string) bool {
	return detail == "footway" || detail == "steps" || detail == "alley" || detail == "corridor"
}

func isSummit(p map[string]any) bool {
	kind := propText(p["kind"])
	_, ele := number(p["elevation"]) // famous summits are often tagged as attractions
	return kind == "peak" || kind == "volcano" || kind == "hill" || kind == "attraction" && ele
}

// drops tells if an object of the base map is left out.
func (c content) drops(layer string, p map[string]any) bool {
	if len(c.without) == 0 {
		return false
	}
	switch layer {
	case "buildings":
		return c.without["buildings"] || c.without["addresses"] && propText(p["kind"]) == "address"
	case "pois":
		return c.without["pois"] && !isSummit(p)
	case "roads":
		detail := propText(p["kind_detail"])
		switch propText(p["kind"]) {
		case "path":
			if detail == "track" {
				return c.without["tracks"]
			}
			return c.without["paths"]
		case "minor_road":
			return c.without["service"] && isService(detail)
		}
	}
	return false
}

// dense finds lines that are mostly at places where such lines are so close to each other that an overview would
// show one dark area: in cemeteries, parks and on parking places. The lines are in units of worldZoom.
func dense(in []line) []bool {
	const cell = extent / 4 // about 200 m in Central Europe
	const limit = 4 * cell  // length of the lines in a cell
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
	for _, pts := range in {
		walk(pts, func(c [2]int, length float64) { total[c] += length })
	}
	out := make([]bool, len(in))
	for i, pts := range in {
		var all, close float64
		walk(pts, func(c [2]int, length float64) {
			all += length
			if total[c] > limit {
				close += length
			}
		})
		out[i] = close > all/2
	}
	return out
}

// edit leaves the unwanted objects out of a vector tile. overview: a zoom where paths are thinned out.
func (c content) edit(tile []byte, z int, overview bool) ([]byte, error) {
	thin := c.thin && overview
	if len(c.without) == 0 && !thin {
		return tile, nil
	}
	var out []byte
	err := eachField(tile, func(num, _ int, whole, data []byte) error {
		if num != 3 {
			out = append(out, whole...)
			return nil
		}
		name := ""
		if err := eachField(data, func(num, _ int, _, d []byte) error {
			if num == 1 {
				name = string(d)
			}
			return nil
		}); err != nil {
			return err
		}
		if name != "buildings" && name != "pois" && name != "roads" {
			out = append(out, whole...)
			return nil
		}
		ls, err := mvt.Unmarshal(whole)
		if err != nil {
			return err
		}
		if len(ls) != 1 {
			return errors.New("unexpected layer")
		}
		l := ls[0]
		drop := make([]bool, len(l.Features))
		var small []line
		var at []int
		scale := math.Ldexp(extent/float64(max(1, l.Extent)), worldZoom-z)
		for i, f := range l.Features {
			drop[i] = c.drops(name, f.Properties)
			if drop[i] || !thin || name != "roads" {
				continue
			}
			kind, detail := propText(f.Properties["kind"]), propText(f.Properties["kind_detail"])
			switch {
			case kind == "path" && isFootway(detail):
				drop[i] = true
			case kind == "path" && detail != "cycleway", kind == "minor_road" && isService(detail):
				var parts orb.MultiLineString
				switch g := f.Geometry.(type) {
				case orb.LineString:
					parts = orb.MultiLineString{g}
				case orb.MultiLineString:
					parts = g
				}
				for _, p := range parts {
					ln := make(line, len(p))
					for k, q := range p {
						ln[k] = point{q[0] * scale, q[1] * scale}
					}
					small, at = append(small, ln), append(at, i)
				}
			}
		}
		stays := map[int]bool{} // an object stays when one of its lines does
		for i, d := range dense(small) {
			stays[at[i]] = stays[at[i]] || !d
		}
		for i, s := range stays {
			drop[i] = !s
		}
		b, err := withoutFeatures(data, drop)
		if len(b) > 0 {
			out = field(out, 3, b)
		}
		return err
	})
	return out, err
}

var errTile = errors.New("damaged vector tile")

// eachField calls visit with the fields of a protocol buffers message; data is the content of those with a length.
func eachField(b []byte, visit func(num, typ int, whole, data []byte) error) error {
	for len(b) > 0 {
		k, n := binary.Uvarint(b)
		if n <= 0 {
			return errTile
		}
		end := n
		var data []byte
		switch k & 7 {
		case 0:
			_, m := binary.Uvarint(b[n:])
			if m <= 0 {
				return errTile
			}
			end += m
		case 1:
			end += 8
		case 2:
			l, m := binary.Uvarint(b[n:])
			if m <= 0 || l > uint64(len(b)-n-m) {
				return errTile
			}
			end += m + int(l)
			data = b[n+m : end]
		case 5:
			end += 4
		default:
			return errTile
		}
		if end > len(b) {
			return errTile
		}
		if err := visit(int(k>>3), int(k&7), b[:end], data); err != nil {
			return err
		}
		b = b[end:]
	}
	return nil
}

// withoutFeatures writes a layer again without some of its features, and without texts that nobody needs any more.
func withoutFeatures(layer []byte, drop []bool) ([]byte, error) {
	if !slices.Contains(drop, true) {
		return layer, nil
	}
	var head, feats, keyb, valb []byte
	var keys, vals [][]byte
	var kept [][]byte
	n := 0
	err := eachField(layer, func(num, _ int, whole, data []byte) error {
		switch num {
		case 2:
			if n >= len(drop) {
				return errTile
			}
			if !drop[n] {
				kept = append(kept, data)
			}
			n++
		case 3:
			keys = append(keys, whole)
		case 4:
			vals = append(vals, whole)
		default:
			head = append(head, whole...)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if n != len(drop) {
		return nil, errTile
	}
	if len(kept) == 0 {
		return nil, nil
	}
	renumber := func(old [][]byte, seen map[uint64]uint64, i uint64, out *[]byte) (uint64, error) {
		if i >= uint64(len(old)) {
			return 0, errTile
		}
		k, ok := seen[i]
		if !ok {
			k = uint64(len(seen))
			seen[i] = k
			*out = append(*out, old[i]...)
		}
		return k, nil
	}
	newKeys, newVals := map[uint64]uint64{}, map[uint64]uint64{}
	for _, f := range kept {
		var g []byte
		err := eachField(f, func(num, _ int, whole, data []byte) error {
			if num != 2 {
				g = append(g, whole...)
				return nil
			}
			var tags []byte
			for i := 0; len(data) > 0; i++ {
				v, m := binary.Uvarint(data)
				if m <= 0 {
					return errTile
				}
				data = data[m:]
				var err error
				if i%2 == 0 {
					v, err = renumber(keys, newKeys, v, &keyb)
				} else {
					v, err = renumber(vals, newVals, v, &valb)
				}
				if err != nil {
					return err
				}
				tags = binary.AppendUvarint(tags, v)
			}
			g = field(g, 2, tags)
			return nil
		})
		if err != nil {
			return nil, err
		}
		feats = field(feats, 2, g)
	}
	return slices.Concat(head, feats, keyb, valb), nil
}
