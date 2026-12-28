# ivaldimaps

Offline vector maps for small devices, made on your own computer: choose a
region or a rectangle and get one [PMTiles](https://docs.protomaps.com/pmtiles/)
file with up to three parts:

- **base** – roads, paths, water, forests, buildings, places and peaks,
- **contours** – contour lines, 10 m apart by default,
- **hiking** – marked hiking routes in the colours of their marks.

The command is `ivaldi`, a single program without any dependencies: no container,
no GDAL, no Python, no API key.

*In Norse mythology the sons of the dwarf Ivaldi built Skíðblaðnir, a ship that
could be folded like a cloth and put in a pocket. This does the same with maps.*

<p>
  <img src="docs/images/mountains.png" width="320" alt="Mountains with contour lines, marked trails and huts">
  <img src="docs/images/city.png" width="320" alt="City with streets, buildings and symbols">
</p>

The pictures show such maps in [GNSS Info](https://github.com/FoxKyong/gnss-info)
on an M5Stack CardputerZero, a 320x170 screen.

## Which programs can use the maps

Those that draw vector PMTiles with the layers of the Protomaps basemap. Contour
lines and hiking routes are two more layers, see [Tiles](#tiles); a program that
does not know them leaves them out. Tested with GNSS Info 1.3. Programs that need
maps made of pictures, or another file format, cannot use them.

## Install

Download the program for your system from
[Releases](https://github.com/FoxKyong/ivaldimaps/releases):

| File | System |
|---|---|
| `ivaldi-linux-amd64` | Linux on a PC |
| `ivaldi-linux-arm64` | Raspberry Pi and other boards, 64-bit system |
| `ivaldi-linux-arm` | the same, 32-bit system (ARMv7) |
| `ivaldi-windows-amd64.exe` | Windows |
| `ivaldi-darwin-arm64`, `ivaldi-darwin-amd64` | macOS on Apple silicon, on Intel |

```sh
sha256sum -c --ignore-missing SHA256SUMS
install -Dm755 ivaldi-linux-amd64 ~/.local/bin/ivaldi
```

Tested on Linux, on a PC and on a Raspberry Pi CM5. The programs for 32-bit ARM,
Windows and macOS are built from the same source, but nobody has tried them yet.
They are not signed, so Windows and macOS will ask before the first start.

## Use

```sh
ivaldi regions czech                                  # names for --region
ivaldi build --region liberecky -o liberecky.pmtiles
ivaldi build --bbox 15.35,50.60,15.95,50.85 -o krkonose.pmtiles
```

`--bbox` is west, south, east, north. An own shape can be given with
`--area-file area.geojson`.

| Option | Meaning |
|---|---|
| `--maxzoom 8-15` | most detailed zoom, default 15; 14 makes the file about half as large, but lacks many street names, bus stops and small places |
| `--layers base,contours,hiking` | parts to include, default all |
| `--contour-step 5\|10\|20\|25\|50` | metres between contour lines, default 10 |
| `--name TEXT` | name stored in the map, default the file name |
| `--jobs N` | processor cores to use, default all |
| `--refresh` | load OpenStreetMap data again instead of using the cache |
| `--force` | replace an existing output file |

An internet connection is needed. Only the tiles of the area are loaded from
the large files on the servers; a broken connection is tried again. OpenStreetMap
extracts for the hiking routes are kept in the cache folder (on Linux
`~/.cache/ivaldimaps`, or the folder in `IVALDI_CACHE`) and used again, all of
Czechia has 0.96 GB. The folder can be deleted at any time. Without
`--layers ...hiking` no extract is needed.

Measured on a virtual PC with 2 cores, OpenStreetMap extracts already in the cache:

| Area | Size | Time | Memory |
|---|---|---|---|
| Krkonoše, 42 x 28 km, `--maxzoom 14` | 16.5 MB | 10 s | |
| Olomouc region | 89 MB | 23 s | |
| all of Czechia, `--maxzoom 14` | 669 MB | 82 s | 625 MB |
| all of Czechia | 1.28 GB | 170 s | |

Free disk space of about four times the size of the map is needed while it is made.

## Build

[Go](https://go.dev) 1.26 or newer is needed:

```sh
go build -o ivaldi . # for this computer
./release.sh         # for all supported systems, into dist/
go test .            # tests, no internet needed
```

## Tiles

`base` has the layers of the [Protomaps basemap](https://docs.protomaps.com/basemaps/layers).

| Layer | Zoom | Properties |
|---|---|---|
| `contours` | from 11 every 100 m, from 12 every 50 m, from 13 all (with the 10 m step) | `ele` in metres, `idx` = 1 for every fifth line |
| `hiking` | from 8 international and national, from 10 regional, from 11 all | `color`, `name`, `network`, `i`, `n` |

A way with several marks is stored once per colour: `n` is the number of
colours, `i` the order of this one, so that they can take turns along the line.

## Data and licences

| Part | Source | Licence |
|---|---|---|
| base | [Protomaps](https://protomaps.com) daily build from OpenStreetMap | ODbL |
| contours | [Mapterhorn](https://mapterhorn.com/attribution) terrain | depends on the area, see the link |
| hiking | OpenStreetMap through [Geofabrik](https://download.geofabrik.de) | ODbL |

Maps must show the credit "© OpenStreetMap contributors", with contour lines
also "© Mapterhorn". The credit is stored in the file, too. No tiles are taken
from tile.openstreetmap.org.

`render-test/map_bench.cpp` measures how fast a device draws such a map on a
320x170 screen. Its views are around Sněžka and Špindlerův Mlýn.

## Licence

[GPL-3.0-or-later](LICENSE), © Radim Vančo (FoxKyong). Whoever passes ivaldimaps
on, changed or not, passes on its source under the same terms. This does not
apply to the maps made with it, see the table above for those.

The libraries in the program are under the MIT, BSD and Apache 2.0 licences, their
texts are in [THIRD_PARTY_LICENSES.txt](THIRD_PARTY_LICENSES.txt) and `ivaldi
licences` prints them.

Contributions are welcome under the same licence: by sending one, you license it
under GPL-3.0-or-later.
