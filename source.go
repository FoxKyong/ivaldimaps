// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gofrs/flock"
)

const (
	indexURL   = "https://download.geofabrik.de/index-v1.json"
	baseURL    = "https://build.protomaps.com"
	terrainURL = "https://download.mapterhorn.com"
	tries      = 4
)

type statusError struct {
	url  string
	code int
}

func (e statusError) Error() string { return fmt.Sprintf("%s: HTTP %d", e.url, e.code) }

func request(ctx context.Context, method, url string, from int64) (*http.Response, error) {
	r, err := http.NewRequestWithContext(ctx, method, url, nil)
	if err != nil {
		return nil, err
	}
	r.Header.Set("User-Agent", "ivaldimaps/"+version)
	if from > 0 {
		r.Header.Set("Range", fmt.Sprintf("bytes=%d-", from))
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		resp.Body.Close()
		return nil, statusError{url, resp.StatusCode}
	}
	return resp, nil
}

// again repeats a network job after a short pause; answers such as "not found" are final.
func again(ctx context.Context, job func() error) error {
	for n := 1; ; n++ {
		err := job()
		var s statusError
		if err == nil || n == tries || ctx.Err() != nil || errors.Is(err, errReplaced) || (errors.As(err, &s) && s.code < 500 && s.code != http.StatusTooManyRequests) {
			return err
		}
		say("network trouble, trying again: %v", err)
		select {
		case <-time.After(time.Duration(n*n) * 2 * time.Second):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func text(ctx context.Context, url string) (b []byte, err error) {
	err = again(ctx, func() error {
		c, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		r, err := request(c, "GET", url, 0)
		if err != nil {
			return err
		}
		defer r.Body.Close()
		b, err = io.ReadAll(r.Body)
		return err
	})
	return
}

// locked runs a job alone: two runs at once share the cache, the second one waits for the download of the first.
func locked(path string, job func() error) error {
	l := flock.New(path + ".lock")
	if err := l.Lock(); err != nil {
		return err
	}
	defer l.Unlock()
	return job()
}

func loadRegions(ctx context.Context, cache string) (r regions, err error) {
	path := filepath.Join(cache, "geofabrik-index.json")
	err = locked(path, func() error {
		old, readErr := os.ReadFile(path)
		if st, err := os.Stat(path); err == nil && readErr == nil && time.Since(st.ModTime()) < 7*24*time.Hour {
			if r, err = parseRegions(old); err == nil {
				return nil // else damaged: load it again
			}
		}
		b, err := text(ctx, indexURL)
		if err != nil {
			if r, e := parseRegions(old); e == nil && r != nil {
				say("no connection, using the older list of regions")
				return nil
			}
			return err
		}
		if r, err = parseRegions(b); err != nil {
			return err
		}
		if err := os.WriteFile(path+".part", b, 0o644); err != nil {
			return err
		}
		return os.Rename(path+".part", path)
	})
	return
}

func newestBase(ctx context.Context) (string, error) {
	for back := range 10 {
		key := time.Now().UTC().AddDate(0, 0, -back).Format("20060102") + ".pmtiles"
		var missing bool
		err := again(ctx, func() error {
			r, err := request(ctx, "HEAD", baseURL+"/"+key, 0)
			if err == nil {
				r.Body.Close()
			}
			return err
		})
		var s statusError
		if missing = errors.As(err, &s) && s.code == http.StatusNotFound; missing {
			continue
		}
		return key, err
	}
	return "", errors.New("no Protomaps build found in the last 10 days")
}

// download continues a broken transfer when the file on the server is still the same one.
func download(ctx context.Context, url, sum, path string) error {
	part, note := path+".part", path+".part.md5"
	if old, _ := os.ReadFile(note); string(old) != sum {
		os.Remove(part)
		if err := os.WriteFile(note, []byte(sum), 0o644); err != nil {
			return err
		}
	}
	err := again(ctx, func() error {
		f, err := os.OpenFile(part, os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		defer f.Close()
		have, err := f.Seek(0, io.SeekEnd)
		if err != nil {
			return err
		}
		r, err := request(ctx, "GET", url, have)
		var s statusError
		if errors.As(err, &s) && s.code == http.StatusRequestedRangeNotSatisfiable {
			return nil // complete already; the checksum decides
		}
		if err != nil {
			return err
		}
		defer r.Body.Close()
		if r.StatusCode == http.StatusOK && have > 0 {
			if err := f.Truncate(0); err != nil {
				return err
			}
			if _, err := f.Seek(0, io.SeekStart); err != nil {
				return err
			}
			have = 0
		}
		p := &progress{step: "osm", name: filepath.Base(path), done: have, total: have + r.ContentLength, last: time.Now()}
		if _, err := io.Copy(f, io.TeeReader(r.Body, p)); err != nil {
			return err
		}
		return f.Close()
	})
	if err != nil {
		return err
	}
	f, err := os.Open(part)
	if err != nil {
		return err
	}
	h := md5.New()
	_, err = io.Copy(h, f)
	f.Close()
	if err != nil {
		return err
	}
	os.Remove(note)
	if hex.EncodeToString(h.Sum(nil)) != sum {
		os.Remove(part)
		return errChecksum
	}
	return os.Rename(part, path)
}

var errChecksum = errors.New("the checksum does not match")

type progress struct {
	mu          sync.Mutex
	step        string // for the listener
	name        string
	done, total int64
	last        time.Time
}

func (p *progress) Write(b []byte) (int, error) {
	p.add(int64(len(b)))
	return len(b), nil
}

func (p *progress) add(n int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.done += n
	advance(p.step, p.done, p.total)
	if time.Since(p.last) > 10*time.Second && p.total > 0 {
		p.last = time.Now()
		say("  %s: %d %% of %s", p.name, 100*p.done/p.total, size(p.total))
	}
}

func extractPath(cache string, r region) string {
	return filepath.Join(cache, strings.ReplaceAll(r.id, "/", "_")+".osm.pbf")
}

// osmExtract: the cached extract is used again; Geofabrik makes a new one every day.
func osmExtract(ctx context.Context, cache string, r region, refresh bool) (string, error) {
	path := extractPath(cache, r)
	err := locked(path, func() error {
		if st, err := os.Stat(path); err == nil && !refresh {
			say("hiking: %s is in the working folder, %.0f days old (--refresh loads a new one)", r.id, time.Since(st.ModTime()).Hours()/24)
			return nil
		}
		var err error
		for range 2 { // a new file may be published during the download
			var b []byte
			if b, err = text(ctx, r.url+".md5"); err != nil {
				return err
			}
			f := strings.Fields(string(b))
			if len(f) == 0 || len(f[0]) != 32 {
				return fmt.Errorf("%s.md5: unexpected content", r.url)
			}
			say("hiking: loading OpenStreetMap data of %s", r.id)
			if err = download(ctx, r.url, f[0], path); !errors.Is(err, errChecksum) {
				return err
			}
		}
		return fmt.Errorf("%s: %w", r.url, err)
	})
	return path, err
}
