<script lang="ts">
  import ItemGrid from '../components/ItemGrid.svelte'
  import { get, type Filters } from '../lib/api'
  import { app, onUpdate } from '../lib/app.svelte'
  import { go, location, type Params } from '../lib/router.svelte'

  let { params }: { params: Params } = $props()
  const lib = $derived(app.libraries.find((l) => l.id === Number(params.id)))
  let filters = $state<Filters>({ genres: [], years: [], ratings: [] })
  let total = $state(-1)

  const load = () => get<Filters>(`/api/items/filters?library=${params.id}`).then((f) => (filters = f), () => {})
  void load()
  $effect(() => onUpdate((u) => { if (u.type === 'library.scanned') void load() }))

  // The choices live in the address, so Back, reload and bookmarks keep them.
  const chosen = $derived(new URLSearchParams(location.search))
  const value = (name: string) => chosen.get(name) ?? ''
  function set(changes: Record<string, string>) {
    const next = new URLSearchParams(window.location.search)
    for (const [k, v] of Object.entries(changes)) v ? next.set(k, v) : next.delete(k)
    go(location.path + (next.size ? `?${next}` : ''), true)
  }
  const decades = $derived([...new Set(filters.years.map((y) => Math.floor(Number(y.value) / 10) * 10))])
  const narrowed = $derived(['title', 'genre', 'decade', 'year', 'watched', 'rating', 'quality', 'codec', 'hdr', 'missing'].some((n) => chosen.has(n)))
  // Newest first is the usual way for dates, A to Z for the rest.
  const usual = $derived(['added', 'year', 'size'].includes(value('sort')) ? 'desc' : 'asc')
  const order = $derived(value('order') || usual)

  let timer = 0
  const search = (text: string) => { clearTimeout(timer); timer = window.setTimeout(() => set({ title: text.trim() }), 250) }
  $effect(() => () => clearTimeout(timer))
</script>

<div class="stack">
  <div class="row">
    <h1>{lib?.name ?? 'Library'}</h1>
    {#if total >= 0}<span class="muted" role="status">{total.toLocaleString()} {total === 1 ? 'title' : 'titles'}</span>{/if}
  </div>
  <div class="bar" role="group" aria-label="Filter and sort">
    <input type="search" aria-label="Search this library" placeholder="Search this library" value={value('title')} oninput={(e) => search(e.currentTarget.value)} />
    <select aria-label="Genre" value={value('genre')} onchange={(e) => set({ genre: e.currentTarget.value })}>
      <option value="">All genres</option>{#each filters.genres as g (g.value)}<option value={g.value}>{g.value} ({g.count})</option>{/each}
    </select>
    <select aria-label="Decade" value={value('decade')} onchange={(e) => set({ decade: e.currentTarget.value, year: '' })}>
      <option value="">Any decade</option>{#each decades as d (d)}<option value={String(d)}>{d}s</option>{/each}
    </select>
    <select aria-label="Year" value={value('year')} onchange={(e) => set({ year: e.currentTarget.value, decade: '' })}>
      <option value="">Any year</option>{#each filters.years as y (y.value)}<option value={y.value}>{y.value}</option>{/each}
    </select>
    <select aria-label="Watched" value={value('watched')} onchange={(e) => set({ watched: e.currentTarget.value })}>
      <option value="">Watched or not</option><option value="no">Unwatched</option><option value="yes">Watched</option>
    </select>
    {#if filters.ratings.length}
      <select aria-label="Content rating" value={value('rating')} onchange={(e) => set({ rating: e.currentTarget.value })}>
        <option value="">Any rating</option>{#each filters.ratings as r (r.value)}<option value={r.value}>{r.value}</option>{/each}
      </select>
    {/if}
    <select aria-label="Picture quality" value={value('quality')} onchange={(e) => set({ quality: e.currentTarget.value })}>
      <option value="">Any quality</option><option value="4k">4K</option><option value="1080">1080p</option><option value="720">720p</option><option value="sd">Below 720p</option>
    </select>
    <select aria-label="Video format" value={value('codec')} onchange={(e) => set({ codec: e.currentTarget.value })}>
      <option value="">Any format</option><option value="h264">H.264</option><option value="hevc">HEVC</option><option value="av1">AV1</option><option value="other">Older formats</option>
    </select>
    <select aria-label="HDR" value={value('hdr')} onchange={(e) => set({ hdr: e.currentTarget.value })}>
      <option value="">HDR or not</option><option value="yes">HDR only</option>
    </select>
    <select aria-label="Missing details" value={value('missing')} onchange={(e) => set({ missing: e.currentTarget.value })}>
      <option value="">Complete or not</option><option value="match">Not matched online</option><option value="poster">No poster</option><option value="overview">No description</option>
    </select>
    <select aria-label="Sort by" value={value('sort') || 'title'} onchange={(e) => set({ sort: e.currentTarget.value === 'title' ? '' : e.currentTarget.value, order: '' })}>
      <option value="title">Sort: Title</option><option value="added">Sort: Date added</option><option value="year">Sort: Year</option><option value="rating">Sort: Content rating</option><option value="size">Sort: File size</option>
    </select>
    <button aria-label={order === 'asc' ? 'Ascending. Reverse the order' : 'Descending. Reverse the order'} onclick={() => set({ order: order === 'asc' ? (usual === 'desc' ? '' : 'desc') : usual === 'asc' ? '' : 'asc' })}>{order === 'asc' ? '↑' : '↓'}</button>
    {#if narrowed}<button class="quiet" onclick={() => set({ title: '', genre: '', decade: '', year: '', watched: '', rating: '', quality: '', codec: '', hdr: '', missing: '' })}>Clear filters</button>{/if}
  </div>
  <ItemGrid query="library={params.id}&{chosen}" empty={narrowed ? 'No titles match these filters.' : 'Nothing here yet.'} bind:total />
</div>

<style>
  .bar { display: flex; flex-wrap: wrap; gap: 8px; }
  .bar select { width: auto; }
  .bar input { width: 220px; }
  @media (max-width: 640px) { .bar input { width: 100%; } .bar select { flex: 1 1 140px; } }
</style>
