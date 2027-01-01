<script lang="ts">
  import { api, message } from '../lib/api'
  import { bytes } from '../lib/format'

  let { ids, done }: { ids: number[]; done: (did: boolean) => void } = $props()
  type Removal = { files: { fileId: number; title: string; path: string; size: number }[]; size: number; done: boolean }
  let what = $state<Removal | null>(null)
  let busy = $state(false)
  let error = $state('')
  async function send(apply: boolean) {
    busy = true
    error = ''
    try {
      what = await api<Removal>('POST', '/api/items/remove', { ids: $state.snapshot(ids), apply })
    } catch (e) { error = message(e) }
    busy = false
  }
  void send(false)
</script>

<div class="stack">
  {#if what?.done}
    <p role="status">{what.files.length} files were set aside. Nothing is deleted yet: you can put them back, or delete them for good, on the <a class="up" href="/settings/duplicates">Duplicates page</a>.</p>
    <div class="row"><button class="primary" onclick={() => done(true)}>Close</button></div>
  {:else if what}
    <p>{what.files.length.toLocaleString()} {what.files.length === 1 ? 'file' : 'files'}, {bytes(what.size)}. They are set aside first and not deleted, so you can put them back.</p>
    <ul class="list">
      {#each what.files.slice(0, 200) as f (f.fileId)}<li class="break"><span>{f.path}</span><span class="muted">{bytes(f.size)}</span></li>{/each}
      {#if what.files.length > 200}<li class="muted">And {(what.files.length - 200).toLocaleString()} more.</li>{/if}
    </ul>
    <div class="row">
      {#if what.files.length}<button class="danger" disabled={busy} onclick={() => send(true)}>Set {what.files.length.toLocaleString()} {what.files.length === 1 ? 'file' : 'files'} aside</button>{/if}
      <button class="quiet" onclick={() => done(false)}>Cancel</button>
    </div>
  {:else if !error}<p class="muted">Looking up the files…</p>{/if}
  {#if error}<p class="error" role="alert">{error}</p><div><button onclick={() => done(false)}>Close</button></div>{/if}
</div>

<style>
  .list { max-height: 40vh; overflow: auto; font-size: 0.875rem; }
  .list > li { padding: 6px 0; }
  .up { text-decoration: underline; text-underline-offset: 3px; }
</style>
