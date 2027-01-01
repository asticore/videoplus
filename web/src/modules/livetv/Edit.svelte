<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { onUpdate } from '../../lib/app.svelte'
  import { query, type Channel, type ChannelDetail, type Group } from './api'
  import EditChannel from './EditChannel.svelte'
  import Logo from './Logo.svelte'
  import Nav from './Nav.svelte'

  let groups = $state<Group[]>([])
  let group = $state(0)
  let find = $state('')
  let q = $state('')
  let only = $state('')
  let list = $state<Channel[]>([])
  let total = $state(-1)
  let ticked = $state<number[]>([])
  let open = $state<ChannelDetail | null>(null)
  let dup = $state<Channel[][] | null>(null)
  let error = $state('')
  let run = 0
  const current = $derived(groups.find((g) => g.id === group))
  const place = $derived(groups.findIndex((g) => g.id === group))
  const shownGroups = $derived(groups.filter((g) => g.name.toLowerCase().includes(find.trim().toLowerCase())))

  async function loadGroups() {
    groups = await get<Group[]>('/api/livetv/groups?all=1')
    if (group && !groups.some((g) => g.id === group)) group = 0
  }
  async function load(more = false) {
    const mine = ++run
    const page = await get<{ channels: Channel[]; total: number }>(`/api/livetv/channels?${query({ all: 1, group, q, only, offset: more ? list.length : 0, limit: more ? 100 : Math.min(200, Math.max(100, list.length)) })}`)
    if (mine !== run) return
    list = more ? [...list, ...page.channels] : page.channels
    total = page.total
  }
  /** Does something, shows what went wrong, and reads the lists again. */
  async function act(fn: () => Promise<unknown>) {
    error = ''
    try { await fn() } catch (e) { error = message(e) }
    await Promise.all([loadGroups(), load()]).catch((e) => (error = message(e)))
  }
  void loadGroups().catch((e) => (error = message(e)))
  $effect(() => {
    void [group, only, q]
    ticked = []
    const wait = setTimeout(() => load().catch((e) => (error = message(e))), q ? 250 : 0)
    return () => clearTimeout(wait)
  })
  $effect(() => onUpdate((u) => { if (u.type === 'livetv.channels') void Promise.all([loadGroups(), load()]).catch(() => {}) }))

  const setGroup = (g: Group, body: Partial<Group>) => act(() => api('PUT', `/api/livetv/groups/${g.id}`, body))
  const setGroups = (ids: number[], hidden: boolean) => act(() => api('PUT', '/api/livetv/groups', { ids, hidden }))
  const bulk = (body: object) => act(async () => { await api('POST', '/api/livetv/channels/bulk', { ids: ticked, ...body }); ticked = [] })

  /** Numbers the chosen channels in the order they are shown. */
  function number() {
    const from = Number(prompt('Number these channels in the order shown, starting from', list.find((c) => ticked.includes(c.id))?.number || '1'))
    if (!from) return
    void bulk({ ids: list.filter((c) => ticked.includes(c.id)).map((c) => c.id), from: Math.round(from) })
  }

  // Moving: drag with a mouse, or use the arrows.
  let dragged = $state(0)
  function shift<T extends { id: number }>(rows: T[], i: number, by: number, path: string) {
    const before = by < 0 ? rows[i - 1]?.id : rows[i + 2]?.id ?? 0
    if (by < 0 && !before) return
    void act(() => api('POST', `/api/livetv/${path}/${rows[i].id}/move`, { before }))
  }
  function drop(path: string, before: number) {
    const id = dragged
    dragged = 0
    if (id && id !== before) void act(() => api('POST', `/api/livetv/${path}/${id}/move`, { before }))
  }
  function rename(g: Group) {
    const name = prompt('Name of the group. A name that exists joins the two groups.', g.name)
    if (name) void setGroup(g, { name })
  }
  const merge = (sets: Channel[][]) => act(async () => {
    await api('POST', '/api/livetv/merge', { sets: sets.map((s) => ({ keep: s[0].id, merge: s.slice(1).map((c) => c.id) })) })
    dup = await get<Channel[][]>('/api/livetv/duplicates')
  })
  const joinTicked = () => merge([ticked.map((id) => list.find((c) => c.id === id)!)]).then(() => { ticked = []; dup = null })
</script>

<div class="stack">
  <Nav />
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if dup}
    <section class="panel stack">
      <div class="row spread"><h2>Channels that look the same</h2><button class="quiet" onclick={() => (dup = null)}>Close</button></div>
      {#if dup.length}
        <p class="muted">Joining makes one channel with several addresses. The first is used, and the next one takes over when it fails or is busy. You can split them again.</p>
        <div><button class="primary" onclick={() => merge(dup!)}>Join all {dup.length} sets</button></div>
        <ul class="list">{#each dup as set (set[0].id)}<li><span class="break">{set.map((c) => c.name).join(', ')}</span><button onclick={() => merge([set])}>Join</button></li>{/each}</ul>
      {:else}<p>No visible channels look the same.</p>{/if}
    </section>
  {/if}
  <div class="editor">
    <section class="panel side" aria-label="Groups">
      <input type="search" aria-label="Search groups" placeholder="Search groups" bind:value={find} />
      <div class="row">
        <button class="quiet" onclick={() => setGroups(shownGroups.map((g) => g.id), false)}>Show all</button>
        <button class="quiet" onclick={() => setGroups(shownGroups.map((g) => g.id), true)}>Hide all</button>
      </div>
      <ul>
        <li><button class="quiet name" aria-current={group === 0 ? 'true' : undefined} onclick={() => (group = 0)}>All channels</button></li>
        {#each shownGroups as g (g.id)}
          <li draggable="true" ondragstart={() => (dragged = g.id)} ondragover={(e) => e.preventDefault()} ondrop={() => drop('groups', g.id)}>
            <input type="checkbox" checked={!g.hidden} aria-label="Show {g.name}" onchange={() => setGroup(g, { hidden: !g.hidden })} />
            <button class={['quiet', 'name', { off: g.hidden }]} aria-current={group === g.id ? 'true' : undefined} onclick={() => (group = g.id)}>{g.name} <span class="muted">{g.channels}</span></button>
          </li>
        {/each}
      </ul>
    </section>
    <section class="stack" aria-label="Channels">
      <div class="filters">
        <input type="search" aria-label="Search channels" placeholder="Search channels" bind:value={q} />
        <select aria-label="Show" bind:value={only}><option value="">All</option><option value="dead">Not working</option><option value="noguide">Without a TV guide</option><option value="manual">Guide chosen by hand</option><option value="nologo">Without a logo</option><option value="hidden">Hidden</option></select>
        <button onclick={async () => { try { dup = await get('/api/livetv/duplicates') } catch (e) { error = message(e) } }}>Find duplicates</button>
      </div>
      {#if current}
        <div class="row">
          <button onclick={() => rename(current)}>Rename group</button>
          <button onclick={() => shift(groups, place, -1, 'groups')} disabled={!place} aria-label="Move the group up">↑</button>
          <button onclick={() => shift(groups, place, 1, 'groups')} disabled={place === groups.length - 1} aria-label="Move the group down">↓</button>
          <button onclick={() => act(() => api('POST', `/api/livetv/groups/${group}/sort`, { by: 'name' }))}>Sort by name</button>
          <button onclick={() => act(() => api('POST', `/api/livetv/groups/${group}/sort`, { by: 'number' }))}>Sort by number</button>
          <label class="check"><input type="checkbox" checked={current.kids} onchange={() => setGroup(current, { kids: !current.kids })} /> Children and guests may watch</label>
        </div>
      {/if}
      {#if list.length && !ticked.length}<div><button class="quiet" onclick={() => (ticked = list.map((c) => c.id))}>Choose all shown</button></div>{/if}
      {#if ticked.length}
        <div class="row bar">
          <strong>{ticked.length} chosen</strong>
          <button onclick={() => bulk({ hidden: true })}>Hide</button>
          <button onclick={() => bulk({ hidden: false })}>Show</button>
          <select aria-label="Move to a group" value="" onchange={(e) => bulk({ groupId: Number(e.currentTarget.value) })}><option value="" disabled>Move to</option>{#each groups as g (g.id)}<option value={g.id}>{g.name}</option>{/each}</select>
          <button disabled={ticked.length < 2} onclick={joinTicked}>Join into one</button>
          <button onclick={number}>Number…</button>
          <button title="Look for the TV guide of these channels anew" onclick={() => bulk({ match: true })}>Match guide again</button>
          <button title="Take the logos from the channel list again" onclick={() => bulk({ sourceLogo: true })}>Reset logos</button>
          <button class="quiet" onclick={() => (ticked = [])}>Clear</button>
        </div>
      {/if}
      {#if total === 0}<p class="muted">No channels here.</p>{/if}
      <ul class="channels">
        {#each list as c, i (c.id)}
          <li class={{ off: c.hidden }} draggable={group ? 'true' : undefined} ondragstart={() => (dragged = c.id)} ondragover={(e) => { if (group) e.preventDefault() }} ondrop={() => { if (group) drop('channels', c.id) }}>
            <input type="checkbox" bind:group={ticked} value={c.id} aria-label="Choose {c.name}" />
            <Logo src={c.logo} name={c.name} size={44} />
            <button class="quiet name" onclick={async () => { try { open = await get(`/api/livetv/channels/${c.id}`) } catch (e) { error = message(e) } }}>
              <span><strong>{c.number} {c.name}</strong><br /><span class="muted">{[c.hidden && 'Hidden', !group && c.group, c.guide ? `Guide: ${c.guide}` : 'No guide', c.streams > 1 && `${c.streams} addresses`].filter(Boolean).join(' · ')}{#if !c.working} · <span class="error">Not working</span>{/if}</span></span>
            </button>
            {#if group && !q && !only}
              <button class="quiet" disabled={!i} onclick={() => shift(list, i, -1, 'channels')} aria-label="Move {c.name} up">↑</button>
              <button class="quiet" disabled={i === total - 1} onclick={() => shift(list, i, 1, 'channels')} aria-label="Move {c.name} down">↓</button>
            {/if}
          </li>
        {/each}
      </ul>
      {#if list.length < total}<button onclick={() => load(true).catch((e) => (error = message(e)))}>Show more ({total - list.length} left)</button>{/if}
    </section>
  </div>
</div>
{#if open}<EditChannel channel={open} {groups} close={() => { open = null; void act(async () => {}) }} />{/if}

<style>
  .editor { display: grid; grid-template-columns: minmax(200px, 280px) minmax(0, 1fr); gap: 20px; align-items: start; }
  .side { display: grid; gap: 10px; padding: 14px; position: sticky; top: 16px; }
  .side ul { max-height: calc(100dvh - 240px); overflow-y: auto; }
  ul { list-style: none; margin: 0; padding: 0; }
  .side li, .channels li { display: flex; align-items: center; gap: 10px; }
  .name { flex: 1; min-width: 0; justify-content: flex-start; text-align: left; white-space: normal; overflow-wrap: anywhere; padding: 6px 10px; }
  .name[aria-current] { background: var(--raised); }
  .channels li { padding: 6px 0; border-top: 1px solid var(--line); }
  .off { opacity: 0.55; }
  .filters { display: grid; grid-template-columns: minmax(0, 1fr) 180px auto; gap: 10px; }
  .bar { position: sticky; top: 0; z-index: 2; padding: 10px 14px; border-radius: 12px; background: var(--panel); border: 1px solid var(--accent); }
  .bar select { width: auto; max-width: 180px; }
  @media (max-width: 760px) { .editor { grid-template-columns: minmax(0, 1fr); } .side { position: static; } .side ul { max-height: 240px; } .filters { grid-template-columns: minmax(0, 1fr); } }
</style>
