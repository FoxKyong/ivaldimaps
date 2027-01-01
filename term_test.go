// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"fmt"
	"math"
	"math/rand/v2"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode"

	"github.com/paulmach/orb"
	"github.com/paulmach/orb/encoding/mvt"
	"github.com/paulmach/orb/geojson"
)

// termSample writes a map with all kinds of objects in every tile, zoom 7 to 14, around 15.25 E, 50.25 N.
func termSample(t *testing.T) *termApp {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sample.pmtiles")
	s, err := newStore(path + ".store")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.f.Close() })
	area := square(15, 50, 0.5)
	want, err := coverOf(area, 14)
	if err != nil {
		t.Fatal(err)
	}
	for id := range want {
		z, x, y := tileZXY(id)
		if z < 7 {
			continue
		}
		feature := func(g orb.Geometry, props ...any) *geojson.Feature {
			f := geojson.NewFeature(g)
			for i := 0; i < len(props); i += 2 {
				f.Properties[props[i].(string)] = props[i+1]
			}
			return f
		}
		layer := func(name string, fs ...*geojson.Feature) *mvt.Layer {
			return &mvt.Layer{Name: name, Version: 2, Extent: extent, Features: fs}
		}
		box := func(x0, y0, x1, y1 float64) orb.Ring {
			return orb.Ring{{x0, y0}, {x1, y0}, {x1, y1}, {x0, y1}, {x0, y0}}
		}
		n := fmt.Sprintf("%d %d", x, y)
		b, err := mvt.Marshal(mvt.Layers{
			layer("earth", feature(orb.Polygon{box(-64, -64, 4160, 4160)}, "kind", "earth")),
			layer("landuse", feature(orb.Polygon{box(0, 0, 2048, 4096), box(512, 512, 1024, 1024)}, "kind", "forest")),
			layer("water", feature(orb.Polygon{box(3000, 3000, 3900, 3900)}, "kind", "lake"), feature(orb.Point{3450, 3450}, "kind", "lake", "name", "Jezero "+n)),
			layer("roads", feature(orb.LineString{{-64, 2048}, {4160, 2048}}, "kind", "major_road", "name", "Dlouhá", "ref", "29", "is_bridge", true, "is_tunnel", false)),
			layer("hiking", feature(orb.LineString{{0, 0}, {4096, 4096}}, "color", "red", "i", 0, "n", 2), feature(orb.LineString{{0, 0}, {4096, 4096}}, "color", "blue", "i", 1, "n", 2)),
			layer("contours", feature(orb.LineString{{100, 3500}, {3900, 3600}}, "ele", 1250, "idx", 1)),
			layer("places", feature(orb.Point{1000, 1500}, "kind", "locality", "kind_detail", "village", "name", "Žďár "+n+"\x1b[2J", "population_rank", 4)),
			layer("pois", feature(orb.Point{2500, 700}, "kind", "peak", "name", "Śnieżka / Sněžka "+n, "elevation", 1603)),
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.put(id, squeeze(b)); err != nil {
			t.Fatal(err)
		}
	}
	// the store keeps what writeMap gets from the base map
	if _, err := writeMap(context.Background(), path, s, nil, describe(nil, "sample", true, true, 11, hikingMin, 14), area, 2, nil); err != nil {
		t.Fatal(err)
	}
	src, f, info, err := openView(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return newTermApp(src, info, 100, 31)
}

func screenText(a *termApp, cells []cell) string {
	var b strings.Builder
	for i, c := range cells {
		if c.r != 0 {
			b.WriteRune(c.r)
		}
		if (i+1)%a.cols == 0 {
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func typeKeys(a *termApp, text string) {
	keys, _ := parseKeys([]byte(text))
	for _, k := range keys {
		a.press(k)
	}
}

func TestTerminalMap(t *testing.T) {
	a := termSample(t)
	show := func() string {
		t.Helper()
		cells, err := a.draw()
		if err != nil || len(cells) != a.cols*a.rows {
			t.Fatal(len(cells), err)
		}
		return screenText(a, cells)
	}
	x0, y0, x1, y1 := a.box()
	if s := a.scale(); (x1-x0)*s > float64(a.cols*dotsWide) || (y1-y0)*s > float64((a.rows-1)*dotsHigh) || 4*(x1-x0)*s < float64(a.cols*dotsWide) && 4*(y1-y0)*s < float64(a.rows*dotsHigh) {
		t.Error("the whole map does not fill the screen: zoom", a.z)
	}
	typeKeys(a, strings.Repeat("+", 14-a.z))
	a.cols, a.rows = 180, 81
	s := show()
	for _, want := range []string{"Žďár", "▲ ", "Sněžka", "1603", "1250", "29", "Jezero", "zoom 14", "50.25", "N  15.25", "┼", "OpenStreetMap"} {
		if !strings.Contains(s, want) {
			t.Errorf("%q is missing in\n%s", want, s)
		}
	}
	// layers
	for i, gone := range map[string]string{"6": "Žďár", "2": "1250"} {
		typeKeys(a, i)
		if s := show(); strings.Contains(s, gone) {
			t.Errorf("%s did not switch off %s", i, gone)
		}
		typeKeys(a, i)
	}
	// zooming keeps what is under the mouse
	p := a.place(80, 5)
	a.press(key{"wheelup", 80, 5})
	if q := a.place(80, 5); math.Hypot(p.x-q.x, p.y-q.y)*a.scale() > 0.01 {
		t.Error(p, q)
	}
	a.press(key{"wheeldown", 80, 5})
	// dragging moves the map with the mouse
	p = a.place(40, 10)
	a.press(key{"press", 40, 10})
	a.press(key{"drag", 50, 12})
	a.press(key{"drag", 60, 15})
	a.press(key{"release", 60, 15})
	if q := a.place(60, 15); math.Hypot(p.x-q.x, p.y-q.y)*a.scale() > 0.01 || a.mode != modeMap {
		t.Error(p, q, a.mode)
	}
	// it never leaves the map
	typeKeys(a, strings.Repeat("H", 500)+strings.Repeat("K", 500))
	if a.at.x != x0 || a.at.y != y0 {
		t.Error(a.at, x0, y0)
	}
	typeKeys(a, strings.Repeat("+", 40))
	if a.z != closest {
		t.Error(a.z)
	}
	typeKeys(a, strings.Repeat("-", 40))
	if a.z != a.farthest() {
		t.Error(a.z)
	}
	// every state in all sizes
	a.names = &gazetteer{}
	for _, size := range [][2]int{{1, 1}, {23, 8}, {24, 8}, {40, 10}, {300, 90}} {
		a.cols, a.rows = size[0], size[1]
		for _, keys := range []string{"0", "++", "dt", "+++", "d", "?", "?v", "v\r", "\x1b[B\x1b[B", "\x1b", "/zd", "\x7f\x7f50,2 15,2\r", "q"} {
			typeKeys(a, keys)
			if keys == "\x1b" {
				a.press(key{name: "esc"})
			}
			show()
		}
	}
	if !a.quit {
		t.Error("q did not end it")
	}
}

func TestTerminalObjects(t *testing.T) {
	a := termSample(t)
	a.z = 14
	q := quad{14, 8884, 5551}
	x, y, _, _ := q.rect()
	unit := math.Ldexp(1, worldZoom-14)
	at := func(px, py float64) string {
		a.at, a.mode = point{x + px*unit, y + py*unit}, modeMap
		typeKeys(a, "\r")
		return strings.Join(a.objects, "\n")
	}
	if s := at(1500, 2048); !strings.Contains(s, "* Dlouhá\nroads › major road\n  is bridge: yes\n  ref: 29") || !strings.Contains(s, "* landuse › forest") || strings.Contains(s, "tunnel") {
		t.Error(s)
	}
	if s := at(2500, 700); !strings.HasPrefix(s, "* Śnieżka / Sněžka 8884 5551\npois › peak\n  elevation: 1603") {
		t.Error(s)
	}
	if s := at(3500, 1200); s != "" || a.message == "" || a.mode != modeMap {
		t.Error(s, a.message)
	}
	if s := at(3450, 3300); !strings.Contains(s, "* water › lake") {
		t.Error(s)
	}
	if s := at(768, 900); strings.Contains(s, "forest") {
		t.Error("inside of a hole:", s)
	}
}

func TestTerminalSearch(t *testing.T) {
	a := termSample(t)
	a.gather = func() { a.names.collect(context.Background(), a.src, func() {}) }
	typeKeys(a, "/SNEZKA 44")
	if len(a.hits) == 0 || !strings.HasPrefix(a.hits[0].name, "Śnieżka / Sněžka 44") || a.hits[0].what != "summit 1603 m" {
		t.Fatal(a.hits)
	}
	typeKeys(a, strings.Repeat("\x7f", 20)+"zdar\x1b[B\r")
	if a.mode != modeMap || !strings.HasPrefix(a.message, "Žďár") || a.z != 14 {
		t.Error(a.mode, a.message, a.z)
	}
	typeKeys(a, "/50.25, 15.3\r")
	if lon, lat := position(a.at); math.Abs(lon-15.3) > 1e-9 || math.Abs(lat-50.25) > 1e-9 {
		t.Error(lon, lat)
	}
	typeKeys(a, "/10 10\r")
	if a.mode != modeFind || !strings.Contains(a.message, "outside") {
		t.Error(a.message)
	}

	g := gazetteer{all: []found{
		{name: "Sněžka", plain: "snezka", rank: 35, at: point{1, 0}}, {name: "Malá Sněžka", plain: "mala snezka", rank: 34}, {name: "Sněžkaves", plain: "snezkaves", rank: 10},
		{name: "Śnieżka / Sněžka", plain: plainText("Śnieżka / Sněžka"), rank: 33.4, at: point{900, 0}}, {name: "Osněžka", plain: "osnezka", rank: 1},
	}}
	var got []string
	for _, h := range g.search(" Sněžka", point{}, 9) {
		got = append(got, h.name)
	}
	if want := []string{"Śnieżka / Sněžka", "Sněžka", "Sněžkaves", "Malá Sněžka", "Osněžka"}; !slices.Equal(got, want) {
		t.Error(got)
	}
	for _, c := range []struct {
		text     string
		lat, lon float64
		ok       bool
	}{{"50.736, 15.740", 50.736, 15.74, true}, {"50,736 15,74", 50.736, 15.74, true}, {"50.7N 15.7W", 50.7, -15.7, true}, {"-33.9 18.4", -33.9, 18.4, true},
		{"50.7° N, 15.7° E", 50.7, 15.7, true}, {"89 10", 0, 0, false}, {"15", 0, 0, false}, {"Praha 1", 0, 0, false}, {"10 200", 0, 0, false}} {
		if lat, lon, ok := parsePosition(c.text); ok != c.ok || ok && (lat != c.lat || lon != c.lon) {
			t.Error(c.text, lat, lon, ok)
		}
	}
}

func TestTurns(t *testing.T) {
	ln := line{{0, 0}, {7, 0}, {7, 13}, {30, 13}}
	sum := 0.0
	for i := range 3 {
		for _, p := range turns(ln, i, 3, 5) {
			if length(p) > 5.0001 {
				t.Error(i, p)
			}
			sum += length(p)
		}
	}
	if math.Abs(sum-43) > 1e-9 {
		t.Error(sum)
	}
	if p := turns(ln, 1, 2, 5); p[0][0] != (point{5, 0}) || p[0][1] != (point{7, 0}) || p[0][2] != (point{7, 3}) {
		t.Error(p[0])
	}
}

func TestInks(t *testing.T) {
	for _, k := range inks {
		seen := map[rune]bool{}
		for set := 1; set < 1<<(k.high*dotsWide); set++ {
			r := k.char(uint8(set))
			if seen[r] || r == ' ' || !unicode.IsPrint(r) && r < 0x1fb00 {
				t.Errorf("%s %x: %q", k.name, set, r)
			}
			seen[r] = true
		}
	}
	blocks := inks[1].char
	// by the names in Unicode: sextant-1, -6, -234, -23456, and the two halves
	for set, want := range map[uint8]rune{1: 0x1fb00, 0x20: 0x1fb1e, 0x0e: 0x1fb0d, 0x3e: 0x1fb3b, 0x15: '▌', 0x2a: '▐'} {
		if r := blocks(set); r != want {
			t.Errorf("%x: %x, want %x", set, r, want)
		}
	}
	if r := inks[0].char(0x81); r != 0x2881 {
		t.Errorf("%x", r)
	}
}

func TestTerminalKeys(t *testing.T) {
	all := "a\x1b[A\x1b[1;2C\x1bOB\x1b[5~\x1b[<0;10;5M\x1b[<32;11;5M\x1b[<0;11;5m\x1b[<65;3;4M\x1b[<35;3;4Mž\r\x7f\x03\x1b[Hq"
	want := []key{{name: "a"}, {name: "up"}, {name: "shift+right"}, {name: "down"}, {name: "pgup"}, {"press", 9, 4}, {"drag", 10, 4}, {"release", 10, 4},
		{"wheeldown", 2, 3}, {"other", 2, 3}, {name: "ž"}, {name: "enter"}, {name: "back"}, {name: "ctrl+c"}, {name: "home"}, {name: "q"}}
	for n := 1; n <= len(all); n++ { // in pieces of any size
		var keys []key
		var rest []byte
		for i := 0; i < len(all); i += n {
			var k []key
			k, rest = parseKeys(append(rest, all[i:min(len(all), i+n)]...))
			keys = append(keys, k...)
		}
		if !slices.Equal(keys, want) || len(rest) > 0 {
			t.Fatal(n, keys, rest)
		}
	}
	if k, rest := parseKeys([]byte{0x1b}); len(k) != 0 || len(rest) != 1 {
		t.Error("a single Esc may be the beginning of another key")
	}
	r := rand.New(rand.NewPCG(1, 2))
	some := []byte("\x1b[<;0159AMm~Oq\x00\xff\xc5")
	for range 20000 { // no input may hang or crash it
		b := make([]byte, r.IntN(12))
		for i := range b {
			b[i] = some[r.IntN(len(some))]
		}
		if _, rest := parseKeys(b); len(rest) > len(b) {
			t.Fatal(b)
		}
	}
}

func TestGlyphs(t *testing.T) {
	for in, want := range map[string]string{"a\x1b[2Jb": "a[2Jb", "Zˇ": "Zˇ", "Z\u030ca": "Ža", "a\u00a0b\nc": "a b c", "\u202eab\u009b": "ab", "東京": "東\x00京\x00"} {
		if got := string(glyphs(in)); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}

// The terminal of the test understands only what the program sends.
var codes = regexp.MustCompile(`^\x1b\[(\??)([0-9;]*)([A-Za-z])`)

func TestScreen(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	const cols, rows = 17, 6
	for _, full := range []bool{true, false} {
		s := &screen{full: full}
		s.resize(cols, rows)
		shown := make([]cell, cols*rows)
		cells := make([]cell, cols*rows)
		for i := range cells {
			cells[i] = cell{r: ' ', bg: 0x14181c}
		}
		for round := range 300 {
			next := slices.Clone(cells)
			for range r.IntN(12) { // some new texts
				y, text := r.IntN(rows), []rune([]string{"abc", "東京", "x", "ž東", "     "}[r.IntN(5)])
				x, fg, bg, bold := r.IntN(cols), []uint32{0xff0000, 0xffffff, 0x808080}[r.IntN(3)], []uint32{0x14181c, 0x17466e}[r.IntN(2)], r.IntN(2) == 0
				for _, c := range glyphs(string(text)) {
					if x < cols {
						next[y*cols+x] = cell{r: c, fg: fg, bg: bg, bold: bold}
					}
					x++
				}
			}
			for i := range next { // no halves of wide letters
				x := i % cols
				if isWide(next[i].r) && (x == cols-1 || next[i+1].r != 0) || next[i].r == 0 && (x == 0 || !isWide(next[i-1].r)) {
					next[i].r = '?'
				}
			}
			for i := 1; i < len(next); i++ {
				if next[i].r == 0 && !isWide(next[i-1].r) {
					next[i].r = '?'
				}
			}
			cells = next
			out := string(s.update(cells, darkTheme.near))
			x, y := 0, 0
			var pen cell
			for len(out) > 0 {
				if m := codes.FindStringSubmatch(out); m != nil {
					out = out[len(m[0]):]
					var n []int
					for p := range strings.SplitSeq(m[2], ";") {
						v, _ := strconv.Atoi(p)
						n = append(n, v)
					}
					switch m[1] + m[3] {
					case "H":
						y, x = n[0]-1, n[1]-1
					case "J":
						for i := range shown {
							shown[i] = cell{r: ' '}
						}
					case "m":
						for i := 0; i < len(n); i++ {
							switch {
							case n[i] == 1:
								pen.bold = true
							case n[i] == 22, n[i] == 0:
								pen.bold = false
							case n[i+1] == 2:
								c := uint32(n[i+2])<<16 | uint32(n[i+3])<<8 | uint32(n[i+4])
								if n[i] == 38 {
									pen.fg = c
								} else {
									pen.bg = c
								}
								i += 4
							case n[i+1] == 5:
								if n[i] == 38 {
									pen.fg = uint32(n[i+2])
								} else {
									pen.bg = uint32(n[i+2])
								}
								i += 2
							}
						}
					case "?h", "?l":
					default:
						t.Fatalf("unknown code %q", m[0])
					}
					continue
				}
				c := []rune(out)[0]
				out = out[len(string(c)):]
				pen.r = c
				shown[y*cols+x] = pen
				if x++; isWide(c) {
					shown[y*cols+x] = cell{fg: pen.fg, bg: pen.bg, bold: pen.bold}
					x++
				}
			}
			for i, c := range cells {
				got := shown[i]
				if !full {
					c.fg, c.bg = uint32(index256(c.fg)), map[uint32]uint32{0x14181c: 234, 0x17466e: 24}[c.bg]
				}
				if got.r != c.r || got.bg != c.bg || c.r != ' ' && c.r != 0 && (got.fg != c.fg || got.bold != c.bold) {
					t.Fatalf("round %d, cell %d, %d: %+v, want %+v", round, i%cols, i/cols, got, c)
				}
			}
		}
	}
	for c, want := range map[uint32]uint8{0: 16, 0xffffff: 231, 0xff0000: 196, 0x808080: 244, 0x5f87af: 67, 0x080808: 232} {
		if got := index256(c); got != want {
			t.Errorf("%06x: %d, want %d", c, got, want)
		}
	}
}

func TestTaste(t *testing.T) {
	file := filepath.Join(t.TempDir(), "sub", "terminal.json")
	if l := loadTaste(file); l.Light || l.Lines != nil {
		t.Error(l)
	}
	if err := (termTaste{true, map[string]string{"konsole": "dots"}}).save(file); err != nil {
		t.Fatal(err)
	}
	if l := loadTaste(file); !l.Light || l.Lines["konsole"] != "dots" {
		t.Error(l)
	}
	for _, e := range []string{"KONSOLE_VERSION", "TERM_PROGRAM", "TMUX"} {
		t.Setenv(e, "")
	}
	for term, want := range map[string]string{"xterm-256color": "coarse", "alacritty": "blocks", "xterm-kitty": "dots", "foot-extra": "dots", "tmux-256color": "coarse"} {
		t.Setenv("TERM", term)
		if got := usualLines(terminalName()); got != want || inkOf(got) < 0 {
			t.Error(term, got)
		}
	}
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("KONSOLE_VERSION", "261200")
	if got := usualLines(terminalName()); got != "blocks" {
		t.Error(got)
	}
	if inkOf("") >= 0 || inkOf("x") >= 0 {
		t.Error("unknown lines")
	}
}
