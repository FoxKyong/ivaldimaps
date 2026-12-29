# Changelog

## 1.2.0

- `ivaldi view map.pmtiles` shows a map in the browser: only this map, with switches for its parts, and a click shows the data at that place. No internet is needed.
- `--without buildings,addresses,service,tracks,paths,pois` leaves parts out of a map, for PMTiles and Garmin alike. `--thin-paths on|off` decides if the overviews have all paths.
- `ivaldi regions` without a text lists all regions, countries with their parts below them.
- `ivaldi help` ends with examples, and `ivaldi build` shows one when the area or the file is missing.

## 1.1.0

- Maps for Garmin devices: `ivaldi garmin` converts a map, `ivaldi build -o map.img` makes one directly. Tried on a GPSMAP 67 and a fēnix 7. `--style contrast` draws stronger roads for displays with few colours. The maps have no routing and no search by name.

## 1.0.0

- First public version: vector maps in one PMTiles file for a region, a rectangle or an own shape, with a base map, contour lines and marked hiking routes.
