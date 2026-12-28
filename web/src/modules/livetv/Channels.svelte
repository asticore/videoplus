<script lang="ts">
  import { get, message } from '../../lib/api'
  import { onUpdate } from '../../lib/app.svelte'
  import { channels, chosen, day, query, time, type Channel, type Group, type Listing } from './api'
  import Details from './Details.svelte'
  import Empty from './Empty.svelte'
  import Logo from './Logo.svelte'
  import Nav from './Nav.svelte'

  let groups = $state<Group[]>([])
  let group = $state(chosen.group)
  let q = $state('')
  let list = $state<Channel[]>([])
  let total = $state(-1)
  let found = $state<Listing[]>([])
  let open = $state<Listing | null>(null)
  let error = $state('')
  let now = $state(Date.now())
  let run = 0

  async function load(more = false) {
    const mine = ++run
    error = ''
    try {
      const page = await channels({ group, q, offset: more ? list.length : 0, limit: more ? 100 : Math.min(200, Math.max(100, list.length)) })
      const shows = q.trim().length > 2 && !more ? await get<Listing[]>(`/api/livetv/search?${query({ q })}`) : more ? found : []
      if (mine !== run) return
      list = more ? [...list, ...page.channels] : page.channels
      total = page.total
      found = shows
    } catch (e) { if (mine === run) error = message(e) }
  }
  async function loadGroups() {
    try {
      groups = await get<Group[]>('/api/livetv/groups')
      if (group && !groups.some((g) => g.id === group)) group = 0
    } catch (e) { error = message(e) }
  }
  void loadGroups()
  $effect(() => {
    chosen.group = group
    void q
    const wait = setTimeout(() => load(), q ? 250 : 0)
    return () => clearTimeout(wait)
  })
  // Programmes change, so look again every minute.
  $effect(() => {
    const tick = setInterval(() => { now = Date.now(); if (list.some((c) => c.now && c.now.stop < now)) void load() }, 30000)
    return () => clearInterval(tick)
  })
  $effect(() => onUpdate((u) => {
    if (u.type === 'livetv.channels') void loadGroups()
    if (u.type === 'livetv.channels' || u.type === 'livetv.guide') void load()
  }))
</script>

<div class="stack">
  <Nav />
  <div class="filters">
    <select aria-label="Group" bind:value={group}>
      <option value={0}>All groups</option>
      {#each groups as g (g.id)}<option value={g.id}>{g.name} ({g.channels})</option>{/each}
    </select>
    <input type="search" aria-label="Search channels and programmes" placeholder="Search channels and programmes" bind:value={q} />
  </div>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if total === 0 && !found.length}<Empty filtered={!!q || !!group} />{/if}
  <ul class="channels">
    {#each list as c (c.id)}
      <li>
        <a href="/livetv/watch/{c.id}" class={{ off: !c.working }}>
          <Logo src={c.logo} name={c.name} />
          <span class="text">
            <strong>{#if c.number}<span class="muted number">{c.number}</span>{/if}{c.name}</strong>
            {#if !c.working}<span class="muted">Did not work last time</span>
            {:else if c.now}
              <span class="line">{c.now.title}</span>
              <progress aria-hidden="true" max={c.now.stop - c.now.start} value={now - c.now.start}></progress>
              {#if c.next}<span class="line muted">{time(c.next.start)} {c.next.title}</span>{/if}
            {:else}<span class="muted">{c.group}</span>{/if}
          </span>
        </a>
      </li>
    {/each}
  </ul>
  {#if list.length < total}<button onclick={() => load(true)}>Show more ({total - list.length} left)</button>{/if}
  {#if found.length}
    <h2>Programmes</h2>
    <ul class="list">
      {#each found as p (`${p.channelId}-${p.id}`)}
        <li><span class="break"><strong>{p.title}</strong><br /><span class="muted">{p.channel} · {day(p.start)} {time(p.start)}</span></span><button onclick={() => (open = p)}>Details</button></li>
      {/each}
    </ul>
  {/if}
</div>
{#if open}<Details programme={open} channel={{ id: open.channelId, name: open.channel, catchupDays: 0 }} close={() => (open = null)} />{/if}

<style>
  .filters { display: grid; grid-template-columns: minmax(140px, 260px) minmax(0, 1fr); gap: 12px; }
  .channels { list-style: none; margin: 0; padding: 0; display: grid; grid-template-columns: repeat(auto-fill, minmax(min(100%, 300px), 1fr)); gap: 10px; }
  a { display: flex; gap: 14px; align-items: center; height: 100%; padding: 12px; border-radius: 12px; background: var(--panel); border: 1px solid var(--line); }
  a:hover { background: var(--raised); }
  .off { opacity: 0.6; }
  .text { display: grid; min-width: 0; flex: 1; font-size: 0.9rem; gap: 2px; }
  strong, .line { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  strong { font-size: 1rem; }
  .number { margin-right: 8px; }
  progress { width: 100%; height: 4px; appearance: none; border: 0; border-radius: 2px; overflow: hidden; background: var(--line); }
  progress::-webkit-progress-bar { background: var(--line); }
  progress::-webkit-progress-value { background: var(--accent); }
  progress::-moz-progress-bar { background: var(--accent); }
</style>
