<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { bytes } from '../../lib/format'
  import { code, type Found, type Grab, type ImportView, type Kind, type Overview, type Unit } from './types'

  let { grab, done }: { grab: Grab; done: () => void } = $props()
  let view = $state<ImportView | null>(null)
  let kind = $state<Kind>()
  let use = $state<string[]>([])
  let busy = $state(false)
  let error = $state('')

  // One of these is made for each download.
  // svelte-ignore state_referenced_locally
  const { id } = grab
  Promise.all([get<ImportView>(`/api/arr/queue/${id}/files`), get<Overview>('/api/arr/overview')]).then(([v, o]) => {
    view = v
    // svelte-ignore state_referenced_locally
    kind = o.kinds.find((k) => k.id === grab.kind)
    use = v.files.filter((f) => f.units.length).map((f) => f.path)
  }, (e) => (error = message(e)))

  async function send(files: Found[]) {
    busy = true
    error = ''
    try { await api('POST', `/api/arr/queue/${id}/import`, { files: files.map(({ path, units, quality }) => ({ path, units, quality })) }); done() } catch (e) { error = message(e) }
    busy = false
  }
  const name = (u: Unit) => (kind?.unit === 'episode' ? `${code(u)} ${u.title}` : u.title || grab.label)
</script>

<div class="stack fix">
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if view}
    {#if view.error}<p class="warn">{view.error}</p>{/if}
    {#each view.files as f, i (f.path)}
      <fieldset>
        <label class="check"><input type="checkbox" value={f.path} bind:group={use} /><span class="break">{f.name} <small class="muted">{bytes(f.size)}</small></span></label>
        {#if f.problem}<p class="warn">{f.problem}</p>{/if}
        {#if use.includes(f.path)}
          <div class="pair">
            {#if !kind?.single}
              <label>{kind?.unit === 'episode' ? 'Episode' : `Which ${kind?.unit ?? 'part'}`}
                <select value={f.units[0] ?? ''} onchange={(e) => (view!.files[i].units = [Number(e.currentTarget.value)])}>
                  <option value="" disabled>Choose one</option>{#each view.units as u (u.id)}<option value={u.id}>{name(u)}</option>{/each}
                </select>{#if f.units.length > 1}<small class="muted">It holds {f.units.length} of them. Choosing one changes that.</small>{/if}</label>
            {/if}
            <label>Quality<select bind:value={view.files[i].quality}>{#each kind?.qualities ?? [] as q (q.name)}<option value={q.name}>{q.name}</option>{/each}</select></label>
          </div>
        {/if}
      </fieldset>
    {/each}
    <div class="row">
      {#if view.files.length}<button class="primary" disabled={busy || !use.length || view.files.some((f) => use.includes(f.path) && !kind?.single && !f.units.length)} onclick={() => send(view!.files.filter((f) => use.includes(f.path)).map((f) => (kind?.single ? { ...f, units: [view!.units[0].id] } : f)))}>Add to the library</button>{/if}
      <button disabled={busy} onclick={() => send([])}>Try again</button>
    </div>
  {:else if !error}<p class="muted">Looking at the files…</p>{/if}
</div>

<style>
  .fix { border-top: 1px solid var(--line); padding-top: 12px; }
  fieldset { border: 0; margin: 0; padding: 0; min-width: 0; }
  .warn { color: var(--accent); }
  .pair { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 220px), 1fr)); gap: 12px; }
</style>
