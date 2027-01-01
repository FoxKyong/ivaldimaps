// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/paulmach/orb"
	"github.com/paulmach/orb/encoding/mvt"
	"github.com/paulmach/osm"
)

func square(x, y, s float64) orb.MultiPolygon {
	return orb.MultiPolygon{orb.Bound{Min: orb.Point{x, y}, Max: orb.Point{x + s, y + s}}.ToPolygon()}
}

func TestBbox(t *testing.T) {
	m, err := parseBbox("15.35,50.6,15.95,50.85")
	if err != nil || m.Bound().Max != (orb.Point{15.95, 50.85}) {
		t.Fatal(m, err)
	}
	for _, s := range []string{"", "1,2,3", "a,b,c,d", "16,50,15,51", "15,51,16,50", "0,0,200,10", "0,-89,1,0", "NaN,1,2,3"} {
		if _, err := parseBbox(s); err == nil {
			t.Errorf("%q accepted", s)
		}
	}
}

func TestCovering(t *testing.T) {
	r := regions{{id: "europe", shape: square(0, 0, 40), size: 1600}, {id: "west", shape: square(0, 0, 10), size: 100},
		{id: "east", shape: square(10, 0, 10), size: 100}, {id: "far", shape: square(30, 30, 5), size: 25}}
	names := func(m orb.MultiPolygon) (out []string) {
		for _, i := range r.covering(m) {
			out = append(out, i.id)
		}
		slices.Sort(out)
		return
	}
	for _, c := range []struct {
		area orb.MultiPolygon
		want string
	}{{square(9, 1, 2), "east west"}, {square(1, 1, 1), "west"}, {square(50, 50, 1), ""}, {square(22, 2, 1), "europe"}} {
		if got := strings.Join(names(c.area), " "); got != c.want {
			t.Errorf("%v: %q, want %q", c.area.Bound(), got, c.want)
		}
	}
	if _, err := (regions{{id: "czech-republic", name: "Czech Republic"}}).find("czech"); err == nil || !strings.Contains(err.Error(), "czech-republic") {
		t.Error("no hint:", err)
	}
}

func TestClip(t *testing.T) {
	got := clip(line{{-10, 5}, {5, 5}, {5, 20}, {8, 20}, {8, 5}, {9, 5}}, 0, 0, 10, 10)
	want := []line{{{0, 5}, {5, 5}, {5, 10}}, {{8, 10}, {8, 5}, {9, 5}}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("got %v want %v", got, want)
	}
	if got := clip(line{{-5, 20}, {20, 20}}, 0, 0, 10, 10); got != nil {
		t.Error("outside:", got)
	}
}

func TestSimplify(t *testing.T) {
	got := simplify(line{{0, 0}, {5, 0.1}, {10, 0}, {10, 10}}, 1)
	if fmt.Sprint(got) != fmt.Sprint(line{{0, 0}, {10, 0}, {10, 10}}) {
		t.Error(got)
	}
	ring := simplify(line{{0, 0}, {10, 0}, {10, 10}, {0, 10}, {0, 0}}, 1)
	if len(ring) != 5 {
		t.Error("ring:", ring)
	}
}

func TestLayerIsReadByOthers(t *testing.T) {
	l := newLayer("hiking")
	l.add([]prop{{"color", "red"}, {"i", 0}}, []line{{{0, 0}, {10, 20}, {-5, 4100}}, {{7, 7}, {7.2, 7.1}}})
	l.add([]prop{{"color", "blue"}, {"i", -3}}, []line{{{1, 1}, {2, 2}}, {{5, 5}, {6, 5}}})
	l.add([]prop{{"color", "none"}}, []line{{{1, 1}, {1.1, 1}}}) // disappears
	m := newLayer("contours")
	m.add([]prop{{"ele", 1600}}, []line{{{0, 0}, {1, 1}}})
	ls, err := mvt.Unmarshal(append(l.encode(), m.encode()...))
	if err != nil || len(ls) != 2 || len(ls[0].Features) != 2 {
		t.Fatal(ls, err)
	}
	f := ls[0].Features
	if fmt.Sprint(f[0].Geometry) != "[[0 0] [10 20] [-5 4100]]" || f[0].Properties["color"] != "red" {
		t.Error(f[0])
	}
	if f[1].Geometry.GeoJSONType() != "MultiLineString" || f[1].Properties["i"] != float64(-3) {
		t.Error(f[1])
	}
	if ls[1].Features[0].Properties["ele"] != float64(1600) || newLayer("x").encode() != nil {
		t.Error(ls[1].Features[0])
	}
}

func TestTraceCone(t *testing.T) {
	const w = 101
	g := make([]float32, w*w)
	for i := range g {
		g[i] = float32(1000 - 10*math.Hypot(float64(i%w)-50.3, float64(i/w)-49.8))
	}
	n := map[int]int{}
	for _, c := range trace(g, w, 100) {
		n[c.ele]++
		r := float64(1000-c.ele) / 10
		for _, p := range c.pts {
			if d := math.Abs(math.Hypot(p.x-50.3, p.y-49.8) - r); d > 0.15 {
				t.Fatalf("line %d is %f away", c.ele, d)
			}
		}
		if r > 1 && r < 49 && (c.pts[0] != c.pts[len(c.pts)-1] || math.Abs(length(c.pts)/(2*math.Pi*r)-1) > .02) {
			t.Errorf("line %d is not a closed circle", c.ele)
		}
	}
	for e := 600; e <= 900; e += 100 {
		if n[e] != 1 {
			t.Errorf("%d lines at %d", n[e], e)
		}
	}
}

// Every inner end would be a hole in a line: lines may end only at the border of the grid.
func TestTraceHasNoLooseEnds(t *testing.T) {
	const w = 80
	g := make([]float32, w*w)
	s := uint32(7)
	for i := range g {
		s = s*1664525 + 1013904223
		g[i] = float32(s>>24)/2 - 60 // rough ground with values below zero, whole steps and saddles
		if i%3 == 0 {
			g[i] = float32(int(g[i]) / 10 * 10)
		}
	}
	for _, c := range trace(g, w, 10) {
		a, b := c.pts[0], c.pts[len(c.pts)-1]
		if a == b {
			continue
		}
		for _, p := range []point{a, b} {
			if p.x != 0 && p.y != 0 && p.x != w-1 && p.y != w-1 {
				t.Fatalf("line %d ends inside at %v", c.ele, p)
			}
		}
	}
}

func TestContourZooms(t *testing.T) {
	for e, want := range map[int]int{1600: 11, 1650: 12, 1610: 13, 0: 11, -50: 12} {
		if got := lowestZoom(e, 10); got != want {
			t.Errorf("%d: %d, want %d", e, got, want)
		}
	}
}

func TestMarks(t *testing.T) {
	if routeColor("Red:white:red_bar", "blue") != "red" || routeColor("", "Green") != "green" || routeColor("", "") != "none" {
		t.Error("colour")
	}
	a, b, c := route{3, "red", "x", "lwn"}, route{1, "blue", "y", "nwn"}, route{0, "red", "E3", "iwn"}
	if got := wayMarks([]route{a, b, c, a}); !slices.Equal(got, []route{c, b}) {
		t.Error(got)
	}
}

func TestJoinTrails(t *testing.T) {
	red, blue := []route{{color: "red"}}, []route{{color: "blue"}}
	got := joinTrails([]trail{{red, []osm.NodeID{1, 2, 3}}, {red, []osm.NodeID{5, 4, 3}}, {blue, []osm.NodeID{5, 6}},
		{red, []osm.NodeID{5, 7}}, {red, []osm.NodeID{7, 8}}, {red, []osm.NodeID{7, 9}}, {red, []osm.NodeID{20, 21}}, {red, []osm.NodeID{21, 20}}})
	var s []string
	for _, i := range got {
		n := slices.Clone(i.nodes)
		if n[0] > n[len(n)-1] {
			slices.Reverse(n)
		}
		s = append(s, fmt.Sprint(i.marks[0].color, n))
	}
	slices.Sort(s)
	if want := "blue[5 6] red[1 2 3 4 5 7] red[20 21 20] red[7 8] red[7 9]"; strings.Join(s, " ") != want {
		t.Errorf("got %v", s)
	}
}

func TestTileIDs(t *testing.T) {
	// from the PMTiles specification
	for _, c := range [][4]int{{0, 0, 0, 0}, {1, 0, 0, 1}, {1, 0, 1, 2}, {1, 1, 1, 3}, {1, 1, 0, 4}, {2, 0, 0, 5}, {12, 3423, 1763, 19078479}} {
		if got := tileID(c[0], c[1], c[2]); got != uint64(c[3]) {
			t.Errorf("%v: %d", c, got)
		}
	}
	for id := uint64(0); id < 90000; id++ {
		z, x, y := tileZXY(id)
		if tileID(z, x, y) != id || x < 0 || y < 0 || x >= 1<<z || y >= 1<<z {
			t.Fatal(id, z, x, y)
		}
		if z > 0 {
			if pz, px, py := tileZXY(parentID(id)); pz != z-1 || px != x/2 || py != y/2 {
				t.Fatal("parent of", id)
			}
		}
	}
}

// sampleMap writes a map with many different tiles, so that its directory needs leaves.
func sampleMap(t *testing.T, path string, zoom int) (cover, *store) {
	area := square(15, 50, 1)
	s, err := newStore(path + ".store")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.f.Close() })
	want, err := coverOf(area, zoom)
	if err != nil {
		t.Fatal(err)
	}
	noise := "" // hardly compressible, so that the lengths of the tiles differ
	for i := range 32 {
		noise += fmt.Sprintf("%x", md5.Sum([]byte{byte(i)}))
	}
	for id := range want {
		l := newLayer("hiking")
		r := int(id * 2654435761 >> 7 % 100003)
		l.add([]prop{{"n", r}, {"name", noise[r%700 : r%700+r%300]}}, []line{{{0, 0}, {float64(id % 97), 50}}})
		if id%50 < 9 { // a run of equal tiles
			l = newLayer("hiking")
			l.add([]prop{{"n", 1}}, []line{{{0, 0}, {5, 50}}})
		}
		if err := s.put(id, l.encode()); err != nil {
			t.Fatal(err)
		}
	}
	res, err := writeMap(context.Background(), path, nil, []*store{s}, describe(nil, "test", false, true, 11, 8, zoom), area, 3, nil)
	if err != nil || res.tiles != len(want) {
		t.Fatal(res, err)
	}
	return want, s
}

func sameTiles(t *testing.T, ids []uint64, got, want *store) {
	t.Helper()
	if len(got.at) != len(ids) {
		t.Fatalf("%d tiles, want %d", len(got.at), len(ids))
	}
	for _, id := range ids {
		b, _ := got.get(id)
		raw, err := unpack(b, compressGzip)
		if err != nil {
			t.Fatal(err)
		}
		if exp, _ := want.get(id); !bytes.Equal(raw, exp) {
			t.Fatal("tile differs:", id)
		}
	}
}

func TestMapFileAndFetch(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.pmtiles")
	want, src := sampleMap(t, path, 15)
	data, _ := os.ReadFile(path)
	h, err := readHeader(data)
	if err != nil || h.LeavesLength == 0 || h.Addressed != uint64(len(want)) || h.Entries >= h.Addressed || h.Contents >= h.Entries || h.DataOffset+h.DataLength != uint64(len(data)) {
		t.Fatalf("%+v %v", h, err)
	}
	if left, _ := filepath.Glob(path + ".part*"); len(left) > 0 {
		t.Error("left behind:", left)
	}

	var n atomic.Int32
	tag, breakAt := `"one"`, int32(3)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		k := n.Add(1)
		if k == breakAt {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("ETag", tag)
		if tag == "" && k > 1 {
			w.Header().Set("ETag", `"two"`)
		} else if tag == "" {
			w.Header().Set("ETag", `"one"`)
		}
		http.ServeContent(w, r, "x", start, bytes.NewReader(data))
	}))
	defer srv.Close()
	part, _ := coverOf(square(15.2, 50.2, .3), 15)
	for name, ids := range map[string][]uint64{"all": want.ids(0, 15), "one zoom of a part": part.ids(12, 12), "part": part.ids(0, 15)} {
		n.Store(0)
		out, _ := newStore(filepath.Join(dir, "out"))
		_, meta, err := fetch(context.Background(), "test", srv.URL, ids, out)
		if err != nil || meta["name"] != "test" {
			t.Fatal(name, meta, err)
		}
		sameTiles(t, ids, out, src)
		out.f.Close()
	}
	tag, breakAt = "", 0
	n.Store(0)
	out, _ := newStore(filepath.Join(dir, "out"))
	defer out.f.Close()
	if _, _, err := fetch(context.Background(), "test", srv.URL, want.ids(0, 15), out); !errors.Is(err, errReplaced) {
		t.Error("a replaced file was not noticed:", err)
	}
}

func TestDamagedDirectories(t *testing.T) {
	good := encodeEntries([]entry{{5, 0, 10, 1}, {6, 10, 20, 3}, {99, 0, 10, 1}})
	if es, err := decodeEntries(good, compressGzip); err != nil || fmt.Sprint(es) != "[{5 0 10 1} {6 10 20 3} {99 0 10 1}]" {
		t.Fatal(es, err)
	}
	raw, _ := unpack(good, compressGzip)
	for i := range raw {
		if _, err := decodeEntries(raw[:i], compressNone); err == nil {
			t.Error("cut directory accepted:", i)
		}
	}
	if _, err := decodeEntries([]byte("garbage"), compressGzip); err == nil {
		t.Error("garbage accepted")
	}
	for _, b := range [][]byte{nil, []byte("PMTiles"), make([]byte, 200)} {
		if _, err := readHeader(b); err == nil {
			t.Error("header accepted")
		}
	}
}

func TestAreaFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.geojson")
	ring := `[[[15,50],[16,50],[16,51],[15,50]]]`
	poly := `{"type":"Polygon","coordinates":` + ring + `}`
	for text, n := range map[string]int{
		poly: 1,
		`{"type":"MultiPolygon","coordinates":[` + ring + `,` + ring + `]}`: 2,
		`{"type":"Feature","properties":{},"geometry":` + poly + `}`:        1,
		`{"type":"FeatureCollection","features":[{"type":"Feature","properties":{},"geometry":` + poly + `},{"type":"Feature","properties":{},"geometry":` + poly + `}]}`: 2,
		`{"type":"Point","coordinates":[15,50]}`:                                   0,
		`{"type":"Polygon","coordinates":[[[1500,50],[16,50],[16,51],[1500,50]]]}`: 0,
		`{"type":"FeatureCollection","features":[]}`:                               0,
		"hello": 0, "": 0, "{}": 0,
	} {
		os.WriteFile(path, []byte(text), 0o644)
		m, err := areaFile(path)
		if len(m) != n || (err == nil) != (n > 0) {
			t.Errorf("%s: %d polygons, %v", text, len(m), err)
		}
	}
}

func TestDownloadContinues(t *testing.T) {
	data := bytes.Repeat([]byte("0123456789"), 5000)
	h := md5.Sum(data)
	sum := hex.EncodeToString(h[:])
	var ranges []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ranges = append(ranges, r.Header.Get("Range"))
		http.ServeContent(w, r, "x", start, bytes.NewReader(data))
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "x.osm.pbf")
	os.WriteFile(path+".part", data[:20000], 0o644)
	os.WriteFile(path+".part.md5", []byte(sum), 0o644)
	if err := download(context.Background(), srv.URL, sum, path); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, data) || ranges[0] != "bytes=20000-" {
		t.Error("not continued:", ranges)
	}
	os.WriteFile(path+".part", []byte("older version"), 0o644) // no note: must start again
	if err := download(context.Background(), srv.URL, sum, path); err != nil || ranges[1] != "" {
		t.Error(err, ranges)
	}
	if err := download(context.Background(), srv.URL, strings.Repeat("0", 32), path); err != errChecksum {
		t.Error("wrong checksum accepted:", err)
	}
}

func TestOptions(t *testing.T) {
	if o, err := parse([]string{"--bbox", "1,2,3,4", "-o", "dir/krk.pmtiles", "--layers", "base,hiking"}); err != nil || o.name != "krk" || o.contours || !o.base {
		t.Error(o, err)
	}
	if o, err := parse(strings.Fields("--region a -o a.IMG")); err != nil || !o.garmin {
		t.Error(o, err)
	}
	for _, a := range []string{"", "--region a", "--region a -o x.img --maxzoom 10", "--region a --bbox 1,2,3,4 -o x", "--region a -o x --layers foo", "--region a -o x --maxzoom 20",
		"--region a -o x --contour-step 7", "--region a -o x --jobs 0", "--region a -o x y", "--region a -o x.pmtiles --style contrast", "--region a -o x.img --style y", "--nonsense"} {
		if _, err := parse(strings.Fields(a)); err == nil {
			t.Errorf("%q accepted", a)
		}
	}
}

func TestRegionTree(t *testing.T) {
	r := regions{{id: "czechia", parent: "europe"}, {id: "europe"}, {id: "lost", parent: "gone"}, {id: "praha", parent: "czechia"}}
	var got []string
	r.tree(func(depth int, i region) { got = append(got, strings.Repeat(">", depth)+i.id) })
	if s := strings.Join(got, " "); s != "europe >czechia >>praha lost" {
		t.Error(s)
	}
}

func TestExamples(t *testing.T) {
	n := 0
	for ln := range strings.SplitSeq(examples+buildExample, "\n") {
		_, cmd, ok := strings.Cut(ln, "ivaldi ")
		if !ok || cmd == "help" {
			continue
		}
		if a, b, ok := strings.Cut(cmd, `"`); ok { // a quoted name is one argument
			name, rest, _ := strings.Cut(b, `"`)
			cmd = a + strings.ReplaceAll(name, " ", "_") + rest
		}
		f := strings.Fields(cmd)
		var err error
		switch f[0] {
		case "build":
			_, err = parse(f[1:])
		case "garmin":
			_, err = parseGarmin(f[1:])
		case "meshtastic":
			_, err = parseMeshtastic(f[1:])
		case "view":
			_, err = parseView(f[1:])
		case "regions":
		default:
			t.Errorf("unknown command in %q", ln)
		}
		if err != nil {
			t.Errorf("%q: %v", ln, err)
		}
		n++
	}
	if n != 12 {
		t.Errorf("%d examples", n)
	}
}
