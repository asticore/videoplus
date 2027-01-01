<script lang="ts">
  import Filters from '../../components/Filters.svelte'
  import Manage from '../../components/Manage.svelte'
  import { get, message } from '../../lib/api'
  import { app, onUpdate } from '../../lib/app.svelte'
  import { Chosen } from '../../lib/chosen.svelte'
  import { go, location } from '../../lib/router.svelte'
  import type { Book, List } from './api'
  import Shelf from './Shelf.svelte'

  const query = $derived(new URLSearchParams(location.search))
  const narrowed = $derived(!!(query.get('search') || query.get('format') || query.get('rules')))
  let books = $state<Book[]>([])
  let first = $state<List | null>(null)
  let total = $state(-1)
  let error = $state('')
  let end = $state<HTMLElement>()
  let run = 0
  let busy = false
  const chosen = new Chosen()
  chosen.shown = () => books.map((b) => b.id)
  $effect(() => { void location.search; return () => chosen.stop() })
  const all = async () => (await get<{ ids: number[] }>(`/api/books/list?${query}&only=ids`)).ids
  // Ebooks and audiobooks have their own naming patterns.
  const kind = $derived(query.get('format') === 'audio' || !app.libraries.some((l) => l.kind === 'books') ? 'audiobooks' : 'books')

  async function load(offset: number, limit = 120) {
    const mine = offset ? run : ++run
    busy = true
    try {
      const l = await get<List>(`/api/books/list?${query}&limit=${limit}&offset=${offset}`)
      if (mine !== run) return
      books = offset ? [...books, ...l.books] : l.books
      if (!offset) first = l
      total = l.total
      error = ''
    } catch (e) { if (mine === run) error = message(e) } finally { if (mine === run) busy = false }
  }
  const reload = () => load(0, Math.min(500, Math.max(120, books.length)))
  $effect(() => { void query.toString(); void load(0) })
  $effect(() => onUpdate((u) => { if (u.type === 'library.scanned' || u.type === 'metadata.updated') void reload() }))
  $effect(() => {
    if (!end) return
    const see = new IntersectionObserver((e) => { if (e[0].isIntersecting && !busy && books.length < total) void load(books.length) }, { rootMargin: '600px' })
    see.observe(end)
    void books.length // look again after each page, in case the end is still in view
    return () => see.disconnect()
  })
  function format(v: string) {
    const next = new URLSearchParams(location.search)
    v ? next.set('format', v) : next.delete('format')
    go('/books' + (next.size ? `?${next}` : ''), true)
  }
</script>

<div class="stack">
  <div class="row"><h1>Books</h1>{#if total >= 0}<span class="muted" role="status">{total.toLocaleString()} {total === 1 ? 'book' : 'books'}</span>{/if}</div>
  <Filters kind="books" type="book" order={['series', 'title', 'author', 'added', 'year', 'released', 'myrating', 'size', 'random']} hint="Title, author or series" quick={['reading', 'finished', 'noauthor', 'duplicate']}>
    <select aria-label="Type" value={query.get('format') ?? ''} onchange={(e) => format(e.currentTarget.value)}>
      <option value="">Everything</option>
      <option value="epub">Ebooks</option>
      <option value="pdf">PDFs</option>
      <option value="comic">Comics and manga</option>
      <option value="audio">Audiobooks</option>
    </select>
    <button aria-pressed={chosen.on} onclick={() => (chosen.on ? chosen.stop() : (chosen.on = true))}>Choose books</button>
  </Filters>
  <Manage {chosen} {kind} {all} changed={reload} />
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if first?.continue.length && !narrowed && !chosen.on}
    <h2>Continue</h2>
    <Shelf books={first.continue} />
    <h2>All books</h2>
  {/if}
  {#if total === 0}<p class="muted">{narrowed ? 'No books found.' : 'No books yet. Add a library of books or audiobooks in Settings.'}</p>{/if}
  <Shelf {books} {chosen} />
  <div bind:this={end}></div>
</div>

<style>
  select { width: auto; }
</style>
