// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"cmp"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/unicode/norm"
)

// The look of Garmin maps: which objects are drawn, at which level, as which type and in which colour.
// The types have a meaning for the device, too: it shows its own symbols and names for them.

const (
	areaPaper   = 0x4b
	linePath    = 0x16
	lineService = 0x07
	lineOther   = 0x30 // marks of other colours
	farMark     = 0x0b // added to the type of a mark for a thin line
	kindField   = 0x2800
)

type areaLook struct {
	kind  int
	color uint32
	names string
}

// areas in the order of drawing.
var areaLooks = []areaLook{
	{areaPaper, 0xfcfaf4, ""},
	{0x03, 0xe4dfd8, "residential urban_area"},
	{0x0c, 0xd8d0dc, "industrial commercial railway quarry"},
	{0x04, 0xe8c8c0, "military"},
	{0x0a, 0xece0c0, "school kindergarten university college hospital"},
	{0x07, 0xdcdce4, "aerodrome airfield"},
	{0x17, 0xd4ecb4, "grassland park meadow grass garden village_green allotments recreation_ground golf_course dog_park"},
	{0x4f, 0xc4dc98, "scrub"},
	{0x4e, 0xc8e4a0, "orchard vineyard"},
	{0x50, 0xa4d488, "forest wood"},
	{0x51, 0xb8dcd0, "wetland"},
	{0x53, 0xe8dcb8, "barren sand beach bare_rock scree"},
	{0x4d, 0xe4f4fc, "glacier"},
	{0x1a, 0xb8d0b0, "cemetery"},
	{0x19, 0xb0e0c0, "pitch playground"},
	{0x05, 0xe8e4e8, "pedestrian"},
	{0x3c, 0x78b8f0, "water"},
	{0x0e, 0xb8b8c8, "runway"},
	{0x13, 0xa89888, "building"},
}

var areaKinds = func() map[string]int {
	m := map[string]int{}
	for _, a := range areaLooks {
		for n := range strings.FieldsSeq(a.names) {
			m[n] = a.kind
		}
	}
	return m
}()

// lineLook: width in pixels with the border, or rows of a pattern, which is turned along the line.
type lineLook struct {
	kind          int
	color, second uint32 // second: the border, or the other colour of a pattern
	width, border int
	rows          []string // # is the colour, = the second colour, anything else is transparent
}

const (
	colorRed, colorBlue, colorGreen, colorYellow, colorOther = 0xe00000, 0x0038e0, 0x008c28, 0xf0b400, 0xa020c0

	dashes = "############----############----"
	dots   = "######----######----######------"
	pairs  = "################================"
	ties   = "##------##------##------##------"
	solid  = "################################"
)

var lineLooks = []lineLook{
	{0x01, 0xf08030, 0x803010, 5, 1, nil},                                   // motorway
	{0x02, 0xf8b040, 0x905010, 4, 1, nil},                                   // trunk and primary road
	{0x03, 0xf8e060, 0x887020, 4, 1, nil},                                   // secondary road
	{0x04, 0xfcf4a8, 0x887c40, 3, 1, nil},                                   // tertiary road
	{0x06, 0xffffff, 0x808080, 3, 1, nil},                                   // street, small road
	{lineService, 0x909090, 0, 1, 0, nil},                                   // service road
	{0x0a, 0x886038, 0, 0, 0, []string{dashes, dashes}},                     // track
	{0x0d, 0x5050a0, 0, 0, 0, []string{dashes}},                             // cycleway
	{0x0e, 0x706050, 0, 0, 0, []string{solid, ties}},                        // cliff
	{0x14, 0x303030, 0, 0, 0, []string{ties, solid, ties}},                  // railway
	{linePath, 0x503010, 0, 0, 0, []string{dots}},                           // path
	{0x18, 0x4898e0, 0, 1, 0, nil},                                          // stream
	{0x1a, 0x3060c0, 0, 0, 0, []string{dashes}},                             // ferry
	{0x1c, 0x906090, 0, 0, 0, []string{dots}},                               // border of a region
	{0x1e, 0x904090, 0, 0, 0, []string{dashes, dashes}},                     // border of a country
	{0x1f, 0x3888e0, 0, 3, 0, nil},                                          // river
	{0x20, 0xd0a878, 0, 1, 0, nil},                                          // contour line
	{0x22, 0xb07840, 0, 2, 0, nil},                                          // every fifth one
	{0x26, 0x70b0e8, 0, 0, 0, []string{dashes}},                             // ditch
	{0x2c, colorRed, 0, 4, 0, nil},                                          // hiking marks
	{0x2d, colorBlue, 0, 4, 0, nil},                                         //
	{0x2e, colorGreen, 0, 4, 0, nil},                                        //
	{0x2f, colorYellow, 0, 4, 0, nil},                                       //
	{lineOther, colorOther, 0, 4, 0, nil},                                   //
	{0x31, colorRed, colorBlue, 0, 0, []string{pairs, pairs, pairs, pairs}}, // two marks on one way
	{0x32, colorRed, colorGreen, 0, 0, []string{pairs, pairs, pairs, pairs}},
	{0x33, colorRed, colorYellow, 0, 0, []string{pairs, pairs, pairs, pairs}},
	{0x34, colorBlue, colorGreen, 0, 0, []string{pairs, pairs, pairs, pairs}},
	{0x35, colorBlue, colorYellow, 0, 0, []string{pairs, pairs, pairs, pairs}},
	{0x36, colorGreen, colorYellow, 0, 0, []string{pairs, pairs, pairs, pairs}},
	{0x2c + farMark, colorRed, 0, 2, 0, nil}, // the marks on an overview
	{0x2d + farMark, colorBlue, 0, 2, 0, nil},
	{0x2e + farMark, colorGreen, 0, 2, 0, nil},
	{0x2f + farMark, colorYellow, 0, 2, 0, nil},
	{lineOther + farMark, colorOther, 0, 2, 0, nil},
}

// garminStyles: a style replaces some of the looks above.
var garminStyles = map[string][]lineLook{
	"standard": nil,
	"contrast": { // roads for displays with few colours, chosen on a watch
		{0x02, 0xf8a030, 0x703000, 4, 1, nil},
		{0x03, 0xf8d040, 0x604800, 4, 1, nil},
		{0x04, 0xfce868, 0x605010, 3, 1, nil},
		{0x06, 0xffffff, 0x484848, 3, 1, nil},
		{lineService, 0x787878, 0, 1, 0, nil},
	},
}

func checkStyle(name string) error {
	if _, ok := garminStyles[name]; !ok {
		return errors.New("--style must be standard or contrast")
	}
	return nil
}

func styledLines(style string) []lineLook {
	out := slices.Clone(lineLooks)
	for _, l := range garminStyles[style] {
		out[slices.IndexFunc(out, func(o lineLook) bool { return o.kind == l.kind })] = l
	}
	return out
}

// markLine returns the line type for the colour of a mark.
func markLine(color string) int {
	if i := slices.Index([]string{"red", "blue", "green", "yellow"}, color); i >= 0 {
		return 0x2c + i
	}
	return lineOther
}

// pairLine returns the line type for two marks, or 0 if there is none.
func pairLine(a, b int) int {
	a, b = min(a, b)-0x2c, max(a, b)-0x2c
	if a == b || b > 3 {
		return 0
	}
	return [][]int{{0, 0x31, 0x32, 0x33}, {0, 0, 0x34, 0x35}, {0, 0, 0, 0x36}}[a][b]
}

func bgr(b []byte, c uint32) []byte { return append(b, byte(c), byte(c>>8), byte(c>>16)) }

// typFile describes the look; it belongs to all maps of the family.
func typFile(family int, style string, page *codepage, now time.Time) []byte {
	const header = 91
	var lines, lineTable, areas, areaTable, order []byte
	for _, l := range styledLines(style) {
		lineTable = le.AppendUint16(le.AppendUint16(lineTable, uint16(l.kind<<5)), uint16(len(lines)))
		switch {
		case l.rows != nil:
			two := strings.Contains(l.rows[0], "=")
			flags := uint16(len(l.rows)) << 3
			if !two {
				flags |= 6
			}
			lines = bgr(le.AppendUint16(lines, flags), l.color)
			if two {
				lines = bgr(lines, l.second)
			}
			for _, r := range l.rows {
				v := uint32(0)
				for i, c := range r {
					if c == '#' {
						v |= 1 << i
					}
				}
				lines = le.AppendUint32(lines, v)
			}
		case l.border > 0:
			lines = bgr(bgr(le.AppendUint16(lines, 0x200), l.color), l.second)
			lines = append(lines, byte(l.width-2*l.border), byte(l.width))
		default:
			lines = append(bgr(le.AppendUint16(lines, 0x206), l.color), byte(l.width))
		}
	}
	for i, a := range areaLooks {
		areaTable = le.AppendUint16(le.AppendUint16(areaTable, uint16(a.kind<<5)), uint16(len(areas)))
		areas = bgr(append(areas, 6), a.color)
		if i > 0 {
			order = append(order, 0, 0, 0, 0, 0) // the next layer
		}
		order = append(order, byte(a.kind), 0, 0, 0, 0)
	}
	lineTable, areaTable = sortTable(lineTable), sortTable(areaTable)
	b := le.AppendUint16(commonHeader(header, "TYP", now), uint16(page.number))
	body := []byte{}
	place := func(data []byte) (off, n uint32) {
		off, n = uint32(header+len(body)), uint32(len(data))
		body = append(body, data...)
		return
	}
	data := func(d []byte) {
		off, n := place(d)
		b = le.AppendUint32(le.AppendUint32(b, off), n)
	}
	table := func(d []byte, size uint16) {
		off, n := place(d)
		b = le.AppendUint32(le.AppendUint16(le.AppendUint32(b, off), size), n)
	}
	data(nil) // points: the symbols of the device
	data(lines)
	data(areas)
	b = le.AppendUint16(le.AppendUint16(b, uint16(family)), 1)
	table(nil, 0)
	table(lineTable, 4)
	table(areaTable, 4)
	table(order, 5)
	return append(b, body...)
}

// sortTable orders the entries of 4 bytes by type: devices use their own colours for types they do not find.
func sortTable(b []byte) []byte {
	var rows [][]byte
	for r := range slices.Chunk(b, 4) {
		rows = append(rows, r)
	}
	slices.SortFunc(rows, func(a, b []byte) int { return cmp.Compare(le.Uint16(a), le.Uint16(b)) })
	return slices.Concat(rows...)
}

// codepage: texts have one byte per character. Unicode exists, too, but new devices refuse such maps from others.
type codepage struct {
	number, id int // id of the sorting order
	sort       string
	set        *charmap.Charmap
}

var codepages = []*codepage{
	{1252, 7, "Western European sort", charmap.Windows1252},
	{1250, 12, "Central European sort", charmap.Windows1250},
	{1251, 8, "Cyrillic sort", charmap.Windows1251},
	{1253, 13, "Greek sort", charmap.Windows1253},
	{1254, 14, "Turkish sort", charmap.Windows1254},
	{1257, 17, "Latin Baltic sort", charmap.Windows1257},
}

var plain = map[rune]string{'ł': "l", 'Ł': "L", 'đ': "d", 'Đ': "D", 'ø': "o", 'Ø': "O", 'æ': "ae", 'Æ': "Ae", 'œ': "oe", 'Œ': "Oe",
	'ß': "ss", 'ı': "i", 'ħ': "h", 'þ': "th", 'ð': "d", '„': "\"", '“': "\"", '”': "\"", '’': "'", '‘': "'", '–': "-", '—': "-"}

// encode returns the text and the number of characters that are missing in the code page.
func (c *codepage) encode(s string) (string, int) {
	out := make([]byte, 0, len(s))
	lost, letters := 0, 0
	for _, r := range norm.NFC.String(s) {
		if unicode.IsControl(r) || unicode.IsSpace(r) { // control characters have a special meaning on the device
			r = ' '
		}
		if b, ok := c.set.EncodeRune(r); ok {
			out = append(out, b)
			letters++
			continue
		}
		lost++
		text := plain[r]
		if text == "" {
			if d := []rune(norm.NFD.String(string(r))); len(d) > 1 {
				if _, ok := c.set.EncodeRune(d[0]); ok {
					text = string(d[0])
				}
			}
		}
		if text == "" {
			out = append(out, '?')
			continue
		}
		letters++
		for _, r := range text {
			if b, ok := c.set.EncodeRune(r); ok {
				out = append(out, b)
			}
		}
	}
	if letters == 0 {
		return "", lost
	}
	return strings.TrimSpace(string(out)), lost
}

func propText(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case float64:
		if t == math.Trunc(t) {
			return strconv.FormatInt(int64(t), 10)
		}
		return strconv.FormatFloat(t, 'f', -1, 64)
	}
	return ""
}

func number(v any) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(t), "m")), 64)
		return f, err == nil && !math.IsNaN(f) && math.Abs(f) < 1e4
	}
	return 0, false
}

func whole(v any) int {
	f, _ := number(v)
	return int(f)
}

// lineKind returns the type and the text of a line, 0 for lines that are not drawn. level 0 is the most detailed one.
func lineKind(layer string, p map[string]any, level int) (int, string) {
	kind, detail := propText(p["kind"]), propText(p["kind_detail"])
	name := propText(p["name"])
	switch layer {
	case "contours":
		main, ele := whole(p["idx"]) == 1, whole(p["ele"])
		if !main && level > 1 || ele%100 != 0 && level > 2 {
			return 0, "" // too dense
		}
		if !main {
			return 0x20, ""
		}
		// devices expect feet and show metres if they are set so
		name := strconv.Itoa(int(math.Round(float64(ele) / 0.3048)))
		if level > 1 {
			return 0x20, name // thin
		}
		return 0x22, name
	case "water":
		switch kind {
		case "river", "canal":
			return 0x1f, name
		case "ditch", "drain":
			return 0x26, name
		}
		return 0x18, name
	case "earth":
		if kind == "cliff" && level < 2 {
			return 0x0e, name
		}
	case "boundaries":
		switch kind {
		case "country":
			return 0x1e, ""
		case "region":
			return 0x1c, ""
		}
	case "roads":
		if name == "" {
			name = propText(p["ref"])
		}
		switch kind {
		case "highway":
			return 0x01, name
		case "major_road":
			switch detail {
			case "secondary", "secondary_link":
				return 0x03, name
			case "tertiary", "tertiary_link":
				return 0x04, name
			}
			return 0x02, name
		case "minor_road":
			if detail == "service" || detail == "driveway" || detail == "parking_aisle" {
				return lineService, name
			}
			return 0x06, name
		case "other":
			if detail == "living_street" || detail == "busway" {
				return 0x06, name
			}
		case "path":
			if level > 2 {
				return 0, ""
			}
			switch detail {
			case "footway", "steps", "alley", "corridor":
				if level > 1 { // the paths of a cemetery or a park would become one black area
					return 0, ""
				}
			case "track":
				if level > 1 { // thin, or it would cover the marks of the hiking routes
					return linePath, ""
				}
				return 0x0a, name
			case "cycleway":
				return 0x0d, name
			case "sidewalk", "crossing":
				return 0, ""
			}
			return linePath, name
		case "rail":
			if yard := propText(p["service"]) != ""; p["is_tunnel"] != true && (level == 0 || !yard) {
				return 0x14, ""
			}
		case "ferry":
			return 0x1a, name
		case "aeroway":
			if detail == "runway" {
				return 0x07, name
			}
		}
	}
	return 0, ""
}

func areaKind(layer string, p map[string]any, level int) (int, string) {
	kind := propText(p["kind"])
	switch layer {
	case "landcover", "landuse":
		return areaKinds[kind], ""
	case "water":
		return 0x3c, propText(p["name"])
	case "buildings":
		if level == 0 && kind == "building" {
			return 0x13, ""
		}
	}
	return 0, ""
}

type pointLook struct {
	kind  int
	level int  // least detailed level with it
	alone bool // drawn without a name, too
}

var pointLooks = map[string]pointLook{
	"alpine_hut": {0x2b04, 2, true}, "wilderness_hut": {0x2b04, 1, true}, "hotel": {0x2b01, 0, true}, "hostel": {0x2b01, 0, true},
	"motel": {0x2b01, 0, true}, "guest_house": {0x2b02, 0, true}, "chalet": {0x2b02, 0, false}, "camp_site": {0x2b03, 1, true},
	"caravan_site": {0x2b03, 0, true}, "restaurant": {0x2a00, 0, true}, "fast_food": {0x2a07, 0, true}, "cafe": {0x2a0e, 0, true},
	"pub": {0x2d02, 0, true}, "bar": {0x2d02, 0, true}, "biergarten": {0x2d02, 0, true},
	"viewpoint": {0x5200, 1, true}, "spring": {0x6511, 0, true}, "drinking_water": {0x5000, 0, true}, "waterfall": {0x6508, 1, true},
	"shelter": {0x4a00, 0, true}, "picnic_site": {0x4a00, 0, true}, "information": {0x4c00, 0, false}, "guidepost": {0x4c00, 0, false},
	"attraction": {0x2c04, 0, false}, "museum": {0x2c02, 0, true}, "castle": {0x2c04, 1, true}, "ruins": {0x2c04, 0, false},
	"archaeological_site": {0x2c04, 0, false}, "memorial": {0x2c04, 0, false}, "monument": {0x2c04, 0, false}, "theme_park": {0x2c01, 0, false},
	"zoo": {0x2c07, 0, true}, "tower": {0x6411, 0, false}, "observation": {0x6411, 1, true}, "cave_entrance": {0x6601, 0, true},
	"place_of_worship": {0x2c0b, 0, true}, "wayside_shrine": {0x2c0b, 0, false}, "library": {0x2c03, 0, false},
	"theatre": {0x2d01, 0, true}, "cinema": {0x2d03, 0, true}, "swimming_pool": {0x2d09, 0, false}, "stadium": {0x2c08, 0, false},
	"supermarket": {0x2e02, 0, true}, "convenience": {0x2e06, 0, true}, "department_store": {0x2e01, 0, false}, "mall": {0x2e04, 0, false},
	"pharmacy": {0x2e05, 0, true}, "hospital": {0x3020, 1, true}, "doctors": {0x3020, 0, false}, "police": {0x3010, 0, true},
	"post_office": {0x2f05, 0, true}, "bank": {0x2f06, 0, true}, "atm": {0x2f06, 0, true}, "fuel": {0x2f01, 0, true},
	"parking": {0x2f0b, 0, true}, "toilets": {0x4e00, 0, true}, "townhall": {0x3030, 0, false}, "school": {0x2c05, 0, false},
	"university": {0x2c05, 0, false}, "bus_stop": {0x2f08, 0, true}, "bus_station": {0x2f08, 0, true}, "station": {0x2f08, 1, true},
	"halt": {0x2f08, 1, true}, "tram_stop": {0x2f08, 0, true}, "aerodrome": {0x5900, 2, true}, "ferry_terminal": {0x2f09, 1, true},
	"dam": {0x6407, 0, false}, "mine": {0x640c, 0, false}, "saddle": {0x660b, 0, false}, "rock": {0x6614, 0, false}, "stone": {0x6614, 0, false},
	"cliff": {0x6607, 0, false},
}

const areaNames = " park garden forest wood meadow nature_reserve water wetland zoo recreation_ground golf_course winter_sports scree bare_rock "

// pointKind returns the type and the text of a point, 0 for points that are not drawn.
func pointKind(layer string, p map[string]any, level int) (int, string) {
	kind, name := propText(p["kind"]), propText(p["name"])
	switch layer {
	case "places":
		if name == "" {
			return 0, ""
		}
		switch kind {
		case "locality":
			switch propText(p["kind_detail"]) {
			case "city":
				return 0x0400, name
			case "town":
				return 0x0800, name
			case "village":
				return 0x0b00, name
			case "hamlet":
				return 0x0d00, name
			}
			if level < 2 {
				return kindField, name
			}
		case "neighbourhood", "macrohood":
			if level < 3 {
				return 0x1e00, name
			}
		}
	case "pois":
		// famous summits are often tagged as attractions; their elevation tells
		if ele, ok := number(p["elevation"]); kind == "peak" || kind == "volcano" || kind == "hill" || kind == "attraction" && ok {
			if level > 2 {
				return 0, ""
			}
			if ok {
				name = strings.TrimSpace(name + " " + strconv.Itoa(int(math.Round(ele))) + " m")
			}
			if name == "" {
				return 0, ""
			}
			return 0x6616, name
		}
		if l, ok := pointLooks[kind]; ok {
			if level > l.level || name == "" && !l.alone {
				return 0, ""
			}
			return l.kind, name
		}
		if level < 2 && name != "" && strings.Contains(areaNames, " "+kind+" ") {
			return kindField, name
		}
	}
	return 0, ""
}
