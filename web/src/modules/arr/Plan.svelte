<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { bytes } from '../../lib/format'
  import { code, type SortPlan, type SortRow, type Title, type TitleDetail } from './types'

  /** A preview of moves, to choose from and start. fix lets a person say what a file is. */
  let { plan, done, close, fix = false, start = 'Start' }: { plan: SortPlan; done: () => void; close?: () => void; fix?: boolean; start?: string } = $props()

  let busy = $state(false)
  let error = $state('')
  let show = $state('all')
  // A new plan makes a new one of these.
  // svelte-ignore state_referenced_locally
  let rows = $state(plan.rows)
  // svelte-ignore state_referenced_locally
  let picks = $state<Record<string, boolean>>(Object.fromEntries(plan.rows.map((r) => [r.source, !r.problem])))
  const seen = $derived(rows.filter((r) => show === 'all' || (show === 'problem' ? !!r.problem : show === 'unsure' ? !r.problem && !r.sure : !r.problem && r.sure)))
  const chosen = $derived(rows.filter((r) => !r.problem && picks[r.source]))
  const every = $derived(seen.filter((r) => !r.problem))

  let fixing = $state('')
  let titles = $state<Title[]>([])
  let title = $state(0)
  let detail = $state<TitleDetail | null>(null)
  let units = $state<number[]>([])

  async function run(fn: () => Promise<unknown>) {
    busy = true
    error = ''
    try { await fn() } catch (e) { error = message(e) }
    busy = false
  }
  const go = () => run(async () => { await api('POST', '/api/arr/sort', { id: plan.id, sources: chosen.map((r) => r.source) }); done() })
  const open = (r: SortRow) => run(async () => {
    fixing = r.source
    title = 0
    detail = null
    if (!titles.length) titles = await get<Title[]>('/api/arr/titles')
  })
  const pick = () => run(async () => { units = []; detail = title ? await get<TitleDetail>(`/api/arr/titles/${title}`) : null })
  const save = () => run(async () => {
    const r = await api<SortRow>('POST', `/api/arr/sort/${plan.id}/fix`, { source: fixing, titleId: title, units, quality: '' })
    rows = rows.map((x) => (x.source === r.source ? r : x))
    picks[r.source] = !r.problem
    fixing = ''
  })
  // A movie has one unit without a number.
  const several = $derived((detail?.unitList ?? []).some((u) => u.number > 0))
  // What both paths start with is left out of the second one.
  const short = (r: SortRow) => {
    const [a, b] = [r.source.split('/'), r.target.split('/')]
    let i = 0
    while (i < b.length - 1 && a[i] === b[i]) i++
    return i > 1 ? `…/${b.slice(i).join('/')}` : r.target
  }
  const base = (p: string) => p.slice(p.lastIndexOf('/') + 1)
</script>

<div class="stack">
  <div class="row">
    <strong>{chosen.length} of {rows.length} chosen</strong>
    {#if rows.some((r) => r.problem || !r.sure)}
      <select class="fit" aria-label="Show" bind:value={show}><option value="all">All files</option><option value="ready">Ready</option><option value="unsure">Title guessed from the name</option><option value="problem">Has a problem</option></select>
    {/if}
    {#if every.length}<button class="quiet" onclick={() => { const on = !every.every((r) => picks[r.source]); for (const r of every) picks[r.source] = on }}>{every.every((r) => picks[r.source]) ? 'Choose none' : 'Choose all'}</button>{/if}
  </div>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  <ul class="list">
    {#each seen.slice(0, 500) as r (r.source)}
      <li>
        <input type="checkbox" checked={picks[r.source] ?? false} disabled={busy || !!r.problem} aria-label="Move {base(r.source)}" onchange={(e) => (picks[r.source] = e.currentTarget.checked)} />
        <div class="grow">
          <span class="break">{r.source}</span>
          {#if r.problem}<small class="error">{r.problem}</small>{:else}<small class="break" title={r.target}>{r.source.slice(0, r.source.lastIndexOf('/')) === r.target.slice(0, r.target.lastIndexOf('/')) ? 'New name' : 'Goes to'}: {short(r)}</small>{/if}
          <small class="muted">{[r.label, bytes(r.size), r.sure || r.problem ? '' : 'Title taken from the name only'].filter(Boolean).join(' · ')}</small>
          {#if fixing === r.source}
            <form class="stack" onsubmit={(e) => { e.preventDefault(); void save() }}>
              <label>What is it?<select bind:value={title} onchange={pick}><option value={0} disabled>Choose a title you follow</option>{#each titles as t (t.id)}<option value={t.id}>{t.title}{t.year ? ` (${t.year})` : ''}</option>{/each}</select></label>
              {#if several}<label>Which ones? Hold Ctrl or Cmd for more than one<select multiple size="6" bind:value={units}>{#each detail!.unitList as u (u.id)}<option value={u.id}>{code(u)} {u.title}</option>{/each}</select></label>{/if}
              <div class="row"><button disabled={busy || !title || (several && !units.length)}>Use this</button><button type="button" class="quiet" onclick={() => (fixing = '')}>Cancel</button><a class="button quiet" href="/arr/add">Follow another title</a></div>
            </form>
          {/if}
        </div>
        {#if fix && fixing !== r.source}<button class="quiet" disabled={busy} aria-label="Change what {base(r.source)} is" onclick={() => open(r)}>Change</button>{/if}
      </li>
    {:else}<li><p class="muted">{rows.length ? 'None of them.' : 'Nothing to change.'}</p></li>{/each}
  </ul>
  {#if seen.length > 500}<p class="muted">The first 500 are shown. All the chosen ones are done.</p>{/if}
  <div class="row">
    {#if rows.length || close}<button class="primary" disabled={busy || (!chosen.length && rows.length > 0) || !rows.length} onclick={go}>{start}</button>{/if}
    {#if close}<button class="quiet" onclick={close}>Close</button>{/if}
  </div>
</div>

<style>
  .grow { flex: 1; min-width: 0; display: grid; gap: 2px; }
  .fit { width: auto; }
  li > input { width: 26px; height: 26px; }
  select[multiple] { height: auto; padding: 8px; }
</style>
