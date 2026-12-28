<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import type { Params } from '../../lib/router.svelte'
  import { fileURL, type Detail } from './api'

  let { params }: { params: Params } = $props()
  let book = $state<Detail | null>(null)
  let noArt = $state(false)
  let error = $state('')
  let note = $state('')
  let sending = $state(false)

  async function run(fn: () => Promise<unknown>) {
    error = ''
    note = ''
    try { await fn() } catch (e) { error = message(e) }
  }
  const load = () => run(async () => (book = await get<Detail>(`/api/books/item/${params.id}`)))
  $effect(() => { void load() })

  async function send() {
    sending = true
    await run(async () => {
      await api('POST', `/api/books/item/${params.id}/send`)
      note = 'Sent. It can take a few minutes to arrive.'
    })
    sending = false
  }
  const forget = () => run(async () => {
    await api('DELETE', `/api/books/item/${params.id}/progress`)
    await load()
  })
</script>

{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if book}
  <article>
    {#if !noArt}<img src="/api/items/{book.id}/image/poster" alt="" onerror={() => (noArt = true)} />{/if}
    <div class="stack">
      <p class="muted"><a class="up" href="/books">Books</a></p>
      <h1>{book.title}</h1>
      <p class="muted">{[book.author, book.series && `${book.series}${book.number ? ` ${book.number}` : ''}`, book.year || ''].filter(Boolean).join(' · ')}</p>
      <div class="row">
        <a class="button primary" href="/books/{book.id}/read">{book.position ? 'Continue' : book.format === 'audio' ? 'Listen' : 'Read'}</a>
        {#if book.format !== 'audio'}
          <a class="button" href="{fileURL(book.id, book.fileId)}?download=1">Download</a>
          <button onclick={send} disabled={sending}>{sending ? 'Sending…' : 'Send to e-reader'}</button>
        {/if}
        {#if book.position}<button class="quiet" onclick={forget}>Start over</button>{/if}
      </div>
      {#if note}<p role="status">{note}</p>{/if}
      {#if book.position}<p class="muted">{Math.round(book.position.percent * 100)}% done</p>{/if}
      {#if book.overview}<p class="overview">{book.overview}</p>{/if}
      <p class="muted break small">{book.tracks.length > 1 ? `${book.tracks.length} files` : book.fileName}</p>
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
  @media (max-width: 640px) { article { grid-template-columns: minmax(0, 1fr); gap: 20px; } }
</style>
