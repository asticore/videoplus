<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { onUpdate } from '../../lib/app.svelte'
  import { bytes, when } from '../../lib/format'
  import { go, type Params } from '../../lib/router.svelte'
  import Poster from './Poster.svelte'
  import Releases from './Releases.svelte'
  import Tabs from './Tabs.svelte'
  import TitleSubtitles from './TitleSubtitles.svelte'
  import { code, day, split, words, type HistoryEntry, type Kind, type Overview, type Profile, type TitleDetail, type Unit } from './types'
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

  async function load() {
    try {
      const [detail, all, o, h] = await Promise.all([
        get<TitleDetail>(`/api/arr/titles/${params.id}`), get<Profile[]>('/api/arr/profiles'), get<Overview>('/api/arr/overview'), get<HistoryEntry[]>(`/api/arr/history?title=${params.id}&limit=20`),
      ])
      if (!t) { tags = words(detail.tags); path = detail.path }
      t = detail
      kind = o.kinds.find((k) => k.id === detail.kind)
      profiles = all.filter((p) => p.kind === detail.kind)
      past = h
    } catch (e) { error = message(e) }
  }
  $effect(() => { void load() })
  $effect(() => onUpdate((u) => { if (u.type === 'arr.titles' || u.type === 'arr.queue') void load() }))

  async function run(fn: () => Promise<unknown>, text = '') {
    error = said = ''
    busy = true
    try { await fn(); said = text; await load() } catch (e) { error = message(e) }
    busy = false
  }
  const edit = (body: Record<string, unknown>) => api('PUT', '/api/arr/titles', { ids: [t!.id], ...body })
  const follow = (ids: number[], monitored: boolean) => run(() => api('PUT', '/api/arr/units', { ids, monitored }))
  const auto = (units: number[]) => run(() => api('POST', `/api/arr/titles/${t!.id}/search`, { units }), 'Searching. What it finds shows up in the queue.')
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
  const only = $derived(kind?.single ? t?.unitList[0] : undefined)
  const heading = (n: number) => (kind?.unit !== 'episode' ? `${kind?.unit ?? ''}s` : n ? `Season ${n}` : 'Specials')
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
          <button class="quiet" onclick={() => (editing = !editing)} aria-expanded={editing}>Change</button>
        </div>
      </div>
    </article>

    {#if editing}
      <section class="panel stack">
        <label>Quality profile<select value={t.profileId} onchange={(e) => { const id = Number(e.currentTarget.value); void run(() => edit({ profileId: id }), 'Saved.') }}>{#each profiles as p (p.id)}<option value={p.id}>{p.name}</option>{/each}</select></label>
        {#if !kind.single}<label class="check"><input type="checkbox" checked={t.monitorNew} onchange={(e) => { const on = e.currentTarget.checked; void run(() => edit({ monitorNew: on }), 'Saved.') }} />Also follow what comes out later</label>{/if}
        {#if kind.unit === 'episode'}
          <label>Numbering<select value={t.series} onchange={(e) => { const s = e.currentTarget.value; void run(() => edit({ series: s }), 'Saved.') }}><option value="standard">Seasons and episodes</option><option value="daily">By date</option><option value="anime">Anime</option></select></label>
        {/if}
        <form class="stack" onsubmit={(e) => { e.preventDefault(); void run(() => edit({ tags: split(tags), path }), 'Saved.') }}>
          <label>Tags, separated by commas<input bind:value={tags} /></label>
          <label>Folder below {t.root}. Changing it does not move files<input bind:value={path} /></label>
          <div class="row"><button disabled={busy}>Save</button><button type="button" class="quiet" disabled={busy} onclick={() => run(() => api('POST', `/api/arr/titles/${t!.id}/refresh`), 'Details are up to date.')}>Read the details again</button></div>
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
      {#each seasons as s, i (s.n)}
        {const ids = $derived(s.units.map((u) => u.id))}
        {const all = $derived(s.units.every((u) => u.monitored))}
        <details class="panel" open={i === 0}>
          <summary><h2>{heading(s.n)}</h2><span class="muted">{s.units.filter((u) => u.file).length} of {s.units.length} on disk</span></summary>
          <div class="row tools">
            <label class="check"><input type="checkbox" checked={all} disabled={busy} onchange={() => follow(ids, !all)} />Follow all</label>
            <button disabled={busy} onclick={() => auto(ids)}>Find what is missing</button>
            {#if kind.unit === 'episode'}<button onclick={() => look(ids, `${t!.title}, ${heading(s.n).toLowerCase()}`)}>Choose a release</button>{/if}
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
  .grow { flex: 1; min-width: 0; display: grid; gap: 2px; }
  .good { color: var(--good); }
  .warn { color: var(--accent); }
  @media (max-width: 560px) { article { gap: 16px; } li { flex-wrap: wrap; } .grow { flex-basis: calc(100% - 40px); } }
</style>
