<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { onUpdate } from '../../lib/app.svelte'
  import { bytes, when } from '../../lib/format'
  import FolderPicker from '../../components/FolderPicker.svelte'
  import { plural, progress, type MapSource, type Named, type Progress } from './api'

  type AI = { on: boolean; gpu: boolean; url: string; key: string; hasKey: boolean; supported: boolean; foundGpu: boolean; installed: boolean; size: number; installs: number; error: string; waiting: number; progress: Progress }
  type Import = { running: boolean; user: string; saved: number; already: number; failed: number; total: number; problems: string[]; error: string; at: number }
  let ai = $state<AI | null>(null)
  let where = $state<'here' | 'there'>('here')
  let map = $state<MapSource | null>(null)
  let last = $state<Import | null>(null)
  let users = $state<Named[]>([])
  let storage = $state('')
  let error = $state('')
  let part = $state('') // the section that the message belongs to
  let saved = $state('')
  let forget = $state(false)
  let picking = $state<'' | 'storage' | 'import'>('')
  let form = $state({ user: 0, kind: 'folder', path: '', folders: false, url: '', key: '' })

  async function loadAI(first = false) {
    const next = await get<AI>('/api/photos/ai')
    if (first || !ai) { ai = next; where = next.url ? 'there' : 'here' }
    else Object.assign(ai, { installed: next.installed, installs: next.installs, error: next.error, waiting: next.waiting, progress: next.progress })
  }
  async function run(section: string, fn: () => Promise<unknown>) {
    part = section
    error = saved = ''
    try { await fn(); saved = section } catch (e) { error = message(e) }
  }
  void run('', async () => {
    const [, m, i, u, s] = await Promise.all([loadAI(true), get<MapSource>('/api/photos/map/source'), get<Import>('/api/photos/import'), get<Named[]>('/api/users'), get<{ folder: string }>('/api/photos/storage')])
    map = m; last = i; users = u; storage = s.folder; form.user = u[0]?.id ?? 0
  })
  $effect(() => onUpdate(({ type, data }) => {
    if (type === 'photos.progress' && ai) ai.progress = data
    if (type === 'photos.changed' || (type === 'job.updated' && data.kind?.startsWith('photos.'))) {
      void loadAI().catch(() => {})
      void get<Import>('/api/photos/import').then((i) => (last = i)).catch(() => {})
    }
  }))
  const setAI = (change: Partial<AI> = {}) => run('ai', async () => {
    const { on, gpu, url, key } = { ...ai!, ...change }
    try { ai = await api<AI>('PUT', '/api/photos/ai', { on, gpu, url: where === 'there' ? url : '', key: where === 'there' ? key : '' }) } catch (e) { await loadAI(true); throw e }
  })
</script>

<div class="stack">
  {#if error && !part}<p class="error" role="alert">{error}</p>{/if}
  {#if ai}
    <section class="panel stack">
      <h2>AI</h2>
      <p class="muted">Finds people, things and text in photos, so you can search for “dog on a beach”. It runs on your own computers, only while there is work, and photos never leave them.</p>
      <label class="check"><input type="checkbox" checked={ai.on} onchange={(e) => setAI({ on: e.currentTarget.checked })} />Use AI{ai.installed || where === 'there' ? '' : ` (downloads ${bytes(ai.size)} once)`}</label>
      <details open={where === 'there'}>
        <summary>Where it runs</summary>
        <form class="stack inner" onsubmit={(e) => { e.preventDefault(); void setAI() }}>
          <label class="check"><input type="radio" bind:group={where} value="here" disabled={!ai.supported} />On this computer{ai.supported ? '' : ', which is not possible with this kind of processor'}</label>
          {#if where === 'here'}<label class="check inner"><input type="checkbox" bind:checked={ai.gpu} />Use the graphics card{ai.foundGpu ? '' : ' (none was found that is known to work)'}</label>{/if}
          <label class="check"><input type="radio" bind:group={where} value="there" />On another computer</label>
          {#if where === 'there'}
            <p class="muted">Start Video Plus on that computer with <code>videoplus photos-ai --key</code> and a long password. Photos go to it over your network without encryption, so only use this at home or through a VPN.</p>
            <label>Address<input bind:value={ai.url} placeholder="http://desktop:8097" required /></label>
            <label>Password<input type="password" bind:value={ai.key} autocomplete="off" placeholder={ai.hasKey ? 'Unchanged' : ''} /></label>
          {/if}
          <div><button>Save</button></div>
        </form>
      </details>
      {#if ai.installs}<progress value={ai.installs} aria-label="Download"></progress><p class="muted" role="status">Downloading: {Math.round(ai.installs * 100)}%</p>
      {:else if ai.on}<p class="muted" role="status">{progress(ai.progress) || (ai.waiting ? `${plural(ai.waiting, 'photo is', 'photos are')} waiting.` : 'All photos have been looked at.')}</p>{/if}
      {#if ai.error}<p class="error">{ai.error}</p>{/if}
      {#if error && part === 'ai'}<p class="error" role="alert">{error}</p>{/if}
      {#if ai.installed || ai.on}
        {#if forget}<p>This removes the AI download, all people and their names, and what AI found. Photos, albums and dates stay.</p>
          <div class="row"><button class="danger" onclick={() => run('ai', async () => { ai = await api<AI>('DELETE', '/api/photos/ai'); where = 'here'; forget = false })}>Remove AI data</button><button onclick={() => (forget = false)}>Keep it</button></div>
        {:else}<div><button class="quiet danger" onclick={() => (forget = true)}>Remove AI and what it found…</button></div>{/if}
      {/if}
    </section>
  {/if}
  {#if map}
    <section class="panel stack">
      <h2>Map</h2>
      <form class="stack" onsubmit={(e) => { e.preventDefault(); void run('map', async () => { map = await api<MapSource>('PUT', '/api/photos/map/source', map) }) }}>
        <label class="check"><input type="radio" bind:group={map.kind} value="builtin" /><span>Built-in map <span class="muted">Works offline and asks nobody. Shows countries and towns, without streets.</span></span></label>
        <label class="check"><input type="radio" bind:group={map.kind} value="openfreemap" /><span>OpenFreeMap <span class="muted">Shows streets. This server fetches the map, so that service learns which areas are looked at, but not by whom or which photos.</span></span></label>
        <label class="check"><input type="radio" bind:group={map.kind} value="custom" /><span>Your own source</span></label>
        {#if map.kind === 'custom'}
          <label>Tile address<input bind:value={map.url} placeholder={'https://maps.example.com/{z}/{x}/{y}.png'} required /></label>
          <label>Credit to show<input bind:value={map.credit} maxlength="300" /></label>
        {/if}
        <div class="row"><button class="primary">Save</button>{#if saved === 'map'}<span role="status">Saved</span>{/if}</div>
        {#if error && part === 'map'}<p class="error" role="alert">{error}</p>{/if}
      </form>
    </section>
  {/if}
  <section class="panel stack">
    <h2>Import</h2>
    <p class="muted">Copies photos into someone's personal space. The originals stay where they are, and photos that are already there are skipped, so you can run it again.</p>
    {#if last?.running}<p role="status">Importing for {last.user}: {(last.saved + last.already + last.failed).toLocaleString()} of {last.total.toLocaleString()}</p>
    {:else}
      <form class="stack" onsubmit={(e) => { e.preventDefault(); void run('import', async () => { last = await api<Import>('POST', '/api/photos/import', form); form.key = '' }) }}>
        <label>For<select bind:value={form.user}>{#each users as u (u.id)}<option value={u.id}>{u.name}</option>{/each}</select></label>
        <label>From<select bind:value={form.kind}><option value="folder">Google Takeout, iCloud export, Synology Photos or any folder</option><option value="immich">Immich</option></select></label>
        {#if form.kind === 'folder'}
          <label>Folder or zip file on the main computer<input bind:value={form.path} required placeholder="Leave zip files as they are" /></label>
          {#if picking === 'import'}<FolderPicker choose={(f) => { form.path = f.path; picking = '' }} cancel={() => (picking = '')} />{:else}<div><button type="button" onclick={() => (picking = 'import')}>Look for a folder</button></div>{/if}
          <label class="check"><input type="checkbox" bind:checked={form.folders} />Make an album of each folder</label>
        {:else}
          <label>Address of Immich<input bind:value={form.url} required placeholder="http://nas:2283" /></label>
          <label>API key<input type="password" bind:value={form.key} required autocomplete="off" /></label>
          <p class="muted">Copies that person's photos, dates, places, descriptions, favorites and albums. Names of people are not copied.</p>
        {/if}
        <div><button class="primary">Start import</button></div>
      </form>
    {/if}
    {#if error && part === 'import'}<p class="error" role="alert">{error}</p>{/if}
    {#if last && !last.running && last.at}
      <p>Last import, for {last.user} on {when(last.at)}: {last.saved.toLocaleString()} saved, {last.already.toLocaleString()} already there, {last.failed.toLocaleString()} failed.</p>
      {#if last.error}<p class="error">{last.error}</p>{/if}
      {#if last.problems.length}<details><summary>What failed</summary><ul>{#each last.problems as p, i (i)}<li class="break">{p}</li>{/each}</ul></details>{/if}
    {/if}
  </section>
  <section class="panel stack">
    <h2>Folder for personal photos</h2>
    <p class="muted">Each account gets its own folder in here. A change only counts for accounts that have no photos yet, because nothing is moved.</p>
    <form class="row" onsubmit={(e) => { e.preventDefault(); void run('storage', () => api('PUT', '/api/photos/storage', { folder: storage })) }}>
      <input class="grow" aria-label="Folder" bind:value={storage} required /><button type="button" onclick={() => (picking = 'storage')}>Look for a folder</button><button class="primary">Save</button>
    </form>
    {#if picking === 'storage'}<FolderPicker choose={(f) => { storage = f.path; picking = '' }} cancel={() => (picking = '')} />{/if}
    {#if saved === 'storage'}<p role="status">Saved</p>{/if}
    {#if error && part === 'storage'}<p class="error" role="alert">{error}</p>{/if}
  </section>
</div>

<style>
  .grow { flex: 1 1 260px; width: auto; }
  summary { min-height: 44px; display: list-item; align-content: center; cursor: pointer; }
  .inner { margin-left: 30px; }
  input[type='radio'] { width: 20px; min-height: 20px; height: 20px; accent-color: var(--accent); flex: none; }
  progress { width: 100%; accent-color: var(--accent); }
  .check .muted { display: block; font-size: 0.9rem; }
</style>
