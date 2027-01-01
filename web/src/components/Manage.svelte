<script lang="ts">
  import { api, get, message } from '../lib/api'
  import { app, isOn } from '../lib/app.svelte'
  import type { Chosen } from '../lib/chosen.svelte'
  import EditMany from './EditMany.svelte'
  import RemoveMany from './RemoveMany.svelte'
  import RenameMany from './RenameMany.svelte'
  import RetagMany from './RetagMany.svelte'

  /**
   * The bar for changing many titles at once. kind is the kind of library, all
   * returns every id that matches the filters, and changed runs after a change.
   */
  let { chosen, kind, all, changed, lists = true }: { chosen: Chosen; kind: string; all: () => Promise<number[]>; changed: () => void; lists?: boolean } = $props()

  const admin = $derived(app.user?.role === 'admin')
  const video = $derived(['movies', 'tv', 'anime', 'adult'].includes(kind))
  // Who looks these kinds up online.
  const source = $derived(({ movies: 'metadata', tv: 'metadata', anime: 'metadata', music: 'music', games: 'games' } as Record<string, string>)[kind])
  const ids = $derived([...chosen.ids])
  let tool = $state<'' | 'edit' | 'rename' | 'retag' | 'remove'>('')
  let busy = $state(false)
  let note = $state('')
  let error = $state('')
  type List = { id: number; name: string; kind: string; rules: unknown }
  let have = $state<List[] | null>(null)
  let naming = $state<string | null>(null)
  $effect(() => { if (chosen.on && lists && isOn('watching') && !have) get<List[]>('/api/watching/lists').then((l) => (have = l.filter((x) => !x.rules && (admin || x.kind === 'playlist'))), () => {}) })

  async function run(fn: () => Promise<unknown>, done = '') {
    busy = true
    error = note = ''
    try { await fn(); note = done; if (done) changed() } catch (e) { error = message(e) }
    busy = false
  }
  const count = (n: number) => `${n.toLocaleString()} ${n === 1 ? 'title' : 'titles'}`
  const mark = (completed: boolean) => run(() => api('POST', '/api/items/watched', { ids, completed }), `${count(ids.length)} marked as ${completed ? 'watched' : 'not watched'}.`)
  const refresh = (again: boolean) => run(() => api('POST', '/api/items/refresh', { ids, again }), `Looking up ${count(ids.length)}. This goes on by itself and can take a while.`)
  async function toList(id: number, name: string) {
    await run(async () => {
      for (let i = 0; i < ids.length; i += 2000) await api('POST', `/api/watching/lists/${id}/items`, { items: ids.slice(i, i + 2000) })
    }, `Added to ${name}.`)
  }
  async function newList(e: SubmitEvent) {
    e.preventDefault()
    const name = naming!
    naming = null
    await run(async () => {
      const l = await api<List>('POST', '/api/watching/lists', { name, kind: 'playlist', rules: null })
      have = [...(have ?? []), l]
      await toList(l.id, l.name)
    })
  }
  function pickList(e: Event & { currentTarget: HTMLSelectElement }) {
    const v = e.currentTarget.value
    e.currentTarget.value = ''
    if (v === 'new') naming = ''
    else void toList(Number(v), have!.find((l) => l.id === Number(v))!.name)
  }
  const close = (did: boolean) => { tool = ''; if (did) changed() }
</script>

<svelte:window onkeydown={(e) => { if (e.key === 'Escape' && chosen.on && !tool) chosen.stop() }} />
{#if chosen.on}
  <section class="bar panel" aria-label="Change the chosen titles">
    <div class="row">
      <strong role="status">{count(ids.length)} chosen</strong>
      <button class="quiet" disabled={busy} onclick={() => run(async () => { for (const id of await all()) chosen.ids.add(id) })}>Choose all</button>
      {#if ids.length}<button class="quiet" onclick={() => chosen.ids.clear()}>Choose none</button>{/if}
      <span class="gap"></span>
      {#if ids.length && !tool}
        {#if video}<button disabled={busy} onclick={() => mark(true)}>Watched</button><button disabled={busy} onclick={() => mark(false)}>Not watched</button>{/if}
        {#if have}
          <select aria-label="Add to a list" disabled={busy} onchange={pickList}>
            <option value="">Add to list</option>{#each have as l (l.id)}<option value={l.id}>{l.name}</option>{/each}<option value="new">New list…</option>
          </select>
        {/if}
        {#if admin}
          <button onclick={() => (tool = 'edit')}>Edit</button>
          {#if source && isOn(source)}
            <button disabled={busy} title="Fetch the newest details and pictures" onclick={() => refresh(false)}>Refresh details</button>
            <button disabled={busy} title="Forget what they were matched with and look for them anew" onclick={() => refresh(true)}>Match again</button>
          {/if}
          {#if kind !== 'games'}<button onclick={() => (tool = 'rename')}>Rename files</button>{/if}
          {#if kind === 'music'}<button title="Write the titles, artists and albums shown here into the files" onclick={() => (tool = 'retag')}>Write tags</button>{/if}
          <button class="danger" onclick={() => (tool = 'remove')}>Remove files</button>
        {/if}
      {/if}
      <button class="primary" onclick={() => { chosen.stop(); note = ''; tool = '' }}>Done</button>
    </div>
    {#if !ids.length}<p class="muted">Choose titles below. Hold Shift to choose everything between two.</p>{/if}
    {#if naming !== null}
      <form class="row" onsubmit={newList}><input aria-label="Name of the new list" placeholder="Name of the new list" required bind:value={naming} /><button class="primary">Make list</button><button type="button" class="quiet" onclick={() => (naming = null)}>Cancel</button></form>
    {/if}
    {#if note}<p role="status">{note}</p>{/if}
    {#if error}<p class="error" role="alert">{error}</p>{/if}
    {#if tool === 'edit'}<EditMany {ids} {video} done={close} />
    {:else if tool === 'rename'}<RenameMany {ids} {kind} done={close} />
    {:else if tool === 'retag'}<RetagMany {ids} done={close} />
    {:else if tool === 'remove'}<RemoveMany {ids} done={(did) => { if (did) chosen.ids.clear(); close(did) }} />{/if}
  </section>
{/if}

<style>
  .bar { position: sticky; top: 8px; z-index: 5; display: grid; gap: 12px; padding: 12px 16px; max-height: calc(100vh - 16px); overflow: auto; box-shadow: 0 8px 32px #0006; }
  .row { gap: 8px; }
  .gap { flex: 1; }
  select { width: auto; max-width: 180px; }
  input { width: auto; flex: 0 1 260px; }
</style>
