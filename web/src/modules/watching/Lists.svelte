<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { app } from '../../lib/app.svelte'
  import { go } from '../../lib/router.svelte'
  import type { List } from './api'

  let lists = $state<List[] | null>(null)
  let name = $state('')
  let kind = $state<List['kind']>('playlist')
  let error = $state('')
  const load = () => get<List[]>('/api/watching/lists').then((l) => (lists = l), (e) => (error = message(e)))
  void load()

  async function create(e: Event) {
    e.preventDefault()
    try {
      const l = await api<List>('POST', '/api/watching/lists', { name, kind })
      go(`/watching/lists/${l.id}`)
    } catch (e) { error = message(e) }
  }
</script>

<div class="stack">
  <div class="row spread"><h1>Lists</h1><a class="button" href="/watching/history">Your history</a></div>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  <form class="row" onsubmit={create}>
    <input placeholder="Name of a new list" aria-label="Name of a new list" bind:value={name} required />
    {#if app.user?.role === 'admin'}
      <select aria-label="Kind" bind:value={kind}><option value="playlist">Playlist, only yours</option><option value="collection">Collection, for everyone</option></select>
    {/if}
    <button class="primary">Make list</button>
  </form>
  {#if lists && !lists.length}<p class="muted">No lists yet. Make one here, then add titles from their own pages or with “Choose titles” in a library. To make one that fills itself, filter a library and press “Save as a list”.</p>{/if}
  <ul class="list">
    {#each lists ?? [] as l (l.id)}
      <li><a href="/watching/lists/{l.id}"><strong>{l.name}</strong></a><span class="muted">{l.kind === 'collection' ? 'Collection' : 'Playlist'}{l.rules ? ', fills itself' : ''} · {l.count} {l.count === 1 ? 'title' : 'titles'}</span></li>
    {/each}
  </ul>
</div>

<style>
  input { flex: 1 1 220px; width: auto; }
  select { width: auto; }
</style>
