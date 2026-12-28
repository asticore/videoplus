<script lang="ts">
  import { get, message } from '../../lib/api'
  import { app } from '../../lib/app.svelte'
  import { location } from '../../lib/router.svelte'
  import Grid from './Grid.svelte'
  import Tabs from './Tabs.svelte'
  import type { Photo } from './api'

  type Found = { items: Photo[]; ai: boolean; note: string }
  const term = $derived(new URLSearchParams(location.search).get('q') ?? '')
  let found = $state<Found | null>(null)
  let error = $state('')
  $effect(() => {
    const t = term
    found = null
    error = ''
    if (t) get<Found>(`/api/photos/search?text=${encodeURIComponent(t)}`).then((f) => { if (t === term) found = f }).catch((e) => (error = message(e)))
  })
</script>

<Tabs />
<div class="stack">
  <h1>{term ? `“${term}”` : 'Search photos'}</h1>
  {#if error}<p class="error" role="alert">{error}</p>
  {:else if !found && term}<p class="muted" role="status">Searching…</p>
  {:else if found}
    {#if found.note}<p class="muted">{found.note}</p>
    {:else if !found.ai && !found.items.length}<p class="muted">Without AI, search only knows names, places, dates, cameras and descriptions. {app.user?.role === 'admin' ? 'You can turn AI on in Settings, Photos.' : ''}</p>{/if}
    <Grid items={found.items} empty="Nothing was found." />
  {/if}
</div>
