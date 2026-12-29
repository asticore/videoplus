<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { bytes } from '../../lib/format'
  import type { Copy } from './api'

  let copies = $state<Copy[] | null>(null)
  let error = $state('')
  const load = () => get<Copy[]>('/api/watching/copies').then((c) => (copies = c), (e) => (error = message(e)))
  void load()
  // A conversion reports nothing on its own, so look again while one is running.
  $effect(() => {
    if (!copies?.some((c) => c.status === 'queued' || c.status === 'working')) return
    const timer = setInterval(load, 3000)
    return () => clearInterval(timer)
  })
  async function remove(c: Copy) {
    if (!confirm(`Delete the copy of ${c.title}?`)) return
    try { await api('DELETE', `/api/watching/copies/${c.id}`); await load() } catch (e) { error = message(e) }
  }
  const status = (c: Copy) =>
    c.status === 'ready' ? bytes(c.size) : c.status === 'working' ? `Converting, ${Math.round(c.progress * 100)}%` : c.status === 'queued' ? 'Waiting' : c.error
</script>

<div class="stack">
  <h1>Offline copies</h1>
  <p class="muted">Smaller copies made for a phone or tablet. Choose “Smaller copy” on a title’s page. They are deleted after 14 days; your original files are not touched.</p>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if copies && !copies.length}<p class="muted">No copies yet.</p>{/if}
  <ul class="list">
    {#each copies ?? [] as c (c.id)}
      <li>
        <div class="break"><a href="/item/{c.itemId}"><strong>{c.title}</strong></a><br /><span class={c.status === 'failed' ? 'error' : 'muted'}>{c.height}p · {status(c)}</span></div>
        <div class="row">
          {#if c.status === 'ready'}<a class="button primary" href="/api/watching/copies/{c.id}/file" download>Save to this device</a>{/if}
          <button onclick={() => remove(c)}>Delete</button>
        </div>
      </li>
    {/each}
  </ul>
</div>
