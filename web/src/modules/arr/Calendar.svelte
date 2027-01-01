<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import Tabs from './Tabs.svelte'
  import { code, type Kind, type Overview, type UnitRow } from './types'

  const iso = (d: Date) => `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
  const today = iso(new Date())
  let view = $state(localStorage.getItem('arr.calendar') ?? 'month')
  $effect(() => localStorage.setItem('arr.calendar', view))
  let at = $state(new Date())
  let every = $state<UnitRow[]>([])
  let kinds = $state<Kind[]>([])
  let kind = $state('')
  let only = $state('')
  let sharing = $state(false)
  let all = $state(false)
  let busy = $state(false)
  let error = $state('')
  let said = $state('')
  get<Overview>('/api/arr/overview').then((o) => (kinds = o.kinds), () => {})

  // A month, a week from Monday, or the four weeks to come.
  const start = $derived(view === 'month' ? new Date(at.getFullYear(), at.getMonth(), 1) : view === 'week' ? new Date(at.getFullYear(), at.getMonth(), at.getDate() - ((at.getDay() + 6) % 7)) : at)
  const end = $derived(view === 'month' ? new Date(at.getFullYear(), at.getMonth() + 1, 0) : new Date(start.getFullYear(), start.getMonth(), start.getDate() + (view === 'week' ? 6 : 27)))
  const used = $derived(kinds.filter((k) => every.some((r) => r.kind === k.id)))
  const rows = $derived(every.filter((r) => (!kind || r.kind === kind) && (only === 'all' || (only ? status(r) === only : r.monitored || !!r.quality))))
  const missing = $derived(rows.filter((r) => status(r) === 'missing'))
  $effect(() => {
    const [from, to] = [iso(start), iso(end)]
    let late = false
    get<UnitRow[]>(`/api/arr/calendar?from=${from}&to=${to}`).then((r) => { if (!late) every = r }, (e) => { if (!late) error = message(e) })
    return () => { late = true }
  })
  const days = $derived.by(() => {
    const out: { date: string; day: Date; rows: UnitRow[] }[] = []
    for (let d = new Date(start); d <= end; d = new Date(d.getFullYear(), d.getMonth(), d.getDate() + 1)) out.push({ date: iso(d), day: d, rows: rows.filter((r) => r.released === iso(d)) })
    return out
  })
  const lead = $derived(view === 'month' ? (start.getDay() + 6) % 7 : 0)
  const move = (n: number) => (at = view === 'month' ? new Date(at.getFullYear(), at.getMonth() + n, 1) : new Date(at.getFullYear(), at.getMonth(), at.getDate() + n * (view === 'week' ? 7 : 28)))
  const feed = $derived(`${location.origin}/api/arr/calendar.ics?apikey=YOUR-KEY${kind ? `&kind=${kind}` : ''}${all ? '&all=1' : ''}`)
  const short = (d: Date) => d.toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: 'numeric' })
  async function find() {
    busy = true
    error = said = ''
    try { await api('POST', '/api/arr/units/search', { ids: [...new Set(missing.map((r) => r.id))] }); said = 'Searching. What it finds shows up in the queue.' } catch (e) { error = message(e) }
    busy = false
  }
  const what: Record<string, string> = { cinema: 'in cinemas', digital: 'online', physical: 'on disc' }
  const status = (r: UnitRow) => (r.quality ? 'have' : r.queued ? 'soon' : r.released <= today ? 'missing' : '')
  const names: Record<string, string> = { have: 'on disk', soon: 'downloading', missing: 'missing' }
</script>

<Tabs />
<div class="stack">
  <div class="row spread">
    <h1>{view === 'month' ? start.toLocaleDateString(undefined, { month: 'long', year: 'numeric' }) : `${short(start)} to ${short(end)}`}</h1>
    <div class="row"><button onclick={() => move(-1)}>Previous</button><button onclick={() => (at = new Date())}>Today</button><button onclick={() => move(1)}>Next</button></div>
  </div>
  <div class="row">
    <select class="fit" aria-label="View" bind:value={view}><option value="month">Month</option><option value="week">Week</option><option value="agenda">List</option></select>
    {#if used.length > 1}<select class="fit" aria-label="Kind" bind:value={kind}><option value="">All kinds</option>{#each used as k (k.id)}<option value={k.id}>{k.name}</option>{/each}</select>{/if}
    <select class="fit" aria-label="Filter" bind:value={only}><option value="">Followed</option><option value="all">Everything</option><option value="missing">Missing</option><option value="have">On disk</option><option value="soon">Downloading</option></select>
    {#if missing.length}<button disabled={busy} onclick={find}>Find the {missing.length} that {missing.length === 1 ? 'is' : 'are'} missing</button>{/if}
    <button class="quiet" aria-expanded={sharing} onclick={() => (sharing = !sharing)}>Use in a calendar app</button>
  </div>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if said}<p role="status">{said}</p>{/if}
  {#if sharing}
    <section class="panel stack">
      <p>Add this address to your calendar app as a subscription. Put your own key in place of YOUR-KEY. You find it under <a class="link" href="/settings/account">Your account</a>. Anyone with the address can see your calendar, so keep it to yourself.</p>
      <input readonly aria-label="Calendar address" value={feed} onclick={(e) => e.currentTarget.select()} />
      <label class="check"><input type="checkbox" bind:checked={all} />Include what is not followed</label>
    </section>
  {/if}
  <ol class={view} style:--lead={lead + 1}>
    {#each days as d (d.date)}
      <li class={{ now: d.date === today, empty: !d.rows.length }}>
        <time datetime={d.date}><span class="name">{d.day.toLocaleDateString(undefined, { weekday: 'short' })}</span> {d.day.getDate()}</time>
        {#each d.rows as r (`${r.id}${r.what}`)}
          <a class={status(r)} href="/arr/title/{r.titleId}">
            <strong>{r.titleName}</strong>
            <span>{[r.season || r.number ? code(r) : '', r.title !== r.titleName ? r.title : '', what[r.what], names[status(r)]].filter(Boolean).join(' · ')}</span>
          </a>
        {/each}
      </li>
    {/each}
  </ol>
  <p class="legend muted"><span class="have">On disk</span><span class="soon">Downloading or missing</span><span>Not out yet</span></p>
  {#if !rows.length}<p class="muted">Nothing you follow comes out in this time.</p>{/if}
</div>

<style>
  ol { list-style: none; margin: 0; padding: 0; display: grid; grid-template-columns: repeat(7, minmax(0, 1fr)); gap: 6px; }
  li { min-height: 96px; padding: 8px; border-radius: var(--radius); background: var(--panel); border: 1px solid var(--line); display: grid; gap: 6px; align-content: start; }
  li:first-child { grid-column-start: var(--lead); }
  .agenda { grid-template-columns: minmax(0, 1fr); }
  .agenda li { min-height: 0; grid-column-start: auto; }
  .agenda .empty { display: none; }
  .week li { min-height: 320px; }
  .fit { width: auto; }
  .link { text-decoration: underline; text-underline-offset: 3px; }
  .legend { display: flex; gap: 20px; flex-wrap: wrap; font-size: 0.875rem; }
  .legend span { border-left: 3px solid var(--muted); padding-left: 8px; }
  .legend .have { border-color: var(--good); }
  .legend .soon { border-color: var(--accent); }
  time { color: var(--muted); font-size: 0.875rem; }
  .now { border-color: var(--accent); }
  .now time { color: var(--accent); font-weight: 700; }
  li a { display: grid; padding: 6px 8px; border-radius: 6px; background: var(--raised); border-left: 3px solid var(--muted); font-size: 0.8rem; line-height: 1.35; overflow-wrap: anywhere; }
  li a.have { border-color: var(--good); }
  li a.soon, li a.missing { border-color: var(--accent); }
  @media (min-width: 801px) { .name { display: none; } li:nth-child(-n + 7) .name, .agenda .name { display: inline; } }
  @media (max-width: 800px) {
    ol { grid-template-columns: minmax(0, 1fr); }
    li { min-height: 0; }
    li:first-child { grid-column-start: auto; }
    .empty:not(.now) { display: none; }
    .week li { min-height: 0; }
    li a { font-size: 0.95rem; min-height: 44px; }
  }
</style>
