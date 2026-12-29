// SPDX-License-Identifier: GPL-3.0-or-later
import * as maplibregl from './maplibre/maplibre-gl.mjs';
import { styleOf } from './look.js';

const $ = (id) => document.getElementById(id);
const base = new URL('../', import.meta.url).href;
const say = (text) => { $('message').textContent = text; $('message').hidden = !text; };
const make = (tag, text = '', name = '') => {
	const e = document.createElement(tag);
	e.textContent = text;
	if (name) e.className = name;
	return e;
};
const readable = (s) => String(s).replaceAll('_', ' ');

// ivaldi ends some time after the last page is gone
const alive = new EventSource(base + 'alive');
alive.onopen = () => say('');
alive.onerror = () => say('ivaldi has ended. Start it again to go on.');
addEventListener('pagehide', () => navigator.sendBeacon(base + 'bye'));

async function start() {
	const info = await (await fetch(base + 'map.json')).json();
	const credit = new DOMParser().parseFromString(info.credit, 'text/html').body.textContent; // text only
	if (!document.createElement('canvas').getContext('webgl2')) {
		say('This browser cannot draw the map, because WebGL is off. Turn on graphics acceleration in its settings, or copy the address to another browser, for example Firefox.');
		alive.onopen = null;
		return;
	}
	const { groups, style } = styleOf(info, base + 'tiles/{z}/{x}/{y}');
	document.title = info.name + ' – ivaldi';
	$('name').textContent = info.name;
	const facts = [`${info.file}, ${info.size}`, `Detail: zoom ${info.minzoom} to ${info.maxzoom}`];
	if (info.data) facts.push('OpenStreetMap data: ' + info.data.slice(0, 10));
	$('facts').append(...facts.flatMap((f, i) => (i ? [document.createElement('br'), f] : [f])));
	$('more').textContent = info.generator ? 'Made with ' + info.generator : '';

	const [w, s, e, n] = info.bounds;
	const dx = Math.max(e - w, 0.01), dy = Math.max(n - s, 0.01);
	const wide = innerWidth > 640;
	const whole = { padding: { left: wide ? 300 : 20, right: wide ? 50 : 20, top: wide ? 20 : 70, bottom: 40 } };
	const room = [Math.max(-180, w - 2 * dx), Math.max(-85, s - 2 * dy), Math.min(180, e + 2 * dx), Math.min(85, n + 2 * dy)];
	const map = new maplibregl.Map({
		container: 'map', style, bounds: info.bounds, fitBoundsOptions: whole, maxBounds: dx < 60 ? room : undefined, maxZoom: Math.max(20, info.maxzoom),
		attributionControl: false, dragRotate: false, pitchWithRotate: false, touchPitch: false, renderWorldCopies: false, hash: true,
	});
	map.touchZoomRotate.disableRotation();
	map.keyboard.disableRotation();
	map.addControl(new maplibregl.NavigationControl({ showCompass: false }), 'top-right');
	map.addControl(new maplibregl.ScaleControl({ maxWidth: 140 }), 'bottom-left');
	map.addControl(new maplibregl.AttributionControl({ compact: false, customAttribution: credit.replaceAll('&', '&amp;').replaceAll('<', '&lt;') }), 'bottom-right');
	map.on('error', (ev) => { console.error(ev.error); if (!$('message').textContent) say('A part of the map cannot be shown: ' + ev.error?.message); });
	const showZoom = () => {
		const z = map.getZoom();
		$('zoom').textContent = `Zoom ${z.toFixed(1)}` + (z >= info.maxzoom + 1 ? ', enlarged' : '');
	};
	map.on('zoom', showZoom);
	showZoom();
	$('whole').onclick = () => map.fitBounds(info.bounds, whole);
	$('fold').onclick = () => {
		const open = $('body').hidden;
		$('body').hidden = !open;
		$('fold').textContent = open ? 'Hide' : 'Show';
		$('fold').setAttribute('aria-expanded', open);
	};
	if (!wide) $('fold').click();

	const layersOf = (group) => style.layers.filter((l) => l.metadata?.group === group).map((l) => l.id);
	const boxes = [];
	const apply = (box) => {
		for (const id of layersOf(box.name)) map.setLayoutProperty(id, 'visibility', box.checked ? 'visible' : 'none');
	};
	for (const g of groups) {
		const out = info.without.includes(g.part) || g.part === 'addresses' && info.without.includes('buildings');
		const there = info.layers.includes(g.from) && !out;
		const row = make('label', '', there ? '' : 'missing');
		const box = make('input');
		Object.assign(box, { type: 'checkbox', name: g.id, checked: there, disabled: !there });
		const picture = new DOMParser().parseFromString(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 26 14" fill="none" aria-hidden="true">${g.sample}</svg>`, 'image/svg+xml').documentElement;
		row.append(box, picture, make('span', g.title));
		if (there) boxes.push(box);
		else row.append(make('small', out ? 'left out' : 'not there'));
		box.onchange = () => { apply(box); forget(); };
		$('layers').appendChild(make('li')).append(row);
	}
	const setAll = (on) => { for (const b of boxes) { b.checked = on; apply(b); } forget(); };
	const mark = 'chosen';
	const nothing = { type: 'FeatureCollection', features: [] };
	function forget() {
		$('found').hidden = true;
		map.getSource(mark)?.setData(nothing);
	}
	$('close').onclick = forget;
	addEventListener('keydown', (ev) => { if (ev.key === 'Escape') forget(); });

	await map.once('load');
	$('all').onclick = () => setAll(true);
	$('none').onclick = () => setAll(false);
	boxes.forEach(apply); // switched before the map was ready
	map.addSource(mark, { type: 'geojson', data: nothing });
	map.addLayer({ id: mark + '-line', type: 'line', source: mark, filter: ['match', ['geometry-type'], ['Point', 'MultiPoint'], false, true], paint: { 'line-color': '#00c8e8', 'line-width': 4, 'line-opacity': 0.8 } });
	map.addLayer({ id: mark + '-point', type: 'circle', source: mark, filter: ['match', ['geometry-type'], ['Point', 'MultiPoint'], true, false], paint: { 'circle-radius': 9, 'circle-color': '#00000000', 'circle-stroke-color': '#00c8e8', 'circle-stroke-width': 3 } });

	map.on('click', (ev) => {
		const { x, y } = ev.point, r = 5;
		const all = map.queryRenderedFeatures([[x - r, y - r], [x + r, y + r]]).filter((f) => f.source === 'map');
		// areas count only right below the pointer; drawing one object with two lines does not make it two
		const here = new Set(map.queryRenderedFeatures(ev.point).filter((f) => f.source === 'map').map(keyOf));
		const seen = new Set();
		const found = all.filter((f) => {
			const k = keyOf(f);
			if (seen.has(k) || f.sourceLayer === 'earth' || f.geometry.type.endsWith('Polygon') && !here.has(k)) return false;
			seen.add(k);
			return true;
		});
		show(found);
	});
	const keyOf = (f) => f.sourceLayer + JSON.stringify(Object.entries(f.properties).sort());

	function show(found) {
		$('count').textContent = found.length === 1 ? '1 object' : `${found.length || 'No'} objects`;
		$('objects').replaceChildren(...found.map(describe));
		$('objects').scrollTop = 0;
		$('found').hidden = false;
		choose(found[0]);
	}
	function choose(f) {
		map.getSource(mark).setData(f ? { type: 'Feature', geometry: f.geometry, properties: {} } : nothing);
	}
	function describe(f) {
		const p = f.properties, a = make('article');
		const name = p.name ?? p.ref ?? p.addr_housenumber ?? (p.ele !== undefined ? p.ele + ' m' : undefined);
		const what = [f.sourceLayer, p.kind, p.kind_detail].filter((v, i, all) => v !== undefined && all.indexOf(v) === i).map(readable).join(' › ');
		a.append(make('h3', name ?? what));
		if (name !== undefined) a.append(make('p', what, 'kind'));
		const plain = [], other = [];
		for (const [k, v] of Object.entries(p).sort()) {
			if (k === 'name' || k === 'kind' || k === 'kind_detail') continue;
			(/^(name:|pgf:|sort_|min_zoom|population_rank|wikidata)/.test(k) ? other : plain).push([k, v]);
		}
		const table = (rows) => {
			const t = make('table');
			for (const [k, v] of rows) {
				const r = t.insertRow();
				r.append(make('th', readable(k)), make('td', String(v)));
			}
			return t;
		};
		if (plain.length) a.append(table(plain));
		if (other.length) {
			const d = make('details');
			d.append(make('summary', 'More'), table(other));
			a.append(d);
		}
		a.onpointerenter = () => choose(f);
		return a;
	}
}

start().catch((e) => { console.error(e); say('The map cannot be shown: ' + e.message); });
