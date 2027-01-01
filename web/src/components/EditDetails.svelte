<script lang="ts">
  import { api, message, type ItemDetail } from '../lib/api'

  let { item, done }: { item: ItemDetail; done: () => void } = $props()
  const split = (s: string) => s.split(',').map((v) => v.trim()).filter(Boolean)
  // svelte-ignore state_referenced_locally
  let form = $state({
    title: item.title, sortTitle: item.sortTitle, year: item.year, overview: item.overview,
    genres: item.genres.join(', '), tags: item.tags.join(', '), collections: item.collections.join(', '),
    studios: item.studios.join(', '), originalTitle: item.originalTitle, tagline: item.tagline, rating: item.rating, released: item.released,
  })
  let error = $state('')

  async function save(e: SubmitEvent) {
    e.preventDefault()
    try {
      await api('PUT', `/api/items/${item.id}/details`, {
        ...form, year: Number(form.year) || 0, genres: split(form.genres), tags: split(form.tags), collections: split(form.collections), studios: split(form.studios),
      })
      done()
    } catch (err) { error = message(err) }
  }
</script>

<form class="panel stack" onsubmit={save}>
  <h2>Edit details</h2>
  <p class="muted">What you change is kept when the library is scanned or details are refreshed.</p>
  <label>Title<input required bind:value={form.title} /></label>
  <label>Sort title<input bind:value={form.sortTitle} placeholder="Follows the title" /></label>
  <div class="two">
    <label>Year<input type="number" min="0" max="3000" bind:value={form.year} /></label>
    <label>Release date<input type="date" bind:value={form.released} /></label>
    <label>Content rating<input bind:value={form.rating} placeholder="PG-13" /></label>
  </div>
  <label>Original title<input bind:value={form.originalTitle} /></label>
  <label>Tagline<input bind:value={form.tagline} /></label>
  <label>Summary<textarea rows="5" bind:value={form.overview}></textarea></label>
  <label>Genres, separated by commas<input bind:value={form.genres} /></label>
  <label>Studios or networks, separated by commas<input bind:value={form.studios} /></label>
  <label>Your tags, separated by commas<input bind:value={form.tags} /></label>
  <label>Series or collections, separated by commas<input bind:value={form.collections} /></label>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  <div class="row"><button class="primary">Save</button><button type="button" class="quiet" onclick={done}>Cancel</button></div>
</form>

<style>
  .two { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 160px), 1fr)); gap: 16px; }
  textarea { font: inherit; color: inherit; padding: 8px 12px; border: 1px solid var(--line); border-radius: var(--radius); background: var(--bg); }
</style>
