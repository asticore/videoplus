<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { onUpdate } from '../../lib/app.svelte'
  import { go, location } from '../../lib/router.svelte'
  import { adult } from '../adult/state.svelte'

  type Download = { id: number; url: string; title: string; files: number; status: string; error: string; percent: number }

  const unlocked = $derived(adult.status?.unlocked ?? false)
  const secret = $derived(unlocked && new URLSearchParams(location.search).has('private'))

  let list = $state<Download[]>([])
  let url = $state('')
  let busy = $state(false)
  let error = $state('')

  async function load(private_ = secret) {
    try {
      const next = await get<Download[]>(`/api/youtube/links${private_ ? '?private=1' : ''}`)
      if (private_ === secret) list = next
    } catch (e) { error = message(e) }
  }
  $effect(() => { list = []; error = ''; void load(secret) })
  $effect(() => onUpdate(({ type }) => { if (type === 'youtube.download') void load() }))

  async function run(fn: () => Promise<unknown>) {
    error = ''
    busy = true
    try { await fn(); await load() } catch (e) { error = message(e) }
    busy = false
  }
  function add(e: SubmitEvent) {
    e.preventDefault()
    void run(async () => { await api('POST', '/api/youtube/links', { url, private: secret }); url = '' })
  }
  const line = (d: Download) =>
    d.status === 'downloading' ? `Downloading ${Math.round(d.percent)}%` : d.status === 'done' ? (d.files > 1 ? `${d.files} videos downloaded` : 'Downloaded') : d.status === 'failed' ? 'Failed' : 'Waiting'
</script>

<div class="stack">
  <div class="row spread">
    <h1>{secret ? 'Private downloads' : 'Download from a link'}</h1>
    <a class="button" href="/youtube">YouTube</a>
  </div>
  {#if unlocked}
    <label class="check"><input type="checkbox" checked={secret} onchange={() => go(secret ? '/youtube/links' : '/youtube/links?private')} /> Save to the private library (needed for adult sites)</label>
  {/if}
  <form class="row" onsubmit={add}>
    <input class="grow" aria-label="Video address" placeholder="Paste a TikTok, Facebook, Instagram or other video address" bind:value={url} required />
    <button class="primary" disabled={busy}>Download</button>
  </form>
  <p class="muted">A profile or playlist address downloads up to 50 videos, once. Videos that need you to sign in to the site cannot be downloaded.{unlocked ? '' : ' To save from an adult site, unlock the private area first.'}</p>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#each list as d (d.id)}
    <section class="panel stack">
      <strong class="break">{d.title || d.url}</strong>
      <span class="muted break">{line(d)}{d.title ? ` · ${d.url}` : ''}</span>
      {#if d.error}<span class="error break">{d.error}</span>{/if}
      <div class="row">
        {#if d.status === 'failed'}<button disabled={busy} onclick={() => run(() => api('POST', `/api/youtube/links/${d.id}/retry`))}>Try again</button>{/if}
        <button class="quiet" disabled={busy} title="Downloaded files stay in the library" onclick={() => run(() => api('DELETE', `/api/youtube/links/${d.id}`))}>{d.status === 'done' || d.status === 'failed' ? 'Remove from list' : 'Cancel'}</button>
      </div>
    </section>
  {/each}
</div>

<style>
  .grow { flex: 1 1 260px; width: auto; }
</style>
