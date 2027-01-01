# Changelog

## 1.5.1

- A program for Linux on RISC-V, `ivaldi-linux-riscv64`.
- Lines cut at the edge of a tile are rounded on 64-bit ARM and RISC-V like on a PC. Maps made there with 1.5.0 are fine; only a test failed when the program was built from source.

## 1.5.0

- Look at a map in the terminal, also over ssh: `ivaldi view --terminal map.pmtiles`. Move and zoom with the keys or the mouse, find places and summits, switch parts of the map, and see what is at a place. The key `d` changes how the lines are drawn; the choice is kept for each terminal.

## 1.4.0

- Maps for Meshtastic devices with a colour display and a memory card: `ivaldi meshtastic map.pmtiles` draws them from a finished map, and the window has Meshtastic as a third format. Firmware 2.8.1 or newer is needed. Tried on a T-Deck Plus with firmware 2.8.3.

## 1.3.0

- Maps can be made in a window: start `ivaldi` without a command, or with a double click. It opens in the browser. Choose a region or draw a rectangle, choose what the map contains, see how large it will be, make it and look at it. `ivaldi gui` does the same and has the options `--port` and `--no-browser`.
- Downloads and temporary files now go to `ivaldi-work` in the folder where `ivaldi` is started, and no longer to the cache folder in your home folder. `--work-dir` chooses another place. The window shows the folder with its size and the free space, tells when the space will not be enough, and can delete the downloads. The old folder (on Linux `~/.cache/ivaldimaps`) can be deleted; `IVALDI_CACHE` still works.
- For the Mac there is an application in a zip file, too.
- `ivaldi` without a command showed the help before. It still does over ssh and without a desktop; otherwise use `ivaldi help`.

## 1.2.0

- `ivaldi view map.pmtiles` shows a map in the browser: only this map, with switches for its parts, and a click shows the data at that place. No internet is needed.
- `--without buildings,addresses,service,tracks,paths,pois` leaves parts out of a map, for PMTiles and Garmin alike. `--thin-paths on|off` decides if the overviews have all paths.
- `ivaldi regions` without a text lists all regions, countries with their parts below them.
- `ivaldi help` ends with examples, and `ivaldi build` shows one when the area or the file is missing.

## 1.1.0

- Maps for Garmin devices: `ivaldi garmin` converts a map, `ivaldi build -o map.img` makes one directly. Tried on a GPSMAP 67 and a fēnix 7. `--style contrast` draws stronger roads for displays with few colours. The maps have no routing and no search by name.

## 1.0.0

- First public version: vector maps in one PMTiles file for a region, a rectangle or an own shape, with a base map, contour lines and marked hiking routes.
