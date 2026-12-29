// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"math/bits"
	"os"
	"slices"
	"time"
)

// Writing of Garmin maps (.img) without routing and search. The format is not published by Garmin; this follows
// the descriptions "Garmin IMG format" by John Mechalas (https://sourceforge.net/projects/garmin-img/) and
// "Garmin Image (IMG) Subfiles File Format" by Herbert Oppmann (https://www.memotech.franken.de/FileFormats/).

const (
	maxPoints  = 250      // points of one line or outline
	maxObjects = 255      // lines or points of one subdivision
	maxSegment = 0xfff0   // bytes of one subdivision, the pointers inside have 16 bits
	maxData    = 0xfffff0 // bytes of all subdivisions of one map, the offsets have 24 bits
	maxLabels  = 0x3ffff0 // the offsets of labels have 22 bits
)

var errTooLarge = errors.New("too much data for one Garmin map")

var le = binary.LittleEndian

func u24(b []byte, v int) []byte { return append(b, byte(v), byte(v>>8), byte(v>>16)) }

// bitWriter fills bytes from the lowest bit.
type bitWriter struct {
	b []byte
	n int
}

func (w *bitWriter) put(v uint32, count int) {
	for i := range count {
		if w.n%8 == 0 {
			w.b = append(w.b, 0)
		}
		w.b[w.n/8] |= byte(v>>i&1) << (w.n % 8)
		w.n++
	}
}

// fieldWidth returns the code of the smallest field for numbers of the given number of bits, and its width.
func fieldWidth(need int) (code, width int) {
	for {
		width = 2 + code
		if code > 9 {
			width = 2*code - 7
		}
		if width >= need {
			return
		}
		code++
	}
}

// packSteps codes the steps between the points of a line: a byte with the widths, then the bits.
func packSteps(steps [][2]int) []byte {
	var neg, pos [2]bool
	var top [2]int
	for _, s := range steps {
		for i, v := range s {
			neg[i], pos[i] = neg[i] || v < 0, pos[i] || v > 0
			top[i] = max(top[i], v, -v)
		}
	}
	var w bitWriter
	var width [2]int
	var mixed [2]bool
	info := 0
	for i := range 2 {
		var code int
		code, width[i] = fieldWidth(bits.Len(uint(top[i])))
		info |= code << (4 * i)
		switch mixed[i] = neg[i] && pos[i]; {
		case mixed[i]:
			w.put(0, 1)
			width[i]++ // the sign
		case neg[i]:
			w.put(3, 2)
		default:
			w.put(1, 2)
		}
	}
	for _, s := range steps {
		for i, v := range s {
			if v < 0 && !mixed[i] {
				v = -v
			}
			w.put(uint32(v), width[i]) // negative numbers as two's complement
		}
	}
	return append([]byte{byte(info)}, w.b...)
}

// labels is the table of texts; every text is stored once.
type labels struct {
	b  []byte
	at map[string]int
}

func newLabels() *labels { return &labels{b: []byte{0}, at: map[string]int{"": 0}} }

func (l *labels) add(s string) int {
	i, ok := l.at[s]
	if !ok {
		i = len(l.b)
		l.at[s] = i
		l.b = append(append(l.b, s...), 0)
	}
	return i
}

const (
	groupPoints = iota // without places
	groupPlaces
	groupLines
	groupAreas
	groups
)

// subdivision is a rectangle of the map at one level with the objects in it.
type subdivision struct {
	x, y, w, h int // centre in map units, half of the size in units of the level
	group      [groups][]byte
	count      [groups]int
	children   []*subdivision
	number     int
}

func (s *subdivision) size() (n int) {
	for _, g := range s.group {
		n += 2 + len(g)
	}
	return
}

func (s *subdivision) full() bool {
	return s.size() > maxSegment || s.count[groupPoints] > maxObjects || s.count[groupPlaces] > maxObjects || s.count[groupLines] > maxObjects
}

// addPoint: kind is the type in the upper byte and the subtype in the lower one; x, y are relative to the centre.
func (s *subdivision) addPoint(kind, label, x, y int) {
	g := groupPoints
	if kind>>8 <= 0x11 {
		g = groupPlaces
	}
	if kind&0xff != 0 {
		label |= 0x800000
	}
	b := u24(append(s.group[g], byte(kind>>8)), label)
	b = le.AppendUint16(le.AppendUint16(b, uint16(x)), uint16(y))
	if kind&0xff != 0 {
		b = append(b, byte(kind))
	}
	s.group[g] = b
	s.count[g]++
}

// addShape adds a line or an area of at most maxPoints points; equal points must not follow each other.
func (s *subdivision) addShape(group, kind, label int, pts [][2]int) {
	steps := make([][2]int, len(pts)-1)
	for i := range steps {
		steps[i] = [2]int{pts[i+1][0] - pts[i][0], pts[i+1][1] - pts[i][1]}
	}
	data := packSteps(steps)
	long := len(data)-1 > 0xff
	if long {
		kind |= 0x80
	}
	b := u24(append(s.group[group], byte(kind)), label)
	b = le.AppendUint16(le.AppendUint16(b, uint16(pts[0][0])), uint16(pts[0][1]))
	if long {
		b = le.AppendUint16(b, uint16(len(data)-1))
	} else {
		b = append(b, byte(len(data)-1))
	}
	s.group[group] = append(b, data...)
	s.count[group]++
}

// segment returns the data of the subdivision and the flags of the groups in it.
func (s *subdivision) segment() (b []byte, flags uint32) {
	var used []int
	for g := range groups {
		if len(s.group[g]) > 0 {
			used = append(used, g)
			flags |= 1 << (28 + g)
		}
	}
	at := 2 * max(0, len(used)-1)
	for i, g := range used {
		if i > 0 {
			b = le.AppendUint16(b, uint16(at))
		}
		at += len(s.group[g])
	}
	for _, g := range used {
		b = append(b, s.group[g]...)
	}
	return
}

type subfile struct {
	name, ext string
	data      []byte
}

func commonHeader(size int, ext string, now time.Time) []byte {
	b := le.AppendUint16(nil, uint16(size))
	b = append(b, "GARMIN "+ext...)
	b = append(b, 1, 0)
	b = le.AppendUint16(b, uint16(now.Year()))
	return append(b, byte(now.Month()), byte(now.Day()), byte(now.Hour()), byte(now.Minute()), byte(now.Second()))
}

// tile is one map of the file: levels from the least detailed one, each with its subdivisions.
type garminTile struct {
	id                       int
	north, east, south, west int
	bits                     []int // coordinates of each level, the most detailed one last
	top                      *subdivision
	labels                   *labels
	page                     *codepage
	credit                   string
	kinds                    [groups]map[int]int // type of object: least detailed level with it, 0 is the most detailed
}

// encode returns the subfiles RGN, TRE and LBL.
func (t *garminTile) encode(now time.Time) ([]subfile, error) {
	name := fmt.Sprintf("%08d", t.id)
	section := func(b []byte, off, n int) []byte { return le.AppendUint32(le.AppendUint32(b, uint32(off)), uint32(n)) }

	levels := [][]*subdivision{{t.top}}
	for i := 1; i < len(t.bits); i++ {
		var next []*subdivision
		for _, s := range levels[i-1] {
			next = append(next, s.children...)
		}
		levels = append(levels, next)
	}
	number := 1
	for _, l := range levels {
		for _, s := range l {
			s.number = number
			number++
		}
	}
	if number > 0xffff {
		return nil, errTooLarge
	}
	var levelData, divisions, data []byte
	for i, l := range levels {
		zoom := len(levels) - 1 - i
		first := byte(zoom)
		if i == 0 {
			first |= 0x80 // only an entry to the levels below
		}
		levelData = append(levelData, first, byte(t.bits[i]))
		levelData = le.AppendUint16(levelData, uint16(len(l)))
		last := map[*subdivision]bool{t.top: true}
		if i > 0 {
			for _, p := range levels[i-1] {
				last[p.children[len(p.children)-1]] = true
			}
		}
		for _, s := range l {
			b, flags := s.segment()
			if len(data) > maxData {
				return nil, errTooLarge
			}
			divisions = le.AppendUint32(divisions, flags|uint32(len(data)))
			divisions = u24(u24(divisions, s.x), s.y)
			w := uint16(s.w)
			if last[s] {
				w |= 0x8000
			}
			divisions = le.AppendUint16(le.AppendUint16(divisions, w), uint16(s.h))
			if zoom > 0 {
				divisions = le.AppendUint16(divisions, uint16(s.children[0].number))
			}
			data = append(data, b...)
		}
	}
	divisions = le.AppendUint32(divisions, uint32(len(data)))

	rgn := section(commonHeader(29, "RGN", now), 29, len(data))
	rgn = append(rgn, data...)

	credit := u24(nil, t.labels.add(t.credit))
	overview := func(points bool, groups ...int) (b []byte) {
		all := map[int]int{}
		for _, g := range groups {
			for k, l := range t.kinds[g] {
				all[k] = max(all[k], l)
			}
		}
		var keys []int
		for k := range all {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			if points {
				b = append(b, byte(k>>8), byte(all[k]), byte(k))
			} else {
				b = append(b, byte(k), byte(all[k]))
			}
		}
		return
	}
	about := append([]byte(t.credit), 0)
	const treHeader = 188 // a GPSMAP 67 does not list maps with the older header of 120 bytes
	tre := commonHeader(treHeader, "TRE", now)
	tre = u24(u24(u24(u24(tre, t.north), t.east), t.south), t.west)
	body := about
	add := func(b []byte) {
		tre = section(tre, treHeader+len(body), len(b))
		body = append(body, b...)
	}
	add(levelData)
	add(divisions)
	add(credit)
	tre = le.AppendUint16(tre, 3)
	tre = append(tre, 0, 0, 0, 0, 1, 31, 0, 0, 1, 3, 0x11, 0, 1, 0, 0) // display priority 31: above the maps of Garmin, which have up to 30
	add(overview(false, groupLines))
	tre = append(tre, 2, 0, 0, 0, 0, 0)
	add(overview(false, groupAreas))
	tre = append(tre, 2, 0, 0, 0, 0, 0)
	add(overview(true, groupPoints, groupPlaces))
	tre = append(tre, 3, 0, 0, 0, 0, 0)
	tre = le.AppendUint32(tre, uint32(t.id))
	tre = le.AppendUint32(tre, 0)
	tre = append(section(tre, treHeader+len(body), 0), 0, 0, 7, 6, 0, 0) // no objects with extended types
	tre = append(section(tre, treHeader+len(body), 0), 4, 0, 0, 0, 0, 0, 0, 0)
	for _, v := range mapValues(uint32(t.id)) {
		tre = le.AppendUint32(tre, v)
	}
	tre = append(tre, make([]byte, treHeader-len(tre))...) // not locked, no further section
	tre = append(tre, body...)

	if len(t.labels.b) > maxLabels {
		return nil, errTooLarge
	}
	const lblHeader = 196
	sort := append([]byte(t.page.sort), 0)
	texts := lblHeader + len(sort)
	end := texts + len(t.labels.b)
	lbl := section(commonHeader(lblHeader, "LBL", now), texts, len(t.labels.b))
	lbl = append(lbl, 0, 9)                                       // offsets are not multiplied, 8 bits per character
	for i, size := range []uint16{3, 5, 5, 4, 0, 4, 3, 6, 5, 3} { // countries, regions and so on: all empty
		lbl = section(lbl, end, 0)
		if i != 4 {
			lbl = le.AppendUint16(lbl, size)
		}
		lbl = append(lbl, 0, 0, 0, 0)
		if i == 4 {
			lbl = append(lbl, 0)
		}
	}
	lbl = le.AppendUint16(lbl, uint16(t.page.number))
	lbl = le.AppendUint16(lbl, uint16(t.page.id))
	lbl = le.AppendUint16(lbl, 0x8002)
	lbl = section(lbl, lblHeader, len(sort))
	lbl = section(lbl, end, 0)
	lbl = append(lbl, 0, 0, 0, 0)
	lbl = append(append(lbl, sort...), t.labels.b...)
	if len(rgn) < 29 || len(tre) < treHeader || len(lbl) != end {
		return nil, errors.New("internal error: wrong header of a Garmin map")
	}
	return []subfile{{name, "RGN", rgn}, {name, "TRE", tre}, {name, "LBL", lbl}}, nil
}

// mapValues returns the four check numbers of a map in its TRE header. They depend only on the map ID.
// The rule was found by comparing the numbers of about 600 maps.
func mapValues(id uint32) (v [4]uint32) {
	digits := [16]uint32{0, 1, 15, 5, 13, 4, 7, 6, 11, 9, 14, 8, 2, 10, 12, 3}
	shifts := [16]uint32{6, 7, 5, 11, 3, 10, 13, 12, 1, 15, 4, 14, 8, 0, 2, 9}
	digit := func(k int) uint32 { return id >> (4 * k) & 15 }
	shift := shifts[(digit(0)+digit(2)+digit(4)+digit(6))&15]
	extra := [2][8]uint32{
		{1, 0, 0, 0, digit(0), digit(1), digit(2), digit(3)},
		{digit(4), digit(5), digit(6), digit(7), 12, 11, 0, 0},
	}
	for k := range 8 {
		d := digits[digit(k^1)] + shift
		for i := range v {
			n := d
			if i < 2 {
				n += extra[i][k]
			}
			v[i] |= (n & 15) << (4 * k)
		}
	}
	return
}

// mpsFile lists the maps of the file.
func mpsFile(family int, name string, tiles []int) []byte {
	var b []byte
	record := func(kind byte, data []byte) {
		b = le.AppendUint16(append(b, kind), uint16(len(data)))
		b = append(b, data...)
	}
	ids := func() []byte { return le.AppendUint16(le.AppendUint16(nil, 1), uint16(family)) } // product, family
	for _, id := range tiles {
		r := le.AppendUint32(ids(), uint32(id))
		r = append(r, name+"\x00"+name+"\x00"+fmt.Sprintf("%08d", id)+"\x00"...)
		record('L', append(le.AppendUint32(r, uint32(id)), 0, 0, 0, 0))
	}
	record('F', append(append(ids(), name...), 0))
	record('V', append([]byte(name), 0, 0))
	return b
}

// imgFile collects the subfiles in a temporary file: their sizes have to be known before the directory is written.
type imgFile struct {
	tmp   *os.File
	end   int64
	files []imgEntry
}

type imgEntry struct {
	name, ext string
	at, size  int64
}

func (f *imgFile) add(s subfile) error {
	if _, err := f.tmp.WriteAt(s.data, f.end); err != nil {
		return err
	}
	f.files = append(f.files, imgEntry{s.name, s.ext, f.end, int64(len(s.data))})
	f.end += int64(len(s.data))
	return nil
}

const (
	sector       = 512
	extentBlocks = 240 // blocks in one entry of the directory
	imgLimit     = 1<<32 - 1
)

// write puts the container together. title must have only characters of one byte.
func (f *imgFile) write(w io.Writer, title string, now time.Time) (int64, error) {
	files := slices.Clone(f.files)
	order := func(e imgEntry) int { return slices.Index([]string{"MPS", "TYP"}, e.ext) } // these two first
	slices.SortStableFunc(files, func(a, b imgEntry) int { return -cmp.Compare(order(a), order(b)) })
	up := func(a, b int64) int64 { return (a + b - 1) / b }
	var exp int
	var block, front, total int64
	for exp = 2; ; exp++ { // blocks of 2 kB or more; their numbers have 16 bits
		block = sector << exp
		entries := int64(0)
		total = 0
		for _, e := range files {
			n := up(e.size, block)
			total += n
			entries += max(1, up(n, extentBlocks))
		}
		front = 1
		for { // the directory describes itself, too
			need := up((2+entries+up(front, extentBlocks))*sector, block)
			if need <= front {
				break
			}
			front = need
		}
		total += front
		if total < 0xfff0 {
			break
		}
		if exp == 7 {
			return 0, errors.New("the map is too large for a Garmin file (4 GB); choose a smaller area or fewer layers")
		}
	}
	if total*block > imgLimit {
		return 0, errors.New("the map is too large for a Garmin file (4 GB); choose a smaller area or fewer layers")
	}

	h := make([]byte, 2*sector)
	stamp := func(at int) {
		le.PutUint16(h[at:], uint16(now.Year()))
		copy(h[at+2:], []byte{byte(now.Month()), byte(now.Day()), byte(now.Hour()), byte(now.Minute()), byte(now.Second())})
	}
	const heads, sectors = 256, 32
	cylinders := max(32, up(total*block, heads*sectors*sector))
	h[8] = 1
	h[0xa], h[0xb] = byte(now.Month()), byte(now.Year()-1900)
	copy(h[0x10:], "DSKIMG")
	le.PutUint16(h[0x16:], sector)
	le.PutUint16(h[0x18:], sectors)
	le.PutUint16(h[0x1a:], heads)
	le.PutUint16(h[0x1c:], uint16(cylinders))
	stamp(0x39)
	h[0x40] = 2 // sector of the directory
	copy(h[0x41:], "GARMIN\x00")
	text := []byte(title + string(bytes.Repeat([]byte{' '}, 50)))[:50]
	copy(h[0x49:], text[:20])
	copy(h[0x65:], text[20:])
	le.PutUint16(h[0x5d:], heads)
	le.PutUint16(h[0x5f:], sectors)
	h[0x61], h[0x62] = 9, byte(exp)
	le.PutUint16(h[0x63:], uint16(total))
	last := total*block/sector - 1
	c := last / (heads * sectors)
	copy(h[0x1be:], []byte{0, 0, 1, 0, 0, byte(last / sectors % heads), byte(last%sectors + 1 | c>>8<<6), byte(c)})
	le.PutUint32(h[0x1ca:], uint32(last+1))
	h[0x1fe], h[0x1ff] = 0x55, 0xaa

	first := int64(0)
	entry := func(name string, size int64, special byte) {
		n := up(size, block)
		for part := int64(0); part == 0 || part*extentBlocks < n; part++ {
			e := bytes.Repeat([]byte{0}, 32)
			e[0] = 1
			copy(e[1:], name)
			if part == 0 {
				le.PutUint32(e[12:], uint32(size))
				e[16] = special
			}
			e[17] = byte(part)
			for i := range int64(extentBlocks) {
				k := part*extentBlocks + i
				if k < n {
					e = le.AppendUint16(e, uint16(first+k))
				} else {
					e = le.AppendUint16(e, 0xffff)
				}
			}
			h = append(h, e...)
		}
		first += n
	}
	entry("           ", front*block, 3)
	for _, e := range files {
		if up(up(e.size, block), extentBlocks) > 255 {
			return 0, errTooLarge
		}
		entry(e.name+e.ext, e.size, 0)
	}
	if int64(len(h)) > front*block {
		return 0, errors.New("internal error: wrong size of the Garmin directory")
	}
	h = append(h, make([]byte, front*block-int64(len(h)))...)
	if _, err := w.Write(h); err != nil {
		return 0, err
	}
	for _, e := range files {
		if _, err := io.Copy(w, io.NewSectionReader(f.tmp, e.at, e.size)); err != nil {
			return 0, err
		}
		if _, err := w.Write(make([]byte, up(e.size, block)*block-e.size)); err != nil {
			return 0, err
		}
	}
	return total * block, nil
}

// Map units of Garmin: a circle has 2^24 of them.

const mapUnits = 1 << 24

func latUnits(degrees float64) float64 { return degrees * mapUnits / 360 }

func worldToUnits(p point) point { // p on the square of the Mercator projection, 0 to 1
	return point{(p.x - 0.5) * mapUnits, latUnits(math.Atan(math.Sinh(math.Pi*(1-2*p.y))) * 180 / math.Pi)}
}
