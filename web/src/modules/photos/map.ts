import * as maplibre from 'maplibre-gl'
import type { GeoJSONSource, LayerSpecification, StyleSpecification } from 'maplibre-gl'
import 'maplibre-gl/dist/maplibre-gl.css'
import workerUrl from 'maplibre-gl/dist/maplibre-gl-worker.mjs?worker&url'
import worldUrl from 'world-atlas/countries-50m.json?url'
import type { FeatureCollection } from 'geojson'
import { get } from '../../lib/api'
import type { MapSource } from './api'

maplibre.setWorkerUrl(workerUrl)

type Topology = {
  transform: { scale: [number, number]; translate: [number, number] }
  arcs: [number, number][][]
  objects: { countries: { geometries: { type: 'Polygon' | 'MultiPolygon'; arcs: any }[] } }
}

/** The world map that comes with the app. Neighbours share their borders in the file, so they are put together here. */
async function world(): Promise<FeatureCollection> {
  const t: Topology = await (await fetch(worldUrl)).json()
  const arcs = t.arcs.map((arc) => {
    let x = 0, y = 0
    return arc.map(([dx, dy]) => [(x += dx) * t.transform.scale[0] + t.transform.translate[0], (y += dy) * t.transform.scale[1] + t.transform.translate[1]])
  })
  const ring = (list: number[]) => {
    const line = list.flatMap((n, i) => {
      const part = n < 0 ? arcs[~n].slice().reverse() : arcs[n]
      return i ? part.slice(1) : part
    }).map(([x, y]) => [x, y])
    // The file joins land across the date line, where a flat map would draw it right through the world.
    for (let i = 1; i < line.length; i++) line[i][0] += Math.round((line[i - 1][0] - line[i][0]) / 360) * 360
    const last = line[line.length - 1]
    if (Math.abs(last[0] - line[0][0]) > 180) line.push([last[0], -90], [line[0][0], -90], line[0].slice()) // Antarctica goes all the way around
    return line
  }
  const shape = (list: number[][]) => {
    const [outer, ...holes] = list.map(ring)
    const west = Math.min(...outer.map((p) => p[0]))
    return [outer, ...holes.map((h) => {
      const turn = h[0][0] < west ? 360 : h[0][0] >= west + 360 ? -360 : 0
      return h.map(([x, y]) => [x + turn, y])
    })]
  }
  return {
    type: 'FeatureCollection',
    features: t.objects.countries.geometries.filter((g) => g.arcs).map((g) => ({
      type: 'Feature', properties: {},
      geometry: g.type === 'Polygon' ? { type: 'Polygon', coordinates: shape(g.arcs) } : { type: 'MultiPolygon', coordinates: g.arcs.map(shape) },
    })),
  }
}

const palette = (dark: boolean) => dark
  ? { sea: '#17212b', land: '#2b2a2e', green: '#263029', line: '#4a464e', road: '#46434a', text: '#e8e3e6', halo: '#1c1a1d', building: '#343238' }
  : { sea: '#c3dcec', land: '#f6f2ee', green: '#dcebd5', line: '#b9afaa', road: '#ffffff', text: '#332c2f', halo: '#ffffff', building: '#e6ded9' }

const font = ['system-ui', 'sans-serif']

function style(source: MapSource, dark: boolean): StyleSpecification {
  const c = palette(dark)
  const tiles = [`${location.origin}/api/photos/map/tiles/{z}/{x}/{y}`]
  const background: LayerSpecification = { id: 'sea', type: 'background', paint: { 'background-color': c.sea } }
  if (source.kind === 'builtin') {
    return {
      version: 8,
      sources: {
        world: { type: 'geojson', data: { type: 'FeatureCollection', features: [] }, attribution: 'Natural Earth · GeoNames' },
        towns: { type: 'geojson', data: { type: 'FeatureCollection', features: [] } },
      },
      layers: [
        background,
        { id: 'land', type: 'fill', source: 'world', paint: { 'fill-color': c.land } },
        { id: 'borders', type: 'line', source: 'world', paint: { 'line-color': c.line, 'line-width': 0.8 } },
        { id: 'dots', type: 'circle', source: 'towns', paint: { 'circle-radius': 2.5, 'circle-color': c.text, 'circle-opacity': 0.6 } },
        {
          id: 'towns', type: 'symbol', source: 'towns',
          layout: { 'text-field': ['get', 'name'], 'text-font': font, 'text-size': 12, 'text-anchor': 'top', 'text-offset': [0, 0.4], 'symbol-sort-key': ['-', 0, ['get', 'people']] },
          paint: { 'text-color': c.text, 'text-halo-color': c.halo, 'text-halo-width': 1.5 },
        },
      ],
    }
  }
  const attribution = source.credit
  if (source.kind === 'custom' && !source.url.endsWith('.pbf') && !/\.(pbf|mvt)(\?|$)/.test(source.url)) {
    return { version: 8, sources: { map: { type: 'raster', tiles, tileSize: 256, attribution } }, layers: [background, { id: 'map', type: 'raster', source: 'map' }] }
  }
  const road = (id: string, classes: string[], minzoom: number, width: number): LayerSpecification => ({
    id, type: 'line', source: 'map', 'source-layer': 'transportation', minzoom, filter: ['in', ['get', 'class'], ['literal', classes]],
    layout: { 'line-cap': 'round', 'line-join': 'round' },
    paint: { 'line-color': c.road, 'line-width': ['interpolate', ['exponential', 1.5], ['zoom'], minzoom, 0.6, 18, width] },
  })
  const text = (id: string, layer: string, size: number, extra: object): LayerSpecification => ({
    id, type: 'symbol', source: 'map', 'source-layer': layer,
    layout: { 'text-field': ['coalesce', ['get', 'name:latin'], ['get', 'name']], 'text-font': font, 'text-size': size },
    paint: { 'text-color': c.text, 'text-halo-color': c.halo, 'text-halo-width': 1.5 }, ...extra,
  }) as LayerSpecification
  const place = (...classes: string[]) => ({ filter: ['in', ['get', 'class'], ['literal', classes]] })
  return {
    version: 8,
    sources: { map: { type: 'vector', tiles, maxzoom: 14, attribution } },
    layers: [
      { id: 'land', type: 'background', paint: { 'background-color': c.land } },
      { id: 'green', type: 'fill', source: 'map', 'source-layer': 'landcover', filter: ['in', ['get', 'class'], ['literal', ['wood', 'grass']]], paint: { 'fill-color': c.green, 'fill-opacity': 0.7 } },
      { id: 'park', type: 'fill', source: 'map', 'source-layer': 'park', paint: { 'fill-color': c.green, 'fill-opacity': 0.7 } },
      { id: 'water', type: 'fill', source: 'map', 'source-layer': 'water', paint: { 'fill-color': c.sea } },
      { id: 'rivers', type: 'line', source: 'map', 'source-layer': 'waterway', minzoom: 8, paint: { 'line-color': c.sea, 'line-width': 1.2 } },
      { id: 'buildings', type: 'fill', source: 'map', 'source-layer': 'building', minzoom: 14, paint: { 'fill-color': c.building } },
      road('small', ['minor', 'service', 'path', 'track'], 13, 10),
      road('medium', ['secondary', 'tertiary'], 10, 16),
      road('large', ['motorway', 'trunk', 'primary'], 6, 20),
      { id: 'borders', type: 'line', source: 'map', 'source-layer': 'boundary', filter: ['<=', ['get', 'admin_level'], 4], paint: { 'line-color': c.line, 'line-width': ['case', ['<=', ['get', 'admin_level'], 2], 1.2, 0.5] } },
      text('streets', 'transportation_name', 11, { minzoom: 14, layout: { 'text-field': ['coalesce', ['get', 'name:latin'], ['get', 'name']], 'text-font': font, 'text-size': 11, 'symbol-placement': 'line' } }),
      text('villages', 'place', 11, { minzoom: 10, ...place('village', 'suburb', 'neighbourhood') }),
      text('towns', 'place', 12, { minzoom: 7, ...place('town') }),
      text('cities', 'place', 14, { minzoom: 3, ...place('city') }),
      text('countries', 'place', 13, { maxzoom: 7, ...place('country') }),
    ],
  }
}

type Town = { name: string; country: string; lat: number; lon: number; people: number }
export const findTowns = (text: string) => get<Town[]>(`/api/photos/map/towns?text=${encodeURIComponent(text)}`)

export const bounds = (map: maplibre.Map) => {
  const b = map.getBounds()
  // A view as wide as the world has no west or east side.
  if (b.getEast() - b.getWest() >= 360) return `south=${b.getSouth()}&north=${b.getNorth()}&west=-180&east=180`
  const turn = (lon: number) => ((((lon + 180) % 360) + 360) % 360) - 180
  return `south=${b.getSouth()}&north=${b.getNorth()}&west=${turn(b.getWest())}&east=${turn(b.getEast())}`
}

/** Shows a map in node. The browser only talks to this server, whatever the source is. */
export async function openMap(node: HTMLElement): Promise<maplibre.Map> {
  const source = await get<MapSource>('/api/photos/map/source')
  const chosen = document.documentElement.dataset.theme
  const dark = chosen ? chosen === 'dark' : matchMedia('(prefers-color-scheme: dark)').matches || !matchMedia('(prefers-color-scheme: light)').matches
  const map = new maplibre.Map({ container: node, style: style(source, dark), center: [10, 25], zoom: 1.2, maxZoom: source.kind === 'builtin' ? 12 : 18, attributionControl: { compact: true }, dragRotate: false, pitchWithRotate: false })
  map.touchZoomRotate.disableRotation()
  map.addControl(new maplibre.NavigationControl({ showCompass: false }), 'top-right')
  if (source.kind === 'builtin') {
    const towns = async () => {
      const list = await get<Town[]>(`/api/photos/map/towns?${bounds(map)}`).catch(() => null)
      if (!list || !map.getSource('towns')) return
      ;(map.getSource('towns') as GeoJSONSource).setData({
        type: 'FeatureCollection',
        features: list.map((t) => ({ type: 'Feature', properties: { name: t.name, people: t.people }, geometry: { type: 'Point', coordinates: [t.lon, t.lat] } })),
      })
    }
    map.on('load', async () => {
      ;(map.getSource('world') as GeoJSONSource).setData(await world())
      void towns()
    })
    map.on('moveend', towns)
  }
  return map
}

export { maplibre }
