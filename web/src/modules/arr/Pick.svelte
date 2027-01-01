<script lang="ts">
  import { get, message } from '../../lib/api'
  import Poster from './Poster.svelte'
  import type { Lookup } from './types'

  /** Finds a title in the details services, to say what something is. */
  let { kind, term: first, pick, close, known = false }: { kind: string; term: string; pick: (l: Lookup) => void; close: () => void; known?: boolean } = $props()
  // svelte-ignore state_referenced_locally
  let term = $state(first)
  let found = $state<Lookup[] | null>(null)
  let error = $state('')
  let busy = $state(false)

  async function look(e?: SubmitEvent) {
    e?.preventDefault()
    if (!term.trim()) return
    busy = true
    error = ''
    try { found = await get<Lookup[]>(`/api/arr/lookup?kind=${kind}&term=${encodeURIComponent(term.trim())}`) } catch (e) { error = message(e) }
    busy = false
  }
  void look()
</script>

<section class="stack">
  <form class="row" onsubmit={look}>
    <input type="search" aria-label="Name or id" placeholder="Name, or an id such as tmdb:603" bind:value={term} />
    <button disabled={busy || !term.trim()}>{busy ? 'Looking…' : 'Find'}</button>
    <button type="button" class="quiet" onclick={close}>Cancel</button>
  </form>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  <ul>
    {#each found ?? [] as l (JSON.stringify(l.ids))}
      <li><button type="button" disabled={!known && !!l.titleId} onclick={() => pick(l)}>
        <Poster src={l.poster} title={l.title} />
        <span><strong>{l.title}{l.year ? ` (${l.year})` : ''}</strong><small class="muted">{[l.by, l.network, l.status].filter(Boolean).join(' · ')}</small>{#if l.titleId}<small>You already follow this</small>{/if}</span>
      </button></li>
    {:else}{#if found}<li><p class="muted">Nothing was found. Try another spelling, or an id such as tmdb:603 or tt0133093.</p></li>{/if}{/each}
  </ul>
</section>

<style>
  input { flex: 1; min-width: 200px; }
  ul { list-style: none; margin: 0; padding: 0; display: grid; grid-template-columns: repeat(auto-fill, minmax(min(100%, 280px), 1fr)); gap: 8px; max-height: 480px; overflow: auto; }
  li button { display: grid; grid-template-columns: 52px minmax(0, 1fr); gap: 12px; width: 100%; height: 100%; padding: 8px; text-align: left; white-space: normal; align-items: center; }
  li span { display: grid; gap: 2px; }
</style>
