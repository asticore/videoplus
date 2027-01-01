<script lang="ts">
  import { api, get, message, type Count } from '../lib/api'
  import { app, isOn } from '../lib/app.svelte'
  import { describe, fields, ops, parse, sorts, usual, values, type Field, type Rule, type Rules } from '../lib/filters'
  import { go, location } from '../lib/router.svelte'
  import type { Snippet } from 'svelte'

  /**
   * Search, filters and order of a list of titles. They live in the address, so
   * Back, reload and bookmarks keep them: search is the name the list's own
   * route uses for the search text, and the others are rules, sort, order, seed
   * and type.
   */
  let { library, kind = '', order: orders, first = orders[0], search = 'search', hint, types, type = '', quick = [], children }: {
    library?: number; kind?: string; order: string[]; first?: string; search?: string; hint: string
    types?: [string, string][]; type?: string; quick?: string[]; children?: Snippet
  } = $props()

  const scope = $derived(library ? `library=${library}` : `kind=${kind}`)
  const chosen = $derived(new URLSearchParams(location.search))
  const rules = $derived(parse(chosen.get('rules')))
  const sort = $derived(chosen.get('sort') || first)
  const order = $derived(chosen.get('order') || usual(sort))
  const level = $derived(chosen.get('type') ?? type)
  let known = $state<Field[]>([])
  let error = $state('')
  $effect(() => { fields(scope).then((f) => (known = f), (e) => (error = message(e))) })
  const field = (id: string) => known.find((f) => f.id === id)

  function set(changes: Record<string, string>) {
    const next = new URLSearchParams(window.location.search)
    for (const [k, v] of Object.entries(changes)) v ? next.set(k, v) : next.delete(k)
    go(location.path + (next.size ? `?${next}` : ''), true)
  }
  const use = (r: Rules) => set({ rules: r.rules.length ? JSON.stringify(r) : '' })

  // One filter being added (at -1) or changed.
  let editing = $state<(Rule & { at: number }) | null>(null)
  let choices = $state<Count[]>([])
  const now = $derived(editing ? field(editing.field) : undefined)
  function start(at: number) {
    editing = at >= 0 ? { ...rules.rules[at], at } : { field: '', op: '', value: '', at }
    suggest()
  }
  function pick(id: string) {
    const f = field(id)!
    editing = { field: id, op: ops[f.type][0][0], value: f.type === 'yesno' ? 'yes' : f.type === 'date' ? '30' : '', at: editing!.at }
    suggest()
  }
  let asked = 0
  let timer = 0
  function suggest() {
    const f = editing && field(editing.field)
    choices = []
    if (!f || f.type !== 'tag') return
    if (f.values) { choices = f.values.map((value) => ({ value, count: 0 })); return }
    const mine = ++asked
    clearTimeout(timer)
    timer = window.setTimeout(() => values(scope, f.id, editing?.value ?? '', level).then((c) => { if (mine === asked) choices = c }, () => {}), 150)
  }
  $effect(() => () => { clearTimeout(timer); clearTimeout(typing) })
  function add(e: SubmitEvent) {
    e.preventDefault()
    const { at, ...rule } = editing!
    use({ ...rules, rules: at >= 0 ? rules.rules.map((r, i) => (i === at ? rule : r)) : [...rules.rules, rule] })
    editing = null
  }
  const without = (at: number) => rules.rules.filter((_, i) => i !== at)
  const has = (id: string) => rules.rules.findIndex((r) => r.field === id)
  const toggle = (id: string) => use({ ...rules, rules: has(id) >= 0 ? without(has(id)) : [...rules.rules, { field: id, op: 'is', value: 'yes' }] })

  let typing = 0
  const find = (text: string) => { clearTimeout(typing); typing = window.setTimeout(() => set({ [search]: text.trim() }), 250) }

  // A list that fills itself with what these filters find.
  let naming = $state<{ name: string; kind: string } | null>(null)
  const saved = $derived(Number(chosen.get('list')) || 0)
  const query = $derived({ library, kind, type: level, ...rules, sort, order: order === usual(sort) ? '' : order })
  async function save(e: SubmitEvent) {
    e.preventDefault()
    try {
      const l = await api<{ id: number }>('POST', '/api/watching/lists', { ...naming, rules: query })
      go(`/watching/lists/${l.id}`)
    } catch (e) { error = message(e) }
  }
  async function update() {
    try {
      const l = await get<{ name: string }>(`/api/watching/lists/${saved}`)
      await api('PUT', `/api/watching/lists/${saved}`, { name: l.name, rules: query })
      go(`/watching/lists/${saved}`)
    } catch (e) { error = message(e) }
  }
</script>

<div class="stack tight">
  <div class="bar" role="group" aria-label="Filter and sort">
    <input type="search" aria-label={hint} placeholder={hint} value={chosen.get(search) ?? ''} oninput={(e) => find(e.currentTarget.value)} />
    {#if types}
      <select aria-label="Show" value={level} onchange={(e) => set({ type: e.currentTarget.value === type ? '' : e.currentTarget.value })}>
        {#each types as [id, name] (id)}<option value={id}>{name}</option>{/each}
      </select>
    {/if}
    <select aria-label="Sort by" value={sort} onchange={(e) => set({ sort: e.currentTarget.value === first ? '' : e.currentTarget.value, order: '', seed: e.currentTarget.value === 'random' ? String(Date.now() % 1e6) : '' })}>
      {#each orders as s (s)}<option value={s}>Sort: {sorts[s]}</option>{/each}
    </select>
    {#if sort === 'random'}<button onclick={() => set({ seed: String(Date.now() % 1e6) })}>Shuffle again</button>
    {:else}<button title="Reverse the order" aria-label={order === 'asc' ? 'Lowest first. Reverse the order' : 'Highest first. Reverse the order'} onclick={() => set({ order: order === usual(sort) ? (order === 'asc' ? 'desc' : 'asc') : '' })}>{order === 'asc' ? '↑' : '↓'}</button>{/if}
    {@render children?.()}
  </div>
  <div class="bar" role="group" aria-label="Filters">
    {#each quick as id (id)}{#if field(id)}<button class={['chip', { used: has(id) >= 0 }]} aria-pressed={has(id) >= 0} onclick={() => toggle(id)}>{field(id)!.name}</button>{/if}{/each}
    {#each rules.rules as r, i (i)}
      {#if !(quick.includes(r.field) && r.value === 'yes')}
        <span class="chip used"><button class="quiet" title="Change this filter" onclick={() => start(i)}>{describe(r, field(r.field))}</button><button class="quiet" aria-label="Remove the filter {describe(r, field(r.field))}" onclick={() => use({ ...rules, rules: without(i) })}>✕</button></span>
      {/if}
    {/each}
    <button class="chip" onclick={() => (editing ? (editing = null) : start(-1))} aria-expanded={!!editing}>+ Add filter</button>
    {#if rules.rules.length > 1}
      <select aria-label="How filters combine" value={rules.any ? 'any' : 'all'} onchange={(e) => use({ rules: rules.rules, any: e.currentTarget.value === 'any' })}>
        <option value="all">All must match</option><option value="any">One is enough</option>
      </select>
    {/if}
    {#if rules.rules.length || chosen.get(search)}<button class="chip quiet" onclick={() => set({ rules: '', [search]: '' })}>Clear</button>{/if}
    {#if isOn('watching') && rules.rules.length}
      {#if saved}<button class="chip" onclick={update}>Update the list</button>
      {:else}<button class="chip quiet" onclick={() => (naming = naming ? null : { name: '', kind: 'playlist' })}>Save as a list</button>{/if}
    {/if}
  </div>
  {#if editing}
    <form class="panel edit" onsubmit={add}>
      <select aria-label="What to filter by" required value={editing.field} onchange={(e) => pick(e.currentTarget.value)}>
        <option value="" disabled>Filter by…</option>{#each known as f (f.id)}<option value={f.id}>{f.name}</option>{/each}
      </select>
      {#if now}
        {#if now.type === 'yesno'}
          <select aria-label="Yes or no" bind:value={editing.value}><option value="yes">Yes</option><option value="no">No</option></select>
        {:else}
          <select aria-label="How to compare" bind:value={editing.op} onchange={() => { if (now!.type === 'date') editing!.value = editing!.op.endsWith('last') ? '30' : '' }}>{#each ops[now.type] as [id, name] (id)}<option value={id}>{name}</option>{/each}</select>
          {#if now.values}
            <select aria-label="Value" required bind:value={editing.value}><option value="" disabled>Choose…</option>{#each now.values as v (v)}<option value={v}>{v}</option>{/each}</select>
          {:else if now.type === 'number' || (now.type === 'date' && editing.op.endsWith('last'))}
            <label class="unit"><input aria-label="Value" type="number" step="any" required bind:value={() => editing!.value, (v) => (editing!.value = String(v ?? ''))} />{now.type === 'date' ? 'days' : (now.unit ?? '')}</label>
          {:else if now.type === 'date'}<input aria-label="Value" type="date" required bind:value={editing.value} />
          {:else}
            <!-- svelte-ignore a11y_autofocus -->
            <input aria-label="Value" required autofocus list="filter-values" autocomplete="off" bind:value={editing.value} oninput={suggest} />
            <datalist id="filter-values">{#each choices as c (c.value)}<option value={c.value}>{c.count ? `${c.count} titles` : ''}</option>{/each}</datalist>
          {/if}
        {/if}
        <button class="primary">{editing.at >= 0 ? 'Change' : 'Add'}</button>
      {/if}
      <button type="button" class="quiet" onclick={() => (editing = null)}>Cancel</button>
      {#if now?.type === 'tag' && !now.values && choices.length && !editing.value}
        <div class="bar suggestions">{#each choices.slice(0, 14) as c (c.value)}<button type="button" class="chip" onclick={() => (editing!.value = c.value)}>{c.value}{c.count ? ` (${c.count})` : ''}</button>{/each}</div>
      {/if}
    </form>
  {/if}
  {#if naming}
    <form class="panel edit" onsubmit={save}>
      <input aria-label="Name of the list" placeholder="Name of the list" required bind:value={naming.name} />
      {#if app.user?.role === 'admin'}<select aria-label="Who sees it" bind:value={naming.kind}><option value="playlist">Only yours</option><option value="collection">For everyone</option></select>{/if}
      <button class="primary">Save</button><button type="button" class="quiet" onclick={() => (naming = null)}>Cancel</button>
      <p class="muted">The list fills itself: titles appear and leave as they match these filters.</p>
    </form>
  {/if}
  {#if error}<p class="error" role="alert">{error}</p>{/if}
</div>

<style>
  .tight { gap: 10px; }
  .bar { display: flex; flex-wrap: wrap; gap: 8px; align-items: center; }
  .bar select { width: auto; }
  .bar > input { width: 240px; }
  .chip { min-height: 36px; padding: 0 14px; border-radius: 18px; font-size: 0.9rem; }
  span.chip { display: inline-flex; align-items: center; padding: 0; overflow: hidden; }
  span.chip button { min-height: 36px; padding: 0 6px 0 14px; font-weight: 600; color: inherit; max-width: 60vw; overflow: hidden; text-overflow: ellipsis; }
  span.chip button:last-child { padding: 0 12px 0 8px; }
  .used { background: var(--accent); color: var(--on-accent); font-weight: 600; }
  .edit { display: flex; flex-wrap: wrap; gap: 8px; padding: 14px; align-items: center; }
  .edit > select, .edit > input { width: auto; flex: 0 1 240px; }
  .edit p, .suggestions { flex-basis: 100%; }
  .unit { display: flex; align-items: center; gap: 8px; }
  .unit input { width: 120px; }
  @media (max-width: 640px) { .bar > input { width: 100%; } .bar select { flex: 1 1 140px; } .edit > select, .edit > input { flex: 1 1 100%; } }
</style>
