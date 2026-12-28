<script lang="ts">
  import { get, message } from '../../lib/api'
  import Albums from './Albums.svelte'
  import { kindName, type Album, type ArtistDetail, type SongPage } from './api'
  import Cover from './Cover.svelte'
  import { play } from './play'

  let { params }: { params: { id: string } } = $props()
  let artist = $state<ArtistDetail | null>(null)
  let error = $state('')
  $effect(() => { get<ArtistDetail>(`/api/music/artists/${params.id}`).then((a) => (artist = a), (e) => (error = message(e))) })

  const groups = $derived.by(() => {
    const out: { name: string; albums: Album[] }[] = []
    for (const a of artist?.list ?? []) {
      const name = a.kind === 'ep' || a.kind === 'single' ? 'EPs and singles' : !a.kind || a.kind === 'album' ? 'Albums' : kindName(a.kind)
      const g = out.find((x) => x.name === name)
      if (g) g.albums.push(a); else out.push({ name, albums: [a] })
    }
    return out.sort((a, b) => Number(b.name === 'Albums') - Number(a.name === 'Albums'))
  })
  async function start(shuffle: boolean) {
    try { await play((await get<SongPage>(`/api/music/songs?artist=${params.id}&sort=album&limit=500`)).songs, 0, shuffle) } catch (e) { error = message(e) }
  }
</script>

{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if artist}
  <div class="stack">
    <header>
      <div class="picture"><Cover id={artist.id} title={artist.name} has={artist.image} round /></div>
      <div class="stack">
        <h1>{artist.name}</h1>
        <div class="row"><button class="primary" onclick={() => start(false)}>Play</button><button onclick={() => start(true)}>Shuffle</button></div>
      </div>
    </header>
    {#each groups as g (g.name)}<h2>{g.name}</h2><Albums albums={g.albums} by={false} />{/each}
  </div>
{/if}

<style>
  header { display: flex; gap: 24px; align-items: center; margin-bottom: 8px; flex-wrap: wrap; }
  .picture { width: clamp(110px, 18vw, 180px); }
</style>
