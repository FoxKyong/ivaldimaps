// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/paulmach/orb"
	"github.com/paulmach/orb/geo"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/singleflight"
)

// The graphical interface reads single tiles of the large files on the servers: for the map on which the area is
// chosen, and it asks how large the parts for an area are before they are loaded.

const planetZoom = 12 // enough to choose an area

// planet is a large PMTiles file on a server. Its directories are kept in memory.
type planet struct {
	r     *remote
	head  header
	first []byte
	ctx   context.Context // of the program: a directory is loaded for all who wait for it
	one   singleflight.Group
	mu    sync.Mutex
	dirs  map[uint64][]byte
}

func openPlanet(ctx context.Context, url string) (*planet, error) {
	p := &planet{r: &remote{url: url}, ctx: ctx, dirs: map[uint64][]byte{}}
	var err error
	if p.first, err = p.r.read(ctx, 0, rootLimit); err != nil {
		return nil, err
	}
	if p.head, err = readHeader(p.first); err != nil {
		return nil, fmt.Errorf("%s: %w", url, err)
	}
	return p, nil
}

func (p *planet) dir(off, n uint64) ([]byte, error) {
	if off+n <= uint64(len(p.first)) {
		return p.first[off : off+n], nil
	}
	p.mu.Lock()
	b, ok := p.dirs[off]
	p.mu.Unlock()
	if ok {
		return b, nil
	}
	v, err, _ := p.one.Do(strconv.FormatUint(off, 10), func() (any, error) {
		b, err := p.r.read(p.ctx, off, n)
		if err == nil {
			p.mu.Lock()
			p.dirs[off] = b
			p.mu.Unlock()
		}
		return b, err
	})
	if err != nil {
		return nil, err
	}
	return v.([]byte), nil
}

func (p *planet) tile(ctx context.Context, id uint64) ([]byte, error) {
	es, err := selected(p.head, p.dir, []uint64{id})
	if err != nil || len(es) == 0 {
		return nil, err
	}
	return p.r.read(ctx, p.head.DataOffset+es[0].off, uint64(es[0].length))
}

// weight is the size of the tiles, each stored one counted once.
func (p *planet) weight(ctx context.Context, ids []uint64) (n int64, err error) {
	read := func(off, n uint64) ([]byte, error) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return p.dir(off, n)
	}
	es, err := selected(p.head, read, ids)
	seen := map[uint64]bool{}
	for _, e := range es {
		if !seen[e.off] {
			seen[e.off] = true
			n += int64(e.length)
		}
	}
	return n, err
}

// world opens the files on the servers when they are needed first.
type world struct {
	ctx           context.Context
	mu            sync.Mutex
	cache         string // use folder()
	base, terrain *planet
	sizes         map[string]int64 // of the extracts
}

// folder returns the folder for downloads, which can be changed in the window.
func (w *world) folder() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.cache
}

func (w *world) move(folder string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.cache = folder
}

func (w *world) open(terrain bool) (*planet, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	p, url := &w.base, ""
	if terrain {
		p, url = &w.terrain, terrainURL+"/planet.pmtiles"
	}
	if *p != nil {
		return *p, nil
	}
	if !terrain {
		key, err := newestBase(w.ctx)
		if err != nil {
			return nil, err
		}
		url = baseURL + "/" + key
	}
	n, err := openPlanet(w.ctx, url)
	if err == nil {
		*p = n
	}
	return n, err
}

// closed forgets a file that was replaced on the server, so that the next request opens the new one.
func (w *world) closed(p *planet, err error) {
	var s statusError
	if !errors.Is(err, errReplaced) && !(errors.As(err, &s) && s.code == http.StatusNotFound) {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.base == p {
		w.base = nil
	}
	if w.terrain == p {
		w.terrain = nil
	}
}

// tile returns a tile of the base map. It is kept in the working folder, so that the server is asked only once.
func (w *world) tile(ctx context.Context, z, x, y int) ([]byte, error) {
	path := filepath.Join(w.folder(), "overview", fmt.Sprintf("%d-%d-%d.mvt.gz", z, x, y))
	if b, err := os.ReadFile(path); err == nil {
		return b, nil
	}
	p, err := w.open(false)
	if err != nil {
		return nil, err
	}
	if p.head.TileComp != compressGzip || p.head.TileType != typeMvt {
		return nil, errors.New("the base map has an unexpected format")
	}
	b, err := p.tile(ctx, tileID(z, x, y))
	if err != nil {
		w.closed(p, err)
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err == nil {
		// first under another name, because two pages may ask for the same tile
		if f, err := os.CreateTemp(filepath.Dir(path), "part-"); err == nil {
			_, e1 := f.Write(b)
			if errors.Join(e1, f.Close()) != nil || os.Rename(f.Name(), path) != nil {
				os.Remove(f.Name())
			}
		}
	}
	return b, nil
}

// estimate tells what has to be loaded for a map, and about how large the map will be.
type estimate struct {
	Km2      float64  `json:"km2"`
	Load     int64    `json:"load"`     // bytes, without what is there already
	Map      int64    `json:"map"`      // bytes; 0: not known
	Pictures int64    `json:"pictures"` // bytes of the map for Meshtastic, if it is wanted
	Sources  []string `json:"sources"`
	OldDays  float64  `json:"olddays"` // age of the oldest extract in the working folder; -1: none there
}

const (
	estimateLimit = 1.5e6 // km2; the list of tiles of larger areas needs much memory
)

// contourWeight is the size of the contour lines and hiking routes, compared with the terrain. It was measured at zoom 14 and 15.
func contourWeight(maxzoom, step int) float64 {
	w := 1.1
	switch {
	case maxzoom < 14:
		w = 0.35
	case maxzoom == 14:
		w = 0.6
	}
	return w * 10 / float64(step)
}

func (w *world) estimate(ctx context.Context, area orb.MultiPolygon, sources regions, o options) (e estimate, err error) {
	e.Km2, e.OldDays, e.Sources = geo.Area(area)/1e6, -1, []string{}
	cache := w.folder()
	var mu sync.Mutex
	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(6)
	if e.Km2 <= estimateLimit {
		want, err := coverOf(area, o.maxzoom)
		if err != nil {
			return e, err
		}
		weigh := func(terrain bool, ids []uint64, share float64) {
			g.Go(func() error {
				p, err := w.open(terrain)
				if err != nil {
					return err
				}
				n, err := p.weight(ctx, ids)
				if err != nil {
					w.closed(p, err)
					return err
				}
				mu.Lock()
				defer mu.Unlock()
				e.Load += n
				e.Map += int64(float64(n) * share)
				return nil
			})
		}
		if o.base {
			weigh(false, want.ids(0, o.maxzoom), 1)
		}
		if o.contours && o.maxzoom >= 11 {
			weigh(true, want.ids(demZoom, demZoom), contourWeight(o.maxzoom, o.step))
		}
	}
	for _, r := range sources {
		e.Sources = append(e.Sources, r.name)
		g.Go(func() error {
			if st, err := os.Stat(extractPath(cache, r)); err == nil && !o.refresh {
				mu.Lock()
				defer mu.Unlock()
				e.OldDays = max(e.OldDays, time.Since(st.ModTime()).Hours()/24)
				return nil
			}
			n, err := w.length(ctx, r.url)
			mu.Lock()
			defer mu.Unlock()
			e.Load += n
			return err
		})
	}
	return e, g.Wait()
}

// picturesSize tells about how large a map for Meshtastic will be. The sizes were measured on four maps of Czech regions.
func picturesSize(area orb.MultiPolygon, maxzoom int) (n int64) {
	top := min(maxzoom, 14) // more detailed ones are only counted
	c, err := coverOf(area, top)
	if err != nil {
		return 0
	}
	last := int64(len(c.ids(top, top)))
	n = int64(len(c)) * 25000
	for z, size := top+1, int64(16000); z <= maxzoom; z, size = z+1, size*3/4 {
		last *= 4
		n += last * size
	}
	return
}

func (w *world) length(ctx context.Context, url string) (int64, error) {
	w.mu.Lock()
	n, ok := w.sizes[url]
	w.mu.Unlock()
	if ok {
		return n, nil
	}
	err := again(ctx, func() error {
		r, err := request(ctx, "HEAD", url, 0)
		if err == nil {
			r.Body.Close()
			n = max(0, r.ContentLength)
		}
		return err
	})
	if err != nil {
		return 0, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.sizes == nil {
		w.sizes = map[string]int64{}
	}
	w.sizes[url] = n
	return n, nil
}
