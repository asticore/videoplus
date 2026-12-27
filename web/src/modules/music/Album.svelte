<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { app } from '../../lib/app.svelte'
  import { duration } from '../../lib/format'
  import { kindName, type AlbumDetail, type Candidate } from './api'
  import Cover from './Cover.svelte'
  import { addLast, play } from './play'
  import Songs from './Songs.svelte'

  let { params }: { params: { id: string } } = $props()
  let album = $state<AlbumDetail | null>(null)
  let error = $state('')
  let version = $state(0) // of the cover
  const load = () => get<AlbumDetail>(`/api/music/albums/${params.id}`).then((a) => { album = a }, (e) => { error = message(e) })
  $effect(() => { void load() })

  const about = $derived(album ? [album.kind && album.kind !== 'album' ? kindName(album.kind) : '', album.year || '', `${album.songs.length} ${album.songs.length === 1 ? 'song' : 'songs'}`,
    duration(album.songs.reduce((n, s) => n + s.durationMs, 0)), quality(album), album.genres.join(', ')].filter(Boolean).join(' · ') : '')
  function quality(a: AlbumDetail) {
    const codecs = new Set(a.songs.map((s) => s.codec).filter(Boolean))
    return codecs.size === 1 ? [...codecs][0].replace(/^pcm_.*/, 'wav').toUpperCase() : ''
  }

  let term = $state('')
  let found = $state<Candidate[] | null>(null)
  let busy = $state(false)
  async function run(fn: () => Promise<unknown>) {
    busy = true
    error = ''
    try { await fn() } catch (e) { error = message(e) }
    busy = false
  }
  const look = () => run(async () => { found = await get<Candidate[]>(`/api/music/albums/${params.id}/candidates?term=${encodeURIComponent(term)}`) })
  const choose = (id: string) => run(async () => { await api('PUT', `/api/music/albums/${params.id}/match`, { id }); found = null; await load(); version++ })
</script>

{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if album}
  <div class="stack">
    <header>
      <div class="picture">{#key version}<Cover id={album.id} title={album.title} has={album.image} />{/key}</div>
      <div class="stack">
        <div>
          <h1>{album.title}</h1>
          <p><a class="up" href="/music/artist/{album.artistId}">{album.artist}</a></p>
        </div>
        <p class="muted">{about}</p>
        <div class="row">
          <button class="primary" onclick={() => play(album!.songs)}>Play</button>
          <button onclick={() => play(album!.songs, 0, true)}>Shuffle</button>
          <button onclick={() => addLast(album!.songs)}>Add to queue</button>
        </div>
      </div>
    </header>
    <Songs songs={album.songs} album />
    {#if app.user?.role === 'admin'}
      <details class="panel">
        <summary>{album.matched ? 'Wrong album or cover?' : 'This album is not matched yet'}</summary>
        <div class="stack match">
          <p class="muted">Choose the right album on MusicBrainz to get its cover, year and type. Your files are not changed.</p>
          <form class="row" onsubmit={(e) => { e.preventDefault(); void look() }}>
            <input aria-label="Album title" placeholder={album.title} bind:value={term} />
            <button disabled={busy}>Search</button>
          </form>
          {#if found}
            <ul class="list">
              {#each found as c (c.id)}
                <li><span class="break">{c.title}<br /><span class="muted">{[c.artist, c.released.slice(0, 4), kindName(c.kind), c.about].filter(Boolean).join(' · ')}</span></span><button disabled={busy} onclick={() => choose(c.id)}>Choose</button></li>
              {:else}<li class="muted">Nothing was found. Try a shorter title.</li>{/each}
            </ul>
          {/if}
          {#if album.matched}<div><button class="quiet" disabled={busy} onclick={() => choose('')}>It is not on MusicBrainz</button></div>{/if}
        </div>
      </details>
    {/if}
  </div>
{/if}

<style>
  header { display: grid; grid-template-columns: auto minmax(0, 1fr); gap: 28px; align-items: end; margin-bottom: 8px; }
  .picture { width: clamp(130px, 24vw, 240px); }
  .up { text-decoration: underline; text-underline-offset: 3px; }
  summary { cursor: pointer; min-height: 32px; }
  .match { margin-top: 12px; }
  .match input { flex: 1 1 200px; width: auto; }
  @media (max-width: 640px) { header { grid-template-columns: minmax(0, 1fr); gap: 16px; } }
</style>
