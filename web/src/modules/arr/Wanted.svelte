<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { onUpdate } from '../../lib/app.svelte'
  import Tabs from './Tabs.svelte'
  import { day, type UnitRow } from './types'

  let upgrade = $state(false)
  let rows = $state<UnitRow[] | null>(null)
  let error = $state('')
  let said = $state('')
  let sent = $state<number[]>([])

  const load = () => get<UnitRow[]>(`/api/arr/wanted${upgrade ? '?upgrade=1' : ''}`).then((r) => (rows = r), (e) => (error = message(e)))
  $effect(() => { void load() })
  $effect(() => onUpdate((u) => { if (u.type === 'arr.titles' || u.type === 'arr.queue') void load() }))

  async function one(r: UnitRow) {
    error = ''
    try { await api('POST', `/api/arr/titles/${r.titleId}/search`, { units: [r.id] }); sent.push(r.id) } catch (e) { error = message(e) }
  }
  async function all() {
    error = ''
    try { await api('POST', '/api/arr/wanted/search'); said = 'Searching for everything that is missing. This takes a while, to go easy on your sources.' } catch (e) { error = message(e) }
  }
</script>

<Tabs />
<div class="stack">
  <div class="row spread">
    <h1>Wanted</h1>
    {#if !upgrade && rows?.length}<button class="primary" onclick={all}>Find everything</button>{/if}
  </div>
  <div class="row" role="group" aria-label="Show">
    <button aria-pressed={!upgrade} class={{ quiet: upgrade }} onclick={() => { upgrade = false; rows = null }}>Missing</button>
    <button aria-pressed={upgrade} class={{ quiet: !upgrade }} onclick={() => { upgrade = true; rows = null }}>Could be better</button>
  </div>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if said}<p role="status">{said}</p>{/if}
  {#if rows}
    <div class="panel"><ul class="list">
      {#each rows as r (r.id)}
        <li>
          <div class="grow"><a href="/arr/title/{r.titleId}"><strong>{r.label}</strong></a><small class="muted">{[r.title !== r.titleName ? r.title : '', `came out ${day(r.released)}`, r.quality ? `now ${r.quality}` : ''].filter(Boolean).join(' · ')}</small></div>
          {#if r.queued}<span class="muted">Downloading</span>{:else if sent.includes(r.id)}<span class="muted" role="status">Searching</span>{:else}<button onclick={() => one(r)}>Find</button>{/if}
        </li>
      {:else}<li><p class="muted">{upgrade ? 'Everything is as good as its quality profile asks for.' : 'Nothing you follow is missing.'}</p></li>{/each}
    </ul></div>
    {#if rows.length === 500}<p class="muted">Only the newest 500 are shown.</p>{/if}
  {:else if !error}<p class="muted">Loading…</p>{/if}
</div>

<style>
  .grow { flex: 1; min-width: 0; display: grid; gap: 2px; }
</style>
