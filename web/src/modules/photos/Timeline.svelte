<script lang="ts">
  import { get, message } from '../../lib/api'
  import { go, location } from '../../lib/router.svelte'
  import Grid from './Grid.svelte'
  import Tabs from './Tabs.svelte'
  import { country, plural, thumb, type Person, type Photo } from './api'

  const kept = ['person', 'country', 'city', 'tag', 'noPlace', 'favorite', 'type', 'library', 'from', 'to', 'camera', 'missing']
  const url = $derived(new URLSearchParams(location.search))
  const query = $derived(new URLSearchParams([...url].filter(([k, v]) => kept.includes(k) && v)).toString())
  const special = $derived(['person', 'country', 'tag', 'noPlace'].some((k) => url.has(k)))
  let people = $state<Person[]>([])
  let memories = $state<{ year: number; items: Photo[] }[]>([])
  let looking = $state<Photo[] | null>(null)
  let error = $state('')

  $effect(() => { if (url.has('person')) get<Person[]>('/api/photos/people').then((p) => (people = p)).catch((e) => (error = message(e))) })
  const today = new Date()
  const date = [today.getFullYear(), String(today.getMonth() + 1).padStart(2, '0'), String(today.getDate()).padStart(2, '0')].join('-')
  get<typeof memories>(`/api/photos/memories?date=${date}`).then((m) => (memories = m)).catch(() => {}) // only an extra

  const title = $derived.by(() => {
    if (url.has('person')) return people.find((p) => String(p.id) === url.get('person'))?.name || 'Someone without a name'
    if (url.has('country')) return [url.get('city'), country(url.get('country')!)].filter(Boolean).join(', ')
    if (url.has('tag')) return url.get('tag')!.replace(/^./, (c) => c.toUpperCase())
    if (url.has('noPlace')) return 'Photos without a place'
    return 'Photos'
  })
  let cameras = $state<{ name: string; count: number }[]>([])
  get<typeof cameras>('/api/photos/cameras').then((c) => (cameras = c)).catch(() => {}) // only for the filter
  let more = $state(['camera', 'missing', 'from', 'to'].some((k) => new URLSearchParams(location.search).has(k)))
  function set(name: string, value: string) {
    const next = new URLSearchParams(query)
    if (value) next.set(name, value); else next.delete(name)
    go('/photos' + (next.size ? `?${next}` : ''))
  }
</script>

<Tabs />
<div class="stack">
  <div class="row spread">
    <h1>{title}</h1>
    <div class="row">
      {#if special}<a class="button" href="/photos">All photos</a>{/if}
      <select aria-label="Kind" value={url.get('type') ?? ''} onchange={(e) => set('type', e.currentTarget.value)}>
        <option value="">Photos and videos</option><option value="photo">Photos</option><option value="video">Videos</option><option value="live">Live Photos</option><option value="raw">RAW</option>
      </select>
      <button aria-pressed={url.has('favorite')} class={url.has('favorite') ? 'primary' : undefined} onclick={() => set('favorite', url.has('favorite') ? '' : '1')}>Favorites</button>
      <button aria-expanded={more} onclick={() => (more = !more)}>More filters</button>
    </div>
  </div>
  {#if more}
    <div class="row">
      <select aria-label="Missing details" value={url.has('noPlace') ? 'place' : url.get('missing') ?? ''} onchange={(e) => { const v = e.currentTarget.value; const next = new URLSearchParams(query); next.delete('noPlace'); next.delete('missing'); if (v === 'place') next.set('noPlace', '1'); else if (v) next.set('missing', v); go('/photos' + (next.size ? `?${next}` : '')) }}>
        <option value="">With or without details</option><option value="date">Date is a guess</option><option value="place">Without a place</option><option value="album">In none of your albums</option><option value="description">Without a description</option><option value="picture">Cannot be shown</option>
      </select>
      {#if cameras.length}
        <select aria-label="Camera" value={url.get('camera') ?? ''} onchange={(e) => set('camera', e.currentTarget.value)}><option value="">Every camera</option>{#each cameras as c (c.name)}<option value={c.name}>{c.name} ({c.count.toLocaleString()})</option>{/each}</select>
      {/if}
      <label class="date">From<input type="date" value={url.get('from') ?? ''} onchange={(e) => set('from', e.currentTarget.value)} /></label>
      <label class="date">To<input type="date" value={url.get('to') ?? ''} onchange={(e) => set('to', e.currentTarget.value)} /></label>
      {#if query}<a class="button quiet" href="/photos">Clear filters</a>{/if}
    </div>
  {/if}
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if !query && memories.length}
    <section class="stack" aria-label="Memories">
      <h2>On this day</h2>
      <div class="memories">
        {#each memories as m (m.year)}
          <button aria-pressed={looking === m.items} style:background-image="url({thumb(m.items[0])})" onclick={() => (looking = looking === m.items ? null : m.items)}>
            <span>{plural(today.getFullYear() - m.year, 'year')} ago<br /><small>{plural(m.items.length, 'photo')}</small></span>
          </button>
        {/each}
      </div>
      {#if looking}<Grid items={looking} />{/if}
    </section>
  {/if}
  <Grid {query} empty={query ? 'Nothing matches.' : 'No photos yet. An admin can add a photo library in Settings, or you can add your own photos under Backup and sharing.'} />
</div>

<style>
  select { width: auto; }
  .date { display: flex; align-items: center; gap: 8px; }
  .date input { width: auto; }
  .memories { display: flex; gap: 12px; overflow-x: auto; padding: 4px; }
  .memories button { flex: none; align-items: end; justify-content: start; width: 170px; height: 220px; padding: 0; overflow: hidden; border-radius: 14px; background-size: cover; background-position: center; color: #fff; text-align: left; }
  .memories span { width: 100%; padding: 40px 12px 10px; background: linear-gradient(#0000, #000b); font-weight: 700; line-height: 1.3; }
  .memories small { font-weight: 400; }
  .memories [aria-pressed='true'] { outline: 3px solid var(--accent); }
</style>
