<script lang="ts">
  import { onMount } from 'svelte'
  import { api, get, message } from '../../lib/api'
  import { go } from '../../lib/router.svelte'
  import type { Source } from './api'

  let { start = '' }: { start?: string } = $props()
  type Found = { id: string; title: string; channel: string; seconds: number }
  // svelte-ignore state_referenced_locally
  let term = $state(start)
  let found = $state<Found[] | null>(null)
  let busy = $state(false)
  let error = $state('')

  async function search(e?: SubmitEvent) {
    e?.preventDefault()
    if (!term.trim()) return
    busy = true
    error = ''
    try { found = await get<Found[]>(`/api/youtube/search?q=${encodeURIComponent(term.trim())}`) } catch (e) { error = message(e) }
    busy = false
  }
  async function save(id: string) {
    busy = true
    error = ''
    try {
      const s = await api<Source>('POST', '/api/youtube/sources', { url: `https://www.youtube.com/watch?v=${id}`, kids: false })
      found = null
      go(`/youtube?source=${s.id}`)
    } catch (e) { error = message(e) }
    busy = false
  }
  const length = (s: number) => (s ? `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}` : '')
  onMount(() => { if (term) void search() })
</script>

<form class="row" onsubmit={search}>
  <input class="grow" type="search" aria-label="Search YouTube" placeholder="Search YouTube" bind:value={term} />
  <button disabled={busy || !term.trim()}>{busy ? 'Looking…' : 'Search'}</button>
</form>
{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if found}
  <ul class="list">
    {#each found as v (v.id)}
      <li>
        <div class="grow"><a href="https://www.youtube.com/watch?v={v.id}" target="_blank" rel="noreferrer">{v.title}</a><small class="muted">{[v.channel, length(v.seconds)].filter(Boolean).join(' · ')}</small></div>
        <button disabled={busy} onclick={() => save(v.id)}>Save</button>
      </li>
    {:else}<li class="muted">Nothing found.</li>{/each}
  </ul>
{/if}

<style>
  .grow { flex: 1 1 200px; min-width: 0; display: grid; width: auto; }
</style>
