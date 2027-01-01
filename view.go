// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The viewer: a small web server for this computer only, and a page that draws the map in the browser.

//go:embed web
var webFiles embed.FS

const (
	afterClose = 10 * time.Second // time for a page to come back after it was closed, e.g. when it is loaded again
	afterLoss  = time.Minute      // the same when it only went silent, e.g. because the browser was stopped
)

type viewOptions struct {
	in        string
	port      int
	noBrowser bool
	terminal  bool
	light     bool
	lines     string // dots, blocks, coarse or "": what is usually good in this terminal
	colors    string // full, 256 or "": what the terminal is known for
}

func parseView(args []string) (o viewOptions, err error) {
	f := flag.NewFlagSet("view", flag.ContinueOnError)
	f.SetOutput(discard{})
	f.IntVar(&o.port, "port", 0, "")
	f.BoolVar(&o.noBrowser, "no-browser", false, "")
	f.BoolVar(&o.terminal, "terminal", false, "")
	f.BoolVar(&o.light, "light", false, "")
	f.StringVar(&o.colors, "colors", "", "")
	f.StringVar(&o.lines, "lines", "", "")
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
		return o, errors.New("usage: ivaldi view MAP.pmtiles [options]\nexample: ivaldi view liberecky.pmtiles")
	case len(rest) > 0:
		return o, fmt.Errorf("unexpected '%s'", rest[0])
	case o.port < 0 || o.port > 65535:
		return o, errors.New("--port must be 1 to 65535")
	case o.terminal && (o.port != 0 || o.noBrowser):
		return o, errors.New("--terminal needs no browser: leave out --port and --no-browser")
	case !o.terminal && (o.light || o.colors != "" || o.lines != ""):
		return o, errors.New("--light, --lines and --colors are for --terminal")
	case o.lines != "" && o.lines != "dots" && o.lines != "blocks" && o.lines != "coarse":
		return o, errors.New("--lines must be dots, blocks or coarse")
	case o.colors != "" && o.colors != "full" && o.colors != "256":
		return o, errors.New("--colors must be full or 256")
	case strings.EqualFold(filepath.Ext(o.in), ".img"):
		return o, errors.New("maps for Garmin devices (.img) cannot be shown, only the PMTiles map they are made from")
	}
	return o, nil
}

// openMap opens a map file for reading. The caller closes the file.
func openMap(path string) (*source, *os.File, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	st, err := f.Stat()
	if err == nil && st.IsDir() {
		err = errors.New("this is a folder")
	}
	var s *source
	if err == nil {
		s, err = openSource(func(off, n uint64) ([]byte, error) {
			b := make([]byte, n)
			_, err := f.ReadAt(b, int64(off))
			return b, err
		}, st.Size())
	}
	if err != nil {
		f.Close()
		return nil, nil, fmt.Errorf("%s: %w", path, err)
	}
	return s, f, nil
}

// mapInfo is what the page has to know about the map.
type mapInfo struct {
	Name      string     `json:"name"`
	File      string     `json:"file"`
	Size      string     `json:"size"`
	Tiles     uint64     `json:"tiles"`
	MinZoom   int        `json:"minzoom"`
	MaxZoom   int        `json:"maxzoom"`
	Bounds    [4]float64 `json:"bounds"`
	Layers    []string   `json:"layers"`
	Without   []string   `json:"without"`
	Credit    string     `json:"credit"`
	Generator string     `json:"generator"`
	Data      string     `json:"data"` // time of the OpenStreetMap data
}

func (s *source) info(file string, length int64) (mapInfo, error) {
	h := s.head
	m := mapInfo{File: filepath.Base(file), Size: size(length), Tiles: h.Addressed, MinZoom: int(h.MinZoom), MaxZoom: int(h.MaxZoom),
		Bounds: [4]float64{float64(h.West) / 1e7, float64(h.South) / 1e7, float64(h.East) / 1e7, float64(h.North) / 1e7},
		Layers: []string{}, Without: []string{}}
	meta, err := readMeta(h, s.read)
	if err != nil {
		return m, err
	}
	m.Name, m.Credit, m.Generator = propText(meta["name"]), propText(meta["attribution"]), propText(meta["generator"])
	m.Data = propText(meta["planetiler:osm:osmosisreplicationtime"])
	if m.Name == "" {
		m.Name = m.File
	}
	if w := propText(meta["without"]); w != "" {
		m.Without = strings.Split(w, ",")
	}
	layers, _ := meta["vector_layers"].([]any)
	for _, l := range layers {
		if l, ok := l.(map[string]any); ok && propText(l["id"]) != "" {
			m.Layers = append(m.Layers, propText(l["id"]))
		}
	}
	return m, nil
}

// openView opens a map to look at it. The caller closes the file.
func openView(path string) (*source, *os.File, mapInfo, error) {
	s, f, err := openMap(path)
	if err != nil {
		return nil, nil, mapInfo{}, err
	}
	var info mapInfo
	st, err := f.Stat()
	if err == nil {
		info, err = s.info(path, st.Size())
	}
	if err != nil {
		f.Close()
		return nil, nil, info, fmt.Errorf("%s: %w", path, err)
	}
	return s, f, info, nil
}

// audience counts the open pages and tells when the last one is gone.
type audience struct {
	mu                    sync.Mutex
	pages                 int
	bye                   time.Time
	timer                 *time.Timer
	afterClose, afterLoss time.Duration
	gone                  func()
}

func (a *audience) enter() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.pages++
	a.bye = time.Time{}
	if a.timer != nil {
		a.timer.Stop()
	}
}

func (a *audience) leave() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.pages--
	a.wait()
}

// closing is called when a page says goodbye: shortly before or after its connection ends.
func (a *audience) closing() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.bye = time.Now()
	a.wait()
}

func (a *audience) wait() {
	if a.pages > 0 {
		return
	}
	d := a.afterLoss
	if time.Since(a.bye) < 5*time.Second {
		d = a.afterClose
	}
	a.waitFor(d)
}

func (a *audience) waitFor(d time.Duration) {
	if a.timer != nil {
		a.timer.Stop()
	}
	a.timer = time.AfterFunc(d, func() {
		a.mu.Lock()
		empty := a.pages == 0
		a.mu.Unlock()
		if empty {
			a.gone()
		}
	})
}

// Windows may have other ideas about the types, so they are set here.
var webTypes = map[string]string{".html": "text/html; charset=utf-8", ".css": "text/css; charset=utf-8", ".js": "text/javascript; charset=utf-8",
	".mjs": "text/javascript; charset=utf-8", ".svg": "image/svg+xml"}

// addPage answers with a page and with the files it needs.
func addPage(mux *http.ServeMux, page string) error {
	web, err := fs.Sub(webFiles, "web")
	if err != nil {
		return err
	}
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", webTypes[".html"])
		http.ServeFileFS(w, r, web, page)
	})
	mux.HandleFunc("GET /web/{file...}", func(w http.ResponseWriter, r *http.Request) {
		file := r.PathValue("file")
		kind, ok := webTypes[path.Ext(file)]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", kind)
		http.ServeFileFS(w, r, web, file)
	})
	return nil
}

func answer(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func tileOf(r *http.Request) (z, x, y int, ok bool) {
	z, e1 := strconv.Atoi(r.PathValue("z"))
	x, e2 := strconv.Atoi(r.PathValue("x"))
	y, e3 := strconv.Atoi(r.PathValue("y"))
	return z, x, y, errors.Join(e1, e2, e3) == nil && z >= 0 && z <= 26 && x >= 0 && y >= 0 && x < 1<<z && y < 1<<z
}

func sendTile(w http.ResponseWriter, b []byte, compression uint8) {
	if len(b) == 0 {
		w.WriteHeader(http.StatusNoContent) // nothing there
		return
	}
	w.Header().Set("Content-Type", "application/vnd.mapbox-vector-tile")
	if compression == compressGzip {
		w.Header().Set("Content-Encoding", "gzip")
	}
	w.Write(b)
}

// addBye takes the goodbye of a page.
func addBye(mux *http.ServeMux, who *audience) {
	mux.HandleFunc("POST /bye", func(w http.ResponseWriter, _ *http.Request) {
		who.closing()
		w.WriteHeader(http.StatusNoContent)
	})
}

// mapPages answers the requests of the page that shows one map.
func mapPages(s *source, info mapInfo, who *audience) (*http.ServeMux, error) {
	mux := http.NewServeMux()
	if err := addPage(mux, "view.html"); err != nil {
		return nil, err
	}
	mux.HandleFunc("GET /map.json", func(w http.ResponseWriter, _ *http.Request) { answer(w, info) })
	mux.HandleFunc("GET /tiles/{z}/{x}/{y}", func(w http.ResponseWriter, r *http.Request) {
		z, x, y, ok := tileOf(r)
		if !ok {
			http.NotFound(w, r)
			return
		}
		var b []byte
		if e, ok := s.find(tileID(z, x, y)); ok {
			var err error
			if b, err = s.read(s.head.DataOffset+e.off, uint64(e.length)); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		}
		sendTile(w, b, s.head.TileComp)
	})
	mux.HandleFunc("GET /alive", func(w http.ResponseWriter, r *http.Request) {
		who.enter()
		defer who.leave()
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "retry: 2000\ndata: hello\n\n")
		if err := http.NewResponseController(w).Flush(); err != nil {
			return
		}
		<-r.Context().Done()
	})
	addBye(mux, who)
	return mux, nil
}

// guard lets only the own pages in. Every address starts with a random key, so that neither other users of
// this computer nor other pages in the browser can read the map or start something.
func guard(key string, inner http.Handler) http.Handler {
	inner = http.StripPrefix("/"+key, inner)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		// another name may be a page elsewhere whose name was pointed to this computer
		if host != "127.0.0.1" && host != "localhost" || !strings.HasPrefix(r.URL.Path, "/"+key+"/") {
			http.NotFound(w, r)
			return
		}
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; worker-src 'self' blob:; style-src 'self' 'unsafe-inline'; "+
			"img-src 'self' data: blob:; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		inner.ServeHTTP(w, r)
	})
}

// hasScreen: over ssh and without a graphical desktop there is no browser to open.
func hasScreen() bool {
	if os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_TTY") != "" {
		return false
	}
	if runtime.GOOS == "linux" {
		return os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != ""
	}
	return true
}

// serve answers the browser on this computer until the context ends. what is the thing that opens there.
func serve(ctx context.Context, h http.Handler, port int, noBrowser bool, what string) error {
	ln, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		return err
	}
	key := rand.Text()
	server := &http.Server{Handler: guard(key, h), ReadHeaderTimeout: 10 * time.Second, BaseContext: func(net.Listener) context.Context { return ctx }}
	failed := make(chan error, 1)
	go func() { failed <- server.Serve(ln) }()
	defer server.Close()

	port = ln.Addr().(*net.TCPAddr).Port
	url := fmt.Sprintf("http://127.0.0.1:%d/%s/", port, key)
	fmt.Printf("  %s\n\n", url)
	switch {
	case noBrowser:
		fmt.Println("Open this address in a browser on this computer.")
	case !hasScreen():
		fmt.Printf("Open this address in a browser on this computer. From another one, connect first with\n\n  ssh -L %d:127.0.0.1:%d USER@THIS-COMPUTER\n\nand then open the same address there.\n", port, port)
	default:
		if err := openBrowser(url); err != nil {
			fmt.Println("No browser could be started. Open the address yourself.")
		} else {
			fmt.Printf("%s opens in your browser. If it does not, open the address yourself.\n", what)
		}
	}
	fmt.Println("ivaldi ends when you close the page, or with Ctrl+C.")
	select {
	case <-ctx.Done():
		return nil
	case err := <-failed:
		return err
	}
}

func view(ctx context.Context, o viewOptions) error {
	if o.terminal {
		return viewTerminal(ctx, o)
	}
	s, f, info, err := openView(o.in)
	if err != nil {
		return err
	}
	defer f.Close()
	ctx, end := context.WithCancel(ctx)
	defer end()
	h, err := mapPages(s, info, &audience{afterClose: afterClose, afterLoss: afterLoss, gone: end})
	if err != nil {
		return err
	}
	fmt.Printf("%s, %s, zoom %d to %d\n\n", o.in, info.Size, info.MinZoom, info.MaxZoom)
	if !o.noBrowser && !hasScreen() {
		fmt.Printf("To look at the map right here in the terminal: ivaldi view --terminal %s\n\n", o.in)
	}
	return serve(ctx, h, o.port, o.noBrowser, "The map")
}
