<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { app } from '../../lib/app.svelte'
  import type { Params } from '../../lib/router.svelte'

  type Detail = {
    id: number; title: string; year: number; platformName: string; overview: string; released: string
    genres: string[]; files: string[]; playable: boolean; why: string; saved: boolean
  }
  type Match = { id: number; title: string; year: number; summary: string }

  let { params }: { params: Params } = $props()
  let game = $state<Detail | null>(null)
  let query = $state('')
  let matches = $state<Match[] | null>(null)
  let noArt = $state(false)
  let error = $state('')

  async function run(fn: () => Promise<unknown>) {
    error = ''
    try { await fn() } catch (e) { error = message(e) }
  }
  const load = () => run(async () => {
    game = await get<Detail>(`/api/games/item/${params.id}`)
    query = game.title
  })
  $effect(() => { void load() })

  const find = (e: SubmitEvent) => {
    e.preventDefault()
    void run(async () => (matches = await get<Match[]>(`/api/games/item/${params.id}/matches?title=${encodeURIComponent(query)}`)))
  }
  const use = (m: Match) => run(async () => {
    await api('PUT', `/api/games/item/${params.id}/match`, { id: m.id })
    matches = null
    noArt = false
    await load()
  })
</script>

{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if game}
  <article>
    {#if !noArt}<img src="/api/items/{game.id}/image/poster" alt="" onerror={() => (noArt = true)} />{/if}
    <div class="stack">
      <p class="muted"><a class="up" href="/games">Games</a></p>
      <h1>{game.title}</h1>
      <p class="muted">{[game.platformName, game.year || '', game.genres.join(', ')].filter(Boolean).join(' · ')}</p>
      <!-- A full page load: the player is served by the server, not by this app. -->
      {#if game.playable}<div class="row"><a class="button primary" href="/api/games/item/{game.id}/play">{game.saved ? 'Continue' : 'Play'}</a></div>
      {:else}<p class="muted">{game.why}</p>{/if}
      {#if game.overview}<p class="overview">{game.overview}</p>{/if}
      {#each game.files as f (f)}<p class="muted break small">{f}</p>{/each}
      {#if app.user?.role === 'admin'}
        <details>
          <summary>Fix details</summary>
          <form class="row" onsubmit={find}>
            <input aria-label="Title to search for" bind:value={query} />
            <button>Search IGDB</button>
          </form>
          {#if matches}
            <ul class="list">
              {#each matches as m (m.id)}
                <li><span class="break"><strong>{m.title}</strong> <span class="muted">{m.year || ''}</span></span><button onclick={() => use(m)}>Use</button></li>
              {:else}<li>Nothing found. Try another title.</li>{/each}
            </ul>
          {/if}
        </details>
      {/if}
    </div>
  </article>
{/if}

<style>
  article { display: grid; grid-template-columns: auto minmax(0, 1fr); gap: 32px; align-items: start; }
  article:not(:has(> img)) { grid-template-columns: minmax(0, 1fr); }
  img { width: clamp(140px, 22vw, 260px); border-radius: 14px; background: var(--raised); }
  .up { text-decoration: underline; text-underline-offset: 3px; }
  .overview { max-width: 68ch; }
  .small { font-size: 0.875rem; }
  input { flex: 1; }
  @media (max-width: 640px) { article { grid-template-columns: minmax(0, 1fr); gap: 20px; } }
</style>
