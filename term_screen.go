// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
	"golang.org/x/text/width"
)

// glyphs splits a text into cells. Names come from the map, so nothing that could control the terminal gets through.
func glyphs(text string) (out []rune) {
	for _, r := range norm.NFC.String(text) {
		switch {
		case r == '\u00a0' || r == '\n' || r == '\t':
			r = ' '
		case !unicode.IsPrint(r) || unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r):
			continue
		}
		out = append(out, r)
		if isWide(r) {
			out = append(out, 0)
		}
	}
	return
}

func isWide(r rune) bool {
	if r < 0x1100 {
		return false
	}
	k := width.LookupRune(r).Kind()
	return k == width.EastAsianWide || k == width.EastAsianFullwidth
}

// fullColor tells if the terminal is known to show all colours. Most others show 256.
func fullColor() bool {
	if c := os.Getenv("COLORTERM"); c == "truecolor" || c == "24bit" {
		return true
	}
	t := os.Getenv("TERM")
	return strings.Contains(t, "direct") || runtime.GOOS == "windows" || slices.ContainsFunc(goodTerminals, func(n string) bool { return strings.Contains(t, n) })
}

// goodTerminals show all colours, and all but Alacritty draw the dots themselves, without a font.
var goodTerminals = []string{"alacritty", "kitty", "foot", "ghostty", "wezterm", "contour"}

// terminalName is the name of the terminal, as far as it can be known. Over ssh only TERM tells something.
func terminalName() string {
	t := os.Getenv("TERM")
	if os.Getenv("TMUX") == "" {
		switch {
		case os.Getenv("KONSOLE_VERSION") != "":
			return "konsole"
		case os.Getenv("TERM_PROGRAM") == "WezTerm":
			return "wezterm"
		}
	}
	for _, n := range goodTerminals {
		if strings.Contains(t, n) {
			return n
		}
	}
	return t
}

// usualLines are the characters a terminal is sure to show well. Konsole and Alacritty draw blocks themselves, but take
// the dots from a font, and often from one that shows the empty places, too. Others get what is in nearly every font.
func usualLines(terminal string) string {
	switch {
	case terminal == "konsole" || terminal == "alacritty":
		return "blocks"
	case slices.Contains(goodTerminals, terminal):
		return "dots"
	}
	return "coarse"
}

// termTaste is what the user has chosen with the keys d and t. It is kept for the next time.
type termTaste struct {
	Light bool              `json:"light"`
	Lines map[string]string `json:"lines"` // for each terminal
}

func tasteFile() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "ivaldimaps", "terminal.json")
}

func loadTaste(file string) (t termTaste) {
	if b, err := os.ReadFile(file); err != nil || json.Unmarshal(b, &t) != nil {
		t = termTaste{}
	}
	return
}

func (t termTaste) save(file string) error {
	if file == "" {
		return nil
	}
	b, err := json.MarshalIndent(t, "", "  ")
	if err == nil {
		err = os.MkdirAll(filepath.Dir(file), 0o755)
	}
	if err == nil {
		err = os.WriteFile(file, append(b, '\n'), 0o644)
	}
	return err
}

func inkOf(name string) int {
	return slices.IndexFunc(inks, func(i ink) bool { return i.name == name })
}

func distance(a, b uint32) int {
	r, g, l := int(a>>16)-int(b>>16), int(a>>8&255)-int(b>>8&255), int(a&255)-int(b&255)
	return 2*r*r + 4*g*g + 3*l*l
}

// index256 finds the nearest of the 256 colours every such terminal has: a cube of 6 x 6 x 6 and 24 greys.
func index256(c uint32) uint8 {
	level := func(v uint32) uint32 {
		switch {
		case v < 48:
			return 0
		case v < 115:
			return 1
		}
		return (v - 35) / 40
	}
	value := func(l uint32) uint32 {
		if l == 0 {
			return 0
		}
		return 55 + 40*l
	}
	r, g, b := level(c>>16), level(c>>8&255), level(c&255)
	cube := value(r)<<16 | value(g)<<8 | value(b)
	k := min(23, max(0, (int(c>>16)+int(c>>8&255)+int(c&255))/3-3)/10)
	grey := uint32(8+10*k) * 0x010101
	if distance(c, grey) < distance(c, cube) {
		return uint8(232 + k)
	}
	return uint8(16 + 36*r + 6*g + b)
}

// screen remembers what the terminal shows, and sends only what has changed.
type screen struct {
	cols, rows int
	full       bool // all colours
	old        []cell
}

func (s *screen) resize(cols, rows int) {
	s.cols, s.rows, s.old = cols, rows, nil
}

// update returns what to send for the new content.
func (s *screen) update(cells []cell, near []near) []byte {
	var b bytes.Buffer
	b.WriteString("\x1b[?2026h") // show it at once, for terminals that can
	if s.old == nil {
		b.WriteString("\x1b[0m\x1b[2J")
	}
	back := func(c uint32) string {
		best, index := -1, uint8(0)
		for _, n := range near {
			if d := distance(c, n.color); best < 0 || d < best {
				best, index = d, n.index
			}
		}
		return "48;5;" + strconv.Itoa(int(index))
	}
	var fg, bg uint32
	var bold, known bool
	for y := range s.rows {
		row := cells[y*s.cols : (y+1)*s.cols]
		all := s.old == nil
		if !all { // half of a wide letter must not stay
			before := s.old[y*s.cols : (y+1)*s.cols]
			for x := range row {
				if row[x] != before[x] && (row[x].r == 0 || before[x].r == 0 || isWide(row[x].r) || isWide(before[x].r)) {
					all = true
					break
				}
			}
		}
		at := -1 // where the cursor is
		for x, c := range row {
			if c.r == 0 || !all && c == s.old[y*s.cols+x] {
				continue
			}
			if at != x {
				fmt.Fprintf(&b, "\x1b[%d;%dH", y+1, x+1)
			}
			var codes []string
			if !known || c.bold != bold {
				if bold = c.bold; bold {
					codes = append(codes, "1")
				} else {
					codes = append(codes, "22")
				}
			}
			if (!known || c.fg != fg) && (c.r != ' ' || !known) {
				fg = c.fg
				if s.full {
					codes = append(codes, fmt.Sprintf("38;2;%d;%d;%d", fg>>16, fg>>8&255, fg&255))
				} else {
					codes = append(codes, "38;5;"+strconv.Itoa(int(index256(fg))))
				}
			}
			if !known || c.bg != bg {
				bg = c.bg
				if s.full {
					codes = append(codes, fmt.Sprintf("48;2;%d;%d;%d", bg>>16, bg>>8&255, bg&255))
				} else {
					codes = append(codes, back(bg))
				}
			}
			known = true
			if len(codes) > 0 {
				b.WriteString("\x1b[" + strings.Join(codes, ";") + "m")
			}
			b.WriteRune(c.r)
			at = x + 1
			if isWide(c.r) {
				at++
			}
		}
	}
	b.WriteString("\x1b[0m\x1b[?2026l")
	s.old = cells
	return b.Bytes()
}

// key is something the user did. name is a letter, or one of: up down left right, with shift+ before, home end pgup
// pgdown enter esc back delete tab, ctrl+c and ctrl+l, press drag release, wheelup wheeldown, other.
type key struct {
	name string
	x, y int // cell of the mouse
}

// parseKeys reads what the terminal sent. rest is the beginning of something that is not complete yet.
func parseKeys(b []byte) (keys []key, rest []byte) {
	for len(b) > 0 {
		switch c := b[0]; {
		case c == 0x1b:
			if len(b) == 1 {
				return keys, b
			}
			if b[1] != '[' && b[1] != 'O' {
				keys, b = append(keys, key{name: "esc"}), b[1:]
				continue
			}
			n := 2
			for n < len(b) && (b[n] < 0x40 || b[n] > 0x7e) {
				if n++; n > 64 { // no such key
					return keys, nil
				}
			}
			if n == len(b) {
				return keys, b
			}
			keys, b = append(keys, sequence(string(b[2:n]), b[n])), b[n+1:]
		case c == '\r' || c == '\n':
			keys, b = append(keys, key{name: "enter"}), b[1:]
		case c == 0x7f || c == 8:
			keys, b = append(keys, key{name: "back"}), b[1:]
		case c == '\t':
			keys, b = append(keys, key{name: "tab"}), b[1:]
		case c == 3:
			keys, b = append(keys, key{name: "ctrl+c"}), b[1:]
		case c == 12:
			keys, b = append(keys, key{name: "ctrl+l"}), b[1:]
		case c < 32:
			b = b[1:]
		default:
			if !utf8.FullRune(b) {
				return keys, b
			}
			r, n := utf8.DecodeRune(b)
			if r != utf8.RuneError && unicode.IsPrint(r) {
				keys = append(keys, key{name: string(r)})
			}
			b = b[n:]
		}
	}
	return keys, nil
}

func sequence(args string, end byte) key {
	if strings.HasPrefix(args, "<") && (end == 'M' || end == 'm') {
		var button, x, y int
		if n, _ := fmt.Sscanf(args, "<%d;%d;%d", &button, &x, &y); n != 3 {
			return key{name: "other"}
		}
		k := key{"other", x - 1, y - 1}
		switch {
		case button&^0x1c == 64:
			k.name = "wheelup"
		case button&^0x1c == 65:
			k.name = "wheeldown"
		case button&^0x1c == 0 && end == 'm':
			k.name = "release"
		case button&^0x1c == 0:
			k.name = "press"
		case button&^0x1c == 32 && end == 'M':
			k.name = "drag"
		}
		return k
	}
	name := map[byte]string{'A': "up", 'B': "down", 'C': "right", 'D': "left", 'H': "home", 'F': "end"}[end]
	first, mod, _ := strings.Cut(args, ";")
	if end == '~' {
		name = map[string]string{"1": "home", "7": "home", "4": "end", "8": "end", "3": "delete", "5": "pgup", "6": "pgdown"}[first]
	}
	if name == "" {
		return key{name: "other"}
	}
	if m, err := strconv.Atoi(mod); err == nil && (m-1)&1 == 1 {
		name = "shift+" + name
	}
	return key{name: name}
}
