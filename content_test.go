// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bytes"
	"reflect"
	"slices"
	"testing"

	"github.com/paulmach/orb/encoding/mvt"
	"github.com/paulmach/orb/geojson"
)

// checkEdit compares an edited tile with the original one: only unwanted objects may be missing.
func checkEdit(t *testing.T, c content, tile []byte, z int) (kept, dropped int) {
	t.Helper()
	out, err := c.edit(tile, z, false)
	if err != nil {
		t.Fatal(err)
	}
	was, err := mvt.Unmarshal(tile)
	if err != nil {
		t.Fatal(err)
	}
	is, err := mvt.Unmarshal(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range was {
		var want, got []*geojson.Feature
		for _, f := range l.Features {
			if c.drops(l.Name, f.Properties) {
				dropped++
			} else {
				want = append(want, f)
			}
		}
		for _, m := range is {
			if m.Name == l.Name {
				got = append(got, m.Features...)
				if m.Extent != l.Extent || m.Version != l.Version {
					t.Errorf("layer %s has changed", l.Name)
				}
			}
		}
		kept += len(want)
		if !slices.EqualFunc(want, got, func(a, b *geojson.Feature) bool { return reflect.DeepEqual(a, b) }) {
			t.Errorf("layer %s: %d objects of %d, want %d", l.Name, len(got), len(l.Features), len(want))
		}
	}
	return
}

func TestContent(t *testing.T) {
	ln := []line{{{0, 0}, {100, 50}}}
	put := func(l *layer, kind, detail, name string) {
		l.add([]prop{{"kind", kind}, {"kind_detail", detail}, {"name", name}}, ln)
	}
	roads, buildings, pois, water := newLayer("roads"), newLayer("buildings"), newLayer("pois"), newLayer("water")
	for _, r := range [][3]string{{"path", "path", "a"}, {"minor_road", "service", "b"}, {"path", "track", "c"}, {"minor_road", "residential", "d"},
		{"path", "footway", "a"}, {"major_road", "primary", "e"}, {"minor_road", "driveway", "d"}} {
		put(roads, r[0], r[1], r[2])
	}
	put(buildings, "building", "", "")
	put(buildings, "address", "", "12")
	put(pois, "shop", "", "bread")
	put(pois, "peak", "", "hill")
	put(water, "path", "path", "not a road")
	tile := slices.Concat(roads.encode(), buildings.encode(), pois.encode(), water.encode())
	for _, c := range []struct {
		without string
		dropped int
	}{{"", 0}, {"paths", 2}, {"tracks", 1}, {"service", 2}, {"pois", 1}, {"addresses", 1}, {"buildings", 2}, {"buildings, paths,service", 6}} {
		want, err := parseContent(c.without, "", false)
		if err != nil {
			t.Fatal(err)
		}
		if _, n := checkEdit(t, want, tile, 14); n != c.dropped {
			t.Errorf("%s: %d objects left out, want %d", c.without, n, c.dropped)
		}
	}
	all, _ := parseContent("buildings,paths", "", false)
	if out, _ := all.edit(tile, 14, false); bytes.Contains(out, []byte("buildings")) || bytes.Contains(out, []byte("footway")) || !bytes.Contains(out, []byte("residential")) {
		t.Error("texts of the objects left out are still there, or others are missing")
	}
	for _, a := range [][2]string{{"roads", ""}, {"paths,", ""}, {"", "yes"}} {
		if _, err := parseContent(a[0], a[1], true); err == nil {
			t.Error("accepted:", a)
		}
	}
	for n := range tile { // a damaged tile must not stop the program
		all.edit(tile[:n], 14, true)
	}
}

func TestThinTile(t *testing.T) {
	roads := newLayer("roads")
	for i := range 38 { // one unit is 4 units of the most detailed zoom here
		y := 10 + 20*float64(i)
		roads.add([]prop{{"kind", "path"}, {"kind_detail", "path"}}, []line{{{0, y}, {600, y}}})
	}
	roads.add([]prop{{"kind", "path"}, {"kind_detail", "path"}, {"name", "far"}}, []line{{{2000, 2000}, {4000, 2000}}})
	roads.add([]prop{{"kind", "path"}, {"kind_detail", "steps"}}, []line{{{3000, 100}, {3100, 100}}})
	roads.add([]prop{{"kind", "minor_road"}, {"kind_detail", "residential"}}, []line{{{0, 300}, {600, 300}}})
	c := content{thin: true}
	for _, v := range []struct {
		overview bool
		want     int
	}{{false, 41}, {true, 2}} {
		out, err := c.edit(roads.encode(), 13, v.overview)
		if err != nil {
			t.Fatal(err)
		}
		l, err := mvt.Unmarshal(out)
		if err != nil || len(l) != 1 || len(l[0].Features) != v.want {
			t.Errorf("overview %t: %v %v", v.overview, l, err)
		}
	}
}
