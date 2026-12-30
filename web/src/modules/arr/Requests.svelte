<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { app, onUpdate } from '../../lib/app.svelte'
  import { when } from '../../lib/format'
  import Poster from './Poster.svelte'
  import RequestLimits from './RequestLimits.svelte'
  import Tabs from './Tabs.svelte'
  import type { Discovered, DiscoverDetail, DiscoverPage, Overview, Profile, RequestHome, TitleRequest } from './types'

  type Form = { reason: string; libraryId: number; profileId: number }

  const isAdmin = $derived(app.user?.role === 'admin')
  const me = $derived(app.user?.id ?? 0)
  const lists: [string, string][] = [['trending', 'Trending'], ['popular', 'Popular'], ['top', 'Top rated'], ['soon', 'Coming soon']]
  const stateText: Record<string, string> = {
    requested: 'Somebody already asked for this', coming: 'Already followed in the library', partly: 'Partly in the library', here: 'In the library',
  }

  let home = $state<RequestHome | null>(null)
  let requests = $state<TitleRequest[]>([])
  let overview = $state<Overview | null>(null)
  let profiles = $state<Profile[]>([])
  let forms = $state<Record<number, Form>>({})
  let error = $state('')
  let said = $state('')
  let busy = $state(false)

  let kind = $state('')
  let list = $state('trending')
  let term = $state(new URLSearchParams(location.search).get('term') ?? '')
  let titles = $state<Discovered[]>([])
  let page = $state(1)
  let pages = $state(1)
  let looking = $state(false)
  let open = $state<DiscoverDetail | null>(null)
  let picked = $state<number[]>([])

  const own = $derived(requests.filter((r) => r.userId === me))
  const waiting = $derived(isAdmin ? requests.filter((r) => r.status === 'pending' && r.userId !== me) : [])
  const answered = $derived(isAdmin ? requests.filter((r) => r.status !== 'pending' && r.userId !== me).slice(0, 20) : [])
  const left = $derived(open && home ? home.left[open.kind] : undefined)
  const canAsk = $derived(Boolean(open && home?.limit.allowed && left !== 0 && open.state !== 'here' && open.state !== 'requested'))
  const askText = $derived(picked.length ? `Request ${picked.length} season${picked.length === 1 ? '' : 's'}` : 'Request')

  const kindName = (id: string) => home?.kinds.find((k) => k.id === id)?.name ?? ''
  const libsOf = (id: string) => overview?.targets.filter((t) => t.kind === id) ?? []
  const profilesOf = (id: string) => profiles.filter((p) => p.kind === id)
  const seasonName = (n: number) => (n === 0 ? 'Specials' : `Season ${n}`)
  const seasonsText = (r: TitleRequest) => (r.seasons.length ? r.seasons.map(seasonName).join(', ') : 'Everything')
  const yearOf = (y: number) => (y ? ` (${y})` : '')
  function statusText(r: TitleRequest): string {
    if (r.status === 'approved') return 'Approved'
    if (r.status === 'declined') return 'Declined'
    return 'Waiting for an answer'
  }
  function limitText(): string {
    if (!home || !open) return ''
    if (!home.limit.allowed) return "You can't ask for titles here. Ask the owner of this server."
    const parts = []
    if (left === 0) parts.push('You have asked for as many as you may in 7 days. Try again later.')
    else if (left !== undefined) parts.push(`You can ask for ${left} more in 7 days.`)
    parts.push(home.limit.auto ? 'It is approved right away.' : 'An admin approves it first.')
    return parts.join(' ')
  }

  async function load() {
    try {
      const [h, all] = await Promise.all([get<RequestHome>('/api/arr/discover/home'), get<TitleRequest[]>('/api/arr/requests')])
      home = h
      requests = all
      if (!kind) kind = h.kinds[0]?.id ?? ''
      if (isAdmin) {
        const [o, p] = await Promise.all([get<Overview>('/api/arr/overview'), get<Profile[]>('/api/arr/profiles')])
        overview = o
        profiles = p
        for (const r of all) if (!forms[r.id]) forms[r.id] = { reason: '', libraryId: 0, profileId: 0 }
      }
    } catch (e) { error = message(e) }
  }
  void load().then(() => { if ((home?.discover || term.trim()) && kind) void discover() })
  $effect(() => onUpdate((u) => { if (u.type === 'arr.requests' || u.type === 'arr.titles') void load() }))

  async function discover(more = false) {
    if (!kind) return
    looking = true
    error = ''
    const q = new URLSearchParams({ kind, page: String(more ? page + 1 : 1) })
    if (term.trim()) q.set('term', term.trim())
    else q.set('list', list)
    try {
      const r = await get<DiscoverPage>(`/api/arr/discover?${q}`)
      titles = more ? [...titles, ...r.titles] : r.titles
      pages = r.pages
      page = more ? page + 1 : 1
    } catch (e) { error = message(e) }
    looking = false
  }
  // Coming soon reads as a calendar: soonest first, under its date.
  const dated = $derived(list === 'soon' && !term.trim())
  const ordered = $derived(dated ? [...titles].sort((a, b) => (a.released || '9999').localeCompare(b.released || '9999')) : titles)
  const day = (d: string) => (d ? new Date(`${d}T12:00:00`).toLocaleDateString(undefined, { day: 'numeric', month: 'long', year: 'numeric' }) : 'No date yet')
  function choose(id: string) {
    list = id
    term = ''
    void discover()
  }
  function search(e: SubmitEvent) {
    e.preventDefault()
    if (term.trim()) void discover()
  }

  async function openTitle(d: Discovered) {
    error = ''
    said = ''
    const pair = d.ids.tmdb ? ['tmdb', d.ids.tmdb] : Object.entries(d.ids)[0]
    if (!pair) {
      error = 'This title has no id to look it up by.'
      return
    }
    const [source, id] = pair
    try {
      open = await get<DiscoverDetail>(`/api/arr/discover/title?kind=${encodeURIComponent(d.kind)}&source=${encodeURIComponent(source)}&id=${encodeURIComponent(id)}`)
      picked = []
      window.scrollTo(0, 0)
    } catch (e) { error = message(e) }
  }
  function toggle(n: number) {
    picked = picked.includes(n) ? picked.filter((x) => x !== n) : [...picked, n].sort((a, b) => a - b)
  }

  async function ask() {
    if (!open) return
    const ref = open
    busy = true
    error = ''
    try {
      const r = await api<TitleRequest>('POST', '/api/arr/requests', { kind: ref.kind, ids: ref.ids, seasons: picked })
      await load()
      await openTitle(ref)
      said = r.status === 'approved' ? 'Approved. It will be downloaded.' : 'Sent. An admin will answer soon.'
    } catch (e) { error = message(e) }
    busy = false
  }

  async function remove(r: TitleRequest, text: string) {
    busy = true
    error = ''
    said = ''
    try {
      await api('DELETE', `/api/arr/requests/${r.id}`)
      said = text
      await load()
    } catch (e) { error = message(e) }
    busy = false
  }

  async function decide(r: TitleRequest, approve: boolean) {
    const f = forms[r.id] ?? { reason: '', libraryId: 0, profileId: 0 }
    if (!approve && !f.reason.trim()) {
      error = 'Add a short reason, so they know why.'
      return
    }
    busy = true
    error = ''
    said = ''
    try {
      await api('POST', `/api/arr/requests/${r.id}/answer`, {
        approve, reason: f.reason.trim(), libraryId: f.libraryId || libsOf(r.kind)[0]?.id || 0, profileId: f.profileId || profilesOf(r.kind)[0]?.id || 0,
      })
      said = approve ? `Approved ${r.info.title}.` : `Declined ${r.info.title}.`
      await load()
    } catch (e) { error = message(e) }
    busy = false
  }

</script>

<Tabs />
<div class="stack">
  <h1>Requests</h1>
  <p class="muted">Ask for a movie or a show. Once it is approved, Video Plus finds it, downloads it and puts it in the library.</p>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if said}<p role="status">{said}</p>{/if}

  {#if home}
    {#if !home.kinds.length}
      <section class="panel"><p class="muted">There are no libraries you can ask for yet.</p></section>
    {:else if open}
      <section class="panel detail">
        <Poster src={open.poster} title={open.title} />
        <div class="stack">
          <div class="row spread">
            <div>
              <h2>{open.title}{yearOf(open.year)}</h2>
              <p class="muted">{[open.by, open.status, open.rating, open.genres?.slice(0, 3).join(', ')].filter(Boolean).join(' · ')}</p>
            </div>
            <button class="quiet" onclick={() => (open = null)}>Back to the list</button>
          </div>
          {#if open.overview}<p class="overview">{open.overview}</p>{/if}
          {#if stateText[open.state]}<p class="muted">{stateText[open.state]}</p>{/if}
          {#if open.state === 'here' && open.itemId}<a class="button" href="/item/{open.itemId}">Open it</a>{/if}

          {#if open.seasons.length}
            <fieldset>
              <legend>Seasons</legend>
              <label class="check"><input type="radio" name="seasons" checked={!picked.length} onchange={() => (picked = [])} />Everything</label>
              {#each open.seasons as s (s.number)}
                <label class="check">
                  <input type="checkbox" checked={picked.includes(s.number)} onchange={() => toggle(s.number)} />
                  {seasonName(s.number)} <span class="muted">· {s.have} of {s.units} on disk{s.coming ? ' · followed' : ''}</span>
                </label>
              {/each}
            </fieldset>
          {/if}

          <p class="muted">{limitText()}</p>
          <div class="row"><button class="primary" disabled={!canAsk || busy} onclick={ask}>{busy ? 'Sending…' : askText}</button></div>
        </div>
      </section>
    {:else}
      <section class="panel stack">
        <h2>Find something</h2>
        <div class="find">
          {#if home.kinds.length > 1}
            <select aria-label="Kind" bind:value={kind} onchange={() => void discover()}>
              {#each home.kinds as k (k.id)}<option value={k.id}>{k.name}</option>{/each}
            </select>
          {/if}
          <form class="search" onsubmit={search}>
            <input type="search" placeholder="Name of a movie or show" aria-label="Name" bind:value={term} />
            <button class="primary" disabled={looking || !term.trim()}>Search</button>
          </form>
        </div>
        {#if home.discover}
          <div class="row">
            {#each lists as [id, label] (id)}
              <button class={{ primary: !term.trim() && list === id }} disabled={looking} onclick={() => choose(id)}>{label}</button>
            {/each}
          </div>
        {/if}
      </section>

      <ul class="results">
        {#each ordered as d (d.kind + JSON.stringify(d.ids))}
          <li>
            <button onclick={() => openTitle(d)}>
              <Poster src={d.poster} title={d.title} />
              <span class="text">
                <strong>{d.title}{yearOf(d.year)}</strong>
                {#if dated}<small>{day(d.released)}</small>{/if}
                {#if !stateText[d.state]}<small class="warn">Not in the library. Open to request it.</small>{/if}
                <small class="muted">{[d.by, d.status, d.genres?.slice(0, 3).join(', ')].filter(Boolean).join(' · ')}</small>
                {#if stateText[d.state]}<small class="have">{stateText[d.state]}</small>{/if}
                <span class="muted clamp">{d.overview}</span>
              </span>
            </button>
          </li>
        {:else}
          <li><p class="muted">{looking ? 'Looking…' : 'Nothing here yet. Try another list, or search by name.'}</p></li>
        {/each}
      </ul>
      {#if page < pages}<div><button class="quiet" disabled={looking} onclick={() => discover(true)}>Show more</button></div>{/if}
    {/if}

    {#if !open}
      <section class="panel stack">
        <h2>Your requests</h2>
        {#if !own.length}<p class="muted">You have not asked for anything yet.</p>{/if}
        <ul class="list">
          {#each own as r (r.id)}
            <li>
              <div class="grow">
                <span class="break"><strong>{r.info.title}{yearOf(r.info.year)}</strong> <small class="muted">{kindName(r.kind)}</small></span>
                <small class={r.status === 'approved' ? 'good' : r.status === 'declined' ? 'warn' : 'muted'}>{statusText(r)}</small>
                {#if r.status === 'declined' && r.answer}<small class="warn">Reason: {r.answer}</small>{/if}
                {#if r.status === 'approved' && r.units}<small class="muted">{r.have} of {r.units} on disk</small>{/if}
                <small class="muted">{seasonsText(r)} · {when(r.createdAt)}</small>
              </div>
              <div class="row">
                {#if r.itemId}<a class="button" href="/item/{r.itemId}">Open</a>{/if}
                {#if r.status === 'pending'}<button class="quiet danger" disabled={busy} onclick={() => remove(r, 'Taken back.')}>Take back</button>{/if}
              </div>
            </li>
          {/each}
        </ul>
      </section>
    {/if}

    {#if isAdmin && !open}
      <section class="panel stack">
        <h2>Waiting for an answer</h2>
        {#if !waiting.length}<p class="muted">Nothing is waiting.</p>{/if}
        <ul class="list">
          {#each waiting as r (r.id)}
            {#if forms[r.id]}
              <li class="stack">
                <div>
                  <strong>{r.info.title}{yearOf(r.info.year)}</strong>
                  <small class="muted">Asked for by {r.user} · {kindName(r.kind)} · {seasonsText(r)} · {when(r.createdAt)}</small>
                </div>
                <div class="pair">
                  {#if libsOf(r.kind).length > 1}
                    <label>Library<select bind:value={forms[r.id].libraryId}>{#each libsOf(r.kind) as t (t.id)}<option value={t.id}>{t.name}</option>{/each}</select></label>
                  {/if}
                  {#if profilesOf(r.kind).length}
                    <label>Quality<select bind:value={forms[r.id].profileId}>{#each profilesOf(r.kind) as p (p.id)}<option value={p.id}>{p.name}</option>{/each}</select></label>
                  {/if}
                </div>
                <label>Reason, shown when declined<input bind:value={forms[r.id].reason} /></label>
                <div class="row">
                  <button class="primary" disabled={busy} onclick={() => decide(r, true)}>Approve</button>
                  <button class="danger" disabled={busy} onclick={() => decide(r, false)}>Decline</button>
                </div>
              </li>
            {/if}
          {/each}
        </ul>

        {#if answered.length}
          <h3>Answered</h3>
          <ul class="list">
            {#each answered as r (r.id)}
              <li>
                <div class="grow">
                  <span class="break">{r.info.title}</span>
                  <small class="muted">{r.user} · {statusText(r)}{r.answer ? ` · ${r.answer}` : ''}</small>
                </div>
                <button class="quiet" disabled={busy} onclick={() => remove(r, 'Forgotten. The title stays.')}>Forget</button>
              </li>
            {/each}
          </ul>
        {/if}
      </section>

      <RequestLimits kinds={overview?.kinds ?? []} />
    {/if}
  {:else if !error}<p class="muted">Loading…</p>{/if}
</div>

<style>
  .detail { display: grid; grid-template-columns: clamp(110px, 20vw, 220px) minmax(0, 1fr); gap: 28px; align-items: start; }
  .overview { max-width: 68ch; }
  .find { display: grid; grid-template-columns: auto minmax(0, 1fr); gap: 12px; }
  .find:not(:has(select)) { grid-template-columns: minmax(0, 1fr); }
  .search { display: grid; grid-template-columns: minmax(0, 1fr) auto; gap: 12px; }
  .pair { display: flex; flex-wrap: wrap; gap: 12px; }
  .results { list-style: none; margin: 0; padding: 0; display: grid; grid-template-columns: repeat(auto-fill, minmax(min(100%, 360px), 1fr)); gap: 12px; }
  .results button { display: grid; grid-template-columns: 84px minmax(0, 1fr); gap: 16px; width: 100%; height: 100%; padding: 12px; text-align: left; white-space: normal; align-items: start; background: var(--panel); border: 1px solid var(--line); }
  .text { display: grid; gap: 4px; }
  .clamp { display: -webkit-box; -webkit-line-clamp: 3; line-clamp: 3; -webkit-box-orient: vertical; overflow: hidden; font-size: 0.9rem; }
  .have { color: var(--good); }
  .grow { flex: 1; min-width: 0; display: grid; gap: 2px; }
  .good { color: var(--good); }
  .warn { color: var(--accent); }
  @media (max-width: 640px) {
    .detail { grid-template-columns: minmax(0, 1fr); gap: 16px; }
    .search { grid-template-columns: minmax(0, 1fr); }
    .find { grid-template-columns: minmax(0, 1fr) !important; }
    li { flex-wrap: wrap; }
  }
</style>
