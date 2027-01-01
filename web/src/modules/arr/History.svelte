<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { bytes, when } from '../../lib/format'
  import Tabs from './Tabs.svelte'
  import type { Blocked, HistoryEntry, Overview, Recycled } from './types'
  import { eventName } from './words'

  let tab = $state<'history' | 'bin' | 'blocked'>('history')
  let event = $state('')
  let kind = $state('')
  let text = $state('')
  let open = $state<number | null>(null)
  let failing = $state<number | null>(null)
  let kinds = $state<Overview['kinds']>([])
  let picked = $state<number[]>([])
  void get<Overview>('/api/arr/overview').then((o) => (kinds = o.kinds), () => {})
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
    const l = await get<HistoryEntry[]>(`/api/arr/history?limit=50&event=${event}&kind=${kind}&q=${encodeURIComponent(text)}${next && entries?.length ? `&before=${entries.at(-1)!.id}` : ''}`)
    entries = next ? [...(entries ?? []), ...l] : l
    more = l.length === 50
  })
  const loadBin = () => run(async () => { bin = await get<Recycled[]>('/api/arr/recycled') })
  const loadBlocked = () => run(async () => { blocked = await get<Blocked[]>('/api/arr/blocklist'); picked = [] })
  void loadHistory()

  const facts = (h: HistoryEntry) => [
    h.data.quality, h.data.size ? bytes(Number(h.data.size)) : '', h.data.indexer && `from ${h.data.indexer}`, h.data.client && `with ${h.data.client}`, h.data.group && `by ${h.data.group}`,
    Array.isArray(h.data.formats) && h.data.formats.length ? `${h.data.formats.join(', ')} (${h.data.score})` : '',
  ].filter(Boolean).join(' · ')
  function show(t: typeof tab) {
    tab = t
    void (t === 'history' ? loadHistory() : t === 'bin' ? loadBin() : loadBlocked())
  }
</script>

<Tabs />
<div class="stack">
  <h1>History</h1>
  <div class="row" role="group" aria-label="Show">
    <button aria-pressed={tab === 'history'} class={{ quiet: tab !== 'history' }} onclick={() => show('history')}>What happened</button>
    <button aria-pressed={tab === 'bin'} class={{ quiet: tab !== 'bin' }} onclick={() => show('bin')}>Recycle bin</button>
    <button aria-pressed={tab === 'blocked'} class={{ quiet: tab !== 'blocked' }} onclick={() => show('blocked')}>Blocked releases</button>
  </div>
  {#if error}<p class="error" role="alert">{error}</p>{/if}

  {#if tab === 'history'}
    <form class="row" onsubmit={(e) => { e.preventDefault(); void loadHistory() }}>
    <input class="find" type="search" placeholder="Find a title or release" aria-label="Find a title or release" bind:value={text} onchange={() => loadHistory()} />
    {#if kinds.length > 1}<select class="fit" aria-label="Kind" bind:value={kind} onchange={() => loadHistory()}><option value="">Every kind</option>{#each kinds as k (k.id)}<option value={k.id}>{k.name}</option>{/each}</select>{/if}
    <select class="fit" aria-label="Only show" bind:value={event} onchange={() => loadHistory()}>
      <option value="">Everything</option>{#each ['grabbed', 'imported', 'failed', 'removed', 'deleted', 'renamed'] as e (e)}<option value={e}>{eventName(e)}</option>{/each}
    </select>
    </form>
    {#if entries}
      <div class="panel"><ul class="list">
        {#each entries as h (h.id)}
          <li><div class="grow">
            <span><strong>{#if h.titleId}<a href="/arr/title/{h.titleId}">{h.title}</a>{:else}{h.title}{/if}</strong></span>
            <small class={h.event === 'failed' ? 'warn' : 'muted'}>{[eventName(h.event), h.data.reason].filter(Boolean).join('. ')}</small>
            <small class="muted break">{h.name}</small>
            {#if open === h.id}<small class="muted break">{facts(h)}</small>{/if}
            {#if failing === h.id}<span class="row"><span>Was this a bad release? It is blocked, and another one is looked for. Your file stays until the new one is in.</span><button class="danger" disabled={busy} onclick={() => run(async () => { await api('POST', `/api/arr/history/${h.id}/failed`); failing = null; await loadHistory() })}>Yes, look for another</button><button class="quiet" onclick={() => (failing = null)}>Cancel</button></span>{/if}
          </div><small class="muted">{when(h.at)}</small>
          {#if facts(h)}<button class="quiet" aria-expanded={open === h.id} onclick={() => (open = open === h.id ? null : h.id)}>Details</button>{/if}
          {#if h.event === 'grabbed' && h.titleId}<button class="quiet" onclick={() => (failing = h.id)}>It was bad…</button>{/if}</li>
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
    {#if blocked.length > 1}<div class="row">
      {#if picked.length}<button disabled={busy} onclick={() => run(async () => { for (const id of picked) await api('DELETE', `/api/arr/blocklist/${id}`); await loadBlocked() })}>Allow {picked.length} again</button>{/if}
      <button disabled={busy} onclick={() => run(async () => { await api('DELETE', '/api/arr/blocklist/0'); await loadBlocked() })}>Allow all of them again</button></div>{/if}
    <div class="panel"><ul class="list">
      {#each blocked as b (b.id)}
        <li><input type="checkbox" aria-label="Select {b.name}" value={b.id} bind:group={picked} /><div class="grow"><strong class="break">{b.name}</strong><small class="muted">{[b.title, b.reason, when(b.at)].filter(Boolean).join(' · ')}</small></div>
          <button disabled={busy} onclick={() => run(async () => { await api('DELETE', `/api/arr/blocklist/${b.id}`); await loadBlocked() })}>Allow again</button></li>
      {:else}<li><p class="muted">No release is blocked. When a download fails, that release lands here so it is not tried again.</p></li>{/each}
    </ul></div>
  {/if}
</div>

<style>
  .grow { flex: 1; min-width: 0; display: grid; gap: 2px; }
  .find { flex: 1 1 200px; max-width: 360px; }
  .list > li { flex-wrap: wrap; }
  .fit { width: auto; justify-self: start; }
  .warn { color: var(--accent); }
</style>
