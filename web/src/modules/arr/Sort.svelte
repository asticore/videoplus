<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { app, onUpdate } from '../../lib/app.svelte'
  import { bytes, when } from '../../lib/format'
  import Tabs from './Tabs.svelte'
  import type { SortBatch, SortPlan } from './types'

  const admin = $derived(app.user?.role === 'admin')
  let path = $state('')
  let how = $state('move')
  let plan = $state<SortPlan | null>(null)
  let picks = $state<Record<string, boolean>>({})
  let renames = $state<SortPlan | null>(null)
  let renamePicks = $state<Record<string, boolean>>({})
  let batches = $state<SortBatch[]>([])
  let error = $state('')
  let said = $state('')
  let busy = $state(false)

  async function loadBatches() {
    try {
      batches = await get<SortBatch[]>('/api/arr/sort')
    } catch (e) { error = message(e) }
  }
  $effect(() => { if (admin) void loadBatches() })
  $effect(() => onUpdate((u) => { if (admin && u.type === 'arr.titles') void loadBatches() }))

  // Files that have no problem start out chosen.
  function chooseAll(p: SortPlan): Record<string, boolean> {
    const sel: Record<string, boolean> = {}
    for (const r of p.rows) sel[r.source] = !r.problem
    return sel
  }

  async function preview(e: SubmitEvent) {
    e.preventDefault()
    busy = true
    error = ''
    said = ''
    try {
      const p = await api<SortPlan>('POST', '/api/arr/sort/preview', { path: path.trim(), how, targets: {} })
      plan = p
      picks = chooseAll(p)
    } catch (err) { error = message(err) }
    busy = false
  }

  async function previewRenames() {
    busy = true
    error = ''
    said = ''
    try {
      const p = await get<SortPlan>('/api/arr/rename/preview')
      renames = p
      renamePicks = chooseAll(p)
    } catch (err) { error = message(err) }
    busy = false
  }

  async function start(p: SortPlan, sel: Record<string, boolean>, done: () => void) {
    const sources = p.rows.filter((r) => !r.problem && sel[r.source]).map((r) => r.source)
    if (!sources.length) {
      error = 'Choose at least one file.'
      return
    }
    busy = true
    error = ''
    said = ''
    try {
      await api('POST', '/api/arr/sort', { id: p.id, sources })
      done()
      said = 'Started. It runs in the background. The result shows under Earlier sorts when it is done.'
      await loadBatches()
    } catch (err) { error = message(err) }
    busy = false
  }

  async function undo(b: SortBatch) {
    if (!confirm('Undo this sort? Files are moved back, and copies or links it made are deleted.')) return
    busy = true
    error = ''
    said = ''
    try {
      await api('POST', `/api/arr/sort/${b.id}/undo`)
      said = 'Put back.'
    } catch (err) { error = message(err) }
    await loadBatches()
    busy = false
  }
</script>

{#snippet table(p: SortPlan, sel: Record<string, boolean>, done: () => void)}
  <p class="muted">{p.rows.filter((r) => !r.problem).length} ready · {p.rows.filter((r) => r.problem).length} need attention</p>
  <ul class="list">
    {#each p.rows as r (r.source)}
      <li>
        <input type="checkbox" checked={sel[r.source] ?? false} disabled={busy || !!r.problem} aria-label="Sort {r.source}" onchange={(e) => (sel[r.source] = e.currentTarget.checked)} />
        <div class="grow">
          <span class="break">{r.source}</span>
          {#if r.problem}
            <small class="bad">{r.problem}</small>
          {:else}
            <small class="break">Goes to: {r.target}</small>
          {/if}
          <small class="muted">{[r.kind, r.label, bytes(r.size), r.sure ? '' : 'Title taken from the name only'].filter(Boolean).join(' · ')}</small>
        </div>
      </li>
    {:else}
      <li><p class="muted">Nothing to change.</p></li>
    {/each}
  </ul>
  {#if p.rows.length}
    <div class="row"><button class="primary" disabled={busy} onclick={() => start(p, sel, done)}>Start</button></div>
  {/if}
{/snippet}

<Tabs />
<div class="stack">
  <h1>Sort</h1>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if said}<p role="status">{said}</p>{/if}

  {#if !admin}
    <p class="muted">Only admins can sort files.</p>
  {:else}
    <form class="panel stack" onsubmit={preview}>
      <h2>Sort a folder</h2>
      <p class="muted">Pick a folder on the main server with messy files. Video Plus shows where each file would go. Nothing moves until you start it.</p>
      <label>Folder on the main server<input bind:value={path} placeholder="/path/to/folder" required /></label>
      <label>What to do
        <select bind:value={how}>
          <option value="move">Move them. They leave the folder</option>
          <option value="copy">Copy them. The originals stay</option>
          <option value="hardlink">Hard link them. No extra space, and the originals stay</option>
        </select>
      </label>
      <div class="row"><button class="primary" disabled={busy || !path.trim()}>{busy ? 'Looking…' : 'Preview'}</button></div>
    </form>

    {#if plan}
      <section class="panel stack">
        <h2>Preview</h2>
        {@render table(plan, picks, () => (plan = null))}
      </section>
    {/if}

    <section class="panel stack">
      <h2>Rename files</h2>
      <p class="muted">Rename the files in your libraries to match your naming settings. Nothing changes until you start it.</p>
      <div class="row"><button disabled={busy} onclick={previewRenames}>Preview renames</button></div>
      {#if renames}
        {@render table(renames, renamePicks, () => (renames = null))}
      {/if}
    </section>

    <section class="panel stack">
      <h2>Earlier sorts</h2>
      {#if !batches.length}<p class="muted">No sorts yet.</p>{/if}
      <ul class="list">
        {#each batches as b (b.id)}
          <li>
            <div class="grow">
              <span>{when(b.id)}</span>
              <small class="muted">{b.files} {b.files === 1 ? 'file' : 'files'}{b.undone ? ' · put back' : ''}</small>
            </div>
            {#if b.undone}
              <span class="muted">Undone</span>
            {:else}
              <button class="quiet" disabled={busy} onclick={() => undo(b)}>Undo</button>
            {/if}
          </li>
        {/each}
      </ul>
    </section>
  {/if}
</div>

<style>
  .grow { flex: 1; min-width: 0; display: grid; gap: 2px; }
  .bad { color: var(--bad); }
  li input { width: 26px; height: 26px; }
</style>
