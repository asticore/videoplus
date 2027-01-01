<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { onUpdate } from '../../lib/app.svelte'
  import Tabs from './Tabs.svelte'
  import { day, type Kind, type Overview, type UnitRow } from './types'

  let upgrade = $state(false)
  let paused = $state(false)
  let rows = $state<UnitRow[] | null>(null)
  let kinds = $state<Kind[]>([])
  let kind = $state('')
  let term = $state('')
  let sort = $state('new')
  let chosen = $state<number[]>([])
  let most = $state(300)
  let error = $state('')
  let said = $state('')
  let busy = $state(false)
  let sent = $state<number[]>([])

  let asked = 0
  async function load() {
    const mine = ++asked
    try {
      const l = await get<UnitRow[]>(`/api/arr/wanted?${upgrade ? 'upgrade=1&' : ''}${paused ? 'paused=1' : ''}`)
      if (mine === asked) { rows = l; const ids = new Set(l.map((r) => r.id)); chosen = chosen.filter((id) => ids.has(id)) }
    } catch (e) { if (mine === asked) error = message(e) }
  }
  $effect(() => { void load() })
  get<Overview>('/api/arr/overview').then((o) => (kinds = o.kinds), () => {})
  let soon: ReturnType<typeof setTimeout> | undefined
  $effect(() => onUpdate((u) => { if (u.type === 'arr.titles' || u.type === 'arr.queue') { clearTimeout(soon); soon = setTimeout(load, 500) } }))

  const used = $derived(kinds.filter((k) => rows?.some((r) => r.kind === k.id)))
  const shown = $derived.by(() => {
    const t = term.trim().toLowerCase()
    const l = (rows ?? []).filter((r) => (!kind || r.kind === kind) && (!t || `${r.label} ${r.title}`.toLowerCase().includes(t)))
    if (sort === 'old') return l.reverse()
    if (sort === 'title') return l.sort((a, b) => a.titleName.localeCompare(b.titleName, undefined, { numeric: true }) || a.season - b.season || a.number - b.number)
    return l
  })
  async function run(fn: () => Promise<unknown>, text: string) {
    busy = true
    error = said = ''
    try { await fn(); said = text } catch (e) { error = message(e) }
    busy = false
  }
  const find = (ids: number[]) => run(async () => { await api('POST', '/api/arr/units/search', { ids }); sent = [...sent, ...ids]; chosen = [] }, ids.length > 1 ? `Searching for ${ids.length}. This takes a while, to go easy on your sources.` : 'Searching. What it finds shows up in the queue.')
  const follow = () => run(async () => { await api('PUT', '/api/arr/units', { ids: chosen, monitored: paused }); chosen = []; await load() }, paused ? 'These are followed now.' : 'These are no longer followed.')
  const show = (u: boolean, p: boolean) => { upgrade = u; paused = p; rows = null; chosen = []; said = '' }
</script>

<Tabs />
<div class="stack">
  <div class="row spread">
    <h1>Wanted</h1>
    {#if shown.length}<button class="primary" disabled={busy} onclick={() => find(shown.map((r) => r.id))}>Find {shown.length === rows?.length ? 'all' : 'these'} {shown.length}</button>{/if}
  </div>
  <div class="row" role="group" aria-label="Show">
    {#each [['Missing', false], ['Could be better', true]] as const as [name, on] (name)}<button aria-pressed={upgrade === on} class={{ quiet: upgrade !== on }} onclick={() => show(on, paused)}>{name}</button>{/each}
  </div>
  <div class="filters">
    <input type="search" placeholder="Filter by name" aria-label="Filter by name" bind:value={term} />
    {#if used.length > 1}<select aria-label="Kind" bind:value={kind}><option value="">All kinds</option>{#each used as k (k.id)}<option value={k.id}>{k.name}</option>{/each}</select>{/if}
    <select aria-label="Followed" value={paused ? '1' : ''} onchange={(e) => show(upgrade, !!e.currentTarget.value)}><option value="">Followed</option><option value="1">Not followed</option></select>
    <select aria-label="Sort by" bind:value={sort}><option value="new">Newest first</option><option value="old">Oldest first</option><option value="title">Name</option></select>
  </div>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if said}<p role="status">{said}</p>{/if}
  {#if rows}
    {#if shown.length}
      <div class="row">
        <button class="quiet" onclick={() => (chosen = chosen.length === shown.length ? [] : shown.map((r) => r.id))}>{chosen.length === shown.length ? 'Select none' : 'Select all'}</button>
        {#if chosen.length}<span role="status">{chosen.length} selected</span><button disabled={busy} onclick={() => find(chosen)}>Find them</button><button disabled={busy} onclick={follow}>{paused ? 'Follow them' : 'Stop following them'}</button>{/if}
      </div>
    {/if}
    <div class="panel"><ul class="list">
      {#each shown.slice(0, most) as r (r.id)}
        <li>
          <input type="checkbox" value={r.id} bind:group={chosen} aria-label="Select {r.label}" />
          <div class="grow"><a href="/arr/title/{r.titleId}"><strong>{r.label}</strong></a><small class="muted">{[r.title !== r.titleName ? r.title : '', `came out ${day(r.released)}`, r.quality ? `now ${r.quality}` : ''].filter(Boolean).join(' · ')}</small></div>
          {#if r.queued}<span class="muted">Downloading</span>{:else if sent.includes(r.id)}<span class="muted" role="status">Searching</span>{:else}<button disabled={busy} aria-label="Find {r.label}" onclick={() => find([r.id])}>Find</button>{/if}
        </li>
      {:else}<li><p class="muted">{rows.length ? 'Nothing matches.' : upgrade ? 'Everything is as good as its quality profile asks for.' : paused ? 'Nothing else is missing.' : 'Nothing you follow is missing.'}</p></li>{/each}
    </ul></div>
    {#if shown.length > most}<div><button onclick={() => (most += 600)}>Show more</button></div>{/if}
    {#if rows.length >= 5000}<p class="muted">Only the newest 5,000 are listed.</p>{/if}
  {:else if !error}<p class="muted">Loading…</p>{/if}
</div>

<style>
  .filters { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 180px), 1fr)); gap: 12px; }
  .grow { flex: 1; min-width: 0; display: grid; gap: 2px; }
  li > input { width: 26px; height: 26px; }
</style>
