<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { bytes } from '../../lib/format'
  import Tabs from './Tabs.svelte'
  import { bin, day, label, plural, restore, thumb, type Photo } from './api'

  type Copy = Photo & { name: string; size: number; library: string }
  type Group = { exact: boolean; items: Copy[] }
  let groups = $state<Group[] | null>(null)
  let leave = $state<Record<number, boolean>>({}) // photos to move to the bin
  let error = $state('')
  let busy = $state(false)
  let undone = $state<number[]>([])

  async function load() {
    try {
      const all = await get<Group[]>('/api/photos/similar')
      leave = Object.fromEntries(all.flatMap((g) => g.items.slice(1).map((p) => [p.id, g.exact]))) // only sure ones are ticked
      groups = all
    } catch (e) { error = message(e) }
  }
  void load()
  async function run(fn: () => Promise<unknown>) {
    busy = true
    error = ''
    try { await fn() } catch (e) { error = message(e) }
    busy = false
  }
  const clean = (g: Group) => run(async () => {
    const ids = g.items.filter((p) => leave[p.id]).map((p) => p.id)
    if (!confirm(`Move ${plural(ids.length, 'photo')} to the bin?`)) return
    await bin(ids)
    undone = ids
    groups = groups!.filter((x) => x !== g)
  })
  const keep = (g: Group) => run(async () => {
    await api('POST', '/api/photos/similar/keep', { ids: g.items.map((p) => p.id) })
    groups = groups!.filter((x) => x !== g)
  })
</script>

<Tabs />
<div class="stack">
  <h1>Similar photos</h1>
  <p class="muted">The best one of each group comes first. Ticked photos go to the bin when you say so, where you can still get them back.</p>
  {#if undone.length}<p role="status">{plural(undone.length, 'photo')} moved to the bin. <button onclick={() => run(async () => { await restore(undone); undone = []; await load() })}>Undo</button></p>{/if}
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if !groups && !error}<p class="muted" role="status">Comparing…</p>{:else if groups && !groups.length}<p class="muted">No copies or similar photos were found.</p>{/if}
  {#each groups ?? [] as g (g.items[0].id)}
    {const n = $derived(g.items.filter((p) => leave[p.id]).length)}
    <section class="panel stack">
      <div class="row spread"><h2>{g.exact ? 'Exact copies' : 'Look alike'} · {day(g.items[0].takenAt)}</h2>
        <div class="row"><button class="quiet" disabled={busy} onclick={() => keep(g)}>Keep all</button><button class="danger" disabled={busy || !n || n === g.items.length} onclick={() => clean(g)}>Move {n} to bin</button></div></div>
      <div class="copies">{#each g.items as p, i (p.id)}
        <label class={leave[p.id] ? 'out' : undefined}><img src={thumb(p)} alt={label(p)} loading="lazy" /><span class="check"><input type="checkbox" bind:checked={leave[p.id]} />{i ? 'Move to bin' : 'Best one'}</span>
          <span class="muted small break">{p.name}<br />{p.width} × {p.height} · {bytes(p.size)}<br />{p.library}</span></label>
      {/each}</div>
    </section>
  {/each}
</div>

<style>
  .copies { display: grid; grid-template-columns: repeat(auto-fill, minmax(200px, 1fr)); gap: 16px; }
  label { align-content: start; }
  img { width: 100%; height: 190px; object-fit: contain; background: var(--raised); border-radius: var(--radius); }
  .out img { opacity: 0.45; }
  .check { display: flex; align-items: center; gap: 10px; min-height: 36px; }
  .small { font-size: 0.85rem; }
</style>
