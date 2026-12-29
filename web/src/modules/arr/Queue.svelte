<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { onUpdate } from '../../lib/app.svelte'
  import { bytes, when } from '../../lib/format'
  import Fix from './Fix.svelte'
  import Tabs from './Tabs.svelte'
  import type { Grab, QueueView } from './types'
  import { stateName } from './words'

  let q = $state<QueueView | null>(null)
  let error = $state('')
  let removing = $state<number | null>(null)
  let fixing = $state<number | null>(null)
  let block = $state(false)
  let again = $state(false)
  let keep = $state(false)
  let busy = $state(false)
  let link = $state('')
  let files = $state<FileList>()
  let category = $state('movies')
  let added = $state('')

  async function paste(e: SubmitEvent) {
    e.preventDefault()
    const form = e.target as HTMLFormElement
    const file = files?.[0]
    added = ''
    await run(async () => {
      let data: string | undefined
      if (file) {
        if (file.size > 10_000_000) throw new Error('A file can be up to 10 MB.')
        data = btoa(Array.from(new Uint8Array(await file.arrayBuffer()), (b) => String.fromCharCode(b)).join(''))
      }
      await api('POST', '/api/arr/queue/paste', { link, name: file?.name, file: data, category })
      link = ''
      files = undefined
      form.reset()
      added = 'Added to the queue.'
    })
  }

  const load = () => get<QueueView>('/api/arr/queue').then((r) => (q = r), (e) => (error = message(e)))
  void load()
  $effect(() => onUpdate((u) => { if (u.type === 'arr.queue') void load() }))
  $effect(() => { const t = setInterval(load, 10_000); return () => clearInterval(t) })

  async function run(fn: () => Promise<unknown>) {
    busy = true
    error = ''
    try { await fn(); removing = null; await load() } catch (e) { error = message(e) }
    busy = false
  }
  const percent = (d: Grab) => (d.size ? Math.round(((d.size - d.remaining) / d.size) * 100) : 0)
  function left(sec: number): string {
    if (sec <= 0 || sec > 8_000_000) return ''
    return sec < 3600 ? `${Math.max(1, Math.round(sec / 60))} min left` : `${Math.floor(sec / 3600)} h ${Math.round((sec % 3600) / 60)} min left`
  }
</script>

<Tabs />
<div class="stack">
  <h1>Queue</h1>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  <form class="panel stack" onsubmit={paste}>
    <h2>Add a download</h2>
    <label>Magnet link, or web address of a .torrent or .nzb file<input bind:value={link} autocapitalize="off" spellcheck="false" /></label>
    <label>Or choose a .torrent or .nzb file<input type="file" accept=".torrent,.nzb" bind:files /></label>
    <label>What is it?<select bind:value={category}><option value="movies">Movie</option><option value="tv">TV</option><option value="other">Something else (stays in the download folder)</option></select></label>
    <div><button class="primary" disabled={busy || (!link.trim() && !files?.length)}>Download</button></div>
    {#if added}<p role="status">{added}</p>{/if}
  </form>
  {#if q}
    {#if !q.downloads.length && !q.waiting.length}<p class="muted">Nothing is downloading.</p>{/if}
    {#each q.downloads as d (d.id)}
      <section class="panel stack">
        <div class="row spread">
          <div class="grow">
            <strong>{#if d.titleId}<a href="/arr/title/{d.titleId}">{d.label}</a>{:else}{d.label || d.release.name}{/if}</strong>
            <small class="muted break">{d.release.name}</small>
            <small class="muted">{[d.release.quality, bytes(d.size), d.client, d.release.indexer].filter(Boolean).join(' · ')}</small>
          </div>
          <div class="row">
            {#if d.state === 'attention' && d.titleId}<button class="primary" onclick={() => (fixing = fixing === d.id ? null : d.id)}>Sort it out</button>{/if}
            <button class="quiet" onclick={() => { removing = removing === d.id ? null : d.id; block = again = keep = false }}>Remove</button>
          </div>
        </div>
        {#if d.state !== 'imported' && d.state !== 'attention'}<progress max="100" value={percent(d)} aria-label="Progress of {d.label}"></progress>{/if}
        <p class={d.state === 'attention' || d.state === 'failed' ? 'warn' : 'muted'}>{[stateName(d.state), d.state === 'downloading' ? `${percent(d)}%` : '', d.state === 'downloading' ? left(d.eta) : '', d.message].filter(Boolean).join('. ').replace(/%\. /, '%, ')}</p>
        {#if fixing === d.id}<Fix grab={d} done={() => { fixing = null; void load() }} />{/if}
        {#if removing === d.id}
          <div class="ask stack">
            <label class="check"><input type="checkbox" bind:checked={block} />Never download this release again</label>
            {#if block}<label class="check"><input type="checkbox" bind:checked={again} />Look for another one now</label>{/if}
            <label class="check"><input type="checkbox" bind:checked={keep} />Leave it in {d.client}. Otherwise what was downloaded there is deleted</label>
            <div class="row"><button class="danger" disabled={busy} onclick={() => run(() => api('POST', `/api/arr/queue/${d.id}/remove`, { block, search: block && again, keep }))}>Remove it</button><button class="quiet" onclick={() => (removing = null)}>Cancel</button></div>
          </div>
        {/if}
      </section>
    {/each}
    {#if q.waiting.length}
      <section class="panel">
        <h2>Waiting for something better</h2>
        <ul class="list">
          {#each q.waiting as w (w.id)}
            <li><div class="grow"><a href="/arr/title/{w.titleId}"><strong>{w.label}</strong></a><small class="muted break">{w.release.name}</small><small class="muted">Downloads {when(w.until)} unless a better one appears</small></div>
              <button class="quiet" disabled={busy} onclick={() => run(() => api('DELETE', `/api/arr/waiting/${w.id}`))}>Forget it</button></li>
          {/each}
        </ul>
      </section>
    {/if}
  {:else if !error}<p class="muted">Loading…</p>{/if}
</div>

<style>
  .grow { flex: 1 1 260px; min-width: 0; display: grid; gap: 2px; }
  progress { width: 100%; height: 8px; accent-color: var(--accent); }
  .warn { color: var(--accent); }
  .ask { border-top: 1px solid var(--line); padding-top: 12px; }
</style>
