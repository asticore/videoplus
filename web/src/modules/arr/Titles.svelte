<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { app, onUpdate } from '../../lib/app.svelte'
  import { bytes } from '../../lib/format'
  import { go, location } from '../../lib/router.svelte'
  import Bulk from './Bulk.svelte'
  import { fields as makeFields, meets, order, presets, shown as text, type Field } from './filters'
  import Poster from './Poster.svelte'
  import Problems from './Problems.svelte'
  import Rules from './Rules.svelte'
  import Tabs from './Tabs.svelte'
  import type { Filter, Loose, Overview, Profile, RootFolder, TitleRow } from './types'

  let overview = $state<Overview | null>(null)
  let titles = $state<TitleRow[]>([])
  let profiles = $state<Profile[]>([])
  let filters = $state<Filter[]>([])
  let roots = $state<RootFolder[]>([])
  let loose = $state<Loose[] | null>(null)
  let term = $state('')
  let choosing = $state(false)
  let chosen = $state<number[]>([])
  let error = $state('')
  let said = $state('')
  let editing = $state<Filter | null>(null)
  let busy = $state(false)

  // How the list looks is kept in this browser.
  type Look = { view: string; sort: string; down: boolean; kind: string; show: string; columns: string[] | null }
  const key = 'arr.list'
  let look = $state<Look>({ view: 'posters', sort: 'title', down: false, kind: '', show: 'all', columns: null })
  try { Object.assign(look, JSON.parse(localStorage.getItem(key) ?? '{}')) } catch { /* start over */ }
  const asked = new URLSearchParams(location.search).get('show')
  if (asked) look.show = asked
  $effect(() => { localStorage.setItem(key, JSON.stringify(look)) })

  async function load() {
    try {
      ;[overview, titles, profiles, filters] = await Promise.all([get<Overview>('/api/arr/overview'), get<TitleRow[]>('/api/arr/titles'), get<Profile[]>('/api/arr/profiles'), get<Filter[]>('/api/arr/filters')])
      chosen = chosen.filter((id) => titles.some((t) => t.id === id))
    } catch (e) { error = message(e) }
  }
  // Only admins follow titles. Everyone else goes to their requests.
  const admin = $derived(app.user?.role === 'admin')
  $effect(() => {
    if (!app.user) return
    if (!admin) return go('/arr/requests', true)
    void load()
    get<Loose[]>('/api/arr/loose').then((l) => (loose = l), () => {})
    get<RootFolder[]>('/api/arr/roots').then((l) => (roots = l), () => {})
  })
  // Many updates can come at once, such as from a bulk change.
  let soon: ReturnType<typeof setTimeout> | undefined
  $effect(() => onUpdate((u) => { if (admin && u.type === 'arr.titles') { clearTimeout(soon); soon = setTimeout(load, 300) } }))

  const fields = $derived(makeFields((id) => profiles.find((p) => p.id === id)?.name ?? '', (id) => overview?.kinds.find((k) => k.id === id)?.name ?? id))
  const used = $derived(overview?.kinds.filter((k) => titles.some((t) => t.kind === k.id)) ?? [])
  const kind = $derived(used.some((k) => k.id === look.kind) ? look.kind : '')
  const here = $derived(used.find((k) => k.id === kind))
  const fits = (f: Field) => !f.kinds || !here || (f.kinds === 'single') === here.single
  const columns = $derived(fields.filter((f) => f.id !== 'title' && fits(f) && (look.columns ? look.columns.includes(f.id) : f.first)))
  const saved = $derived(filters.find((f) => `f${f.id}` === look.show))
  const shown = $derived.by(() => {
    const test = presets.find((p) => p[0] === look.show)?.[2]
    const t = term.trim().toLowerCase()
    return order(titles.filter((x) => (!kind || x.kind === kind) && (!t || [x.title, x.original, x.path].some((n) => n?.toLowerCase().includes(t)))
      && (editing ? meets(editing, x, fields) : saved ? meets(saved, x, fields) : test ? test(x) : true)), fields.find((f) => f.id === look.sort), look.down)
  })
  // A long list is drawn in parts.
  let most = $state(300)
  $effect(() => { void [look.show, look.kind, look.sort, term]; most = 300 })
  const totals = $derived({
    followed: shown.filter((t) => t.monitored).length, files: shown.reduce((n, t) => n + t.files, 0), missing: shown.reduce((n, t) => n + (t.monitored ? t.units - t.have : 0), 0), size: shown.reduce((n, t) => n + t.size, 0),
  })
  const picked = $derived(titles.filter((t) => chosen.includes(t.id)))
  const unmatched = $derived(loose?.filter((l) => !l.matched).length ?? 0)

  function sortBy(id: string) {
    if (look.sort === id) look.down = !look.down
    else { look.sort = id; look.down = !!fields.find((f) => f.id === id)?.down }
  }
  function choose(id: string) {
    if (id === 'nomatch') return go('/arr/library?show=nomatch')
    if (id === 'new') { editing = { id: 0, name: '', any: false, rules: [{ field: 'missing', is: 'more', value: '0' }] }; return }
    look.show = id
  }
  async function run(fn: () => Promise<unknown>, done = '') {
    busy = true
    error = said = ''
    try { await fn(); said = done } catch (e) { error = message(e) }
    busy = false
  }
  const saveFilter = (e: SubmitEvent) => {
    e.preventDefault()
    void run(async () => {
      const f = await api<Filter>(editing!.id ? 'PUT' : 'POST', `/api/arr/filters${editing!.id ? `/${editing!.id}` : ''}`, editing)
      await load()
      look.show = `f${f.id}`
      editing = null
    })
  }
  const dropFilter = () => run(async () => { await api('DELETE', `/api/arr/filters/${editing!.id}`); look.show = 'all'; editing = null; await load() })
  const ids = () => shown.map((t) => t.id)
  const bulk = (what: string, done: string) => run(() => api('POST', '/api/arr/titles/bulk', { ids: ids(), do: what }), done)
  const values = (f: Field) => [...new Set(titles.flatMap((t) => { const v = f.get(t); return Array.isArray(v) ? v : typeof v === 'string' && f.type === 'text' ? [v] : [] }))].filter(Boolean).sort().slice(0, 200)

  function status(t: TitleRow): string {
    if (!t.monitored) return t.have ? `Not followed, ${t.have} on disk` : 'Not followed'
    const single = overview?.kinds.find((k) => k.id === t.kind)?.single
    if (single) return t.have ? (t.below ? 'Could be better' : 'On disk') : t.units ? 'Missing' : 'Not out yet'
    return t.units ? `${t.have} of ${t.units}` : 'Not out yet'
  }
  const toggle = (id: number) => (chosen = chosen.includes(id) ? chosen.filter((x) => x !== id) : [...chosen, id])
  // Shift chooses everything since the last one.
  let last = 0
  function tick(e: MouseEvent, id: number) {
    const [a, b] = [shown.findIndex((t) => t.id === last), shown.findIndex((t) => t.id === id)]
    if (e.shiftKey && a >= 0) chosen = [...new Set([...chosen, ...shown.slice(Math.min(a, b), Math.max(a, b) + 1).map((t) => t.id)])]
    else toggle(id)
    last = id
  }
</script>

<Tabs />
<div class="stack">
  <div class="row spread">
    <h1>Following</h1>
    <div class="row">
      {#if titles.length}
        <button disabled={busy || !shown.length} onclick={() => bulk('refresh', `Reading the details of ${shown.length} titles again, and looking for new files.`)}>Refresh</button>
        <button disabled={busy || !totals.missing} onclick={() => bulk('search', 'Searching for what is missing. What it finds shows up in the queue.')}>Find missing</button>
        <button disabled={busy} onclick={() => run(() => api('POST', '/api/arr/rss'), 'Checked your sources for new releases.')}>Check sources</button>
        <button aria-pressed={choosing} onclick={() => { choosing = !choosing; chosen = [] }}>{choosing ? 'Done' : 'Select'}</button>
      {/if}
      <a class="button primary" href="/arr/add">Add a title</a>
    </div>
  </div>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if said}<p role="status">{said}</p>{/if}
  {#if overview}
    <Problems list={overview.health} />
    {#if loose?.length}
      <p class="panel row spread"><span>{loose.length} {loose.length === 1 ? 'title' : 'titles'} in your libraries {loose.length === 1 ? 'is' : 'are'} not followed{unmatched ? `, and ${unmatched} ${unmatched === 1 ? 'has' : 'have'} no match` : ''}.</span><a class="button" href="/arr/library">Look at them</a></p>
    {/if}
    {#if titles.length}
      <div class="filters">
        <input type="search" placeholder="Filter by name or folder" aria-label="Filter by name or folder" bind:value={term} />
        {#if used.length > 1}<select aria-label="Kind" value={kind} onchange={(e) => (look.kind = e.currentTarget.value)}><option value="">All kinds</option>{#each used as k (k.id)}<option value={k.id}>{k.name}</option>{/each}</select>{/if}
        <select aria-label="Filter" value={look.show} onchange={(e) => { const v = e.currentTarget.value; if (v === 'new') e.currentTarget.value = look.show; choose(v) }}>
          {#each presets as [id, name, test] (id)}<option value={id}>{name} ({titles.filter((t) => (!kind || t.kind === kind) && test(t)).length})</option>{/each}
          <option value="nomatch">No match{loose ? ` (${unmatched})` : ''}</option>
          {#if filters.length}<optgroup label="Your filters">{#each filters as f (f.id)}<option value="f{f.id}">{f.name}</option>{/each}</optgroup>{/if}
          <option value="new">Make a filter…</option>
        </select>
        <div class="pair">
          <select aria-label="Sort by" value={look.sort} onchange={(e) => sortBy(e.currentTarget.value)}>{#each fields.filter(fits) as f (f.id)}<option value={f.id}>{f.name}</option>{/each}</select>
          <button aria-label={look.down ? 'Sorted from high to low. Turn around' : 'Sorted from low to high. Turn around'} onclick={() => (look.down = !look.down)}>{look.down ? '↓' : '↑'}</button>
        </div>
        <select aria-label="View" bind:value={look.view}><option value="posters">Posters</option><option value="table">Table</option><option value="details">Details</option></select>
      </div>
      {#if saved && !editing}<div class="row"><span class="muted">Filter: {saved.name}</span><button class="quiet" onclick={() => (editing = structuredClone($state.snapshot(saved)))}>Change it</button></div>{/if}
      {#if look.show === 'copies' && !editing}<p class="muted">Titles with more than one file for the same thing, or listed twice. <a class="link" href="/settings/duplicates">Compare the copies and choose which to keep</a></p>{/if}
      {#if editing}
        <form class="panel stack" onsubmit={saveFilter}>
          <h2>{editing.id ? 'Change the filter' : 'Make a filter'}</h2>
          <label>Name<input bind:value={editing.name} required /></label>
          <label>Show titles that meet<select value={editing.any ? 'any' : 'all'} onchange={(e) => (editing!.any = e.currentTarget.value === 'any')}><option value="all">all of these</option><option value="any">at least one of these</option></select></label>
          <Rules rules={editing.rules} {fields} {values} />
          <p class="muted" role="status">{shown.length} of {titles.length} titles</p>
          <div class="row"><button class="primary" disabled={busy || !editing.rules.length}>Save</button><button type="button" class="quiet" onclick={() => (editing = null)}>Cancel</button>{#if editing.id}<button type="button" class="quiet danger" disabled={busy} onclick={dropFilter}>Delete filter</button>{/if}</div>
        </form>
      {/if}
      {#if choosing}
        <Bulk titles={picked} {profiles} {roots} tags={overview.tags} kinds={overview.kinds} all={() => (chosen = chosen.length === shown.length ? [] : ids())} whole={chosen.length === shown.length && !!shown.length} changed={load} />
      {/if}

      {#if look.view === 'table'}
        <div class="scroll">
          <table>
            <thead><tr>
              {#if choosing}<th><span class="hidden">Selected</span></th>{/if}
              {#each [fields[0], ...columns] as f (f.id)}<th aria-sort={look.sort === f.id ? (look.down ? 'descending' : 'ascending') : undefined}><button class="quiet" onclick={() => sortBy(f.id)}>{f.name}{look.sort === f.id ? (look.down ? ' ↓' : ' ↑') : ''}</button></th>{/each}
            </tr></thead>
            <tbody>
              {#each shown.slice(0, most) as t (t.id)}
                <tr class={{ on: chosen.includes(t.id) }}>
                  {#if choosing}<td><input type="checkbox" checked={chosen.includes(t.id)} aria-label={t.title} onclick={(e) => tick(e, t.id)} /></td>{/if}
                  <td><a href="/arr/title/{t.id}"><strong>{t.title}</strong></a></td>
                  {#each columns as f (f.id)}<td class={{ warn: f.id === 'progress' && t.monitored && t.units > t.have }}>{text(f, t)}</td>{/each}
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
        <details><summary>Columns</summary><div class="columns">{#each fields.slice(1).filter(fits) as f (f.id)}<label class="check"><input type="checkbox" checked={columns.includes(f)} onchange={() => { const now = columns.map((c) => c.id); look.columns = now.includes(f.id) ? now.filter((c) => c !== f.id) : [...now, f.id] }} />{f.name}</label>{/each}</div></details>
      {:else}
        <div class={look.view === 'details' ? 'rows' : 'grid'}>
          {#each shown.slice(0, most) as t (t.id)}
            {#snippet face()}
              <Poster src={t.poster} title={t.title} />
              <span class="text">
                <strong>{t.title}{look.view === 'details' && t.year ? ` (${t.year})` : ''}</strong>
                <span class={['small', t.monitored && t.units > t.have ? 'warn' : 'muted']}>{status(t)}</span>
                {#if t.units > 0}<progress max={t.units} value={t.have} aria-label="{t.have} of {t.units} on disk"></progress>{/if}
                {#if look.view === 'details'}
                  <span class="small muted">{[t.network, t.status, profiles.find((p) => p.id === t.profileId)?.name, t.size ? bytes(t.size) : '', t.qualities.join(', '), t.tags.join(', ')].filter(Boolean).join(' · ')}</span>
                  <span class="clamp muted">{t.overview}</span>
                {:else if !['title', 'progress', 'missing'].includes(look.sort)}<span class="small muted">{text(fields.find((f) => f.id === look.sort) ?? fields[0], t)}</span>{/if}
              </span>
            {/snippet}
            {#if choosing}
              <label class={['card', { on: chosen.includes(t.id) }]}><input type="checkbox" checked={chosen.includes(t.id)} aria-label={t.title} onclick={(e) => tick(e, t.id)} />{@render face()}</label>
            {:else}<a class="card" href="/arr/title/{t.id}">{@render face()}</a>{/if}
          {/each}
        </div>
      {/if}
      {#if !shown.length}<p class="muted">Nothing matches.</p>{/if}
      {#if shown.length > most}<div><button onclick={() => (most += 600)}>Show more</button></div>{/if}
      <p class="muted small" role="status">{[`${shown.length} ${shown.length === 1 ? 'title' : 'titles'}`, `${totals.followed} followed`, `${totals.files} files`, totals.missing ? `${totals.missing} missing` : '', bytes(totals.size)].filter(Boolean).join(' · ')}</p>
      {#if roots.length}
        <details><summary>Folders and free space</summary><ul class="list">{#each roots as r (r.libraryId + r.root)}<li><div class="grow"><span class="break">{r.root}</span><small class="muted">{[r.library, `${r.titles} titles`, bytes(r.size)].join(' · ')}</small></div><span class={{ error: !r.ok }}>{r.ok ? (r.free >= 0 ? `${bytes(r.free)} free` : '') : "Can't be opened"}</span></li>{/each}</ul></details>
      {/if}
    {:else}
      <section class="panel stack">
        <h2>Nothing here yet</h2>
        <p class="muted">Add a title, and Video Plus looks for it at your sources, downloads it, names it and puts it in the right library.</p>
      </section>
    {/if}
  {:else if !error}<p class="muted">Loading…</p>{/if}
</div>

<style>
  .filters { display: grid; grid-template-columns: repeat(auto-fit, minmax(180px, 1fr)); gap: 12px; }
  .pair { display: grid; grid-template-columns: minmax(0, 1fr) auto; gap: 6px; }
  .card { position: relative; display: grid; gap: 4px; align-content: start; min-width: 0; }
  .text { display: grid; gap: 4px; min-width: 0; align-content: start; }
  .card strong { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  label.card { cursor: pointer; }
  label.card input { position: absolute; top: 10px; left: 10px; width: 26px; height: 26px; }
  .rows { display: grid; gap: 12px; }
  .rows .card { grid-template-columns: 84px minmax(0, 1fr); gap: 16px; }
  .on { outline: 2px solid var(--accent); outline-offset: 2px; border-radius: var(--radius); }
  .small { font-size: 0.875rem; }
  .warn { color: var(--accent); }
  .link { text-decoration: underline; text-underline-offset: 3px; }
  .grow { flex: 1; min-width: 0; display: grid; gap: 2px; }
  .clamp { display: -webkit-box; -webkit-line-clamp: 3; line-clamp: 3; -webkit-box-orient: vertical; overflow: hidden; font-size: 0.9rem; }
  progress { width: 100%; height: 4px; accent-color: var(--accent); border: 0; }
  .scroll { overflow-x: auto; }
  table { border-collapse: collapse; width: 100%; font-size: 0.9rem; }
  th, td { text-align: left; padding: 8px 10px; border-bottom: 1px solid var(--line); white-space: nowrap; }
  td { max-width: 320px; overflow: hidden; text-overflow: ellipsis; }
  th button { padding: 0; font-weight: 600; }
  .columns { display: grid; grid-template-columns: repeat(auto-fill, minmax(200px, 1fr)); }
  summary { cursor: pointer; padding: 10px 0; }
  .hidden { position: absolute; clip-path: inset(50%); width: 1px; height: 1px; overflow: hidden; }
</style>
