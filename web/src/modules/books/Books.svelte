<script lang="ts">
  import { get, message } from '../../lib/api'
  import { onUpdate } from '../../lib/app.svelte'
  import type { List } from './api'
  import Shelf from './Shelf.svelte'

  let search = $state('')
  let format = $state('')
  let limit = $state(120)
  let list = $state<List | null>(null)
  let error = $state('')

  const load = () => get<List>(`/api/books/list?${new URLSearchParams({ search, format, limit: String(limit) })}`)
    .then((l) => { list = l; error = '' }, (e) => (error = message(e)))

  $effect(() => { void load() })
  $effect(() => onUpdate((u) => { if (u.type === 'library.scanned') void load() }))
</script>

<div class="stack">
  <div class="row spread">
    <h1>Books</h1>
    <div class="row">
      <input type="search" aria-label="Search books" placeholder="Title, author or series" bind:value={search} />
      <select aria-label="Type" bind:value={format}>
        <option value="">Everything</option>
        <option value="epub">Ebooks</option>
        <option value="pdf">PDFs</option>
        <option value="comic">Comics and manga</option>
        <option value="audio">Audiobooks</option>
      </select>
    </div>
  </div>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if list}
    {#if list.continue.length && !search && !format}
      <h2>Continue</h2>
      <Shelf books={list.continue} />
      <h2>All books</h2>
    {/if}
    {#if !list.total}<p class="muted">{search || format ? 'No books found.' : 'No books yet. Add a library of books or audiobooks in Settings.'}</p>{/if}
    <Shelf books={list.books} />
    {#if list.books.length < list.total && limit < 500}<button onclick={() => (limit = 500)}>Show more</button>{/if}
    {#if list.total > 500 && limit === 500}<p class="muted">Showing 500 of {list.total}. Search to find the rest.</p>{/if}
  {/if}
</div>

<style>
  input, select { width: auto; }
</style>
