<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { when } from '../../lib/format'
  import Connect from './Connect.svelte'
  import Docs from './Docs.svelte'
  import { split, words, type Asked, type Client, type Coverage, type Indexer, type Overview, type Stats } from './types'

  let stats = $state<Stats[]>([])
  let coverage = $state<Coverage[]>([])
  let all = $state<Indexer[]>([])
  let programs = $state<Client[]>([])
  let connect = $state<'prowlarr' | 'jackett' | null>(null)
  let round = $state(0) // a new one reads the list again
  let results = $state<Record<number, { ok: boolean; message: string }>>({})
  let testing = $state(false)
  let log = $state<{ name: string; rows: Asked[] } | null>(null)
  let error = $state('')
  let categories = $state<Record<string, { id: number; name: string }[]>>({})
  let kinds = $state<Overview['kinds']>([])

  function load(l: Indexer[]) {
    all = l
    void get<Stats[]>('/api/arr/indexers/stats').then((s) => (stats = s), () => {})
    void get<Coverage[]>('/api/arr/indexers/coverage').then((c) => (coverage = c), () => {})
  }
  void get<Overview>('/api/arr/overview').then((o) => (kinds = o.kinds), () => {})
  void get<Client[]>('/api/arr/clients').then((c) => (programs = c), () => {})

  const base: Indexer = {
    id: 0, name: '', protocol: 'torrent', url: '', apiKey: '', categories: [], priority: 25, enabled: true, rss: true, search: true, proxy: '', queryLimit: 0, grabLimit: 0, minSeeders: 1, seedRatio: 0, seedHours: 0, tags: [],
    kind: '', cookie: '', extra: '', kinds: [], freeleech: false, clientId: 0, packRatio: 0, packHours: 0,
  }
  const blank = (x: Partial<Indexer> = {}): Indexer => ({ ...structuredClone(base), ...x })
  const typeOf = (x: Indexer) => (x.kind === 'feed' ? 'RSS feed' : x.kind === 'archive' ? 'Free films, music, books and software' : x.protocol === 'usenet' ? 'Newznab, for Usenet' : 'Torznab, for torrents')
  const status = (x: Indexer) => {
    const s = stats.find((s) => s.indexerId === x.id)
    if (results[x.id]) return results[x.id].message
    if (!x.enabled) return 'Switched off'
    if (s?.until && s.until > Date.now()) return `Left alone until ${when(s.until)}: ${s.error}`
    return [typeOf(x), s && s.searches ? `${s.searches} ${s.searches === 1 ? 'search' : 'searches'}, ${s.grabs} downloads, ${s.errors} errors in 30 days, answers in ${(s.millis / 1000).toFixed(1)} s` : ''].filter(Boolean).join(' · ')
  }
  async function testAll() {
    testing = true
    results = {}
    await Promise.all(all.filter((x) => x.enabled).map(async (x) => {
      try { results[x.id] = await api('POST', '/api/arr/indexers/test', x) } catch (e) { results[x.id] = { ok: false, message: message(e) } }
    }))
    testing = false
    load(all)
  }
  async function showLog(x: Indexer) {
    try { log = { name: x.name, rows: await get<Asked[]>(`/api/arr/indexers/${x.id}/log`) } } catch (e) { error = message(e) }
  }
  async function readCategories(x: Indexer) {
    try {
      const t = await api<{ ok: boolean; message: string; categories: { id: number; name: string }[] }>('POST', '/api/arr/indexers/test', x)
      if (t.categories.length) categories[x.url] = t.categories
      else error = t.message
    } catch (e) { error = message(e) }
  }
  const toggle = <V,>(l: V[], v: V, on: boolean) => (on ? [...l, v] : l.filter((x) => x !== v))
  const actions: Record<string, string> = { search: 'Search', rss: 'New releases', grab: 'Download' }
  const missing = $derived(coverage.filter((c) => c.libraries && !c.sources.length))
</script>

<section class="panel stack">
  <h2>What your sources have</h2>
  {#if missing.length}<p class="warn">Nothing can be found yet for {missing.map((c) => c.name).join(', ')}. Add a source that has {missing.length === 1 ? 'it' : 'them'}.{missing.some((c) => c.kind === 'adult') ? ' Prowlarr and Jackett know many adult sites.' : ''}</p>{/if}
  <ul class="cover">
    {#each coverage as c (c.kind)}
      <li><strong>{c.name}</strong><small class={c.libraries && !c.sources.length ? 'warn' : 'muted'}>{c.sources.length ? c.sources.join(', ') : c.libraries ? 'No source' : 'No source, and no library'}</small></li>
    {/each}
  </ul>
</section>

<section class="panel stack">
  <p class="muted">A source is a place to search for downloads. Video Plus comes without any, because which ones you may use depends on where you live and what you have accounts for. Only add sources that offer what you have the right to download.</p>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if all.length > 1}<div><button disabled={testing} onclick={testAll}>{testing ? 'Testing…' : 'Test all'}</button></div>{/if}
  {#key round}
    <Docs path="indexers" one="a source" empty="No sources yet." name={(x: Indexer) => x.name} detail={status} {blank} tests changed={load}>
      {#snippet start(open)}
        <h2>Add a source</h2>
        <div class="choices">
          <button onclick={() => (connect = 'prowlarr')}><strong>Prowlarr</strong><small>Takes over all the sites you added there. The easiest way to cover every library, adult too</small></button>
          <button onclick={() => (connect = 'jackett')}><strong>Jackett</strong><small>The same for Jackett</small></button>
          <button onclick={() => open(blank())}><strong>Torznab</strong><small>One torrent site that gives you an address and an API key</small></button>
          <button onclick={() => open(blank({ protocol: 'usenet' }))}><strong>Newznab</strong><small>A Usenet search site you have an account with</small></button>
          <button onclick={() => open(blank({ kind: 'feed', search: false }))}><strong>RSS feed</strong><small>A feed with torrents or NZB files</small></button>
          <button onclick={() => open(blank({ kind: 'archive', name: 'Internet Archive', url: 'https://archive.org', rss: false, minSeeders: 0, search: false }))}><strong>Internet Archive</strong><small>Old films, music, books and software that are free to share. No account needed</small></button>
        </div>
        {#if connect}{#key connect}<Connect app={connect} done={() => { connect = null; round++ }} close={() => (connect = null)} />{/key}{/if}
      {/snippet}
      {#snippet form(x)}
        <h2>{typeOf(x)}</h2>
        <label>Name<input bind:value={x.name} required /></label>
        {#if x.kind === 'feed'}<label>What is in it<select bind:value={x.protocol}><option value="torrent">Torrents</option><option value="usenet">NZB files, for Usenet</option></select></label>{/if}
        <label>Address<input type="url" bind:value={x.url} placeholder={x.kind === 'feed' ? 'https://example.org/rss' : 'https://example.org/api'} required /></label>
        {#if x.kind === ''}<label>API key<input type="password" autocomplete="off" bind:value={x.apiKey} /></label>{/if}
        {#if x.kind === 'feed'}<label>Cookie, if the site wants you to be signed in<input type="password" autocomplete="off" bind:value={x.cookie} placeholder="uid=1; pass=abc" /></label>{/if}
        <label class="check"><input type="checkbox" bind:checked={x.enabled} />Use this source</label>
        <fieldset>
          <legend>Use it for</legend>
          <div class="row">
            {#each kinds as k (k.id)}<label class="check"><input type="checkbox" checked={!x.kinds.length || x.kinds.includes(k.id)} onchange={(e) => { const l = toggle(x.kinds.length ? x.kinds : kinds.map((k) => k.id), k.id, e.currentTarget.checked); x.kinds = l.length === kinds.length ? [] : l }} />{k.name}</label>{/each}
          </div>
        </fieldset>
        <details>
          <summary>More</summary>
          <div class="stack">
            <label class="check"><input type="checkbox" bind:checked={x.search} />Use it for searches that start by themselves. When you search yourself, every source is asked</label>
            {#if x.kind !== 'archive'}<label class="check"><input type="checkbox" bind:checked={x.rss} />Check it for new releases</label>{/if}
            {#if x.protocol === 'torrent' && x.kind === ''}<label class="check"><input type="checkbox" bind:checked={x.freeleech} />Only freeleech, which does not count against your ratio</label>{/if}
            <div class="pair">
              <label>Order, 1 is asked first<input type="number" min="1" max="50" bind:value={x.priority} /></label>
              <label>Download with<select bind:value={x.clientId}><option value={0}>The first program</option>{#each programs.filter((p) => p.protocol === x.protocol) as p (p.id)}<option value={p.id}>{p.name}</option>{/each}</select></label>
              <label>Searches a day, 0 for no limit<input type="number" min="0" bind:value={x.queryLimit} /></label>
              <label>Downloads a day, 0 for no limit<input type="number" min="0" bind:value={x.grabLimit} /></label>
              {#if x.protocol === 'torrent'}
                <label>Fewest seeders<input type="number" min="0" bind:value={x.minSeeders} /></label>
                <label>Share until this ratio, 0 leaves it to the program<input type="number" min="0" step="0.1" bind:value={x.seedRatio} /></label>
                <label>Share for this many hours, 0 leaves it to the program<input type="number" min="0" bind:value={x.seedHours} /></label>
                <label>Ratio for whole seasons, 0 for the same<input type="number" min="0" step="0.1" bind:value={x.packRatio} /></label>
                <label>Hours for whole seasons, 0 for the same<input type="number" min="0" bind:value={x.packHours} /></label>
              {/if}
            </div>
            {#if x.kind === ''}
              <label>Categories, separated by commas. Empty uses the usual ones<input value={x.categories.join(', ')} onchange={(e) => (x.categories = split(e.currentTarget.value).map(Number).filter(Boolean))} /></label>
              {#if categories[x.url]}
                <div class="categories">{#each categories[x.url] as c (c.id)}<label class="check"><input type="checkbox" checked={x.categories.includes(c.id)} onchange={(e) => (x.categories = toggle(x.categories, c.id, e.currentTarget.checked))} />{c.name} <small class="muted">{c.id}</small></label>{/each}</div>
              {:else}<div><button type="button" onclick={() => readCategories(x)}>Show its categories</button></div>{/if}
              <label>Additional parameters<input bind:value={x.extra} placeholder="name=value&name=value" autocapitalize="off" spellcheck="false" /></label>
            {/if}
            <label>Proxy<input bind:value={x.proxy} placeholder="http://, https:// or socks5://" autocomplete="off" /></label>
            <label>Only for titles with one of these tags<input value={words(x.tags)} onchange={(e) => (x.tags = split(e.currentTarget.value))} /></label>
          </div>
        </details>
        {#if x.id}<div><button type="button" class="quiet" onclick={() => showLog(x)}>Show its last requests</button></div>{/if}
      {/snippet}
    </Docs>
  {/key}
  {#if log}
    <div class="stack box">
      <div class="row spread"><h2>Last requests to {log.name}</h2><button class="quiet" onclick={() => (log = null)}>Close</button></div>
      <ul class="list">{#each log.rows as r, i (i)}<li><span>{actions[r.action] ?? r.action}</span><small class={r.ok ? 'muted' : 'warn'}>{[r.ok ? (r.action === 'grab' ? 'worked' : `${r.results} results`) : 'failed', `${(r.millis / 1000).toFixed(1)} s`, when(r.at)].join(' · ')}</small></li>{:else}<li class="muted">It was not asked yet.</li>{/each}</ul>
    </div>
  {/if}
</section>

<style>
  summary { cursor: pointer; padding: 10px 0; }
  fieldset { border: 0; margin: 0; padding: 0; min-width: 0; }
  legend { padding: 0; }
  .pair { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 220px), 1fr)); gap: 16px; align-items: end; }
  .cover { list-style: none; margin: 0; padding: 0; display: grid; grid-template-columns: repeat(auto-fill, minmax(min(100%, 200px), 1fr)); gap: 14px 24px; }
  .cover li { display: grid; min-width: 0; }
  .choices { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 240px), 1fr)); gap: 10px; }
  .choices button { display: grid; justify-content: start; justify-items: start; gap: 2px; padding: 12px 16px; white-space: normal; text-align: left; align-content: start; }
  .choices small { color: var(--muted); }
  .categories { display: grid; grid-template-columns: repeat(auto-fill, minmax(min(100%, 200px), 1fr)); gap: 0 16px; max-height: 320px; overflow-y: auto; }
  .warn { color: var(--accent); }
  .box { border-top: 1px solid var(--line); padding-top: 16px; }
</style>
