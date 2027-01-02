<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import FixMatch from './FixMatch.svelte'

  type Settings = { tmdb: boolean; tvdb: boolean; tvFirst: string; language: string; folders: boolean; omdb: boolean }
  type Title = { id: number; type: string; title: string; year: number; status: string; provider: string }

  const names: Record<string, string> = { tmdb: 'TMDB', tvdb: 'TheTVDB', tvmaze: 'TVmaze', wikidata: 'Wikipedia' }

  let settings = $state<Settings | null>(null)
  let tmdbKey = $state('')
  let tvdbKey = $state('')
  let tvdbPin = $state('')
  let omdbKey = $state('')
  let search = $state('')
  let titles = $state<Title[]>([])
  let chosen = $state<Title | null>(null)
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
    tmdbKey = tvdbKey = tvdbPin = omdbKey = ''
    note = 'Saved. Titles are being looked up.'
  })

  function saveKeys(e: SubmitEvent) {
    e.preventDefault()
    const body: Record<string, string | boolean> = { language: settings!.language, folders: settings!.folders }
    if (picked) body.tvFirst = settings!.tvFirst
    if (tmdbKey) body.tmdbKey = tmdbKey
    if (tvdbKey) body.tvdbKey = tvdbKey
    if (tvdbPin) body.tvdbPin = tvdbPin
    if (omdbKey) body.omdbKey = omdbKey
    void save(body)
  }

  const fixed = (to: string | null) => {
    chosen = null
    if (to) void run(async () => {
      await list()
      note = `Matched to ${to}.`
    })
  }
</script>

{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if note}<p role="status">{note}</p>{/if}

{#if settings}
  <form class="panel stack" onsubmit={saveKeys}>
    <h2>Sources</h2>
    <p class="muted">Titles are looked up without any key. Text and pictures next to your files are used first.</p>
    <ul class="muted">
      <li>TV shows come from TVmaze: descriptions, show posters, genres, network and episode names, dates and descriptions, in English.</li>
      <li>Movies come from Wikidata and Wikipedia: year, genres, studios, director, cast, US age rating, IMDb and TMDB ids, description and poster. A file needs the year in its name, as in “Heat (1995)”.</li>
      <li>With your own TMDB or TheTVDB key, that is asked first. It adds backgrounds, character names and more pictures. Titles already matched keep what they have.</li>
    </ul>
    <label>TMDB API key or read access token
      <input type="password" autocomplete="off" bind:value={tmdbKey} placeholder={settings.tmdb ? 'Saved. Type to replace' : ''} />
    </label>
    <label>TheTVDB API key
      <input type="password" autocomplete="off" bind:value={tvdbKey} placeholder={settings.tvdb ? 'Saved. Type to replace' : ''} />
    </label>
    <label>TheTVDB subscriber PIN, if your key needs one
      <input type="password" autocomplete="off" bind:value={tvdbPin} />
    </label>
    <label>OMDb API key, for Rotten Tomatoes and IMDb scores. <a href="https://www.omdbapi.com/apikey.aspx" target="_blank" rel="noreferrer">Get a free one</a>
      <input type="password" autocomplete="off" bind:value={omdbKey} placeholder={settings.omdb ? 'Saved. Type to replace' : ''} />
    </label>
    <label>Ask first about shows
      <select bind:value={settings.tvFirst} onchange={() => (picked = true)}><option value="tmdb">TMDB</option><option value="tvdb">TheTVDB</option></select>
    </label>
    <label>Language, such as en-US or de-DE<input bind:value={settings.language} /></label>
    <label class="check"><input type="checkbox" bind:checked={settings.folders} />Save pictures and details in each title’s folder (all libraries)</label>
    <div class="row">
      <button class="primary" disabled={busy}>Save</button>
      {#if settings.tmdb}<button type="button" class="quiet danger" onclick={() => save({ tmdbKey: '' })}>Remove TMDB key</button>{/if}
      {#if settings.tvdb}<button type="button" class="quiet danger" onclick={() => save({ tvdbKey: '', tvdbPin: '' })}>Remove TheTVDB key</button>{/if}
    </div>
  </form>

  <section class="panel stack">
    <h2>Fix a match</h2>
    {#if chosen}
      {#key chosen.id}<FixMatch title={chosen} done={fixed} />{/key}
    {:else}
      <form class="row" onsubmit={(e) => { e.preventDefault(); void run(list) }}>
        <input aria-label="Find a title in your libraries" placeholder="Find any title in your libraries" bind:value={search} />
        <button disabled={busy}>Find</button>
      </form>
      <ul class="list">
        {#each titles as t (t.id)}
          <li>
            <span class="break"><a href="/item/{t.id}">{t.title}</a> <span class="muted">{t.year || ''}{t.provider ? ` · ${names[t.provider]}` : ''}</span></span>
            <button onclick={() => (chosen = t)}>Fix match</button>
          </li>
        {:else}
          <li class="muted">{search ? 'No titles found.' : 'Every title that was looked up has a match.'}</li>
        {/each}
      </ul>
    {/if}
  </section>

  <section class="panel stack muted">
    <h2>Credits</h2>
    <p>TV data from <a href="https://www.tvmaze.com" target="_blank" rel="noreferrer">TVmaze</a>, licensed <a href="https://creativecommons.org/licenses/by-sa/4.0/" target="_blank" rel="noreferrer">CC BY-SA</a>.</p>
    <p>Movie data from <a href="https://www.wikidata.org" target="_blank" rel="noreferrer">Wikidata</a> (CC0). Movie descriptions from <a href="https://www.wikipedia.org" target="_blank" rel="noreferrer">Wikipedia</a>, licensed <a href="https://creativecommons.org/licenses/by-sa/4.0/" target="_blank" rel="noreferrer">CC BY-SA</a>. Posters belong to their owners.</p>
    <p>This product uses the <a href="https://www.themoviedb.org" target="_blank" rel="noreferrer">TMDB</a> API but is not endorsed or certified by TMDB.</p>
    <p>Metadata provided by <a href="https://thetvdb.com" target="_blank" rel="noreferrer">TheTVDB</a>. Please consider adding missing information or <a href="https://thetvdb.com/subscribe" target="_blank" rel="noreferrer">subscribing</a>.</p>
  </section>
{/if}

<style>
  input:not([type=checkbox]) { flex: 1; }
  a { text-decoration: underline; text-underline-offset: 3px; }
</style>
