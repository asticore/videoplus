<script lang="ts">
  import { get, message, type Item, type Page } from '../lib/api'
  import { onUpdate } from '../lib/app.svelte'
  import Card from './Card.svelte'

  /** query is the query string for /api/items. */
  let { query, empty, total = $bindable(-1) }: { query: string; empty: string; total?: number } = $props()
  let items = $state<Item[]>([])
  let error = $state('')
  let end = $state<HTMLElement>()
  let run = 0
  let loading = false

  async function load(from: number, limit = 60) {
    const mine = from === 0 ? ++run : run
    loading = true
    try {
      const p = await get<Page>(`/api/items?${query}&limit=${limit}&offset=${from}`)
      if (mine !== run) return
      items = from === 0 ? p.items : [...items, ...p.items]
      total = p.total
      error = ''
    } catch (e) { if (mine === run) error = message(e) } finally { if (mine === run) loading = false }
  }
  $effect(() => { void query; void load(0) })
  $effect(() => onUpdate((u) => { if (u.type === 'library.scanned') void load(0, Math.min(500, Math.max(60, items.length))) }))
  $effect(() => {
    if (!end) return
    const see = new IntersectionObserver((e) => { if (e[0].isIntersecting && !loading && items.length < total) void load(items.length) }, { rootMargin: '600px' })
    see.observe(end)
    void items.length // look again after each page, in case the end is still in view
    return () => see.disconnect()
  })
</script>

{#if error}<p class="error">{error}</p>{/if}
{#if total === 0}<p class="muted">{empty}</p>{/if}
<div class="grid">{#each items as i (i.id)}<Card item={i} />{/each}</div>
<div bind:this={end}></div>
