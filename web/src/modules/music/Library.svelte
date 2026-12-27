<script lang="ts">
  import { get, message } from '../../lib/api'
  import { app, isOn, onUpdate } from '../../lib/app.svelte'
  import { go, location } from '../../lib/router.svelte'
  import Albums from './Albums.svelte'
  import type { Album, AlbumPage, Artist, ArtistPage, Song, SongPage } from './api'
  import Cover from './Cover.svelte'
  import { play } from './play'
  import Songs from './Songs.svelte'

  const query = $derived(new URLSearchParams(location.search))
  const tab = $derived(query.get('show') ?? 'albums')
  const sorts: Record<string, [string, string][]> = {
    albums: [['title', 'Title'], ['artist', 'Artist'], ['added', 'Newest here'], ['year', 'Year'], ['played', 'Last played']],
    songs: [['title', 'Title'], ['added', 'Newest here'], ['played', 'Most played']],
  }
  const sort = $derived(query.get('sort') ?? (tab === 'albums' ? 'added' : 'title'))

  let search = $state('')
  let albums = $state<Album[]>([])
  let artists = $state<Artist[]>([])
  let songs = $state<Song[]>([])
  let total = $state(-1)
  let error = $state('')
  let end = $state<HTMLElement>()
  let run = 0
  let busy = false
  const count = $derived(tab === 'artists' ? artists.length : tab === 'songs' ? songs.length : albums.length)

  async function load(offset: number, limit = 100) {
    const mine = offset ? run : ++run
    const at = `sort=${sort}&search=${encodeURIComponent(search.trim())}&limit=${limit}&offset=${offset}`
    const join = <T,>(had: T[], more: T[]) => (offset ? [...had, ...more] : more)
    busy = true
    try {
      if (tab === 'artists') {
        const p = await get<ArtistPage>(`/api/music/artists?${at}`)
        if (mine !== run) return
        artists = join(artists, p.artists); total = p.total
      } else if (tab === 'songs') {
        const p = await get<SongPage>(`/api/music/songs?${at}`)
        if (mine !== run) return
        songs = join(songs, p.songs); total = p.total
      } else {
        const p = await get<AlbumPage>(`/api/music/albums?${at}`)
        if (mine !== run) return
        albums = join(albums, p.albums); total = p.total
      }
      error = ''
    } catch (e) { if (mine === run) error = message(e) } finally { if (mine === run) busy = false }
  }
  $effect(() => {
    void [tab, sort, search]
    total = -1
    const t = setTimeout(() => void load(0), search ? 200 : 0)
    return () => clearTimeout(t)
  })
  $effect(() => onUpdate((u) => { if (u.type === 'library.scanned' || u.type === 'music.updated') void load(0, Math.min(500, Math.max(100, count))) }))
  $effect(() => {
    if (!end) return
    const see = new IntersectionObserver((e) => { if (e[0].isIntersecting && !busy && count < total) void load(count) }, { rootMargin: '600px' })
    see.observe(end)
    void count // look again after each page, in case the end is still in view
    return () => see.disconnect()
  })

  const show = (what: Record<string, string>) => go('/music?' + new URLSearchParams({ show: tab, ...what }), true)
  async function shuffle() {
    try { await play((await get<SongPage>('/api/music/songs?sort=random&limit=500')).songs) } catch (e) { error = message(e) }
  }
</script>

<div class="stack">
  <div class="row spread">
    <h1>Music</h1>
    <div class="row">
      {#if app.user?.role === 'admin' && isOn('arr')}<a class="button" href="/music/find">Find music</a>{/if}
      <button class="primary" onclick={shuffle} disabled={total === 0 && !search}>Shuffle everything</button>
    </div>
  </div>
  <div class="row">
    <div class="tabs" role="group" aria-label="Show">
      {#each [['albums', 'Albums'], ['artists', 'Artists'], ['songs', 'Songs']] as [id, name] (id)}
        <button class={{ quiet: tab !== id }} aria-pressed={tab === id} onclick={() => show({ show: id })}>{name}</button>
      {/each}
    </div>
    <input class="search" type="search" placeholder="Search {tab}" aria-label="Search {tab}" bind:value={search} />
    {#if sorts[tab]}
      <select class="sort" aria-label="Order" value={sort} onchange={(e) => show({ sort: e.currentTarget.value })}>
        {#each sorts[tab] as [id, name] (id)}<option value={id}>{name}</option>{/each}
      </select>
    {/if}
  </div>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if total === 0}
    <p class="muted">{search ? 'Nothing was found.' : sort === 'played' ? 'You have not played anything yet.' : 'There is no music yet. Add a music library in Settings, or wait for the scan to finish.'}</p>
  {:else if tab === 'artists'}
    <div class="grid">
      {#each artists as a (a.id)}
        <a class="artist" href="/music/artist/{a.id}"><Cover id={a.id} title={a.name} has={a.image} round /><strong>{a.name}</strong><span class="muted">{a.albums} {a.albums === 1 ? 'album' : 'albums'}</span></a>
      {/each}
    </div>
  {:else if tab === 'songs'}<Songs {songs} />
  {:else}<Albums {albums} />{/if}
  <div bind:this={end}></div>
</div>

<style>
  .tabs { display: flex; }
  .search { flex: 1 1 200px; max-width: 360px; }
  .sort { width: auto; }
  .artist { display: grid; gap: 2px; min-width: 0; text-align: center; align-content: start; }
  .artist strong { margin-top: 6px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .artist span { font-size: 0.875rem; }
</style>
