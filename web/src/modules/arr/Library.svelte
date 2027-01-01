<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { onUpdate } from '../../lib/app.svelte'
  import { bytes, when } from '../../lib/format'
  import { location } from '../../lib/router.svelte'
  import Pick from './Pick.svelte'
  import Tabs from './Tabs.svelte'
  import { split, type Lookup, type Loose, type Overview, type Profile } from './types'

  // What is in the libraries and not followed yet.
  let all = $state<Loose[] | null>(null)
  let overview = $state<Overview | null>(null)
  let profiles = $state<Profile[]>([])
  let error = $state('')
  let said = $state('')
  let busy = $state(false)
  let kind = $state('')
  let show = $state(new URLSearchParams(location.search).get('show') ?? 'all')
  let sort = $state('title')
  let term = $state('')
  let chosen = $state<number[]>([])
  let picks = $state<Record<number, Lookup>>({})
  let picking = $state(0)
  let guessing = $state('')
  let profile = $state(0)
  let monitor = $state('all')
  let tags = $state('')
  let search = $state(false)

  const load = () => get<Loose[]>('/api/arr/loose').then((l) => { all = l; chosen = chosen.filter((id) => l.some((x) => x.id === id)) }, (e) => (error = message(e)))
  void load()
  Promise.all([get<Overview>('/api/arr/overview'), get<Profile[]>('/api/arr/profiles')]).then(([o, p]) => { overview = o; profiles = p }, (e) => (error = message(e)))
  let soon: ReturnType<typeof setTimeout> | undefined
  $effect(() => onUpdate((u) => { if (u.type === 'arr.titles' || u.type === 'library.scanned') { clearTimeout(soon); soon = setTimeout(load, 1000) } }))

  const kinds = $derived(overview?.kinds.filter((k) => all?.some((x) => x.kind === k.id)) ?? [])
  const sure = (x: Loose) => (x.matched || !!picks[x.id]) && !x.titleId
  const list = $derived((all ?? []).filter((x) => (!kind || x.kind === kind) && (!term || `${x.title} ${x.path}`.toLowerCase().includes(term.toLowerCase()))
    && (show === 'all' || (show === 'nomatch' ? !x.matched && !picks[x.id] : show === 'copy' ? x.titleId > 0 : sure(x))))
    .sort((a, b) => (sort === 'size' ? b.size - a.size : sort === 'added' ? b.addedAt - a.addedAt : sort === 'year' ? b.year - a.year : sort === 'path' ? (a.root + a.path).localeCompare(b.root + b.path) : a.title.localeCompare(b.title, undefined, { numeric: true }))))
  const ready = $derived(list.filter(sure))
  const going = $derived((all ?? []).filter((x) => chosen.includes(x.id) && sure(x)))
  const one = $derived(new Set(going.map((x) => x.kind)))
  let most = $state(200)

  async function guess() {
    error = ''
    const todo = list.filter((x) => !x.matched && !picks[x.id] && !x.titleId)
    for (const [i, x] of todo.entries()) {
      guessing = `${i + 1} of ${todo.length}`
      try {
        const found = await get<Lookup[]>(`/api/arr/lookup?kind=${x.kind}&term=${encodeURIComponent(x.title)}`)
        const same = (l: Lookup) => l.title.toLowerCase() === x.title.toLowerCase() || l.original?.toLowerCase() === x.title.toLowerCase()
        const hit = found.find((l) => same(l) && (!x.year || Math.abs(l.year - x.year) <= 1))
        if (hit && !hit.titleId) { picks[x.id] = hit; chosen = [...new Set([...chosen, x.id])] }
      } catch (e) { error = message(e); break }
      if (!guessing) break
    }
    guessing = ''
  }
  async function follow() {
    busy = true
    error = said = ''
    try {
      await api('POST', '/api/arr/loose', { items: going.map((x) => ({ id: x.id, ids: picks[x.id]?.ids ?? {} })), profileId: one.size === 1 ? profile : 0, monitor, tags: split(tags), search })
      said = `Following ${going.length}. This runs in the background, and they leave this list when it is done. No files are moved.`
      chosen = []
    } catch (e) { error = message(e) }
    busy = false
  }
  const note = (x: Loose) => {
    if (x.titleId) return 'You follow this already, so these are extra copies'
    if (picks[x.id]) return `Is ${picks[x.id].title}${picks[x.id].year ? ` (${picks[x.id].year})` : ''}`
    return x.matched ? '' : 'No match'
  }
</script>

<Tabs />
<div class="stack">
  <div>
    <h1>In your libraries, not followed</h1>
    <p class="muted">Follow these to find missing episodes, get better versions, and rename their files. Following does not move or change any file.</p>
  </div>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if said}<p role="status">{said}</p>{/if}
  {#if all?.length}
    <div class="filters">
      <input type="search" placeholder="Filter by name or folder" aria-label="Filter by name or folder" bind:value={term} />
      {#if kinds.length > 1}<select aria-label="Kind" bind:value={kind}><option value="">All kinds</option>{#each kinds as k (k.id)}<option value={k.id}>{k.name}</option>{/each}</select>{/if}
      <select aria-label="Filter" bind:value={show}>
        <option value="all">Everything ({all.length})</option><option value="nomatch">No match ({all.filter((x) => !x.matched && !picks[x.id]).length})</option>
        <option value="ready">Ready to follow ({all.filter(sure).length})</option><option value="copy">Copies of what you follow ({all.filter((x) => x.titleId).length})</option>
      </select>
      <select aria-label="Sort by" bind:value={sort}><option value="title">Name</option><option value="year">Newest year first</option><option value="added">Latest added first</option><option value="size">Largest first</option><option value="path">Folder</option></select>
    </div>
    <div class="row">
      <button class="quiet" disabled={!ready.length} onclick={() => (chosen = ready.every((x) => chosen.includes(x.id)) ? [] : ready.map((x) => x.id))}>{ready.length && ready.every((x) => chosen.includes(x.id)) ? 'Select none' : `Select all ${ready.length} that are ready`}</button>
      {#if guessing}<span role="status">Looking up {guessing}</span><button class="quiet" onclick={() => (guessing = '')}>Stop</button>
      {:else if list.some((x) => !x.matched && !picks[x.id])}<button onclick={guess}>Look up what has no match</button>{/if}
      {#if show === 'copy'}<a class="button" href="/settings/duplicates">Compare the copies</a>{/if}
    </div>
    {#if going.length}
      <form class="panel stack" onsubmit={(e) => { e.preventDefault(); void follow() }}>
        <h2>Follow {going.length} {going.length === 1 ? 'title' : 'titles'}</h2>
        <div class="filters">
          {#if one.size === 1}<label>Quality profile<select bind:value={profile}><option value={0}>The usual one</option>{#each profiles.filter((p) => one.has(p.kind)) as p (p.id)}<option value={p.id}>{p.name}</option>{/each}</select></label>{/if}
          <label>What to follow<select bind:value={monitor}><option value="all">Everything</option><option value="have">Only what is on disk</option><option value="future">Only what still comes out</option><option value="none">Nothing, just list it</option></select></label>
          <label>Tags<input bind:value={tags} placeholder="Separated by commas" /></label>
        </div>
        <label class="check"><input type="checkbox" bind:checked={search} />Look for what is missing right away</label>
        <div><button class="primary" disabled={busy}>Follow</button></div>
      </form>
    {/if}
    <div class="panel"><ul class="list">
      {#each list.slice(0, most) as x (x.id)}
        <li>
          <input type="checkbox" value={x.id} bind:group={chosen} disabled={!sure(x)} aria-label="Select {x.title}" />
          <div class="grow">
            <span><a href="/item/{x.id}"><strong>{x.title}</strong></a>{x.year ? ` (${x.year})` : ''}</span>
            <small class="muted break">{[kinds.find((k) => k.id === x.kind)?.name, `${x.files} ${x.files === 1 ? 'file' : 'files'}`, bytes(x.size), `added ${when(x.addedAt)}`, `${x.root}/${x.path}`].filter(Boolean).join(' · ')}</small>
            {#if note(x)}<small class={picks[x.id] ? 'good' : 'warn'}>{note(x)}</small>{/if}
            {#if picking === x.id}<Pick kind={x.kind} term={x.title} pick={(l) => { picks[x.id] = l; chosen = [...new Set([...chosen, x.id])]; picking = 0 }} close={() => (picking = 0)} />{/if}
          </div>
          {#if x.titleId}<a class="button" href="/arr/title/{x.titleId}">Open</a>
          {:else if picking !== x.id}<button class="quiet" aria-label="Choose what {x.title} is" onclick={() => (picking = x.id)}>{x.matched || picks[x.id] ? 'Change match' : 'Match'}</button>{/if}
        </li>
      {:else}<li><p class="muted">Nothing matches.</p></li>{/each}
    </ul></div>
    {#if list.length > most}<div><button onclick={() => (most += 400)}>Show more</button></div>{/if}
  {:else if all}<p class="muted">Everything in your libraries is followed.</p>
  {:else if !error}<p class="muted">Loading…</p>{/if}
</div>

<style>
  .filters { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 200px), 1fr)); gap: 12px; }
  .grow { flex: 1; min-width: 0; display: grid; gap: 2px; }
  .good { color: var(--good); }
  .warn { color: var(--accent); }
  li > input { width: 26px; height: 26px; }
</style>
