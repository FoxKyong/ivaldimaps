// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"sync"

	"github.com/paulmach/orb"
	"github.com/paulmach/orb/maptile"
	"github.com/paulmach/orb/maptile/tilecover"
)

// cover is the set of tiles that touch the area.
type cover map[uint64]struct{}

func (c cover) has(id uint64) bool { _, ok := c[id]; return ok }

// ids returns the wanted tiles of the zooms in order.
func (c cover) ids(minzoom, maxzoom int) (out []uint64) {
	for id := range c {
		if id >= firstID(minzoom) && id < firstID(maxzoom+1) {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return
}

func coverOf(area orb.MultiPolygon, maxzoom int) (cover, error) {
	c := cover{}
	for z := 0; z <= maxzoom; z++ {
		set, err := tilecover.Geometry(area, maptile.Zoom(z))
		if err != nil {
			return nil, fmt.Errorf("the area cannot be divided into tiles: %w", err)
		}
		for t := range set {
			c[tileID(int(t.Z), int(t.X), int(t.Y))] = struct{}{}
		}
	}
	return c, nil
}

// store keeps tiles or their finished layers in a temporary file, so that a large area does not fill the memory.
type store struct {
	mu  sync.Mutex
	f   *os.File
	end int64
	at  map[uint64][2]int64
}

func newStore(path string) (*store, error) {
	f, err := os.Create(path)
	return &store{f: f, at: map[uint64][2]int64{}}, err
}

func (s *store) put(id uint64, b []byte) error {
	if len(b) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.at[id]; ok {
		return fmt.Errorf("tile %d written twice", id)
	}
	if _, err := s.f.WriteAt(b, s.end); err != nil {
		return err
	}
	s.at[id] = [2]int64{s.end, int64(len(b))}
	s.end += int64(len(b))
	return nil
}

func (s *store) has(id uint64) bool { _, ok := s.at[id]; return ok }

func (s *store) get(id uint64) ([]byte, error) {
	e, ok := s.at[id]
	if !ok {
		return nil, nil
	}
	b := make([]byte, e[1])
	_, err := s.f.ReadAt(b, e[0])
	return b, err
}

type result struct {
	tiles   int
	largest int
	size    int64
}

// writeMap joins the base map and the stores into one PMTiles file. edit, if given, changes the tiles of the base map.
func writeMap(ctx context.Context, path string, base *store, stores []*store, meta map[string]any, area orb.MultiPolygon, jobs int, edit func(id uint64, tile []byte) ([]byte, error)) (res result, err error) {
	set := map[uint64]struct{}{}
	if base != nil {
		for id := range base.at {
			set[id] = struct{}{}
		}
	}
	for _, s := range stores {
		for id := range s.at {
			set[id] = struct{}{}
		}
	}
	ids := make([]uint64, 0, len(set))
	for id := range set {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	if len(ids) == 0 {
		return res, fmt.Errorf("nothing to write for this area")
	}

	out, err := newTileFile(path)
	if err != nil {
		return res, err
	}
	defer out.close()

	// tiles are packed in parallel and written in order
	type packed struct {
		b   []byte
		err error
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	queue := make(chan chan packed, 4*jobs)
	slots := make(chan struct{}, jobs)
	go func() {
		defer close(queue)
		for _, id := range ids {
			c := make(chan packed, 1)
			select {
			case queue <- c:
			case <-ctx.Done():
				return
			}
			slots <- struct{}{}
			go func() {
				b, err := pack(id, base, stores, edit)
				c <- packed{b, err}
				<-slots
			}()
		}
	}()
	i := 0
	for c := range queue {
		p := <-c
		if p.err != nil {
			return res, p.err
		}
		if err := out.add(ids[i], p.b); err != nil {
			return res, err
		}
		if i++; i%256 == 0 || i == len(ids) {
			advance("joining", int64(i), int64(len(ids)))
		}
	}
	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	return out.finish(meta, area.Bound(), typeMvt, compressGzip)
}

// tileFile writes a PMTiles file: first the tiles into a temporary file, then the directories and the tiles into the final one.
type tileFile struct {
	path     string
	tmp      *os.File
	w        *bufio.Writer
	known    map[[32]byte][2]uint64 // equal tiles, e.g. forest or water only, are stored once: place and length
	entries  []entry
	end      uint64
	contents int
	last     uint64
	res      result
}

func newTileFile(path string) (*tileFile, error) {
	tmp, err := os.Create(path + ".tiles")
	if err != nil {
		return nil, err
	}
	return &tileFile{path: path, tmp: tmp, w: bufio.NewWriterSize(tmp, 1<<20), known: map[[32]byte][2]uint64{}}, nil
}

func (t *tileFile) close() {
	t.tmp.Close()
	os.Remove(t.tmp.Name())
	os.Remove(t.path + ".part")
}

// add writes a tile. The tiles have to come in the order of their numbers.
func (t *tileFile) add(id uint64, b []byte) error {
	h := sha256.Sum256(b)
	at, ok := t.known[h]
	if !ok {
		at = [2]uint64{t.end, uint64(len(b))}
		t.known[h] = at
		if _, err := t.w.Write(b); err != nil {
			return err
		}
		t.end += uint64(len(b))
		t.contents++
	}
	if n := len(t.entries); n > 0 && t.entries[n-1].off == at[0] && t.entries[n-1].id+uint64(t.entries[n-1].run) == id {
		t.entries[n-1].run++
	} else {
		t.entries = append(t.entries, entry{id, at[0], uint32(at[1]), 1})
	}
	t.last = id
	t.res.tiles++
	t.res.largest = max(t.res.largest, len(b))
	return nil
}

func (t *tileFile) finish(meta map[string]any, bd orb.Bound, tileType, compression uint8) (res result, err error) {
	res = t.res
	if err := t.w.Flush(); err != nil {
		return res, err
	}
	root, leaves := directories(t.entries)
	mb, err := json.Marshal(meta)
	if err != nil {
		return res, err
	}
	mb = squeeze(mb)
	zmin, _, _ := tileZXY(t.entries[0].id)
	zmax, _, _ := tileZXY(t.last)
	e7 := func(v float64) int32 { return int32(math.Round(v * 1e7)) }
	h := header{
		RootOffset: headerSize, RootLength: uint64(len(root)), MetaLength: uint64(len(mb)),
		LeavesLength: uint64(len(leaves)), DataLength: t.end,
		Addressed: uint64(res.tiles), Entries: uint64(len(t.entries)), Contents: uint64(t.contents),
		Clustered: 1, Internal: compressGzip, TileComp: compression, TileType: tileType,
		MinZoom: uint8(zmin), MaxZoom: uint8(zmax), CenterZoom: uint8(min(zmax, max(zmin, 11))),
		West: e7(bd.Min[0]), South: e7(bd.Min[1]), East: e7(bd.Max[0]), North: e7(bd.Max[1]),
		CenterLon: e7(bd.Center()[0]), CenterLat: e7(bd.Center()[1]),
	}
	h.MetaOffset = h.RootOffset + h.RootLength
	h.LeavesOffset = h.MetaOffset + h.MetaLength
	h.DataOffset = h.LeavesOffset + h.LeavesLength

	part := t.path + ".part"
	f, err := os.Create(part)
	if err != nil {
		return res, err
	}
	defer f.Close()
	if _, err := t.tmp.Seek(0, io.SeekStart); err != nil {
		return res, err
	}
	if res.size, err = io.Copy(f, io.MultiReader(bytes.NewReader(h.encode()), bytes.NewReader(root), bytes.NewReader(mb), bytes.NewReader(leaves), t.tmp)); err != nil {
		return res, err
	}
	if err := f.Sync(); err != nil {
		return res, err
	}
	if err := f.Close(); err != nil {
		return res, err
	}
	return res, os.Rename(part, t.path)
}

// pack puts the layers of one tile together. Layers of a vector tile can simply follow each other.
func pack(id uint64, base *store, stores []*store, edit func(id uint64, tile []byte) ([]byte, error)) ([]byte, error) {
	var raw, extra []byte
	for _, s := range stores {
		b, err := s.get(id)
		if err != nil {
			return nil, err
		}
		extra = append(extra, b...)
	}
	if base != nil {
		b, err := base.get(id)
		if err != nil || len(extra) == 0 && edit == nil {
			return b, err
		}
		if len(b) > 0 {
			r, err := gzip.NewReader(bytes.NewReader(b))
			if err != nil {
				return nil, err
			}
			if raw, err = io.ReadAll(r); err != nil {
				return nil, err
			}
			if edit != nil {
				if raw, err = edit(id, raw); err != nil {
					return nil, err
				}
			}
		}
	}
	var out bytes.Buffer
	w, _ := gzip.NewWriterLevel(&out, 7)
	w.Write(raw)
	w.Write(extra)
	if err := w.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// describe adds the own layers and the credits to the metadata of the base map.
func describe(meta map[string]any, name string, hasContours, hasHiking bool, contourMin, hikingMin, maxzoom int) map[string]any {
	if meta == nil {
		meta = map[string]any{}
	}
	layers, _ := meta["vector_layers"].([]any)
	add := func(id string, lo int, fields map[string]string) {
		layers = append(layers, map[string]any{"id": id, "minzoom": lo, "maxzoom": maxzoom, "fields": fields})
	}
	credit := `<a href="https://www.openstreetmap.org/copyright">&copy; OpenStreetMap contributors</a>, <a href="https://protomaps.com">Protomaps</a>`
	if hasContours {
		add("contours", contourMin, map[string]string{"ele": "Number", "idx": "Number"})
		credit += `, <a href="https://mapterhorn.com/attribution">&copy; Mapterhorn</a>`
	}
	if hasHiking {
		add("hiking", hikingMin, map[string]string{"color": "String", "name": "String", "network": "String", "i": "Number", "n": "Number"})
	}
	meta["vector_layers"], meta["name"], meta["attribution"], meta["type"] = layers, name, credit, "baselayer"
	meta["generator"] = "ivaldimaps " + version
	delete(meta, "description")
	return meta
}
