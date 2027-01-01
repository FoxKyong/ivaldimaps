// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"math"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/paulmach/osm"
	"github.com/paulmach/osm/osmpbf"
)

// Marked hiking routes: route relations of OpenStreetMap written onto their ways.

type route struct {
	rank                 int
	color, name, network string
}

const hikingMin = 8

func rankOf(network string) int {
	if i := slices.Index([]string{"iwn", "nwn", "rwn", "lwn"}, network); i >= 0 {
		return i // international, national, regional, local
	}
	return 4
}

func hikingZoom(rank int) int {
	switch {
	case rank <= 1:
		return hikingMin
	case rank == 2:
		return 10
	}
	return 11
}

// routeColor is the colour of the painted mark: the first field of osmc:symbol, else the colour tag.
func routeColor(symbol, colour string) string {
	s, _, _ := strings.Cut(symbol, ":")
	for _, c := range []string{s, colour} {
		if c = strings.ToLower(strings.TrimSpace(c)); c != "" {
			return c
		}
	}
	return "none"
}

// wayMarks reduces the routes of one way to one entry per colour, the most important route first.
func wayMarks(routes []route) []route {
	s := slices.Clone(routes)
	slices.SortFunc(s, func(a, b route) int {
		if a.rank != b.rank {
			return a.rank - b.rank
		}
		return strings.Compare(a.color+"\x00"+a.name+"\x00"+a.network, b.color+"\x00"+b.name+"\x00"+b.network)
	})
	var out []route
	for _, r := range s {
		if !slices.ContainsFunc(out, func(o route) bool { return o.color == r.color }) {
			out = append(out, r)
		}
	}
	return out
}

func scan(ctx context.Context, path string, jobs int, tell func(done, total int64), set func(*osmpbf.Scanner), each func(osm.Object)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	s := osmpbf.New(ctx, f, jobs)
	defer s.Close()
	set(s)
	var length int64
	if st, err := f.Stat(); err == nil {
		length = st.Size()
	}
	told := time.Now()
	for s.Scan() {
		if time.Since(told) > 200*time.Millisecond {
			told = time.Now()
			tell(s.FullyScannedBytes(), length)
		}
		each(s.Object())
	}
	return s.Err()
}

type trail struct {
	marks []route
	nodes []osm.NodeID
}

// joinTrails connects ways that carry the same marks where exactly two of them meet.
// Fewer and longer lines are simplified better and keep the colour pattern going.
func joinTrails(in []trail) []trail {
	groups := map[string][]int{}
	for i, t := range in {
		var k strings.Builder
		for _, m := range t.marks {
			k.WriteString(m.color + "\x00" + m.name + "\x00" + m.network + "\x01")
		}
		groups[k.String()] = append(groups[k.String()], i)
	}
	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var out []trail
	for _, k := range keys {
		ends := map[osm.NodeID][]int{}
		for _, i := range groups[k] {
			n := in[i].nodes
			ends[n[0]] = append(ends[n[0]], i)
			ends[n[len(n)-1]] = append(ends[n[len(n)-1]], i)
		}
		used := map[int]bool{}
		grow := func(nodes []osm.NodeID) []osm.NodeID {
			for {
				last := nodes[len(nodes)-1]
				at := ends[last]
				if len(at) != 2 {
					return nodes
				}
				next := at[0]
				if used[next] {
					next = at[1]
				}
				if used[next] {
					return nodes
				}
				used[next] = true
				add := in[next].nodes
				if add[0] != last {
					add = slices.Clone(add)
					slices.Reverse(add)
				}
				nodes = append(nodes, add[1:]...)
			}
		}
		for _, i := range groups[k] {
			if used[i] {
				continue
			}
			used[i] = true
			nodes := grow(slices.Clone(in[i].nodes))
			slices.Reverse(nodes)
			out = append(out, trail{in[i].marks, grow(nodes)})
		}
	}
	return out
}

func project(lon, lat float64) point {
	s := math.Sin(lat * math.Pi / 180)
	return point{lon/360 + 0.5, 0.5 - math.Log((1+s)/(1-s))/(4*math.Pi)}
}

// touched lists the tiles (x, y) whose buffered square the line can enter; the line is in tile units of the whole world.
func touched(ln line) map[[2]int]struct{} {
	out := map[[2]int]struct{}{}
	for i := 1; i < len(ln); i++ {
		x0, y0, x1, y1 := bounds(ln[i-1 : i+1])
		for y := int(math.Floor((y0 - buffer) / extent)); y <= int(math.Floor((y1+buffer)/extent)); y++ {
			for x := int(math.Floor((x0 - buffer) / extent)); x <= int(math.Floor((x1+buffer)/extent)); x++ {
				out[[2]int{x, y}] = struct{}{}
			}
		}
	}
	return out
}

// makeHiking fills the store; returns the number of route relations in the data and of ways written.
func makeHiking(ctx context.Context, files []string, maxzoom, jobs int, want cover, out *store) (routes, ways int, err error) {
	pass, passes := int64(0), int64(3*len(files))
	tell := func() func(done, total int64) {
		n := pass
		pass++
		return func(done, total int64) { advance("hiking", (1000*n)+1000*done/max(total, 1), 1000*passes) }
	}
	// Extracts of neighbouring regions overlap: every relation, way and node counts once.
	seen := map[osm.RelationID]bool{}
	byWay := map[osm.WayID][]route{}
	for _, f := range files {
		err := scan(ctx, f, jobs, tell(), func(s *osmpbf.Scanner) { s.SkipNodes, s.SkipWays = true, true }, func(o osm.Object) {
			r := o.(*osm.Relation)
			if k := r.Tags.Find("route"); (k != "hiking" && k != "foot") || r.Tags.Find("type") != "route" || seen[r.ID] {
				return
			}
			seen[r.ID] = true
			name := r.Tags.Find("ref")
			if name == "" {
				name = r.Tags.Find("name")
			}
			e := route{rankOf(r.Tags.Find("network")), routeColor(r.Tags.Find("osmc:symbol"), r.Tags.Find("colour")), name, r.Tags.Find("network")}
			for _, m := range r.Members {
				if m.Type == osm.TypeWay {
					byWay[osm.WayID(m.Ref)] = append(byWay[osm.WayID(m.Ref)], e)
				}
			}
		})
		if err != nil {
			return 0, 0, err
		}
	}
	var trails []trail
	var need []osm.NodeID
	for _, f := range files {
		err := scan(ctx, f, jobs, tell(), func(s *osmpbf.Scanner) { s.SkipNodes, s.SkipRelations = true, true }, func(o osm.Object) {
			w := o.(*osm.Way)
			r, ok := byWay[w.ID]
			if !ok || len(w.Nodes) < 2 {
				return
			}
			delete(byWay, w.ID)
			t := trail{marks: wayMarks(r), nodes: w.Nodes.NodeIDs()}
			trails = append(trails, t)
			need = append(need, t.nodes...)
		})
		if err != nil {
			return 0, 0, err
		}
	}
	slices.Sort(need)
	need = slices.Compact(need)
	pos := make([]point, len(need))
	for i := range pos {
		pos[i].x = math.NaN()
	}
	for _, f := range files {
		err := scan(ctx, f, jobs, tell(), func(s *osmpbf.Scanner) {
			s.SkipWays, s.SkipRelations = true, true
			s.FilterNode = func(n *osm.Node) bool { _, ok := slices.BinarySearch(need, n.ID); return ok }
		}, func(o osm.Object) {
			n := o.(*osm.Node)
			if i, ok := slices.BinarySearch(need, n.ID); ok {
				pos[i] = project(n.Lon, n.Lat)
			}
		})
		if err != nil {
			return 0, 0, err
		}
	}
	ways = len(trails)
	trails = joinTrails(trails)
	lines := make([]line, len(trails))
	for i, t := range trails {
		for _, id := range t.nodes {
			if k, ok := slices.BinarySearch(need, id); ok && !math.IsNaN(pos[k].x) {
				lines[i] = append(lines[i], pos[k])
			}
		}
	}
	for z := hikingMin; z <= maxzoom; z++ {
		scale := float64(int(1)<<z) * extent
		tol := 8.0 // half a screen pixel
		if z == maxzoom {
			tol = 3 // may be enlarged on the screen
		}
		layers := map[uint64]*layer{}
		for i, t := range trails {
			if hikingZoom(t.marks[0].rank) > z || len(lines[i]) < 2 { // one value for the way, or its colour pattern would have gaps
				continue
			}
			s := make(line, len(lines[i]))
			for k, p := range lines[i] {
				s[k] = point{p.x * scale, p.y * scale}
			}
			s = simplify(s, tol)
			for xy := range touched(s) {
				if xy[0] < 0 || xy[1] < 0 || xy[0] >= 1<<z || xy[1] >= 1<<z {
					continue
				}
				id := tileID(z, xy[0], xy[1])
				if !want.has(id) {
					continue
				}
				ox, oy := float64(xy[0]*extent), float64(xy[1]*extent)
				parts := clip(s, ox-buffer, oy-buffer, ox+extent+buffer, oy+extent+buffer)
				if len(parts) == 0 {
					continue
				}
				for _, ln := range parts {
					for k := range ln {
						ln[k].x -= ox
						ln[k].y -= oy
					}
				}
				l := layers[id]
				if l == nil {
					l = newLayer("hiking")
					layers[id] = l
				}
				for k, m := range t.marks {
					l.add([]prop{{"color", m.color}, {"name", m.name}, {"network", m.network}, {"i", k}, {"n", len(t.marks)}}, parts)
				}
			}
		}
		for id, l := range layers {
			if err := out.put(id, l.encode()); err != nil {
				return 0, 0, err
			}
		}
	}
	return len(seen), ways, nil
}
