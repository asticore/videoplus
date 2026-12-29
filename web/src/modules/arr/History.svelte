<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { bytes, when } from '../../lib/format'
  import Tabs from './Tabs.svelte'
  import type { Blocked, HistoryEntry, Recycled } from './types'
  import { eventName } from './words'

  let tab = $state<'history' | 'bin' | 'blocked'>('history')
  let event = $state('')
  let entries = $state<HistoryEntry[] | null>(null)
  let more = $state(false)
  let bin = $state<Recycled[] | null>(null)
  let blocked = $state<Blocked[] | null>(null)
  let emptying = $state(false)
  let restoring = $state<number | null>(null)
  let busy = $state(false)
  let error = $state('')

  async function run(fn: () => Promise<unknown>) {
    busy = true
    error = ''
    try { await fn() } catch (e) { error = message(e) }
    busy = false
  }
  const loadHistory = (next = false) => run(async () => {
    const l = await get<HistoryEntry[]>(`/api/arr/history?limit=50${event ? `&event=${event}` : ''}${next && entries?.length ? `&before=${entries.at(-1)!.id}` : ''}`)
    entries = next ? [...(entries ?? []), ...l] : l
    more = l.length === 50
  })
  const loadBin = () => run(async () => { bin = await get<Recycled[]>('/api/arr/recycled') })
  const loadBlocked = () => run(async () => { blocked = await get<Blocked[]>('/api/arr/blocklist') })
  void loadHistory()

  function open(t: typeof tab) {
    tab = t
    void (t === 'history' ? loadHistory() : t === 'bin' ? loadBin() : loadBlocked())
  }
</script>

<Tabs />
<div class="stack">
  <h1>History</h1>
  <div class="row" role="group" aria-label="Show">
    <button aria-pressed={tab === 'history'} class={{ quiet: tab !== 'history' }} onclick={() => open('history')}>What happened</button>
    <button aria-pressed={tab === 'bin'} class={{ quiet: tab !== 'bin' }} onclick={() => open('bin')}>Recycle bin</button>
    <button aria-pressed={tab === 'blocked'} class={{ quiet: tab !== 'blocked' }} onclick={() => open('blocked')}>Blocked releases</button>
  </div>
  {#if error}<p class="error" role="alert">{error}</p>{/if}

  {#if tab === 'history'}
    <select class="fit" aria-label="Only show" bind:value={event} onchange={() => loadHistory()}>
      <option value="">Everything</option>{#each ['grabbed', 'imported', 'failed', 'deleted'] as e (e)}<option value={e}>{eventName(e)}</option>{/each}
    </select>
    {#if entries}
      <div class="panel"><ul class="list">
        {#each entries as h (h.id)}
          <li><div class="grow">
            <span><strong>{#if h.titleId}<a href="/arr/title/{h.titleId}">{h.title}</a>{:else}{h.title}{/if}</strong></span>
            <small class={h.event === 'failed' ? 'warn' : 'muted'}>{[eventName(h.event), h.data.reason].filter(Boolean).join('. ')}</small>
            <small class="muted break">{h.name}</small>
          </div><small class="muted">{when(h.at)}</small></li>
        {:else}<li><p class="muted">Nothing yet.</p></li>{/each}
      </ul></div>
      {#if more}<div><button disabled={busy} onclick={() => loadHistory(true)}>Show more</button></div>{/if}
    {/if}
  {:else if tab === 'bin' && bin}
    {#if bin.length}
      <div class="row">
        {#if emptying}<span>Delete {bin.length === 500 ? 'all' : bin.length} files for good? This can't be undone.</span><button class="danger" disabled={busy} onclick={() => run(async () => { await api('DELETE', '/api/arr/recycled'); emptying = false; await loadBin() })}>Delete for good</button><button class="quiet" onclick={() => (emptying = false)}>Cancel</button>
        {:else}<button onclick={() => (emptying = true)}>Empty the recycle bin</button>{/if}
      </div>
    {/if}
    <div class="panel"><ul class="list">
      {#each bin as r (r.id)}
        <li><div class="grow"><strong>{r.title}</strong><small class="muted break">{r.rel}</small><small class="muted">{[r.reason, bytes(r.size)].filter(Boolean).join(' · ')}</small></div>
          {#if restoring === r.id}<span>Put it back? A newer file in its place moves to the recycle bin.</span><button class="danger" disabled={busy} onclick={() => run(async () => { await api('POST', `/api/arr/recycled/${r.id}/restore`); restoring = null; await loadBin() })}>Put back</button><button class="quiet" onclick={() => (restoring = null)}>Cancel</button>
          {:else}<button onclick={() => (restoring = r.id)}>Put back…</button>{/if}</li>
      {:else}<li><p class="muted">The recycle bin is empty. Files that are replaced or deleted wait here until you empty the bin.</p></li>{/each}
    </ul></div>
  {:else if tab === 'blocked' && blocked}
    {#if blocked.length > 1}<div><button disabled={busy} onclick={() => run(async () => { await api('DELETE', '/api/arr/blocklist/0'); await loadBlocked() })}>Allow all of them again</button></div>{/if}
    <div class="panel"><ul class="list">
      {#each blocked as b (b.id)}
        <li><div class="grow"><strong class="break">{b.name}</strong><small class="muted">{[b.title, b.reason, when(b.at)].filter(Boolean).join(' · ')}</small></div>
          <button disabled={busy} onclick={() => run(async () => { await api('DELETE', `/api/arr/blocklist/${b.id}`); await loadBlocked() })}>Allow again</button></li>
      {:else}<li><p class="muted">No release is blocked. When a download fails, that release lands here so it is not tried again.</p></li>{/each}
    </ul></div>
  {/if}
</div>

<style>
  .grow { flex: 1; min-width: 0; display: grid; gap: 2px; }
  .fit { width: auto; justify-self: start; }
  .warn { color: var(--accent); }
</style>
