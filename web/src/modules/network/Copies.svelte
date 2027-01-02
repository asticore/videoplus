<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { app } from '../../lib/app.svelte'
  import { bytes, when } from '../../lib/format'

  type Title = { id: number; type: string; title: string; full: string; year: number; number: number | null; overview: string; folder: boolean; files: number; size: number; here: boolean }
  type Copy = { id: number; server: string; title: string; library: string; person: string; status: string; size: number; done: number; error: string; retryAt: number }
  type View = { allowed: boolean; auto: boolean; servers: { id: string; name: string }[]; copies: Copy[] }

  const admin = $derived(app.user?.role === 'admin')
  let view = $state<View | null>(null)
  type Source = { serverId: string; route: string[]; name: string; through?: string }
  let beyond = $state<Source[]>([]) // servers behind the linked ones
  let picked = $state(0)
  const sources = $derived<Source[]>([...(view?.servers ?? []).map((s) => ({ serverId: s.id, route: [], name: s.name })), ...beyond])
  const source = $derived(sources[picked])
  let search = $state('')
  let titles = $state<Title[]>([])
  let total = $state(0)
  let open = $state<Title[]>([]) // the show and season being looked into
  let note = $state('')
  let error = $state('')
  let busy = $state(false)
  let latest = 0
  let started = false

  async function load() {
    view = await get<View>('/api/network/copies')
    if (!started && view.servers.length) {
      started = true
      // Asking further servers can be slow, so nothing waits for it.
      get<Source[]>('/api/network/reach').then((v) => (beyond = v), () => {})
      await browse()
    }
  }
  async function run(fn: () => Promise<unknown>, after = '') {
    error = note = ''
    busy = true
    try { await fn(); note = after } catch (e) { error = message(e) } finally { busy = false }
  }
  void run(load)

  async function browse(more = false) {
    const mine = ++latest
    if (!more) { titles = []; total = 0 }
    const { serverId, route } = source
    const q = new URLSearchParams({ search, route: route.join(','), parent: String(open.at(-1)?.id ?? 0), offset: String(titles.length) })
    const page = await get<{ titles: Title[]; total: number }>(`/api/network/links/${serverId}/titles?${q}`)
    if (mine !== latest) return // another search was faster
    titles = more ? [...titles, ...page.titles] : page.titles
    total = page.total
  }
  const look = (path: Title[]) => { open = path; void run(() => browse()) }

  const copy = (t: Title) => run(async () => {
    await api('POST', '/api/network/copies', { serverId: source.serverId, route: source.route, itemId: t.id })
    await load()
  }, admin || view?.auto ? `${t.full} is on its way.` : `An admin of this server has to allow ${t.full}.`)
  const act = (method: 'POST' | 'DELETE', path: string) => run(async () => { await api(method, `/api/network/copies/${path}`); await load() })

  // Only asks while something is moving.
  const active = $derived(!!view?.copies.some((c) => c.status === 'queued' || c.status === 'copying'))
  $effect(() => {
    if (!active) return
    const t = setInterval(() => get<View>('/api/network/copies').then((v) => (view = v), () => {}), 3000)
    return () => clearInterval(t)
  })

  const stage = (c: Copy) => ({
    asked: 'Waiting for an admin',
    queued: c.error ? `${c.error} Tries again ${when(c.retryAt)}.` : 'Waiting for its turn',
    copying: `Copying, ${bytes(c.done)} of ${bytes(c.size)}`,
    ready: `In ${c.library}`,
    failed: c.error,
  })[c.status] ?? c.status
</script>

<div class="stack page">
  <h1>Copies from linked servers</h1>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if note}<p class="good" role="status">{note}</p>{/if}

  {#if view && !view.allowed}
    <p class="muted">Your account cannot copy from other servers. Ask the owner of this server.</p>
  {:else if view && !view.servers.length}
    <p class="muted">No server is linked yet.{#if admin} <a href="/settings/network">Link one</a>, and its owner chooses what you may copy.{/if}</p>
  {:else if view}
    {#if view.copies.length}
      <section class="panel stack">
        <h2>{admin ? 'Asked for and copied' : 'Your copies'}</h2>
        <ul class="list">
          {#each view.copies as c (c.id)}
            <li>
              <div class="grow">
                <strong>{c.title}</strong><br />
                <small class="muted">{c.server}{admin && c.person ? ` · for ${c.person}` : ''} · {stage(c)}</small>
                {#if c.status === 'copying'}<progress max={c.size || 1} value={c.done} aria-label="Copied"></progress>{/if}
              </div>
              <div class="row">
                {#if admin && c.status === 'asked'}<button class="primary" disabled={busy} onclick={() => act('POST', `${c.id}/start`)}>Allow</button>{/if}
                {#if admin && (c.status === 'failed' || (c.status === 'queued' && c.error))}<button disabled={busy} onclick={() => act('POST', `${c.id}/start`)}>Try now</button>{/if}
                <button class="quiet" disabled={busy} onclick={() => act('DELETE', String(c.id))}>{c.status === 'ready' || c.status === 'failed' ? 'Clear' : admin && c.status === 'asked' ? 'Refuse' : 'Cancel'}</button>
              </div>
            </li>
          {/each}
        </ul>
      </section>
    {/if}

    <section class="panel stack">
      <h2>Find a title</h2>
      <p class="muted">{admin || view.auto ? 'A copy is saved on this server, so everyone who can see the library can watch it.' : 'You ask for a copy, and an admin of this server allows it.'}</p>
      <form class="row" onsubmit={(e) => { e.preventDefault(); look([]) }}>
        {#if sources.length > 1}
          <select aria-label="Server" bind:value={picked} onchange={() => look([])}>{#each sources as s, i (i)}<option value={i}>{s.name}{s.through ? `, through ${s.through}` : ''}</option>{/each}</select>
        {/if}
        <input class="grow" type="search" aria-label="Search" placeholder="Search {source?.name ?? ''}" bind:value={search} />
        <button disabled={busy}>Search</button>
      </form>
      {#if open.length}
        <div class="row">
          <button class="quiet" onclick={() => look(open.slice(0, -1))}>Back</button>
          <strong>{open.at(-1)?.full}</strong>
        </div>
      {/if}
      {#if !titles.length && !busy && !error}<p class="muted">Nothing found.</p>{/if}
      <ul class="list">
        {#each titles as t (t.id)}
          <li>
            <div class="grow">
              <strong>{t.type === 'episode' && t.number ? `${t.number}. ` : ''}{t.title}</strong>{#if t.year}{' '}<span class="muted">{t.year}</span>{/if}<br />
              <small class="muted">{t.files > 1 ? `${t.files} files, ` : ''}{bytes(t.size)}{t.here ? ' · A title with this name is here already' : ''}</small>
            </div>
            <div class="row">
              {#if t.folder}<button class="quiet" disabled={busy} onclick={() => look([...open, t])}>Open</button>{/if}
              <button disabled={busy} onclick={() => copy(t)}>{admin || view.auto ? 'Copy here' : 'Ask for a copy'}</button>
            </div>
          </li>
        {/each}
      </ul>
      {#if titles.length < total}<div><button disabled={busy} onclick={() => run(() => browse(true))}>Show more</button></div>{/if}
    </section>

    {#if admin}
      <section class="panel">
        <label class="check"><input type="checkbox" checked={view.auto} disabled={busy}
          onchange={(e) => { const auto = e.currentTarget.checked; void run(async () => { await api('PUT', '/api/network/copies/settings', { auto }); await load() }) }} />
          Members may copy without asking. It counts toward their download limit, and over it they ask you.</label>
      </section>
    {/if}
  {/if}
</div>

<style>
  .page { max-width: 820px; }
  .grow { flex: 1; min-width: 0; }
  select { width: auto; }
  progress { display: block; width: 100%; margin-top: 6px; }
</style>
