<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { app, onUpdate } from '../../lib/app.svelte'
  import { when } from '../../lib/format'
  import FolderPicker from '../../components/FolderPicker.svelte'
  import Plan from './Plan.svelte'
  import Tabs from './Tabs.svelte'
  import type { Overview, SortBatch, SortPlan } from './types'

  const admin = $derived(app.user?.role === 'admin')
  let path = $state('')
  let how = $state('move')
  let plan = $state<SortPlan | null>(null)
  let renames = $state<SortPlan | null>(null)
  let picking = $state(false)
  let targets = $state<Record<string, string>>({})
  let overview = $state<Overview | null>(null)
  get<Overview>('/api/arr/overview').then((o) => (overview = o), () => {})
  // Kinds with more than one folder have a choice.
  const folders = (kind: string) => overview?.targets.filter((t) => t.kind === kind).flatMap((t) => t.roots) ?? []
  const several = $derived((overview?.kinds ?? []).filter((k) => folders(k.id).length > 1))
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

  async function preview(e: SubmitEvent) {
    e.preventDefault()
    busy = true
    error = ''
    said = ''
    try {
      plan = await api<SortPlan>('POST', '/api/arr/sort/preview', { path: path.trim(), how, targets: Object.fromEntries(Object.entries(targets).filter(([, root]) => root)) })
    } catch (err) { error = message(err) }
    busy = false
  }

  async function previewRenames() {
    busy = true
    error = ''
    said = ''
    try {
      renames = await get<SortPlan>('/api/arr/rename/preview')
    } catch (err) { error = message(err) }
    busy = false
  }

  async function started() {
    plan = renames = null
    error = ''
    said = 'Started. It runs in the background. The result shows under Earlier sorts when it is done.'
    await loadBatches()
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
      {#if picking}<FolderPicker choose={(f) => { path = f.path; picking = false }} cancel={() => (picking = false)} />{:else}<div><button type="button" onclick={() => (picking = true)}>Browse…</button></div>{/if}
      <label>What to do
        <select bind:value={how}>
          <option value="move">Move them. They leave the folder</option>
          <option value="copy">Copy them. The originals stay</option>
          <option value="hardlink">Hard link them. No extra space, and the originals stay</option>
        </select>
      </label>
      {#each several as k (k.id)}<label>New {k.name.toLowerCase()} go to<select bind:value={() => targets[k.id] ?? '', (v) => (targets[k.id] = v)}><option value="">The usual folder</option>{#each folders(k.id) as f (f)}<option value={f}>{f}</option>{/each}</select></label>{/each}
      <div class="row"><button class="primary" disabled={busy || !path.trim()}>{busy ? 'Looking…' : 'Preview'}</button></div>
    </form>

    {#if plan}
      <section class="panel stack">
        <h2>Preview</h2>
        {#key plan.id}<Plan {plan} fix done={started} close={() => (plan = null)} />{/key}
      </section>
    {/if}

    <section class="panel stack">
      <h2>Rename files</h2>
      <p class="muted">Rename the files in your libraries to match your naming settings. Nothing changes until you start it. To rename only some titles, choose them under Following with Select.</p>
      <div class="row"><button disabled={busy} onclick={previewRenames}>Preview renames</button></div>
      {#if renames}
        {#key renames.id}<Plan plan={renames} done={started} close={() => (renames = null)} />{/key}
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
</style>
