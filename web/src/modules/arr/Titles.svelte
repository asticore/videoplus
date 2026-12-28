<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { app, onUpdate } from '../../lib/app.svelte'
  import { go } from '../../lib/router.svelte'
  import Poster from './Poster.svelte'
  import Problems from './Problems.svelte'
  import Tabs from './Tabs.svelte'
  import type { Overview, Profile, Title } from './types'

  let overview = $state<Overview | null>(null)
  let titles = $state<Title[]>([])
  let profiles = $state<Profile[]>([])
  let kind = $state('')
  let show = $state('all')
  let term = $state('')
  let choosing = $state(false)
  let chosen = $state<number[]>([])
  let error = $state('')
  let said = $state('')

  async function load() {
    try {
      ;[overview, titles, profiles] = await Promise.all([get<Overview>('/api/arr/overview'), get<Title[]>('/api/arr/titles'), get<Profile[]>('/api/arr/profiles')])
    } catch (e) { error = message(e) }
  }
  // Only admins follow titles. Everyone else goes to their requests.
  const admin = $derived(app.user?.role === 'admin')
  $effect(() => {
    if (!app.user) return
    if (admin) void load()
    else go('/arr/requests', true)
  })
  $effect(() => onUpdate((u) => { if (admin && u.type === 'arr.titles') void load() }))

  const used = $derived(overview?.kinds.filter((k) => titles.some((t) => t.kind === k.id)) ?? [])
  const shown = $derived(titles.filter((t) =>
    (!kind || t.kind === kind) && (!term || t.title.toLowerCase().includes(term.toLowerCase()))
    && (show === 'all' || (show === 'missing' && t.monitored && t.have < t.units) || (show === 'complete' && t.units > 0 && t.have >= t.units) || (show === 'paused' && !t.monitored))))
  const kinds = $derived(new Set(titles.filter((t) => chosen.includes(t.id)).map((t) => t.kind)))

  async function change(body: Record<string, unknown>, text: string) {
    error = ''
    try {
      await api('PUT', '/api/arr/titles', { ids: chosen, ...body })
      said = text
      await load()
    } catch (e) { error = message(e) }
  }
  function status(t: Title): string {
    if (!t.monitored) return t.have ? `Not following, ${t.have} on disk` : 'Not following'
    const single = overview?.kinds.find((k) => k.id === t.kind)?.single
    if (single) return t.have ? 'On disk' : t.units ? 'Missing' : 'Not out yet'
    return t.units ? `${t.have} of ${t.units}` : 'Not out yet'
  }
</script>

<Tabs />
<div class="stack">
  <div class="row spread">
    <h1>Following</h1>
    <div class="row">
      {#if titles.length}<button onclick={() => { choosing = !choosing; chosen = [] }}>{choosing ? 'Done' : 'Select'}</button>{/if}
      <a class="button primary" href="/arr/add">Add a title</a>
    </div>
  </div>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if overview}
    <Problems list={overview.health} />
    {#if titles.length}
      <div class="filters">
        <input type="search" placeholder="Filter by name" aria-label="Filter by name" bind:value={term} />
        {#if used.length > 1}<select aria-label="Kind" bind:value={kind}><option value="">Everything</option>{#each used as k (k.id)}<option value={k.id}>{k.name}</option>{/each}</select>{/if}
        <select aria-label="Status" bind:value={show}>
          <option value="all">Any status</option><option value="missing">Something is missing</option><option value="complete">Complete</option><option value="paused">Not following</option>
        </select>
      </div>
      {#if choosing}
        <div class="panel row" role="group" aria-label="Change the selected titles">
          <strong>{chosen.length} selected</strong>
          <button class="quiet" onclick={() => (chosen = chosen.length === shown.length ? [] : shown.map((t) => t.id))}>{chosen.length === shown.length ? 'Select none' : 'Select all'}</button>
          <button disabled={!chosen.length} onclick={() => change({ monitored: true }, 'Following them.')}>Follow</button>
          <button disabled={!chosen.length} onclick={() => change({ monitored: false }, 'Stopped following them.')}>Stop following</button>
          {#if kinds.size === 1}
            <select class="fit" aria-label="Give a quality profile" value="" onchange={(e) => { const id = Number(e.currentTarget.value); e.currentTarget.value = ''; void change({ profileId: id }, 'Profile changed.') }}>
              <option value="" disabled>Change quality profile</option>
              {#each profiles.filter((p) => kinds.has(p.kind)) as p (p.id)}<option value={p.id}>{p.name}</option>{/each}
            </select>
          {/if}
          {#if said}<span role="status" class="muted">{said}</span>{/if}
        </div>
      {/if}
      <div class="grid">
        {#each shown as t (t.id)}
          {#snippet face()}
            <Poster src={t.poster} title={t.title} />
            <strong>{t.title}</strong>
            <span class={['small', t.monitored && t.units > t.have ? 'warn' : 'muted']}>{status(t)}</span>
          {/snippet}
          {#if choosing}
            <label class={['card', { on: chosen.includes(t.id) }]}><input type="checkbox" value={t.id} bind:group={chosen} aria-label={t.title} />{@render face()}</label>
          {:else}<a class="card" href="/arr/title/{t.id}">{@render face()}</a>{/if}
        {:else}<p class="muted">Nothing matches.</p>{/each}
      </div>
    {:else}
      <section class="panel stack">
        <h2>Nothing here yet</h2>
        <p class="muted">Add a title, and Video Plus looks for it at your sources, downloads it, names it and puts it in the right library.</p>
      </section>
    {/if}
  {:else if !error}<p class="muted">Loading…</p>{/if}
</div>

<style>
  .filters { display: grid; grid-template-columns: repeat(auto-fit, minmax(180px, 1fr)); gap: 12px; }
  .card { position: relative; display: grid; gap: 4px; align-content: start; min-width: 0; }
  .card strong { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  label.card { cursor: pointer; }
  label.card input { position: absolute; top: 10px; left: 10px; width: 26px; height: 26px; }
  .on { outline: 2px solid var(--accent); outline-offset: 4px; border-radius: var(--radius); }
  .small { font-size: 0.875rem; }
  .warn { color: var(--accent); }
  .fit { width: auto; }
</style>
