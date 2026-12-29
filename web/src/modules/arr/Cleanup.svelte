<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import Docs from './Docs.svelte'
  import type { CleanupRule, Leaving, Overview } from './types'

  const actions: Record<string, string> = {
    delete: 'Delete the files and the title',
    files: 'Delete the files, and keep the title',
    unfollow: 'Stop following it, and keep the files',
  }
  // Each condition: its label, and what its value is. "" means it has no value.
  const fields: Record<string, [string, string]> = {
    watched: ['Everyone watched it, and the last watch was long ago', 'Days'],
    never: ['Nobody started it, and it has been here a long time', 'Days'],
    idle: ['Nobody watched any of it for a long time', 'Days'],
    added: ['It has been here a long time', 'Days'],
    larger: ['It is larger than', 'Gigabytes'],
    scored: ['Its score is below', 'Out of 10'],
    older: ['It was made before the year', 'Year'],
    tag: ['It has the tag', 'Tag'],
    nottag: ['It does not have the tag', 'Tag'],
    unrequested: ['Nobody asked for it', ''],
    ended: ['The show has ended', ''],
  }

  let overview = $state<Overview | null>(null)
  let leaving = $state<Leaving[]>([])
  let previewed = $state<Leaving[] | null>(null)
  let previewError = $state('')
  let error = $state('')
  let busy = $state(false)

  const kinds = $derived(overview?.kinds ?? [])
  const kindName = (id: string) => kinds.find((k) => k.id === id)?.name ?? id
  const newRule = (): CleanupRule => ({
    id: 0, name: '', enabled: true, kind: kinds[0]?.id ?? 'movies', conditions: [{ field: 'watched', value: '' }], action: 'files', days: 14,
  })

  get<Overview>('/api/arr/overview').then((o) => (overview = o), (e) => (error = message(e)))

  async function loadLeaving() {
    leaving = await get<Leaving[]>('/api/arr/leaving')
  }
  function refreshLeaving() {
    loadLeaving().catch((e) => (error = message(e)))
  }

  async function preview(c: CleanupRule) {
    busy = true
    previewError = ''
    try {
      previewed = await api<Leaving[]>('POST', '/api/arr/cleanups/preview', c)
    } catch (e) {
      previewed = null
      previewError = message(e)
    }
    busy = false
  }

  // What is due waits here until it is confirmed. "unfollow" removes no files.
  let confirming = $state(false)
  const due = $derived(leaving.filter((x) => !x.keep && x.action !== 'unfollow' && x.at <= Date.now()))

  async function removeDue() {
    busy = true
    error = ''
    try {
      await api('POST', '/api/arr/leaving/remove', due.map((x) => ({ titleId: x.titleId, ruleId: x.ruleId })))
      confirming = false
      await loadLeaving()
    } catch (e) {
      error = message(e)
    }
    busy = false
  }

  async function keep(x: Leaving) {
    busy = true
    error = ''
    try {
      await api('PUT', `/api/arr/leaving/${x.titleId}`, { ruleId: x.ruleId, keep: !x.keep })
      await loadLeaving()
    } catch (e) {
      error = message(e)
    }
    busy = false
  }
</script>

<section class="panel stack">
  <h2>Cleanup rules</h2>
  <p class="muted">A rule removes titles that meet every one of its conditions. A title first shows up on the leaving list, so you can keep it.</p>
  <Docs
    path="cleanups"
    one="a cleanup rule"
    empty="No cleanup rules yet."
    name={(c: CleanupRule) => c.name}
    detail={(c) => [c.enabled ? '' : 'Switched off', actions[c.action] ?? '', kindName(c.kind), `${c.conditions.length} ${c.conditions.length === 1 ? 'condition' : 'conditions'}`].filter(Boolean).join(' · ')}
    blank={newRule}
    changed={refreshLeaving}
  >
    {#snippet form(c)}
      <label>Name<input bind:value={c.name} required /></label>
      <label class="check"><input type="checkbox" bind:checked={c.enabled} />Use this rule</label>
      <div class="pair">
        <label>Kind
          <select bind:value={c.kind}>{#each kinds as k (k.id)}<option value={k.id}>{k.name}</option>{/each}</select>
        </label>
        <label>What it does
          <select bind:value={c.action}>{#each Object.entries(actions) as [id, label] (id)}<option value={id}>{label}</option>{/each}</select>
        </label>
        <label>Show as leaving for, in days
          <input type="number" min="1" max="365" bind:value={c.days} required />
        </label>
      </div>
      <fieldset>
        <legend>Remove when all of these are true</legend>
        <div class="stack">
          {#each c.conditions as cond, i (i)}
            <div class="row">
              <label class="grow">Condition
                <select bind:value={cond.field} onchange={() => { if (!fields[cond.field]?.[1]) cond.value = '' }}>
                  {#each Object.entries(fields) as [id, [label]] (id)}<option value={id}>{label}</option>{/each}
                </select>
              </label>
              {#if fields[cond.field]?.[1]}
                <label>{fields[cond.field][1]}<input bind:value={cond.value} required /></label>
              {/if}
              <button type="button" class="quiet" aria-label="Remove this condition" onclick={() => c.conditions.splice(i, 1)}>Remove</button>
            </div>
          {/each}
        </div>
      </fieldset>
      <div class="row">
        <button type="button" onclick={() => c.conditions.push({ field: 'watched', value: '' })}>Add a condition</button>
        <button type="button" disabled={busy} onclick={() => preview(c)}>{busy ? 'One moment...' : 'Preview'}</button>
      </div>
      {#if previewed}
        <div class="stack">
          <p class="muted">{previewed.length ? `${previewed.length} ${previewed.length === 1 ? 'title' : 'titles'} would leave now. Nothing has been removed.` : 'No titles would leave now.'}</p>
          {#if previewed.length}
            <ul class="list">
              {#each previewed as x (x.titleId)}
                <li><div class="grow"><strong>{x.title}</strong><small class="muted">{x.why}</small></div></li>
              {/each}
            </ul>
          {/if}
        </div>
      {/if}
      {#if previewError}<p class="error" role="alert">{previewError}</p>{/if}
    {/snippet}
  </Docs>
</section>

<section class="panel stack">
  <h2>Leaving</h2>
  <p class="muted">No files are removed until you confirm, from the day shown. Keep a title to take it out.</p>
  {#if leaving.length}
    <ul class="list">
      {#each leaving as x (x.titleId + ':' + x.ruleId)}
        <li>
          <div class="grow">
            <strong>{x.title}</strong>
            <small class="muted">{x.rule} · {actions[x.action] ?? x.action} · due {new Date(x.at).toLocaleDateString()}{x.keep ? ' · Kept' : ''}</small>
            <small class="muted">{x.why}</small>
          </div>
          <button aria-label="{x.keep ? 'Undo keep' : 'Keep'} {x.title}" disabled={busy} onclick={() => keep(x)}>{x.keep ? 'Undo keep' : 'Keep'}</button>
        </li>
      {/each}
    </ul>
  {:else}
    <p class="muted">No titles are leaving.</p>
  {/if}
  {#if due.length}
    {#if confirming}
      <p role="alert">Remove {due.map((x) => x.title).join(', ')}? The files move to the recycle bin.</p>
      <div class="row"><button class="danger" disabled={busy} onclick={removeDue}>Remove them</button><button class="quiet" onclick={() => (confirming = false)}>Cancel</button></div>
    {:else}<div><button onclick={() => (confirming = true)}>Remove {due.length} due {due.length === 1 ? 'title' : 'titles'}…</button></div>{/if}
  {/if}
  {#if error}<p class="error" role="alert">{error}</p>{/if}
</section>

<style>
  .grow { flex: 1; min-width: 0; display: grid; gap: 2px; }
  .pair { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 200px), 1fr)); gap: 16px; align-items: end; }
  fieldset { border: 0; margin: 0; padding: 0; min-width: 0; }
  legend { padding: 0; margin-bottom: 4px; }
</style>
