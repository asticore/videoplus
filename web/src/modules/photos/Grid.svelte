<script lang="ts">
  import { tick, untrack } from 'svelte'
  import { get, message } from '../../lib/api'
  import { onUpdate } from '../../lib/app.svelte'
  import { clock } from '../../lib/format'
  import Actions from './Actions.svelte'
  import Viewer from './Viewer.svelte'
  import { day, label, monthName, plural, restore, thumb, type Month, type Photo, type PhotoPage } from './api'

  /**
   * Shows photos by month. query is a filter for the server, such as
   * "person=3". items shows a fixed list instead. Only the months near the
   * screen are on the page, so it stays quick with any number of photos.
   */
  let { query = '', items, album, bin = false, empty = 'No photos yet.' }:
    { query?: string; items?: Photo[]; album?: { id: number; canAdd: boolean; rule: unknown }; bin?: boolean; empty?: string } = $props()

  type Part = Month & { items: Photo[] | null; height: number; near: boolean; loading: boolean }
  let parts = $state<Part[]>([])
  let error = $state('')
  let ready = $state(false)
  let width = $state(1000)
  let opened = $state<number | null>(null)
  let picking = $state(false)
  let undo = $state<number[]>([]) // photos that just went to the bin
  let undone = $state('')
  let picked = $state<Record<number, Photo>>({})
  const chosen = $derived(Object.values(picked))
  const total = $derived(parts.reduce((n, p) => n + p.count, 0))
  const rowHeight = $derived(width < 640 ? 110 : 190)

  // The space that a month needs before its photos are known.
  const guess = (count: number) => Math.max(1, Math.ceil((count * rowHeight * 1.35) / Math.max(width, 200))) * (rowHeight + 4)

  async function load(keep = false) {
    if (items) {
      parts = items.length ? [{ month: '', count: items.length, items, height: 0, near: true, loading: false }] : []
      ready = true
      return
    }
    try {
      const months = await get<Month[]>(`/api/photos/timeline?${query}`)
      const old = new Map(parts.map((p) => [p.month, p]))
      parts = months.map((m) => {
        const was = keep ? old.get(m.month) : undefined
        return { ...m, items: was?.items ?? null, height: was?.height ?? 0, near: was?.near ?? false, loading: false }
      })
      ready = true
      if (keep) await Promise.all(parts.filter((p) => p.near).map((p) => fill(p, true)))
    } catch (e) { error = message(e) }
  }
  $effect(() => {
    void query
    void items
    untrack(() => { parts = []; picked = {}; undo = []; undone = ''; opened = null; ready = false; void load() })
  })

  let timer: ReturnType<typeof setTimeout> | undefined
  $effect(() => {
    const stop = onUpdate(({ type }) => {
      if (type !== 'photos.changed' || items) return
      clearTimeout(timer)
      timer = setTimeout(() => load(true), 400)
    })
    return () => { stop(); clearTimeout(timer) }
  })

  async function fill(p: Part, again = false) {
    if ((p.items && !again) || p.loading) return
    p.loading = true
    try {
      const page = await get<PhotoPage>(`/api/photos/items?${query}&month=${p.month}&limit=20000`)
      p.items = page.items
      p.count = page.total
    } catch (e) { error = message(e) }
    p.loading = false
  }

  function watch(p: Part) {
    return (node: HTMLElement) => {
      const seen = new IntersectionObserver(([e]) => {
        p.near = e.isIntersecting
        if (p.near) void fill(p)
      }, { rootMargin: '1200px 0px' })
      const size = new ResizeObserver(() => { if (p.near && p.items) p.height = node.offsetHeight })
      seen.observe(node)
      size.observe(node)
      return () => { seen.disconnect(); size.disconnect() }
    }
  }

  /** at finds a photo by its place in the whole list, for the viewer. */
  async function at(i: number): Promise<Photo | undefined> {
    for (const p of parts) {
      if (i < p.count) {
        await fill(p)
        return p.items?.[i]
      }
      i -= p.count
    }
  }
  const before = (part: Part) => { let n = 0; for (const p of parts) { if (p === part) break; n += p.count } return n }

  function click(part: Part, i: number, photo: Photo) {
    if (!picking) { opened = before(part) + i; return }
    if (picked[photo.id]) delete picked[photo.id]
    else picked[photo.id] = photo
  }
  function pickMonth(p: Part) {
    const all = p.items ?? []
    const on = !all.every((x) => picked[x.id])
    for (const x of all) { if (on) picked[x.id] = x; else delete picked[x.id] }
  }
  async function jump(e: Event) {
    const month = (e.currentTarget as HTMLSelectElement).value
    await tick()
    document.getElementById('month-' + month)?.scrollIntoView()
  }
  // A list that is given is changed here, because nobody else loads it again.
  function changed(gone: number[], binned = false) {
    picked = {}
    picking = false
    if (binned) { undo = gone; undone = '' }
    if (items) for (const p of parts) if (p.items) { p.items = p.items.filter((x) => !gone.includes(x.id)); p.count = p.items.length }
  }
  async function takeBack() {
    try { await restore(undo); undone = items ? 'Put back. They show again after a new search.' : ''; undo = []; if (!items) await load(true) } catch (e) { error = message(e) }
  }
  const shape = (p: Photo) => (p.width && p.height ? Math.min(3, Math.max(0.5, p.width / p.height)) : 1)
</script>

<div bind:clientWidth={width}>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if total}
    <div class="row spread bar">
      <span class="muted">{plural(total, 'photo or video', 'photos and videos')}</span>
      <div class="row">
        {#if parts.length > 6}
          <select aria-label="Go to a month" onchange={jump}>{#each parts as p (p.month)}<option value={p.month}>{monthName(p.month)}</option>{/each}</select>
        {/if}
        <button onclick={() => { picking = !picking; picked = {} }}>{picking ? 'Stop choosing' : 'Choose photos'}</button>
      </div>
    </div>
  {:else if ready && !error}<p class="muted">{empty}</p>{/if}

  {#each parts as p (p.month)}
    <section id="month-{p.month}" aria-label={p.month ? monthName(p.month) : 'Photos'} {@attach watch(p)} style:min-height={p.near && p.items ? undefined : `${p.height || guess(p.count) + 52}px`}>
      {#if p.month}
        <div class="row spread head"><h2>{monthName(p.month)}</h2>{#if picking && p.items}<button class="quiet" onclick={() => pickMonth(p)}>Choose all</button>{/if}</div>
      {/if}
      {#if p.near && p.items}
        <div class="photos" style:--row="{rowHeight}px">
          {#each p.items as x, i (x.id)}
            <button class={['photo', picked[x.id] && 'on']} style:flex="{shape(x)} 1 {shape(x) * rowHeight}px" style:max-width="{shape(x) * rowHeight * 1.6}px" style:background={x.color}
              title={day(x.takenAt)} aria-label={label(x)} aria-pressed={picking ? !!picked[x.id] : undefined} onclick={() => click(p, i, x)}>
              {#if x.state === 2}<span class="none">No preview</span>
              {:else}<img src={thumb(x)} alt="" loading="lazy" decoding="async" />{/if}
              {#if x.video}<span class="mark">▶ {clock(x.durationMs / 1000)}</span>{:else if x.live}<span class="mark">Live</span>{:else if x.raw}<span class="mark">RAW</span>{/if}
              {#if x.favorite}<span class="mark heart">♥</span>{/if}
              {#if picking}<span class="tick" aria-hidden="true">{picked[x.id] ? '✓' : ''}</span>{/if}
            </button>
          {/each}
        </div>
      {/if}
    </section>
  {/each}
</div>

{#if undo.length || undone}
  <div class="undo panel row spread" role="status"><span>{undone || `${plural(undo.length, 'photo')} moved to the bin.`}</span><div class="row">{#if undo.length}<button onclick={takeBack}>Undo</button>{/if}<button class="quiet" onclick={() => { undo = []; undone = '' }}>Close</button></div></div>
{/if}
{#if picking}<Actions photos={chosen} {album} {bin} done={changed} />{/if}
{#if opened !== null}<Viewer index={opened} {total} {at} {bin} close={() => (opened = null)} {changed} />{/if}

<style>
  .undo { position: sticky; bottom: 12px; z-index: 5; padding: 8px 16px; box-shadow: 0 6px 24px #0006; }
  .bar { margin-bottom: 8px; }
  .bar select { width: auto; }
  section { margin-bottom: 20px; scroll-margin-top: 12px; }
  .head { min-height: 44px; }
  .photos { display: flex; flex-wrap: wrap; gap: 4px; }
  .photo { position: relative; display: block; min-width: 0; min-height: 0; height: var(--row); padding: 0; overflow: hidden; border-radius: 4px; }
  .photo:hover { filter: none; }
  img { display: block; width: 100%; height: 100%; object-fit: cover; }
  .mark { position: absolute; right: 6px; bottom: 6px; padding: 0 6px; border-radius: 4px; background: #000a; color: #fff; font-size: 0.75rem; line-height: 1.5; }
  .heart { right: auto; left: 6px; }
  .none { display: grid; place-content: center; height: 100%; padding: 4px; background: var(--raised); color: var(--muted); font-size: 0.8rem; white-space: normal; }
  .tick { position: absolute; top: 6px; left: 6px; width: 26px; height: 26px; border: 2px solid #fff; border-radius: 50%; background: #0006; color: #fff; font-weight: 700; line-height: 22px; }
  .on { outline: 4px solid var(--accent); outline-offset: -4px; }
  .on .tick { background: var(--accent); color: var(--on-accent); }
</style>
