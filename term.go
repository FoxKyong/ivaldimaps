// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/term"
)

// The viewer in the terminal: the same map as in the browser, made of characters.

const (
	askAgain  = 250 * time.Millisecond // how often the size of the terminal is checked
	escapeGap = 50 * time.Millisecond  // a single Esc is no beginning of another key after this time
	leastCols = 24
	leastRows = 8
)

type termMode int

const (
	modeMap termMode = iota
	modeHelp
	modeLayers
	modeObjects
	modeFind
)

// termApp is the state of the viewer, without the terminal, so that it can be tested.
type termApp struct {
	termView
	info       mapInfo
	cols, rows int // of the terminal; the last row is the status line
	mode       termMode
	message    string
	quit       bool

	chosenLines, chosenTheme bool // with the keys: to be kept

	text   []rune // what is looked for
	hits   []found
	chosen int
	names  *gazetteer // nil: not collected yet
	gather func()     // starts collecting

	objects []string
	first   int // the first line of the objects that is shown

	mouse   key // where the button was pressed
	dragged bool
	from    point
}

func newTermApp(src *source, info mapInfo, cols, rows int) *termApp {
	a := &termApp{info: info, cols: cols, rows: rows}
	a.src, a.theme = src, &darkTheme
	a.home()
	return a
}

func (a *termApp) box() (x0, y0, x1, y1 float64) {
	p, q := worldPoint(a.info.Bounds[0], a.info.Bounds[3]), worldPoint(a.info.Bounds[2], a.info.Bounds[1])
	return p.x, p.y, q.x, q.y
}

// home shows the whole map.
func (a *termApp) home() {
	x0, y0, x1, y1 := a.box()
	a.at = point{(x0 + x1) / 2, (y0 + y1) / 2}
	for a.z = closest; a.z > a.farthest(); a.z-- {
		if s := a.scale(); (x1-x0)*s <= float64(a.cols*dotsWide) && (y1-y0)*s <= float64((a.rows-1)*dotsHigh) {
			break
		}
	}
}

// farthest is the least zoom. A map without overviews has nothing to show before its first zoom.
func (a *termApp) farthest() int { return max(0, int(a.src.head.MinZoom)-2) }

func (a *termApp) move(dx, dy float64) { // in dots
	x0, y0, x1, y1 := a.box()
	a.at.x = max(x0, min(x1, a.at.x+dx/a.scale()))
	a.at.y = max(y0, min(y1, a.at.y+dy/a.scale()))
}

// zoom keeps the place under the given cell where it is.
func (a *termApp) zoom(by, x, y int) {
	z := max(a.farthest(), min(closest, a.z+by))
	if z == a.z {
		return
	}
	dx, dy := float64((x-a.cols/2)*dotsWide), float64((y-(a.rows-1)/2)*dotsHigh)
	a.move(dx, dy)
	a.z = z
	a.move(-dx, -dy)
}

func (a *termApp) place(x, y int) point {
	s := a.scale()
	return point{a.at.x + float64((x-a.cols/2)*dotsWide)/s, a.at.y + float64((y-(a.rows-1)/2)*dotsHigh)/s}
}

func (a *termApp) press(k key) {
	a.message = ""
	switch k.name {
	case "ctrl+c":
		a.quit = true
		return
	case "ctrl+l":
		return
	}
	if a.mode == modeFind {
		a.pressFind(k)
		return
	}
	if k.name == "esc" {
		a.mode = modeMap
		return
	}
	if a.mode == modeObjects {
		switch k.name {
		case "up", "k", "wheelup":
			a.first = max(0, a.first-1)
			return
		case "down", "j", "wheeldown":
			a.first++
			return
		case "pgup":
			a.first = max(0, a.first-a.rows/2)
			return
		case "pgdown", " ":
			a.first += a.rows / 2
			return
		case "enter":
			a.mode = modeMap
			return
		}
	}
	wide, high := float64(a.cols*dotsWide), float64((a.rows-1)*dotsHigh)
	middleX, middleY := a.cols/2, (a.rows-1)/2
	switch k.name {
	case "q", "Q":
		a.quit = true
	case "left", "h":
		a.move(-wide/10, 0)
	case "right", "l":
		a.move(wide/10, 0)
	case "up", "k":
		a.move(0, -high/8)
	case "down", "j":
		a.move(0, high/8)
	case "shift+left", "H":
		a.move(-wide/2, 0)
	case "shift+right", "L":
		a.move(wide/2, 0)
	case "shift+up", "K":
		a.move(0, -high/2)
	case "shift+down", "J":
		a.move(0, high/2)
	case "+", "=", "pgup", "a":
		a.zoom(1, middleX, middleY)
	case "-", "_", "pgdown", "z":
		a.zoom(-1, middleX, middleY)
	case "wheelup":
		a.zoom(1, k.x, k.y)
	case "wheeldown":
		a.zoom(-1, k.x, k.y)
	case "home", "0":
		a.home()
	case "1", "2", "3", "4", "5", "6", "7":
		i := int(k.name[0] - '1')
		a.off[i] = !a.off[i]
		a.message = termLayers[i] + ": " + onOff(!a.off[i])
	case "v", "tab":
		a.toggle(modeLayers)
	case "?":
		a.toggle(modeHelp)
	case "t":
		a.chosenTheme = true
		if a.theme == &darkTheme {
			a.theme = &lightTheme
		} else {
			a.theme = &darkTheme
		}
	case "d":
		a.ink, a.chosenLines = (a.ink+1)%len(inks), true
		a.message = "lines: " + inks[a.ink].name
	case "/", "f":
		a.mode, a.text, a.hits, a.chosen = modeFind, nil, nil, 0
		if a.names == nil && a.gather != nil {
			a.names = &gazetteer{}
			a.gather()
		}
	case "enter", " ":
		a.look(middleX, middleY)
	case "press":
		a.mouse, a.dragged, a.from = k, false, a.at
	case "drag":
		if a.mouse.name != "" {
			a.dragged = true
			a.at = a.from
			a.move(float64((a.mouse.x-k.x)*dotsWide), float64((a.mouse.y-k.y)*dotsHigh))
		}
	case "release":
		if a.mouse.name != "" && !a.dragged && k.y < a.rows-1 {
			if a.mode != modeMap {
				a.mode = modeMap
			} else {
				a.look(k.x, k.y)
			}
		}
		a.mouse = key{}
	}
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

func (a *termApp) toggle(m termMode) {
	if a.mode == m {
		m = modeMap
	}
	a.mode = m
}

func (a *termApp) pressFind(k key) {
	changed := false
	switch k.name {
	case "esc":
		a.mode = modeMap
	case "enter":
		if a.chosen < len(a.hits) {
			h := a.hits[a.chosen]
			x0, y0, x1, y1 := a.box()
			if h.at.x < x0 || h.at.x > x1 || h.at.y < y0 || h.at.y > y1 {
				a.message = "this position is outside of the map"
				return
			}
			a.at, a.mode, a.message = h.at, modeMap, h.name
			a.z = max(a.z, min(closest, 14))
		}
	case "up", "shift+tab":
		a.chosen = max(0, a.chosen-1)
	case "down", "tab":
		a.chosen = max(0, min(len(a.hits)-1, a.chosen+1))
	case "back":
		if len(a.text) > 0 {
			a.text, changed = a.text[:len(a.text)-1], true
		}
	default:
		if utf8.RuneCountInString(k.name) == 1 && len(a.text) < 60 {
			a.text, changed = append(a.text, []rune(k.name)...), true
		}
	}
	if changed {
		a.chosen = 0
		a.find()
	}
}

func (a *termApp) find() {
	if a.names != nil {
		a.hits = a.names.search(string(a.text), a.at, max(1, a.rows-6))
		a.chosen = max(0, min(a.chosen, len(a.hits)-1))
	}
}

// look lists the objects at a cell.
func (a *termApp) look(x, y int) {
	tiles, err := a.visible(a.cols, a.rows-1)
	if err != nil {
		a.message = err.Error()
		return
	}
	p := a.place(x, y)
	near := 4 / a.scale()
	type hit struct {
		*artShape
		far float64
	}
	var points, lines, areas []hit
	for _, t := range tiles {
		for i := range t.points {
			s := &t.points[i]
			if d := math.Hypot(s.lines[0][0].x-p.x, s.lines[0][0].y-p.y); d <= 1.5*near && a.shows(s) {
				points = append(points, hit{s, d})
			}
		}
		for i := range t.lines {
			s := &t.lines[i]
			if p.x < s.box[0]-near || p.x > s.box[2]+near || p.y < s.box[1]-near || p.y > s.box[3]+near || !a.shows(s) {
				continue
			}
			d := math.Inf(1)
			for _, ln := range s.lines {
				d = min(d, farFrom(p, ln))
			}
			if d <= near {
				lines = append(lines, hit{s, d})
			}
		}
		for i := range t.areas {
			s := &t.areas[i]
			if s.kind != areaPaper && p.x >= s.box[0] && p.x <= s.box[2] && p.y >= s.box[1] && p.y <= s.box[3] && a.shows(s) && inside(p, s.lines) {
				areas = append(areas, hit{s, 0})
			}
		}
	}
	a.objects, a.first = nil, 0
	for _, hits := range [][]hit{points, lines, areas} {
		slices.SortStableFunc(hits, func(a, b hit) int { return cmp.Compare(a.far, b.far) })
		for _, h := range hits {
			d := describeObject(h.layer, h.props)
			if at := strings.Join(d, "\n"); strings.Contains("\n"+strings.Join(a.objects, "\n")+"\n", "\n"+at+"\n") {
				continue // the same object in the next tile
			}
			if len(a.objects) > 0 {
				a.objects = append(a.objects, "")
			}
			a.objects = append(a.objects, d...)
		}
	}
	if len(a.objects) == 0 {
		a.mode, a.message = modeMap, "nothing known here"
		return
	}
	a.mode = modeObjects
}

func farFrom(p point, ln line) float64 {
	best := math.Inf(1)
	for i := 1; i < len(ln); i++ {
		a, b := ln[i-1], ln[i]
		dx, dy := b.x-a.x, b.y-a.y
		t := 0.0
		if l := dx*dx + dy*dy; l > 0 {
			t = max(0, min(1, ((p.x-a.x)*dx+(p.y-a.y)*dy)/l))
		}
		best = min(best, math.Hypot(a.x+t*dx-p.x, a.y+t*dy-p.y))
	}
	return best
}

func inside(p point, rings []line) bool {
	in := false
	for _, r := range rings {
		for i, a := range r {
			b := r[(i+1)%len(r)]
			if (a.y > p.y) != (b.y > p.y) && p.x < a.x+(p.y-a.y)*(b.x-a.x)/(b.y-a.y) {
				in = !in
			}
		}
	}
	return in
}

// describeObject: the name first, then what it is, then the rest of its data.
func describeObject(layer string, p map[string]any) []string {
	var what []string
	for _, w := range []string{layer, propText(p["kind"]), propText(p["kind_detail"])} {
		if w = readable(w); w != "" && !slices.Contains(what, w) {
			what = append(what, w)
		}
	}
	name := cmp.Or(propText(p["name"]), propText(p["ref"]), propText(p["addr_housenumber"]))
	if name == "" && p["ele"] != nil {
		name = propText(p["ele"]) + " m"
	}
	out := []string{strings.Join(what, " › ")}
	if name != "" {
		out = []string{"* " + name, out[0]}
	} else {
		out[0] = "* " + out[0]
	}
	var keys []string
	for k := range p {
		switch {
		case truth(p[k]) == "", k == "idx", k == "ele" && layer == "contours",
			k == "name" || k == "kind" || k == "kind_detail" || k == "min_zoom" || k == "population_rank" || k == "wikidata" || layer == "hiking" && (k == "i" || k == "n"),
			strings.HasPrefix(k, "name:"), strings.HasPrefix(k, "pgf:"), strings.HasPrefix(k, "sort_"):
			continue
		}
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		out = append(out, "  "+readable(k)+": "+truth(p[k]))
	}
	return out
}

// truth is the text of a value; what is false is not worth a line.
func truth(v any) string {
	if b, ok := v.(bool); ok {
		if b {
			return "yes"
		}
		return ""
	}
	return propText(v)
}

// draw makes the content of the whole terminal.
func (a *termApp) draw() ([]cell, error) {
	t := a.theme
	cells := make([]cell, a.cols*a.rows)
	for i := range cells {
		cells[i] = cell{r: ' ', fg: t.barText, bg: t.bar}
	}
	if a.cols < leastCols || a.rows < leastRows {
		putText(cells, a.cols, 0, 0, a.cols, "too small", t.barText, false)
		return cells, nil
	}
	m, err := a.termView.draw(a.cols, a.rows-1)
	if err != nil {
		return nil, err
	}
	copy(cells, m)
	if a.mode == modeMap || a.mode == modeObjects {
		c := &cells[(a.rows-1)/2*a.cols+a.cols/2]
		if c.r == ' ' || c.line {
			*c = cell{r: '┼', fg: t.strong, bg: c.bg, bold: true}
		} else { // a name or a symbol stays readable
			c.fg, c.bg = c.bg, c.fg
		}
	}
	a.status(cells[(a.rows-1)*a.cols:])
	switch a.mode {
	case modeHelp:
		a.window(cells, "Keys", helpLines, 0, -1)
	case modeLayers:
		lines := make([]string, len(termLayers))
		for i, l := range termLayers {
			lines[i] = fmt.Sprintf("  %d  %-26s %s", i+1, l, onOff(!a.off[i]))
		}
		a.window(cells, "Parts of the map", lines, 0, -1)
	case modeObjects:
		a.first = max(0, min(a.first, len(a.objects)-(a.rows-4)))
		a.window(cells, "Here", a.objects, a.first, -1)
	case modeFind:
		a.drawFind(cells)
	}
	return cells, nil
}

var helpLines = []string{
	"  arrows, h j k l     move, with Shift half a screen",
	"  + -                 zoom, also PgUp and PgDn",
	"  0, Home             the whole map",
	"  /                   find a place, summit or position",
	"  Enter               what is in the middle",
	"  v                   parts of the map, 1 to 7 switch them",
	"  t                   dark or light colours",
	"  d                   lines of dots, of blocks or coarse: what",
	"                      looks best is kept for this terminal",
	"  q                   end",
	"",
	"  Mouse: drag, wheel, click on an object.",
	"  With Shift the terminal selects text as usual.",
	"",
	"  Map data © OpenStreetMap contributors",
}

// putText writes a text into a row and returns where it ends.
func putText(cells []cell, cols, x, y, limit int, text string, color uint32, bold bool) int {
	rs := glyphs(text)
	if len(rs) > limit {
		if rs = rs[:max(0, limit)]; len(rs) > 0 {
			rs[len(rs)-1] = '…'
			if n := len(rs); n > 1 && isWide(rs[n-2]) { // its second half is gone
				rs[n-2] = ' '
			}
		}
	}
	for i, r := range rs {
		c := &cells[y*cols+x+i]
		c.r, c.fg, c.bold = r, color, bold
	}
	return x + len(rs)
}

// window draws a box with a title. Lines that begin with "* " are strong. chosen is a line to mark, or -1.
func (a *termApp) window(cells []cell, title string, lines []string, first, chosen int) {
	t := a.theme
	w := len(glyphs(title)) + 4
	for _, l := range lines {
		w = max(w, len(glyphs(l))+3)
	}
	w = min(w, a.cols)
	h := min(len(lines)-first, a.rows-4)
	for y := 0; y <= h+1; y++ {
		for x := range w {
			cells[y*a.cols+x] = cell{r: ' ', fg: t.boxText, bg: t.box}
		}
	}
	putText(cells, a.cols, 1, 0, w-2, title, t.mild, false)
	if more := len(lines) - first - h; more > 0 {
		putText(cells, a.cols, 1, h+1, w-2, "↓ "+strconv.Itoa(more)+" more lines", t.mild, false)
	}
	for i := range h {
		l, strong := strings.CutPrefix(lines[first+i], "* ")
		color := t.boxText
		if strong {
			color = t.strong
		}
		putText(cells, a.cols, 1, i+1, w-2, l, color, strong)
		if first+i == chosen {
			for x := range w {
				c := &cells[(i+1)*a.cols+x]
				c.fg, c.bg = t.box, t.boxText
			}
		}
	}
}

func (a *termApp) drawFind(cells []cell) {
	lines := []string{"* " + string(a.text) + "▏"}
	if len(a.text) == 0 {
		lines = append(lines, "  a name, or a position such as 50.736, 15.740")
	}
	for _, h := range a.hits {
		l := "  " + h.name + "   " + h.what
		d := math.Hypot(h.at.x-a.at.x, h.at.y-a.at.y) * metres(a.at)
		if h.what != "position" {
			l += ", " + lengthText(d)
		}
		lines = append(lines, l)
	}
	title := "Find"
	if a.names != nil {
		total, done := a.names.total.Load(), a.names.done.Load()
		a.names.mu.Lock()
		err := a.names.err
		a.names.mu.Unlock()
		switch {
		case err != nil:
			title = "Find: " + err.Error()
		case done < total || total == 0:
			title = fmt.Sprintf("Find: reading names, %d %%", 100*done/max(1, total))
		case len(a.text) > 0 && len(a.hits) == 0:
			lines = append(lines, "  nothing found")
		}
	}
	chosen := -1
	if len(a.hits) > 0 {
		chosen = a.chosen + 1
	}
	a.window(cells, title, lines, 0, chosen)
}

func lengthText(m float64) string {
	switch {
	case m < 995:
		return fmt.Sprintf("%.0f m", m)
	case m < 9950:
		return fmt.Sprintf("%.1f km", m/1000)
	}
	return fmt.Sprintf("%.0f km", m/1000)
}

func (a *termApp) status(row []cell) {
	t := a.theme
	for i := range row {
		row[i] = cell{r: ' ', fg: t.barText, bg: t.bar}
	}
	lon, lat := position(a.at)
	ns, ew := "N", "E"
	if lat < 0 {
		ns = "S"
	}
	if lon < 0 {
		ew = "W"
	}
	// a round length for the scale, up to 14 cells
	cellWidth := metres(a.at) / a.scale() * dotsWide
	most := 14 * cellWidth
	round := math.Pow(10, math.Floor(math.Log10(most)))
	for _, f := range []float64{5, 2} {
		if round*f <= most {
			round *= f
			break
		}
	}
	scale := "├" + strings.Repeat("─", max(0, int(math.Round(round/cellWidth))-2)) + "┤ " + lengthText(round)
	parts := []string{fmt.Sprintf("%.4f %s  %.4f %s", math.Abs(lat), ns, math.Abs(lon), ew), fmt.Sprintf("zoom %d", a.z), scale}
	right := "? help"
	if a.message != "" {
		parts = []string{a.message}
	}
	x := 1
	limit := len(row) - len(right) - 2
	for i, p := range parts {
		if i > 0 {
			if x+3+len(glyphs(p)) > limit {
				break
			}
			x = putText(row, len(row), x, 0, 3, "   ", t.barText, false)
		}
		x = putText(row, len(row), x, 0, limit-x, p, t.barText, false)
	}
	putText(row, len(row), len(row)-len(right)-1, 0, len(right), right, t.barText, false)
	if credit := "© OpenStreetMap"; x+3+len(glyphs(credit)) < limit {
		putText(row, len(row), limit-len(glyphs(credit))-2, 0, 20, credit, t.mild, false)
	}
}

// viewTerminal shows the map in the terminal until the user ends it.
func viewTerminal(ctx context.Context, o viewOptions) (err error) {
	in, out := int(os.Stdin.Fd()), int(os.Stdout.Fd())
	if !term.IsTerminal(in) || !term.IsTerminal(out) || os.Getenv("TERM") == "dumb" {
		return errors.New("--terminal needs a terminal")
	}
	src, f, info, err := openView(o.in)
	if err != nil {
		return err
	}
	defer f.Close()
	cols, rows, err := term.GetSize(out)
	if err != nil {
		return err
	}
	restore, err := escapes(out)
	if err != nil {
		return err
	}
	defer restore()
	old, err := term.MakeRaw(in)
	if err != nil {
		return err
	}
	// another page of the terminal, no cursor, and reports of the mouse
	os.Stdout.WriteString("\x1b[?1049h\x1b[?25l\x1b[?7l\x1b[?1002h\x1b[?1006h")
	defer func() {
		os.Stdout.WriteString("\x1b[0m\x1b[?1006l\x1b[?1002l\x1b[?7h\x1b[?25h\x1b[?1049l")
		term.Restore(in, old)
	}()

	ctx, end := context.WithCancel(ctx)
	defer end()
	input := make(chan []byte)
	failed := make(chan error, 1)
	go func() {
		for {
			b := make([]byte, 1024)
			n, err := os.Stdin.Read(b)
			if n > 0 {
				select {
				case input <- b[:n]:
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				failed <- err
				return
			}
		}
	}()
	news := make(chan struct{}, 1)
	a := newTermApp(src, info, cols, rows)
	name := terminalName()
	taste := loadTaste(tasteFile())
	known := inkOf(taste.Lines[name]) >= 0
	for _, l := range []string{o.lines, taste.Lines[name], usualLines(name)} { // the first one that is a name
		if a.ink = inkOf(l); a.ink >= 0 {
			break
		}
	}
	if !known && o.lines == "" {
		a.message = "? keys   d other lines, perhaps nicer ones"
	}
	defer func() {
		if a.chosenLines {
			if taste.Lines == nil {
				taste.Lines = map[string]string{}
			}
			taste.Lines[name] = inks[a.ink].name
		}
		if a.chosenTheme {
			taste.Light = a.theme == &lightTheme
		}
		if a.chosenLines || a.chosenTheme {
			taste.save(tasteFile()) // without it the next start is as usual
		}
	}()
	if o.light || taste.Light {
		a.theme = &lightTheme
	}
	a.gather = func() {
		go a.names.collect(ctx, src, func() {
			select {
			case news <- struct{}{}:
			default:
			}
		})
	}
	s := &screen{full: fullColor()}
	if o.colors != "" {
		s.full = o.colors == "full"
	}
	s.resize(cols, rows)
	size := time.NewTicker(askAgain)
	defer size.Stop()
	var rest []byte
	var escape <-chan time.Time
	for dirty := true; !a.quit; {
		if dirty {
			cells, err := a.draw()
			if err != nil {
				return err
			}
			if _, err := os.Stdout.Write(s.update(cells, a.theme.near)); err != nil {
				return err
			}
			dirty = false
		}
		var b []byte
		select {
		case <-ctx.Done():
			return nil
		case <-failed: // the terminal is gone
			return nil
		case <-news:
			a.find()
			dirty = a.mode == modeFind
			continue
		case <-escape:
			escape, rest, dirty = nil, nil, true
			a.press(key{name: "esc"})
			continue
		case <-size.C:
			if c, r, err := term.GetSize(out); err == nil && (c != a.cols || r != a.rows) && c > 0 && r > 0 {
				a.cols, a.rows, dirty = c, r, true
				s.resize(c, r)
			}
			continue
		case b = <-input:
		}
		for more := true; more; { // all that is waiting, and only then the next picture
			var keys []key
			keys, rest = parseKeys(append(rest, b...))
			for _, k := range keys {
				if k.name == "ctrl+l" {
					s.old = nil
				}
				a.press(k)
			}
			select {
			case b = <-input:
			default:
				more = false
			}
		}
		escape = nil
		if len(rest) == 1 && rest[0] == 0x1b {
			escape = time.After(escapeGap)
		}
		dirty = true
	}
	return nil
}
