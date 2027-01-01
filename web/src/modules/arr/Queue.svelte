<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { onUpdate } from '../../lib/app.svelte'
  import { bytes, when } from '../../lib/format'
  import AddDownload from './AddDownload.svelte'
  import Fix from './Fix.svelte'
  import Limits from './Limits.svelte'
  import Tabs from './Tabs.svelte'
  import Detail from './Transfer.svelte'
  import { speed, type DownloadsView, type Program, type Speed, type Transfer } from './types'
  import { stateName } from './words'

  let v = $state<DownloadsView | null>(null)
  let error = $state('')
  let problems = $state<string[]>([])
  let busy = $state(false)
  let adding = $state(false)
  let show = $state('all')
  let program = $state(0)
  let kind = $state('')
  let text = $state('')
  let sort = $state('queue')
  let picked = $state<string[]>([])
  let open = $state('')
  let fixing = $state('')
  let removing = $state<string[]>([])
  let files = $state(false)
  let block = $state(false)
  let again = $state(false)
  let limiting = $state<{ id: number; value: Speed; upload: boolean } | null>(null)

  const key = (t: Transfer) => `${t.clientId} ${t.id}`
  // What the queue knows comes before what the program says.
  const stage = (t: Transfer) => (t.grab && ['importing', 'attention', 'imported', 'failed'].includes(t.grab.state) ? t.grab.state : t.state)
  const groups: [string, string, string[]][] = [
    ['all', 'All', []], ['going', 'Downloading', ['downloading', 'stalled']], ['queued', 'Waiting', ['queued', 'importing']], ['paused', 'Paused', ['paused']],
    ['done', 'Finished', ['completed', 'imported']], ['attention', 'Needs you', ['attention', 'failed', 'warning']],
  ]
  const inGroup = (t: Transfer, g: string) => g === 'all' || groups.find((x) => x[0] === g)![2].includes(stage(t))
  const all = $derived(v?.downloads ?? [])
  const progress = (t: Transfer) => (t.size ? (t.size - t.left) / t.size : 0)
  const orders: Record<string, (a: Transfer, b: Transfer) => number> = {
    queue: (a, b) => Number(!a.left && a.size > 0) - Number(!b.left && b.size > 0) || (a.place || 1e9) - (b.place || 1e9) || b.addedAt - a.addedAt,
    name: (a, b) => a.label.localeCompare(b.label), progress: (a, b) => progress(b) - progress(a), speed: (a, b) => b.speed + b.up - a.speed - a.up,
    size: (a, b) => b.size - a.size, added: (a, b) => b.addedAt - a.addedAt, eta: (a, b) => (a.eta || 1e9) - (b.eta || 1e9), ratio: (a, b) => b.ratio - a.ratio,
  }
  const matching = $derived(all.filter((t) => (!program || t.clientId === program) && (!kind || (t.grab?.kind ?? '') === kind) && (!text || `${t.label} ${t.name}`.toLowerCase().includes(text.toLowerCase()))))
  const shown = $derived(matching.filter((t) => inGroup(t, show)).sort(orders[sort]))
  const kinds = $derived([...new Set(all.map((t) => t.grab?.kind).filter((k) => !!k))] as string[])
  const chosen = $derived(all.filter((t) => picked.includes(key(t))))
  const programOf = (t: Transfer): Program | undefined => v?.programs.find((p) => p.id === t.clientId)
  const can = (l: Transfer[], what: string) => l.length > 0 && l.every((t) => programOf(t)?.can.includes(what))

  const load = () => get<DownloadsView>('/api/arr/downloads').then((r) => { v = r; error = '' }, (e) => (error = message(e)))
  // One request at a time, and none while nobody looks.
  $effect(() => {
    let gone = false
    let timer: ReturnType<typeof setTimeout>
    const next = async () => {
      if (!document.hidden) await load()
      if (!gone) timer = setTimeout(next, 3000)
    }
    void next()
    return () => { gone = true; clearTimeout(timer) }
  })
  $effect(() => onUpdate((u) => { if (u.type === 'arr.queue') void load() }))

  async function run(fn: () => Promise<unknown>) {
    busy = true
    problems = []
    try { await fn(); await load() } catch (e) { problems = [message(e)] }
    busy = false
  }
  const act = (l: Transfer[], what: string, more: object = {}) => run(async () => {
    const r = await api<{ problems: string[] }>('POST', '/api/arr/downloads/act', { do: what, items: l.map((t) => ({ clientId: t.clientId, id: t.id })), ...more })
    problems = r.problems
  })
  const toRemove = $derived(all.filter((t) => removing.includes(key(t))))
  const askRemove = (l: Transfer[]) => { removing = l.map(key); files = block = again = false }
  async function remove() {
    await act(toRemove, 'remove', { files, block, search: block && again })
    picked = picked.filter((k) => !removing.includes(k))
    removing = []
  }
  function left(sec: number): string {
    if (sec <= 0 || sec > 8_000_000) return ''
    return sec < 3600 ? `${Math.max(1, Math.round(sec / 60))} min left` : `${Math.floor(sec / 3600)} h ${Math.round((sec % 3600) / 60)} min left`
  }
  const line = (t: Transfer) => {
    const s = stage(t)
    const working = ['downloading', 'stalled', 'paused', 'queued'].includes(s)
    return [
      s === 'completed' && !t.grab ? (t.up ? 'Sharing' : 'Finished') : stateName(s), working && t.size ? `${Math.floor(progress(t) * 100)}% of ${bytes(t.size)}` : t.size ? bytes(t.size) : '',
      t.speed && t.left ? `${speed(t.speed)} down` : '', t.up ? `${speed(t.up)} up` : '', s === 'downloading' ? left(t.eta) : '', t.seeds || t.peers ? `${t.seeds} seeds, ${t.peers} peers` : '', t.ratio >= 0.01 ? `ratio ${t.ratio.toFixed(2)}` : '',
    ].filter(Boolean).join(' · ')
  }
</script>

{#snippet removal()}
  <div class="ask stack" role="group" aria-label="Remove">
    <p>{toRemove.length === 1 ? `Remove ${toRemove[0].label}?` : `Remove ${toRemove.length} downloads?`}</p>
    <label class="check"><input type="checkbox" bind:checked={files} />Also delete what was downloaded. Files that are in the library stay there</label>
    <label class="check"><input type="checkbox" bind:checked={block} />Never download {toRemove.length === 1 ? 'this release' : 'these releases'} again</label>
    {#if block}<label class="check"><input type="checkbox" bind:checked={again} />Look for another one now</label>{/if}
    <div class="row"><button class="danger" disabled={busy} onclick={remove}>{files ? 'Remove and delete files' : 'Remove'}</button><button class="quiet" onclick={() => (removing = [])}>Cancel</button></div>
  </div>
{/snippet}

<Tabs />
<div class="stack">
  <div class="row spread"><h1>Downloads</h1><button class={{ primary: !adding }} onclick={() => (adding = !adding)}>{adding ? 'Close' : 'Add downloads'}</button></div>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#each problems as p (p)}<p class="error" role="alert">{p}</p>{/each}
  {#if adding}<AddDownload done={() => void load()} />{/if}

  {#if v}
    <div class="programs">
      {#each v.programs as p (p.id)}
        <section class="panel">
          <div class="row spread"><strong>{p.name}</strong>{#if p.can.includes('speed') && !p.error}<button class="quiet small" onclick={() => (limiting = limiting?.id === p.id ? null : { id: p.id, value: { ...p.status.limit }, upload: p.protocol === 'torrent' })}>Limit speed</button>{/if}</div>
          {#if p.error}<p class="error">{p.error}</p>
          {:else}<p class="numbers"><span>{speed(p.status.down)} down</span>{#if p.protocol === 'torrent'}<span>{speed(p.status.up)} up</span>{/if}</p>
            <small class="muted">{[p.status.limit.down ? `at most ${speed(p.status.limit.down)} down` : '', p.status.limit.up ? `at most ${speed(p.status.limit.up)} up` : '', p.status.free ? `${bytes(p.status.free)} free` : ''].filter(Boolean).join(' · ') || 'No speed limit'}</small>{/if}
          {#if limiting?.id === p.id}
            <form class="stack ask" onsubmit={(e) => { e.preventDefault(); const l = limiting!; void run(() => api('PUT', `/api/arr/clients/${l.id}/speed`, l.value)).then(() => (limiting = null)) }}>
              <Limits bind:value={limiting.value} upload={limiting.upload} />
              <div class="row"><button class="primary" disabled={busy}>Save</button><button type="button" class="quiet" onclick={() => (limiting = null)}>Cancel</button></div>
            </form>
          {/if}
        </section>
      {:else}<p class="muted">There is no download program. <a class="link" href="/settings/arr-1">Add one</a></p>{/each}
    </div>

    {#if all.length}
      <div class="row chips" role="group" aria-label="Show">
        {#each groups as [id, name] (id)}
          {const n = $derived(matching.filter((t) => inGroup(t, id)).length)}
          {#if n || id === 'all' || id === show}<button aria-pressed={show === id} class={{ quiet: show !== id }} onclick={() => (show = id)}>{name} <small class="muted">{n}</small></button>{/if}
        {/each}
      </div>
      <div class="row">
        <input class="find" type="search" placeholder="Find a download" aria-label="Find a download" bind:value={text} />
        {#if v.programs.length > 1}<select class="fit" aria-label="Program" bind:value={program}><option value={0}>Every program</option>{#each v.programs as p (p.id)}<option value={p.id}>{p.name}</option>{/each}</select>{/if}
        {#if kinds.length > 1}<select class="fit" aria-label="Kind" bind:value={kind}><option value="">Every kind</option>{#each kinds as k (k)}<option value={k}>{k[0].toUpperCase() + k.slice(1)}</option>{/each}</select>{/if}
        <select class="fit" aria-label="Order" bind:value={sort}>
          <option value="queue">In the order of the queue</option><option value="added">Newest first</option><option value="name">By name</option><option value="progress">Most complete first</option>
          <option value="speed">Fastest first</option><option value="eta">Ready soonest first</option><option value="size">Largest first</option><option value="ratio">Most shared first</option>
        </select>
      </div>
      <div class="row bulk">
        <label class="check"><input type="checkbox" checked={shown.length > 0 && shown.every((t) => picked.includes(key(t)))} indeterminate={chosen.length > 0 && !shown.every((t) => picked.includes(key(t)))} onchange={(e) => (picked = e.currentTarget.checked ? shown.map(key) : [])} />{chosen.length ? `${chosen.length} selected` : 'Select all'}</label>
        {#if chosen.length}
          {#if can(chosen, 'pause')}<button disabled={busy} onclick={() => act(chosen, 'pause')}>Pause</button><button disabled={busy} onclick={() => act(chosen, 'resume')}>Resume</button>{/if}
          {#if can(chosen, 'order')}<select class="fit" aria-label="Move in the queue" disabled={busy} value="" onchange={(e) => { const w = e.currentTarget.value; e.currentTarget.value = ''; void act(chosen, w) }}><option value="" disabled>Move in the queue</option><option value="top">To the top</option><option value="up">Up</option><option value="down">Down</option><option value="bottom">To the bottom</option></select>{/if}
          {#if can(chosen, 'check')}<button disabled={busy} onclick={() => act(chosen, 'check')}>Check files</button>{/if}
          {#if can(chosen, 'announce')}<button disabled={busy} onclick={() => act(chosen, 'announce')}>Find more people</button>{/if}
          <button class="danger" disabled={busy} onclick={() => askRemove(chosen)}>Remove</button>
        {/if}
      </div>
      {#if removing.length > 1}<section class="panel">{@render removal()}</section>{/if}
    {:else if !v.waiting.length}<p class="muted">Nothing is downloading.</p>{/if}

    <ul class="downloads">
      {#each shown as t (key(t))}
        {const s = $derived(stage(t))}
        {const p = $derived(programOf(t))}
        <li class="panel stack">
          <div class="top">
            <input type="checkbox" aria-label="Select {t.label}" value={key(t)} bind:group={picked} />
            <div class="grow">
              <strong class="break">{#if t.grab?.titleId}<a href="/arr/title/{t.grab.titleId}">{t.label}</a>{:else}{t.label}{/if}</strong>
              {#if t.name && t.name !== t.label}<small class="muted break">{t.name}</small>{/if}
              <small class="muted">{[p?.name, t.place && t.left ? `number ${t.place} in the queue` : '', t.grab ? '' : 'not in the queue of Video Plus'].filter(Boolean).join(' · ')}</small>
            </div>
            <div class="row actions">
              {#if s === 'attention' && t.grab?.titleId}<button class="primary" onclick={() => (fixing = fixing === key(t) ? '' : key(t))}>Sort it out</button>{/if}
              {#if p?.can.includes('pause')}<button disabled={busy} onclick={() => act([t], t.state === 'paused' ? 'resume' : 'pause')}>{t.state === 'paused' ? 'Resume' : 'Pause'}</button>{/if}
              {#if p && !p.error}<button class="quiet" aria-expanded={open === key(t)} onclick={() => (open = open === key(t) ? '' : key(t))}>Details</button>{/if}
              <button class="quiet danger" onclick={() => (removing.length === 1 && removing[0] === key(t) ? (removing = []) : askRemove([t]))}>Remove</button>
            </div>
          </div>
          {#if t.left || !t.size}<progress max="1" value={progress(t)} aria-label="Progress of {t.label}"></progress>{/if}
          <p class={s === 'attention' || s === 'failed' ? 'warn' : 'muted'}>{line(t)}</p>
          {#if t.grab?.message && t.grab.message !== t.message}<p class={['break', s === 'attention' ? 'warn' : 'muted']}>{t.grab.message}</p>{/if}
          {#if t.message}<p class="muted break">{t.message}</p>{/if}
          {#if fixing === key(t) && t.grab}<Fix grab={t.grab} done={() => { fixing = ''; void load() }} />{/if}
          {#if removing.length === 1 && removing[0] === key(t)}{@render removal()}{/if}
          {#if open === key(t) && p}<Detail {t} program={p} />{/if}
        </li>
      {:else}{#if all.length}<li class="muted">No download matches this.</li>{/if}{/each}
    </ul>

    {#if v.waiting.length}
      <section class="panel">
        <h2>Waiting for something better</h2>
        <ul class="list">
          {#each v.waiting as w (w.id)}
            <li><div class="grow"><a href="/arr/title/{w.titleId}"><strong>{w.label}</strong></a><small class="muted break">{w.release.name}</small><small class="muted">Downloads {when(w.until)} unless a better one appears</small></div>
              <button disabled={busy} onclick={() => run(() => api('POST', `/api/arr/waiting/${w.id}/grab`))}>Download now</button>
              <button class="quiet" disabled={busy} onclick={() => run(() => api('DELETE', `/api/arr/waiting/${w.id}`))}>Forget it</button></li>
          {/each}
        </ul>
      </section>
    {/if}
  {:else if !error}<p class="muted">Loading…</p>{/if}
</div>

<style>
  .programs { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 240px), 1fr)); gap: 12px; align-items: start; }
  .programs .panel { display: grid; gap: 4px; align-content: start; padding: 14px 18px; }
  .small { min-height: 32px; padding: 0 8px; margin-right: -8px; color: var(--muted); }
  .numbers { display: flex; gap: 18px; font-size: 1.15rem; font-variant-numeric: tabular-nums; }
  .chips { gap: 4px; }
  .find { flex: 1 1 200px; max-width: 360px; }
  .fit { width: auto; }
  .bulk { min-height: 44px; }
  .downloads { list-style: none; margin: 0; padding: 0; display: grid; gap: 12px; }
  .downloads > .panel { gap: 10px; padding: 16px 18px; }
  .top { display: flex; align-items: flex-start; gap: 14px; }
  .top > input { margin-top: 3px; }
  .grow { flex: 1 1 240px; min-width: 0; display: grid; gap: 2px; }
  .actions { gap: 4px; justify-content: flex-end; }
  progress { width: 100%; height: 8px; accent-color: var(--accent); }
  .warn { color: var(--accent); }
  .ask { border-top: 1px solid var(--line); padding-top: 12px; }
  .panel > .ask:only-child { border: 0; padding: 0; }
  .link { text-decoration: underline; text-underline-offset: 3px; }
  @media (max-width: 700px) { .top { flex-wrap: wrap; } .top .grow { flex-basis: calc(100% - 40px); } .actions { justify-content: flex-start; } .list > li { flex-wrap: wrap; } }
</style>
