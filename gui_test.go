// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestWish(t *testing.T) {
	dir := t.TempDir()
	w := wish{Region: "liberecky", Name: "liberecky", Folder: dir, Format: "pmtiles", Style: "standard", Contours: true, Hiking: true, Step: 10, MaxZoom: 15}
	p, err := w.plan()
	if err != nil || len(p.commands) != 1 || p.garmin != nil || p.build.region != "liberecky" || p.build.out != filepath.Join(dir, "liberecky.pmtiles") ||
		!p.build.contours || !p.build.hiking || p.build.want.thin || p.build.force {
		t.Error(p, err)
	}
	if want := "ivaldi build --region liberecky -o " + filepath.Join(dir, "liberecky.pmtiles"); p.commands[0] != want {
		t.Errorf("%s, want %s", p.commands[0], want)
	}
	w = wish{Bbox: [4]float64{-5.5, 50, -5.25, 50.5}, Name: `It's: "A/B"`, Folder: dir, Format: "garmin", Style: "contrast", Step: 20, MaxZoom: 14, Contours: true,
		Without: []string{"buildings", "service"}, Replace: true}
	p, err = w.plan()
	if err != nil || p.build.bbox != "-5.5,50,-5.25,50.5" || p.build.hiking || !p.build.contours || p.build.step != 20 || p.build.maxzoom != 14 || !p.build.force || p.build.name != w.Name ||
		!p.build.want.without["service"] || p.garmin == nil || p.garmin.in != p.build.out || p.garmin.out != filepath.Join(dir, "It's- A-B.img") || p.garmin.style != "contrast" ||
		p.garmin.want.thin || !p.garmin.force || p.garmin.name != w.Name || len(p.commands) != 2 {
		t.Error(p, p.garmin, err)
	}
	for _, change := range []func(w *wish){
		func(w *wish) { w.Name = " .. " }, func(w *wish) { w.Folder = "maps" }, func(w *wish) { w.Folder = "" }, func(w *wish) { w.Bbox[2] = -6 },
		func(w *wish) { w.MaxZoom = blockZoom }, func(w *wish) { w.MaxZoom = 16 }, func(w *wish) { w.Step = 7 }, func(w *wish) { w.Style = "none" },
		func(w *wish) { w.Without = []string{"--force"} },
	} {
		b := w
		change(&b)
		if _, err := b.plan(); err == nil {
			t.Error("accepted:", b)
		}
	}
	m := wish{Region: "x", Name: "moravskoslezsky-kraj", Folder: dir, Format: "meshtastic", Pictures: 16, Step: 10, MaxZoom: 15}
	if p, err = m.plan(); err != nil || p.meshtastic == nil || p.meshtastic.in != p.build.out || p.meshtastic.maxzoom != 16 || p.meshtastic.want.thin ||
		p.files()[1] != filepath.Join(dir, "maps", "moravskoslezsky-kra", "moravskoslezsky-kra.pmtiles") || len(p.commands) != 2 {
		t.Error(p, p.meshtastic, err)
	}
	m.MaxZoom = 13
	if _, err := m.plan(); err == nil {
		t.Error("pictures without data were accepted")
	}
	for in, want := range map[string]string{"a": "a", "../../etc/x": "etc-x", "con": "map con", "COM1.x": "map COM1.x", " Žďár 2. ": "Žďár 2", "a\nb\x00": "ab", "": "",
		strings.Repeat("ž", 200): strings.Repeat("ž", 80)} {
		if got := fileName(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

type testGui struct {
	*gui
	*httptest.Server
	t     *testing.T
	ended atomic.Bool
}

func startGui(t *testing.T, job func(ctx context.Context, p plan) error) *testGui {
	ctx, cancel := context.WithCancel(context.Background())
	g := &testGui{t: t}
	g.gui = newGui(ctx, func() { g.ended.Store(true) }, t.TempDir(), filepath.Join(t.TempDir(), "sub", "window.json"))
	g.who.afterClose = 100 * time.Millisecond
	g.make = job
	h, err := g.pages()
	if err != nil {
		t.Fatal(err)
	}
	g.Server = httptest.NewServer(guard("K", h))
	t.Cleanup(func() { cancel(); g.gui.close(); g.Server.Close() })
	return g
}

func (g *testGui) post(path string, v any) (int, string) {
	b, _ := json.Marshal(v)
	r, err := http.Post(g.URL+"/K/"+path, "application/json", bytes.NewReader(b))
	if err != nil {
		g.t.Fatal(err)
	}
	defer r.Body.Close()
	var out bytes.Buffer
	out.ReadFrom(r.Body)
	return r.StatusCode, out.String()
}

func (g *testGui) wait(what string, ok func(j job) bool) job {
	for range 200 {
		g.mu.Lock()
		j := g.job
		g.mu.Unlock()
		if ok(j) {
			return j
		}
		time.Sleep(10 * time.Millisecond)
	}
	g.t.Fatal("did not happen: ", what)
	return job{}
}

func over(j job) bool { return j.ID > 0 && !j.Running }

func TestGuiMakesMaps(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "new")
	next := make(chan error)
	g := startGui(t, func(ctx context.Context, p plan) error {
		advance("base", 1, 4)
		say("hello")
		select {
		case err := <-next:
			if err == nil {
				sampleMap(t, p.build.out, 8)
			}
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	w := wish{Region: "x", Name: "a", Folder: dir, Format: "pmtiles", Style: "standard", Step: 10, MaxZoom: 15}
	if c, s := g.post("make", w); c != 200 {
		t.Fatal(c, s)
	}
	if c, _ := g.post("make", w); c != http.StatusConflict {
		t.Error("a second map was begun:", c)
	}
	j := g.wait("progress", func(j job) bool { return len(j.Lines) == 1 && j.Steps["base"] == progressOf{1, 4} })
	if j.Name != "a" || j.Garmin || j.Hiking {
		t.Error(j)
	}
	next <- nil
	if j = g.wait("end", over); j.Error != "" || j.Stopped || len(j.Files) != 1 || j.Files[0].Name != "a.pmtiles" {
		t.Fatal(j)
	}
	if f := g.chosen(); f.Maps != dir || f.Work != g.start {
		t.Error("wrong folders remembered:", f)
	}
	r, err := http.Get(g.URL + "/K/map/0/map.json")
	if err != nil || r.StatusCode != 200 {
		t.Fatal(r, err)
	}
	r.Body.Close()
	if c, s := g.post("make", w); c != 200 || !strings.Contains(s, `"exists":["a.pmtiles"]`) {
		t.Error("the file would be replaced without a question:", c, s)
	}
	w.Replace = true
	g.post("make", w)
	next <- errors.New("no luck")
	if j = g.wait("error", over); j.Error != "no luck" || len(j.Files) != 0 || j.ID != 2 {
		t.Error(j)
	}
	g.post("make", w)
	g.post("stop", nil)
	if j = g.wait("stop", func(j job) bool { return over(j) && j.ID == 3 }); !j.Stopped || j.Error != "" {
		t.Error(j)
	}
	os.WriteFile(filepath.Join(dir, "b.IMG"), nil, 0o644)
	os.WriteFile(filepath.Join(dir, "c.txt"), nil, 0o644)
	list, err := g.maps(dir)
	if err != nil || len(list) != 2 || !slices.ContainsFunc(list, func(m mapFile) bool { return m.Name == "b.IMG" && !m.View }) {
		t.Error(list, err)
	}
	if list, err = g.maps(filepath.Join(dir, "none")); err != nil || len(list) != 0 {
		t.Error(list, err)
	}
}

// A map is finished also when the page is closed, and only then the program ends.
func TestGuiFinishesFirst(t *testing.T) {
	next := make(chan error)
	g := startGui(t, func(context.Context, plan) error { return <-next })
	ctx, cancel := context.WithCancel(context.Background())
	r, _ := http.NewRequestWithContext(ctx, "GET", g.URL+"/K/alive", nil)
	page, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	lines := bufio.NewScanner(page.Body)
	told := func(what string) {
		for lines.Scan() {
			if strings.Contains(lines.Text(), what) {
				return
			}
		}
		t.Fatal("the page was not told:", what)
	}
	told(`"id":0`)
	g.post("make", wish{Region: "x", Name: "a", Folder: t.TempDir(), Format: "pmtiles", Style: "standard", Step: 10, MaxZoom: 15})
	told(`"running":true`)
	g.post("bye", nil)
	cancel()
	page.Body.Close()
	time.Sleep(400 * time.Millisecond)
	if g.ended.Load() {
		t.Fatal("ended before the map was finished")
	}
	next <- nil
	g.wait("end", over)
	time.Sleep(50 * time.Millisecond)
	if !g.ended.Load() {
		t.Error("still running after the map was finished")
	}
}

func TestGuiRequests(t *testing.T) {
	g := startGui(t, func(context.Context, plan) error { t.Error("begun"); return nil })
	for _, c := range []struct {
		path, kind, body string
		code             int
	}{
		{"make", "text/plain", "{}", 415}, {"make", "application/json", "{", 400}, {"make", "application/json", "{}", 400},
		{"make", "application/json", `{"x":"` + strings.Repeat("y", 1<<17) + `"}`, 400}, {"show", "application/json", `{"folder":"/none/at/all"}`, 400},
		{"check", "application/json", `{"name":"a","folder":"b"}`, 400}, {"work", "application/json", `{"folder":"/none/at/all"}`, 400}, {"work", "application/json", `{"folder":"b"}`, 400},
		{"clear", "text/plain", "{}", 415}, {"work", "text/plain", "{}", 415},
	} {
		r, err := http.Post(g.URL+"/K/"+c.path, c.kind, strings.NewReader(c.body))
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != c.code {
			t.Errorf("%s %.40s: %d, want %d", c.path, c.body, r.StatusCode, c.code)
		}
	}
	for path, code := range map[string]int{"K/": 200, "K/setup.json": 200, "K/web/make.js": 200, "make": 404, "K/map/0/": 404, "K/map/x/": 404, "K/map/-1/map.json": 404,
		"K/planet/13/1/1": 404, "K/make": 405, "K/maps.json?folder=x": 400} {
		r, err := http.Get(g.URL + "/" + path)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != code {
			t.Errorf("%s: %d, want %d", path, r.StatusCode, code)
		}
	}
	file := filepath.Join(t.TempDir(), "program")
	os.WriteFile(file, nil, 0o755)
	if c, s := g.post("show", map[string]string{"folder": file}); c != 400 {
		t.Error("a file was opened:", c, s)
	}
}

func TestPlanet(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.pmtiles")
	want, tiles := sampleMap(t, path, 12)
	asked := atomic.Int32{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { asked.Add(1); http.ServeFile(w, r, path) }))
	defer server.Close()
	ctx := context.Background()
	p, err := openPlanet(ctx, server.URL)
	if err != nil {
		t.Fatal(err)
	}
	ids := want.ids(0, 12)
	for _, id := range []uint64{ids[0], ids[len(ids)/2], ids[len(ids)-1]} {
		b, err := p.tile(ctx, id)
		if err == nil {
			b, err = unpack(b, compressGzip)
		}
		if raw, _ := tiles.get(id); err != nil || !bytes.Equal(b, raw) {
			t.Error(id, err)
		}
	}
	if b, err := p.tile(ctx, tileID(12, 0, 0)); err != nil || b != nil {
		t.Error("a tile from nowhere", err)
	}
	n, err := p.weight(ctx, ids)
	if err != nil || n != int64(p.head.DataLength) {
		t.Error(n, "of", p.head.DataLength, err)
	}
	before := asked.Load()
	if _, err = p.weight(ctx, ids); err != nil || asked.Load() != before {
		t.Error("the directories were loaded twice", err)
	}
	stop, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := p.weight(stop, ids); err == nil {
		t.Error("not stopped")
	}
}
