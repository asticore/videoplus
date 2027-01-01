<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import Poster from './Poster.svelte'
  import Tabs from './Tabs.svelte'
  import type { Collection, CollectionPart, Profile, Title } from './types'

  let all = $state<Collection[] | null>(null)
  let profiles = $state<Profile[]>([])
  let parts = $state<Record<string, CollectionPart[]>>({})
  let open = $state('')
  let term = $state('')
  let sort = $state('name')
  let profile = $state(0)
  let search = $state(true)
  let busy = $state(false)
  let error = $state('')
  let said = $state('')

  const load = () => get<Collection[]>('/api/arr/collections').then((l) => (all = l), (e) => (error = message(e)))
  void load()
  get<Profile[]>('/api/arr/profiles').then((l) => { profiles = l.filter((p) => p.kind === 'movies'); profile = profiles[0]?.id ?? 0 }, () => {})
  const list = $derived((all ?? []).filter((c) => c.name.toLowerCase().includes(term.toLowerCase())).sort((a, b) => (sort === 'most' ? b.titles.length - a.titles.length : a.name.localeCompare(b.name))))

  async function run(fn: () => Promise<unknown>, text = '') {
    busy = true
    error = said = ''
    try { await fn(); said = text } catch (e) { error = message(e) }
    busy = false
  }
  const read = async (id: string) => { parts[id] = await get<CollectionPart[]>(`/api/arr/collections/${id}`) }
  function toggle(id: string) {
    open = open === id ? '' : id
    if (open && !parts[id]) void run(() => read(id))
  }
  const add = (c: Collection, l: CollectionPart[]) => run(async () => {
    for (const p of l) await api<Title>('POST', '/api/arr/titles', { kind: 'movies', ids: p.ids, libraryId: 0, root: '', profileId: profile, monitor: 'all', series: '', tags: [], search })
    await Promise.all([read(c.id), load()])
  }, `Following ${l.length} more.`)
  // A list of the collection adds what comes out later.
  const watch = (c: Collection) => run(async () => {
    if (c.listId) await api('DELETE', `/api/arr/lists/${c.listId}`)
    else await api('POST', '/api/arr/lists', { name: c.name, enabled: true, source: 'tmdb', address: `collection/${c.id}`, key: '', csv: '', kind: 'movies', libraryId: 0, profileId: profile, monitor: 'all', search, tags: [] })
    await load()
  }, c.listId ? 'New movies of it are no longer added.' : 'New movies of it are added by themselves. It is also under Settings, Import lists.')
</script>

<Tabs />
<div class="stack">
  <div><h1>Collections</h1><p class="muted">Movie series you have at least one part of, and the parts that are missing.</p></div>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if said}<p role="status">{said}</p>{/if}
  {#if all?.length}
    <div class="filters">
      <input type="search" placeholder="Filter by name" aria-label="Filter by name" bind:value={term} />
      <select aria-label="Sort by" bind:value={sort}><option value="name">Name</option><option value="most">Most followed first</option></select>
      <label class="line">Add with <select bind:value={profile}>{#each profiles as p (p.id)}<option value={p.id}>{p.name}</option>{/each}</select></label>
      <label class="check"><input type="checkbox" bind:checked={search} />Look for added movies right away</label>
    </div>
    {#each list as c (c.id)}
      {const missing = $derived((parts[c.id] ?? []).filter((p) => !p.titleId))}
      <section class="panel">
        <button class="head quiet" aria-expanded={open === c.id} onclick={() => toggle(c.id)}><h2>{c.name}</h2><span class="muted">{c.titles.length} followed, {c.have} on disk{parts[c.id] ? `, ${missing.length} not followed` : ''}</span></button>
        {#if open === c.id}
          <div class="row">
            {#if missing.length}<button class="primary" disabled={busy} onclick={() => add(c, missing)}>Follow the {missing.length} that {missing.length === 1 ? 'is' : 'are'} missing</button>{/if}
            <label class="check"><input type="checkbox" checked={!!c.listId} disabled={busy} onchange={() => watch(c)} />Add new movies of it by themselves</label>
          </div>
          <div class="grid">
            {#each parts[c.id] ?? [] as p (p.ids.tmdb)}
              {#if p.titleId}<a class="card" href="/arr/title/{p.titleId}"><Poster src={p.poster} title={p.title} /><strong>{p.title}</strong><small class={p.have ? 'good' : 'warn'}>{p.have ? 'On disk' : 'Followed'}{p.year ? ` · ${p.year}` : ''}</small></a>
              {:else}<div class="card out"><Poster src={p.poster} title={p.title} /><strong>{p.title}</strong><small class="muted">{p.year || 'No date yet'}</small><button disabled={busy} aria-label="Follow {p.title}" onclick={() => add(c, [p])}>Follow</button></div>{/if}
            {:else}{#if busy}<p class="muted">Loading…</p>{/if}{/each}
          </div>
        {/if}
      </section>
    {/each}
  {:else if all}<p class="muted">No movie you follow is part of a collection.</p>
  {:else if !error}<p class="muted">Loading…</p>{/if}
</div>

<style>
  .filters { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 200px), 1fr)); gap: 12px; align-items: center; }
  .line { display: flex; align-items: center; gap: 8px; white-space: nowrap; }
  .head { display: flex; justify-content: space-between; gap: 12px; width: 100%; padding: 0; text-align: left; white-space: normal; }
  .card { display: grid; gap: 4px; align-content: start; min-width: 0; }
  .out :global(img) { opacity: 0.5; }
  .row { margin: 12px 0; }
  .good { color: var(--good); }
  .warn { color: var(--accent); }
</style>
