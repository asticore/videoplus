<script lang="ts">
  import { api, get, message } from '../../lib/api'

  type Settings = { tmdb: boolean; tvdb: boolean; tvFirst: string; language: string; folders: boolean }
  type Title = { id: number; type: string; title: string; year: number; status: string; provider: string }
  type Candidate = { provider: string; id: string; title: string; year: number; overview: string; poster: string }

  const names: Record<string, string> = { tmdb: 'TMDB', tvdb: 'TheTVDB' }

  let settings = $state<Settings | null>(null)
  let tmdbKey = $state('')
  let tvdbKey = $state('')
  let tvdbPin = $state('')
  let search = $state('')
  let titles = $state<Title[]>([])
  let chosen = $state<Title | null>(null)
  let query = $state('')
  let results = $state<Candidate[] | null>(null)
  let busy = $state(false)
  let picked = $state(false)
  let note = $state('')
  let error = $state('')

  async function run(fn: () => Promise<unknown>) {
    error = note = ''
    busy = true
    try { await fn() } catch (e) { error = message(e) }
    busy = false
  }

  const list = async () => (titles = await get<Title[]>(`/api/metadata/titles?search=${encodeURIComponent(search)}`))

  void run(async () => {
    settings = await get<Settings>('/api/metadata/settings')
    await list()
  })

  const save = (body: Record<string, string | boolean>) => run(async () => {
    settings = await api<Settings>('PUT', '/api/metadata/settings', body)
    tmdbKey = tvdbKey = tvdbPin = ''
    note = 'Saved. Titles are being looked up.'
  })

  function saveKeys(e: SubmitEvent) {
    e.preventDefault()
    const body: Record<string, string | boolean> = { language: settings!.language, folders: settings!.folders }
    if (picked) body.tvFirst = settings!.tvFirst
    if (tmdbKey) body.tmdbKey = tmdbKey
    if (tvdbKey) body.tvdbKey = tvdbKey
    if (tvdbPin) body.tvdbPin = tvdbPin
    void save(body)
  }

  const find = () => run(async () => {
    results = await get<Candidate[]>(`/api/metadata/search?type=${chosen!.type}&title=${encodeURIComponent(query)}`)
  })

  function fix(t: Title) {
    chosen = t
    query = t.title
    results = null
    void find()
  }

  const use = (c: Candidate) => run(async () => {
    await api('PUT', `/api/metadata/titles/${chosen!.id}`, { provider: c.provider, id: c.id })
    chosen = results = null
    await list()
    note = `Matched to ${c.title}.`
  })
</script>

{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if note}<p role="status">{note}</p>{/if}

{#if settings}
  <form class="panel stack" onsubmit={saveKeys}>
    <h2>Providers</h2>
    <p class="muted">Each needs your own free or paid key. Text and pictures next to your files are used first.</p>
    {#if !settings.tmdb && !settings.tvdb}<p class="error" role="status">No key is saved, so titles are not being looked up.</p>{/if}
    <label>TMDB API key or read access token
      <input type="password" autocomplete="off" bind:value={tmdbKey} placeholder={settings.tmdb ? 'Saved. Type to replace' : ''} />
    </label>
    <label>TheTVDB API key
      <input type="password" autocomplete="off" bind:value={tvdbKey} placeholder={settings.tvdb ? 'Saved. Type to replace' : ''} />
    </label>
    <label>TheTVDB subscriber PIN, if your key needs one
      <input type="password" autocomplete="off" bind:value={tvdbPin} />
    </label>
    <label>Ask first about shows
      <select bind:value={settings.tvFirst} onchange={() => (picked = true)}><option value="tmdb">TMDB</option><option value="tvdb">TheTVDB</option></select>
    </label>
    <label>Language, such as en-US or de-DE<input bind:value={settings.language} /></label>
    <label class="check"><input type="checkbox" bind:checked={settings.folders} />Save pictures and details in the media folders</label>
    <div class="row">
      <button class="primary" disabled={busy}>Save</button>
      {#if settings.tmdb}<button type="button" class="quiet danger" onclick={() => save({ tmdbKey: '' })}>Remove TMDB key</button>{/if}
      {#if settings.tvdb}<button type="button" class="quiet danger" onclick={() => save({ tvdbKey: '', tvdbPin: '' })}>Remove TheTVDB key</button>{/if}
    </div>
  </form>

  <section class="panel stack">
    <h2>Fix a match</h2>
    {#if chosen}
      <form class="row" onsubmit={(e) => { e.preventDefault(); void find() }}>
        <input aria-label="Title to search for" bind:value={query} />
        <button disabled={busy}>Search</button>
        <button type="button" class="quiet" onclick={() => (chosen = results = null)}>Back</button>
      </form>
      {#if results}
        <ul class="list">
          {#each results as c (c.provider + c.id)}
            <li>
              {#if c.poster}<img src={c.poster} alt="" referrerpolicy="no-referrer" />{/if}
              <div class="about break">
                <strong>{c.title}</strong> <span class="muted">{c.year || ''} · {names[c.provider]}</span>
                <p class="muted overview">{c.overview}</p>
              </div>
              <button onclick={() => use(c)} disabled={busy}>Use</button>
            </li>
          {:else}
            <li>Nothing found. Try another title.</li>
          {/each}
        </ul>
      {/if}
    {:else}
      <form class="row" onsubmit={(e) => { e.preventDefault(); void run(list) }}>
        <input aria-label="Find a title in your libraries" placeholder="Find any title in your libraries" bind:value={search} />
        <button disabled={busy}>Find</button>
      </form>
      <ul class="list">
        {#each titles as t (t.id)}
          <li>
            <span class="break"><a href="/item/{t.id}">{t.title}</a> <span class="muted">{t.year || ''}{t.provider ? ` · ${names[t.provider]}` : ''}</span></span>
            <button onclick={() => fix(t)}>Fix match</button>
          </li>
        {:else}
          <li class="muted">{search ? 'No titles found.' : 'Every title that was looked up has a match.'}</li>
        {/each}
      </ul>
    {/if}
  </section>

  <section class="panel stack muted">
    <h2>Credits</h2>
    <p>This product uses the <a href="https://www.themoviedb.org" target="_blank" rel="noreferrer">TMDB</a> API but is not endorsed or certified by TMDB.</p>
    <p>Metadata provided by <a href="https://thetvdb.com" target="_blank" rel="noreferrer">TheTVDB</a>. Please consider adding missing information or <a href="https://thetvdb.com/subscribe" target="_blank" rel="noreferrer">subscribing</a>.</p>
  </section>
{/if}

<style>
  input:not([type=checkbox]) { flex: 1; }
  img { width: 56px; border-radius: 6px; flex: none; }
  .about { flex: 1; }
  .overview { display: -webkit-box; -webkit-line-clamp: 2; line-clamp: 2; -webkit-box-orient: vertical; overflow: hidden; }
  a { text-decoration: underline; text-underline-offset: 3px; }
</style>
