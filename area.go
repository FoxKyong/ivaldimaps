// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/paulmach/orb"
	"github.com/paulmach/orb/geojson"
	"github.com/paulmach/orb/planar"
)

func parseBbox(text string) (orb.MultiPolygon, error) {
	f := strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == ' ' })
	var v [4]float64
	ok := len(f) == 4
	for i := 0; ok && i < 4; i++ {
		var err error
		v[i], err = strconv.ParseFloat(f[i], 64)
		ok = err == nil && !math.IsNaN(v[i])
	}
	if !ok {
		return nil, fmt.Errorf("--bbox needs four numbers: west,south,east,north")
	}
	if v[0] >= v[2] || v[1] >= v[3] || v[0] < -180 || v[2] > 180 || v[1] < -85 || v[3] > 85 {
		return nil, fmt.Errorf("--bbox must be west,south,east,north in degrees, west < east and south < north")
	}
	return orb.MultiPolygon{orb.Bound{Min: orb.Point{v[0], v[1]}, Max: orb.Point{v[2], v[3]}}.ToPolygon()}, nil
}

func areaFile(path string) (orb.MultiPolygon, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var shapes []orb.Geometry
	if fc, err := geojson.UnmarshalFeatureCollection(b); err == nil {
		for _, f := range fc.Features {
			shapes = append(shapes, f.Geometry)
		}
	} else if f, err := geojson.UnmarshalFeature(b); err == nil {
		shapes = append(shapes, f.Geometry)
	} else if g, err := geojson.UnmarshalGeometry(b); err == nil {
		shapes = append(shapes, g.Geometry())
	}
	var m orb.MultiPolygon
	for _, s := range shapes {
		switch g := s.(type) {
		case orb.Polygon:
			m = append(m, g)
		case orb.MultiPolygon:
			m = append(m, g...)
		default:
			m = nil
		}
		if m == nil {
			break
		}
	}
	m = slices.DeleteFunc(m, func(p orb.Polygon) bool { return len(p) == 0 || len(p[0]) < 4 })
	b2 := m.Bound()
	if len(m) == 0 || b2.Min[0] < -180 || b2.Max[0] > 180 || b2.Min[1] < -85 || b2.Max[1] > 85 {
		return nil, fmt.Errorf("%s: only GeoJSON polygons in degrees can be used as an area", path)
	}
	return m, nil
}

type region struct {
	id, name, parent, url string
	shape                 orb.MultiPolygon
	size                  float64
}

// regions is the Geofabrik index: outlines and links to OpenStreetMap extracts.
type regions []region

func parseRegions(b []byte) (regions, error) {
	var fc struct {
		Features []struct {
			Properties struct {
				ID, Name, Parent string
				URLs             struct{ PBF string }
			}
			Geometry *geojson.Geometry
		}
	}
	if err := json.Unmarshal(b, &fc); err != nil {
		return nil, fmt.Errorf("the list of regions is damaged: %w", err)
	}
	var out regions
	for _, f := range fc.Features {
		p := f.Properties
		if p.URLs.PBF == "" || f.Geometry == nil {
			continue
		}
		var m orb.MultiPolygon
		switch g := f.Geometry.Geometry().(type) {
		case orb.Polygon:
			m = orb.MultiPolygon{g}
		case orb.MultiPolygon:
			m = g
		default:
			continue
		}
		name := strings.ReplaceAll(p.Name, "<br />", " ") // in the Polish names
		out = append(out, region{p.ID, name, p.Parent, p.URLs.PBF, m, math.Abs(planar.Area(m))})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("the list of regions is empty")
	}
	slices.SortFunc(out, func(a, b region) int { return strings.Compare(a.id, b.id) })
	return out, nil
}

// search matches the name and the parent, so that a country lists its parts, too.
func (r regions) search(text string) (out regions) {
	t := strings.ToLower(text)
	for _, i := range r {
		if strings.Contains(i.id, t) || strings.Contains(strings.ToLower(i.name), t) || strings.Contains(i.parent, t) {
			out = append(out, i)
		}
	}
	return
}

// tree calls show for every region, a country before its parts.
func (r regions) tree(show func(depth int, i region)) {
	parts := map[string]regions{}
	known := map[string]bool{"": true}
	for _, i := range r {
		known[i.id] = true
	}
	for _, i := range r {
		if !known[i.parent] {
			i.parent = ""
		}
		parts[i.parent] = append(parts[i.parent], i)
	}
	var walk func(parent string, depth int)
	walk = func(parent string, depth int) {
		for _, i := range parts[parent] {
			show(depth, i)
			walk(i.id, depth+1)
		}
	}
	walk("", 0)
}

func (r regions) find(id string) (region, error) {
	for _, i := range r {
		if i.id == id {
			return i, nil
		}
	}
	var near []string
	for _, i := range r.search(id) {
		near = append(near, i.id)
	}
	hint := ""
	if len(near) > 0 {
		hint = "; similar: " + strings.Join(near[:min(8, len(near))], ", ")
	}
	return region{}, fmt.Errorf("unknown region '%s'%s", id, hint)
}

// covering returns the smallest extracts that together cover the area, e.g. two for a border region.
func (r regions) covering(area orb.MultiPolygon) (out regions) {
	const n = 60
	b := area.Bound()
	var open []orb.Point
	for i := range n * n {
		p := orb.Point{b.Min[0] + (float64(i%n)+.5)/n*(b.Max[0]-b.Min[0]), b.Min[1] + (float64(i/n)+.5)/n*(b.Max[1]-b.Min[1])}
		if planar.MultiPolygonContains(area, p) {
			open = append(open, p)
		}
	}
	few := len(open) / 500
	s := slices.Clone(r)
	slices.SortStableFunc(s, func(a, b region) int {
		switch {
		case a.size < b.size:
			return -1
		case a.size > b.size:
			return 1
		}
		return 0
	})
	for _, i := range s {
		if len(open) <= few {
			break
		}
		if !i.shape.Bound().Intersects(b) {
			continue
		}
		rest := slices.DeleteFunc(slices.Clone(open), func(p orb.Point) bool { return planar.MultiPolygonContains(i.shape, p) })
		if len(open)-len(rest) > few {
			out = append(out, i)
			open = rest
		}
	}
	return
}
