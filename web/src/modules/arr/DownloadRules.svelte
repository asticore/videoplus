<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { places, type DownloadSettings, type Overview, type Target } from './types'

  // A folder to leave torrents in, and what to refuse.
  let c = $state<DownloadSettings | null>(null)
  let targets = $state<Target[]>([])
  let error = $state('')
  let saved = $state(false)
  let busy = $state(false)
  const all = $derived(places(targets.map((t) => ({ ...t, roots: t.roots.slice(0, 1) }))))
  const to = $derived(all.find((p) => p.kind === c?.to && p.library === c?.library)?.id ?? 'other')
  Promise.all([get<DownloadSettings>('/api/arr/downloads/settings'), get<Overview>('/api/arr/overview')]).then(([a, b]) => { c = a; targets = b.targets }, (e) => (error = message(e)))

  async function save(e: SubmitEvent) {
    e.preventDefault()
    busy = true
    error = ''
    try { c = await api<DownloadSettings>('PUT', '/api/arr/downloads/settings', c); saved = true } catch (e) { error = message(e) }
    busy = false
  }
</script>

{#if c}
  <form class="stack" onsubmit={save} oninput={() => (saved = false)}>
    <label>Folder to watch. Torrent, magnet and NZB files that you leave there are downloaded. Empty switches it off<input bind:value={c.watch} placeholder="/volume1/drop" autocapitalize="off" spellcheck="false" /></label>
    {#if c.watch}<label>Where those downloads go<select value={to} onchange={(e) => { const p = all.find((p) => p.id === e.currentTarget.value)!; c!.to = p.kind; c!.library = p.library }}>{#each all as p (p.id)}<option value={p.id}>{p.name}</option>{/each}</select></label>{/if}
    <label>Never download a torrent that holds these kinds of file, except for games. They are often viruses<input bind:value={c.refuse} autocapitalize="off" spellcheck="false" /></label>
    <label>How many minutes a Usenet post has to be out before it is downloaded<input type="number" min="0" bind:value={c.minAge} /></label>
    {#if error}<p class="error" role="alert">{error}</p>{/if}
    <div class="row"><button class="primary" disabled={busy}>Save</button>{#if saved}<span class="muted" role="status">Saved</span>{/if}</div>
  </form>
{:else if error}<p class="error" role="alert">{error}</p>{/if}
