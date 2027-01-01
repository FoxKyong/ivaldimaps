// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/gofrs/flock"
)

// Downloads and temporary files need much more space than the finished map. They go to a folder of their own in the
// place where ivaldi was started, because that is a place that somebody has chosen.

const (
	workName  = "ivaldi-work"
	inUseName = "in-use.lock"
)

// workIn returns the folder for downloads in a chosen folder.
func workIn(folder string) string {
	if filepath.Base(folder) == workName {
		return folder // somebody gave the whole path
	}
	return filepath.Join(folder, workName)
}

// workFolder returns the folder for downloads on the command line. chosen is the value of --work-dir.
func workFolder(chosen string) (string, error) {
	if chosen == "" {
		if dir := os.Getenv("IVALDI_CACHE"); dir != "" { // the folder itself, from the time before --work-dir
			return dir, nil
		}
		chosen = "."
	}
	dir, err := filepath.Abs(chosen)
	return workIn(dir), err
}

// ours tells if something in the folder for downloads was put there by ivaldi.
func ours(name string) bool {
	return slices.ContainsFunc([]string{"work-*", "overview", "geofabrik-index.json*", "*.osm.pbf", "*.osm.pbf.*"}, func(p string) bool {
		ok, _ := filepath.Match(p, name)
		return ok
	})
}

// useWork makes the folder for downloads and keeps others from clearing it until the returned function is called.
func useWork(dir string) (func(), error) {
	fail := func(err error) (func(), error) {
		return nil, fmt.Errorf("the working folder cannot be used, choose another one with --work-dir: %w", err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fail(err)
	}
	l := flock.New(filepath.Join(dir, inUseName))
	alone, err := l.TryLock()
	if err != nil {
		return fail(err)
	}
	if alone { // a run that was killed could not clean up
		removeFrom(dir, func(name string) bool { return strings.HasPrefix(name, "work-") })
		l.Unlock()
	}
	if err := l.RLock(); err != nil {
		return fail(err)
	}
	return func() { l.Unlock() }, nil
}

func removeFrom(dir string, which func(name string) bool) error {
	files, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var all []error
	for _, f := range files {
		if which(f.Name()) {
			all = append(all, os.RemoveAll(filepath.Join(dir, f.Name())))
		}
	}
	return errors.Join(all...)
}

// clearWork deletes the downloads, and nothing else that may be in the folder.
func clearWork(dir string) error {
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	l := flock.New(filepath.Join(dir, inUseName))
	alone, err := l.TryLock()
	if err != nil {
		return err
	}
	if !alone {
		return errors.New("another ivaldi is making a map with this working folder")
	}
	defer l.Unlock()
	return removeFrom(dir, ours)
}

// workSize returns the size of the downloads.
func workSize(dir string) (n int64) {
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		if !ours(f.Name()) {
			continue
		}
		filepath.WalkDir(filepath.Join(dir, f.Name()), func(_ string, d fs.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				if i, err := d.Info(); err == nil { // else it was removed meanwhile
					n += i.Size()
				}
			}
			return nil
		})
	}
	return
}

// space returns the free bytes for a folder, also for one that does not exist yet, and a name of its disk. 0: not known.
func space(folder string) (free int64, disk string) {
	for {
		if _, err := os.Stat(folder); err == nil {
			return diskOf(folder)
		}
		up := filepath.Dir(folder)
		if up == folder {
			return 0, ""
		}
		folder = up
	}
}

// shortage tells when a map will probably not fit. The working folder takes what is loaded and the new layers; the map
// is written twice, first its tiles and then the file.
func shortage(work, maps string, e estimate) string {
	if e.Map == 0 {
		return ""
	}
	tell := func(folder string, need, free int64) string {
		if free == 0 || need <= free {
			return ""
		}
		return fmt.Sprintf("There is not enough space: about %s are needed in %s, %s are free.", size(need), folder, size(free))
	}
	forWork, forMaps := e.Load+e.Map, 2*e.Map+2*e.Pictures
	freeWork, disk := space(work)
	freeMaps, other := space(maps)
	if disk == other {
		return tell(work, forWork+forMaps, freeWork)
	}
	if s := tell(work, forWork, freeWork); s != "" {
		return s
	}
	return tell(maps, forMaps, freeMaps)
}

// usable tells if files can be written into an existing folder.
func usable(folder string) error {
	if st, err := os.Stat(folder); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("there is no folder %s", folder)
		}
		return err
	} else if !st.IsDir() {
		return fmt.Errorf("%s is not a folder", folder)
	}
	f, err := os.CreateTemp(folder, ".ivaldi-")
	if err != nil {
		return fmt.Errorf("nothing can be written into %s", folder)
	}
	f.Close()
	return os.Remove(f.Name())
}

// fromShell tells if the program was started in a terminal, and not with a double click.
func fromShell() bool {
	in, err := os.Stdin.Stat()
	if err != nil || in.Mode()&fs.ModeCharDevice == 0 {
		return false
	}
	null, err := os.Stat(os.DevNull)
	return err != nil || !os.SameFile(in, null)
}

// besideProgram returns the folder of the program, if it is a place for other files, too: not one for programs only.
func besideProgram(program, path string) string {
	dir := filepath.Dir(program)
	if app, _, ok := strings.Cut(filepath.ToSlash(program), ".app/Contents/"); ok { // the Mac shows the application as one file
		dir = filepath.Dir(filepath.FromSlash(app))
		if filepath.Base(dir) == "Applications" {
			return ""
		}
	}
	if slices.ContainsFunc(filepath.SplitList(path), func(p string) bool { return p != "" && filepath.Clean(p) == dir }) {
		return ""
	}
	return dir
}

// startFolder returns the folder that the window offers at first. here: the current folder was chosen by somebody.
func startFolder(here bool) (string, error) {
	var try []string
	if here || runtime.GOOS == "windows" { // Windows starts a program in its folder, or in that of the shortcut
		if dir, err := os.Getwd(); err == nil {
			try = append(try, dir)
		}
	}
	if program, err := os.Executable(); err == nil {
		if dir := besideProgram(program, os.Getenv("PATH")); dir != "" {
			try = append(try, dir)
		}
	}
	for _, dir := range try {
		if usable(dir) == nil {
			return dir, nil
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(home, "ivaldimaps")
	return dir, os.MkdirAll(dir, 0o755)
}
