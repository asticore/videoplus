<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { bytes, duration, when } from '../../lib/format'
  import type { Stats, Total } from './api'

  let days = $state(30)
  let stats = $state<Stats | null>(null)
  let detect = $state(false)
  let error = $state('')
  const load = () => get<Stats>(`/api/watching/stats?days=${days}`).then((s) => (stats = s), (e) => (error = message(e)))
  $effect(() => {
    void load()
    const timer = setInterval(load, 15000)
    return () => clearInterval(timer)
  })
  get<{ detect: boolean }>('/api/watching/settings').then((s) => (detect = s.detect), () => {})
  async function save() {
    try { await api('PUT', '/api/watching/settings', { detect }) } catch (e) { error = message(e) }
  }
  const most = $derived(Math.max(1, ...(stats?.days ?? []).map((d) => d.watchedMs)))
</script>

{#snippet totals(title: string, rows: Total[])}
  <h2>{title}</h2>
  <ul class="list">
    {#each rows as r (r.name)}<li><span class="break">{r.name}</span><span class="muted">{r.plays} {r.plays === 1 ? 'play' : 'plays'} · {duration(r.watchedMs)} · {bytes(r.bytes)}</span></li>{/each}
  </ul>
{/snippet}

{#if error}<p class="error" role="alert">{error}</p>{/if}
<label class="check"><input type="checkbox" bind:checked={detect} onchange={save} /> Find intros and credits by comparing the sound of episodes. It runs in the background and uses a lot of processor, so it is off until you turn it on.</label>
<label>Period<select bind:value={days}><option value={7}>Last 7 days</option><option value={30}>Last 30 days</option><option value={365}>Last year</option></select></label>
{#if stats}
  <h2>Watching now</h2>
  {#if !stats.now.length}<p class="muted">Nobody is watching.</p>{/if}
  <ul class="list">
    {#each stats.now as p (p.user)}<li><span class="break"><strong>{p.user}</strong> · {p.title}</span><span class="muted">{p.length ? `${Math.round((p.position / p.length) * 100)}%` : ''}</span></li>{/each}
  </ul>
  {#if stats.days.length}
    <h2>Time watched each day</h2>
    <div class="days">{#each stats.days as d (d.name)}<i style:height="{(d.watchedMs / most) * 100}%" title="{d.name}: {duration(d.watchedMs)}"></i>{/each}</div>
  {/if}
  {@render totals('People', stats.people)}
  {@render totals('Most watched', stats.titles)}
  <p class="muted">Data sizes are estimates, worked out from each file’s size and the time watched.</p>
  <h2>Recent</h2>
  <p><a href="/watching/history">See all view history</a></p>
  <ul class="list">
    {#each stats.recent as p (p.user + p.itemId + '-' + p.startedAt)}<li><span class="break">{p.user} · {p.title}</span><span class="muted">{when(p.updatedAt)} · {duration(p.watchedMs)}</span></li>{/each}
  </ul>
{/if}

<style>
  .days { display: flex; align-items: flex-end; gap: 2px; height: 96px; }
  .days i { flex: 1; max-width: 24px; min-height: 2px; background: var(--accent); border-radius: 2px 2px 0 0; }
</style>
