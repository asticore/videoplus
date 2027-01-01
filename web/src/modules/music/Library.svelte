<script lang="ts">
  import { get, message } from '../../lib/api'
  import { app, isOn, onUpdate } from '../../lib/app.svelte'
  import { go, location } from '../../lib/router.svelte'
  import Filters from '../../components/Filters.svelte'
  import Manage from '../../components/Manage.svelte'
  import Pick from '../../components/Pick.svelte'
  import { Chosen } from '../../lib/chosen.svelte'
  import Albums from './Albums.svelte'
  import type { Album, AlbumPage, Artist, ArtistPage, Song, SongPage } from './api'
  import Cover from './Cover.svelte'
  import { play } from './play'
  import Songs from './Songs.svelte'

  const query = $derived(new URLSearchParams(location.search))
  const tab = $derived(query.get('show') ?? 'albums')
  const orders: Record<string, string[]> = {
    albums: ['added', 'title', 'artist', 'year', 'released', 'played', 'plays', 'myrating', 'size', 'bitrate', 'random'],
    artists: ['title', 'added', 'played', 'plays', 'size', 'random'],
    songs: ['title', 'artist', 'album', 'added', 'played', 'plays', 'duration', 'size', 'bitrate', 'random'],
  }
  const level: Record<string, string> = { albums: 'album', artists: 'artist', songs: 'track' }
  const search = $derived(query.get('search') ?? '')
  const rules = $derived(query.get('rules') ?? '')
  const sort = $derived(query.get('sort') || orders[tab][0])
  const at = $derived(new URLSearchParams({ sort, order: query.get('order') ?? '', seed: query.get('seed') ?? '', search, rules }))
  const chosen = new Chosen()
  $effect(() => { void location.search; return () => chosen.stop() })
  chosen.shown = () => (tab === 'artists' ? artists : tab === 'songs' ? songs : albums).map((x) => x.id)
  const all = async () => (await get<{ ids: number[] }>(`/api/music/${tab}?${at}&only=ids`)).ids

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
    const part = `${at}&limit=${limit}&offset=${offset}`
    const join = <T,>(had: T[], more: T[]) => (offset ? [...had, ...more] : more)
    busy = true
    try {
      if (tab === 'artists') {
        const p = await get<ArtistPage>(`/api/music/artists?${part}`)
        if (mine !== run) return
        artists = join(artists, p.artists); total = p.total
      } else if (tab === 'songs') {
        const p = await get<SongPage>(`/api/music/songs?${part}`)
        if (mine !== run) return
        songs = join(songs, p.songs); total = p.total
      } else {
        const p = await get<AlbumPage>(`/api/music/albums?${part}`)
        if (mine !== run) return
        albums = join(albums, p.albums); total = p.total
      }
      error = ''
    } catch (e) { if (mine === run) error = message(e) } finally { if (mine === run) busy = false }
  }
  $effect(() => {
    void [tab, at.toString()]
    total = -1
    void load(0)
  })
  const reload = () => load(0, Math.min(500, Math.max(100, count)))
  $effect(() => onUpdate((u) => { if (['library.scanned', 'music.updated', 'metadata.updated'].includes(u.type)) void reload() }))
  $effect(() => {
    if (!end) return
    const see = new IntersectionObserver((e) => { if (e[0].isIntersecting && !busy && count < total) void load(count) }, { rootMargin: '600px' })
    see.observe(end)
    void count // look again after each page, in case the end is still in view
    return () => see.disconnect()
  })

  async function shuffle() {
    try { await play((await get<SongPage>('/api/music/songs?sort=random&limit=500&rules=' + encodeURIComponent(tab === 'songs' ? rules : ''))).songs) } catch (e) { error = message(e) }
  }
</script>

<div class="stack">
  <div class="row spread">
    <h1>Music</h1>
    <div class="row">
      {#if app.user?.role === 'admin' && isOn('arr')}<a class="button" href="/arr/add">Find music</a>{/if}
      <button class="primary" onclick={shuffle} disabled={total === 0 && !search && !rules}>{tab === 'songs' && rules ? 'Shuffle these' : 'Shuffle everything'}</button>
    </div>
  </div>
  <div class="tabs" role="group" aria-label="Show">
    {#each [['albums', 'Albums'], ['artists', 'Artists'], ['songs', 'Songs']] as [id, name] (id)}
      <button class={{ quiet: tab !== id }} aria-pressed={tab === id} onclick={() => go(`/music?show=${id}`, true)}>{name}</button>
    {/each}
  </div>
  {#key tab}
    <Filters kind="music" type={level[tab]} order={orders[tab]} hint="Search {tab}" quick={tab === 'songs' ? ['unplayed', 'duplicate'] : tab === 'albums' ? ['unplayed', 'unmatched', 'noposter', 'duplicate'] : ['unplayed', 'noposter']}>
      <button aria-pressed={chosen.on} onclick={() => (chosen.on ? chosen.stop() : (chosen.on = true))}>Choose {tab}</button>
    </Filters>
  {/key}
  <Manage {chosen} kind="music" {all} changed={reload} lists={tab === 'songs'} />
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if total === 0}
    <p class="muted">{search || rules ? 'Nothing was found.' : sort === 'played' ? 'You have not played anything yet.' : 'There is no music yet. Add a music library in Settings, or wait for the scan to finish.'}</p>
  {:else if tab === 'artists'}
    <div class="grid">
      {#each artists as a (a.id)}
        <Pick {chosen} id={a.id} name={a.name}><a class="artist" href="/music/artist/{a.id}"><Cover id={a.id} title={a.name} has={a.image} round /><strong>{a.name}</strong><span class="muted">{a.albums} {a.albums === 1 ? 'album' : 'albums'}</span></a></Pick>
      {/each}
    </div>
  {:else if tab === 'songs'}<Songs {songs} {chosen} />
  {:else}<Albums {albums} {chosen} />{/if}
  <div bind:this={end}></div>
</div>

<style>
  .tabs { display: flex; }
  .artist { display: grid; gap: 2px; min-width: 0; text-align: center; align-content: start; }
  .artist strong { margin-top: 6px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .artist span { font-size: 0.875rem; }
</style>
