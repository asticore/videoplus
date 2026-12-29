<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import Dialog from './Dialog.svelte'
  import PlacePicker from './PlacePicker.svelte'
  import { bin as toBin, favorite, plural, restore, type Album, type Photo } from './api'

  /** What can be done with the photos that were chosen. */
  let { photos, album, bin, done }:
    { photos: Photo[]; album?: { id: number; canAdd: boolean; rule: unknown }; bin: boolean; done: (gone: number[], binned?: boolean) => void } = $props()

  const ids = $derived(photos.map((p) => p.id))
  let open = $state<'' | 'album' | 'place' | 'date' | 'delete'>('')
  let albums = $state<Album[]>([])
  let name = $state('')
  let hours = $state(0)
  let error = $state('')
  let busy = $state(false)

  async function run(fn: () => Promise<unknown>, gone: number[] = [], binned = false) {
    busy = true
    error = ''
    try { await fn(); open = ''; done(gone, binned) } catch (e) { error = message(e) }
    busy = false
  }
  async function pickAlbum() {
    open = 'album'
    try { albums = (await get<Album[]>('/api/photos/albums')).filter((a) => a.canAdd && !a.rule) } catch (e) { error = message(e) }
  }
  function create(e: SubmitEvent) {
    e.preventDefault()
    void run(() => api('POST', '/api/photos/albums', { name, ids }))
  }
</script>

<div class="actions panel" role="region" aria-label="Chosen photos">
  <strong>{photos.length ? plural(photos.length, 'chosen', 'chosen') : 'Choose photos above'}</strong>
  {#if photos.length}
    {#if bin}
      <button disabled={busy} onclick={() => run(() => restore(ids), ids)}>Put back</button>
      <button class="danger" disabled={busy} onclick={() => (open = 'delete')}>Delete for good</button>
    {:else}
      <button disabled={busy} onclick={() => run(() => favorite(ids, !photos.every((p) => p.favorite)))}>{photos.every((p) => p.favorite) ? 'Not a favorite' : 'Favorite'}</button>
      <button disabled={busy} onclick={pickAlbum}>Add to album</button>
      {#if album?.canAdd && !album.rule}<button disabled={busy} onclick={() => run(() => api('POST', `/api/photos/albums/${album!.id}/remove`, { ids }), ids)}>Take out of album</button>{/if}
      <button disabled={busy} onclick={() => (open = 'place')}>Set place</button>
      <button disabled={busy} onclick={() => (open = 'date')}>Fix time</button>
      <button class="danger" disabled={busy} onclick={() => confirm(`Move ${plural(photos.length, 'photo')} to the bin?`) && run(() => toBin(ids), ids, true)}>Move to bin</button>
    {/if}
  {/if}
  {#if error && !open}<p class="error" role="alert">{error}</p>{/if}
</div>

{#if open === 'album'}
  <Dialog title="Add to album" close={() => (open = '')}>
    <form class="row" onsubmit={create}>
      <input class="grow" aria-label="Name of a new album" placeholder="New album" bind:value={name} required maxlength="200" />
      <button class="primary" disabled={busy}>Create</button>
    </form>
    <ul class="list">{#each albums as a (a.id)}<li><span class="break">{a.name}</span><button disabled={busy} onclick={() => run(() => api('POST', `/api/photos/albums/${a.id}/items`, { ids }))}>Add</button></li>{/each}</ul>
    {#if error}<p class="error" role="alert">{error}</p>{/if}
  </Dialog>
{:else if open === 'place'}
  <Dialog title="Where was this?" close={() => (open = '')}>
    <PlacePicker {busy} choose={(lat, lon) => run(() => api('PUT', '/api/photos/items', { ids, lat, lon }))} />
    <button class="quiet" disabled={busy} onclick={() => run(() => api('PUT', '/api/photos/items', { ids, noPlace: true }))}>Remove the place</button>
    {#if error}<p class="error" role="alert">{error}</p>{/if}
  </Dialog>
{:else if open === 'date'}
  <Dialog title="Fix the time" close={() => (open = '')}>
    <p class="muted">Use this when the camera's clock was wrong. A negative number moves photos back.</p>
    <form class="row" onsubmit={(e) => { e.preventDefault(); void run(() => api('PUT', '/api/photos/items', { ids, shiftMs: Math.round(hours * 3600000) })) }}>
      <label class="grow">Hours to add<input type="number" step="any" bind:value={hours} required /></label>
      <button class="primary" disabled={busy || !hours}>Change {plural(photos.length, 'photo')}</button>
    </form>
    {#if error}<p class="error" role="alert">{error}</p>{/if}
  </Dialog>
{:else if open === 'delete'}
  <Dialog title="Delete for good?" close={() => (open = '')}>
    <p>{plural(photos.length, 'photo')} will be removed from the disk. This cannot be undone.</p>
    <div class="row">
      <button class="danger" disabled={busy} onclick={() => run(() => api('POST', '/api/photos/trash/delete', { ids }), ids)}>Delete {plural(photos.length, 'photo')}</button>
      <button onclick={() => (open = '')}>Keep in the bin</button>
    </div>
    {#if error}<p class="error" role="alert">{error}</p>{/if}
  </Dialog>
{/if}

<style>
  .actions { position: sticky; bottom: 12px; z-index: 5; display: flex; flex-wrap: wrap; align-items: center; gap: 8px; padding: 12px; box-shadow: 0 6px 24px #0006; }
  strong { margin-right: 8px; }
  .grow { flex: 1 1 200px; width: auto; }
</style>
