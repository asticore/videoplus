<script lang="ts">
  import Filters from '../../components/Filters.svelte'
  import Manage from '../../components/Manage.svelte'
  import Pick from '../../components/Pick.svelte'
  import { get, message } from '../../lib/api'
  import { onUpdate } from '../../lib/app.svelte'
  import { Chosen } from '../../lib/chosen.svelte'
  import { go, location } from '../../lib/router.svelte'

  type Game = { id: number; title: string; year: number; platform: string }
  type List = { games: Game[]; total: number; platforms: { id: string; name: string; count: number }[] }

  const query = $derived(new URLSearchParams(location.search))
  let list = $state<List | null>(null)
  let error = $state('')
  let missing = $state<Record<number, boolean>>({})
  let end = $state<HTMLElement>()
  let run = 0
  let busy = false
  const chosen = new Chosen()
  chosen.shown = () => list?.games.map((g) => g.id) ?? []
  $effect(() => { void location.search; return () => chosen.stop() })
  const all = async () => (await get<{ ids: number[] }>(`/api/games/list?${query}&only=ids`)).ids

  async function load(offset: number, limit = 120) {
    const mine = offset ? run : ++run
    busy = true
    try {
      const l = await get<List>(`/api/games/list?${query}&limit=${limit}&offset=${offset}`)
      if (mine !== run) return
      list = offset ? { ...l, games: [...list!.games, ...l.games] } : l
      error = ''
    } catch (e) { if (mine === run) error = message(e) } finally { if (mine === run) busy = false }
  }
  const reload = () => { missing = {}; return load(0, Math.min(500, Math.max(120, list?.games.length ?? 0))) }
  $effect(() => { void query.toString(); void load(0) })
  $effect(() => onUpdate((u) => { if (['library.scanned', 'games.matched', 'metadata.updated'].includes(u.type)) void reload() }))
  $effect(() => {
    if (!end) return
    const see = new IntersectionObserver((e) => { if (e[0].isIntersecting && !busy && list && list.games.length < list.total) void load(list.games.length) }, { rootMargin: '600px' })
    see.observe(end)
    void list?.games.length // look again after each page, in case the end is still in view
    return () => see.disconnect()
  })
  function platform(v: string) {
    const next = new URLSearchParams(location.search)
    v ? next.set('platform', v) : next.delete('platform')
    go('/games' + (next.size ? `?${next}` : ''), true)
  }

  const platformName = (id: string) => list?.platforms.find((p) => p.id === id)?.name ?? id
</script>

<div class="stack">
  <div class="row"><h1>Games</h1>{#if list}<span class="muted" role="status">{list.total.toLocaleString()} {list.total === 1 ? 'game' : 'games'}</span>{/if}</div>
  <Filters kind="games" type="game" order={['title', 'added', 'year', 'released', 'myrating', 'size', 'random']} hint="Search games" quick={['saved', 'unmatched', 'noposter', 'duplicate']}>
    <select aria-label="Platform" value={query.get('platform') ?? ''} onchange={(e) => platform(e.currentTarget.value)}>
      <option value="">All platforms</option>
      {#each list?.platforms ?? [] as p (p.id)}<option value={p.id}>{p.name} ({p.count})</option>{/each}
    </select>
    <button aria-pressed={chosen.on} onclick={() => (chosen.on ? chosen.stop() : (chosen.on = true))}>Choose games</button>
  </Filters>
  <Manage {chosen} kind="games" {all} changed={reload} />
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if list}
    {#if !list.total}<p class="muted">{query.size ? 'No games found.' : 'No games yet. Add a library of kind Games in Settings.'}</p>{/if}
    <div class="grid">
      {#each list.games as g (g.id)}
        <Pick {chosen} id={g.id} name={g.title}><a href="/games/{g.id}">
          <div class="art">
            {#if missing[g.id]}<span aria-hidden="true">{g.title}</span>
            {:else}<img src="/api/items/{g.id}/image/poster" alt="" loading="lazy" onerror={() => (missing[g.id] = true)} />{/if}
          </div>
          <strong>{g.title}</strong>
          <span class="muted">{platformName(g.platform)}{g.year ? ` · ${g.year}` : ''}</span>
        </a></Pick>
      {/each}
    </div>
  {/if}
  <div bind:this={end}></div>
</div>

<style>
  select { width: auto; }
  a { display: grid; gap: 2px; min-width: 0; align-content: start; }
  .art { aspect-ratio: 3 / 4; border-radius: var(--radius); overflow: hidden; background: var(--raised); display: grid; place-items: center; margin-bottom: 6px; }
  .art span { padding: 12px; text-align: center; color: var(--muted); overflow-wrap: anywhere; }
  img { width: 100%; height: 100%; object-fit: contain; }
  strong, a > span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  a > span { font-size: 0.875rem; }
</style>
