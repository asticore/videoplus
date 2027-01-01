<script lang="ts">
  import { api, message } from '../../lib/api'
  import { app } from '../../lib/app.svelte'
  import type { Source, Video } from './api'

  let { source, done, removed }: { source: Source; done: () => void; removed: () => void } = $props()
  const admin = $derived(app.user?.role === 'admin')

  // A copy to edit; the parent keys this component on the source.
  // svelte-ignore state_referenced_locally
  let rules = $state({ ...source.rules })
  // svelte-ignore state_referenced_locally
  let kids = $state(source.kids)
  let losing = $state<Video[] | null>(null)
  let confirmRemove = $state(false)
  let error = $state('')
  let busy = $state(false)

  async function run(fn: () => Promise<unknown>) {
    error = ''
    busy = true
    try { await fn() } catch (e) { error = message(e) }
    busy = false
  }

  async function store() {
    await api('PUT', `/api/youtube/sources/${source.id}`, { kids, rules })
    done()
  }

  // Rules that would remove downloads right away are shown before they are saved.
  function save(e: SubmitEvent) {
    e.preventDefault()
    void run(async () => {
      if (admin) {
        const list = await api<Video[]>('POST', `/api/youtube/sources/${source.id}/preview`, rules)
        if (list.length) { losing = list; return }
      }
      await store()
    })
  }
</script>

<form class="panel stack" onsubmit={save} onchange={() => (losing = null)}>
  <label class="check"><input type="checkbox" bind:checked={kids} /> Show to children and guests</label>
  {#if admin}
    <label class="check"><input type="checkbox" bind:checked={rules.autoDownload} /> Download new videos</label>
    {#if rules.autoDownload}
      <fieldset class="stack">
        <legend>Which new videos</legend>
        <label>Only when the title has one of these words, separated by commas<input bind:value={rules.onlyWords} placeholder="Every title" /></label>
        <label>Never when the title has one of these words<input bind:value={rules.notWords} placeholder="trailer, live" /></label>
        <label>Only published from this day on<input type="date" bind:value={() => (rules.since ? new Date(rules.since).toISOString().slice(0, 10) : ''), (v) => (rules.since = v ? Date.parse(v) : 0)} /></label>
        <label class="check"><input type="checkbox" bind:checked={rules.noShorts} /> Skip Shorts</label>
      </fieldset>
    {/if}
    <label>Quality
      <select bind:value={rules.quality} disabled={rules.audioOnly}>
        <option value="best">Best available</option>
        <option value="2160">Up to 4K</option>
        <option value="1440">Up to 1440p</option>
        <option value="1080">Up to 1080p</option>
        <option value="720">Up to 720p</option>
        <option value="480">Up to 480p</option>
      </select>
    </label>
    <label class="check"><input type="checkbox" bind:checked={rules.audioOnly} /> Audio only</label>
    <label>Subtitle languages, such as en,de. Empty for none<input bind:value={rules.subtitles} /></label>
    <label class="check"><input type="checkbox" bind:checked={rules.chapters} /> Keep chapters</label>
    <label>Keep only the newest downloads, 0 keeps all. Saving asks before removing any<input type="number" min="0" max="10000" bind:value={rules.keepLast} /></label>
    <label class="check"><input type="checkbox" bind:checked={rules.deleteWatched} /> Offer to remove a download once anyone has watched it</label>
  {/if}
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if losing}
    <div role="alert">
      <p>These {losing.length} downloads match your rules. Nothing is removed unless you confirm. Removed downloads can be restored from Downloads until you delete them for good.</p>
      <ul>{#each losing as v (v.id)}<li class="break">{v.title}</li>{/each}</ul>
      <div class="row">
        <button type="button" class="danger" disabled={busy} onclick={() => run(async () => { for (const v of losing!) await api('DELETE', `/api/youtube/videos/${v.id}/download`); await store() })}>Save and remove them</button>
        <button type="button" class="primary" disabled={busy} onclick={() => run(store)}>Save and keep them</button>
      </div>
    </div>
  {:else}
    <button class="primary" disabled={busy}>Save</button>
  {/if}
  {#if admin}
    {#if confirmRemove}
      <p>Stop following {source.title}? Downloaded files stay in your library, but the downloads you removed earlier are deleted for good.</p>
      <div class="row">
        <button type="button" class="danger" disabled={busy} onclick={() => run(async () => { await api('DELETE', `/api/youtube/sources/${source.id}`); removed() })}>Stop following</button>
        <button type="button" class="quiet" onclick={() => (confirmRemove = false)}>Cancel</button>
      </div>
    {:else}
      <button type="button" class="quiet danger" onclick={() => (confirmRemove = true)}>Stop following</button>
    {/if}
  {/if}
</form>

<style>
  fieldset { border: 1px solid var(--line); border-radius: var(--radius); padding: 14px; margin: 0; min-width: 0; }
</style>
