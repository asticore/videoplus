<script lang="ts">
  import { get, message } from '../../lib/api'
  import Tabs from './Tabs.svelte'
  import { country, plural, thumb, type Place } from './api'

  let places = $state<Place[] | null>(null)
  let error = $state('')
  get<Place[]>('/api/photos/places').then((p) => (places = p)).catch((e) => (error = message(e)))
  const lands = $derived.by(() => {
    const all = new Map<string, { code: string; count: number; towns: Place[] }>()
    for (const p of places ?? []) {
      const l = all.get(p.country) ?? { code: p.country, count: 0, towns: [] }
      l.count += p.count
      l.towns.push(p)
      all.set(p.country, l)
    }
    return [...all.values()].sort((a, b) => b.count - a.count)
  })
</script>

<Tabs />
<div class="stack">
  <h1>Places</h1>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if places && !places.length}<p class="muted">No photo has a place yet. Choose photos in the timeline to add one.</p>{/if}
  {#each lands as l (l.code)}
    <section class="stack">
      <h2><a href="/photos?country={l.code}">{country(l.code)}</a> <span class="muted">{plural(l.count, 'photo')}</span></h2>
      <div class="towns">
        {#each l.towns as t (t.city)}
          <a href="/photos?country={l.code}{t.city ? `&city=${encodeURIComponent(t.city)}` : ''}"><img src={thumb({ id: t.cover })} alt="" loading="lazy" /><strong class="break">{t.city || 'Somewhere else'}</strong><span class="muted">{plural(t.count, 'photo')}</span></a>
        {/each}
      </div>
    </section>
  {/each}
</div>

<style>
  h2 a:hover { text-decoration: underline; }
  h2 .muted { font-weight: 400; font-size: 0.9rem; }
  .towns { display: grid; grid-template-columns: repeat(auto-fill, minmax(150px, 1fr)); gap: 16px; }
  .towns a { display: grid; gap: 2px; align-content: start; }
  img { width: 100%; aspect-ratio: 4 / 3; object-fit: cover; border-radius: var(--radius); background: var(--raised); margin-bottom: 4px; }
</style>
