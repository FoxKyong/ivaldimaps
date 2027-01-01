// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bytes"
	"context"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func at(c *canvas, x, y int) uint32 {
	p := c.pix[3*(y*c.w+x):]
	return uint32(p[0])<<16 | uint32(p[1])<<8 | uint32(p[2])
}

func TestCanvas(t *testing.T) {
	c := newCanvas(40, 30)
	grey := func(x, y int) float64 { return float64(at(c, x, y)&255) / 255 }
	c.polygon(point{10.5, 5}, point{20, 5}, point{20, 10.25}, point{10.5, 10.25})
	c.polygon(point{12, 6}, point{12, 8}, point{15, 8}, point{15, 6}) // a hole goes the other way
	c.polygon(point{18, 5}, point{25, 5}, point{25, 9}, point{18, 9}) // both together are one area
	c.paint(0xffffff, 1)
	for _, v := range []struct {
		x, y int
		want float64
	}{{9, 6, 0}, {10, 6, 0.5}, {11, 6, 1}, {13, 7, 0}, {19, 7, 1}, {24, 8, 1}, {24, 9, 0}, {12, 10, 0.25}, {10, 10, 0.125}, {25, 6, 0}} {
		if got := grey(v.x, v.y); math.Abs(got-v.want) > 0.01 {
			t.Errorf("%d, %d: %.3f, want %.3f", v.x, v.y, got, v.want)
		}
	}
	// what reaches over the edges is cut off and leaves nothing for the next shape
	c.polygon(point{-50, -50}, point{90, -50}, point{90, 90}, point{-50, 90})
	c.paint(0x0000ff, 1)
	for _, p := range [][2]int{{0, 0}, {39, 29}, {39, 0}, {0, 29}, {20, 15}} {
		if at(c, p[0], p[1]) != 0x0000ff {
			t.Errorf("%v is not filled", p)
		}
	}
	c.paint(0xffffff, 1)
	if at(c, 20, 15) != 0x0000ff {
		t.Error("the shape was not forgotten")
	}
	// the area of a line is its length times its width, also around a corner and for thin lines
	for _, width := range []float64{0.6, 1, 3} {
		c.clear(0)
		c.stroke(line{{5, 5}, {25, 5}, {25, 20}}, width, 0, false)
		c.paint(0xffffff, 1)
		sum := 0.0
		for y := range 30 {
			for x := range 40 {
				sum += grey(x, y)
			}
		}
		if math.Abs(sum-35*width) > 1.5 && math.Abs(sum/35/width-1) > 0.12 {
			t.Errorf("width %g: area %.1f, want %.1f", width, sum, 35*width)
		}
	}
	if d := dashed(line{{0, 0}, {10, 0}}, []float64{3, 2}); len(d) != 2 || d[1][0].x != 5 || d[1][1].x != 8 {
		t.Error(d)
	}
}

func TestWords(t *testing.T) {
	w, err := newWriter()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"Žďár nad Sázavou", "Łódź", "Ægir", "Καβάλα", "Ясна-Гура", "Đồng Hới"} {
		if _, ok := w.word(s, 12, false); !ok {
			t.Error("letters are missing for", s)
		}
	}
	if _, ok := w.word("東京", 12, false); ok {
		t.Error("letters that are not in the font have to be refused, not drawn as boxes")
	}
	if l, ok := w.wrap("Nové Město na Moravě", 12, false, 80); !ok || len(l) != 2 {
		t.Error(len(l), "lines")
	}
}

func TestMeshtasticOptions(t *testing.T) {
	for _, c := range []struct {
		args []string
		file string // "": an error
	}{
		{[]string{"a/liberecky.pmtiles"}, "a/maps/liberecky/liberecky.pmtiles"},
		{[]string{"a/b.pmtiles", "-o", "/card", "--name", "My map", "--maxzoom", "16"}, "/card/maps/My map/My map.pmtiles"},
		{[]string{"a/moravskoslezsky-kraj-15.pmtiles"}, "a/maps/moravskoslezsky-kra/moravskoslezsky-kra.pmtiles"},
		{[]string{"a.pmtiles", "--name", "a name that is too long"}, ""},
		{[]string{"a.pmtiles", "--name", "../x"}, ""},
		{[]string{"a.pmtiles", "--maxzoom", "18"}, ""},
		{[]string{}, ""},
		{[]string{"a.pmtiles", "b.pmtiles"}, ""},
	} {
		o, err := parseMeshtastic(c.args)
		if (err != nil) != (c.file == "") || err == nil && o.file() != filepath.FromSlash(c.file) {
			t.Error(c.args, o.file(), err)
		}
	}
}

func TestMeshtastic(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "sample.pmtiles")
	want, _ := sampleMap(t, in, 9)
	o, err := parseMeshtastic([]string{in, "--maxzoom", "10", "--jobs", "3"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := convertMeshtastic(ctx, o); err != nil {
		t.Fatal(err)
	}
	if convertMeshtastic(ctx, o) == nil {
		t.Error("the file was replaced")
	}
	b, err := os.ReadFile(o.file())
	if err != nil {
		t.Fatal(err)
	}
	h, err := readHeader(b)
	if err != nil || h.TileType != typePng || h.TileComp != compressNone || h.Internal != compressGzip || h.MinZoom != 1 || h.MaxZoom != 10 {
		t.Fatal(h, err)
	}
	es, err := decodeEntries(b[h.RootOffset:h.RootOffset+h.RootLength], h.Internal)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range es {
		p, err := png.Decode(bytes.NewReader(b[h.DataOffset+e.off:][:e.length]))
		if err != nil || p.Bounds().Dx() != pictureSize || p.Bounds().Dy() != pictureSize {
			t.Fatal(e.id, err)
		}
		if b[h.DataOffset+e.off+24] != 8 { // bits of a pixel
			t.Error("not 8 bits:", e.id)
		}
		n += int(e.run)
	}
	expect := 4*len(want.ids(9, 9)) + len(want.ids(1, 9))
	if n != expect {
		t.Errorf("%d pictures, want %d", n, expect)
	}
	files, _ := os.ReadDir(filepath.Dir(o.file()))
	if len(files) != 1 {
		t.Error("temporary files were left:", files)
	}
	o.maxzoom, o.force = 12, true
	if convertMeshtastic(ctx, o) == nil {
		t.Error("a zoom far beyond the data was accepted")
	}
	stop, cancel := context.WithCancel(ctx)
	cancel()
	o.maxzoom = 9
	if convertMeshtastic(stop, o) == nil {
		t.Error("not stopped")
	}
}

// Names and lines go over the borders of tiles, so both sides have to fit together at the borders of sheets, too.
func TestSheetBorders(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.pmtiles")
	s, err := newStore(path + ".store")
	if err != nil {
		t.Fatal(err)
	}
	defer s.f.Close()
	box := square(15, 50, 1)
	want, _ := coverOf(box, 11)
	for id := range want {
		l := newLayer("hiking")
		l.add([]prop{{"color", "red"}, {"i", 0}, {"n", 1}}, []line{{{-buffer, 2000}, {extent + buffer, 2000}}})
		s.put(id, l.encode())
	}
	if _, err := writeMap(context.Background(), path, nil, []*store{s}, describe(nil, "a", false, true, 11, 8, 11), box, 2, nil); err != nil {
		t.Fatal(err)
	}
	src, f, err := openMap(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	w, _ := newWriter()
	q := quad{}
	for _, t := range src.blocks(9) {
		if _, ok := src.find(tileID(11, 4*t.x+4, 4*t.y)); ok && q.z == 0 { // one with a neighbour on the right
			if _, ok := src.find(tileID(11, 4*t.x+3, 4*t.y)); ok {
				q = t
			}
		}
	}
	if q.z == 0 {
		t.Fatal("no neighbours")
	}
	a, err := drawSheet(src, w, content{}, nil, q, 12)
	if err != nil {
		t.Fatal(err)
	}
	b, err := drawSheet(src, w, content{}, nil, quad{q.z, q.x + 1, q.y}, 12)
	if err != nil {
		t.Fatal(err)
	}
	for y := range 512 { // the upper tiles
		l, r := at(a.canvas, a.w-1, y), at(b.canvas, 0, y)
		if l != r || l != at(a.canvas, 700, y) {
			t.Fatalf("row %d: %06x and %06x, inside %06x", y, l, r, at(a.canvas, 700, y))
		}
	}
}
