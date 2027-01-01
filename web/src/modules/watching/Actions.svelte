<script lang="ts">
  import { api, get, message, type ItemDetail } from '../../lib/api'
  import { app } from '../../lib/app.svelte'
  import { bytes } from '../../lib/format'
  import { inApp } from '../../lib/native'
  import { go } from '../../lib/router.svelte'
  import type { Extras, List, Mine } from './api'

  let { item }: { item: ItemDetail } = $props()
  let mine = $state<Mine | null>(null)
  let lists = $state<List[]>([])
  let extras = $state<Extras | null>(null)
  let playing = $state('')
  let note = $state('')
  let error = $state('')
  let sound = $state(localStorage.getItem('theme') === 'on')

  const path = $derived(`/api/watching/items/${item.id}`)
  const loadMine = () => get<Mine>(path).then((m) => (mine = m), (e) => (error = message(e)))
  $effect(() => {
    void loadMine()
    get<Extras>(path + '/extras').then((x) => (extras = x), () => {})
    get<List[]>('/api/watching/lists').then((l) => (lists = l.filter((x) => !x.rules)), () => {})
  })

  async function send(method: 'PUT' | 'POST' | 'DELETE', to: string, body?: unknown) {
    error = note = ''
    try { await api(method, to, body); await loadMine() } catch (e) { error = message(e) }
  }
  async function toList(e: Event & { currentTarget: HTMLSelectElement }) {
    const id = Number(e.currentTarget.value)
    e.currentTarget.value = ''
    await send(mine!.lists.includes(id) ? 'DELETE' : 'PUT', `/api/watching/lists/${id}/items/${item.id}`)
  }
  async function smaller(e: Event & { currentTarget: HTMLSelectElement }) {
    const height = Number(e.currentTarget.value)
    e.currentTarget.value = ''
    await send('POST', '/api/watching/copies', { itemId: item.id, height })
    if (!error) go('/watching/offline')
  }
  function theme() {
    sound = !sound
    localStorage.setItem('theme', sound ? 'on' : 'off')
  }
</script>

{#if mine}
  <div class="row">
    <button onclick={() => send('PUT', path, { watchlist: !mine!.watchlist })} aria-pressed={mine.watchlist}>{mine.watchlist ? 'On your watchlist ✓' : 'Add to watchlist'}</button>
    <select aria-label="Your rating" value={mine.rating} onchange={(e) => send('PUT', path, { rating: Number(e.currentTarget.value) })}>
      <option value={0}>Rate</option>{#each [10, 9, 8, 7, 6, 5, 4, 3, 2, 1] as n (n)}<option value={n}>★ {n}/10</option>{/each}
    </select>
    {#if lists.length}
      <select aria-label="Add to list" onchange={toList}>
        <option value="">Add to list</option>
        {#each lists as l (l.id)}<option value={l.id}>{mine.lists.includes(l.id) ? '✓ ' : ''}{l.name}</option>{/each}
      </select>
    {/if}
    {#if item.playable && !inApp && item.files.length && !app.user?.limits.noDownloads}
      <a class="button" href="/api/files/{item.files[0].id}/stream?download=1" download={item.files[0].name}>Download ({bytes(item.files[0].size)})</a>
    {/if}
    {#if item.playable && item.files[0]?.probe.video}
      <select aria-label="Make a smaller copy" onchange={smaller}>
        <option value="">Smaller copy</option><option value="1080">1080p</option><option value="720">720p</option><option value="480">480p</option>
      </select>
    {/if}
    {#if item.files.length > 1}
      <select aria-label="Play a version" onchange={(e) => go(`/watch/${item.id}?file=${e.currentTarget.value}`)}>
        <option value="">Play version</option>{#each item.files as f (f.id)}<option value={f.id}>{f.name}</option>{/each}
      </select>
    {/if}
    {#if extras?.theme}<button onclick={theme} aria-pressed={sound}>{sound ? 'Theme music on' : 'Theme music off'}</button>{/if}
  </div>
{/if}
{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if note}<p class="muted" role="status">{note}</p>{/if}
{#if extras?.videos.length}
  <div class="row">
    {#each extras.videos as v (v.url)}<button onclick={() => (playing = v.url)}>{v.kind === 'trailer' ? 'Trailer' : 'Extra'}: {v.name}</button>{/each}
  </div>
{/if}
{#if playing}
  <div class="stack">
    <!-- svelte-ignore a11y_media_has_caption, a11y_autoplay -->
    <video src={playing} controls autoplay playsinline onerror={() => (error = 'This browser cannot play that file.')}></video>
    <button onclick={() => (playing = '')}>Close</button>
  </div>
{:else if sound && extras?.theme}
  <!-- svelte-ignore a11y_autoplay -->
  <audio src={extras.theme} autoplay loop onloadedmetadata={(e) => (e.currentTarget.volume = 0.3)}></audio>
{/if}

<style>
  select { width: auto; max-width: 220px; }
  video { width: 100%; max-width: 720px; border-radius: var(--radius); background: #000; }
</style>
