<script lang="ts">
  import { get, message } from '../../lib/api'
  import { onUpdate } from '../../lib/app.svelte'

  type Game = { id: number; title: string; year: number; platform: string }
  type List = { games: Game[]; total: number; platforms: { id: string; name: string; count: number }[] }

  let search = $state('')
  let platform = $state('')
  let limit = $state(120)
  let list = $state<List | null>(null)
  let error = $state('')
  let missing = $state<Record<number, boolean>>({})

  const load = () => get<List>(`/api/games/list?${new URLSearchParams({ search, platform, limit: String(limit) })}`)
    .then((l) => { list = l; error = '' }, (e) => (error = message(e)))

  $effect(() => { void load() })
  $effect(() => onUpdate((u) => { if (u.type === 'library.scanned' || u.type === 'games.matched') { missing = {}; void load() } }))

  const platformName = (id: string) => list?.platforms.find((p) => p.id === id)?.name ?? id
</script>

<div class="stack">
  <div class="row spread">
    <h1>Games</h1>
    <div class="row">
      <input type="search" aria-label="Search games" placeholder="Search games" bind:value={search} />
      <select aria-label="Platform" bind:value={platform}>
        <option value="">All platforms</option>
        {#each list?.platforms ?? [] as p (p.id)}<option value={p.id}>{p.name} ({p.count})</option>{/each}
      </select>
    </div>
  </div>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if list}
    {#if !list.total}<p class="muted">{search || platform ? 'No games found.' : 'No games yet. Add a library of kind Games in Settings.'}</p>{/if}
    <div class="grid">
      {#each list.games as g (g.id)}
        <a href="/games/{g.id}">
          <div class="art">
            {#if missing[g.id]}<span aria-hidden="true">{g.title}</span>
            {:else}<img src="/api/items/{g.id}/image/poster" alt="" loading="lazy" onerror={() => (missing[g.id] = true)} />{/if}
          </div>
          <strong>{g.title}</strong>
          <span class="muted">{platformName(g.platform)}{g.year ? ` · ${g.year}` : ''}</span>
        </a>
      {/each}
    </div>
    {#if list.games.length < list.total && limit < 500}<button onclick={() => (limit = 500)}>Show more</button>{/if}
    {#if list.total > 500 && limit === 500}<p class="muted">Showing 500 of {list.total}. Search or choose a platform to see the rest.</p>{/if}
  {/if}
</div>

<style>
  input, select { width: auto; }
  a { display: grid; gap: 2px; min-width: 0; align-content: start; }
  .art { aspect-ratio: 3 / 4; border-radius: var(--radius); overflow: hidden; background: var(--raised); display: grid; place-items: center; margin-bottom: 6px; }
  .art span { padding: 12px; text-align: center; color: var(--muted); overflow-wrap: anywhere; }
  img { width: 100%; height: 100%; object-fit: contain; }
  strong, a > span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  a > span { font-size: 0.875rem; }
</style>
