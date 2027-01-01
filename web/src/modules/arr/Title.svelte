<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { onUpdate } from '../../lib/app.svelte'
  import { bytes, when } from '../../lib/format'
  import { go, type Params } from '../../lib/router.svelte'
  import Files from './Files.svelte'
  import Pick from './Pick.svelte'
  import Plan from './Plan.svelte'
  import Poster from './Poster.svelte'
  import Releases from './Releases.svelte'
  import Tabs from './Tabs.svelte'
  import TitleSubtitles from './TitleSubtitles.svelte'
  import { code, day, split, words, type HistoryEntry, type Kind, type Overview, type Profile, type RootFolder, type SortPlan, type TitleDetail, type TitleRow, type Unit } from './types'
  import { eventName } from './words'

  let { params }: { params: Params } = $props()
  let t = $state<TitleDetail | null>(null)
  let kind = $state<Kind>()
  let profiles = $state<Profile[]>([])
  let past = $state<HistoryEntry[]>([])
  let error = $state('')
  let said = $state('')
  let busy = $state(false)
  let editing = $state(false)
  let leaving = $state(false)
  let files = $state(false)
  let search = $state<{ units: number[]; name: string; n: number } | null>(null)
  let removing = $state<number | null>(null)
  let tags = $state('')
  let path = $state('')
  let root = $state('')
  let roots = $state<RootFolder[]>([])
  let all = $state<TitleRow[]>([])
  let matching = $state(false)
  let managing = $state(false)
  let plan = $state<SortPlan | null>(null)
  let wide = $state<Record<number, boolean>>({})

  async function load() {
    try {
      const [detail, mine, o, h] = await Promise.all([
        get<TitleDetail>(`/api/arr/titles/${params.id}`), get<Profile[]>('/api/arr/profiles'), get<Overview>('/api/arr/overview'), get<HistoryEntry[]>(`/api/arr/history?title=${params.id}&limit=20`),
      ])
      if (!t) { tags = words(detail.tags); path = detail.path; root = detail.root }
      t = detail
      kind = o.kinds.find((k) => k.id === detail.kind)
      profiles = mine.filter((p) => p.kind === detail.kind)
      past = h
    } catch (e) { error = message(e) }
  }
  $effect(() => { void load() })
  // Its neighbours in the list, by name.
  $effect(() => { if (kind) get<TitleRow[]>(`/api/arr/titles?kind=${kind.id}`).then((l) => (all = l), () => {}) })
  $effect(() => { if (editing && !roots.length) get<RootFolder[]>('/api/arr/roots').then((l) => (roots = l), () => {}) })
  const at = $derived(all.findIndex((x) => x.id === t?.id))
  $effect(() => onUpdate((u) => { if (u.type === 'arr.titles' || u.type === 'arr.queue') void load() }))

  async function run(fn: () => Promise<unknown>, text = '') {
    error = said = ''
    busy = true
    try { await fn(); said = text; await load() } catch (e) { error = message(e) }
    busy = false
  }
  const edit = (body: Record<string, unknown>) => api('PUT', '/api/arr/titles', { ids: [t!.id], ...body })
  const follow = (ids: number[], monitored: boolean) => run(() => api('PUT', '/api/arr/units', { ids, monitored }))
  const auto = (units: number[], asked = false) => run(() => api('POST', `/api/arr/titles/${t!.id}/search`, { units, asked }), 'Searching. What it finds shows up in the queue.')
  const rename = (season?: number) => run(async () => { plan = await get<SortPlan>(`/api/arr/rename/preview?titles=${t!.id}${season === undefined ? '' : `&season=${season}`}`); window.scrollTo({ top: 0, behavior: 'smooth' }) })
  const moveTo = () => run(async () => { plan = await api<SortPlan>('POST', '/api/arr/folders/preview', { ids: [t!.id], root: root === t!.root ? '' : root, path: path === t!.path ? '' : path, rename: false }) })
  const look = (units: number[], name: string) => { search = { units, name, n: Date.now() }; window.scrollTo({ top: 0, behavior: 'smooth' }) }
  async function remove() {
    busy = true
    try { await api('DELETE', `/api/arr/titles/${t!.id}${files ? '?files=1' : ''}`); go('/arr') } catch (e) { error = message(e); busy = false }
  }

  const today = new Date().toISOString().slice(0, 10)
  const seasons = $derived.by(() => {
    const out: { n: number; units: Unit[] }[] = []
    for (const u of t?.unitList ?? []) {
      const s = out.find((x) => x.n === u.season)
      if (s) s.units.push(u)
      else out.push({ n: u.season, units: [u] })
    }
    return out.sort((a, b) => (a.n === 0 ? 1 : b.n === 0 ? -1 : b.n - a.n))
  })
  const size = (l: Unit[]) => [...new Map(l.filter((u) => u.file).map((u) => [u.file!.id, u.file!.size])).values()].reduce((a, b) => a + b, 0)
  const only = $derived(kind?.single ? t?.unitList[0] : undefined)
  const heading = (n: number) => (kind?.unit !== 'episode' ? `${kind?.unit ?? ''}s` : n ? `Season ${n}` : 'Specials')
  const links = $derived.by(() => {
    const [ids, performer] = [t?.ids ?? {}, t?.ids['stash-performer']]
    const l: [string, string][] = []
    if (ids.tmdb) l.push(['TMDB', `https://www.themoviedb.org/${kind?.single ? 'movie' : 'tv'}/${ids.tmdb}`])
    if (ids.imdb) l.push(['IMDb', `https://www.imdb.com/title/${ids.imdb}`])
    if (ids.tvdb && !kind?.single) l.push(['TheTVDB', `https://thetvdb.com/?tab=series&id=${ids.tvdb}`])
    if (ids.tvmaze) l.push(['TVmaze', `https://www.tvmaze.com/shows/${ids.tvmaze}`])
    if (ids.anilist) l.push(['AniList', `https://anilist.co/anime/${ids.anilist}`])
    if (ids.stash || performer) l.push(['StashDB', `https://stashdb.org/${performer ? 'performers' : 'studios'}/${performer ?? ids.stash}`])
    return l
  })
  const about = (f: Unit['file']) => (f ? [f.quality, bytes(f.size), f.parts.length > 1 ? `${f.parts.length} files` : '', f.group, f.formats.length ? `${f.formats.join(', ')} (${f.score})` : ''].filter(Boolean).join(' · ') : '')
</script>

{#snippet file(u: Unit)}
  {#if u.file && removing === u.file.id}
    <div class="row">
      <span>Move the file to the recycle bin?</span>
      <button class="danger" disabled={busy} onclick={() => run(async () => { await api('DELETE', `/api/arr/files/${u.file!.id}`); removing = null }, 'Moved to the recycle bin.')}>Move it</button>
      <button disabled={busy} onclick={() => run(async () => { await api('DELETE', `/api/arr/files/${u.file!.id}?replace=1`); removing = null }, 'Looking for another release. The file stays until there is one.')}>Replace it instead</button>
      <button class="quiet" onclick={() => (removing = null)}>Cancel</button>
    </div>
  {/if}
{/snippet}

<Tabs />
{#if at >= 0 && all.length > 1}
  <nav class="row spread" aria-label="Other titles">
    {#if all[at - 1]}<a class="muted near" href="/arr/title/{all[at - 1].id}">← {all[at - 1].title}</a>{:else}<span></span>{/if}
    {#if all[at + 1]}<a class="muted near" href="/arr/title/{all[at + 1].id}">{all[at + 1].title} →</a>{/if}
  </nav>
{/if}
<div class="stack">
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if said}<p role="status">{said}</p>{/if}
  {#if t && kind}
    <article>
      <Poster src={t.poster} title={t.title} />
      <div class="stack">
        <div>
          <h1>{t.title}{t.year ? ` (${t.year})` : ''}</h1>
          <p class="muted">{[t.by, t.network, t.status, t.rating, t.genres?.slice(0, 3).join(', '), t.size ? bytes(t.size) : ''].filter(Boolean).join(' · ')}</p>
        </div>
        {#if links.length || t.tags.length}<p class="muted">{#each links as [label, href] (label)}<a class="link" {href} target="_blank" rel="noreferrer noopener">{label}</a> {/each}{t.tags.length ? `Tags: ${words(t.tags)}` : ''}</p>{/if}
        {#if t.overview}<p class="overview">{t.overview}</p>{/if}
        <label class="check"><input type="checkbox" checked={t.monitored} disabled={busy} onchange={(e) => { const on = e.currentTarget.checked; void run(() => edit({ monitored: on })) }} />Follow this {kind.one}</label>
        {#if only}
          <p>{#if only.file}On disk: <span class="muted">{about(only.file)}</span>{:else if only.released && only.released <= today}Not on disk yet{:else}Comes out {day(only.released)}{/if}</p>
          {@render file(only)}
        {/if}
        <div class="row">
          <button class="primary" disabled={busy} onclick={() => auto([])}>{only?.file ? 'Look for a better one' : kind.single ? 'Find and download' : 'Find what is missing'}</button>
          {#if kind.single}<button onclick={() => look([], t!.title)}>Choose a release</button>{/if}
          {#if t.itemId}<a class="button" href="/item/{t.itemId}">Open in library</a>{/if}
          {#if only?.file}<button class="quiet danger" onclick={() => (removing = only!.file!.id)}>Delete file</button>{/if}
          {#if t.size}
            <button class="quiet" disabled={busy} onclick={() => rename()}>Rename files</button>
            <button class="quiet" onclick={() => (managing = !managing)} aria-expanded={managing}>Files</button>
          {/if}
          <button class="quiet" onclick={() => (matching = !matching)} aria-expanded={matching}>Wrong match?</button>
          <button class="quiet" disabled={busy} onclick={() => run(() => api('POST', `/api/arr/titles/${t!.id}/refresh`), 'Details are up to date, and its folder was read again.')}>Refresh</button>
          <button class="quiet" onclick={() => (editing = !editing)} aria-expanded={editing}>Change</button>
        </div>
      </div>
    </article>

    {#if matching}
      <section class="panel stack">
        <h2>What is it really?</h2>
        <p class="muted">Pick the right one. The files stay where they are and keep their {kind.unit === 'episode' ? 'season and episode numbers' : 'place'}. Rename them afterwards if you like.</p>
        <Pick kind={kind.id} term={t.title} close={() => (matching = false)} pick={(l) => run(async () => { await api('POST', `/api/arr/titles/${t!.id}/match`, { ids: l.ids }); matching = false }, `This is now ${l.title}.`)} />
      </section>
    {/if}
    {#if plan}
      <section class="panel stack">
        <h2>What would change</h2>
        {#key plan.id}<Plan {plan} done={() => { plan = null; said = 'Started. It runs in the background, and can be undone under Sort.' }} close={() => (plan = null)} />{/key}
      </section>
    {/if}
    {#if managing}<section class="panel stack"><h2>Files</h2><Files units={t.unitList} {kind} changed={load} /></section>{/if}

    {#if editing}
      <section class="panel stack">
        <label>Quality profile<select value={t.profileId} onchange={(e) => { const id = Number(e.currentTarget.value); void run(() => edit({ profileId: id }), 'Saved.') }}>{#each profiles as p (p.id)}<option value={p.id}>{p.name}</option>{/each}</select></label>
        {#if !kind.single}<label class="check"><input type="checkbox" checked={t.monitorNew} onchange={(e) => { const on = e.currentTarget.checked; void run(() => edit({ monitorNew: on }), 'Saved.') }} />Also follow what comes out later</label>{/if}
        {#if kind.unit === 'episode'}
          <label>Numbering<select value={t.series} onchange={(e) => { const s = e.currentTarget.value; void run(() => edit({ series: s }), 'Saved.') }}><option value="standard">Seasons and episodes</option><option value="daily">By date</option><option value="anime">Anime</option></select></label>
          <label class="check"><input type="checkbox" checked={!t.flat} onchange={(e) => { const flat = !e.currentTarget.checked; void run(() => edit({ flat }), 'Saved. Rename the files to move those already there.') }} />Use a folder per season</label>
        {/if}
        {#if kind.id === 'movies'}
          <label>Look for it<select value={t.available} onchange={(e) => { const available = e.currentTarget.value; void run(() => edit({ available }), 'Saved.') }}><option value="">Once it is out at home</option><option value="cinema">Once it is in cinemas</option><option value="announced">At once</option></select></label>
        {/if}
        <form class="stack" onsubmit={(e) => { e.preventDefault(); void run(() => edit({ tags: split(tags) }), 'Saved.') }}>
          <label>Tags, separated by commas<input bind:value={tags} /></label>
          <div><button disabled={busy}>Save tags</button></div>
        </form>
        <form class="stack" onsubmit={(e) => { e.preventDefault(); void moveTo() }}>
          {const places = $derived(roots.filter((r) => r.libraryId === t!.libraryId))}
          {#if places.length > 1}<label>Library folder<select bind:value={root}>{#each places as r (r.root)}<option value={r.root}>{r.root}{r.free >= 0 ? `, ${bytes(r.free)} free` : ''}</option>{/each}</select></label>{/if}
          <label>Folder below {root || t.root}<input bind:value={path} required /></label>
          <div class="row">
            <button disabled={busy || (path === t.path && root === t.root)}>Show what would move</button>
            <button type="button" class="quiet" disabled={busy || path === t.path || root !== t.root} onclick={() => run(() => edit({ path }), 'Saved. No files were moved.')}>The files are there already</button>
          </div>
        </form>
        {#if leaving}
          <div class="stack" role="alert">
            <p>Stop following {t.title}? Its files stay where they are, unless you choose otherwise.</p>
            <label class="check"><input type="checkbox" bind:checked={files} />Also move {t.size ? bytes(t.size) : 'its files'} to the recycle bin</label>
            <div class="row"><button class="danger" disabled={busy} onclick={remove}>Remove from the list</button><button class="quiet" onclick={() => (leaving = false)}>Cancel</button></div>
          </div>
        {:else}<div><button class="quiet danger" onclick={() => (leaving = true)}>Remove from the list</button></div>{/if}
      </section>
    {/if}

    {#if search}{#key search.n}<Releases title={t.id} units={search.units} name={search.name} close={() => (search = null)} />{/key}{/if}

    {#if !kind.single}
      <div class="row spread">
        <label class="row">Follow <select class="fit" disabled={busy} onchange={(e) => { const monitor = e.currentTarget.value; e.currentTarget.value = ''; if (monitor) void run(() => api('POST', '/api/arr/titles/bulk', { ids: [t!.id], do: 'follow', monitor }), 'Changed what is followed.') }}>
          <option value="">Choose…</option><option value="all">everything except specials</option><option value="missing">what is not on disk yet</option><option value="have">only what is on disk</option><option value="future">only what still comes out</option>
          {#if kind.unit === 'episode'}<option value="first">the first season</option><option value="latest">the latest season</option><option value="pilot">only the first episode</option>{/if}<option value="none">nothing</option>
        </select></label>
        {#if seasons.length > 1}{const every = $derived(seasons.every((s, i) => wide[s.n] ?? i === 0))}<button class="quiet" onclick={() => (wide = Object.fromEntries(seasons.map((s) => [s.n, !every])))}>{every ? 'Close all' : 'Open all'}</button>{/if}
      </div>
      {#each seasons as s, i (s.n)}
        {const ids = $derived(s.units.map((u) => u.id))}
        {const followed = $derived(s.units.every((u) => u.monitored))}
        <details class="panel" bind:open={() => wide[s.n] ?? i === 0, (v) => (wide[s.n] = v)}>
          <summary><h2>{heading(s.n)}</h2><span class="muted">{s.units.filter((u) => u.file).length} of {s.units.length} on disk{size(s.units) ? `, ${bytes(size(s.units))}` : ''}</span></summary>
          <div class="row tools">
            <label class="check"><input type="checkbox" checked={followed} disabled={busy} onchange={() => follow(ids, !followed)} />Follow all</label>
            <button disabled={busy} onclick={() => auto(ids)}>Find what is missing</button>
            {#if kind.unit === 'episode'}<button onclick={() => look(ids, `${t!.title}, ${heading(s.n).toLowerCase()}`)}>Choose a release</button>{/if}
            {#if kind.unit === 'episode' && size(s.units)}<button class="quiet" disabled={busy} onclick={() => rename(s.n)}>Rename files</button>{/if}
          </div>
          <ul class="list">
            {#each s.units as u (u.id)}
              {const name = $derived(kind.unit === 'episode' ? `${code(u)} ${u.title}` : u.title)}
              <li>
                <input type="checkbox" checked={u.monitored} disabled={busy} aria-label="Follow {name}" onchange={() => follow([u.id], !u.monitored)} />
                <div class="grow">
                  <span class="break">{name}</span>
                  <small class={u.file ? 'good' : u.monitored && u.released && u.released <= today ? 'warn' : 'muted'}>{u.file ? about(u.file) : u.released && u.released <= today ? `Not on disk, came out ${day(u.released)}` : day(u.released)}</small>
                  {@render file(u)}
                </div>
                <button class="quiet" disabled={busy} aria-label="Find {name}" onclick={() => auto([u.id], true)}>Find</button>
                <button class="quiet" aria-label="Choose a release for {name}" onclick={() => look([u.id], name)}>Choose</button>
                {#if u.file}<button class="quiet danger" aria-label="Delete the file of {name}" onclick={() => (removing = u.file!.id)}>Delete</button>{/if}
              </li>
            {/each}
          </ul>
        </details>
      {/each}
    {/if}

    <TitleSubtitles titleId={t.id} />

    {#if past.length}
      <details class="panel">
        <summary><h2>History</h2></summary>
        <ul class="list">{#each past as h (h.id)}<li><div class="grow"><span>{eventName(h.event)}: {h.title}</span><small class="muted break">{[when(h.at), h.name, h.data.reason].filter(Boolean).join(' · ')}</small></div></li>{/each}</ul>
      </details>
    {/if}
  {:else if !error}<p class="muted">Loading…</p>{/if}
</div>

<style>
  article { display: grid; grid-template-columns: clamp(110px, 20vw, 220px) minmax(0, 1fr); gap: 28px; align-items: start; }
  .overview { max-width: 68ch; }
  summary { display: flex; align-items: center; justify-content: space-between; gap: 12px; cursor: pointer; min-height: 44px; }
  summary h2::first-letter { text-transform: uppercase; }
  .tools { margin: 8px 0; }
  .near { max-width: 45%; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; padding: 4px 0; }
  nav { margin-bottom: 12px; }
  .fit { width: auto; }
  .link { text-decoration: underline; text-underline-offset: 3px; margin-right: 8px; }
  .grow { flex: 1; min-width: 0; display: grid; gap: 2px; }
  .good { color: var(--good); }
  .warn { color: var(--accent); }
  @media (max-width: 560px) { article { gap: 16px; } li { flex-wrap: wrap; } .grow { flex-basis: calc(100% - 40px); } }
</style>
