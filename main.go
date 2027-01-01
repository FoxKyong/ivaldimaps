// SPDX-License-Identifier: GPL-3.0-or-later

// ivaldi makes offline maps for small devices: one PMTiles file with a base map, contour lines and hiking routes.
package main

import (
	"context"
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"

	"github.com/paulmach/orb"
	"golang.org/x/sync/errgroup"
)

const version = "1.5.0"

//go:embed LICENSE
var licence string

//go:embed THIRD_PARTY_LICENSES.txt
var libraryLicences string

func size(n int64) string {
	switch {
	case n < 1000:
		return fmt.Sprintf("%d B", n)
	case n < 1000000:
		return fmt.Sprintf("%.1f kB", float64(n)/1e3)
	case n < 1000000000:
		return fmt.Sprintf("%.1f MB", float64(n)/1e6)
	}
	return fmt.Sprintf("%.2f GB", float64(n)/1e9)
}

const usage = `ivaldi makes offline maps for small devices: one file with a base map, contour lines
and hiking routes, as PMTiles or for Garmin devices.

  ivaldi                           make maps in a window: it opens in the browser
  ivaldi gui [options]             the same, with the options of view

  ivaldi regions                   all names for --region
  ivaldi regions TEXT              only those that match, e.g. ivaldi regions czech
  ivaldi build [options]           make a map
  ivaldi view MAP.pmtiles          look at a map in the browser
  ivaldi view --terminal MAP.pmtiles   look at it right here in the terminal, also over ssh
  ivaldi garmin MAP.pmtiles [options]   convert such a map for Garmin devices
  ivaldi meshtastic MAP.pmtiles [options]   convert such a map for Meshtastic devices with a display
  ivaldi version
  ivaldi licences                  licence of the program and of its libraries

Options of build:
  --region NAME                    a region, see 'ivaldi regions'
  --bbox WEST,SOUTH,EAST,NORTH     or a rectangle in degrees
  --area-file FILE                 or a GeoJSON file with a polygon
  -o FILE.pmtiles                  the file to write; with the ending .img a map for Garmin devices
  --maxzoom N                      most detailed zoom, 8 to 15 (default 15)
  --layers base,contours,hiking    parts to include (default all)
  --without LIST                   what to leave out, see below
  --thin-paths on|off              fewer paths in the overviews (default on for Garmin devices, otherwise off)
  --contour-step METRES            5, 10, 20, 25 or 50 (default 10)
  --name TEXT                      name stored in the map (default: the file name)
  --style NAME                     look of a map for Garmin devices, see below
  --jobs N                         processor cores to use (default all)
  --refresh                        load OpenStreetMap data again even if they are in the working folder
  --force                          replace an existing file
  --work-dir FOLDER                where to put downloads and temporary files, see below

Options of garmin:
  -o FILE.img                      the file to write (default: the name of the map with .img)
  --style NAME                     standard, or contrast with stronger roads for displays with few colours,
                                   e.g. of watches (default standard)
  --name TEXT                      name of the map on the device (default: the file name)
  --code-page N                    letters of the names: 1250 Central European, 1251 Cyrillic, 1252 Western
                                   European, 1253 Greek, 1254 Turkish, 1257 Baltic (default: the best one)
  --without, --thin-paths, --jobs, --force   as above

Options of meshtastic:
  -o FOLDER                        where to write maps/NAME/NAME.pmtiles, e.g. the memory card (default: the
                                   folder of the map)
  --name NAME                      name of the map on the device, up to 19 letters (default: the file name)
  --maxzoom N                      most detailed zoom, up to 17 (default 15); each one more needs about three
                                   times as much space
  --without, --thin-paths, --jobs, --force   as above

Options of view and gui:
  --port N                         port on this computer (default: any free one)
  --no-browser                     only print the address
  --work-dir FOLDER                only for gui: as above

Options of view --terminal:
  --light                          light colours
  --lines NAME                     how lines are drawn: dots, blocks or coarse (default: what was chosen last
                                   with the key d, or what the terminal is sure to show well)
  --colors full|256                colours of the terminal (default: what it says)

Parts for --without, e.g. --without buildings,service:
  buildings                        buildings and house numbers
  addresses                        only the house numbers
  service                          service roads: drives, ways on parking places
  tracks                           field and forest roads
  paths                            paths, footways, cycleways and stairs
  pois                             symbols of shops, stops and others; summits stay

Downloads and temporary files go to the folder ` + workName + ` in the folder where you are, or in the one
given with --work-dir. Making a map needs about four times its size, half of it there and half next to
the map. What was loaded for the hiking routes stays there for the next map. The folder can be deleted
when no map is being made.
`

const examples = `
Examples:
  Find the name of a region:
    ivaldi regions czech

  Make a map of a region:
    ivaldi build --region liberecky -o liberecky.pmtiles

  Look at it:
    ivaldi view liberecky.pmtiles

  Look at it in the terminal, e.g. over ssh:
    ivaldi view --terminal liberecky.pmtiles

  Make a map of a rectangle (west, south, east, north):
    ivaldi build --bbox 15.35,50.60,15.95,50.85 -o krkonose.pmtiles

  Make a smaller map, with less detail and without hiking routes:
    ivaldi build --region liberecky --maxzoom 14 --layers base,contours -o small.pmtiles

  Make a map without buildings and service roads:
    ivaldi build --region liberecky --without buildings,service -o light.pmtiles

  Make a map for a Garmin device:
    ivaldi build --region liberecky -o liberecky.img

  Make one with stronger roads, e.g. for a watch, under its own name:
    ivaldi build --region liberecky --style contrast --name "Liberec watch" -o watch.img

  Make a map here, with the downloads on another disk:
    ivaldi build --region liberecky --work-dir /mnt/big -o liberecky.pmtiles

  Convert a finished map for a Garmin device:
    ivaldi garmin liberecky.pmtiles

  Convert it for a Meshtastic device, and copy the folder maps to its memory card:
    ivaldi meshtastic liberecky.pmtiles
`

const buildExample = "\nexample: ivaldi build --region liberecky -o liberecky.pmtiles\nmore: ivaldi help"

func help() { fmt.Print(usage, examples) }

type options struct {
	region, bbox, file, out, layers, name string
	style, without, thin, work            string
	want                                  content
	maxzoom, step, jobs                   int
	refresh, force                        bool
	base, contours, hiking                bool
	garmin                                bool
}

func parse(args []string) (o options, err error) {
	f := flag.NewFlagSet("build", flag.ContinueOnError)
	f.SetOutput(discard{})
	f.StringVar(&o.region, "region", "", "")
	f.StringVar(&o.bbox, "bbox", "", "")
	f.StringVar(&o.file, "area-file", "", "")
	f.StringVar(&o.out, "o", "", "")
	f.StringVar(&o.out, "output", "", "")
	f.StringVar(&o.layers, "layers", "base,contours,hiking", "")
	f.StringVar(&o.name, "name", "", "")
	f.StringVar(&o.style, "style", "", "")
	f.StringVar(&o.without, "without", "", "")
	f.StringVar(&o.thin, "thin-paths", "", "")
	f.StringVar(&o.work, "work-dir", "", "")
	f.IntVar(&o.maxzoom, "maxzoom", 15, "")
	f.IntVar(&o.step, "contour-step", 10, "")
	f.IntVar(&o.jobs, "jobs", runtime.NumCPU(), "")
	f.BoolVar(&o.refresh, "refresh", false, "")
	f.BoolVar(&o.force, "force", false, "")
	if err = f.Parse(args); err != nil {
		return
	}
	if f.NArg() > 0 {
		return o, fmt.Errorf("unexpected '%s'", f.Arg(0))
	}
	given := 0
	for _, s := range []string{o.region, o.bbox, o.file} {
		if s != "" {
			given++
		}
	}
	switch {
	case given != 1:
		return o, errors.New("give exactly one of --region, --bbox and --area-file" + buildExample)
	case o.out == "":
		return o, errors.New("-o is missing: the file to write" + buildExample)
	case o.maxzoom < 8 || o.maxzoom > 15:
		return o, errors.New("--maxzoom must be 8 to 15")
	case !slices.Contains([]int{5, 10, 20, 25, 50}, o.step):
		return o, errors.New("--contour-step must be 5, 10, 20, 25 or 50")
	case o.jobs < 1:
		return o, errors.New("--jobs must be at least 1")
	}
	for l := range strings.SplitSeq(o.layers, ",") {
		switch strings.TrimSpace(l) {
		case "base":
			o.base = true
		case "contours":
			o.contours = true
		case "hiking":
			o.hiking = true
		default:
			return o, errors.New("--layers accepts only base, contours and hiking")
		}
	}
	o.garmin = strings.EqualFold(filepath.Ext(o.out), ".img")
	if o.garmin && o.maxzoom <= blockZoom {
		return o, fmt.Errorf("a map for Garmin needs --maxzoom %d or more", blockZoom+1)
	}
	if !o.garmin && o.style != "" {
		return o, errors.New("--style is for Garmin maps (.img) only: the look of a PMTiles map is up to the program that shows it")
	}
	if o.garmin {
		if o.style == "" {
			o.style = "standard"
		}
		if err := checkStyle(o.style); err != nil {
			return o, err
		}
	}
	// a map for Garmin is thinned out when it is converted; programs that show PMTiles can choose what they draw
	if o.want, err = parseContent(o.without, o.thin, o.garmin); err != nil {
		return o, err
	}
	if o.name == "" {
		o.name = strings.TrimSuffix(filepath.Base(o.out), filepath.Ext(o.out))
	}
	return o, nil
}

func parseRegionsArgs(args []string) (text, work string, err error) {
	f := flag.NewFlagSet("regions", flag.ContinueOnError)
	f.SetOutput(discard{})
	f.StringVar(&work, "work-dir", "", "")
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") { // the text may stand before the option
		text, args = args[0], args[1:]
	}
	if err = f.Parse(args); err != nil {
		return
	}
	rest := f.Args()
	if text == "" && len(rest) > 0 {
		text, rest = rest[0], rest[1:]
	}
	if len(rest) > 0 {
		err = errors.New("usage: ivaldi regions [TEXT] [--work-dir FOLDER]")
	}
	return
}

func parseGarmin(args []string) (o garminOptions, err error) {
	f := flag.NewFlagSet("garmin", flag.ContinueOnError)
	f.SetOutput(discard{})
	f.StringVar(&o.out, "o", "", "")
	f.StringVar(&o.out, "output", "", "")
	f.StringVar(&o.name, "name", "", "")
	f.StringVar(&o.style, "style", "standard", "")
	var without, thin string
	f.StringVar(&without, "without", "", "")
	f.StringVar(&thin, "thin-paths", "", "")
	f.IntVar(&o.page, "code-page", 0, "")
	f.IntVar(&o.jobs, "jobs", runtime.NumCPU(), "")
	f.BoolVar(&o.force, "force", false, "")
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
		return o, errors.New("usage: ivaldi garmin MAP.pmtiles [options]\nexample: ivaldi garmin liberecky.pmtiles")
	case len(rest) > 0:
		return o, fmt.Errorf("unexpected '%s'", rest[0])
	case o.jobs < 1:
		return o, errors.New("--jobs must be at least 1")
	}
	if err := checkStyle(o.style); err != nil {
		return o, err
	}
	if o.want, err = parseContent(without, thin, true); err != nil {
		return o, err
	}
	if o.out == "" {
		o.out = strings.TrimSuffix(o.in, filepath.Ext(o.in))
		if o.style != "standard" {
			o.out += "-" + o.style
		}
		o.out += ".img"
	}
	if o.name == "" {
		o.name = strings.TrimSuffix(filepath.Base(o.out), filepath.Ext(o.out))
	}
	return o, nil
}

type discard struct{}

func (discard) Write(b []byte) (int, error) { return len(b), nil }

// build makes a map. cache is the folder for downloads and temporary files.
func build(ctx context.Context, o options, cache string) error {
	if _, err := os.Stat(o.out); err == nil && !o.force {
		return fmt.Errorf("%s exists; use --force to replace it", o.out)
	}
	if err := os.MkdirAll(filepath.Dir(o.out), 0o755); err != nil {
		return err
	}
	release, err := useWork(cache)
	if err != nil {
		return err
	}
	defer release()
	if free, _ := space(cache); free > 0 {
		say("working folder: %s, %s are free there", cache, size(free))
	}
	if o.contours && o.maxzoom < 11 {
		o.contours = false
		say("contours are left out: they start at zoom 11")
	}
	var area orb.MultiPolygon
	var list, sources regions
	if o.region != "" || o.hiking {
		if list, err = loadRegions(ctx, cache); err != nil {
			return err
		}
	}
	switch {
	case o.region != "":
		r, err := list.find(o.region)
		if err != nil {
			return err
		}
		area, sources = r.shape, regions{r}
	case o.bbox != "":
		area, err = parseBbox(o.bbox)
	default:
		area, err = areaFile(o.file)
	}
	if err != nil {
		return err
	}
	if o.hiking && sources == nil {
		sources = list.covering(area)
	}
	want, err := coverOf(area, o.maxzoom)
	if err != nil {
		return err
	}
	work, err := os.MkdirTemp(cache, "work-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)

	var base, lines, trails *store
	var stores []*store
	defer func() { // before the work folder is removed
		for _, s := range stores {
			s.f.Close()
		}
	}()
	open := func(name string) *store {
		s, e := newStore(filepath.Join(work, name))
		if e != nil {
			err = e
		}
		stores = append(stores, s)
		return s
	}
	baseData, terrainData, lineData, trailData := open("base"), open("terrain"), open("contours"), open("hiking")
	if err != nil {
		return err
	}
	var meta map[string]any
	g, gctx := errgroup.WithContext(ctx)
	if o.base {
		g.Go(func() error {
			advance("base", 0, 1)
			key, err := newestBase(gctx)
			if err != nil {
				return err
			}
			h, m, err := fetch(gctx, "base", baseURL+"/"+key, want.ids(0, o.maxzoom), baseData)
			if err != nil {
				return fmt.Errorf("base map: %w", err)
			}
			if h.TileComp != compressGzip || h.TileType != typeMvt {
				return errors.New("the base map has an unexpected format")
			}
			say("base: %s from %s", size(baseData.end), key)
			base, meta = baseData, m
			return nil
		})
	}
	if o.contours {
		g.Go(func() error {
			h, _, err := fetch(gctx, "terrain", terrainURL+"/planet.pmtiles", want.ids(demZoom, demZoom), terrainData)
			if err != nil {
				return fmt.Errorf("terrain: %w", err)
			}
			if h.TileType != typeWebp {
				return errors.New("the terrain has an unexpected format")
			}
			say("contours: %s of terrain loaded", size(terrainData.end))
			count, err := makeContours(gctx, terrainData, o.step, o.maxzoom, o.jobs, want, lineData)
			if err != nil {
				return err
			}
			say("contours: %d lines in %d tiles", count, len(lineData.at))
			lines = lineData
			return nil
		})
	}
	if o.hiking {
		g.Go(func() error {
			if len(sources) == 0 {
				say("hiking: no OpenStreetMap extract for this area")
				return nil
			}
			var files, names []string
			for _, r := range sources {
				names = append(names, r.id)
			}
			say("hiking: data of %s", strings.Join(names, ", "))
			for _, r := range sources {
				f, err := osmExtract(gctx, cache, r, o.refresh)
				if err != nil {
					return err
				}
				files = append(files, f)
			}
			routes, ways, err := makeHiking(gctx, files, o.maxzoom, o.jobs, want, trailData)
			if err != nil {
				return err
			}
			say("hiking: %d routes on %d ways in the source data, %d tiles", routes, ways, len(trailData.at))
			trails = trailData
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return err
	}
	say("joining the layers")
	var extra []*store
	for _, s := range []*store{lines, trails} {
		if s != nil && len(s.at) > 0 {
			extra = append(extra, s)
		}
	}
	has := func(s *store) bool { return s != nil && len(s.at) > 0 }
	out := o.out
	if o.garmin {
		out = filepath.Join(work, "map.pmtiles")
	}
	meta = describe(meta, o.name, has(lines), has(trails), 11, hikingMin, o.maxzoom)
	inFile := o.want
	inFile.thin = inFile.thin && !o.garmin // the conversion does it
	var edit func(id uint64, tile []byte) ([]byte, error)
	if o.base && (inFile.thin || len(inFile.without) > 0) {
		inFile.describe(meta)
		edit = func(id uint64, tile []byte) ([]byte, error) {
			z, _, _ := tileZXY(id)
			return inFile.edit(tile, z, z <= o.maxzoom-2)
		}
	}
	res, err := writeMap(ctx, out, base, extra, meta, area, o.jobs, edit)
	if err != nil {
		return err
	}
	if o.garmin {
		return convertGarmin(ctx, garminOptions{in: out, out: o.out, name: o.name, style: o.style, want: o.want, jobs: o.jobs, force: o.force})
	}
	say("done: %s, %s, %d tiles, largest %s", o.out, size(res.size), res.tiles, size(int64(res.largest)))
	say("look at it with: ivaldi view %s", o.out)
	return nil
}

func run(args []string) error {
	cmd := ""
	given := len(args) > 0
	if given {
		cmd = args[0]
	}
	switch cmd {
	case "":
		if hasScreen() {
			hideConsole()
			cmd, args = "gui", []string{"gui"}
			break
		}
		help()
		return nil
	case "help", "-h", "--help":
		help()
		return nil
	case "version", "--version":
		fmt.Println("ivaldi", version, "(ivaldimaps)")
		return nil
	case "licences", "licenses":
		fmt.Print("ivaldimaps, copyright (c) 2026 Radim Vančo, https://github.com/FoxKyong/ivaldimaps\n\n", licence, "\n\n", libraryLicences)
		return nil
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch cmd {
	case "gui":
		o, err := parseGui(args[1:])
		if errors.Is(err, flag.ErrHelp) {
			help()
			return nil
		}
		if err != nil {
			return err
		}
		return runGui(ctx, o, given || fromShell())
	case "regions":
		text, work, err := parseRegionsArgs(args[1:])
		if errors.Is(err, flag.ErrHelp) {
			help()
			return nil
		}
		if err != nil {
			return err
		}
		cache, err := workFolder(work)
		if err != nil {
			return err
		}
		release, err := useWork(cache)
		if err != nil {
			return err
		}
		defer release()
		list, err := loadRegions(ctx, cache)
		if err != nil {
			return err
		}
		if text == "" {
			list.tree(func(depth int, r region) {
				fmt.Printf("%-44s %s\n", strings.Repeat("  ", depth)+r.id, r.name)
			})
			return nil
		}
		found := list.search(text)
		if len(found) == 0 {
			return fmt.Errorf("no region matches '%s'", text)
		}
		for _, r := range found {
			fmt.Printf("%-32s %s", r.id, r.name)
			if r.parent != "" {
				fmt.Printf("  (%s)", r.parent)
			}
			fmt.Println()
		}
		return nil
	case "garmin":
		o, err := parseGarmin(args[1:])
		if errors.Is(err, flag.ErrHelp) {
			help()
			return nil
		}
		if err == nil {
			err = convertGarmin(ctx, o)
		}
		if ctx.Err() != nil {
			return errors.New("interrupted")
		}
		return err
	case "meshtastic":
		o, err := parseMeshtastic(args[1:])
		if errors.Is(err, flag.ErrHelp) {
			help()
			return nil
		}
		if err == nil {
			err = convertMeshtastic(ctx, o)
		}
		if ctx.Err() != nil {
			return errors.New("interrupted")
		}
		return err
	case "view":
		o, err := parseView(args[1:])
		if errors.Is(err, flag.ErrHelp) {
			help()
			return nil
		}
		if err != nil {
			return err
		}
		return view(ctx, o)
	case "build":
		o, err := parse(args[1:])
		if errors.Is(err, flag.ErrHelp) {
			help()
			return nil
		}
		if err != nil {
			return err
		}
		cache, err := workFolder(o.work)
		if err != nil {
			return err
		}
		err = build(ctx, o, cache)
		if ctx.Err() != nil {
			return errors.New("interrupted")
		}
		if n := workSize(cache); err == nil && n > 0 {
			say("downloads for the next map: %s in %s; the folder can be deleted", size(n), cache)
		}
		return err
	}
	if strings.EqualFold(filepath.Ext(cmd), ".pmtiles") { // e.g. a file that was dropped on the program
		return run(append([]string{"view"}, args...))
	}
	return fmt.Errorf("unknown command '%s'; see ivaldi help", cmd)
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}
