// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"
)

// remote reads parts of one file on a server and notices when the file is replaced meanwhile.
type remote struct {
	url  string
	mu   sync.Mutex
	etag string
}

var errReplaced = errors.New("the file on the server has changed meanwhile, start again")

func (r *remote) read(ctx context.Context, off, n uint64) (b []byte, err error) {
	if n == 0 {
		return nil, nil
	}
	err = again(ctx, func() error {
		c, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		q, err := http.NewRequestWithContext(c, "GET", r.url, nil)
		if err != nil {
			return err
		}
		q.Header.Set("User-Agent", "ivaldimaps/"+version)
		q.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", off, off+n-1))
		p, err := http.DefaultClient.Do(q)
		if err != nil {
			return err
		}
		defer p.Body.Close()
		if p.StatusCode != http.StatusPartialContent {
			return statusError{r.url, p.StatusCode}
		}
		r.mu.Lock()
		tag := p.Header.Get("ETag")
		if r.etag == "" {
			r.etag = tag
		}
		same := r.etag == tag
		r.mu.Unlock()
		if !same {
			return errReplaced
		}
		b = make([]byte, n)
		_, err = io.ReadFull(p.Body, b)
		return err
	})
	return
}

// fetch loads the wanted tiles of a large remote PMTiles file into the store and returns its header and metadata.
func fetch(ctx context.Context, what, url string, ids []uint64, out *store) (h header, meta map[string]any, err error) {
	r := &remote{url: url}
	advance(what, 0, 1) // the size is not known yet
	first, err := r.read(ctx, 0, rootLimit)
	if err != nil {
		return
	}
	if h, err = readHeader(first); err != nil {
		return h, nil, fmt.Errorf("%s: %w", url, err)
	}
	read := func(off, n uint64) ([]byte, error) {
		if off+n <= uint64(len(first)) {
			return first[off : off+n], nil
		}
		return r.read(ctx, off, n)
	}
	if meta, err = readMeta(h, read); err != nil {
		return
	}
	es, err := selected(h, read, ids)
	if err != nil {
		return
	}
	slices.SortFunc(es, func(a, b entry) int { return cmp.Compare(a.off, b.off) })
	parts := spans(es)
	total := uint64(0)
	for _, s := range parts {
		total += s.n
	}
	p := &progress{step: what, name: what, total: int64(total), last: time.Now()}
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(6)
	for _, s := range parts {
		g.Go(func() error {
			b, err := r.read(gctx, h.DataOffset+s.off, s.n)
			if err != nil {
				return err
			}
			p.add(int64(len(b)))
			i, _ := slices.BinarySearchFunc(es, s.off, func(e entry, off uint64) int { return cmp.Compare(e.off, off) })
			for ; i < len(es) && es[i].off+uint64(es[i].length) <= s.off+s.n; i++ {
				e := es[i]
				lo, _ := slices.BinarySearch(ids, e.id)
				for ; lo < len(ids) && ids[lo] < e.id+uint64(e.run); lo++ {
					if err := out.put(ids[lo], b[e.off-s.off:e.off-s.off+uint64(e.length)]); err != nil {
						return err
					}
				}
			}
			return nil
		})
	}
	return h, meta, g.Wait()
}
