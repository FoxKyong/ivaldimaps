// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
)

// The PMTiles format, version 3: https://github.com/protomaps/PMTiles/blob/main/spec/v3/spec.md

const (
	headerSize = 127
	rootLimit  = 16384 // header and root directory have to fit in

	compressNone = 1
	compressGzip = 2
	typeMvt      = 1
	typePng      = 2
	typeWebp     = 4
)

type header struct {
	Magic                         [7]byte
	Version                       uint8
	RootOffset, RootLength        uint64
	MetaOffset, MetaLength        uint64
	LeavesOffset, LeavesLength    uint64
	DataOffset, DataLength        uint64
	Addressed, Entries, Contents  uint64
	Clustered, Internal, TileComp uint8
	TileType, MinZoom, MaxZoom    uint8
	West, South, East, North      int32
	CenterZoom                    uint8
	CenterLon, CenterLat          int32
}

func (h header) encode() []byte {
	h.Magic, h.Version = [7]byte([]byte("PMTiles")), 3
	var b bytes.Buffer
	binary.Write(&b, binary.LittleEndian, h)
	return b.Bytes()
}

func readHeader(b []byte) (h header, err error) {
	if len(b) < headerSize || string(b[:7]) != "PMTiles" || b[7] != 3 {
		return h, errors.New("not a PMTiles file, version 3")
	}
	err = binary.Read(bytes.NewReader(b), binary.LittleEndian, &h)
	if err == nil && h.Internal != compressGzip && h.Internal != compressNone {
		err = errors.New("unsupported compression of PMTiles directories")
	}
	return
}

// Tiles are numbered along a Hilbert curve, zoom after zoom, so that neighbours are close in the file.

func firstID(z int) uint64 { return (uint64(1)<<(2*z) - 1) / 3 }

func tileID(z, x, y int) uint64 {
	id := firstID(z)
	for s := 1 << z >> 1; s > 0; s >>= 1 {
		rx, ry := x&s, y&s
		d := uint64(0)
		if rx > 0 {
			d = 3
		}
		if ry > 0 {
			d ^= 1
		}
		id += uint64(s) * uint64(s) * d
		if ry == 0 {
			if rx > 0 {
				x, y = s-1-x&(s-1), s-1-y&(s-1)
			}
			x, y = y, x
		}
	}
	return id
}

func tileZXY(id uint64) (z, x, y int) {
	for firstID(z+1) <= id {
		z++
	}
	t := id - firstID(z)
	for s := 1; s < 1<<z; s <<= 1 {
		rx := int(1 & (t / 2))
		ry := int(1 & (t ^ uint64(rx)))
		if ry == 0 {
			if rx == 1 {
				x, y = s-1-x, s-1-y
			}
			x, y = y, x
		}
		x, y = x+s*rx, y+s*ry
		t /= 4
	}
	return
}

func parentID(id uint64) uint64 {
	z, x, y := tileZXY(id)
	return tileID(z-1, x/2, y/2)
}

// entry: run tiles from id on share the same data; run 0 points to a leaf directory.
type entry struct {
	id, off     uint64
	length, run uint32
}

func squeeze(b []byte) []byte {
	var out bytes.Buffer
	w, _ := gzip.NewWriterLevel(&out, gzip.BestCompression)
	w.Write(b)
	w.Close()
	return out.Bytes()
}

func unpack(b []byte, compression uint8) ([]byte, error) {
	if compression == compressNone {
		return b, nil
	}
	r, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(r)
}

func encodeEntries(es []entry) []byte {
	b := binary.AppendUvarint(nil, uint64(len(es)))
	last := uint64(0)
	for _, e := range es {
		b = binary.AppendUvarint(b, e.id-last)
		last = e.id
	}
	for _, e := range es {
		b = binary.AppendUvarint(b, uint64(e.run))
	}
	for _, e := range es {
		b = binary.AppendUvarint(b, uint64(e.length))
	}
	for i, e := range es {
		if i > 0 && e.off == es[i-1].off+uint64(es[i-1].length) {
			b = append(b, 0)
		} else {
			b = binary.AppendUvarint(b, e.off+1)
		}
	}
	return squeeze(b)
}

func decodeEntries(b []byte, compression uint8) ([]entry, error) {
	b, err := unpack(b, compression)
	if err != nil {
		return nil, fmt.Errorf("damaged PMTiles directory: %w", err)
	}
	bad := false
	next := func() uint64 {
		v, n := binary.Uvarint(b)
		if n <= 0 {
			bad = true
			return 0
		}
		b = b[n:]
		return v
	}
	n := next()
	if n > uint64(len(b)) { // every entry needs some bytes
		return nil, errors.New("damaged PMTiles directory")
	}
	es := make([]entry, n)
	last := uint64(0)
	for i := range es {
		last += next()
		es[i].id = last
	}
	for i := range es {
		es[i].run = uint32(next())
	}
	for i := range es {
		es[i].length = uint32(next())
	}
	for i := range es {
		if v := next(); v > 0 {
			es[i].off = v - 1
		} else if i > 0 {
			es[i].off = es[i-1].off + uint64(es[i-1].length)
		} else {
			bad = true
		}
	}
	if bad {
		return nil, errors.New("damaged PMTiles directory")
	}
	return es, nil
}

// directories splits the entries into leaves when they do not fit into the root directory.
func directories(es []entry) (root, leaves []byte) {
	root = encodeEntries(es)
	for n := max(4096, len(es)/3500); len(root) > rootLimit-headerSize; n += n / 5 {
		var top []entry
		leaves = nil
		for part := range slices.Chunk(es, n) {
			b := encodeEntries(part)
			top = append(top, entry{part[0].id, uint64(len(leaves)), uint32(len(b)), 0})
			leaves = append(leaves, b...)
		}
		root = encodeEntries(top)
	}
	return
}

// ranger reads parts of a file, local or on a server.
type ranger func(off, n uint64) ([]byte, error)

// selected returns the entries that hold wanted tiles; ids must be sorted. Only the needed leaves are read.
func selected(h header, read ranger, ids []uint64) ([]entry, error) {
	var out []entry
	var visit func(off, n uint64, ids []uint64, depth int) error
	visit = func(off, n uint64, ids []uint64, depth int) error {
		if depth > 4 {
			return errors.New("damaged PMTiles directory")
		}
		b, err := read(off, n)
		if err != nil {
			return err
		}
		es, err := decodeEntries(b, h.Internal)
		if err != nil {
			return err
		}
		for i, e := range es {
			end := e.id + uint64(e.run)
			if e.run == 0 {
				end = ^uint64(0)
				if i+1 < len(es) {
					end = es[i+1].id
				}
			}
			lo, _ := slices.BinarySearch(ids, e.id)
			hi, _ := slices.BinarySearch(ids, end)
			if lo >= hi {
				continue
			}
			if e.run > 0 {
				out = append(out, e)
			} else if err := visit(h.LeavesOffset+e.off, uint64(e.length), ids[lo:hi], depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	err := visit(h.RootOffset, h.RootLength, ids, 0)
	return out, err
}

func readMeta(h header, read ranger) (map[string]any, error) {
	b, err := read(h.MetaOffset, h.MetaLength)
	if err != nil {
		return nil, err
	}
	if b, err = unpack(b, h.Internal); err != nil {
		return nil, err
	}
	m := map[string]any{}
	return m, json.Unmarshal(b, &m)
}

type span struct{ off, n uint64 }

const (
	gapLimit  = 64 << 10 // loading a small gap is cheaper than another request
	spanLimit = 8 << 20  // so little has to be repeated when the connection breaks
)

// spans joins the data of the entries into a few requests.
func spans(es []entry) (out []span) {
	es = slices.Clone(es)
	slices.SortFunc(es, func(a, b entry) int { return cmp.Compare(a.off, b.off) })
	for _, e := range es {
		end := e.off + uint64(e.length)
		if k := len(out) - 1; k >= 0 && e.off <= out[k].off+out[k].n+gapLimit && end-out[k].off <= spanLimit {
			out[k].n = max(out[k].n, end-out[k].off)
			continue
		}
		out = append(out, span{e.off, uint64(e.length)})
	}
	return
}
