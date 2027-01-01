// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func put(t *testing.T, path string, n int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, n), 0o644); err != nil {
		t.Fatal(err)
	}
}

func there(path string) bool { _, err := os.Stat(path); return err == nil }

func TestWorkFolder(t *testing.T) {
	here := t.TempDir()
	t.Chdir(here)
	here, _ = os.Getwd()
	t.Setenv("IVALDI_CACHE", "")
	for in, want := range map[string]string{"": filepath.Join(here, workName), "x": filepath.Join(here, "x", workName), filepath.Join(here, workName): filepath.Join(here, workName)} {
		if got, err := workFolder(in); got != want || err != nil {
			t.Errorf("%q: %s, want %s, %v", in, got, want, err)
		}
	}
	t.Setenv("IVALDI_CACHE", "/old")
	if got, _ := workFolder(""); got != "/old" {
		t.Error(got)
	}
	if got, _ := workFolder("x"); got != filepath.Join(here, "x", workName) {
		t.Error("the option is stronger:", got)
	}
}

func TestClearWork(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a [b]", workName)
	if err := clearWork(dir); err != nil || there(dir) {
		t.Error("nothing to clear:", err)
	}
	mine := []string{"europe_x.osm.pbf", "europe_x.osm.pbf.part", "geofabrik-index.json", "overview/1-1-1.mvt.gz", "work-1/base"}
	for _, f := range mine {
		put(t, filepath.Join(dir, f), 100)
	}
	put(t, filepath.Join(dir, "my.pmtiles"), 1000)
	if n := workSize(dir); n != 500 {
		t.Error("size:", n)
	}
	release, err := useWork(dir)
	if err != nil {
		t.Fatal(err)
	}
	if there(filepath.Join(dir, "work-1")) || !there(filepath.Join(dir, mine[0])) {
		t.Error("only what a killed run left is removed at the start")
	}
	put(t, filepath.Join(dir, "work-2", "base"), 1)
	second, err := useWork(dir) // two maps at once
	if err != nil || !there(filepath.Join(dir, "work-2")) {
		t.Fatal("the files of the other run are gone", err)
	}
	second()
	if clearWork(dir) == nil || !there(filepath.Join(dir, mine[0])) {
		t.Error("cleared while a map is being made")
	}
	release()
	if err := clearWork(dir); err != nil || workSize(dir) != 0 {
		t.Error(err, workSize(dir))
	}
	if !there(filepath.Join(dir, "my.pmtiles")) {
		t.Error("a file of somebody else was deleted")
	}
}

func TestBesideProgram(t *testing.T) {
	for _, c := range [][3]string{{"/data/ivaldi", "/usr/bin:/bin", "/data"}, {"/usr/bin/ivaldi", "/bin:/usr/bin/", ""},
		{"/Users/x/Maps/ivaldi.app/Contents/MacOS/ivaldi", "", "/Users/x/Maps"}, {"/Applications/ivaldi.app/Contents/MacOS/ivaldi", "", ""}} {
		if got := besideProgram(c[0], c[1]); got != c[2] {
			t.Errorf("%s: %q, want %q", c[0], got, c[2])
		}
	}
}

func TestShortage(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	if free, disk := space(filepath.Join(a, "not", "yet")); free <= 0 || disk == "" {
		t.Error(free, disk)
	}
	if s := shortage(a, b, estimate{Load: 1e6, Map: 1e6}); s != "" {
		t.Error(s)
	}
	if s := shortage(a, b, estimate{Load: 1e17, Map: 1e17}); !strings.Contains(s, a) {
		t.Error(s)
	}
}

func TestGuiFolders(t *testing.T) {
	next := make(chan error)
	g := startGui(t, func(context.Context, plan) error { return <-next })
	info := func(s string) (i struct {
		Folder, Path string
		Size, Free   int64
	}) {
		if err := json.Unmarshal([]byte(s), &i); err != nil {
			t.Fatal(s, err)
		}
		return
	}
	if g.chosen() != (folders{g.start, g.start}) || g.world.folder() != filepath.Join(g.start, workName) {
		t.Error("not the start folder:", g.chosen(), g.world.folder())
	}
	dir := t.TempDir()
	c, s := g.post("work", map[string]string{"folder": dir, "maps": dir})
	if i := info(s); c != 200 || i.Folder != dir || i.Path != filepath.Join(dir, workName) || i.Free <= 0 {
		t.Error(c, s)
	}
	if f := g.chosen(); f.Work != dir || f.Maps != g.start {
		t.Error(f)
	}
	w := wish{Region: "x", Name: "a", Folder: g.start, Format: "pmtiles", Style: "standard", Step: 10, MaxZoom: 15}
	if p, err := g.plan(w); err != nil || p.build.work != dir || !strings.Contains(p.commands[0], "--work-dir") {
		t.Error(p, err)
	}
	put(t, filepath.Join(dir, workName, "x.osm.pbf"), 1000)
	g.post("make", w)
	for _, path := range []string{"clear", "work"} {
		if c, _ := g.post(path, map[string]string{"folder": g.start}); c != 400 {
			t.Error(path, "while a map is being made:", c)
		}
	}
	next <- nil
	g.wait("end", over)
	if c, s := g.post("clear", map[string]string{}); c != 200 || info(s).Size != 0 || there(filepath.Join(dir, workName, "x.osm.pbf")) {
		t.Error(c, s)
	}
	g.post("work", map[string]string{"folder": g.start})
	if b, _ := os.ReadFile(g.config); string(b) != "{}" { // so that the next start takes its own folder
		t.Errorf("%s", b)
	}
	g.remember(func(f *folders) { f.Work = filepath.Join(dir, "gone") })
	if f := g.chosen(); f.Work != g.start {
		t.Error("a folder that is gone:", f)
	}
}
