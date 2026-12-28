<script lang="ts">
  import Card from '../../components/Card.svelte'
  import { api, get, message, type ItemDetail } from '../../lib/api'
  import { go, type Params } from '../../lib/router.svelte'
  import type { ListDetail } from './api'

  let { params }: { params: Params } = $props()
  let list = $state<ListDetail | null>(null)
  let editing = $state(false)
  let error = $state('')
  const path = () => `/api/watching/lists/${params.id}`
  const load = () => get<ListDetail>(path()).then((l) => (list = l), (e) => (error = message(e)))
  $effect(() => { void load() })

  async function act(method: 'PUT' | 'DELETE', to: string, body?: unknown) {
    try { await api(method, to, body); await load() } catch (e) { error = message(e) }
  }
  function move(from: number, by: number) {
    const order = list!.items.map((i) => i.id)
    order.splice(from + by, 0, ...order.splice(from, 1))
    void act('PUT', path() + '/order', { items: order })
  }
  async function remove() {
    if (!confirm(`Delete the list “${list!.name}”? No titles or files are deleted.`)) return
    try { await api('DELETE', path()); go('/watching/lists') } catch (e) { error = message(e) }
  }
  /** Plays the list from the first title not yet watched. */
  async function play() {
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
          <button onclick={() => (editing = !editing)}>{editing ? 'Done' : 'Edit'}</button>
          <button class="danger" onclick={remove}>Delete list</button>
        {/if}
      </div>
    </div>
    {#if !list.items.length}<p class="muted">This list is empty. Add titles with “Add to list” on their pages.</p>{/if}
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
  </div>
{/if}
