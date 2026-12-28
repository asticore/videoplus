<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import Docs from './Docs.svelte'
  import type { Excluded, ImportList, Overview, Profile } from './types'
  import { split, words } from './types'

  const sources: Record<string, string> = { trakt: 'Trakt', tmdb: 'TMDB', imdb: 'IMDb', plex: 'Plex watchlist', anilist: 'AniList', mal: 'MyAnimeList', web: 'A web page or feed' }
  const hints: Record<string, string> = {
    trakt: 'A list or watchlist address, such as https://trakt.tv/users/me/watchlist',
    tmdb: 'A list, a collection, or a chart such as popular',
    plex: 'The RSS address Plex gives for a watchlist',
    anilist: 'The user name',
    mal: 'The user name',
    web: 'Any page or feed that holds IMDb, TMDB or TheTVDB ids',
  }
  const monitors: [string, string][] = [['all', 'Everything'], ['missing', 'Only what is missing'], ['future', 'Only new episodes'], ['first', 'Only the first episode'], ['latest', 'Only the latest episode'], ['none', 'Nothing, just add it']]

  let all = $state<ImportList[]>([])
  let excluded = $state<Excluded[]>([])
  let overview = $state<Overview | null>(null)
  let profiles = $state<Profile[]>([])
  let latest = $state<Record<number, ImportList>>({})
  let running = $state<number | null>(null)
  let error = $state('')

  const kinds = $derived(overview?.kinds ?? [])
  const kindName = (id: string) => kinds.find((k) => k.id === id)?.name ?? id
  const targetsFor = (kind: string) => (overview?.targets ?? []).filter((t) => t.kind === kind)
  const shown = (l: ImportList) => latest[l.id] ?? l
  const newList = (): ImportList => ({
    id: 0, name: '', enabled: true, source: 'trakt', address: '', key: '', csv: '', kind: kinds[0]?.id ?? 'movies',
    libraryId: 0, profileId: 0, monitor: 'all', search: true, tags: [], lastRun: 0, lastError: '', lastCount: 0,
  })

  function status(l: ImportList): string {
    const x = shown(l)
    if (!x.lastRun) return 'Not checked yet.'
    return `Checked ${new Date(x.lastRun).toLocaleString()}. Added ${x.lastCount} ${x.lastCount === 1 ? 'title' : 'titles'}.`
  }

  async function loadExcluded() {
    excluded = await get<Excluded[]>('/api/arr/excluded')
  }
  get<Overview>('/api/arr/overview').then((o) => (overview = o), (e) => (error = message(e)))
  get<Profile[]>('/api/arr/profiles').then((p) => (profiles = p), (e) => (error = message(e)))
  loadExcluded().catch((e) => (error = message(e)))

  async function runNow(l: ImportList) {
    running = l.id
    error = ''
    try {
      latest[l.id] = await api<ImportList>('POST', `/api/arr/lists/${l.id}/run`)
    } catch (e) {
      error = message(e)
    }
    running = null
  }

  async function allow(x: Excluded) {
    error = ''
    try {
      await api('DELETE', `/api/arr/excluded?kind=${encodeURIComponent(x.kind)}&title=${encodeURIComponent(x.title)}`)
      await loadExcluded()
    } catch (e) {
      error = message(e)
    }
  }
</script>

<section class="panel stack">
  <h2>Check lists now</h2>
  <p class="muted">Lists are checked from time to time. Use the button to check one right away.</p>
  {#if all.length}
    <ul class="list">
      {#each all as l (l.id)}
        <li>
          <div class="grow">
            <strong>{l.name}</strong>
            <small class="muted">{status(l)}</small>
            {#if shown(l).lastError}<small class="error">{shown(l).lastError}</small>{/if}
          </div>
          <button aria-label="Run {l.name} now" disabled={running !== null} onclick={() => runNow(l)}>{running === l.id ? 'Checking...' : 'Run now'}</button>
        </li>
      {/each}
    </ul>
  {:else}
    <p class="muted">Add a list below first.</p>
  {/if}
  {#if error}<p class="error" role="alert">{error}</p>{/if}
</section>

<section class="panel stack">
  <h2>Import lists</h2>
  <p class="muted">Each list adds its titles to your library, using the library and quality profile you choose.</p>
  <Docs
    path="lists"
    one="a list"
    empty="No lists yet."
    name={(x: ImportList) => x.name}
    detail={(x) => [sources[x.source] ?? x.source, kindName(x.kind), x.enabled ? '' : 'Switched off'].filter(Boolean).join(' · ')}
    blank={newList}
    changed={(l: ImportList[]) => { all = l; latest = {} }}
  >
    {#snippet form(x)}
      <label>Name<input bind:value={x.name} required /></label>
      <label class="check"><input type="checkbox" bind:checked={x.enabled} />Check this list</label>
      <label>Where the list is
        <select bind:value={x.source}>{#each Object.entries(sources) as [id, label] (id)}<option value={id}>{label}</option>{/each}</select>
      </label>
      {#if x.source === 'imdb'}
        <label>IMDb export, as a CSV file<input type="file" accept=".csv,text/csv" onchange={async (e) => { const f = e.currentTarget.files?.[0]; if (f) x.csv = await f.text() }} /></label>
        {#if x.csv}<p class="muted">The file is loaded.</p>{:else}<p class="muted">Export the list on IMDb, then choose the file here.</p>{/if}
      {:else}
        <label>Address, or user name<input bind:value={x.address} required /></label>
        {#if hints[x.source]}<p class="muted">{hints[x.source]}</p>{/if}
      {/if}
      {#if x.source === 'trakt' || x.source === 'mal'}
        <label>Client id, from an app you make on the site<input type="password" autocomplete="off" bind:value={x.key} required /></label>
      {/if}
      <div class="pair">
        <label>Kind
          <select bind:value={x.kind}>{#each kinds as k (k.id)}<option value={k.id}>{k.name}</option>{/each}</select>
        </label>
        <label>Library
          <select bind:value={x.libraryId}><option value={0}>Choose one for me</option>{#each targetsFor(x.kind) as t (t.id)}<option value={t.id}>{t.name}</option>{/each}</select>
        </label>
        <label>Quality profile
          <select bind:value={x.profileId}><option value={0}>Choose one for me</option>{#each profiles.filter((p) => p.kind === x.kind) as p (p.id)}<option value={p.id}>{p.name}</option>{/each}</select>
        </label>
        <label>What to follow
          <select bind:value={x.monitor}>{#each monitors as [id, label] (id)}<option value={id}>{label}</option>{/each}</select>
        </label>
      </div>
      <label class="check"><input type="checkbox" bind:checked={x.search} />Search for the titles right away</label>
      <label>Tags, separated by commas<input value={words(x.tags)} onchange={(e) => (x.tags = split(e.currentTarget.value))} /></label>
    {/snippet}
  </Docs>
</section>

<section class="panel stack">
  <h2>Deleted titles</h2>
  <p class="muted">Lists do not add these titles again. Let one be added again if you want it back.</p>
  {#if excluded.length}
    <ul class="list">
      {#each excluded as x (x.kind + x.title)}
        <li>
          <div class="grow"><strong>{x.title}</strong><small class="muted">{kindName(x.kind)} · deleted {new Date(x.at).toLocaleDateString()}</small></div>
          <button aria-label="Let {x.title} be added again" onclick={() => allow(x)}>Let it be added again</button>
        </li>
      {/each}
    </ul>
  {:else}
    <p class="muted">No titles were deleted from your lists.</p>
  {/if}
</section>

<style>
  .grow { flex: 1; min-width: 0; display: grid; gap: 2px; }
  .pair { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 200px), 1fr)); gap: 16px; align-items: end; }
</style>
