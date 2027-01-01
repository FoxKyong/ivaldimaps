// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/paulmach/orb"
	"github.com/paulmach/orb/geojson"
)

// The graphical interface: a page in the browser, answered by the same small web server as the viewer. It turns
// the choices into the options of the command line, so that both do the same and check the same.

const beforeFirst = 10 * time.Minute // time to open the page at all

type guiOptions struct {
	port      int
	noBrowser bool
	work      string
}

func parseGui(args []string) (o guiOptions, err error) {
	f := flag.NewFlagSet("gui", flag.ContinueOnError)
	f.SetOutput(discard{})
	f.IntVar(&o.port, "port", 0, "")
	f.BoolVar(&o.noBrowser, "no-browser", false, "")
	f.StringVar(&o.work, "work-dir", "", "")
	if err = f.Parse(args); err != nil {
		return
	}
	if f.NArg() > 0 {
		return o, fmt.Errorf("unexpected '%s'", f.Arg(0))
	}
	if o.port < 0 || o.port > 65535 {
		return o, errors.New("--port must be 1 to 65535")
	}
	return o, nil
}

// wish is what was chosen on the page.
type wish struct {
	Region   string     `json:"region"`
	Bbox     [4]float64 `json:"bbox"` // if there is no region
	Name     string     `json:"name"`
	Folder   string     `json:"folder"`
	Format   string     `json:"format"`   // pmtiles, garmin or meshtastic
	Pictures int        `json:"pictures"` // most detailed zoom of a map for Meshtastic
	Style    string     `json:"style"`
	Contours bool       `json:"contours"`
	Hiking   bool       `json:"hiking"`
	Step     int        `json:"step"`
	MaxZoom  int        `json:"maxzoom"`
	Without  []string   `json:"without"`
	Thin     bool       `json:"thin"`
	Refresh  bool       `json:"refresh"`
	Replace  bool       `json:"replace"`
	work     string     // the working folder; "": not to be told
}

type plan struct {
	build options
	// the map for a device is made from the PMTiles map, which stays to look at
	garmin     *garminOptions
	meshtastic *meshtasticOptions
	commands   []string // the same for the command line
}

func (p plan) files() []string {
	if p.garmin != nil {
		return []string{p.build.out, p.garmin.out}
	}
	if p.meshtastic != nil {
		return []string{p.build.out, p.meshtastic.file()}
	}
	return []string{p.build.out}
}

// fileName makes a name for a file that every system accepts.
func fileName(name string) string {
	s := strings.Map(func(r rune) rune {
		switch {
		case strings.ContainsRune(`:/\`, r):
			return '-'
		case unicode.IsControl(r) || strings.ContainsRune(`<>"|?*`, r):
			return -1
		}
		return r
	}, strings.TrimSpace(name))
	if r := []rune(s); len(r) > 80 {
		s = string(r[:80])
	}
	s = strings.Trim(s, " .-")
	base, _, _ := strings.Cut(strings.ToUpper(s), ".")
	if slices.Contains([]string{"CON", "PRN", "AUX", "NUL"}, base) || len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) {
		s = "map " + s // names of devices on Windows
	}
	return s
}

func folderPath(folder string) (string, error) {
	folder = strings.TrimSpace(folder)
	if folder == "~" || strings.HasPrefix(folder, "~/") || strings.HasPrefix(folder, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		folder = filepath.Join(home, folder[1:])
	}
	if !filepath.IsAbs(folder) {
		return "", errors.New("give the whole path of the folder")
	}
	return filepath.Clean(folder), nil
}

func quote(args []string) string {
	out := []string{"ivaldi"}
	for _, a := range args {
		plain := a != "" && !strings.ContainsFunc(a, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("-_./,=:+@", r) && !(r == '\\' && runtime.GOOS == "windows")
		})
		if !plain {
			if runtime.GOOS == "windows" {
				a = `"` + a + `"`
			} else {
				a = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
			}
		}
		out = append(out, a)
	}
	return strings.Join(out, " ")
}

func (w wish) plan() (p plan, err error) {
	folder, err := folderPath(w.Folder)
	if err != nil {
		return p, err
	}
	name := strings.TrimSpace(w.Name)
	file := fileName(name)
	if file == "" {
		return p, errors.New("the map needs a name")
	}
	args := []string{"build"}
	if w.Region != "" {
		args = append(args, "--region", w.Region)
	} else {
		var v []string
		for _, f := range w.Bbox {
			v = append(v, strconv.FormatFloat(f, 'f', -1, 64))
		}
		box := strings.Join(v, ",")
		if _, err := parseBbox(box); err != nil {
			return p, errors.New("the rectangle needs west < east and south < north")
		}
		args = append(args, "--bbox", box)
	}
	out := filepath.Join(folder, file+".pmtiles")
	args = append(args, "-o", out)
	if name != file {
		args = append(args, "--name", name)
	}
	if w.MaxZoom != 15 {
		args = append(args, "--maxzoom", strconv.Itoa(w.MaxZoom))
	}
	if !w.Contours || !w.Hiking {
		layers := "base"
		if w.Contours {
			layers += ",contours"
		}
		if w.Hiking {
			layers += ",hiking"
		}
		args = append(args, "--layers", layers)
	}
	if w.Contours && w.Step != 10 {
		args = append(args, "--contour-step", strconv.Itoa(w.Step))
	}
	if len(w.Without) > 0 {
		args = append(args, "--without", strings.Join(w.Without, ","))
	}
	if w.Thin && w.Format != "garmin" {
		args = append(args, "--thin-paths", "on")
	}
	if w.Refresh {
		args = append(args, "--refresh")
	}
	if w.Replace {
		args = append(args, "--force")
	}
	if w.work != "" {
		args = append(args, "--work-dir", w.work)
	}
	if p.build, err = parse(args[1:]); err != nil {
		return p, err
	}
	p.commands = append(p.commands, quote(args))
	switch w.Format {
	case "pmtiles":
	case "garmin":
		if w.MaxZoom <= blockZoom {
			return p, fmt.Errorf("a map for Garmin devices needs a detail of %d or more", blockZoom+1)
		}
		args = []string{"garmin", out, "-o", filepath.Join(folder, file+".img")}
		if name != file {
			args = append(args, "--name", name)
		}
		if w.Style != "standard" {
			args = append(args, "--style", w.Style)
		}
		if !w.Thin {
			args = append(args, "--thin-paths", "off")
		}
		if w.Replace {
			args = append(args, "--force")
		}
		g, err := parseGarmin(args[1:])
		if err != nil {
			return p, err
		}
		p.garmin = &g
		p.commands = append(p.commands, quote(args))
	case "meshtastic":
		if w.Pictures > w.MaxZoom+2 {
			return p, fmt.Errorf("pictures up to zoom %d need a map with a detail of %d or more", w.Pictures, w.Pictures-2)
		}
		args = []string{"meshtastic", out, "-o", folder}
		if len(file) > meshtasticName { // the same name as without the option, but the page shows it
			file = shortName(file)
			args = append(args, "--name", file)
		}
		if w.Pictures != 15 {
			args = append(args, "--maxzoom", strconv.Itoa(w.Pictures))
		}
		if w.Thin {
			args = append(args, "--thin-paths", "on")
		}
		if w.Replace {
			args = append(args, "--force")
		}
		m, err := parseMeshtastic(args[1:])
		if err != nil {
			return p, err
		}
		p.meshtastic = &m
		p.commands = append(p.commands, quote(args))
	default:
		return p, errors.New("the format must be pmtiles, garmin or meshtastic")
	}
	return p, nil
}

type progressOf struct {
	Done  int64 `json:"done"`
	Total int64 `json:"total"`
}

// mapFile is a finished map in the folder.
type mapFile struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
	Size string `json:"size"`
	Time string `json:"time"`
	View bool   `json:"view"` // the viewer can show it
}

// job is one map that is being made or was made last.
type job struct {
	ID       int                   `json:"id"` // 0: nothing was made yet
	Name     string                `json:"name"`
	Garmin   bool                  `json:"garmin"`
	Mesh     bool                  `json:"meshtastic"`
	Contours bool                  `json:"contours"`
	Hiking   bool                  `json:"hiking"`
	Running  bool                  `json:"running"`
	Stopped  bool                  `json:"stopped"`
	Error    string                `json:"error"`
	Steps    map[string]progressOf `json:"steps"`
	Lines    []string              `json:"lines"`
	Files    []mapFile             `json:"files"`
	Began    time.Time             `json:"began"`
	Seconds  int                   `json:"seconds"` // when it is over
}

type shownMap struct {
	f     *os.File
	mod   time.Time
	pages http.Handler
}

type gui struct {
	ctx    context.Context
	end    func()
	start  string // the folder for maps and downloads if nothing else was chosen
	config string // the file with the choices
	world  *world
	who    *audience
	make   func(ctx context.Context, p plan) error // replaced in tests

	mu      sync.Mutex
	list    regions
	paths   []string // of the maps on the page; the index is their number
	views   map[int]*shownMap
	job     job
	stop    context.CancelFunc
	over    chan struct{} // closed when no job is running
	changed chan struct{} // closed at every change of the job
	leave   bool          // the last page is gone
	work    string        // the working folder; "": given by IVALDI_CACHE, so it cannot be changed here
}

func newGui(ctx context.Context, end func(), start, config string) *gui {
	g := &gui{ctx: ctx, end: end, start: start, config: config, world: &world{ctx: ctx}, views: map[int]*shownMap{},
		over: make(chan struct{}), changed: make(chan struct{})}
	close(g.over)
	g.work = g.chosen().Work
	g.world.move(workIn(g.work))
	g.job.Steps, g.job.Lines, g.job.Files = map[string]progressOf{}, []string{}, []mapFile{}
	g.who = &audience{afterClose: afterClose, afterLoss: afterLoss, gone: g.gone}
	g.make = func(ctx context.Context, p plan) error {
		err := build(ctx, p.build, g.world.folder())
		switch {
		case err != nil:
			return err
		case p.garmin != nil:
			return convertGarmin(ctx, *p.garmin)
		case p.meshtastic != nil:
			return convertMeshtastic(ctx, *p.meshtastic)
		}
		return nil
	}
	return g
}

// gone: the last page was closed. A map that is being made is finished first.
func (g *gui) gone() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.job.Running {
		g.leave = true
		fmt.Println("The page is closed. The map is finished first; Ctrl+C stops it.")
		return
	}
	g.end()
}

func (g *gui) regions(ctx context.Context) (regions, error) {
	g.mu.Lock()
	list := g.list
	g.mu.Unlock()
	if list != nil {
		return list, nil
	}
	cache := g.world.folder()
	err := os.MkdirAll(cache, 0o755)
	if err == nil {
		list, err = loadRegions(ctx, cache)
	}
	if err == nil {
		g.mu.Lock()
		g.list = list
		g.mu.Unlock()
	}
	return list, err
}

// change edits the job and tells the pages. The lock must be held.
func (g *gui) change(f func(j *job)) {
	f(&g.job)
	close(g.changed)
	g.changed = make(chan struct{})
}

var errBusy = errors.New("another map is being made")

// existsError tells which files would be replaced.
type existsError []string

func (e existsError) Error() string { return strings.Join(e, ", ") + " exists" }

func (g *gui) begin(w wish) error {
	p, err := g.plan(w)
	if err != nil {
		return err
	}
	var there existsError
	for _, f := range p.files() {
		if _, err := os.Stat(f); err == nil {
			if rel, err := filepath.Rel(filepath.Dir(p.build.out), f); err == nil {
				f = rel // the files of one map may differ by their folders only
			}
			there = append(there, f)
		}
	}
	if len(there) > 0 && !w.Replace {
		return there
	}
	if err := os.MkdirAll(filepath.Dir(p.build.out), 0o755); err != nil {
		return err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.job.Running {
		return errBusy
	}
	for i, path := range g.paths { // Windows does not replace open files
		if v := g.views[i]; v != nil && slices.Contains(p.files(), path) {
			v.f.Close()
			delete(g.views, i)
		}
	}
	g.remember(func(f *folders) { f.Maps = filepath.Dir(p.build.out) })
	ctx, stop := context.WithCancel(g.ctx)
	g.stop = stop
	over := make(chan struct{})
	g.over = over
	g.change(func(j *job) {
		*j = job{ID: j.ID + 1, Name: strings.TrimSpace(w.Name), Garmin: p.garmin != nil, Mesh: p.meshtastic != nil, Contours: w.Contours && w.MaxZoom >= 11, Hiking: w.Hiking, Running: true,
			Steps: map[string]progressOf{}, Lines: []string{}, Files: []mapFile{}, Began: time.Now()}
	})
	listen(listener{
		line: func(text string) {
			g.mu.Lock()
			defer g.mu.Unlock()
			g.change(func(j *job) { j.Lines = append(j.Lines, text) })
		},
		step: func(name string, done, total int64) {
			g.mu.Lock()
			defer g.mu.Unlock()
			g.change(func(j *job) { j.Steps[name] = progressOf{done, total} })
		},
	})
	go func() {
		defer close(over)
		err := g.make(ctx, p)
		listen(listener{})
		stopped := ctx.Err() != nil
		stop()
		g.mu.Lock()
		defer g.mu.Unlock()
		g.change(func(j *job) {
			j.Running, j.Seconds = false, int(time.Since(j.Began).Seconds()+0.5)
			switch {
			case stopped:
				j.Stopped = true
			case err != nil:
				j.Error = err.Error()
			default:
				for _, f := range p.files() {
					if m, err := g.fileOf(f); err == nil {
						if rel, err := filepath.Rel(filepath.Dir(p.build.out), f); err == nil {
							m.Name = rel
						}
						j.Files = append(j.Files, m)
					}
				}
			}
		})
		if err != nil && !stopped {
			fmt.Fprintln(os.Stderr, "error:", err)
		}
		if g.leave {
			g.end()
		}
	}()
	return nil
}

// fileOf gives a map its number. The lock must be held.
func (g *gui) fileOf(path string) (mapFile, error) {
	st, err := os.Stat(path)
	if err != nil {
		return mapFile{}, err
	}
	i := slices.Index(g.paths, path)
	if i < 0 {
		i = len(g.paths)
		g.paths = append(g.paths, path)
	}
	return mapFile{i, filepath.Base(path), size(st.Size()), st.ModTime().Format("2006-01-02 15:04"), hasVectors(path)}, nil
}

// hasVectors tells if a map is one for the viewer: not a Garmin map, and not one made of pictures.
func hasVectors(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	b := make([]byte, headerSize)
	if _, err := io.ReadFull(f, b); err != nil {
		return false
	}
	h, err := readHeader(b)
	return err == nil && h.TileType == typeMvt
}

func (g *gui) maps(folder string) ([]mapFile, error) {
	files, err := os.ReadDir(folder)
	if errors.Is(err, os.ErrNotExist) {
		return []mapFile{}, nil // it is made with the first map
	}
	if err != nil {
		return nil, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	out := []mapFile{}
	for _, f := range files {
		ext := strings.ToLower(filepath.Ext(f.Name()))
		if f.IsDir() || ext != ".pmtiles" && ext != ".img" {
			continue
		}
		if m, err := g.fileOf(filepath.Join(folder, f.Name())); err == nil {
			out = append(out, m)
		}
	}
	slices.SortStableFunc(out, func(a, b mapFile) int { return cmp.Compare(b.Time, a.Time) })
	return out[:min(len(out), 200)], nil
}

// viewOf returns the pages that show a map. A file that was replaced meanwhile is opened again.
func (g *gui) viewOf(n int) (http.Handler, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if n < 0 || n >= len(g.paths) {
		return nil, errors.New("unknown map")
	}
	st, err := os.Stat(g.paths[n])
	v := g.views[n]
	if v != nil && err == nil && st.ModTime().Equal(v.mod) {
		return v.pages, nil
	}
	if v != nil {
		v.f.Close()
		delete(g.views, n)
	}
	if err != nil {
		return nil, err
	}
	s, f, info, err := openView(g.paths[n])
	if err != nil {
		return nil, err
	}
	pages, err := mapPages(s, info, g.who)
	if err != nil {
		f.Close()
		return nil, err
	}
	g.views[n] = &shownMap{f, st.ModTime(), pages}
	return pages, nil
}

// folders were chosen in the window. The file has only those that differ from the start folder, so that the others
// follow the place where ivaldi is started.
type folders struct {
	Maps string `json:"maps,omitempty"`
	Work string `json:"work,omitempty"`
}

func (g *gui) chosen() (f folders) {
	if b, err := os.ReadFile(g.config); err == nil {
		json.Unmarshal(b, &f)
	}
	for _, s := range []*string{&f.Maps, &f.Work} {
		if !filepath.IsAbs(*s) || usable(*s) != nil { // e.g. on a disk that is not connected
			*s = g.start
		}
	}
	return
}

// remember keeps a choice. It is not important, so errors are not told.
func (g *gui) remember(change func(f *folders)) {
	if g.config == "" {
		return
	}
	var f folders
	if b, err := os.ReadFile(g.config); err == nil {
		json.Unmarshal(b, &f)
	}
	change(&f)
	for _, s := range []*string{&f.Maps, &f.Work} {
		if *s == g.start {
			*s = ""
		}
	}
	if b, err := json.Marshal(f); err == nil && os.MkdirAll(filepath.Dir(g.config), 0o755) == nil {
		os.WriteFile(g.config, b, 0o644)
	}
}

// plan is the plan of the wish, with the working folder of the window.
func (g *gui) plan(w wish) (plan, error) {
	g.mu.Lock()
	w.work = g.work
	g.mu.Unlock()
	return w.plan()
}

// moveWork changes the working folder. What is in the old one stays there.
func (g *gui) moveWork(folder string) error {
	folder, err := folderPath(folder)
	if err == nil {
		err = usable(folder)
	}
	if err != nil {
		return err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	switch {
	case g.work == "":
		return errors.New("the working folder is given by IVALDI_CACHE")
	case g.job.Running:
		return errBusy
	}
	g.work = folder
	g.world.move(workIn(folder))
	g.remember(func(f *folders) { f.Work = folder })
	return nil
}

func (g *gui) clearWork() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.job.Running {
		return errBusy
	}
	return clearWork(g.world.folder())
}

// workInfo tells the page about the folders. maps is the folder for maps that is on the page.
func (g *gui) workInfo(maps string) map[string]any {
	g.mu.Lock()
	work := g.work
	g.mu.Unlock()
	path := g.world.folder()
	free, _ := space(path)
	out := map[string]any{"folder": work, "path": path, "size": workSize(path), "free": free, "start": g.start}
	if maps, err := folderPath(maps); err == nil {
		out["mapsfree"], _ = space(maps)
	}
	return out
}

// areaOf returns the area of the wish, and the extracts that are needed for its hiking routes.
func (g *gui) areaOf(ctx context.Context, o options) (area orb.MultiPolygon, sources regions, err error) {
	var list regions
	if o.region != "" || o.hiking {
		if list, err = g.regions(ctx); err != nil {
			return
		}
	}
	if o.region != "" {
		r, err := list.find(o.region)
		if err != nil {
			return nil, nil, err
		}
		area, sources = r.shape, regions{r}
	} else if area, err = parseBbox(o.bbox); err != nil {
		return
	}
	switch {
	case !o.hiking:
		sources = nil
	case sources == nil:
		sources = list.covering(area)
	}
	return
}

func (g *gui) pages() (http.Handler, error) {
	mux := http.NewServeMux()
	if err := addPage(mux, "make.html"); err != nil {
		return nil, err
	}
	addBye(mux, g.who)
	fail := func(w http.ResponseWriter, code int, err error) { http.Error(w, err.Error(), code) }
	// input reads what the page sends; a page elsewhere cannot send this type without being asked first
	input := func(w http.ResponseWriter, r *http.Request, v any) bool {
		if r.Header.Get("Content-Type") != "application/json" {
			fail(w, http.StatusUnsupportedMediaType, errors.New("JSON is needed"))
			return false
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(v); err != nil {
			fail(w, http.StatusBadRequest, err)
			return false
		}
		return true
	}
	mux.HandleFunc("GET /setup.json", func(w http.ResponseWriter, _ *http.Request) {
		answer(w, map[string]any{"version": version, "folder": g.chosen().Maps, "screen": hasScreen(), "planetzoom": planetZoom})
	})
	mux.HandleFunc("GET /regions.json", func(w http.ResponseWriter, r *http.Request) {
		list, err := g.regions(r.Context())
		if err != nil {
			fail(w, http.StatusBadGateway, err)
			return
		}
		fc := geojson.NewFeatureCollection()
		for _, i := range list {
			f := geojson.NewFeature(i.shape)
			f.Properties = geojson.Properties{"id": i.id, "name": i.name, "parent": i.parent, "size": i.size}
			fc.Append(f)
		}
		answer(w, fc)
	})
	mux.HandleFunc("GET /planet/{z}/{x}/{y}", func(w http.ResponseWriter, r *http.Request) {
		z, x, y, ok := tileOf(r)
		if !ok || z > planetZoom {
			http.NotFound(w, r)
			return
		}
		b, err := g.world.tile(r.Context(), z, x, y)
		if err != nil {
			fail(w, http.StatusBadGateway, err)
			return
		}
		sendTile(w, b, compressGzip)
	})
	mux.HandleFunc("GET /maps.json", func(w http.ResponseWriter, r *http.Request) {
		folder, err := folderPath(r.URL.Query().Get("folder"))
		var list []mapFile
		if err == nil {
			list, err = g.maps(folder)
		}
		if err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		answer(w, list)
	})
	mux.HandleFunc("GET /work.json", func(w http.ResponseWriter, r *http.Request) { answer(w, g.workInfo(r.URL.Query().Get("maps"))) })
	// the working folder is moved or cleared
	work := func(do func(folder string) error) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			var c struct{ Folder, Maps string }
			if !input(w, r, &c) {
				return
			}
			if err := do(c.Folder); err != nil {
				fail(w, http.StatusBadRequest, err)
				return
			}
			answer(w, g.workInfo(c.Maps))
		}
	}
	mux.HandleFunc("POST /work", work(g.moveWork))
	mux.HandleFunc("POST /clear", work(func(string) error { return g.clearWork() }))
	mux.HandleFunc("POST /check", func(w http.ResponseWriter, r *http.Request) {
		var c wish
		if !input(w, r, &c) {
			return
		}
		p, err := g.plan(c)
		if err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		area, sources, err := g.areaOf(r.Context(), p.build)
		if err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		e, err := g.world.estimate(r.Context(), area, sources, p.build)
		if p.meshtastic != nil && e.Map > 0 {
			e.Pictures = picturesSize(area, p.meshtastic.maxzoom)
		}
		out := map[string]any{"commands": p.commands, "file": p.files()[len(p.files())-1], "estimate": e}
		if err != nil {
			out["problem"] = err.Error() // the map can still be made, only its size is not known
		} else if s := shortage(g.world.folder(), filepath.Dir(p.build.out), e); s != "" {
			out["shortage"] = s
		}
		answer(w, out)
	})
	mux.HandleFunc("POST /make", func(w http.ResponseWriter, r *http.Request) {
		var c wish
		if !input(w, r, &c) {
			return
		}
		var there existsError
		switch err := g.begin(c); {
		case errors.As(err, &there):
			answer(w, map[string]any{"exists": there})
		case errors.Is(err, errBusy):
			fail(w, http.StatusConflict, err)
		case err != nil:
			fail(w, http.StatusBadRequest, err)
		default:
			answer(w, map[string]any{})
		}
	})
	mux.HandleFunc("POST /stop", func(w http.ResponseWriter, _ *http.Request) {
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.job.Running {
			g.stop()
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /show", func(w http.ResponseWriter, r *http.Request) {
		var c struct{ Folder string }
		if !input(w, r, &c) {
			return
		}
		folder, err := folderPath(c.Folder)
		if err == nil {
			var st os.FileInfo
			if st, err = os.Stat(folder); err == nil && !st.IsDir() {
				err = errors.New("this is not a folder") // a file would be started
			}
		}
		if err == nil {
			err = openFolder(folder)
		}
		if err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	// alive holds the connection of the page and tells about the job
	mux.HandleFunc("GET /alive", func(w http.ResponseWriter, r *http.Request) {
		g.who.enter()
		defer g.who.leave()
		g.mu.Lock()
		g.leave = false
		g.mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		c := http.NewResponseController(w)
		fmt.Fprint(w, "retry: 2000\n")
		for {
			g.mu.Lock()
			b, err := json.Marshal(g.job)
			changed := g.changed
			g.mu.Unlock()
			if err != nil {
				return
			}
			fmt.Fprintf(w, "data: %s\n\n", b)
			if c.Flush() != nil {
				return
			}
			select {
			case <-changed:
			case <-r.Context().Done():
				return
			}
			select { // not more often than the eye needs
			case <-time.After(150 * time.Millisecond):
			case <-r.Context().Done():
				return
			}
		}
	})
	mux.HandleFunc("/map/{n}/", func(w http.ResponseWriter, r *http.Request) {
		n, err := strconv.Atoi(r.PathValue("n"))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		pages, err := g.viewOf(n)
		if err != nil {
			fail(w, http.StatusNotFound, err)
			return
		}
		http.StripPrefix("/map/"+r.PathValue("n"), pages).ServeHTTP(w, r)
	})
	return mux, nil
}

func (g *gui) close() {
	g.mu.Lock()
	over := g.over
	g.mu.Unlock()
	<-over // the job removes its unfinished files
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, v := range g.views {
		v.f.Close()
	}
}

// runGui opens the window. here: the current folder is the one for maps and downloads, see startFolder.
func runGui(ctx context.Context, o guiOptions, here bool) error {
	start, err := startFolder(here)
	if err != nil {
		return err
	}
	config := ""
	if dir, err := os.UserConfigDir(); err == nil {
		config = filepath.Join(dir, "ivaldimaps", "window.json")
	}
	ctx, end := context.WithCancel(ctx)
	g := newGui(ctx, end, start, config)
	defer g.close()
	defer end()
	if o.work != "" { // for this time only
		if g.work, err = filepath.Abs(o.work); err == nil {
			err = usable(g.work)
		}
		if err != nil {
			return err
		}
		g.world.move(workIn(g.work))
	} else if dir := os.Getenv("IVALDI_CACHE"); dir != "" {
		if dir, err = filepath.Abs(dir); err != nil {
			return err
		}
		g.work = ""
		g.world.move(dir)
	}
	h, err := g.pages()
	if err != nil {
		return err
	}
	g.who.waitFor(beforeFirst)
	fmt.Print("ivaldi ", version, " makes offline maps. All commands: ivaldi help\n\n")
	return serve(ctx, h, o.port, o.noBrowser, "The window")
}
