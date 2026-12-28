<script lang="ts">
  import type { Map as Shown, Marker } from 'maplibre-gl'
  import { get, message } from '../../lib/api'
  import Grid from './Grid.svelte'
  import Tabs from './Tabs.svelte'
  import { plural, thumb, type Person, type Spot } from './api'

  let from = $state('')
  let to = $state('')
  let person = $state('')
  let people = $state<Person[]>([])
  let missing = $state(0)
  let error = $state('')
  let place = $state<Spot | null>(null)
  let map: Shown | undefined
  let markers: Marker[] = []
  let refresh = $state(async () => {})

  const filter = $derived([from && `from=${from}`, to && `to=${to}`, person && `person=${person}`].filter(Boolean).join('&'))
  // A little room at the edges, because the server rounds nothing but floats do.
  const query = $derived(place && `${filter}&south=${place.south - 1e-6}&north=${place.north + 1e-6}&west=${place.west - 1e-6}&east=${place.east + 1e-6}`)
  get<Person[]>('/api/photos/people').then((p) => (people = p.filter((x) => x.name))).catch(() => {})

  function show(node: HTMLElement) {
    let gone = false
    void (async () => {
      try {
        const lib = await import('./map')
        const m = await lib.openMap(node)
        if (gone) { m.remove(); return }
        map = m
        let turn = 0
        refresh = async () => {
          const mine = ++turn
          try {
            const res = await get<{ spots: Spot[]; noPlace: number }>(`/api/photos/map?${filter}&zoom=${Math.floor(m.getZoom())}&${lib.bounds(m)}`)
            if (mine !== turn || gone) return
            missing = res.noPlace
            for (const old of markers) old.remove()
            markers = res.spots.map((s) => {
              const b = document.createElement('button')
              b.className = 'photo-spot'
              b.setAttribute('aria-label', `${plural(s.count, 'photo')} here`)
              b.style.backgroundImage = `url("${thumb({ id: s.cover, version: s.version })}")`
              if (s.count > 1) b.append(Object.assign(document.createElement('span'), { textContent: s.count.toLocaleString() }))
              b.onclick = (e) => { e.stopPropagation(); place = s }
              return new lib.maplibre.Marker({ element: b }).setLngLat([s.lon, s.lat]).addTo(m)
            })
          } catch (e) { error = message(e) }
        }
        m.on('moveend', () => refresh())
        void refresh()
      } catch (e) { error = message(e) }
    })()
    return () => { gone = true; map?.remove() }
  }
  $effect(() => { void filter; void refresh() })

  const zoom = () => {
    if (!place || !map) return
    const far = place.north - place.south > 1e-4 || place.east - place.west > 1e-4
    if (far) map.fitBounds([[place.west, place.south], [place.east, place.north]], { padding: 80, maxZoom: map.getMaxZoom() })
    else map.easeTo({ center: [place.lon, place.lat], zoom: Math.min(map.getZoom() + 3, map.getMaxZoom()) })
  }
</script>

<Tabs />
<div class="stack">
  <h1>Map</h1>
  <div class="row">
    <label>From<input type="date" bind:value={from} /></label>
    <label>To<input type="date" bind:value={to} /></label>
    {#if people.length}<label>Person<select bind:value={person}><option value="">Everyone</option>{#each people as p (p.id)}<option value={String(p.id)}>{p.name}</option>{/each}</select></label>{/if}
    {#if filter}<button class="quiet" onclick={() => { from = to = person = '' }}>Show all</button>{/if}
  </div>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  <div class="map" {@attach show}></div>
  {#if missing}<p class="muted">{plural(missing, 'photo has', 'photos have')} no place. <a href="/photos?noPlace=1">Show them</a> to add one.</p>{/if}
  {#if place && query}
    <div class="row spread"><h2>{plural(place.count, 'photo')} here</h2><div class="row"><button onclick={zoom}>Zoom in</button><button class="quiet" onclick={() => (place = null)}>Close</button></div></div>
    <Grid {query} />
  {/if}
</div>

<style>
  .map { height: min(68dvh, 720px); border-radius: 14px; overflow: hidden; color: #222; }
  .row label { flex: 0 1 180px; }
  .row { align-items: end; }
  p a { text-decoration: underline; }
  :global(.photo-spot) { min-height: 0; width: 60px; height: 60px; padding: 0; border: 3px solid #fff; border-radius: 12px; background: #888 center / cover; box-shadow: 0 2px 8px #0007; }
  :global(.photo-spot span) { position: absolute; top: -11px; right: -11px; min-width: 24px; padding: 0 6px; border-radius: 999px; background: var(--accent); color: var(--on-accent); font-size: 0.8rem; font-weight: 700; line-height: 24px; }
</style>
