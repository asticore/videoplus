<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import type { Kind, Quality, Settings } from './types'

  let { kinds }: { kinds: Kind[] } = $props()
  let sizes = $state<Record<string, { min: number; max: number }> | null>(null)
  let error = $state('')
  let said = $state('')
  let busy = $state(false)
  get<Settings>('/api/arr/settings').then((s) => (sizes = s.sizes ?? {}), (e) => (error = message(e)))

  // Movies and shows share their qualities.
  const qualities = $derived([...new Map(kinds.flatMap((k) => k.qualities).filter((q) => q.resolution > 0 || q.minMb || q.maxMb).map((q) => [q.name, q])).values()].reverse())
  const limit = (q: Quality) => sizes?.[q.name] ?? { min: q.minMb, max: q.maxMb }
  const change = (q: Quality, at: 'min' | 'max', v: string) => { sizes![q.name] = { ...limit(q), [at]: Math.max(0, Number(v) || 0) }; said = '' }
  const hours = (mb: number, minutes: number) => `${((mb * minutes) / 1024).toFixed(1)} GB`
  const about = (q: Quality) => {
    const l = limit(q)
    return `A 2 hour movie: ${hours(l.min, 120)} to ${l.max ? hours(l.max, 120) : 'any size'}. A 45 minute episode: ${hours(l.min, 45)} to ${l.max ? hours(l.max, 45) : 'any size'}`
  }
  async function save(e: SubmitEvent) {
    e.preventDefault()
    busy = true
    error = said = ''
    try {
      // Read the settings again, so that a change made elsewhere is kept.
      const now = await get<Settings>('/api/arr/settings')
      sizes = (await api<Settings>('PUT', '/api/arr/settings', { ...now, sizes })).sizes
      said = 'Saved.'
    } catch (e) { error = message(e) }
    busy = false
  }
</script>

{#if sizes && qualities.length}
  <form class="stack" onsubmit={save}>
    <ul class="list">
      {#each qualities as q (q.name)}
        <li>
          <div class="grow"><strong>{q.name}</strong><small class="muted">{about(q)}</small></div>
          <label>Smallest<input type="number" min="0" step="any" value={limit(q).min} onchange={(e) => change(q, 'min', e.currentTarget.value)} /></label>
          <label>Largest<input type="number" min="0" step="any" value={limit(q).max} onchange={(e) => change(q, 'max', e.currentTarget.value)} /></label>
          <button type="button" class="quiet" disabled={!sizes[q.name]} aria-label="Use the usual limits of {q.name}" onclick={() => { delete sizes![q.name]; said = '' }}>Reset</button>
        </li>
      {/each}
    </ul>
    {#if error}<p class="error" role="alert">{error}</p>{/if}
    <div class="row"><button class="primary" disabled={busy}>Save</button><button type="button" disabled={!Object.keys(sizes).length} onclick={() => { sizes = {}; said = '' }}>Reset all</button>{#if said}<span role="status">{said}</span>{/if}</div>
  </form>
{:else if error}<p class="error" role="alert">{error}</p>{/if}

<style>
  .grow { flex: 1; min-width: 200px; display: grid; gap: 2px; }
  label { width: 110px; }
  li { flex-wrap: wrap; }
</style>
