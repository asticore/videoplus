<script lang="ts">
  import { get, message } from '../../lib/api'
  import { onUpdate } from '../../lib/app.svelte'
  import { chosen, day, query, time, type Channel, type Group, type Programme } from './api'
  import Details from './Details.svelte'
  import Empty from './Empty.svelte'
  import Logo from './Logo.svelte'
  import Nav from './Nav.svelte'

  type Row = { channel: Channel; programmes: Programme[] }
  const HOUR = 3600_000
  const HOURS = 4
  const start = () => Math.floor(Date.now() / (HOUR / 2)) * (HOUR / 2)

  let groups = $state<Group[]>([])
  let group = $state(chosen.group)
  let from = $state(start())
  let rows = $state<Row[]>([])
  let total = $state(-1)
  let now = $state(Date.now())
  let open = $state<{ p: Programme; c: Channel } | null>(null)
  let error = $state('')
  let run = 0
  const to = $derived(from + HOURS * HOUR)
  const at = (ms: number) => ((Math.min(to, Math.max(from, ms)) - from) / (to - from)) * 100
  const days = $derived(Array.from({ length: 10 }, (_, i) => new Date().setHours(0, 0, 0, 0) + (i - 3) * 86400_000))
  const today = $derived(new Date(from).setHours(0, 0, 0, 0))

  async function load(more = false) {
    const mine = ++run
    error = ''
    try {
      const page = await get<{ rows: Row[]; total: number }>(`/api/livetv/guide?${query({ from, to, group, offset: more ? rows.length : 0, limit: 50 })}`)
      if (mine !== run) return
      rows = more ? [...rows, ...page.rows] : page.rows
      total = page.total
    } catch (e) { if (mine === run) error = message(e) }
  }
  void get<Group[]>('/api/livetv/groups').then((g) => { groups = g; if (group && !g.some((x) => x.id === group)) group = 0 }, (e) => (error = message(e)))
  $effect(() => { chosen.group = group; void from; void load() })
  $effect(() => {
    const tick = setInterval(() => (now = Date.now()), 30000)
    return () => clearInterval(tick)
  })
  $effect(() => onUpdate((u) => { if (u.type === 'livetv.guide') void load() }))

  function pick(d: number) {
    const clock = from - today
    from = d + clock
  }
</script>

<div class="stack">
  <Nav />
  <div class="row">
    <select aria-label="Group" bind:value={group}>
      <option value={0}>All groups</option>
      {#each groups as g (g.id)}<option value={g.id}>{g.name}</option>{/each}
    </select>
    <select aria-label="Day" value={today} onchange={(e) => pick(Number(e.currentTarget.value))}>
      {#each days as d (d)}<option value={d}>{day(d)}</option>{/each}
    </select>
    <button onclick={() => (from -= 2 * HOUR)} aria-label="Earlier">←</button>
    <button onclick={() => (from = start())}>Now</button>
    <button onclick={() => (from += 2 * HOUR)} aria-label="Later">→</button>
  </div>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if total === 0}<Empty />{:else if rows.length}
    <div class="guide">
      <div class="head">
        <span></span>
        <div class="times">{#each Array.from({ length: HOURS * 2 }, (_, i) => from + (i * HOUR) / 2) as t (t)}<span style:left="{at(t)}%">{time(t)}</span>{/each}</div>
      </div>
      {#each rows as r (r.channel.id)}
        <div class="line">
          <a href="/livetv/watch/{r.channel.id}" title={r.channel.name}><Logo src={r.channel.logo} name={r.channel.name} size={44} /><span>{r.channel.name}</span></a>
          <div class="shows">
            {#each r.programmes as p (p.id)}
              <button class={{ on: p.start <= now && p.stop > now, past: p.stop <= now }} style:left="{at(p.start)}%" style:width="{at(p.stop) - at(p.start)}%"
                title="{time(p.start)} {p.title}" onclick={() => (open = { p, c: r.channel })}><span>{p.title}</span></button>
            {:else}<span class="muted none">No guide for this channel</span>{/each}
            {#if now > from && now < to}<i style:left="{at(now)}%"></i>{/if}
          </div>
        </div>
      {/each}
    </div>
    {#if rows.length < total}<button onclick={() => load(true)}>Show more channels ({total - rows.length} left)</button>{/if}
  {/if}
</div>
{#if open}<Details programme={open.p} channel={open.c} close={() => (open = null)} />{/if}

<style>
  .row select { width: auto; max-width: 220px; }
  .guide { overflow-x: auto; border: 1px solid var(--line); border-radius: 12px; background: var(--panel); }
  .head, .line { display: grid; grid-template-columns: 190px minmax(760px, 1fr); }
  .line { border-top: 1px solid var(--line); height: 60px; }
  .head > span, .line > a { position: sticky; left: 0; z-index: 2; background: var(--panel); border-right: 1px solid var(--line); }
  .line > a { display: flex; align-items: center; gap: 10px; padding: 0 10px; font-size: 0.9rem; }
  .line > a span { overflow: hidden; text-overflow: ellipsis; display: -webkit-box; -webkit-line-clamp: 2; line-clamp: 2; -webkit-box-orient: vertical; line-height: 1.25; }
  .times { position: relative; height: 32px; }
  .times span { position: absolute; padding: 6px 8px; font-size: 0.8rem; color: var(--muted); font-variant-numeric: tabular-nums; }
  .shows { position: relative; }
  .shows button { position: absolute; top: 4px; bottom: 4px; min-height: 0; padding: 0 8px; border: 1px solid var(--panel); border-radius: 8px; justify-content: flex-start; font-size: 0.875rem; overflow: hidden; }
  .shows button span { overflow: hidden; text-overflow: ellipsis; }
  .on { box-shadow: inset 3px 0 0 var(--accent); }
  .past { color: var(--muted); }
  .none { position: absolute; padding: 18px 12px; font-size: 0.875rem; }
  i { position: absolute; top: 0; bottom: 0; width: 2px; background: var(--accent); pointer-events: none; }
  @media (max-width: 640px) { .head, .line { grid-template-columns: 96px minmax(680px, 1fr); } .line > a { padding: 0 6px; } .line > a span:last-child { font-size: 0.75rem; } .line > a :global(.logo) { display: none; } }
</style>
