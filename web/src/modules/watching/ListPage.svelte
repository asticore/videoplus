<script lang="ts">
  import Card from '../../components/Card.svelte'
  import { api, get, message, type ItemDetail } from '../../lib/api'
  import { go, type Params } from '../../lib/router.svelte'
  import { app } from '../../lib/app.svelte'
  import Songs from '../music/Songs.svelte'
  import type { Song } from '../music/api'
  import { play as listen } from '../music/play'
  import type { ListDetail } from './api'

  let { params }: { params: Params } = $props()
  let list = $state<ListDetail | null>(null)
  let editing = $state(false)
  let error = $state('')
  const path = () => `/api/watching/lists/${params.id}`
  let songs = $state<Song[] | null>(null) // when it holds only music
  const load = async () => {
    try {
      const l = await get<ListDetail>(path())
      let found: Song[] | null = null
      if (l.items.length && l.items.every((i) => i.type === 'track')) {
        const byID = new Map<number, Song>()
        for (let i = 0; i < l.items.length; i += 500) {
          const ids = l.items.slice(i, i + 500).map((x) => x.id).join()
          for (const s of (await get<{ songs: Song[] }>(`/api/music/songs?limit=500&ids=${ids}`)).songs) byID.set(s.id, s)
        }
        found = l.items.flatMap((i) => byID.get(i.id) ?? [])
      }
      songs = found
      list = l
    } catch (e) { error = message(e) }
  }
  $effect(() => { void load() })

  async function act(method: 'PUT' | 'DELETE', to: string, body?: unknown) {
    try { await api(method, to, body); await load() } catch (e) { error = message(e) }
  }
  function move(from: number, by: number) {
    const order = list!.items.map((i) => i.id)
    order.splice(from + by, 0, ...order.splice(from, 1))
    void act('PUT', path() + '/order', { items: order })
  }
  let name = $state<string | null>(null)
  async function rename(e: SubmitEvent) {
    e.preventDefault()
    await act('PUT', path(), { name, rules: null })
    name = null
  }
  /** Where the filters of a list that fills itself can be changed. */
  const filters = $derived.by(() => {
    const r = list?.rules
    if (!r) return ''
    const q = new URLSearchParams({ list: params.id, rules: JSON.stringify({ any: r.any, rules: r.rules }), sort: r.sort ?? '', order: r.order ?? '' })
    if (r.kind === 'music') return `/music?show=${{ album: 'albums', artist: 'artists' }[r.type ?? ''] ?? 'songs'}&${q}`
    if (r.kind) return `/${r.kind}?${q}`
    if (r.type) q.set('type', r.type)
    return r.library && app.libraries.some((l) => l.id === r.library) ? `/library/${r.library}?${q}` : ''
  })
  async function remove() {
    if (!confirm(`Delete the list “${list!.name}”? No titles or files are deleted.`)) return
    try { await api('DELETE', path()); go('/watching/lists') } catch (e) { error = message(e) }
  }
  /** Plays the list from the first title not yet watched. */
  async function play() {
    if (songs) return listen(songs)
    try {
      let next = list!.items.find((i) => !i.completed) ?? list!.items[0]
      while (next && !next.playable) {
        const children = (await get<ItemDetail>(`/api/items/${next.id}`)).children
        next = children.find((c) => !c.completed) ?? children[0]
      }
      if (next) go(`/watch/${next.id}?list=${params.id}`)
    } catch (e) { error = message(e) }
  }
</script>

{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if list}
  <div class="stack">
    <div class="row spread">
      <h1>{list.name}</h1>
      <div class="row">
        {#if list.items.length}<button class="primary" onclick={play}>Play</button>{/if}
        {#if list.editable}
          {#if list.rules}{#if filters}<a class="button" href={filters}>Change filters</a>{/if}{:else}<button onclick={() => (editing = !editing)}>{editing ? 'Done' : 'Edit'}</button>{/if}
          <button onclick={() => (name = name === null ? list!.name : null)}>Rename</button>
          <button class="danger" onclick={remove}>Delete list</button>
        {/if}
      </div>
    </div>
    {#if name !== null}
      <form class="row" onsubmit={rename}><input aria-label="Name of the list" required bind:value={name} /><button class="primary">Save</button><button type="button" class="quiet" onclick={() => (name = null)}>Cancel</button></form>
    {/if}
    {#if list.rules}<p class="muted">This list fills itself with what matches its filters.</p>{/if}
    {#if !list.items.length}<p class="muted">{list.rules ? 'Nothing matches its filters now.' : 'This list is empty. Add titles with “Add to list” on their pages.'}</p>{/if}
    {#if songs && !editing}<Songs {songs} />{:else}
    <div class="grid">
      {#each list.items as i, n (i.id)}
        <div>
          <Card item={i} />
          {#if editing}
            <div class="row">
              <button aria-label="Move {i.title} earlier" disabled={n === 0} onclick={() => move(n, -1)}>←</button>
              <button aria-label="Move {i.title} later" disabled={n === list!.items.length - 1} onclick={() => move(n, 1)}>→</button>
              <button aria-label="Remove {i.title}" onclick={() => act('DELETE', `${path()}/items/${i.id}`)}>✕</button>
            </div>
          {/if}
        </div>
      {/each}
    </div>
    {/if}
  </div>
{/if}

<style>
  input { width: auto; flex: 0 1 320px; }
</style>
