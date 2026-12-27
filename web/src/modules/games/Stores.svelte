<script lang="ts">
  import { api, get, message } from '../../lib/api'

  type Game = { store: string; storeId: string; title: string; minutes: number; itemId: number | null }
  type Owned = { games: Game[]; steam: boolean; steamSynced: number | null }

  const stores: Record<string, string> = { steam: 'Steam', gog: 'GOG', epic: 'Epic', other: 'Other' }

  let owned = $state<Owned | null>(null)
  let key = $state('')
  let steamId = $state('')
  let text = $state('')
  let store = $state('gog')
  let search = $state('')
  let busy = $state(false)
  let error = $state('')

  const shown = $derived((owned?.games ?? []).filter((g) => g.title.toLowerCase().includes(search.toLowerCase())))

  async function run(fn: () => Promise<Owned>) {
    error = ''
    busy = true
    try { owned = await fn() } catch (e) { error = message(e) }
    busy = false
  }
  void run(() => get<Owned>('/api/games/owned'))

  const link = (e: SubmitEvent) => {
    e.preventDefault()
    void run(async () => {
      const o = await api<Owned>('PUT', '/api/games/steam', { key, steamId })
      key = ''
      return o
    })
  }
  async function pick(e: Event) {
    const file = (e.target as HTMLInputElement).files?.[0]
    if (file) text = await file.text()
  }
  const send = (e: SubmitEvent) => {
    e.preventDefault()
    void run(async () => {
      const o = await api<Owned>('POST', '/api/games/owned', { text, store })
      text = ''
      return o
    })
  }
</script>

<div class="stack">
  <h1>Game stores</h1>
  {#if error}<p class="error" role="alert">{error}</p>{/if}

  <section class="panel stack">
    <h2>Steam</h2>
    {#if owned?.steam}
      <div class="row">
        <button disabled={busy} onclick={() => run(() => api<Owned>('POST', '/api/games/steam/sync'))}>Fetch again</button>
        <button class="quiet danger" disabled={busy} onclick={() => run(() => api<Owned>('PUT', '/api/games/steam', { key: '', steamId: '' }))}>Unlink</button>
        {#if owned.steamSynced}<span class="muted">Last fetched {new Date(owned.steamSynced).toLocaleString()}</span>{/if}
      </div>
    {:else}
      <form class="stack" onsubmit={link}>
        <p class="muted">Get a free key at <a href="https://steamcommunity.com/dev/apikey" target="_blank" rel="noreferrer">steamcommunity.com/dev/apikey</a>. Your game details must be public in Steam.</p>
        <label>Steam Web API key<input type="password" autocomplete="off" required bind:value={key} /></label>
        <label>Steam ID, profile name or profile address<input required bind:value={steamId} /></label>
        <div><button class="primary" disabled={busy}>Link Steam</button></div>
      </form>
    {/if}
  </section>

  <form class="panel stack" onsubmit={send}>
    <h2>GOG, Epic and Playnite</h2>
    <p class="muted">These stores offer no way to link an account. Give a Playnite library export (CSV or JSON), or type one title per line. Importing replaces your last import.</p>
    <label>Export file<input type="file" accept=".csv,.json,.txt" onchange={pick} /></label>
    <label>Or titles<textarea rows="5" bind:value={text}></textarea></label>
    <label>Store, if the list does not say
      <select bind:value={store}>{#each Object.entries(stores) as [id, name] (id)}<option value={id}>{name}</option>{/each}</select>
    </label>
    <div><button class="primary" disabled={busy || !text.trim()}>Import</button></div>
  </form>

  {#if owned?.games.length}
    <section class="panel stack">
      <div class="row spread">
        <h2>{owned.games.length} games</h2>
        <input type="search" aria-label="Search your games" placeholder="Search" bind:value={search} />
      </div>
      <ul class="list">
        {#each shown.slice(0, 300) as g (g.store + g.storeId + g.title)}
          <li>
            <span class="break">{g.title} <span class="muted">{stores[g.store]}{g.minutes ? ` · ${Math.round(g.minutes / 60)} h played` : ''}</span></span>
            <span class="row">
              {#if g.itemId}<a class="up" href="/games/{g.itemId}">In your library</a>{/if}
              {#if g.store === 'steam' && g.storeId}<a class="up" href="steam://run/{g.storeId}" target="_blank" rel="noreferrer">Open in Steam</a>{/if}
            </span>
          </li>
        {/each}
      </ul>
      {#if shown.length > 300}<p class="muted">Showing 300 of {shown.length}. Search to see the rest.</p>{/if}
    </section>
  {/if}
</div>

<style>
  a { text-decoration: underline; text-underline-offset: 3px; }
  textarea { width: 100%; }
  input[type='search'] { width: auto; }
</style>
