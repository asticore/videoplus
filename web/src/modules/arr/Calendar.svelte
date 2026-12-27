<script lang="ts">
  import { get, message } from '../../lib/api'
  import Tabs from './Tabs.svelte'
  import { code, type UnitRow } from './types'

  const iso = (d: Date) => `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
  const today = iso(new Date())
  let start = $state(new Date(new Date().getFullYear(), new Date().getMonth(), 1))
  let rows = $state<UnitRow[]>([])
  let error = $state('')

  const end = $derived(new Date(start.getFullYear(), start.getMonth() + 1, 0))
  $effect(() => {
    const [from, to] = [iso(start), iso(end)]
    let late = false
    get<UnitRow[]>(`/api/arr/calendar?from=${from}&to=${to}`).then((r) => { if (!late) rows = r }, (e) => { if (!late) error = message(e) })
    return () => { late = true }
  })
  const days = $derived.by(() => {
    const out: { date: string; day: Date; rows: UnitRow[] }[] = []
    for (let d = new Date(start); d <= end; d = new Date(d.getFullYear(), d.getMonth(), d.getDate() + 1)) out.push({ date: iso(d), day: d, rows: rows.filter((r) => r.released === iso(d)) })
    return out
  })
  const lead = $derived((start.getDay() + 6) % 7)
  const move = (n: number) => (start = new Date(start.getFullYear(), start.getMonth() + n, 1))
  const what: Record<string, string> = { cinema: 'in cinemas', digital: 'online', physical: 'on disc' }
  const status = (r: UnitRow) => (r.quality ? 'have' : r.queued ? 'soon' : r.released <= today ? 'missing' : '')
  const names: Record<string, string> = { have: 'on disk', soon: 'downloading', missing: 'missing' }
</script>

<Tabs />
<div class="stack">
  <div class="row spread">
    <h1>{start.toLocaleDateString(undefined, { month: 'long', year: 'numeric' })}</h1>
    <div class="row"><button onclick={() => move(-1)}>Previous</button><button onclick={() => (start = new Date(new Date().getFullYear(), new Date().getMonth(), 1))}>Today</button><button onclick={() => move(1)}>Next</button></div>
  </div>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  <ol style:--lead={lead + 1}>
    {#each days as d (d.date)}
      <li class={{ now: d.date === today, empty: !d.rows.length }}>
        <time datetime={d.date}><span class="week">{d.day.toLocaleDateString(undefined, { weekday: 'short' })}</span> {d.day.getDate()}</time>
        {#each d.rows as r (`${r.id}${r.what}`)}
          <a class={status(r)} href="/arr/title/{r.titleId}">
            <strong>{r.titleName}</strong>
            <span>{[r.season || r.number ? code(r) : '', r.title !== r.titleName ? r.title : '', what[r.what], names[status(r)]].filter(Boolean).join(' · ')}</span>
          </a>
        {/each}
      </li>
    {/each}
  </ol>
  {#if !rows.length}<p class="muted">Nothing you follow comes out this month.</p>{/if}
</div>

<style>
  ol { list-style: none; margin: 0; padding: 0; display: grid; grid-template-columns: repeat(7, minmax(0, 1fr)); gap: 6px; }
  li { min-height: 96px; padding: 8px; border-radius: var(--radius); background: var(--panel); border: 1px solid var(--line); display: grid; gap: 6px; align-content: start; }
  li:first-child { grid-column-start: var(--lead); }
  time { color: var(--muted); font-size: 0.875rem; }
  .now { border-color: var(--accent); }
  .now time { color: var(--accent); font-weight: 700; }
  a { display: grid; padding: 6px 8px; border-radius: 6px; background: var(--raised); border-left: 3px solid var(--muted); font-size: 0.8rem; line-height: 1.35; overflow-wrap: anywhere; }
  a.have { border-color: var(--good); }
  a.soon, a.missing { border-color: var(--accent); }
  @media (min-width: 801px) { .week { display: none; } li:nth-child(-n + 7) .week { display: inline; } }
  @media (max-width: 800px) {
    ol { grid-template-columns: minmax(0, 1fr); }
    li { min-height: 0; }
    li:first-child { grid-column-start: auto; }
    .empty:not(.now) { display: none; }
    a { font-size: 0.95rem; min-height: 44px; }
  }
</style>
