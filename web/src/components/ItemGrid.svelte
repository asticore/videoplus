<script lang="ts">
  import { get, message, type Item, type Page } from '../lib/api'
  import { onUpdate } from '../lib/app.svelte'
  import type { Chosen } from '../lib/chosen.svelte'
  import { duration, subtitle } from '../lib/format'
  import Card from './Card.svelte'
  import Pick from './Pick.svelte'

  /** query is the query string for /api/items. look is grid, small, large or list. */
  let { query, empty, total = $bindable(-1), chosen, look = 'grid', again = 0 }: { query: string; empty: string; total?: number; chosen?: Chosen; look?: string; again?: number } = $props()
  let items = $state<Item[]>([])
  let error = $state('')
  let end = $state<HTMLElement>()
  let run = 0
  let loading = false
  $effect(() => { if (chosen) chosen.shown = () => items.map((i) => i.id) })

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
  const reload = () => load(0, Math.min(500, Math.max(60, items.length)))
  $effect(() => { void query; void load(0) })
  $effect(() => { if (again) void reload() })
  $effect(() => onUpdate((u) => { if (u.type === 'library.scanned' || (chosen && u.type === 'metadata.updated')) void reload() }))
  $effect(() => {
    if (!end) return
    const see = new IntersectionObserver((e) => { if (e[0].isIntersecting && !loading && items.length < total) void load(items.length) }, { rootMargin: '600px' })
    see.observe(end)
    void items.length // look again after each page, in case the end is still in view
    return () => see.disconnect()
  })
  const day = (ms: number) => new Date(ms).toLocaleDateString(undefined, { dateStyle: 'medium' })
</script>

{#if error}<p class="error">{error}</p>{/if}
{#if total === 0}<p class="muted">{empty}</p>{/if}
{#if look === 'list'}
  <ul class="list">
    {#each items as i (i.id)}
      <li><Pick {chosen} id={i.id} name={i.title}>
        <a href="/item/{i.id}">
          <strong>{i.parentTitle ? `${i.parentTitle} · ${i.title}` : i.title}</strong>
          <span class="muted">{i.type === 'episode' ? `S${i.season} E${i.number}` : i.year || ''}</span>
          <span class="muted">{i.rating}</span>
          <span class="muted">{i.durationMs ? duration(i.durationMs) : ''}</span>
          <span class="muted">{i.completed ? 'Watched' : i.position ? 'Started' : ''}</span>
          <span class="muted">{day(i.addedAt)}</span>
        </a>
      </Pick></li>
    {/each}
  </ul>
{:else}
  <div class={['grid', look, { stills: items[0]?.type === 'episode' }]}>{#each items as i (i.id)}<Pick {chosen} id={i.id} name={i.parentTitle ? `${i.parentTitle}, ${subtitle(i)}` : i.title}><Card item={i} /></Pick>{/each}</div>
{/if}
<div bind:this={end}></div>

<style>
  .small { grid-template-columns: repeat(auto-fill, minmax(104px, 1fr)); gap: 16px 12px; }
  .large { grid-template-columns: repeat(auto-fill, minmax(210px, 1fr)); }
  .stills { grid-template-columns: repeat(auto-fill, minmax(220px, 1fr)); }
  .list > li { padding: 0; }
  .list > li > :global(*) { flex: 1; }
  a { display: grid; grid-template-columns: minmax(0, 1fr) 6em 5em 6em 6em 8em; gap: 12px; padding: 10px 12px 10px 44px; border-radius: var(--radius); }
  a:hover { background: var(--raised); }
  strong { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-weight: 600; }
  a span { font-size: 0.875rem; font-variant-numeric: tabular-nums; }
  @media (max-width: 760px) { a { grid-template-columns: minmax(0, 1fr) auto; } a span:nth-child(n + 3) { display: none; } }
</style>
