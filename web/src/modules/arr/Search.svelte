<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { bytes } from '../../lib/format'
  import { go } from '../../lib/router.svelte'
  import Tabs from './Tabs.svelte'
  import { ago, places, type Hit, type Hits, type Indexer, type Overview } from './types'

  const params = new URLSearchParams(window.location.search)
  let o = $state<Overview | null>(null)
  let sources = $state<Indexer[]>([])
  let term = $state(params.get('q') ?? '')
  let kind = $state(params.get('kind') ?? '')
  let source = $state(0)
  let hits = $state<Hits | null>(null)
  let searching = $state(false)
  let error = $state('')
  let sort = $state('seeders')
  let protocol = $state('')
  let quality = $state('')
  let text = $state('')
  let free = $state(false)
  let fits = $state(false)
  let size = $state(0)
  let open = $state('')
  let to = $state('')
  let paused = $state(false)
  let follow = $state(true)
  let sent = $state<Record<string, string>>({})
  let limit = $state(100)

  const all = $derived(places(o?.targets ?? []))
  void Promise.all([get<Overview>('/api/arr/overview'), get<Indexer[]>('/api/arr/indexers')]).then(([a, b]) => { o = a; sources = b.filter((x) => x.enabled); if (term) void search() }, (e) => (error = message(e)))

  async function search(e?: SubmitEvent) {
    e?.preventDefault()
    searching = true
    error = ''
    hits = null
    open = quality = text = ''
    limit = 100
    go(`/arr/search?${new URLSearchParams({ ...(term && { q: term }), ...(kind && { kind }) })}`, true)
    try { hits = await api<Hits>('POST', '/api/arr/find', { term, kind, sources: source ? [source] : [] }) } catch (e) { error = message(e) }
    searching = false
  }
  const orders: Record<string, (a: Hit, b: Hit) => number> = {
    seeders: (a, b) => (b.seeders ?? b.grabs) - (a.seeders ?? a.grabs), newest: (a, b) => b.published - a.published, large: (a, b) => b.size - a.size,
    small: (a, b) => a.size - b.size, name: (a, b) => a.title.localeCompare(b.title), best: (a, b) => Number(!!b.titleId && !b.problems.length) - Number(!!a.titleId && !a.problems.length) || b.score - a.score || (b.seeders ?? 0) - (a.seeders ?? 0),
  }
  const found = $derived(hits?.releases ?? [])
  const qualities = $derived([...new Set(found.map((h) => h.quality).filter(Boolean))].sort())
  const shown = $derived(found.filter((h) => (!protocol || h.protocol === protocol) && (!quality || h.quality === quality) && (!free || h.freeleech) && (!fits || (h.titleId && !h.problems.length)) && (!size || h.size <= size * 1e9) && (!text || h.title.toLowerCase().includes(text.toLowerCase()))).sort(orders[sort]))

  function choose(h: Hit) {
    open = open === h.key ? '' : h.key
    follow = h.titleId > 0
    to = (all.find((p) => p.kind === h.kind) ?? all.find((p) => p.kind === kind) ?? all.at(-1)!).id
  }
  async function take(h: Hit) {
    const p = all.find((p) => p.id === to)!
    sent[h.key] = 'Sending…'
    open = error = ''
    try {
      await api('POST', '/api/arr/find/grab', { key: h.key, follow, kind: p.kind, library: p.library, root: p.root, paused })
      sent[h.key] = 'In the queue'
    } catch (e) { delete sent[h.key]; error = `${h.title}: ${message(e)}` }
  }
</script>

<Tabs />
<div class="stack">
  <h1>Search your sources</h1>
  <form class="panel row" onsubmit={search}>
    <input class="term" type="search" aria-label="What to look for" placeholder="Name of anything. Leave it empty to see what is new" bind:value={term} />
    <select class="fit" aria-label="Kind" bind:value={kind}><option value="">Everything</option>{#each o?.kinds ?? [] as k (k.id)}<option value={k.id}>{k.name}</option>{/each}</select>
    {#if sources.length > 1}<select class="fit" aria-label="Source" bind:value={source}><option value={0}>All sources</option>{#each sources as s (s.id)}<option value={s.id}>{s.name}</option>{/each}</select>{/if}
    <button class="primary" disabled={searching}>{searching ? 'Searching…' : 'Search'}</button>
  </form>
  {#if error}<p class="error break" role="alert">{error}</p>{/if}
  {#if o && !sources.length}<p class="muted">There are no sources to search yet. <a class="link" href="/settings/arr">Add one</a></p>{/if}
  {#if searching}<p class="muted" role="status">Asking your sources…</p>{/if}
  {#if hits}
    {#each hits.problems as p (p.indexer)}<p class="error">{p.indexer}: {p.error}</p>{/each}
    {#if found.length}
      <div class="row">
        <select class="fit" aria-label="Order" bind:value={sort}><option value="seeders">Most shared first</option><option value="best">Best for what you follow first</option><option value="newest">Newest first</option><option value="large">Largest first</option><option value="small">Smallest first</option><option value="name">By name</option></select>
        {#if new Set(found.map((h) => h.protocol)).size > 1}<select class="fit" aria-label="Type" bind:value={protocol}><option value="">Torrents and Usenet</option><option value="torrent">Torrents</option><option value="usenet">Usenet</option></select>{/if}
        {#if qualities.length > 1}<select class="fit" aria-label="Quality" bind:value={quality}><option value="">Every quality</option>{#each qualities as q (q)}<option value={q}>{q}</option>{/each}</select>{/if}
        <select class="fit" aria-label="Size" bind:value={size}><option value={0}>Every size</option>{#each [1, 2, 5, 10, 25, 50] as n (n)}<option value={n}>Up to {n} GB</option>{/each}</select>
        <input class="narrow" type="search" aria-label="Only names with" placeholder="Only names with" bind:value={text} />
        {#if found.some((h) => h.freeleech)}<label class="check"><input type="checkbox" bind:checked={free} />Freeleech only</label>{/if}
        {#if found.some((h) => h.titleId)}<label class="check"><input type="checkbox" bind:checked={fits} />Only what fits your quality profiles</label>{/if}
      </div>
    {/if}
    <p class="muted" role="status">{shown.length === found.length ? `${found.length} found` : `${shown.length} of ${found.length}`}</p>
    {#if shown.length}
      <div class="panel"><ul class="list">
        {#each shown.slice(0, limit) as h (h.key)}
          <li>
            <div class="grow">
              <span class="break">{#if h.infoUrl}<a class="link" href={h.infoUrl} target="_blank" rel="noreferrer noopener">{h.title}</a>{:else}{h.title}{/if}</span>
              <small class="muted">{[o?.kinds.find((k) => k.id === h.kind)?.name, h.quality, h.size ? bytes(h.size) : '', h.published ? ago(h.published) : '', h.indexer, h.protocol === 'usenet' ? 'Usenet' : h.seeders === null ? 'Torrent' : `${h.seeders} seeders`, h.grabs ? `${h.grabs} downloads` : '', h.freeleech ? 'freeleech' : ''].filter(Boolean).join(' · ')}</small>
              {#if h.titleId}<small class="good">For <a class="link" href="/arr/title/{h.titleId}">{h.label}</a>{h.problems.length ? '' : ', and it fits your quality profile'}</small>{/if}
              {#each h.problems as p (p)}<small class="warn">{p}</small>{/each}
            </div>
            {#if sent[h.key]}<span class="muted" role="status">{sent[h.key]}</span>
            {:else}<button aria-expanded={open === h.key} onclick={() => choose(h)}>Download</button>{/if}
            {#if open === h.key}
              <div class="where stack">
                {#if h.titleId}<label class="check"><input type="checkbox" bind:checked={follow} />It is {h.label}. Rename and sort it like your other downloads</label>{/if}
                {#if !h.titleId || !follow}
                  <label>Where should it go?<select bind:value={to}>{#each all as p (p.id)}<option value={p.id}>{p.name}</option>{/each}</select></label>
                  <label class="check"><input type="checkbox" bind:checked={paused} />Add it paused</label>
                {/if}
                <div class="row"><button class="primary" onclick={() => take(h)}>Download it</button><button class="quiet" onclick={() => (open = '')}>Cancel</button></div>
              </div>
            {/if}
          </li>
        {/each}
      </ul></div>
      {#if shown.length > limit}<div><button onclick={() => (limit += 100)}>Show more</button></div>{/if}
    {/if}
  {/if}
</div>

<style>
  .term { flex: 1 1 260px; width: auto; }
  .narrow { flex: 0 1 200px; width: auto; }
  .fit { width: auto; }
  .list > li { flex-wrap: wrap; }
  .grow { flex: 1 1 300px; min-width: 0; display: grid; gap: 2px; }
  .where { flex-basis: 100%; border-left: 2px solid var(--line); padding-left: 16px; }
  .good { color: var(--good); }
  .warn { color: var(--accent); }
  .link { text-decoration: underline; text-underline-offset: 3px; }
</style>
