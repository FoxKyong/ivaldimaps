// SPDX-License-Identifier: GPL-3.0-or-later
// The look of the map and the switches: every group is one part of the map that can be shown or hidden.

const kind = ['get', 'kind'], detail = ['get', 'kind_detail'];
const is = (what, ...names) => ['match', what, names, true, false];
const zoom = (...stops) => ['interpolate', ['exponential', 1.5], ['zoom'], ...stops];
const smooth = { 'line-cap': 'round', 'line-join': 'round' };
const plain = ['Noto Sans', 'Arial'], bold = ['Noto Sans Bold', 'Noto Sans', 'Arial'], italic = ['Noto Sans Italic', 'Noto Sans', 'Arial'];
const halo = { 'text-halo-color': '#ffffff', 'text-halo-width': 1.4 };
const serviceKinds = ['service', 'driveway', 'parking_aisle'];

const land = [
	['#e4dfd8', 'residential', 'urban_area'],
	['#d8d0dc', 'industrial', 'commercial', 'railway', 'quarry'],
	['#e8c8c0', 'military'],
	['#ece0c0', 'school', 'kindergarten', 'university', 'college', 'hospital'],
	['#dcdce4', 'aerodrome', 'airfield'],
	['#f3efd9', 'farmland'],
	['#d4ecb4', 'grassland', 'park', 'meadow', 'grass', 'garden', 'village_green', 'allotments', 'recreation_ground', 'golf_course', 'dog_park', 'zoo'],
	['#c4dc98', 'scrub'],
	['#c8e4a0', 'orchard', 'vineyard'],
	['#a4d488', 'forest', 'wood'],
	['#b8dcd0', 'wetland'],
	['#e8dcb8', 'barren', 'sand', 'beach', 'bare_rock', 'scree'],
	['#e4f4fc', 'glacier'],
	['#b8d0b0', 'cemetery'],
	['#b0e0c0', 'pitch', 'playground'],
	['#e8e4e8', 'pedestrian', 'platform'],
	['#b8b8c8', 'runway', 'taxiway'],
	['#c8c4bc', 'dam', 'pier'],
];
const landColor = ['match', kind, ...land.flatMap(([color, ...names]) => [names, color]), '#00000000'];

const routeColors = { red: '#e00000', blue: '#0038e0', green: '#008c28', yellow: '#f0b400', black: '#202020', orange: '#f07800', brown: '#8a4b14', purple: '#8020c0', white: '#f8f8f8' };
const routeColor = ['match', ['get', 'color'], ...Object.entries(routeColors).flat(), '#a020c0'];

const label = ['coalesce', ['get', 'name'], ['get', 'ref'], ''];
const road = (id, filter, color, edge, widths, extra = {}) => [
	{ id: id + '-edge', type: 'line', in: 'roads', filter, layout: smooth, paint: { 'line-color': edge, 'line-width': zoom(...widths.map((w, i) => i % 2 ? w + 1.6 : w)), ...extra } },
	{ id, type: 'line', in: 'roads', filter, layout: smooth, paint: { 'line-color': color, 'line-width': zoom(...widths), ...extra } },
];
const roadName = (id, filter, minzoom) => ({
	id, type: 'symbol', in: 'roads', filter, minzoom,
	layout: { 'symbol-placement': 'line', 'text-field': label, 'text-font': plain, 'text-size': 12 }, paint: { 'text-color': '#40403c', ...halo },
});

const isService = ['all', is(kind, 'minor_road'), is(detail, ...serviceKinds)];
const isTrack = ['all', is(kind, 'path'), is(detail, 'track')];
const isPath = ['all', is(kind, 'path'), ['!', is(detail, 'track')]];
const isStreet = ['any', ['all', is(kind, 'minor_road'), ['!', is(detail, ...serviceKinds)]], is(kind, 'other')];
const shape = ['geometry-type'];
const isLine = is(shape, 'LineString', 'MultiLineString'), isPoint = is(shape, 'Point', 'MultiPoint'), isArea = is(shape, 'Polygon', 'MultiPolygon');

// sample: what the switch shows; part: the name for --without; from: a layer of the file that has to be there
export const groups = [
	{ id: 'hiking', title: 'Hiking routes', from: 'hiking', sample: '<path d="M1 5h24" stroke="#e00000" stroke-width="3"/><path d="M1 9h24" stroke="#0038e0" stroke-width="3"/>' },
	{ id: 'contours', title: 'Contour lines', from: 'contours', sample: '<path d="M1 10q12-9 24 0" stroke="#b07840" stroke-width="1.5"/>' },
	{ id: 'roads', title: 'Roads and streets', from: 'roads', sample: '<path d="M1 7h24" stroke="#b06a20" stroke-width="6"/><path d="M1 7h24" stroke="#ffc870" stroke-width="4"/>' },
	{ id: 'service', title: 'Service roads', from: 'roads', part: 'service', sample: '<path d="M1 7h24" stroke="#a8a49c" stroke-width="4"/><path d="M1 7h24" stroke="#fff" stroke-width="2"/>' },
	{ id: 'tracks', title: 'Field and forest roads', from: 'roads', part: 'tracks', sample: '<path d="M1 7h24" stroke="#8a6030" stroke-width="2" stroke-dasharray="6 2"/>' },
	{ id: 'paths', title: 'Paths', from: 'roads', part: 'paths', sample: '<path d="M1 7h24" stroke="#6a4420" stroke-width="1.5" stroke-dasharray="3 2"/>' },
	{ id: 'rail', title: 'Railways', from: 'roads', sample: '<path d="M1 7h24" stroke="#505058" stroke-width="3"/><path d="M1 7h24" stroke="#fff" stroke-width="1.4" stroke-dasharray="4 4"/>' },
	{ id: 'buildings', title: 'Buildings', from: 'buildings', part: 'buildings', sample: '<path d="M5 2h9v4h7v6H5z" fill="#c4b4a4" stroke="#907c68"/>' },
	{ id: 'addresses', title: 'House numbers', from: 'buildings', part: 'addresses', sample: '<text x="13" y="11" font-size="10" text-anchor="middle" fill="#604c3c">12</text>' },
	{ id: 'pois', title: 'Shops, stops and others', from: 'pois', part: 'pois', sample: '<circle cx="13" cy="7" r="4" fill="#7048b0"/>' },
	{ id: 'summits', title: 'Summits', from: 'pois', sample: '<path d="M8 11 13 3l5 8z" fill="#7a4a1c"/>' },
	{ id: 'places', title: 'Towns and places', from: 'places', sample: '<text x="13" y="11" font-size="10" font-weight="bold" text-anchor="middle" fill="#202020">Abc</text>' },
	{ id: 'water', title: 'Water', from: 'water', sample: '<path d="M0 0h26v14H0z" fill="#8cc4f0"/>' },
	{ id: 'land', title: 'Forests, fields, land use', from: 'landuse', sample: '<path d="M0 0h13v14H0z" fill="#a4d488"/><path d="M13 0h13v14H13z" fill="#d4ecb4"/>' },
	{ id: 'boundaries', title: 'Boundaries', from: 'boundaries', sample: '<path d="M1 7h24" stroke="#a04890" stroke-width="2" stroke-dasharray="6 2 1 2"/>' },
];

const summit = ['any', is(kind, 'peak', 'volcano', 'hill'), ['all', is(kind, 'attraction'), ['has', 'elevation']]];

// The order is the order of drawing.
const looks = {
	land: [
		{ id: 'landcover', type: 'fill', in: 'landcover', maxzoom: 8, paint: { 'fill-color': landColor, 'fill-antialias': false } },
		{ id: 'landuse', type: 'fill', in: 'landuse', filter: isArea, paint: { 'fill-color': landColor, 'fill-antialias': false } },
		{ id: 'reserve', type: 'line', in: 'landuse', minzoom: 11, filter: is(kind, 'nature_reserve', 'national_park', 'protected_area'), paint: { 'line-color': '#408040', 'line-width': 1.2, 'line-dasharray': [4, 3] } },
	],
	water: [
		{ id: 'water', type: 'fill', in: 'water', filter: isArea, paint: { 'fill-color': '#8cc4f0' } },
		{ id: 'stream', type: 'line', in: 'water', filter: ['all', isLine, ['!', is(kind, 'river', 'canal')]], layout: smooth, paint: { 'line-color': '#58a0dc', 'line-width': zoom(11, 0.5, 15, 1.4, 18, 4) } },
		{ id: 'river', type: 'line', in: 'water', filter: ['all', isLine, is(kind, 'river', 'canal')], layout: smooth, paint: { 'line-color': '#58a0dc', 'line-width': zoom(7, 0.6, 12, 2, 16, 5) } },
	],
	contours: [
		{ id: 'contour', type: 'line', in: 'contours', filter: ['!=', ['get', 'idx'], 1], paint: { 'line-color': '#b07840', 'line-opacity': 0.55, 'line-width': 0.7 } },
		{ id: 'contour-main', type: 'line', in: 'contours', filter: ['==', ['get', 'idx'], 1], paint: { 'line-color': '#a06428', 'line-opacity': 0.8, 'line-width': 1.2 } },
	],
	buildings: [
		{ id: 'building', type: 'fill', in: 'buildings', filter: isArea, paint: { 'fill-color': '#c4b4a4', 'fill-outline-color': '#907c68' } },
	],
	service: road('service', isService, '#ffffff', '#a8a49c', [12, 0.6, 15, 2, 18, 8]),
	tracks: [
		{ id: 'track', type: 'line', in: 'roads', filter: isTrack, paint: { 'line-color': '#8a6030', 'line-width': zoom(11, 0.6, 15, 1.8, 18, 4), 'line-dasharray': [6, 1.5] } },
	],
	paths: [
		{ id: 'path', type: 'line', in: 'roads', filter: ['all', isPath, ['!', is(detail, 'steps', 'cycleway')]], paint: { 'line-color': '#6a4420', 'line-width': zoom(11, 0.6, 15, 1.4, 18, 3), 'line-dasharray': [3, 1.5] } },
		{ id: 'cycleway', type: 'line', in: 'roads', filter: ['all', isPath, is(detail, 'cycleway')], paint: { 'line-color': '#7048b0', 'line-width': zoom(11, 0.6, 15, 1.4, 18, 3), 'line-dasharray': [4, 1.5] } },
		{ id: 'steps', type: 'line', in: 'roads', filter: ['all', isPath, is(detail, 'steps')], paint: { 'line-color': '#c03020', 'line-width': zoom(13, 1, 15, 2.4, 18, 6), 'line-dasharray': [0.5, 0.4] } },
	],
	rail: [
		{ id: 'rail', type: 'line', in: 'roads', filter: is(kind, 'rail'), paint: { 'line-color': '#505058', 'line-width': zoom(8, 0.8, 14, 2.6, 18, 5) } },
		{ id: 'rail-dash', type: 'line', in: 'roads', filter: is(kind, 'rail'), minzoom: 12, paint: { 'line-color': '#ffffff', 'line-width': zoom(12, 0.8, 14, 1.2, 18, 3), 'line-dasharray': [5, 5] } },
		{ id: 'ferry', type: 'line', in: 'roads', filter: is(kind, 'ferry'), paint: { 'line-color': '#3870b0', 'line-width': 1.2, 'line-dasharray': [5, 3] } },
		{ id: 'aeroway', type: 'line', in: 'roads', filter: is(kind, 'aeroway'), paint: { 'line-color': '#a0a0b4', 'line-width': zoom(10, 1, 15, 8, 18, 40) } },
	],
	roads: [
		...road('street', isStreet, '#ffffff', '#98948c', [11, 0.6, 14, 3, 18, 14]),
		...road('major', is(kind, 'major_road'), '#ffe08c', '#b08830', [7, 0.7, 12, 2.6, 15, 6, 18, 18]),
		...road('highway', is(kind, 'highway'), '#ffb060', '#b06a20', [5, 0.7, 12, 4, 15, 8, 18, 22]),
	],
	boundaries: [
		{ id: 'parish', type: 'line', in: 'boundaries', minzoom: 12, filter: ['!', is(kind, 'country', 'region', 'county')], paint: { 'line-color': '#a04890', 'line-opacity': 0.4, 'line-dasharray': [6, 2, 1, 2] } },
		{ id: 'boundary', type: 'line', in: 'boundaries', filter: is(kind, 'region', 'county'), paint: { 'line-color': '#a04890', 'line-opacity': 0.5, 'line-width': ['match', kind, 'region', 1.8, 1], 'line-dasharray': [6, 2, 1, 2] } },
		{ id: 'border', type: 'line', in: 'boundaries', filter: is(kind, 'country'), paint: { 'line-color': '#a04890', 'line-opacity': 0.8, 'line-width': 2.6, 'line-dasharray': [6, 2, 1, 2] } },
	],
	hiking: [ // several marks on one way lie side by side
		{
			id: 'route', type: 'line', in: 'hiking', layout: { 'line-join': 'round', 'line-cap': 'butt' },
			paint: {
				'line-color': routeColor, 'line-opacity': 0.85, 'line-width': zoom(8, 1.2, 12, 2.2, 16, 4),
				'line-offset': zoom(...[[8, 1.2], [12, 2.2], [16, 4]].flatMap(([z, w]) => [z, ['*', w, ['-', ['coalesce', ['get', 'i'], 0], ['/', ['-', ['coalesce', ['get', 'n'], 1], 1], 2]]]])),
			},
		},
	],
};

// Texts are drawn above everything else.
const texts = {
	contours: [{ id: 'contour-text', type: 'symbol', in: 'contours', minzoom: 12, filter: ['==', ['get', 'idx'], 1], layout: { 'symbol-placement': 'line', 'text-field': ['to-string', ['get', 'ele']], 'text-font': plain, 'text-size': 10 }, paint: { 'text-color': '#805020', ...halo } }],
	addresses: [{ id: 'address', type: 'symbol', in: 'buildings', minzoom: 16, filter: is(kind, 'address'), layout: { 'text-field': ['coalesce', ['get', 'addr_housenumber'], ''], 'text-font': plain, 'text-size': 10 }, paint: { 'text-color': '#604c3c', 'text-halo-color': '#ffffffc0', 'text-halo-width': 1 } }],
	paths: [roadName('path-text', isPath, 15)],
	tracks: [roadName('track-text', isTrack, 15)],
	service: [roadName('service-text', isService, 15)],
	roads: [
		roadName('street-text', isStreet, 14), roadName('major-text', is(kind, 'major_road', 'highway'), 12),
	],
	water: [
		{ id: 'river-text', type: 'symbol', in: 'water', filter: isLine, minzoom: 12, layout: { 'symbol-placement': 'line', 'text-field': ['coalesce', ['get', 'name'], ''], 'text-font': italic, 'text-size': 12 }, paint: { 'text-color': '#2060a0', ...halo } },
		{ id: 'lake-text', type: 'symbol', in: 'water', filter: ['!', isLine], minzoom: 11, layout: { 'text-field': ['coalesce', ['get', 'name'], ''], 'text-font': italic, 'text-size': 12, 'text-max-width': 7 }, paint: { 'text-color': '#2060a0', ...halo } },
	],
	pois: [
		{ id: 'poi', type: 'circle', in: 'pois', minzoom: 13, filter: ['!', summit], paint: { 'circle-radius': zoom(13, 2, 17, 5), 'circle-color': ['match', kind, ['bus_stop', 'bus_station', 'station', 'halt', 'tram_stop', 'ferry_terminal', 'aerodrome'], '#2068c0', ['restaurant', 'fast_food', 'cafe', 'pub', 'bar', 'biergarten', 'supermarket', 'convenience', 'bakery'], '#c06010', ['hotel', 'hostel', 'motel', 'guest_house', 'chalet', 'camp_site', 'alpine_hut', 'wilderness_hut', 'shelter'], '#a02870', '#7048b0'], 'circle-stroke-color': '#ffffff', 'circle-stroke-width': 1 } },
		{ id: 'poi-text', type: 'symbol', in: 'pois', minzoom: 15, filter: ['all', ['!', summit], ['has', 'name']], layout: { 'text-field': ['get', 'name'], 'text-font': plain, 'text-size': 11, 'text-anchor': 'top', 'text-offset': [0, 0.6], 'text-max-width': 8 }, paint: { 'text-color': '#503088', ...halo } },
	],
	summits: [
		{ id: 'summit', type: 'symbol', in: 'pois', filter: summit, minzoom: 10, layout: { 'text-field': ['concat', '▲\n', ['coalesce', ['get', 'name'], ''], ['case', ['has', 'elevation'], ['concat', '\n', ['to-string', ['round', ['to-number', ['get', 'elevation'], 0]]], ' m'], '']], 'text-font': plain, 'text-size': 11, 'text-line-height': 1.1 }, paint: { 'text-color': '#7a4a1c', ...halo } },
	],
	places: [
		{ id: 'place', type: 'symbol', in: 'places', filter: ['!', is(kind, 'country', 'region')], layout: { 'text-field': ['coalesce', ['get', 'name'], ''], 'text-font': ['match', detail, ['city', 'town'], ['literal', bold], ['literal', plain]], 'text-size': ['match', detail, 'city', 18, 'town', 15, 'village', 13, 11], 'symbol-sort-key': ['-', 0, ['coalesce', ['get', 'population_rank'], 0]], 'text-max-width': 8 }, paint: { 'text-color': '#202020', ...halo } },
		{ id: 'country', type: 'symbol', in: 'places', filter: is(kind, 'country', 'region'), maxzoom: 9, layout: { 'text-field': ['coalesce', ['get', 'name'], ''], 'text-font': bold, 'text-size': 14, 'text-letter-spacing': 0.1 }, paint: { 'text-color': '#805078', ...halo } },
	],
};

const known = new Set(['earth', 'landcover', 'landuse', 'water', 'contours', 'buildings', 'roads', 'boundaries', 'hiking', 'pois', 'places']);

// styleOf makes the style for a map and adds a switch for every layer that is not known, so that nothing stays hidden.
export function styleOf(info, tiles) {
	const own = info.layers.filter((l) => !known.has(l));
	const list = own.map((l) => ({ id: 'own-' + l, title: l, from: l, sample: '<path d="M1 7h24" stroke="#d000b0" stroke-width="2"/>' }));
	const layers = [
		{ id: 'background', type: 'background', paint: { 'background-color': '#dcdfe3' } },
		{ id: 'earth', type: 'fill', source: 'map', 'source-layer': 'earth', filter: isArea, paint: { 'fill-color': '#fcfaf4', 'fill-antialias': false } },
	];
	const add = (group, { in: from, ...l }) => {
		if (info.layers.includes(from)) layers.push({ ...l, source: 'map', 'source-layer': from, metadata: { group } });
	};
	for (const part of [looks, texts]) {
		for (const [group, ls] of Object.entries(part)) ls.forEach((l) => add(group, l));
	}
	for (const l of own) {
		const group = 'own-' + l, color = '#d000b0';
		add(group, { id: group + '-area', in: l, type: 'fill', filter: isArea, paint: { 'fill-color': color, 'fill-opacity': 0.15 } });
		add(group, { id: group + '-line', in: l, type: 'line', filter: ['!', isPoint], paint: { 'line-color': color, 'line-width': 1.2 } });
		add(group, { id: group + '-point', in: l, type: 'circle', filter: isPoint, paint: { 'circle-color': color, 'circle-radius': 3 } });
	}
	return {
		groups: [...(groups.some((g) => info.layers.includes(g.from)) || !own.length ? groups : []), ...list],
		style: {
			version: 8,
			sources: { map: { type: 'vector', tiles: [tiles], minzoom: info.minzoom, maxzoom: info.maxzoom, bounds: info.bounds } },
			layers,
		},
	};
}
