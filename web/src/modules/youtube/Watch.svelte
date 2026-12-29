<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { app, onUpdate } from '../../lib/app.svelte'
  import type { Params } from '../../lib/router.svelte'
  import { state as status, type Video } from './api'

  let { params }: { params: Params } = $props()
  const adult = $derived(app.user?.role === 'admin' || app.user?.role === 'member')
  const admin = $derived(app.user?.role === 'admin')
  let video = $state<Video | null>(null)
  let error = $state('')

  async function load() {
    try { video = await get<Video>(`/api/youtube/videos/${Number(params.id)}`) } catch (e) { error = message(e) }
  }
  void load()
  $effect(() => onUpdate(({ type }) => { if (type.startsWith('youtube.') || type === 'library.scanned') void load() }))

  async function run(method: 'POST' | 'PUT' | 'DELETE', path: string, body?: unknown) {
    error = ''
    try { await api(method, `/api/youtube/videos/${video!.id}${path}`, body); await load() } catch (e) { error = message(e) }
  }
</script>

<div class="stack watch">
  <p><a href="/youtube">← YouTube</a></p>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if video}
    <!-- YouTube refuses to play without knowing which site asks, so the origin is sent. -->
    <iframe
      src="https://www.youtube-nocookie.com/embed/{encodeURIComponent(video.videoId)}?rel=0"
      title={video.title}
      referrerpolicy="strict-origin-when-cross-origin"
      allow="autoplay; encrypted-media; picture-in-picture; fullscreen"
      allowfullscreen
    ></iframe>
    <h1 class="break">{video.title}</h1>
    <p class="muted"><a href="/youtube?source={video.sourceId}">{video.source}</a> · {new Date(video.published).toLocaleDateString()}{status(video) ? ` · ${status(video)}` : ''}</p>
    {#if video.status === 'failed'}<p class="error break">{video.error}</p>{/if}
    <div class="row">
      <button onclick={() => run('PUT', '', { watched: !video!.watched })}>{video.watched ? 'Mark as not watched' : 'Mark as watched'}</button>
      {#if video.itemId}<a class="button primary" href="/item/{video.itemId}">Play the downloaded copy</a>{/if}
      {#if admin}
        {#if video.status === '' || video.status === 'removed' || video.status === 'failed'}
          <button onclick={() => run('POST', '/download')}>Download</button>
        {/if}
        {#if video.status === 'queued' || video.status === 'downloading'}
          <button onclick={() => run('DELETE', '/download')}>Cancel download</button>
        {/if}
        {#if video.status === 'done'}<button class="danger" onclick={() => confirm('Remove this download? You can restore it.') && run('DELETE', '/download')}>Remove download</button>{/if}
        {#if video.status === 'trashed'}
          <button onclick={() => run('POST', '/restore')}>Restore</button>
          <button class="danger" onclick={() => confirm('Delete this download for good?') && run('DELETE', '/download')}>Delete for good</button>
        {/if}
      {/if}
      {#if adult && video.status === 'done'}
        <label class="check"><input type="checkbox" checked={video.keep} onchange={(e) => run('PUT', '', { keep: e.currentTarget.checked })} /> Never remove by rules</label>
      {/if}
    </div>
  {/if}
</div>

<style>
  .watch { max-width: 1100px; margin: 0 auto; }
  iframe { width: 100%; aspect-ratio: 16 / 9; border: 0; border-radius: var(--radius); background: #000; }
</style>
