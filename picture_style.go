// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"math"
	"slices"
	"strings"
)

// The look of maps made of pictures. Widths and sizes are in pixels and depend on the zoom of the pictures.

// stops gives a value for some zooms: zoom, value, zoom, value ... Between them it grows faster and faster.
type stops []float64

func (s stops) at(z int) float64 {
	v := float64(z)
	if v <= s[0] {
		return s[1]
	}
	for i := 2; i < len(s); i += 2 {
		if v <= s[i] {
			t := (math.Pow(1.5, v-s[i-2]) - 1) / (math.Pow(1.5, s[i]-s[i-2]) - 1)
			return s[i-1] + t*(s[i+1]-s[i-1])
		}
	}
	return s[len(s)-1]
}

// pen draws one kind of lines.
type pen struct {
	name  string
	color uint32
	alpha float64
	width stops
	edge  uint32 // colour of the border, if there is one
	dash  []float64
	from  int // first zoom
}

// pens in the order of drawing. Roads that cross show no borders between them: all borders are drawn first.
var pens = []pen{
	{name: "stream", color: 0x58a0dc, alpha: 1, width: stops{12, 0.7, 16, 1.6, 19, 4}},
	{name: "river", color: 0x58a0dc, alpha: 1, width: stops{8, 0.8, 13, 2, 17, 5}},
	{name: "contour", color: 0xb07840, alpha: 0.5, width: stops{12, 0.6, 16, 0.9}},
	{name: "contour-main", color: 0xa06428, alpha: 0.75, width: stops{12, 0.9, 16, 1.4}},
	{name: "cliff", color: 0x706860, alpha: 0.8, width: stops{13, 0.8, 16, 1.6}, from: 14},
	{name: "aeroway", color: 0xa0a0b4, alpha: 1, width: stops{11, 1, 16, 8}},
	{name: "service", color: 0xffffff, alpha: 1, width: stops{13, 0.8, 16, 2.4, 19, 8}, edge: 0xa8a49c, from: 14},
	{name: "track", color: 0x8a6030, alpha: 1, width: stops{12, 0.8, 16, 1.9, 19, 4}, dash: []float64{7, 2}},
	{name: "path", color: 0x6a4420, alpha: 1, width: stops{12, 0.8, 16, 1.5, 19, 3}, dash: []float64{4, 2}},
	{name: "cycleway", color: 0x7048b0, alpha: 1, width: stops{12, 0.8, 16, 1.5, 19, 3}, dash: []float64{5, 2}},
	{name: "steps", color: 0xc03020, alpha: 1, width: stops{14, 1.2, 16, 2.6, 19, 6}, dash: []float64{1.5, 1.2}},
	{name: "rail", color: 0x505058, alpha: 1, width: stops{9, 0.9, 15, 2.6, 19, 5}},
	{name: "street", color: 0xffffff, alpha: 1, width: stops{12, 0.8, 15, 3.2, 19, 14}, edge: 0x98948c},
	{name: "major", color: 0xffe08c, alpha: 1, width: stops{8, 0.9, 13, 2.8, 16, 6, 19, 18}, edge: 0xb08830},
	{name: "highway", color: 0xffb060, alpha: 1, width: stops{6, 0.9, 13, 4, 16, 8, 19, 22}, edge: 0xb06a20},
	{name: "ferry", color: 0x3870b0, alpha: 1, width: stops{8, 1.2}, dash: []float64{6, 4}},
	{name: "parish", color: 0xa04890, alpha: 0.35, width: stops{12, 1}, dash: []float64{6, 2, 1, 2}, from: 14},
	{name: "county", color: 0xa04890, alpha: 0.5, width: stops{8, 1, 14, 1.4}, dash: []float64{7, 3, 2, 3}, from: 9},
	{name: "region", color: 0xa04890, alpha: 0.55, width: stops{5, 1, 12, 2}, dash: []float64{8, 3, 2, 3}},
	{name: "country", color: 0xa04890, alpha: 0.8, width: stops{3, 1.2, 10, 2.6}, dash: []float64{9, 3, 2, 3}},
}

var markWidth = stops{9, 1.4, 13, 2.4, 17, 4}

const (
	paperColor = 0xfcfaf4
	waterColor = 0x8cc4f0
	emptyColor = 0xdcdfe3
)

// lighter replaces some colours of areas, so that the marks of hiking routes are easy to see on a small display.
var lighter = map[int]uint32{0x50: 0xbadfa6, 0x4f: 0xd0e4b0, 0x17: 0xdff0c8}

func penOf(layer string, p map[string]any) string {
	kind, detail := propText(p["kind"]), propText(p["kind_detail"])
	switch layer {
	case "contours":
		if whole(p["idx"]) == 1 {
			return "contour-main"
		}
		return "contour"
	case "water":
		if kind == "river" || kind == "canal" {
			return "river"
		}
		return "stream"
	case "earth":
		if kind == "cliff" {
			return "cliff"
		}
	case "boundaries":
		switch kind {
		case "country", "region", "county":
			return kind
		}
		return "parish"
	case "roads":
		switch kind {
		case "highway":
			return "highway"
		case "major_road":
			return "major"
		case "rail", "ferry", "aeroway":
			return kind
		case "path":
			switch detail {
			case "track", "steps", "cycleway":
				return detail
			}
			return "path"
		case "minor_road":
			if isService(detail) {
				return "service"
			}
		}
		return "street"
	}
	return ""
}

// textLook is the look of a name. rank: smaller ones get their place first.
type textLook struct {
	size  float64
	bold  bool
	color uint32
	halo  float64
	rank  float64
	from  int // first zoom
}

func placeLook(p map[string]any) (l textLook, ok bool) {
	l = textLook{size: 12, color: 0x202020, halo: 1.5, rank: 40}
	detail := propText(p["kind_detail"])
	switch kind := propText(p["kind"]); kind {
	case "country":
		l.size, l.bold, l.color, l.rank = 15, true, 0x805078, 0
	case "region":
		return l, false
	default:
		switch detail {
		case "city":
			l.size, l.bold, l.rank = 18, true, 10
		case "town":
			l.size, l.bold, l.rank = 15, true, 20
		case "village":
			l.size, l.rank = 13, 30
		case "locality":
			l.size, l.color, l.rank, l.from = 11, 0x505050, 60, 14
		}
	}
	rank, _ := number(p["population_rank"])
	l.rank -= rank / 10
	return l, true
}

// poiLook tells how a symbol is drawn and from which zoom it has its name. Small displays need only what helps on the way.
func poiLook(kind string, z int) (l textLook, dot uint32, ok bool) {
	for _, c := range poiGroups {
		if slices.Contains(c.names, kind) {
			return textLook{size: 11, color: c.text, halo: 1.5, rank: c.rank, from: c.named}, c.color, z >= c.from
		}
	}
	return l, 0, false
}

var poiGroups = []struct {
	color, text uint32
	from, named int // first zoom with the symbol, and with its name
	rank        float64
	names       []string
}{
	{0xa02870, 0x801c58, 13, 14, 38, strings.Fields("alpine_hut wilderness_hut shelter")},
	{0x2068c0, 0x184c90, 13, 15, 42, strings.Fields("station halt ferry_terminal aerodrome")},
	{0x2068c0, 0x184c90, 15, 17, 68, strings.Fields("bus_stop bus_station tram_stop")},
	{0xa02870, 0x801c58, 15, 16, 66, strings.Fields("hotel hostel motel guest_house chalet camp_site caravan_site")},
	{0x208850, 0x186038, 14, 15, 48, strings.Fields("viewpoint castle ruins fort monument observation_tower tower spring drinking_water cave_entrance waterfall")},
	{0xd02020, 0x901818, 15, 15, 47, strings.Fields("hospital clinic pharmacy police fire_station")},
	{0xc06010, 0x904808, 16, 16, 70, strings.Fields("restaurant fast_food cafe pub bar biergarten supermarket convenience bakery")},
	{0x7048b0, 0x503088, 16, 16, 72, strings.Fields("attraction museum place_of_worship townhall library theatre cinema zoo school university college post_office fuel stadium marina memorial")},
}
