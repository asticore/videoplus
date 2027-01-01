<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { bytes } from '../../lib/format'
  import Plan from './Plan.svelte'
  import { split, type Kind, type Profile, type RootFolder, type SortPlan, type TitleRow } from './types'

  /** What can be done to several titles at once. */
  let { titles, profiles, roots, tags, kinds: all_, all, whole, changed }: {
    titles: TitleRow[]; profiles: Profile[]; roots: RootFolder[]; tags: string[]; kinds: Kind[]; all: () => void; whole: boolean; changed: () => unknown
  } = $props()

  let open = $state('')
  let busy = $state(false)
  let error = $state('')
  let said = $state('')
  let plan = $state<SortPlan | null>(null)

  let edit = $state({ monitored: '', monitorNew: '', profileId: 0, series: '', flat: '', available: '' })
  let addTags = $state('')
  let dropTags = $state('')
  let how = $state('all')
  let root = $state('')
  let rename = $state(false)
  let files = $state(false)
  let again = $state(false)

  const ids = $derived(titles.map((t) => t.id))
  const kinds = $derived([...new Set(titles.map((t) => t.kind))])
  const kind = $derived(kinds.length === 1 ? all_.find((k) => k.id === kinds[0]) : undefined)
  const shows = $derived(titles.length > 0 && kinds.every((k) => all_.find((x) => x.id === k)?.unit === 'episode'))
  const movies = $derived(titles.length > 0 && kinds.every((k) => k === 'movies'))
  const libraries = $derived(new Set(titles.map((t) => t.libraryId)))
  const places = $derived(libraries.size === 1 ? roots.filter((r) => libraries.has(r.libraryId)) : [])
  const size = $derived(titles.reduce((n, t) => n + t.size, 0))
  const count = $derived(`${titles.length} ${titles.length === 1 ? 'title' : 'titles'}`)

  async function run(fn: () => Promise<unknown>, text: string) {
    busy = true
    error = said = ''
    try { await fn(); said = text; open = ''; await changed() } catch (e) { error = message(e) }
    busy = false
  }
  const toggle = (id: string) => { open = open === id ? '' : id; plan = null; error = said = '' }
  const bulk = (body: Record<string, unknown>, text: string) => run(() => api('POST', '/api/arr/titles/bulk', { ids, ...body }), text)
  function save(e: SubmitEvent) {
    e.preventDefault()
    const body: Record<string, unknown> = { ids }
    for (const k of ['monitored', 'monitorNew', 'flat'] as const) if (edit[k]) body[k] = edit[k] === 'yes'
    if (edit.profileId) body.profileId = edit.profileId
    if (edit.series) body.series = edit.series
    if (edit.available) body.available = edit.available === 'released' ? '' : edit.available
    void run(() => api('PUT', '/api/arr/titles', body), `Changed ${count}.`)
  }
  async function preview(load: () => Promise<SortPlan>) {
    busy = true
    error = said = ''
    try { plan = await load() } catch (e) { error = message(e) }
    busy = false
  }
</script>

<section class="panel stack" aria-label="Change the selected titles">
  <div class="row">
    <strong role="status">{titles.length} selected</strong>
    <button class="quiet" onclick={all}>{whole ? 'Select none' : 'Select all'}</button>
    {#each [['edit', 'Edit'], ['tags', 'Tags'], ['follow', 'What to follow'], ['rename', 'Rename files'], ['move', 'Move folders']] as [id, name] (id)}
      <button disabled={!titles.length || busy} aria-expanded={open === id} onclick={() => { toggle(id); if (open === 'rename') void preview(() => get(`/api/arr/rename/preview?titles=${ids.join(',')}`)) }}>{name}</button>
    {/each}
    <button disabled={!titles.length || busy} onclick={() => bulk({ do: 'refresh' }, `Reading the details of ${count} again.`)}>Refresh</button>
    <button disabled={!titles.length || busy} onclick={() => bulk({ do: 'search' }, `Searching for what is missing of ${count}.`)}>Find missing</button>
    <button class="danger" disabled={!titles.length || busy} aria-expanded={open === 'delete'} onclick={() => toggle('delete')}>Remove</button>
  </div>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if said}<p role="status">{said}</p>{/if}

  {#if open && titles.length}
    {#if open === 'edit'}
      <form class="stack" onsubmit={save}>
        <div class="pair">
          <label>Follow<select bind:value={edit.monitored}><option value="">No change</option><option value="yes">Follow</option><option value="no">Stop following</option></select></label>
          {#if !kind?.single}<label>What comes out later<select bind:value={edit.monitorNew}><option value="">No change</option><option value="yes">Follow it too</option><option value="no">Leave it</option></select></label>{/if}
          {#if kind}<label>Quality profile<select bind:value={edit.profileId}><option value={0}>No change</option>{#each profiles.filter((p) => p.kind === kind.id) as p (p.id)}<option value={p.id}>{p.name}</option>{/each}</select></label>{/if}
          {#if shows}
            <label>Numbering<select bind:value={edit.series}><option value="">No change</option><option value="standard">Seasons and episodes</option><option value="daily">By date</option><option value="anime">Anime</option></select></label>
            <label>Season folders<select bind:value={edit.flat}><option value="">No change</option><option value="no">A folder per season</option><option value="yes">All in one folder</option></select></label>
          {/if}
          {#if movies}<label>Look for it<select bind:value={edit.available}><option value="">No change</option><option value="released">Once it is out at home</option><option value="cinema">Once it is in cinemas</option><option value="announced">At once</option></select></label>{/if}
        </div>
        {#if kinds.length > 1}<p class="muted">Choose titles of one kind to change their quality profile.</p>{/if}
        <div><button class="primary" disabled={busy}>Change {count}</button></div>
      </form>
    {:else if open === 'tags'}
      <form class="stack" onsubmit={(e) => { e.preventDefault(); void run(() => api('PUT', '/api/arr/titles', { ids, addTags: split(addTags), dropTags: split(dropTags) }), 'Tags changed.').then(() => (addTags = dropTags = '')) }}>
        <label>Add these, separated by commas<input bind:value={addTags} list="bulk-tags" /></label>
        <label>Take these away<input bind:value={dropTags} list="bulk-tags" /></label>
        <datalist id="bulk-tags">{#each tags as t (t)}<option value={t}></option>{/each}</datalist>
        <div><button class="primary" disabled={busy || !(addTags + dropTags).trim()}>Change {count}</button></div>
      </form>
    {:else if open === 'follow'}
      <form class="stack" onsubmit={(e) => { e.preventDefault(); void bulk({ do: 'follow', monitor: how }, `Changed what is followed of ${count}.`) }}>
        <label>Follow<select bind:value={how}>
          <option value="all">Everything except specials</option><option value="missing">What is not on disk yet</option><option value="have">Only what is on disk</option><option value="future">Only what still comes out</option>
          {#if shows}<option value="first">The first season</option><option value="latest">The latest season</option><option value="pilot">Only the first episode</option>{/if}<option value="none">Nothing</option>
        </select></label>
        <div><button class="primary" disabled={busy}>Change {count}</button></div>
      </form>
    {:else if open === 'rename'}
      <p class="muted">These files get the names from your naming settings. Nothing changes until you start it, and it can be undone under Sort.</p>
    {:else if open === 'move'}
      <form class="stack" onsubmit={(e) => { e.preventDefault(); void preview(() => api('POST', '/api/arr/folders/preview', { ids, root, rename, path: '' })) }}>
        {#if places.length > 1}<label>To<select bind:value={root}><option value="">The same library folder</option>{#each places as r (r.root)}<option value={r.root}>{r.root}{r.free >= 0 ? `, ${bytes(r.free)} free` : ''}</option>{/each}</select></label>
        {:else if libraries.size > 1}<p class="muted">Choose titles of one library to move them to another folder of it.</p>
        {:else}<p class="muted">Their library has one folder. Add another one under Settings, Libraries, to move them there.</p>{/if}
        <label class="check"><input type="checkbox" bind:checked={rename} />Name the folders by your naming settings</label>
        <div><button disabled={busy || (!root && !rename)}>Show what would move</button></div>
      </form>
    {:else if open === 'delete'}
      <div class="stack" role="alert">
        <p>Remove {count} from the list? Files stay where they are, unless you choose otherwise.</p>
        <label class="check"><input type="checkbox" bind:checked={files} />Also move {bytes(size)} of files to the recycle bin. They can be put back from there</label>
        <label class="check"><input type="checkbox" bind:checked={again} />Import lists may add them again</label>
        <div class="row"><button class="danger" disabled={busy} onclick={() => bulk({ do: 'delete', files, again }, `Removed ${count}.`)}>{files ? 'Remove, and recycle the files' : 'Remove from the list'}</button><button class="quiet" onclick={() => (open = '')}>Cancel</button></div>
      </div>
    {/if}
    {#if plan}{#key plan.id}<Plan {plan} start={open === 'move' ? 'Move' : 'Rename'} done={() => { plan = null; open = ''; said = 'Started. It runs in the background, and can be undone under Sort.' }} close={() => { plan = null; open = '' }} />{/key}
    {:else if open === 'rename' && busy}<p class="muted">Looking…</p>{/if}
  {/if}
</section>

<style>
  .pair { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 220px), 1fr)); gap: 16px; }
</style>
