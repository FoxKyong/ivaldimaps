// SPDX-License-Identifier: GPL-3.0-or-later
// The window that makes maps: the choices on the left, the area on the map.
import * as maplibregl from './maplibre/maplibre-gl.mjs';
import { groups, styleOf } from './look.js';

const $ = (id) => document.getElementById(id);
const base = new URL('../', import.meta.url).href;
const say = (text) => { $('message').textContent = text; $('message').hidden = !text; };
const make = (tag, text = '', name = '') => {
	const e = document.createElement(tag);
	e.textContent = text;
	if (name) e.className = name;
	return e;
};
const bytes = (n) => n < 1e6 ? `${Math.ceil(n / 1e3)} kB` : n < 1e9 ? `${(n / 1e6).toFixed(n < 1e7 ? 1 : 0)} MB` : `${(n / 1e9).toFixed(1)} GB`;
const plainText = (s) => s.normalize('NFD').replace(/\p{M}/gu, '').replaceAll('ł', 'l').toLowerCase();

async function ask(path, body, signal) {
	const r = await fetch(base + path, body === undefined ? { signal } : { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body), signal });
	if (!r.ok) throw new Error((await r.text()).trim() || 'HTTP ' + r.status);
	return r.status === 204 ? null : r.json();
}

const setup = await ask('setup.json');
$('folder').value = setup.folder;

// ---- the choices ----

const form = $('form');
const chosen = { region: null, box: null }; // region: a feature; box: [west, south, east, north]
const byRegion = () => form.elements.area.value === 'region';
const format = () => form.elements.format.value;
const garmin = () => format() === 'garmin';
let ownName = false, ownThin = false; // typed or switched by the user, so do not change it

const boxes = {};
for (const g of groups) {
	if (!g.part && g.id !== 'hiking' && g.id !== 'contours') continue;
	const row = make('label'), box = make('input');
	Object.assign(box, { type: 'checkbox', name: g.id, checked: true });
	const picture = new DOMParser().parseFromString(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 26 14" fill="none" aria-hidden="true">${g.sample}</svg>`, 'image/svg+xml').documentElement;
	row.append(box, picture, make('span', g.title));
	boxes[g.id] = box;
	$('layers').appendChild(make('li')).append(row);
}
$('layers').after(make('p', 'Roads, water, forests, places and summits are always there.', 'note'));

function wish() {
	return {
		region: byRegion() ? chosen.region.properties.id : '', bbox: byRegion() ? [0, 0, 0, 0] : chosen.box,
		name: $('name').value, folder: $('folder').value, format: format(), pictures: Number($('pictures').value), style: $('style').value,
		contours: boxes.contours.checked, hiking: boxes.hiking.checked, step: Number($('step').value), maxzoom: Number($('maxzoom').value),
		without: groups.filter((g) => g.part && !boxes[g.id].checked && !(g.id === 'addresses' && !boxes.buildings.checked)).map((g) => g.part),
		thin: $('thin').checked, refresh: $('refresh').checked && !$('refresh-line').hidden, replace: false,
	};
}

const defaultName = () => byRegion() ? chosen.region?.properties.id.replaceAll('/', '-') ?? '' : chosen.box ? 'map' : '';

function arrange() {
	$('by-region').hidden = !byRegion();
	$('by-bbox').hidden = byRegion();
	$('style-line').hidden = !garmin();
	$('pictures-line').hidden = format() !== 'meshtastic';
	$('format-note').textContent = {
		pmtiles: 'For programs such as GNSS Info.',
		garmin: 'For handhelds and watches, a file .img. The PMTiles map it is made from stays next to it, to look at it here.',
		meshtastic: 'For devices with a colour display and a memory card, firmware 2.8.1 or newer. The map is in a folder maps, copy it to the card. The PMTiles map it is made from stays, to look at it here.',
	}[format()];
	if (!ownThin) $('thin').checked = garmin();
	if (!ownName) $('name').value = defaultName();
	if (boxes.addresses.disabled === boxes.buildings.checked) { // house numbers belong to the buildings
		boxes.addresses.disabled = !boxes.buildings.checked;
		boxes.addresses.checked = boxes.buildings.checked;
	}
	$('step').disabled = !boxes.contours.checked;
}

const estimateText = (text, bad = false) => { $('estimate').textContent = text; $('estimate').className = bad ? 'bad' : ''; };
let asking = null, timer = 0;
function changed() {
	arrange();
	clearTimeout(timer);
	asking?.abort();
	$('ask').hidden = true;
	const ready = byRegion() ? chosen.region : chosen.box;
	$('go').disabled = true;
	if (!ready) {
		estimateText(byRegion() ? 'Choose a region.' : 'Draw a rectangle.');
		$('command').hidden = true;
		return;
	}
	estimateText('Asking for the size …');
	$('go').disabled = !$('name').value.trim() || wrongWork;
	timer = setTimeout(check, 400);
}

async function check() {
	const now = asking = new AbortController();
	try {
		const a = await ask('check', wish(), now.signal);
		if (now.signal.aborted) return;
		$('command').hidden = false;
		$('command').querySelector('pre').textContent = a.commands.join('\n');
		const e = a.estimate, km2 = e.km2 < 100 ? e.km2.toFixed(1) : Math.round(e.km2).toLocaleString('en');
		const old = e.olddays >= 0;
		$('refresh-line').hidden = !old && !$('refresh').checked;
		if (old) $('refresh-text').textContent = `Load the hiking data again, they are ${e.olddays < 1 ? 'from today' : Math.floor(e.olddays) === 1 ? '1 day old' : Math.floor(e.olddays) + ' days old'}`;
		if (a.problem) estimateText(`${km2} km². The size is not known: ${a.problem}`, true);
		else if (!e.map) estimateText(`${km2} km². This is very large: hundreds of gigabytes may be loaded. Choose a smaller area.`, true);
		else if (a.shortage) estimateText(`${km2} km². ${a.shortage}`, true);
		else estimateText(`${km2} km², the ${format() === 'pmtiles' ? '' : 'PMTiles '}map will have ${wish().without.length ? 'up to about' : 'about'} ${bytes(e.map)}${e.pictures ? `, the one for Meshtastic about ${bytes(e.pictures)}` : ''}. To load: ${bytes(e.load)}.`);
	} catch (err) {
		if (err.name === 'AbortError') return;
		estimateText(err.message, true);
		$('go').disabled = true;
	}
}

form.addEventListener('input', (ev) => {
	if (ev.target.id === 'search' || ev.target.id === 'work-folder') return;
	if (ev.target.id === 'name') ownName = $('name').value !== '';
	if (ev.target.id === 'thin') ownThin = true;
	if (ev.target.closest('#edges')) return;
	if (ev.target.name === 'area') showArea();
	changed();
});
$('folder').addEventListener('change', () => { listMaps(); tellWork(); });

// ---- the working folder ----

let places = null, wrongWork = false;
function showWork(p) {
	places = p;
	wrongWork = false;
	if (document.activeElement !== $('work-folder')) $('work-folder').value = p.folder || p.path;
	$('work-folder').disabled = !p.folder; // given by IVALDI_CACHE
	const used = p.size ? bytes(p.size) : 'empty', free = p.free ? `, ${bytes(p.free)} free` : '';
	$('work-info').textContent = `Now in ${p.path}: ${used}${free}`;
	$('work-info').className = 'note';
	$('clear').hidden = !p.size;
	$('home').hidden = !p.folder || (p.folder === p.start && $('folder').value === p.start);
	$('home').title = p.start;
	$('work-buttons').hidden = $('clear').hidden && $('home').hidden;
	const maps = $('folder').value;
	$('work-places').textContent = `Downloads and temporary files: ${p.path}, ${used}${free}\nMap: ${maps}${p.mapsfree ? `, ${bytes(p.mapsfree)} free` : ''}`;
}
const tellWork = () => ask('work.json?maps=' + encodeURIComponent($('folder').value)).then((p) => { if (!wrongWork) showWork(p); }).catch(() => {}); // the page tells when ivaldi has ended
async function changeWork(path, body) {
	$('clear-ask').hidden = true;
	$('go').disabled = true;
	try {
		showWork(await ask(path, { ...body, maps: $('folder').value }));
	} catch (err) {
		wrongWork = path === 'work';
		$('work-info').textContent = err.message;
		$('work-info').className = 'note bad';
	}
	changed();
}
$('work-folder').addEventListener('change', () => changeWork('work', { folder: $('work-folder').value }));
$('home').onclick = () => {
	$('folder').value = places.start;
	$('work-folder').value = places.start;
	listMaps();
	changeWork('work', { folder: places.start });
};
$('clear').onclick = () => {
	$('clear-text').textContent = `Delete ${bytes(places.size)} of downloads? Finished maps stay. What is needed again will be loaded again.`;
	$('clear-ask').hidden = false;
	$('clear-no').focus();
};
$('clear-no').onclick = () => { $('clear-ask').hidden = true; };
$('clear-yes').onclick = () => changeWork('clear', {});
tellWork();

// ---- finished maps ----

function fileRow(m) {
	const row = make('li', '', 'file');
	row.append(make('span', m.name), make('small', `${m.size}, ${m.time}`));
	if (m.view) {
		const a = make('a', 'Look at it');
		Object.assign(a, { href: `${base}map/${m.id}/`, target: 'ivaldi-map' }); // one tab for all: browsers allow only a few connections
		row.append(a);
	}
	return row;
}
async function listMaps() {
	let list = [];
	try { list = await ask('maps.json?folder=' + encodeURIComponent($('folder').value)); } catch { /* the check tells about a wrong folder */ }
	$('maps').replaceChildren(...list.map(fileRow));
	$('finished').hidden = !list.length;
}
listMaps();

// ---- making ----

async function begin(replace) {
	$('ask').hidden = true;
	$('go').disabled = true;
	try {
		const a = await ask('make', { ...wish(), replace });
		if (a.exists) {
			$('ask-text').textContent = `${a.exists.join(' and ')} ${a.exists.length > 1 ? 'are' : 'is'} there already.`;
			$('ask').hidden = false;
			$('replace').focus();
		}
	} catch (err) {
		estimateText(err.message, true);
	}
	$('go').disabled = false;
}
form.onsubmit = (ev) => { ev.preventDefault(); if (!$('go').disabled) begin(false); };
$('replace').onclick = () => begin(true);
$('keep').onclick = () => { $('ask').hidden = true; $('name').focus(); };
$('stop').onclick = () => { $('stop').disabled = true; fetch(base + 'stop', { method: 'POST' }); };
$('again').onclick = () => { seen = job.id; show(); changed(); };

let job = null, seen = 0, rows = '';
const steps = [ // title, then the parts of the work with their share of the bar
	{ id: 'base', title: 'Base map', parts: [['base', 'loading', 1]] },
	{ id: 'contours', title: 'Contour lines', parts: [['terrain', 'loading the terrain', 0.4], ['contours', 'drawing', 0.6]] },
	{ id: 'hiking', title: 'Hiking routes', parts: [['osm', 'loading OpenStreetMap data', 0.5], ['hiking', 'searching', 0.5]] },
	{ id: 'joining', title: 'Joining', parts: [['joining', '', 1]] },
	{ id: 'garmin', title: 'Garmin map', parts: [['garmin', 'converting', 1]] },
	{ id: 'meshtastic', title: 'Map for Meshtastic', parts: [['meshtastic', 'drawing', 1]] },
];

function show() {
	const busy = job.running || job.id > seen;
	form.hidden = busy;
	$('work').hidden = !busy;
	$('go').hidden = busy;
	$('estimate').hidden = busy;
	$('stop').hidden = !job.running;
	$('again').hidden = !busy || job.running;
	if (!busy) return;
	$('ask').hidden = true;
	const over = !job.running, good = over && !job.error && !job.stopped;
	$('work-title').textContent = job.running ? `Making ${job.name} …` : good ? `${job.name} is ready` : job.stopped ? 'Stopped' : 'This did not work';
	const s = over ? job.seconds : Math.max(0, Math.round((Date.now() - Date.parse(job.began)) / 1000));
	const time = s < 60 ? `${s} s` : `${Math.floor(s / 60)} min ${s % 60} s`;
	$('work-note').textContent = job.running ? `${time}. You can close this page, the map will be finished.` : good ? `Made in ${time}.` : job.error;
	$('work-note').className = job.error ? 'bad' : 'note';

	const wanted = steps.filter((t) => job[t.id] !== false); // contours, hiking and the formats are told by the job
	const started = (t) => t.parts.some(([n]) => job.steps[n]);
	const key = job.id + '/' + wanted.length;
	if (rows !== key) {
		rows = key;
		$('steps').replaceChildren(...wanted.map((t) => {
			const li = make('li'), head = make('div', '', 'head'), bar = make('progress');
			bar.max = 1;
			bar.setAttribute('aria-label', t.title);
			head.append(make('span', t.title), make('small'));
			li.append(head, bar);
			return li;
		}));
	}
	wanted.forEach((t, i) => {
		const li = $('steps').children[i], note = li.querySelector('small'), bar = li.querySelector('progress');
		const later = wanted.slice(i + 1).some((l) => (l.id === 'joining' || l.id === 'garmin' || l.id === 'meshtastic') && started(l));
		let value = 0, text = '';
		for (const [n, what, share] of t.parts) {
			const p = job.steps[n];
			if (!p) continue;
			const part = p.total > 0 ? Math.min(1, p.done / p.total) : 0;
			value = t.parts.slice(0, t.parts.findIndex((q) => q[0] === n)).reduce((a, q) => a + q[2], 0) + share * part;
			text = what && part < 1 ? `${what}, ${Math.floor(100 * part)} %` : what ? what : `${Math.floor(100 * part)} %`;
		}
		const done = good || later || value >= 1;
		bar.value = done ? 1 : value;
		note.textContent = done ? 'done' : text || (job.running ? 'waiting' : '');
		li.classList.toggle('waiting', !done && !text);
	});
	$('steps').hidden = good;
	$('result').replaceChildren();
	if (good) {
		const ul = make('ul');
		ul.append(...job.files.map(fileRow));
		$('result').append(ul);
		if (job.meshtastic) $('result').append(make('p', 'Copy the folder maps to the memory card. On the device, a long press on the map button shows the list of maps.', 'note'));
		if (setup.screen) {
			const b = make('button', 'Show in the folder');
			b.type = 'button';
			const folder = $('folder').value;
			b.onclick = () => ask('show', { folder }).catch((e) => say(e.message));
			$('result').append(b);
		}
	}
	const log = $('log').querySelector('pre');
	if (log.textContent.length !== job.lines.join('\n').length) log.textContent = job.lines.join('\n');
}
setInterval(() => { if (job?.running) show(); }, 1000);
setInterval(() => { if (job?.running) tellWork(); }, 4000);

const alive = new EventSource(base + 'alive');
alive.onmessage = (ev) => {
	say('');
	const old = job;
	job = JSON.parse(ev.data);
	if (!old && !job.running) seen = job.id; // the page was loaded again
	$('stop').disabled = false;
	if (old?.running && !job.running) listMaps();
	if (old && old.running !== job.running) tellWork();
	show();
};
alive.onerror = () => say('ivaldi has ended. Start it again to go on.');
addEventListener('pagehide', () => navigator.sendBeacon(base + 'bye'));

// ---- regions ----

let regions = [];
const names = new Map();
const parentOf = (f) => names.get(f.properties.parent)?.properties.name ?? '';
function listRegions(list) {
	$('regions').replaceChildren(...list.slice(0, 60).map((f) => {
		const li = make('li'), row = make('label'), r = make('input');
		Object.assign(r, { type: 'radio', name: 'region', value: f.properties.id, checked: f === chosen.region });
		r.onchange = () => { chosen.region = f; showArea(true); };
		row.append(r, make('span', f.properties.name), make('small', parentOf(f)));
		li.append(row);
		return li;
	}));
}
function search() {
	const t = plainText($('search').value.trim());
	if (!t) {
		listRegions(chosen.region ? [chosen.region] : []);
		$('hint').hidden = false;
		return;
	}
	const rank = (f) => {
		const n = plainText(f.properties.name);
		if (n.startsWith(t) || f.properties.id.startsWith(t)) return 0;
		if (n.includes(t) || f.properties.id.includes(t)) return 1;
		return plainText(parentOf(f)).includes(t) ? 2 : 3;
	};
	const found = regions.map((f) => [rank(f), f]).filter(([r]) => r < 3).sort((a, b) => a[0] - b[0] || a[1].properties.name.localeCompare(b[1].properties.name)).map(([, f]) => f);
	listRegions(found);
	$('hint').hidden = found.length > 0;
	if (!found.length) $('hint').textContent = 'No region has this name. Click a place on the map, or use a rectangle.';
}
$('search').oninput = search;
$('search').onkeydown = (ev) => {
	if (ev.key !== 'Enter') return;
	ev.preventDefault();
	$('regions').querySelector('input')?.click();
};

// ---- the map ----

const world = { layers: ['earth', 'landuse', 'water', 'roads', 'boundaries', 'places'], minzoom: 0, maxzoom: setup.planetzoom, bounds: [-180, -85, 180, 85] };
const { style } = styleOf(world, base + 'planet/{z}/{x}/{y}');
const wide = innerWidth > 640;
const room = { left: wide ? 390 : 30, right: 60, top: 40, bottom: 50 };
let map = null;
if (document.createElement('canvas').getContext('webgl2')) {
	map = new maplibregl.Map({
		container: 'map', style, bounds: [-12, 36, 32, 62], fitBoundsOptions: { padding: room }, maxZoom: 17,
		attributionControl: false, dragRotate: false, pitchWithRotate: false, touchPitch: false, renderWorldCopies: false,
	});
	map.touchZoomRotate.disableRotation();
	map.keyboard.disableRotation();
	map.addControl(new maplibregl.NavigationControl({ showCompass: false }), 'top-right');
	map.addControl(new maplibregl.ScaleControl({ maxWidth: 140 }), 'bottom-right');
	map.addControl(new maplibregl.AttributionControl({ compact: false, customAttribution: '© OpenStreetMap contributors, Protomaps' }), 'bottom-right');
	map.on('error', (ev) => console.error(ev.error));
} else {
	say('The map cannot be shown, because WebGL is off in this browser. Regions can be chosen by their names.');
	alive.onopen = null;
}
const nothing = { type: 'FeatureCollection', features: [] };
const boxShape = ([w, s, e, n]) => ({ type: 'Polygon', coordinates: [[[w, s], [e, s], [e, n], [w, n], [w, s]]] });

function boundsOf(f) {
	const b = [180, 90, -180, -90];
	const walk = (c) => {
		if (typeof c[0] === 'number') {
			b[0] = Math.min(b[0], c[0]); b[1] = Math.min(b[1], c[1]); b[2] = Math.max(b[2], c[0]); b[3] = Math.max(b[3], c[1]);
		} else c.forEach(walk);
	};
	walk(f.geometry.coordinates);
	return b;
}

// showArea marks what is chosen, and goes there when move is set.
function showArea(move = false) {
	const box = chosen.box;
	for (const [i, id] of ['west', 'south', 'east', 'north'].entries()) if (document.activeElement !== $(id)) $(id).value = box ? box[i] : '';
	const shape = byRegion() ? chosen.region : box && { type: 'Feature', properties: {}, geometry: boxShape(box) };
	map?.getSource('area')?.setData(shape || nothing);
	corners.forEach((m, i) => {
		if (byRegion() || !box) m.remove();
		else m.setLngLat([box[i & 1 ? 2 : 0], box[i & 2 ? 3 : 1]]).addTo(map);
	});
	if (byRegion()) listRegionsAgain();
	if (move && shape && map) map.fitBounds(byRegion() ? boundsOf(shape) : box, { padding: room, maxZoom: 12, duration: 700 });
	changed();
}
const listRegionsAgain = () => {
	for (const r of $('regions').querySelectorAll('input')) r.checked = r.value === chosen.region?.properties.id;
};

const round = (v) => Math.round(v * 1e4) / 1e4; // about 10 m
function setBox(a, b, move) {
	const w = round(Math.max(-180, Math.min(a[0], b[0]))), e = round(Math.min(180, Math.max(a[0], b[0])));
	const s = round(Math.max(-85, Math.min(a[1], b[1]))), n = round(Math.min(85, Math.max(a[1], b[1])));
	if (e - w < 1e-3 || n - s < 1e-3) return;
	chosen.box = [w, s, e, n];
	showArea(move);
}

const corners = map ? [0, 1, 2, 3].map((i) => {
	const m = new maplibregl.Marker({ element: make('div', '', 'corner'), draggable: true });
	m.on('drag', () => {
		const p = m.getLngLat(), b = chosen.box;
		const other = [b[i & 1 ? 0 : 2], b[i & 2 ? 1 : 3]];
		const next = [Math.min(p.lng, other[0]), Math.min(p.lat, other[1]), Math.max(p.lng, other[0]), Math.max(p.lat, other[1])];
		map.getSource('area').setData({ type: 'Feature', properties: {}, geometry: boxShape(next) });
	});
	m.on('dragend', () => {
		const p = m.getLngLat(), b = chosen.box;
		setBox([p.lng, p.lat], [b[i & 1 ? 0 : 2], b[i & 2 ? 1 : 3]]);
		showArea();
	});
	return m;
}) : [];

let drawing = false;
function setDrawing(on) {
	drawing = on;
	$('draw').setAttribute('aria-pressed', on);
	$('draw').textContent = on ? 'Drag over the map' : 'Draw on the map';
	$('map').classList.toggle('drawing', on);
	if (on) map.dragPan.disable();
	else map.dragPan.enable();
}
$('draw').disabled = $('visible').disabled = !map;
$('draw').onclick = () => setDrawing(!drawing);
$('visible').onclick = () => {
	const c = map.getContainer();
	setBox(map.unproject([room.left, c.clientHeight - room.bottom]).toArray(), map.unproject([c.clientWidth - room.right, room.top]).toArray());
};
addEventListener('keydown', (ev) => { if (ev.key === 'Escape' && drawing) setDrawing(false); });
form.elements.area.forEach((r) => r.addEventListener('change', () => { if (drawing) setDrawing(false); }));
$('edges').addEventListener('change', () => {
	const v = ['west', 'south', 'east', 'north'].map((id) => $(id).value === '' ? NaN : Number($(id).value));
	if (v.some(Number.isNaN)) return;
	if (v[0] >= v[2] || v[1] >= v[3]) { estimateText('West has to be less than east, and south less than north.', true); $('go').disabled = true; return; }
	document.activeElement.blur();
	setBox([v[0], v[1]], [v[2], v[3]], true);
});

if (map) {
	const canvas = map.getCanvasContainer();
	const at = (ev) => {
		const r = canvas.getBoundingClientRect();
		return map.unproject([ev.clientX - r.left, ev.clientY - r.top]).toArray();
	};
	canvas.addEventListener('pointerdown', (ev) => {
		if (!drawing || ev.button) return;
		ev.preventDefault();
		canvas.setPointerCapture(ev.pointerId);
		const from = at(ev);
		const move = (e) => map.getSource('area')?.setData({ type: 'Feature', properties: {}, geometry: boxShape([...from, ...at(e)]) });
		const end = (e) => {
			canvas.removeEventListener('pointermove', move);
			canvas.removeEventListener('pointerup', end);
			canvas.removeEventListener('pointercancel', end);
			if (e.type === 'pointerup') setBox(from, at(e));
			setDrawing(false);
			showArea();
		};
		canvas.addEventListener('pointermove', move);
		canvas.addEventListener('pointerup', end);
		canvas.addEventListener('pointercancel', end);
	});
	map.on('click', (ev) => {
		if (!byRegion() || form.hidden || !regions.length) return;
		const here = new Set(map.queryRenderedFeatures(ev.point, { layers: ['regions'] }).map((f) => f.properties.id));
		const found = regions.filter((f) => here.has(f.properties.id)).sort((a, b) => a.properties.size - b.properties.size);
		if (!found.length) return;
		$('search').value = '';
		chosen.region = found[0];
		listRegions(found);
		$('hint').hidden = true;
		showArea();
	});
}

arrange();
changed();
const ready = map ? map.once('load') : Promise.resolve();
try {
	regions = (await ask('regions.json')).features;
	for (const f of regions) names.set(f.properties.id, f);
	search();
} catch (err) {
	$('hint').textContent = 'The list of regions could not be loaded: ' + err.message;
	$('hint').className = 'note bad';
}
await ready;
if (map) {
	map.addSource('regions', { type: 'geojson', data: { type: 'FeatureCollection', features: regions } });
	map.addLayer({ id: 'regions', type: 'fill', source: 'regions', paint: { 'fill-opacity': 0 } });
	map.addSource('area', { type: 'geojson', data: nothing });
	map.addLayer({ id: 'area', type: 'fill', source: 'area', paint: { 'fill-color': '#0b57b0', 'fill-opacity': 0.12 } });
	map.addLayer({ id: 'area-line', type: 'line', source: 'area', paint: { 'line-color': '#0b57b0', 'line-width': 2.5 } });
	showArea();
}
