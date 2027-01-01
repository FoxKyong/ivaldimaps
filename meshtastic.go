// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/paulmach/orb"
	"golang.org/x/sync/errgroup"
)

// Maps for Meshtastic devices with a display: one PMTiles file with pictures. The firmware (2.8.1 or newer) looks for
// it under /maps/NAME/NAME.pmtiles on the memory card.

type meshtasticOptions struct {
	in, out, name string
	maxzoom       int
	want          content
	jobs          int
	force         bool
}

func (o meshtasticOptions) file() string {
	return filepath.Join(o.out, "maps", o.name, o.name+".pmtiles")
}

const meshtasticName = 19 // the firmware leaves out folders with longer names

func parseMeshtastic(args []string) (o meshtasticOptions, err error) {
	f := flag.NewFlagSet("meshtastic", flag.ContinueOnError)
	f.SetOutput(discard{})
	f.StringVar(&o.out, "o", "", "")
	f.StringVar(&o.out, "output", "", "")
	f.StringVar(&o.name, "name", "", "")
	f.IntVar(&o.maxzoom, "maxzoom", 15, "")
	var without, thin string
	f.StringVar(&without, "without", "", "")
	f.StringVar(&thin, "thin-paths", "", "")
	f.IntVar(&o.jobs, "jobs", runtime.NumCPU(), "")
	f.BoolVar(&o.force, "force", false, "")
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") { // the map may stand before the options
		o.in, args = args[0], args[1:]
	}
	if err = f.Parse(args); err != nil {
		return
	}
	rest := f.Args()
	if o.in == "" && len(rest) > 0 {
		o.in, rest = rest[0], rest[1:]
	}
	switch {
	case o.in == "":
		return o, errors.New("usage: ivaldi meshtastic MAP.pmtiles [options]\nexample: ivaldi meshtastic liberecky.pmtiles")
	case len(rest) > 0:
		return o, fmt.Errorf("unexpected '%s'", rest[0])
	case o.jobs < 1:
		return o, errors.New("--jobs must be at least 1")
	case o.maxzoom < 8 || o.maxzoom > 17:
		return o, errors.New("--maxzoom must be 8 to 17")
	}
	if o.want, err = parseContent(without, thin, false); err != nil {
		return o, err
	}
	if o.out == "" {
		o.out = filepath.Dir(o.in)
	}
	given := o.name != ""
	if !given {
		o.name = strings.TrimSuffix(filepath.Base(o.in), filepath.Ext(o.in))
	}
	if s := fileName(o.name); s != o.name || s == "" {
		return o, fmt.Errorf("'%s' cannot be the name of a folder; choose another --name", o.name)
	}
	if len(o.name) > meshtasticName { // in bytes
		if given {
			return o, fmt.Errorf("--name can have up to %d letters, those with accents count twice", meshtasticName)
		}
		o.name = shortName(o.name)
	}
	return o, nil
}

func shortName(s string) string {
	return strings.TrimRight(strings.ToValidUTF8(s[:min(len(s), meshtasticName)], ""), " .-_")
}

// pictureTiles lists the sheets with their tiles, in the order of the file.
func (s *source) pictureTiles(maxzoom int) (sheets []quad, tiles [][]uint64) {
	top := int(s.head.MaxZoom)
	for z := 1; z <= maxzoom; z++ {
		up := min(z, sheetZooms)
		var ids []uint64
		for _, q := range s.blocks(min(z, top)) {
			n := 1 << (z - min(z, top))
			for y := range n {
				for x := range n {
					ids = append(ids, tileID(z, q.x*n+x, q.y*n+y))
				}
			}
		}
		slices.Sort(ids)
		for _, id := range ids { // the tiles of a sheet follow each other
			_, x, y := tileZXY(id)
			q := quad{z - up, x >> up, y >> up}
			if n := len(sheets); n == 0 || sheets[n-1] != q || len(tiles[n-1]) == 0 || zoomOf(tiles[n-1][0]) != z {
				sheets = append(sheets, q)
				tiles = append(tiles, nil)
			}
			tiles[len(tiles)-1] = append(tiles[len(tiles)-1], id)
		}
	}
	return
}

func zoomOf(id uint64) int { z, _, _ := tileZXY(id); return z }

func convertMeshtastic(ctx context.Context, o meshtasticOptions) error {
	out := o.file()
	if _, err := os.Stat(out); err == nil && !o.force {
		return fmt.Errorf("%s exists; use --force to replace it", out)
	}
	src, in, err := openMap(o.in)
	if err != nil {
		return err
	}
	defer in.Close()
	if z := int(src.head.MaxZoom); z > worldZoom || o.maxzoom > z+2 {
		return fmt.Errorf("%s has details up to zoom %d only, so --maxzoom can be up to %d", o.in, z, z+2)
	}
	meta, err := readMeta(src.head, src.read)
	if err != nil {
		return fmt.Errorf("%s: %w", o.in, err)
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return err
	}
	summits, err := src.summits(ctx, o.jobs)
	if err != nil {
		return err
	}
	sheets, tiles := src.pictureTiles(o.maxzoom)
	total := 0
	for _, t := range tiles {
		total += len(t)
	}
	if total == 0 {
		return errors.New("the map is empty")
	}
	say("Meshtastic: %d pictures up to zoom %d", total, o.maxzoom)
	file, err := newTileFile(out)
	if err != nil {
		return err
	}
	defer file.close()

	writers := sync.Pool{New: func() any {
		w, err := newWriter()
		if err != nil {
			panic(err) // the fonts are a part of the program
		}
		return w
	}}
	work := func(i int) (out [][]byte, err error) {
		w := writers.Get().(*writer)
		defer writers.Put(w)
		z := zoomOf(tiles[i][0])
		s, err := drawSheet(src, w, o.want, summits, sheets[i], z)
		if err != nil {
			return nil, err
		}
		var e png.Encoder // the best compression takes 20 times as long and saves 2 %
		for _, id := range tiles[i] {
			_, x, y := tileZXY(id)
			k := 1 << (z - sheets[i].z)
			var b bytes.Buffer
			if err := e.Encode(&b, s.picture(x%k, y%k)); err != nil {
				return nil, err
			}
			out = append(out, b.Bytes())
		}
		return
	}
	// The sheets are drawn in parallel and written in order.
	g, gctx := errgroup.WithContext(ctx)
	queue := make(chan chan [][]byte, o.jobs)
	g.Go(func() error {
		defer close(queue)
		draw, dctx := errgroup.WithContext(gctx)
		draw.SetLimit(o.jobs)
		for i := range sheets {
			c := make(chan [][]byte, 1)
			select {
			case queue <- c:
			case <-dctx.Done():
				return draw.Wait()
			}
			draw.Go(func() error {
				defer close(c)
				if dctx.Err() != nil {
					return dctx.Err()
				}
				b, err := work(i)
				if err == nil {
					c <- b
				}
				return err
			})
		}
		return draw.Wait()
	})
	g.Go(func() error {
		i, done := 0, 0
		for c := range queue {
			b, ok := <-c
			if !ok {
				return nil // the error comes from the other side
			}
			for k, id := range tiles[i] {
				if err := file.add(id, b[k]); err != nil {
					return err
				}
			}
			done += len(tiles[i])
			i++
			advance("meshtastic", int64(done), int64(total))
		}
		return nil
	})
	if err := g.Wait(); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	h := src.head
	deg := func(v int32) float64 { return float64(v) / 1e7 }
	bound := orb.Bound{Min: orb.Point{deg(h.West), deg(h.South)}, Max: orb.Point{deg(h.East), deg(h.North)}}
	about := map[string]any{"name": o.name, "type": "baselayer", "format": "png", "attribution": propText(meta["attribution"]), "generator": "ivaldimaps " + version}
	o.want.describe(about)
	delete(about, "vector_layers")
	res, err := file.finish(about, bound, typePng, compressNone)
	if err != nil {
		return err
	}
	say("done: %s, %s, %d pictures, largest %s", out, size(res.size), res.tiles, size(int64(res.largest)))
	say("copy the folder %s to the memory card, and choose the map with a long press on the map button", filepath.Join(o.out, "maps"))
	if res.size >= 1<<32-1 {
		say("note: the file is too large for cards formatted as FAT32; exFAT is needed")
	}
	return nil
}
