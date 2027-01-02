<script lang="ts">
  import Pick from '../../components/Pick.svelte'
  import { api, get, message } from '../../lib/api'
  import { app, onUpdate } from '../../lib/app.svelte'
  import { Chosen } from '../../lib/chosen.svelte'
  import { go, location } from '../../lib/router.svelte'
  import Search from './Search.svelte'
  import SourceSettings from './SourceSettings.svelte'
  import { state as status, thumbnail, type Source, type Video } from './api'

  const adult = $derived(app.user?.role === 'admin' || app.user?.role === 'member')
  const admin = $derived(app.user?.role === 'admin')
  const picked = $derived(new URLSearchParams(location.search).get('source'))
  const downloadsOnly = $derived(new URLSearchParams(location.search).has('downloads'))

  let sources = $state<Source[]>([])
  let videos = $state<Video[]>([])
  let more = $state(false)
  let url = $state('')
  let kids = $state(false)
  let busy = $state(false)
  let error = $state('')
  let editing = $state(false)
  let loaded = $state(false)

  const current = $derived(sources.find((s) => String(s.id) === picked))
  const unseen = $derived(sources.reduce((n, s) => n + s.new, 0))

  let search = $state('')
  let watched = $state('')
  let have = $state('')
  let shorts = $state('')
  let sort = $state('')
  const query = (offset: number) =>
    `/api/youtube/videos?${new URLSearchParams({ offset: String(offset), source: String(Number(picked) || ''), status: have || (downloadsOnly ? 'downloads' : ''), search, watched, shorts, sort })}`
  const chosen = new Chosen()
  chosen.shown = () => videos.map((v) => v.id)
  $effect(() => { void [picked, downloadsOnly]; return () => chosen.stop() })
  const many = (what: object) => run(async () => { await api('POST', '/api/youtube/videos/many', { ids: [...chosen.ids], ...what }); chosen.stop() })

  async function load() {
    try {
      const [s, v] = await Promise.all([get<Source[]>('/api/youtube/sources'), get<Video[]>(query(0))])
      sources = s
      videos = v
      more = v.length === 60
      loaded = true
    } catch (e) { error = message(e) }
  }
  $effect(() => {
    void picked
    void downloadsOnly
    editing = false
  })
  $effect(() => {
    void query(0)
    const wait = setTimeout(load, search ? 250 : 0)
    return () => clearTimeout(wait)
  })
  $effect(() => onUpdate(({ type }) => { if (type.startsWith('youtube.') || type === 'library.scanned') void load() }))

  async function run(fn: () => Promise<unknown>) {
    error = ''
    busy = true
    try { await fn(); await load() } catch (e) { error = message(e) }
    busy = false
  }

  function add(e: SubmitEvent) {
    e.preventDefault()
    void run(async () => {
      const s = await api<Source>('POST', '/api/youtube/sources', { url, kids })
      url = ''
      go(`/youtube?source=${s.id}`)
    })
  }


  async function loadMore() {
    error = ''
    try {
      const next = await get<Video[]>(query(videos.length))
      videos = [...videos, ...next]
      more = next.length === 60
    } catch (e) { error = message(e) }
  }
</script>

<div class="stack">
  <div class="row spread">
    <h1>YouTube</h1>
    {#if adult}
      <div class="row">
        {#if unseen}<button class="quiet" disabled={busy} onclick={() => run(() => api('POST', '/api/youtube/seen'))}>Clear {unseen} new</button>{/if}
        <button disabled={busy} onclick={() => run(() => api('POST', '/api/youtube/refresh'))}>Check now</button>
        {#if admin}<a class="button" href="/youtube/links">Other sites</a>{/if}
      </div>
    {/if}
  </div>

  {#if adult}
    <form class="row" onsubmit={add}>
      <input class="grow" aria-label="Channel, playlist or video address" placeholder="Paste a channel, playlist or video address" bind:value={url} required />
      <label class="check"><input type="checkbox" bind:checked={kids} /> Show to children and guests</label>
      <button class="primary" disabled={busy}>Add</button>
    </form>
  {/if}
  {#if adult}
    {#key new URLSearchParams(location.search).get('search')}<Search start={new URLSearchParams(location.search).get('search') ?? ''} />{/key}
  {/if}
  {#if error}<p class="error" role="alert">{error}</p>{/if}

  {#if sources.length}
    <nav class="chips" aria-label="Channels">
      <a class="button" href="/youtube" aria-current={!picked && !downloadsOnly ? 'page' : undefined}>All</a>
      {#if admin}<a class="button" href="/youtube?downloads" aria-current={downloadsOnly ? 'page' : undefined}>Downloads</a>{/if}
      {#each sources as s (s.id)}
        <a class="button" href="/youtube?source={s.id}" aria-current={picked === String(s.id) ? 'page' : undefined}>
          {s.title}{#if s.new}<span class="badge">{s.new}</span>{/if}
        </a>
      {/each}
    </nav>
  {/if}

  {#if current}
    <div class="row">
      <h2>{current.title}</h2>
      {#if adult}<button class="quiet" onclick={() => (editing = !editing)}>{editing ? 'Close' : admin ? 'Download and sharing rules' : 'Sharing'}</button>{/if}
    </div>
    {#if current.error}<p class="error">{current.error}</p>{/if}
    {#if editing}
      {#key current.id}<SourceSettings source={current} done={() => { editing = false; void load() }} removed={() => go('/youtube')} />{/key}
    {/if}
  {/if}

  {#if sources.length}
    <div class="row filters">
      <input type="search" aria-label="Search these videos" placeholder="Search these videos" bind:value={search} />
      <select aria-label="Watched" bind:value={watched}><option value="">Watched or not</option><option value="no">Not watched</option><option value="yes">Watched</option></select>
      <select aria-label="Downloaded" bind:value={have}><option value="">Downloaded or not</option><option value="done">Downloaded</option><option value="none">Not downloaded</option><option value="failed">Download failed</option></select>
      <select aria-label="Shorts" bind:value={shorts}><option value="">Videos and Shorts</option><option value="no">No Shorts</option><option value="yes">Only Shorts</option></select>
      <select aria-label="Sort by" bind:value={sort}><option value="">Newest first</option><option value="oldest">Oldest first</option><option value="title">Title</option><option value="found">Last found</option></select>
      <button aria-pressed={chosen.on} onclick={() => (chosen.on ? chosen.stop() : (chosen.on = true))}>Choose videos</button>
    </div>
  {/if}
  {#if chosen.on}
    <div class="row panel">
      <strong role="status">{chosen.ids.size} chosen</strong>
      <button class="quiet" onclick={() => videos.forEach((v) => chosen.ids.add(v.id))}>Choose all shown</button>
      {#if chosen.ids.size}
        {#if admin}<button disabled={busy} onclick={() => many({ download: true })}>Download</button>{/if}
        <button disabled={busy} onclick={() => many({ watched: true })}>Watched</button>
        <button disabled={busy} onclick={() => many({ watched: false })}>Not watched</button>
        {#if adult}<button disabled={busy} title="Rules then leave their downloads alone" onclick={() => many({ keep: true })}>Keep</button>{/if}
      {/if}
      <button class="primary" onclick={() => chosen.stop()}>Done</button>
    </div>
  {/if}
  <ul class="videos">
    {#each videos as v (v.id)}
      <li><Pick {chosen} id={v.id} name={v.title}>
        <a href="/youtube/watch/{v.id}">
          <img src={thumbnail(v)} alt="" loading="lazy" referrerpolicy="no-referrer" />
          <span class="title">{v.title}</span>
        </a>
        <span class="muted">
          {#if v.new}<span class="badge">New</span>{/if}
          {v.source} · {new Date(v.published).toLocaleDateString()}{v.watched ? ' · Watched' : ''}{status(v) ? ` · ${status(v)}` : ''}
        </span>
        {#if v.status === 'failed'}<span class="error break">{v.error}</span>{/if}
      </Pick></li>
    {:else}
      {#if loaded}<li class="muted">{search || watched || have || shorts ? 'No videos match.' : sources.length ? 'No videos here yet.' : adult ? 'Add a channel, playlist or video to start.' : 'Nothing has been shared with you yet.'}</li>{/if}
    {/each}
  </ul>
  {#if more}<button onclick={loadMore} disabled={busy}>Show more</button>{/if}
</div>

<style>
  .filters > * { width: auto; }
  .grow { flex: 1 1 260px; width: auto; }
  .chips { display: flex; gap: 8px; overflow-x: auto; padding-bottom: 4px; }
  .chips a[aria-current] { background: var(--accent); color: var(--on-accent); }
  .badge { margin-left: 4px; padding: 0 6px; border-radius: 999px; background: var(--accent); color: var(--on-accent); font-size: 0.75rem; font-weight: 700; }
  [aria-current] .badge { background: var(--on-accent); color: var(--accent); }
  .videos { list-style: none; margin: 0; padding: 0; display: grid; grid-template-columns: repeat(auto-fill, minmax(240px, 1fr)); gap: 24px 16px; }
  .videos li { display: grid; gap: 4px; align-content: start; font-size: 0.9rem; }
  .videos a { display: grid; gap: 6px; }
  img { width: 100%; aspect-ratio: 16 / 9; object-fit: cover; border-radius: var(--radius); background: var(--raised); }
  .title { font-size: 1rem; font-weight: 600; line-height: 1.3; }
</style>
