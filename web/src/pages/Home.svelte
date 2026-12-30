<script lang="ts">
  import Backdrop from '../components/Backdrop.svelte'
  import Shelf from '../components/Shelf.svelte'
  import { api, get, message, type Home } from '../lib/api'
  import { app, isOn, onUpdate } from '../lib/app.svelte'
  import { duration, subtitle } from '../lib/format'
  import Shelves from '../modules/watching/Shelves.svelte'

  let home = $state<Home | null>(null)
  let error = $state('')
  const load = () => get<Home>('/api/home').then((h) => (home = h), (e) => (error = message(e)))
  void load()
  $effect(() => onUpdate((u) => { if (u.type === 'library.scanned') void load() }))

  async function forget(i: { id: number }) {
    try { await api('DELETE', `/api/items/${i.id}/progress`); await load() } catch (e) { error = message(e) }
  }

  // The newest title with something to say about it.
  const featured = $derived(home?.recent.find((i) => i.overview) ?? home?.recent[0])
</script>

{#if error}
  <p class="error">{error}</p>
{:else if home}
  <h1 class="hidden">Home</h1>
  <div class="page">
    {#if featured}
      <section class="hero" aria-label="Featured">
        {#key featured.id}<Backdrop ids={[featured.id]} />{/key}
        <h2>{featured.title}</h2>
        <p class="muted">{[subtitle(featured), featured.rating, featured.durationMs ? duration(featured.durationMs) : ''].filter(Boolean).join(' · ')}</p>
        {#if featured.overview}<p class="overview">{featured.overview}</p>{/if}
        <div class="row">
          {#if featured.playable}<a class="button primary" href="/watch/{featured.id}">▶ {featured.position ? 'Resume' : 'Play'}</a>{/if}
          <a class="button" href="/item/{featured.id}">Details</a>
        </div>
      </section>
    {/if}
    <Shelf title="Continue watching" items={home.continue} wide remove={forget} />
    <Shelf title="Next up" items={home.nextUp} wide />
    {#each home.libraries as r (r.libraryId)}<Shelf title="Recently added in {r.title}" items={r.items} href="/library/{r.libraryId}?sort=added" />{/each}
    {#if isOn('watching')}<Shelves />{/if}
    {#each home.genres as r (r.genre)}<Shelf title={r.title} items={r.items} href="/search?genre={encodeURIComponent(r.genre!)}" />{/each}
    {#if !home.recent.length}
      <div class="stack">
        <h2>Nothing to watch yet</h2>
        {#if app.user?.role !== 'admin'}<p class="muted">Ask the admin to share a library with you.</p>
        {:else if app.libraries.length}<p class="muted">Your folders are still being scanned, or no video files were found in them.</p><p><a class="button" href="/settings/health">See any problems</a></p>
        {:else}<p><a class="button primary" href="/settings/libraries">Add a library</a></p>{/if}
      </div>
    {/if}
  </div>
{/if}

<style>
  .page { display: grid; grid-template-columns: minmax(0, 1fr); gap: 28px; }
  .hidden { position: absolute; clip-path: inset(50%); width: 1px; height: 1px; overflow: hidden; }
  .hero { position: relative; isolation: isolate; display: grid; align-content: end; justify-items: start; gap: 12px; min-height: clamp(300px, 56vh, 560px); margin: -28px calc(var(--side) * -1) 0; padding: 40px var(--side) 24px; }
  h2 { max-width: 20ch; }
  .hero h2 { font-size: clamp(2rem, 5vw, 3.5rem); line-height: 1.05; letter-spacing: -0.03em; text-wrap: balance; }
  .overview { max-width: 60ch; display: -webkit-box; -webkit-line-clamp: 3; line-clamp: 3; -webkit-box-orient: vertical; overflow: hidden; }
  .hero .button { min-width: 120px; }
</style>
