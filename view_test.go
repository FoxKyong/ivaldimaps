// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/paulmach/orb/encoding/mvt"
)

func TestViewer(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.pmtiles")
	want, tiles := sampleMap(t, path, 10)
	s, f, err := openMap(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	info, err := s.info(path, 1000)
	if err != nil || info.Name != "test" || info.MaxZoom != 10 || len(info.Layers) != 1 || info.Bounds != [4]float64{15, 50, 16, 51} {
		t.Fatal(info, err)
	}
	pages, err := mapPages(s, info, &audience{afterClose: time.Hour, afterLoss: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	h := guard("KEY", pages)
	get := func(method, host, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		r.Host = host
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	n := 0
	for id := range want {
		z, x, y := tileZXY(id)
		w := get("GET", "localhost:99", fmt.Sprintf("/KEY/tiles/%d/%d/%d", z, x, y))
		b, err := unpack(w.Body.Bytes(), compressGzip)
		raw, _ := tiles.get(id)
		if err != nil || w.Code != 200 || w.Header().Get("Content-Encoding") != "gzip" || !bytes.Equal(b, raw) {
			t.Fatalf("tile %d/%d/%d: %d %v", z, x, y, w.Code, err)
		}
		if _, err := mvt.Unmarshal(b); err != nil {
			t.Fatal(err)
		}
		if n++; n > 200 {
			break
		}
	}
	for _, c := range []struct {
		method, host, path string
		code               int
	}{
		{"GET", "127.0.0.1:1", "/KEY/", 200}, {"GET", "127.0.0.1", "/KEY/map.json", 200}, {"GET", "localhost:1", "/KEY/web/look.js", 200},
		{"GET", "127.0.0.1:1", "/KEY/web/maplibre/maplibre-gl-worker.mjs", 200}, {"GET", "127.0.0.1:1", "/KEY/tiles/10/0/0", 204}, {"POST", "127.0.0.1:1", "/KEY/bye", 204},
		{"GET", "127.0.0.1:1", "/", 404}, {"GET", "127.0.0.1:1", "/KEY", 404}, {"GET", "127.0.0.1:1", "/OTHER/map.json", 404}, {"GET", "127.0.0.1:1", "/map.json", 404},
		{"GET", "example.org", "/KEY/map.json", 404}, {"GET", "127.0.0.1.example.org:80", "/KEY/map.json", 404},
		{"GET", "127.0.0.1:1", "/KEY/tiles/3/8/0", 404}, {"GET", "127.0.0.1:1", "/KEY/tiles/-1/0/0", 404}, {"GET", "127.0.0.1:1", "/KEY/tiles/60/1/1", 404},
		{"GET", "127.0.0.1:1", "/KEY/web/maplibre/", 404}, {"GET", "127.0.0.1:1", "/KEY/web/none.js", 404},
	} {
		w := get(c.method, c.host, c.path)
		if w.Code != c.code {
			t.Errorf("%s %s %s: %d, want %d", c.method, c.host, c.path, w.Code, c.code)
		}
		if c.code == 200 && !strings.Contains(w.Header().Get("Content-Security-Policy"), "default-src 'none'") {
			t.Error("no protection:", c.path)
		}
	}
}

func TestViewerEnds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.pmtiles")
	sampleMap(t, path, 8)
	s, f, err := openMap(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var gone atomic.Int32
	pages, err := mapPages(s, mapInfo{}, &audience{afterClose: 150 * time.Millisecond, afterLoss: time.Hour, gone: func() { gone.Add(1) }})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(guard("K", pages))
	defer server.Close()
	open := func() func() {
		ctx, cancel := context.WithCancel(context.Background())
		r, _ := http.NewRequestWithContext(ctx, "GET", server.URL+"/K/alive", nil)
		p, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		io.ReadFull(p.Body, make([]byte, 5))
		return func() { cancel(); p.Body.Close() }
	}
	bye := func() {
		p, err := http.Post(server.URL+"/K/bye", "text/plain", nil)
		if err != nil {
			t.Fatal(err)
		}
		p.Body.Close()
	}
	a, b := open(), open()
	bye()
	a()
	time.Sleep(300 * time.Millisecond)
	if gone.Load() != 0 {
		t.Fatal("ended although a page is open")
	}
	bye()
	b()
	time.Sleep(50 * time.Millisecond)
	c := open() // the page was loaded again
	time.Sleep(300 * time.Millisecond)
	if gone.Load() != 0 {
		t.Fatal("ended although the page came back")
	}
	c() // without a goodbye
	time.Sleep(300 * time.Millisecond)
	if gone.Load() != 0 {
		t.Fatal("ended at once although the page only went silent")
	}
	bye()
	time.Sleep(400 * time.Millisecond)
	if gone.Load() != 1 {
		t.Fatal("still running after the last page was closed")
	}
}

func TestViewOptions(t *testing.T) {
	if o, err := parseView([]string{"--terminal", "a.pmtiles"}); err != nil || o != (viewOptions{in: "a.pmtiles", terminal: true}) {
		t.Error(o, err)
	}
	if o, err := parseView([]string{"a.pmtiles", "--terminal", "--light", "--lines", "dots", "--colors", "256"}); err != nil || o != (viewOptions{in: "a.pmtiles", terminal: true, light: true, lines: "dots", colors: "256"}) {
		t.Error(o, err)
	}
	for _, args := range []string{"a --terminal --port 80", "a --terminal --no-browser", "a --light", "a --lines dots", "a --terminal --lines x", "a --terminal --colors 16"} {
		if _, err := parseView(strings.Fields(args)); err == nil {
			t.Error(args, "was accepted")
		}
	}
	if o, err := parseView([]string{"a.pmtiles", "--port", "8000", "--no-browser"}); err != nil || o != (viewOptions{in: "a.pmtiles", port: 8000, noBrowser: true}) {
		t.Error(o, err)
	}
	for _, a := range [][]string{nil, {"a.img"}, {"a", "b"}, {"a", "--port", "70000"}, {"--nonsense", "a"}} {
		if _, err := parseView(a); err == nil {
			t.Error("accepted:", a)
		}
	}
}
