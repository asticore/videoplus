<script lang="ts">
  import { api, get, message } from '../../lib/api'

  let { title, done }: { title: { id: number; type: string; title: string }; done: (chosen: string | null) => void } = $props()
  type Candidate = { provider: string; id: string; title: string; year: number; overview: string; poster: string }
  const names: Record<string, string> = { tmdb: 'TMDB', tvdb: 'TheTVDB', tvmaze: 'TVmaze', wikidata: 'Wikipedia' }

  // svelte-ignore state_referenced_locally
  let query = $state(title.title)
  let results = $state<Candidate[] | null>(null)
  let busy = $state(false)
  let error = $state('')

  async function run(fn: () => Promise<unknown>) {
    error = ''
    busy = true
    try { await fn() } catch (e) { error = message(e) }
    busy = false
  }

  const find = () => run(async () => {
    results = await get<Candidate[]>(`/api/metadata/search?type=${title.type}&title=${encodeURIComponent(query)}`)
  })
  const use = (c: Candidate) => run(async () => {
    await api('PUT', `/api/metadata/titles/${title.id}`, { provider: c.provider, id: c.id })
    done(c.title)
  })
  void find()
</script>

{#if error}<p class="error" role="alert">{error}</p>{/if}
<form class="row" onsubmit={(e) => { e.preventDefault(); void find() }}>
  <input aria-label="Title to search for" bind:value={query} />
  <button disabled={busy}>{busy ? 'Searching…' : 'Search'}</button>
  <button type="button" class="quiet" onclick={() => done(null)}>Back</button>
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

<style>
  input { flex: 1; }
  img { width: 56px; border-radius: 6px; flex: none; }
  .about { flex: 1; min-width: 0; }
  .overview { display: -webkit-box; -webkit-line-clamp: 3; line-clamp: 3; -webkit-box-orient: vertical; overflow: hidden; font-size: 0.875rem; }
</style>
