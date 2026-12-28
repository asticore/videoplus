<script lang="ts">
  import { message } from '../../lib/api'

  /** Finds a place by name, or by a click on the map. */
  let { choose, busy }: { choose: (lat: number, lon: number) => void; busy: boolean } = $props()
  let term = $state('')
  let towns = $state<{ name: string; country: string; lat: number; lon: number }[]>([])
  let at = $state<{ lat: number; lon: number } | null>(null)
  let error = $state('')
  let move = (_lat: number, _lon: number) => {}

  function show(node: HTMLElement) {
    let stop = () => {}
    let gone = false
    void (async () => {
      try {
        const { openMap, maplibre } = await import('./map')
        const map = await openMap(node)
        stop = () => map.remove()
        if (gone) { stop(); return }
        const pin = new maplibre.Marker({ color: '#ff7a5c' })
        const put = (lat: number, lon: number) => { at = { lat, lon }; pin.setLngLat([lon, lat]).addTo(map) }
        map.on('click', (e) => { const p = e.lngLat.wrap(); put(p.lat, p.lng) })
        move = (lat, lon) => { put(lat, lon); map.jumpTo({ center: [lon, lat], zoom: Math.max(map.getZoom(), 9) }) }
      } catch (e) { error = message(e) }
    })()
    return () => { gone = true; stop() }
  }

  let timer: ReturnType<typeof setTimeout> | undefined
  function find() {
    clearTimeout(timer)
    timer = setTimeout(async () => {
      if (term.trim().length < 2) { towns = []; return }
      try { towns = (await (await import('./map')).findTowns(term.trim())).slice(0, 6) } catch (e) { error = message(e) }
    }, 250)
  }
</script>

<label>Find a town<input type="search" bind:value={term} oninput={find} placeholder="Such as Lisbon" /></label>
{#if towns.length}
  <ul class="list">
    {#each towns as t (t.lat + '/' + t.lon)}<li><span>{t.name}, <span class="muted">{t.country}</span></span><button type="button" onclick={() => { move(t.lat, t.lon); towns = [] }}>Show</button></li>{/each}
  </ul>
{/if}
<div class="map" {@attach show}></div>
<p class="muted">Click the map to put the pin somewhere else.</p>
{#if error}<p class="error" role="alert">{error}</p>{/if}
<button class="primary" disabled={!at || busy} onclick={() => choose(at!.lat, at!.lon)}>Use this place</button>

<style>
  .map { height: 300px; border-radius: var(--radius); overflow: hidden; color: #222; }
</style>
