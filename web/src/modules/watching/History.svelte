<script lang="ts">
  import { get, message } from '../../lib/api'
  import { app } from '../../lib/app.svelte'
  import { duration, when } from '../../lib/format'
  import type { Play } from './api'

  const admin = app.user?.role === 'admin'
  let who = $state('')
  let people = $state<{ id: number; name: string }[]>([])
  let find = $state('')
  let plays = $state<Play[] | null>(null)
  let error = $state('')
  const shown = $derived(plays?.filter((p) => p.title.toLowerCase().includes(find.trim().toLowerCase())))

  function load() {
    plays = null
    error = ''
    get<Play[]>(`/api/watching/history${who && `?user=${who}`}`).then((p) => (plays = p), (e) => (error = message(e)))
  }
  if (admin) get<{ id: number; name: string }[]>('/api/users').then((u) => (people = u.filter((x) => x.id !== app.user?.id)), (e) => (error = message(e)))
  load()
</script>

<div class="stack">
  <h1>{who ? 'View history' : 'Your history'}</h1>
  <div class="row">
    {#if admin}
      <label>Whose <select bind:value={who} onchange={load}><option value="">Mine</option><option value="all">Everyone</option>{#each people as p (p.id)}<option value={String(p.id)}>{p.name}</option>{/each}</select></label>
    {/if}
    <label>Find a title <input type="search" bind:value={find} /></label>
  </div>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if shown && !shown.length}<p class="muted">{find ? 'Nothing found.' : 'Nothing watched yet.'}</p>{/if}
  <ul class="list">
    {#each shown ?? [] as p (p.user + '-' + p.itemId + '-' + p.startedAt)}
      <li><a class="break" href="/item/{p.itemId}">{p.title}</a><span class="muted">{who ? `${p.user} · ` : ''}{when(p.updatedAt)} · {duration(p.watchedMs)}</span></li>
    {/each}
  </ul>
</div>
