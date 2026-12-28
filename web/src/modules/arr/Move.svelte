<script lang="ts">
  import { api, get, message, type User } from '../../lib/api'
  import type { MoveFolder, MoveFrom, MovePlan, MoveRun, PersonMap, TheirPerson, WatchedFrom, WatchedPlan, WatchedRun } from './types'

  // Servarr apps: Sonarr, Radarr, Lidarr, Whisparr, Prowlarr and Bazarr.
  let source = $state<MoveFrom>({ url: '', apiKey: '' })
  let plan = $state<MovePlan | null>(null)
  let parts = $state<string[]>([])
  let folders = $state<MoveFolder[]>([])
  let search = $state(true)
  let appBusy = $state(false)
  let appError = $state('')
  let appSaid = $state('')

  // Plex and Jellyfin.
  type Choice = { person: TheirPerson; mode: 'skip' | 'user' | 'new'; to: number; name: string; password: string }
  let watched = $state<WatchedFrom>({ server: 'plex', url: '', token: '' })
  let wplan = $state<WatchedPlan | null>(null)
  let choices = $state<Choice[]>([])
  let history = $state(true)
  let ratings = $state(true)
  let collections = $state(true)
  let users = $state<User[]>([])
  let watchBusy = $state(false)
  let watchError = $state('')
  let watchSaid = $state('')

  get<User[]>('/api/users').then((u) => (users = u), () => {})

  const partLabel = (p: { name: string; count: number }) => (p.count ? `${p.name} (${p.count})` : p.name)

  function togglePart(id: string, on: boolean) {
    parts = on ? [...parts.filter((x) => x !== id), id] : parts.filter((x) => x !== id)
  }

  function addFolder() {
    folders.push({ from: '', to: '' })
  }

  async function readApp(e: SubmitEvent) {
    e.preventDefault()
    appBusy = true
    appError = ''
    appSaid = ''
    try {
      const p = await api<MovePlan>('POST', '/api/arr/move/preview', $state.snapshot(source))
      plan = p
      parts = p.parts.map((x) => x.id)
      folders = p.folders.map((f) => ({ from: f.from, to: f.to }))
    } catch (err) {
      plan = null
      appError = message(err)
    }
    appBusy = false
  }

  async function startApp() {
    if (!plan) return
    appBusy = true
    appError = ''
    appSaid = ''
    const run: MoveRun = { id: plan.id, parts, folders: folders.filter((f) => f.from && f.to), search }
    try {
      await api('POST', '/api/arr/move', run)
      appSaid = 'Started. It runs in the background, so it can take a while.'
    } catch (err) {
      appError = message(err)
    }
    appBusy = false
  }

  async function readWatched(e: SubmitEvent) {
    e.preventDefault()
    watchBusy = true
    watchError = ''
    watchSaid = ''
    try {
      const p = await api<WatchedPlan>('POST', '/api/arr/watched/preview', $state.snapshot(watched))
      wplan = p
      choices = p.people.map((person) => ({ person, mode: person.suggest ? 'user' : 'skip', to: person.suggest, name: person.name, password: '' }))
    } catch (err) {
      wplan = null
      watchError = message(err)
    }
    watchBusy = false
  }

  async function startWatched() {
    if (!wplan) return
    const people: PersonMap[] = []
    for (const c of choices) {
      if (c.mode === 'skip') continue
      if (c.mode === 'user' && !c.to) {
        watchError = `Choose a user for ${c.person.name}, or leave them out.`
        return
      }
      if (c.mode === 'new' && (!c.name.trim() || !c.password)) {
        watchError = `Give the new user for ${c.person.name} a name and a password.`
        return
      }
      people.push({ from: c.person.id, to: c.mode === 'user' ? c.to : 0, name: c.name.trim(), password: c.mode === 'new' ? c.password : '' })
    }
    const run: WatchedRun = { id: wplan.id, people, history, ratings, collections }
    watchBusy = true
    watchError = ''
    watchSaid = ''
    try {
      await api('POST', '/api/arr/watched', run)
      watchSaid = 'Started. Watch history is copied in the background.'
    } catch (err) {
      watchError = message(err)
    }
    watchBusy = false
  }
</script>

<section class="panel stack">
  <h2>Move from another app</h2>
  <p class="muted">Already use Sonarr, Radarr or Plex? Bring your setup and history over. Nothing is changed in the other app.</p>
</section>

<section class="panel stack">
  <h3>Servarr apps</h3>
  <p class="muted">Read a Sonarr, Radarr, Lidarr, Whisparr, Prowlarr or Bazarr, and take over what you choose.</p>
  <form class="stack" onsubmit={readApp} oninput={() => (appSaid = '')}>
    <div class="pair">
      <label>Address of the app<input type="url" bind:value={source.url} placeholder="http://localhost:8989" required /></label>
      <label>API key, from the app's settings<input type="password" autocomplete="off" bind:value={source.apiKey} required /></label>
    </div>
    <div class="row"><button class="primary" disabled={appBusy}>{appBusy ? 'One moment...' : 'Read the app'}</button></div>
  </form>

  {#if plan}
    <div class="stack">
      <p><strong>{plan.app} {plan.version}</strong></p>
      {#each plan.notes as note}<p class="muted">{note}</p>{/each}

      <fieldset>
        <legend>What to take over</legend>
        {#if plan.parts.length}
          <div class="stack">
            {#each plan.parts as p (p.id)}
              <label class="check"><input type="checkbox" checked={parts.includes(p.id)} onchange={(e) => togglePart(p.id, e.currentTarget.checked)} />{partLabel(p)}</label>
            {/each}
          </div>
        {:else}
          <p class="muted">There is nothing to take over.</p>
        {/if}
      </fieldset>

      <fieldset>
        <legend>Folders</legend>
        <p class="muted">Files in each folder of the app go to the folder you choose here. Leave it empty to skip the folder.</p>
        <div class="stack">
          {#each folders as f, i (i)}
            <div class="pair">
              <label>Folder in the app<input bind:value={f.from} /></label>
              <label>Folder here
                <select bind:value={f.to}>
                  <option value="">Leave it out</option>
                  {#each plan.targets as t (t)}<option value={t}>{t}</option>{/each}
                </select>
              </label>
              <button type="button" class="quiet" aria-label="Remove this folder" onclick={() => folders.splice(i, 1)}>Remove</button>
            </div>
          {/each}
          <div><button type="button" onclick={addFolder}>Add a folder</button></div>
        </div>
      </fieldset>

      <label class="check"><input type="checkbox" bind:checked={search} />Search for what is missing after the move</label>

      {#if appError}<p class="error" role="alert">{appError}</p>{/if}
      {#if appSaid}<p role="status">{appSaid}</p>{/if}
      <div class="row"><button class="primary" disabled={appBusy || !parts.length} onclick={startApp}>Start the move</button></div>
    </div>
  {:else if appError}
    <p class="error" role="alert">{appError}</p>
  {/if}
</section>

<section class="panel stack">
  <h3>Plex and Jellyfin</h3>
  <p class="muted">Bring over who watched what, ratings and collections. Both servers need to have the same files.</p>
  <form class="stack" onsubmit={readWatched} oninput={() => (watchSaid = '')}>
    <div class="pair">
      <label>Server
        <select bind:value={watched.server}><option value="plex">Plex</option><option value="jellyfin">Jellyfin</option></select>
      </label>
      <label>Address of the server<input type="url" bind:value={watched.url} placeholder="http://localhost:32400" required /></label>
      <label>{watched.server === 'jellyfin' ? 'API key' : 'Plex token'}<input type="password" autocomplete="off" bind:value={watched.token} required /></label>
    </div>
    <div class="row"><button class="primary" disabled={watchBusy}>{watchBusy ? 'One moment...' : 'Read the server'}</button></div>
  </form>

  {#if wplan}
    <div class="stack">
      <p class="muted">Found {wplan.videos} videos, of which {wplan.matched} are here. {wplan.collections} collections.</p>
      {#each wplan.notes as note}<p class="muted">{note}</p>{/each}

      <fieldset>
        <legend>Who gets the history</legend>
        <ul class="list">
          {#each choices as c (c.person.id)}
            <li>
              <div class="grow"><strong>{c.person.name}</strong></div>
              <select aria-label="What to do with {c.person.name}" bind:value={c.mode}>
                <option value="skip">Leave out</option>
                <option value="user">Use a user of this server</option>
                <option value="new">Make a new user</option>
              </select>
              {#if c.mode === 'user'}
                <select aria-label="User for {c.person.name}" bind:value={c.to}>
                  <option value={0}>Choose a user</option>
                  {#each users as u (u.id)}<option value={u.id}>{u.name}</option>{/each}
                </select>
              {:else if c.mode === 'new'}
                <input aria-label="Name for {c.person.name}" bind:value={c.name} />
                <input type="password" autocomplete="new-password" aria-label="Password for {c.person.name}" bind:value={c.password} />
              {/if}
            </li>
          {:else}
            <li><p class="muted">No people were found on that server.</p></li>
          {/each}
        </ul>
      </fieldset>

      <fieldset>
        <legend>What to take over</legend>
        <div class="stack">
          <label class="check"><input type="checkbox" bind:checked={history} />Watch history</label>
          <label class="check"><input type="checkbox" bind:checked={ratings} />Ratings</label>
          <label class="check"><input type="checkbox" bind:checked={collections} />Collections</label>
        </div>
      </fieldset>

      {#if watchError}<p class="error" role="alert">{watchError}</p>{/if}
      {#if watchSaid}<p role="status">{watchSaid}</p>{/if}
      <div class="row"><button class="primary" disabled={watchBusy || !(history || ratings || collections)} onclick={startWatched}>Start the move</button></div>
    </div>
  {:else if watchError}
    <p class="error" role="alert">{watchError}</p>
  {/if}
</section>

<style>
  h3 { font-size: 1rem; }
  .pair { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 220px), 1fr)); gap: 16px; align-items: end; }
  fieldset { border: 0; margin: 0; padding: 0; min-width: 0; }
  legend { padding: 0; margin-bottom: 4px; }
  .grow { flex: 1; min-width: 0; }
</style>
