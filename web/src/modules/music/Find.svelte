<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { isOn, onUpdate } from '../../lib/app.svelte'
  import { go } from '../../lib/router.svelte'
  import type { Followed, Lookup, Overview, Profile } from './api'

  let followed = $state<Followed[] | null>(null)
  let overview = $state<Overview | null>(null)
  let profiles = $state<Profile[]>([])
  let term = $state('')
  let found = $state<Lookup[] | null>(null)
  let profile = $state(0)
  let library = $state(0)
  let monitor = $state('all')
  let search = $state(true)
  let busy = $state(false)
  let error = $state('')
  const libraries = $derived(overview?.targets.filter((t) => t.kind === 'music') ?? [])

  async function run(fn: () => Promise<unknown>) {
    busy = true
    error = ''
    try { await fn() } catch (e) { error = message(e) }
    busy = false
  }
  const list = async () => { followed = await get<Followed[]>('/api/arr/titles?kind=music') }
  void run(async () => {
    if (!isOn('arr')) return
    const all = await Promise.all([get<Overview>('/api/arr/overview'), get<Profile[]>('/api/arr/profiles'), list()])
    overview = all[0]
    profiles = all[1].filter((p) => p.kind === 'music')
    profile = profiles[0]?.id ?? 0
    library = libraries[0]?.id ?? 0
  })
  $effect(() => onUpdate((u) => { if (u.type === 'arr.titles') void list().catch(() => {}) }))

  const look = (e: Event) => { e.preventDefault(); if (term.trim()) void run(async () => { found = await get<Lookup[]>('/api/arr/lookup?kind=music&term=' + encodeURIComponent(term.trim())) }) }
  const follow = (a: Lookup) => run(async () => {
    const t = await api<Followed>('POST', '/api/arr/titles', { kind: 'music', ids: a.ids, libraryId: library, profileId: profile, monitor, search })
    go(`/music/follow/${t.id}`)
  })
</script>

<div class="stack">
  <div class="row spread"><h1>Find music</h1><a class="button" href="/music">Your music</a></div>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if !isOn('arr')}
    <p>Finding music needs the download feature. <a class="up" href="/settings/features">Turn it on in Settings</a>.</p>
  {:else if overview && !libraries.length}
    <p>Finding music needs a music library to save to. <a class="up" href="/settings/libraries">Add one in Settings</a>.</p>
  {:else if overview}
    {#if !overview.ready}<p class="muted">Albums can be listed now, but downloading them needs at least one source and a download program.</p>{/if}
    <form class="panel stack" onsubmit={look}>
      <div class="row">
        <input class="wide" type="search" placeholder="Artist" aria-label="Artist" bind:value={term} />
        <button class="primary" disabled={busy}>{busy ? 'Working…' : 'Search'}</button>
      </div>
      {#if found}
        <div class="row options">
          <label>Follow <select bind:value={monitor}><option value="all">All records</option><option value="missing">Records you don't have</option><option value="future">New records only</option><option value="none">Nothing yet</option></select></label>
          <label>Quality <select bind:value={profile}>{#each profiles as p (p.id)}<option value={p.id}>{p.name}</option>{/each}</select></label>
          {#if libraries.length > 1}<label>Library <select bind:value={library}>{#each libraries as l (l.id)}<option value={l.id}>{l.name}</option>{/each}</select></label>{/if}
          <label class="check"><input type="checkbox" bind:checked={search} /> Start looking right away</label>
        </div>
        <ul class="list">
          {#each found as a (a.ids.musicbrainz)}
            <li>
              <span class="break"><strong>{a.title}</strong><br /><span class="muted">{a.overview}</span></span>
              {#if a.titleId}<a class="button" href="/music/follow/{a.titleId}">Open</a>{:else}<button disabled={busy} onclick={() => follow(a)}>Follow</button>{/if}
            </li>
          {:else}<li class="muted">No artist was found.</li>{/each}
        </ul>
      {/if}
    </form>
    <h2>Artists you follow</h2>
    {#if followed?.length === 0}<p class="muted">None yet.</p>{/if}
    <ul class="list">
      {#each followed ?? [] as a (a.id)}
        <li><a class="wide" href="/music/follow/{a.id}"><strong>{a.title}</strong><br /><span class="muted">{a.have} of {a.units} records{a.monitored ? '' : ' · paused'}</span></a></li>
      {/each}
    </ul>
  {/if}
</div>

<style>
  .up { text-decoration: underline; text-underline-offset: 3px; }
  .wide { flex: 1 1 200px; width: auto; }
  .options { align-items: end; }
  .options label:not(.check) { flex: 0 1 220px; }
</style>
