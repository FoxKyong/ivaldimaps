# ivaldimaps

Offline vector maps for small devices, made on your own computer: choose a
region or a rectangle and get one file, [PMTiles](https://docs.protomaps.com/pmtiles/),
a Garmin map (`.img`) or a map for Meshtastic devices, with up to three parts:

- **base** – roads, paths, water, forests, buildings, places and peaks,
- **contours** – contour lines, 10 m apart by default,
- **hiking** – marked hiking routes in the colours of their marks.

Choose the area in a window or on the command line. The program is called `ivaldi`,
a single file without any dependencies: no container, no GDAL, no Python, no API key.

<img src="docs/images/window.png" width="640" alt="The window: choices on the left, the chosen region on a map on the right">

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
does not know them leaves them out. Tested with GNSS Info 1.3.

For other devices a finished map is converted, see [Garmin](#garmin) and
[Meshtastic](#meshtastic).

## Install

Download the program for your system from
[Releases](https://github.com/FoxKyong/ivaldimaps/releases):

| File | System |
|---|---|
| `ivaldi-linux-amd64` | Linux on a PC |
| `ivaldi-linux-arm64` | Raspberry Pi and other boards, 64-bit system |
| `ivaldi-linux-arm` | the same, 32-bit system (ARMv7) |
| `ivaldi-linux-riscv64` | boards with a 64-bit RISC-V processor |
| `ivaldi-windows-amd64.exe` | Windows |
| `ivaldi-mac-app-arm64.zip`, `ivaldi-mac-app-amd64.zip` | macOS 13 or newer on Apple silicon, on Intel: an application for a double click |
| `ivaldi-darwin-arm64`, `ivaldi-darwin-amd64` | the same for the command line |

```sh
sha256sum -c --ignore-missing SHA256SUMS
install -Dm755 ivaldi-linux-amd64 ~/.local/bin/ivaldi
```

On Arch Linux there is a package in the AUR,
[`ivaldimaps`](https://aur.archlinux.org/packages/ivaldimaps):

```sh
git clone https://aur.archlinux.org/ivaldimaps.git && cd ivaldimaps && makepkg -si
```

Tested on Linux, on a PC, on a Raspberry Pi CM5 and on an Orange Pi RV2 (RISC-V, built
there from source, Debian 13 from Armbian). A user reports that it works on a Mac with
Apple silicon, where the viewer, the window and the application have not been tried yet.
The Windows program made maps in Wine, but nobody has tried it on Windows itself. The
programs for 32-bit ARM and Intel Macs are built from the same source and not tried at
all. The programs are not signed, so Windows and macOS will ask before the first start.

## Make a map in the window

Start `ivaldi` without a command, or with a double click. The window opens in your
browser:

1. Choose a region by its name or with a click on the map, or draw a rectangle.
2. Choose the format, PMTiles, Garmin or Meshtastic, and what the map contains. The window tells how
   large the map will be, and how much has to be loaded for it.
3. Make the map, and look at it when it is ready.

Maps, downloads and temporary files go to the folder where you started `ivaldi`, with a
double click to the folder of the program, because that is where you have the space. If
nothing can be written there, or the program is in a folder for programs only, it is
`ivaldimaps` in your home folder. The window shows the free space and tells when it will
not be enough. Both folders, for maps and for downloads, can be changed there and are
remembered; a button deletes the downloads, see [Working folder](#working-folder). For a
Garmin or Meshtastic device there are two files: the map for the device, and the PMTiles
map it is made from, which can be looked at. The window also shows the same choices as a command.

Like the viewer, the window comes from `ivaldi` itself, and other computers cannot reach
it. The map behind the choices is loaded from the server of the base map, and only once:
it is kept in the working folder. `ivaldi` ends when the page is closed; a map that is being
made is finished first. Tried in Firefox and Chromium on Linux.

`ivaldi gui` opens the window, too, and has the options `--port N` and `--no-browser` of
[the viewer](#look-at-a-map), and `--work-dir`. Over ssh, `ivaldi` without a command shows the help.

## Use on the command line

```sh
ivaldi regions                                        # all names for --region
ivaldi regions czech                                  # only those that match
ivaldi build --region liberecky -o liberecky.pmtiles
ivaldi build --bbox 15.35,50.60,15.95,50.85 -o krkonose.pmtiles
```

`--bbox` is west, south, east, north. An own shape can be given with
`--area-file area.geojson`.

| Option | Meaning |
|---|---|
| `--maxzoom 8-15` | most detailed zoom, default 15; 14 makes the file about half as large, but lacks many street names, bus stops and small places |
| `--layers base,contours,hiking` | parts to include, default all |
| `--without LIST` | parts to leave out, see below |
| `--thin-paths on\|off` | fewer paths in the overviews, default `on` for Garmin devices and `off` for PMTiles |
| `--contour-step 5\|10\|20\|25\|50` | metres between contour lines, default 10 |
| `--name TEXT` | name stored in the map, default the file name |
| `--style NAME` | look of a map for Garmin devices, see [Garmin](#garmin) |
| `--jobs N` | processor cores to use, default all |
| `--refresh` | load OpenStreetMap data again instead of using those in the working folder |
| `--force` | replace an existing output file |
| `--work-dir FOLDER` | where to put downloads and temporary files, see [Working folder](#working-folder) |

`--without` takes one or more of these, for example `--without buildings,service`:

| Part | What it is |
|---|---|
| `buildings` | buildings and house numbers |
| `addresses` | only the house numbers; Garmin maps have none anyway |
| `service` | service roads: drives, ways on parking places |
| `tracks` | field and forest roads |
| `paths` | paths, footways, cycleways and stairs |
| `pois` | symbols of shops, stops and others; summits stay |

Marked hiking routes are lines of their own and stay also where the path below them is
left out. The Olomouc region without `buildings` has 75 MB instead of 89 MB.

`--thin-paths on` leaves out footways and stairs, and paths where they are very dense,
for example in cemeteries, two zooms before the most detailed one and further out. The
detailed view always has all of them.

An internet connection is needed. Only the tiles of the area are loaded from
the large files on the servers; a broken connection is tried again.

Measured on a virtual PC with 2 cores, OpenStreetMap extracts already loaded:

| Area | Size | Time | Memory |
|---|---|---|---|
| Krkonoše, 42 x 28 km, `--maxzoom 14` | 16.5 MB | 10 s | |
| Olomouc region | 89 MB | 23 s | |
| all of Czechia, `--maxzoom 14` | 669 MB | 82 s | 625 MB |
| all of Czechia | 1.28 GB | 170 s | |

### Working folder

Downloads and temporary files go to the folder `ivaldi-work` in the folder where you are.
`--work-dir /mnt/big` puts them into `/mnt/big/ivaldi-work` instead, for example when the
map is written to a small memory card.

Free disk space of about four times the size of the map is needed while it is made, half of
it in the working folder and half next to the map. The temporary files are removed at the
end. The OpenStreetMap extracts for the hiking routes stay for the next map, all of Czechia
has 0.96 GB; without `--layers ...hiking` none is needed. The folder can be deleted when no
map is being made.

Before version 1.3 this was one folder for all maps, on Linux `~/.cache/ivaldimaps`. It is
not used any more and can be deleted. Whoever wants one folder for all maps again sets
`IVALDI_CACHE` to its path.

## Look at a map

```sh
ivaldi view liberecky.pmtiles
```

<img src="docs/images/viewer.png" width="640" alt="The viewer: switches for the parts of the map on the left, data of the clicked objects on the right">

This opens the map in your browser: only this map, without a world map around it. The parts
of the map can be switched on and off, parts left out with `--without` are marked, and a
click shows all objects at that place with their data. It works without internet, the map
stays on your computer: the page comes from `ivaldi` itself and other computers cannot
reach it. `ivaldi` ends when the page is closed, or with Ctrl+C.

On a computer without a desktop, over ssh for example, `ivaldi` prints the address and
how to open it from your own computer. `--port N` chooses the port, `--no-browser` only
prints the address. Tried in Firefox and Chromium on Linux. The browser needs WebGL, which means graphics acceleration in most
of them. Maps for Garmin and Meshtastic devices cannot be shown, look at the PMTiles map
they are made from.

### In the terminal

```sh
ivaldi view --terminal liberecky.pmtiles
```

<img src="docs/images/terminal-dots.png" width="640" alt="The mountain Sněžka in the terminal: contour lines, streams and marked trails drawn with dots">

The same map made of characters, without a browser and without internet. It works over
ssh, too: put the map and `ivaldi` on the other computer and start it there.

| Key | |
|---|---|
| arrows, `h` `j` `k` `l` | move, with Shift half a screen |
| `+` `-` | zoom |
| `/` | find a place, a summit, or a position such as `50.736, 15.740`; accents are not needed |
| Enter | what is in the middle of the screen |
| `v` | parts of the map, the numbers switch them |
| `t` | dark or light colours |
| `d` | other characters for the lines |
| `?` `q` | help, end |

With the mouse: drag, turn the wheel, click on an object. Hiking routes that share a path
take turns on it with their colours.

Tried in Konsole, Alacritty and Kitty on Linux, also on a ClockworkPi with a Raspberry Pi
CM5 and on an Orange Pi RV2 (RISC-V). It moves smoothly on both. Not tried on Windows and
on a Mac yet.

**Dots, blocks or coarse:** Press `d` until the lines look best. `ivaldi` keeps the choice
for this terminal, and the one of dark or light colours, too. `dots` are the finest, but
the terminal needs to show the letters for the blind (Braille) well. Kitty, foot, Ghostty,
WezTerm and Contour draw them themselves and start with them. Konsole and Alacritty take them
from a font, and when that one shows the empty places as well, all lines become grey boxes.
So they start with `blocks`, which they draw themselves (Alacritty since 0.13.2). Other
terminals start with `coarse` characters, which nearly every font has.

The picture above has dots, and this is the same place with blocks:

<img src="docs/images/terminal.png" width="640" alt="The same part of the map drawn with blocks: the lines are wider and solid">

On Linux a small file can give Konsole a font with good dots, for example
`~/.config/fontconfig/conf.d/99-braille.conf`. Replace both names, the first one is the
font of your terminal:

```xml
<?xml version="1.0"?>
<!DOCTYPE fontconfig SYSTEM "fonts.dtd">
<fontconfig>
  <match target="pattern">
    <test name="family"><string>SauceCodePro Nerd Font</string></test>
    <edit name="family" mode="append" binding="strong">
      <string>IosevkaTerm Nerd Font Mono</string>
    </edit>
  </match>
</fontconfig>
```

Over ssh many terminals do not tell that they show all colours; if yours does, add
`--colors full`.

## Garmin

```sh
ivaldi build --region liberecky -o liberecky.img    # a new map
ivaldi garmin liberecky.pmtiles                     # or from a map made before, no internet needed
```

Tried on a **GPSMAP 67**, up to the map of all of Czechia; a map of one region is
redrawn faster there. The map of a region has been tried on a **fēnix 7**, too. Other
devices, older ones above all, have not been tried yet; reports are welcome.

The map has roads, paths, water, forests, buildings, names, symbols of the device,
contour lines and the hiking routes in the colours of their marks; two marks on
one way are drawn in turns. There is no routing and no search by name.
Elevations of contour lines follow the units set in the device.

Copy the file into the folder `Garmin` of the device or of its memory card, under a
name that is not there yet, and restart the device. Make a backup first and do not
replace the maps that are there. A memory card has to be formatted as FAT32. On the GPSMAP 67 the map is switched on in the Map Manager, and the
layer "CityNavigator" of the map page shows or hides it. It is drawn above
TopoActive maps; while it is on, it covers them. On the fēnix 7 a map
that was switched off sometimes stayed visible, even after zooming.

There are two styles. `standard` is for handheld devices. `contrast` has stronger
colours and darker edges of roads for displays with few colours, for example of
watches. The data are the same.

A map with the same `--name` has the same numbers inside, so do not keep two of them
in one device.

| Option | Meaning |
|---|---|
| `-o FILE.img` | the file to write, default the name of the map |
| `--style NAME` | `standard` (default) or `contrast` |
| `--name TEXT` | name of the map in the device, default the file name |
| `--without LIST`, `--thin-paths on\|off` | as for `ivaldi build`: one PMTiles map can give several Garmin maps |
| `--code-page N` | letters of the names: 1250 Central European, 1251 Cyrillic, 1252 Western European, 1253 Greek, 1254 Turkish, 1257 Baltic; default the one that fits best |

Other letters are replaced by similar ones, or by a question mark.

| Area | PMTiles | Garmin | Time |
|---|---|---|---|
| Krkonoše, `--maxzoom 14` | 16.5 MB | 6.6 MB | 2 s |
| Olomouc region | 89 MB | 29 MB | 7 s |
| all of Czechia | 1.28 GB | 437 MB | 90 s |

The writer follows the descriptions of the format by
[John Mechalas](https://sourceforge.net/projects/garmin-img/) and
[Herbert Oppmann](https://www.memotech.franken.de/FileFormats/). ivaldimaps is not
connected with Garmin.

## Meshtastic

```sh
ivaldi meshtastic liberecky.pmtiles     # from a finished map, no internet needed
```

This is for Meshtastic devices with a colour display and a memory card, on which the
firmware has the graphical interface (MUI), version 2.8.1 or newer. Tried on a **LilyGo
T-Deck Plus** with firmware 2.8.3; reports from other devices are welcome.

<img src="docs/images/meshtastic.png" width="640" alt="Four parts of maps in the size of the display, 320x240: mountains at zoom 12, 13 and 14, a city at zoom 15">

These devices show pictures only, so `ivaldi` draws the map itself: roads, paths, water,
forests, buildings, names, summits, contour lines and the hiking routes in the colours of
their marks. All pictures are in one file, `maps/liberecky/liberecky.pmtiles`. Copy the
folder `maps` to the memory card, next to maps that may be there already. On the device, a
long press on the map button shows the list of maps.

| Option | Meaning |
|---|---|
| `-o FOLDER` | where to write the folder `maps`, for example the memory card; default the folder of the map |
| `--name NAME` | name of the map on the device, up to 19 letters, default the file name |
| `--maxzoom 8-17` | most detailed zoom, default 15; up to two more than the PMTiles map has |
| `--without LIST`, `--thin-paths on\|off` | as for `ivaldi build`, all paths stay by default |

Pictures need more space than the map they are made from, and every further zoom about
three times as much:

| Area | PMTiles | up to zoom 14 | up to zoom 15 | Time |
|---|---|---|---|---|
| Olomouc region | 89 MB | 73 MB | 198 MB | 30 s |

Cards formatted as FAT32 cannot hold files over 4 GB. Names in letters other than Latin,
Greek and Cyrillic are left out. ivaldimaps is not connected with Meshtastic.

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

The font for Meshtastic maps is [Noto Sans](https://notofonts.github.io), under the SIL Open
Font License. The libraries in the program, [MapLibre GL JS](https://maplibre.org) for the viewer among
them, are under the MIT, ISC, BSD and Apache 2.0 licences, their texts are in [THIRD_PARTY_LICENSES.txt](THIRD_PARTY_LICENSES.txt) and `ivaldi
licences` prints them.

Contributions are welcome under the same licence: by sending one, you license it
under GPL-3.0-or-later.
