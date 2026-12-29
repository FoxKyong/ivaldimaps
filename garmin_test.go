// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// A small reader of Garmin maps, written after the specification and not after the writer.

type imgShape struct {
	group, kind, bits int
	label             string
	pts               [][2]int // longitude, latitude in map units
}

func imgFiles(t *testing.T, b []byte) map[string][]byte {
	t.Helper()
	if string(b[0x10:0x16]) != "DSKIMG" || string(b[0x41:0x47]) != "GARMIN" || b[0x1fe] != 0x55 || b[0x1ff] != 0xaa {
		t.Fatal("not a Garmin file")
	}
	block := 1 << (b[0x61] + b[0x62])
	if len(b)%block != 0 || int(le.Uint16(b[0x63:])) != len(b)/block {
		t.Fatal("size of the file does not match the header")
	}
	out := map[string][]byte{}
	sizes := map[string]int{}
	used := map[uint16]string{}
	dir := int(b[0x40]) * 512
	end := dir + 512
	for at := dir; at < end; at += 512 {
		e := b[at : at+512]
		if e[0] != 1 {
			continue
		}
		name := strings.TrimSpace(string(e[1:9])) + "." + strings.TrimSpace(string(e[9:12]))
		if e[17] == 0 {
			sizes[name] = int(le.Uint32(e[12:]))
			if name == "." {
				end = sizes[name]
			}
		}
		for i := 32; i < 512; i += 2 {
			n := le.Uint16(e[i:])
			if n == 0xffff {
				continue
			}
			if used[n] != "" {
				t.Fatalf("block %d belongs to %s and %s", n, used[n], name)
			}
			used[n] = name
			out[name] = append(out[name], b[int(n)*block:(int(n)+1)*block]...)
		}
	}
	if len(used) != len(b)/block {
		t.Errorf("%d of %d blocks are used", len(used), len(b)/block)
	}
	for n := range out {
		out[n] = out[n][:sizes[n]]
	}
	return out
}

func s24(b []byte) int { return int(int32(uint32(b[0])<<8|uint32(b[1])<<16|uint32(b[2])<<24) >> 8) }
func s16(b []byte) int { return int(int16(le.Uint16(b))) }

func unpackSteps(info byte, b []byte) (out [][2]int) {
	pos := 0
	bit := func() int { v := int(b[pos/8]>>(pos%8)) & 1; pos++; return v }
	num := func(n int) (v int) {
		for i := range n {
			v |= bit() << i
		}
		return
	}
	var width [2]int
	var sign [2]int
	for i := range 2 {
		base := int(info>>(4*i)) & 15
		width[i] = 2 + base
		if base > 9 {
			width[i] = 2 + 2*base - 9
		}
		if bit() == 1 {
			sign[i] = 1 - 2*bit()
		} else {
			width[i]++
		}
	}
	for pos+width[0]+width[1] <= 8*len(b) {
		var s [2]int
		for i := range 2 {
			v := num(width[i])
			if sign[i] != 0 {
				s[i] = v * sign[i]
				continue
			}
			for top := 1 << (width[i] - 1); ; v = num(width[i]) {
				if v == top { // continues in the next field
					s[i] += 1 - top
					continue
				}
				if v > top {
					v -= 2 * top
				}
				s[i] += v
				break
			}
		}
		if s != [2]int{} {
			out = append(out, s)
		}
	}
	return
}

func imgShapes(t *testing.T, files map[string][]byte, name string) (out []imgShape, levels []int) {
	t.Helper()
	tre, rgn, lbl := files[name+".TRE"], files[name+".RGN"], files[name+".LBL"]
	// Newer devices do not list maps with a shorter header.
	if n := le.Uint16(tre); n != 188 {
		t.Errorf("TRE header of %d bytes", n)
	}
	for i, v := range mapValues(le.Uint32(tre[0x74:])) {
		if got := le.Uint32(tre[0x9a+4*i:]); got != v {
			t.Errorf("check number %d is %08x, want %08x", i+1, got, v)
		}
	}
	if le.Uint32(tre[0xaa:]) != 0 {
		t.Error("the map is marked as locked")
	}
	part := func(b []byte, at int) []byte {
		off, n := le.Uint32(b[at:]), le.Uint32(b[at+4:])
		return b[off : off+n]
	}
	texts := part(lbl, 0x15)
	label := func(v int) string {
		b := texts[v&0x3fffff:]
		s, err := codepages[1].set.NewDecoder().Bytes(b[:bytes.IndexByte(b, 0)])
		if err != nil {
			t.Fatal(err)
		}
		return string(s)
	}
	north, east, south, west := s24(tre[0x15:]), s24(tre[0x18:]), s24(tre[0x1b:]), s24(tre[0x1e:])
	data, div := part(rgn, 0x15), part(tre, 0x29)
	lv := part(tre, 0x21)
	type sub struct{ off, flags, x, y, w, h, bits, next, level int }
	var subs []sub
	for i := 0; i < len(lv); i += 4 {
		levels = append(levels, int(lv[i+1]))
		for range le.Uint16(lv[i+2:]) {
			v := le.Uint32(div)
			s := sub{int(v & 0xfffffff), int(v >> 28), s24(div[4:]), s24(div[7:]), int(le.Uint16(div[10:])), int(le.Uint16(div[12:])), int(lv[i+1]), 0, i / 4}
			div = div[14:]
			if lv[i]&15 > 0 {
				s.next = int(le.Uint16(div))
				div = div[2:]
			}
			subs = append(subs, s)
		}
	}
	if int(le.Uint32(div)) != len(data) || len(div) != 4 {
		t.Fatal("subdivisions do not end where they should")
	}
	reached := map[int]bool{0: true}
	for i, s := range subs {
		if s.next == 0 {
			continue
		}
		for k := s.next - 1; ; k++ {
			if reached[k] || subs[k].level != s.level+1 {
				t.Fatalf("subdivision %d: wrong child %d", i+1, k+1)
			}
			reached[k] = true
			if subs[k].w&0x8000 != 0 {
				break
			}
		}
	}
	if len(reached) != len(subs) {
		t.Errorf("%d of %d subdivisions can be reached", len(reached), len(subs))
	}
	for i, s := range subs {
		end := len(data)
		if i+1 < len(subs) {
			end = subs[i+1].off
		}
		b := data[s.off:end]
		var gs []int
		for g := range 4 {
			if s.flags>>g&1 == 1 {
				gs = append(gs, g)
			}
		}
		shift := 24 - s.bits
		check := func(p [2]int) {
			slack := 2 << shift
			if p[0] < west-slack || p[0] > east+slack || p[1] < south-slack || p[1] > north+slack {
				t.Fatalf("point outside of the map: %v", p)
			}
			if w := (s.w&0x7fff + 1) << shift; p[0] < s.x-w || p[0] > s.x+w {
				t.Fatalf("point outside of its subdivision: %v", p)
			}
			if h := (s.h + 1) << shift; p[1] < s.y-h || p[1] > s.y+h {
				t.Fatalf("point outside of its subdivision: %v", p)
			}
		}
		at := 2 * max(0, len(gs)-1)
		for k, g := range gs {
			stop := len(b)
			if k+1 < len(gs) {
				stop = int(le.Uint16(b[2*k:]))
			}
			for at < stop {
				o := imgShape{group: g, bits: s.bits}
				info := int(b[at+1]) | int(b[at+2])<<8 | int(b[at+3])<<16
				o.label = label(info)
				o.kind = int(b[at])
				p := [2]int{s.x + s16(b[at+4:])<<shift, s.y + s16(b[at+6:])<<shift}
				check(p)
				o.pts = [][2]int{p}
				at += 8
				if g < 2 {
					o.kind <<= 8
					if info&0x800000 != 0 {
						o.kind |= int(b[at])
						at++
					}
				} else {
					n := int(b[at])
					at++
					if o.kind&0x80 != 0 {
						n |= int(b[at]) << 8
						at++
						o.kind &= 0x7f
					}
					for _, d := range unpackSteps(b[at], b[at+1:at+1+n]) {
						p[0] += d[0] << shift
						p[1] += d[1] << shift
						check(p)
						o.pts = append(o.pts, p)
					}
					at += 1 + n
				}
				out = append(out, o)
			}
			if at != stop {
				t.Fatal("group of objects does not end where it should")
			}
		}
	}
	return
}

func TestStepsOfTheSpecification(t *testing.T) {
	// Both examples are worked out in the description by John Mechalas. The last line of the second one has the two
	// numbers swapped there: the calculation above it gives -6 for the latitude.
	for _, c := range []struct {
		data string
		want [][2]int
	}{{"576d120a", [][2]int{{294, -80}}}, {"01ab7ab1", [][2]int{{-5, 2}, {-5, -1}, {-2, -6}}}} {
		b, _ := hex.DecodeString(c.data)
		got := unpackSteps(b[0], b[1:])
		if fmt.Sprint(got) != fmt.Sprint(c.want) {
			t.Errorf("%s: %v, want %v", c.data, got, c.want)
		}
		if again := packSteps(c.want); fmt.Sprint(unpackSteps(again[0], again[1:])) != fmt.Sprint(c.want) {
			t.Errorf("%v changed", c.want)
		}
	}
	if b := packSteps([][2]int{{294, -80}}); hex.EncodeToString(b) != "576d120a" {
		t.Errorf("packed as %x", b)
	}
}

func TestStepsRoundTrip(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for i := range 3000 {
		size := 1 << (i % 16)
		steps := make([][2]int, 1+r.Intn(40))
		for k := range steps {
			steps[k] = [2]int{r.Intn(size), 1 + r.Intn(size)}
			if i%3 > 0 && r.Intn(2) == 0 {
				steps[k][0] *= -1
			}
			if i%3 > 1 {
				steps[k][1] *= -1
			}
		}
		b := packSteps(steps)
		if got := unpackSteps(b[0], b[1:]); !slices.Equal(got, steps) {
			t.Fatalf("%v became %v", steps, got)
		}
	}
}

func TestJoinHoles(t *testing.T) {
	outer := line{{0, 0}, {100, 0}, {100, 100}, {0, 100}}
	holes := []line{{{10, 10}, {10, 30}, {30, 30}, {30, 10}}, {{50, 12}, {50, 28}, {70, 28}, {70, 12}}, {{40, 60}, {40, 80}, {60, 70}}}
	ring := joinHoles(outer, holes)
	inside := func(p point) bool { // even-odd rule
		in := false
		for i, b := range ring {
			a := ring[(i+len(ring)-1)%len(ring)]
			if a.y > p.y != (b.y > p.y) && p.x < a.x+(p.y-a.y)/(b.y-a.y)*(b.x-a.x) {
				in = !in
			}
		}
		return in
	}
	for _, c := range []struct {
		p    point
		want bool
	}{{point{20, 20.1}, false}, {point{60, 20.1}, false}, {point{45, 70.1}, false}, {point{40, 20.1}, true}, {point{85, 20.1}, true}, {point{5, 50.1}, true}, {point{120, 20.1}, false}} {
		if inside(c.p) != c.want {
			t.Errorf("%v: inside = %v", c.p, !c.want)
		}
	}
	area := 0.0
	for i, b := range ring {
		a := ring[(i+len(ring)-1)%len(ring)]
		area += (a.x*b.y - b.x*a.y) / 2
	}
	if want := 100.*100 - 20*20 - 20*16 - 20*20/2; math.Abs(math.Abs(area)-want) > 1e-6 {
		t.Errorf("area %v, want %v", area, want)
	}
}

func TestClipRingFitsTogether(t *testing.T) {
	ring := line{{0, 0}, {10, 3}, {7, 11}, {2, 9}}
	area := func(r line) (sum float64) {
		for i, b := range r {
			a := r[(i+len(r)-1)%len(r)]
			sum += (a.x*b.y - b.x*a.y) / 2
		}
		return
	}
	left, right := clipRing(ring, -5, -5, 5, 20), clipRing(ring, 5, -5, 20, 20)
	if l, r := area(left), area(right); l < 1 || r < 1 || math.Abs(l+r-area(ring)) > 1e-9 {
		t.Errorf("areas %v and %v, together %v", l, r, area(ring))
	}
	if clipRing(ring, 20, 20, 30, 30) != nil {
		t.Error("part outside")
	}
}

func TestTakeTurns(t *testing.T) {
	parts := takeTurns(line{{0, 0}, {25, 0}, {25, 25}}, []int{1, 2, 3}, 20)
	total := 0.0
	for i, p := range parts {
		if p.kind != i%3+1 || i > 0 && parts[i-1].pts[len(parts[i-1].pts)-1] != p.pts[0] {
			t.Errorf("part %d: %+v", i, p)
		}
		for k := 1; k < len(p.pts); k++ {
			total += math.Hypot(p.pts[k].x-p.pts[k-1].x, p.pts[k].y-p.pts[k-1].y)
		}
	}
	if len(parts) != 3 || math.Abs(total-50) > 1e-9 {
		t.Error(len(parts), total)
	}
}

func TestCodepages(t *testing.T) {
	latin2 := codepages[1]
	if s, lost := latin2.encode("Sněžka\u001f 1603"); s != "Sn\xec\x9eka  1603" || lost != 0 {
		t.Errorf("%q %d", s, lost)
	}
	if s, lost := codepages[0].encode("Łódź"); s != "L\xf3dz" || lost != 2 {
		t.Errorf("%q %d", s, lost)
	}
	if s, lost := latin2.encode("東京"); s != "" || lost != 2 {
		t.Errorf("%q %d", s, lost)
	}
}

func TestTypFile(t *testing.T) {
	for style := range garminStyles {
		t.Run(style, func(t *testing.T) { checkTyp(t, style) })
	}
}

func checkTyp(t *testing.T, style string) {
	looks := styledLines(style)
	b := typFile(2785, style, codepages[1], time.Now())
	part := func(at, size int) []byte { return b[le.Uint32(b[at:]):][:le.Uint32(b[at+4+size:])] }
	if le.Uint16(b[0x2f:]) != 2785 || le.Uint16(b[0x15:]) != 1250 {
		t.Error("wrong numbers")
	}
	for name, c := range map[string]struct{ table, data, count int }{"lines": {0x3d, 0x1f, len(looks)}, "areas": {0x47, 0x27, len(areaLooks)}} {
		table, data := part(c.table, 2), part(c.data, 0)
		if len(table) != 4*c.count {
			t.Errorf("%s: %d bytes for %d types", name, len(table), c.count)
		}
		last := -1 // a GPSMAP 67 finds the types only if they are sorted
		for i := 0; i < len(table); i += 4 {
			k, off := int(le.Uint16(table[i:])), int(le.Uint16(table[i+2:]))
			if k <= last || off >= len(data) {
				t.Errorf("%s: type %x after %x, offset %d", name, k>>5, last>>5, off)
				continue
			}
			last = k
			if name == "lines" {
				look := looks[slices.IndexFunc(looks, func(l lineLook) bool { return l.kind == k>>5 })]
				if want := bgr(nil, look.color); !bytes.Equal(data[off+2:off+5], want) {
					t.Errorf("line %x: % x, want % x", k>>5, data[off+2:off+5], want)
				}
			}
			if name == "areas" {
				look := areaLooks[slices.IndexFunc(areaLooks, func(a areaLook) bool { return a.kind == k>>5 })]
				if want := bgr([]byte{6}, look.color); !bytes.Equal(data[off:off+4], want) {
					t.Errorf("area %x: % x, want % x", k>>5, data[off:off+4], want)
				}
			}
		}
	}
	for level, want := range []int{0x16, 0x16, 0, 0} {
		if k, _ := lineKind("roads", map[string]any{"kind": "path", "kind_detail": "footway"}, level, true); k != want {
			t.Errorf("footway at level %d: type %x", level, k)
		}
	}
	for _, l := range looks {
		if l.kind > 0x3f {
			t.Errorf("line type %x", l.kind)
		}
		for _, r := range l.rows {
			if len(r) != 32 {
				t.Errorf("line type %x: a pattern has 32 pixels, not %d", l.kind, len(r))
			}
		}
	}
	drawn := func(kind int) bool {
		return slices.ContainsFunc(looks, func(l lineLook) bool { return l.kind == kind })
	}
	for a := 0x2c; a <= lineOther; a++ {
		if !drawn(a) || !drawn(a+farMark) {
			t.Errorf("mark %x has no look", a)
		}
		for b := a + 1; b <= lineOther; b++ {
			if k := pairLine(b, a); k > 0 && !drawn(k) || k == 0 && b < lineOther {
				t.Errorf("marks %x and %x: %x", a, b, k)
			}
		}
	}
}

func TestLargeImgFile(t *testing.T) {
	tmp, err := os.Create(filepath.Join(t.TempDir(), "parts"))
	if err != nil {
		t.Fatal(err)
	}
	defer tmp.Close()
	f := &imgFile{tmp: tmp}
	want := map[string][]byte{}
	r := rand.New(rand.NewSource(2))
	for i := range 40 {
		b := make([]byte, r.Intn(400000)*(i%3)) // some are empty, some need several entries of the directory
		r.Read(b)
		if err := f.add(subfile{fmt.Sprintf("%08d", i), "RGN", b}); err != nil {
			t.Fatal(err)
		}
		want[fmt.Sprintf("%08d.RGN", i)] = b
	}
	var out bytes.Buffer
	n, err := f.write(&out, "Test", time.Now())
	if err != nil || n != int64(out.Len()) {
		t.Fatal(n, out.Len(), err)
	}
	got := imgFiles(t, out.Bytes())
	for name, b := range want {
		if !bytes.Equal(got[name], b) {
			t.Errorf("%s differs", name)
		}
	}
}

// garminSample writes a map of one tile of zoom 12 with one object of each sort in every tile.
func garminSample(t *testing.T, dir string) string {
	t.Helper()
	s, err := newStore(filepath.Join(dir, "store"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.f.Close()
	bx, by := 2226, 1383 // in the mountains Krkonoše
	for z := 12; z <= 14; z++ {
		n := 1 << (z - 12)
		for i := range n * n {
			var b []byte
			l := newLayer("roads")
			// one road through the whole map, cut at every tile
			l.add([]prop{{"kind", "minor_road"}, {"name", "Dlouhá"}}, []line{{{-64, 2000}, {extent + 64, 2000}}})
			b = append(b, l.encode()...)
			l = newLayer("contours")
			l.add([]prop{{"ele", 1250}, {"idx", 1}}, []line{{{100, 100}, {900, 500}, {300, 900}}})
			b = append(b, l.encode()...)
			l = newLayer("hiking")
			way := []line{{{0, 0}, {extent, extent}}}
			for k, c := range []string{"red", "blue"} {
				l.add([]prop{{"color", c}, {"name", "x"}, {"network", "lwn"}, {"i", k}, {"n", 2}}, way)
			}
			b = append(b, l.encode()...)
			if err := s.put(tileID(z, bx*n+i%n, by*n+i/n), b); err != nil {
				t.Fatal(err)
			}
		}
	}
	x0, y0, x1, y1 := quad{12, bx, by}.rect()
	lat := func(y float64) float64 { return worldToUnits(point{0, y / worldSize}).y * 360 / mapUnits }
	lon := func(x float64) float64 { return x/worldSize*360 - 180 }
	area, err := parseBbox(fmt.Sprintf("%f,%f,%f,%f", lon(x0), lat(y1), lon(x1), lat(y0)))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "sample.pmtiles")
	if _, err := writeMap(context.Background(), path, nil, []*store{s}, describe(nil, "sample", true, true, 11, hikingMin, 14), area, 2, nil); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestGarminMap(t *testing.T) {
	dir := t.TempDir()
	in := garminSample(t, dir)
	o := garminOptions{in: in, out: filepath.Join(dir, "a.img"), name: "Zkouška", style: "standard", want: content{thin: true}, page: 1250, jobs: 2}
	if err := convertGarmin(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if err := convertGarmin(context.Background(), o); err == nil {
		t.Error("existing file replaced without --force")
	}
	b, err := os.ReadFile(o.out)
	if err != nil {
		t.Fatal(err)
	}
	files := imgFiles(t, b)
	var names []string
	for n := range files {
		if s, ok := strings.CutSuffix(n, ".TRE"); ok {
			names = append(names, s)
		}
	}
	if len(names) != 1 || len(files) != 6 {
		t.Fatal(len(files), names)
	}
	if !bytes.Contains(files["MAKEGMAP.MPS"], []byte("Zkou\x9aka\x00")) {
		t.Error("the name is missing")
	}
	if !bytes.Contains(files[names[0]+".LBL"], []byte("OpenStreetMap")) || !bytes.Contains(files[names[0]+".LBL"], []byte("Mapterhorn")) {
		t.Error("the credit is missing")
	}
	shapes, levels := imgShapes(t, files, names[0])
	if fmt.Sprint(levels) != "[19 20 22 24]" {
		t.Error("levels:", levels)
	}
	x0, y0, x1, y1 := quad{12, 2226, 1383}.rect()
	sw, ne := worldToUnits(point{x0 / worldSize, y1 / worldSize}), worldToUnits(point{x1 / worldSize, y0 / worldSize})
	length, area := map[string]float64{}, map[int]float64{}
	for _, s := range shapes {
		k := fmt.Sprintf("%d %x %s", s.bits, s.kind, s.label)
		if s.group == groupLines {
			for i := 1; i < len(s.pts); i++ {
				length[k] += math.Abs(float64(s.pts[i][0] - s.pts[i-1][0]))
			}
		}
		if s.group == groupAreas {
			area[s.bits] += float64(ringArea(s.pts))
		}
	}
	width := ne.x - sw.x
	for k, want := range map[string]float64{"24 6 Dlouhá": 4 * width, "22 6 Dlouhá": 2 * width, "20 6 Dlouhá": width, "24 31 ": 4 * width} {
		if math.Abs(length[k]-want) > 0.02*want {
			t.Errorf("%q: %.0f units, want %.0f", k, length[k], want)
		}
	}
	if length["24 22 4101"] == 0 {
		t.Error("no contour line of 1250 m = 4101 ft:", length)
	}
	for _, bits := range []int{20, 22, 24} {
		if want := width * (ne.y - sw.y); math.Abs(area[bits]-want) > 0.01*want {
			t.Errorf("level of %d bits: the background has %.0f, want %.0f", bits, area[bits], want)
		}
	}
	// the same map gives the same file, except for the time
	o.out, o.jobs = filepath.Join(dir, "b.img"), 1
	if err := convertGarmin(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	other, _ := os.ReadFile(o.out)
	if len(other) != len(b) {
		t.Error("another size with one job")
	}
}

func TestGarminRefuses(t *testing.T) {
	dir := t.TempDir()
	in := garminSample(t, dir)
	good, _ := os.ReadFile(in)
	for name, b := range map[string][]byte{"empty": nil, "text": []byte(strings.Repeat("x", 500)), "cut": good[:len(good)/2], "header only": good[:headerSize]} {
		path := filepath.Join(dir, "bad.pmtiles")
		if err := os.WriteFile(path, b, 0o644); err != nil {
			t.Fatal(err)
		}
		out := filepath.Join(dir, "bad.img")
		if err := convertGarmin(context.Background(), garminOptions{in: path, out: out, name: "x", style: "standard", want: content{thin: true}, jobs: 2}); err == nil {
			t.Errorf("%s: accepted", name)
		}
		left, _ := filepath.Glob(out + "*")
		if len(left) > 0 {
			t.Errorf("%s: left behind %v", name, left)
		}
	}
	for _, args := range [][]string{{}, {"a.pmtiles", "b"}, {"a.pmtiles", "--jobs", "0"}, {"--nonsense", "a.pmtiles"}, {"a.pmtiles", "--style", "x"}} {
		if _, err := parseGarmin(args); err == nil {
			t.Errorf("%v accepted", args)
		}
	}
	for _, args := range [][]string{{"dir/a.pmtiles", "--force"}, {"--force", "dir/a.pmtiles"}} {
		o, err := parseGarmin(args)
		if err != nil || o.in != "dir/a.pmtiles" || o.out != "dir/a.img" || o.name != "a" || !o.force {
			t.Errorf("%v: %+v %v", args, o, err)
		}
	}
}

func TestStyles(t *testing.T) {
	if o, err := parseGarmin([]string{"dir/a.pmtiles", "--style", "contrast"}); err != nil || o.out != "dir/a-contrast.img" || o.name != "a-contrast" || o.style != "contrast" {
		t.Errorf("%+v %v", o, err)
	}
	if o, err := parse(strings.Fields("--region a -o a.img --style contrast")); err != nil || o.style != "contrast" {
		t.Errorf("%+v %v", o, err)
	}
	if o, err := parse(strings.Fields("--region a -o a.img")); err != nil || o.style != "standard" {
		t.Errorf("%+v %v", o, err)
	}
	now := time.Now()
	if bytes.Equal(typFile(1, "standard", codepages[0], now), typFile(1, "contrast", codepages[0], now)) {
		t.Error("the styles are the same")
	}
}

// The numbers come from maps that Garmin devices accept.
func TestMapValues(t *testing.T) {
	for _, c := range []struct {
		id   uint32
		want [4]uint32
	}{
		{0x032ed5e4, [4]uint32{0x69e78e11, 0x94bf813e, 0x94038e10, 0x94038e10}},
		{0x032ed65c, [4]uint32{0xd1c625d0, 0x0b2628fd, 0x0b7a25df, 0x0b7a25df}},
		{0x01000000, [4]uint32{0x87777778, 0x87237877, 0x87777777, 0x87777777}},
		{0x01020000, [4]uint32{0xcbabbbbc, 0xcb57bcbd, 0xcbabbbbb, 0xcbabbbbb}},
		{0x0102c889, [4]uint32{0x0bace5cf, 0x43dfe6c0, 0x4323e5ce, 0x4323e5ce}},
		{0x01030000, [4]uint32{0x43833334, 0x433f3436, 0x43833333, 0x43833333}},
		{0x01040000, [4]uint32{0xba7aaaab, 0xba26abae, 0xba7aaaaa, 0xba7aaaaa}},
		{0x01050000, [4]uint32{0xed1dddde, 0xedc9ded2, 0xed1ddddd, 0xed1ddddd}},
		{0x01060000, [4]uint32{0xdc3ccccd, 0xdce8cdc2, 0xdc3ccccc, 0xdc3ccccc}},
		{0x01070000, [4]uint32{0x21711112, 0x212d1218, 0x21711111, 0x21711111}},
		{0x01077907, [4]uint32{0x9a78a772, 0x212da878, 0x2171a771, 0x2171a771}},
		{0x01080000, [4]uint32{0x0faffff0, 0x0f5bf0f7, 0x0fafffff, 0x0fafffff}},
	} {
		if got := mapValues(c.id); got != c.want {
			t.Errorf("%08x: %08x, want %08x", c.id, got, c.want)
		}
	}
}

func TestThinOut(t *testing.T) {
	var in []shape
	add := func(kind int, x0, y0, x1, y1 float64) {
		in = append(in, shape{kind: kind, pts: line{{x0, y0}, {x1, y1}}})
	}
	for i := range 8 { // a cemetery: eight paths, 120 units apart
		add(linePath, 10, 10+120*float64(i), 1000, 10+120*float64(i))
	}
	add(lineService, 500, 10, 500, 900)
	add(0x06, 0, 500, 1000, 500)          // a street
	add(0x2c, 0, 510, 1000, 510)          // a hiking mark
	add(linePath, 1000, 500, 9000, 500)   // a path that leads away
	add(linePath, 5000, 5000, 5000, 9000) // a path in a forest
	add(lineService, 5000, 9000, 6000, 9000)
	out := thinOut(in)
	if !slices.EqualFunc(out, in[9:], func(a, b shape) bool { return a.kind == b.kind && slices.Equal(a.pts, b.pts) }) {
		t.Errorf("%d of %d lines stay: %v", len(out), len(in), out)
	}
}
