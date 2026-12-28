<script lang="ts">
  import { get, message } from '../../lib/api'
  import type { Params } from '../../lib/router.svelte'
  import type { Detail } from './api'
  import Audio from './Audio.svelte'
  import Comic from './Comic.svelte'
  import Epub from './Epub.svelte'
  import Pdf from './Pdf.svelte'

  let { params }: { params: Params } = $props()
  let book = $state<Detail | null>(null)
  let error = $state('')

  $effect(() => { get<Detail>(`/api/books/item/${params.id}`).then((b) => (book = b), (e) => (error = message(e))) })
  const failed = (e: unknown) => (error = message(e))
  const views = { epub: Epub, pdf: Pdf, comic: Comic, audio: Audio }
  const View = $derived(book && views[book.format])
</script>

<div class="reader">
  <header>
    <a class="button quiet" href="/books/{params.id}">Back</a>
    <strong>{book?.title ?? ''}</strong>
  </header>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if book && View}<View {book} {failed} />{:else if !error}<p class="muted">Loading…</p>{/if}
</div>

<style>
  .reader { height: 100dvh; display: flex; flex-direction: column; }
  header { display: flex; align-items: center; gap: 12px; padding: 4px 12px; border-bottom: 1px solid var(--line); }
  strong { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  p { padding: 8px 16px; }
</style>
