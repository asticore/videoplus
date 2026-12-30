<script lang="ts">
  import { api, message, type ItemDetail } from '../lib/api'

  let { item, done }: { item: ItemDetail; done: () => void } = $props()
  let kind = $state<'poster' | 'backdrop'>('poster')
  let busy = $state(false)
  let error = $state('')

  // Moments spread through the video, past the logos and before the credits.
  const file = $derived(item.playable ? item.files[0] : undefined)
  const moments = $derived(file && file.probe.durationMs ? Array.from({ length: 12 }, (_, i) => Math.floor((file.probe.durationMs / 1000) * (0.05 + i * 0.075) / 10) * 10) : [])
  const url = $derived(`/api/items/${item.id}/image/${kind}`)

  async function run(send: () => Promise<unknown>) {
    busy = true
    error = ''
    try {
      await send()
      done()
    } catch (e) { error = message(e) }
    busy = false
  }
  const upload = (f: File) => run(async () => {
    const r = await fetch(url, { method: 'POST', body: f, headers: { 'Content-Type': f.type } })
    if (!r.ok) throw new Error((await r.json().catch(() => null))?.error ?? 'The picture could not be saved.')
  })
</script>

<section class="panel stack">
  <h2>Choose a picture</h2>
  <label>Use it as<select bind:value={kind}><option value="poster">Poster</option><option value="backdrop">Background</option></select></label>
  {#if moments.length}
    <p class="muted">Pick a moment from the video:</p>
    <div class="shots">
      {#each moments as s (s)}
        <button disabled={busy} aria-label="Use the picture at {Math.floor(s / 60)} minutes" onclick={() => run(() => api('POST', url, { seconds: s }))}>
          <img src="/api/files/{file!.id}/preview/{s}" alt="" loading="lazy" />
        </button>
      {/each}
    </div>
  {/if}
  <label>Or a picture of your own<input type="file" accept="image/jpeg,image/png,image/webp" disabled={busy} onchange={(e) => { const f = e.currentTarget.files?.[0]; if (f) void upload(f) }} /></label>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  <div class="row">
    <button disabled={busy} onclick={() => run(() => api('DELETE', url))}>Use the found picture</button>
    <button class="quiet" onclick={done}>Cancel</button>
  </div>
</section>

<style>
  .shots { display: grid; grid-template-columns: repeat(auto-fill, minmax(140px, 1fr)); gap: 8px; }
  .shots button { padding: 0; }
  img { display: block; width: 100%; }
</style>
