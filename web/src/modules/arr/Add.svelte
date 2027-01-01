<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { go } from '../../lib/router.svelte'
  import Poster from './Poster.svelte'
  import Problems from './Problems.svelte'
  import Tabs from './Tabs.svelte'
  import { split, type Lookup, type Overview, type Profile, type Title } from './types'

  let overview = $state<Overview | null>(null)
  let profiles = $state<Profile[]>([])
  let kind = $state('')
  // An item's page links here with its name.
  let term = $state(new URLSearchParams(location.search).get('term') ?? '')
  let found = $state<Lookup[] | null>(null)
  let picked = $state<Lookup | null>(null)
  let busy = $state(false)
  let error = $state('')

  let library = $state(0)
  let root = $state('')
  let profile = $state(0)
  let monitor = $state('all')
  let series = $state('')
  let tags = $state('')
  let search = $state(true)
  let flat = $state(false)
  let available = $state('')

  Promise.all([get<Overview>('/api/arr/overview'), get<Profile[]>('/api/arr/profiles')]).then(([o, p]) => {
    overview = o
    profiles = p
    kind = o.kinds.find((k) => o.targets.some((t) => t.kind === k.id))?.id ?? ''
  }, (e) => (error = message(e)))

  const kinds = $derived(overview?.kinds.filter((k) => overview!.targets.some((t) => t.kind === k.id)) ?? [])
  const here = $derived(overview?.kinds.find((k) => k.id === kind))
  const targets = $derived(overview?.targets.filter((t) => t.kind === kind) ?? [])
  const roots = $derived(targets.find((t) => t.id === library)?.roots ?? [])

  async function look(e: SubmitEvent) {
    e.preventDefault()
    if (!term.trim()) return
    busy = true
    error = ''
    picked = null
    try { found = await get<Lookup[]>(`/api/arr/lookup?kind=${kind}&term=${encodeURIComponent(term.trim())}`) } catch (e) { error = message(e) }
    busy = false
  }
  function pick(l: Lookup) {
    if (l.titleId) return go(`/arr/title/${l.titleId}`)
    picked = l
    library = targets[0]?.id ?? 0
    root = targets[0]?.roots[0] ?? ''
    profile = profiles.find((p) => p.kind === kind)?.id ?? 0
    series = l.series || 'standard'
    window.scrollTo(0, 0)
  }
  async function add(e: SubmitEvent) {
    e.preventDefault()
    if (!picked) return
    busy = true
    error = ''
    try {
      const t = await api<Title>('POST', '/api/arr/titles', { kind, ids: picked.ids, libraryId: library, root, profileId: profile, monitor, series: here?.unit === 'episode' ? series : '', tags: split(tags), search, flat: here?.unit === 'episode' && flat, available: kind === 'movies' ? available : '' })
      go(`/arr/title/${t.id}`)
    } catch (e) { error = message(e); busy = false }
  }
</script>

<Tabs />
<div class="stack">
  <h1>Add a title</h1>
  {#if overview}<Problems list={overview.health} />{/if}
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if picked && here}
    <form class="panel add" onsubmit={add}>
      <Poster src={picked.poster} title={picked.title} />
      <div class="stack">
        <div><h2>{picked.title}{picked.year ? ` (${picked.year})` : ''}</h2>{#if picked.by}<p class="muted">{picked.by}</p>{/if}</div>
        {#if picked.overview}<p class="muted clamp">{picked.overview}</p>{/if}
        {#if targets.length > 1}
          <label>Library<select bind:value={library} onchange={() => (root = targets.find((t) => t.id === library)?.roots[0] ?? '')}>{#each targets as t (t.id)}<option value={t.id}>{t.name}</option>{/each}</select></label>
        {/if}
        {#if roots.length > 1}<label>Folder<select bind:value={root}>{#each roots as r (r)}<option value={r}>{r}</option>{/each}</select></label>{/if}
        <label>Quality<select bind:value={profile}>{#each profiles.filter((p) => p.kind === kind) as p (p.id)}<option value={p.id}>{p.name}</option>{/each}</select></label>
        {#if here.single}
          <label class="check"><input type="checkbox" checked={monitor !== 'none'} onchange={(e) => (monitor = e.currentTarget.checked ? 'all' : 'none')} />Follow it, so it is downloaded and upgraded</label>
        {:else}
          <label>What to follow
            <select bind:value={monitor}>
              <option value="all">Everything</option><option value="missing">What is not on disk yet</option><option value="future">Only what still comes out</option>
              {#if here.unit === 'episode'}<option value="first">The first season</option><option value="latest">The latest season</option><option value="pilot">Only the first episode</option>{/if}<option value="none">Nothing yet</option>
            </select>
          </label>
        {/if}
        {#if here.unit === 'episode'}
          <label>Numbering<select bind:value={series}><option value="standard">Seasons and episodes</option><option value="daily">By date, such as talk shows</option><option value="anime">Anime, with episodes counted from the start</option></select></label>
        {/if}
        {#if kind === 'movies'}<label>Look for it<select bind:value={available}><option value="">Once it is out at home</option><option value="cinema">Once it is in cinemas</option><option value="announced">At once</option></select></label>{/if}
        <details><summary>More</summary>{#if here.unit === 'episode'}<label class="check"><input type="checkbox" checked={!flat} onchange={(e) => (flat = !e.currentTarget.checked)} />Use a folder per season</label>{/if}<label>Tags, separated by commas<input bind:value={tags} list="arr-tags" /></label></details>
        <label class="check"><input type="checkbox" bind:checked={search} disabled={monitor === 'none'} />Look for it right away</label>
        <div class="row"><button class="primary" disabled={busy}>{busy ? 'Adding…' : 'Add'}</button><button type="button" class="quiet" onclick={() => (picked = null)}>Back to the results</button></div>
      </div>
    </form>
  {/if}
  {#if overview && kinds.length}
    <form class="find" onsubmit={look}>
      {#if kinds.length > 1}<select aria-label="Kind" bind:value={kind} onchange={() => { found = null; picked = null }}>{#each kinds as k (k.id)}<option value={k.id}>{k.name}</option>{/each}</select>{/if}
      <!-- svelte-ignore a11y_autofocus -->
      <input type="search" placeholder={here ? `Name of the ${here.one}` : 'Name'} aria-label="Name" bind:value={term} autofocus />
      <button class="primary" disabled={busy || !term.trim()}>{busy && !picked ? 'Looking…' : 'Find'}</button>
    </form>
    {#if found && !picked}
      <ul class="results">
        {#each found as l (JSON.stringify(l.ids))}
          <li><button onclick={() => pick(l)}>
            <Poster src={l.poster} title={l.title} />
            <span class="text">
              <strong>{l.title}{l.year ? ` (${l.year})` : ''}</strong>
              <small class="muted">{[l.by, l.network, l.status, l.genres?.slice(0, 3).join(', ')].filter(Boolean).join(' · ')}</small>
              {#if l.titleId}<small class="have">You already follow this</small>{/if}
              <span class="muted clamp">{l.overview}</span>
            </span>
          </button></li>
        {:else}<li><p class="muted">Nothing was found. Try another spelling, or paste an id such as tmdb:603 or tt0133093.</p></li>{/each}
      </ul>
    {/if}
  {/if}
</div>
<datalist id="arr-tags">{#each overview?.tags ?? [] as t (t)}<option value={t}></option>{/each}</datalist>

<style>
  .find { display: grid; grid-template-columns: auto minmax(0, 1fr) auto; gap: 12px; }
  .find:not(:has(select)) { grid-template-columns: minmax(0, 1fr) auto; }
  .add { display: grid; grid-template-columns: clamp(100px, 20vw, 200px) minmax(0, 1fr); gap: 24px; align-items: start; }
  .results { list-style: none; margin: 0; padding: 0; display: grid; grid-template-columns: repeat(auto-fill, minmax(min(100%, 360px), 1fr)); gap: 12px; }
  .results button { display: grid; grid-template-columns: 84px minmax(0, 1fr); gap: 16px; width: 100%; height: 100%; padding: 12px; text-align: left; white-space: normal; align-items: start; background: var(--panel); border: 1px solid var(--line); }
  .text { display: grid; gap: 4px; }
  .clamp { display: -webkit-box; -webkit-line-clamp: 3; line-clamp: 3; -webkit-box-orient: vertical; overflow: hidden; font-size: 0.9rem; }
  .have { color: var(--good); }
  summary { cursor: pointer; padding: 10px 0; }
  @media (max-width: 560px) { .find { grid-template-columns: minmax(0, 1fr) !important; } }
</style>
