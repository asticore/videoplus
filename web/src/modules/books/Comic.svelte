<script lang="ts">
  import { api, get } from '../../lib/api'
  import { keeper, type Contents, type Detail } from './api'
  import Pager from './Pager.svelte'

  let { book, failed }: { book: Detail; failed: (e: unknown) => void } = $props()
  // svelte-ignore state_referenced_locally
  const keep = keeper(book.id, failed)
  // svelte-ignore state_referenced_locally
  let page = $state(book.position?.part ?? 0)
  // svelte-ignore state_referenced_locally
  let rtl = $state(book.rtl)
  let pages = $state(0)
  let width = $state(localStorage.getItem('books-fit') === 'width')
  let area = $state<HTMLElement>()

  const address = (n: number) => `/api/books/item/${book.id}/page/${n}`
  function show(n: number) {
    page = Math.max(0, Math.min(n || 0, pages - 1))
    area?.scrollTo(0, 0)
    keep.save({ part: page, offset: 0, percent: (page + 1) / pages })
    if (page + 1 < pages) new Image().src = address(page + 1)
  }
  // svelte-ignore state_referenced_locally
  get<Contents>(`/api/books/item/${book.id}/contents`).then((c) => { pages = c.pages; if (pages) show(page) }, failed)
  $effect(() => () => keep.flush())

  function direction() {
    rtl = !rtl
    api('PUT', `/api/books/item/${book.id}/direction`, { rtl }).catch(failed)
  }
  function fit() {
    width = !width
    localStorage.setItem('books-fit', width ? 'width' : 'page')
  }
  function tap(e: MouseEvent) {
    const right = e.offsetX > (e.currentTarget as HTMLElement).clientWidth / 2
    show(page + (right !== rtl ? 1 : -1))
  }
</script>

<div class="area" bind:this={area}>
  {#if pages}
    <!-- Keyboard users have the arrow keys and the buttons below. -->
    <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_noninteractive_element_interactions -->
    <img class={{ width }} src={address(page)} alt="Page {page + 1}" onclick={tap} />
  {/if}
</div>
<Pager {page} {pages} {rtl} go={show}>
  {#snippet extra()}
    <button class="quiet" aria-pressed={rtl} onclick={direction}>{rtl ? 'Right to left' : 'Left to right'}</button>
    <button class="quiet" onclick={fit}>{width ? 'Fit page' : 'Fit width'}</button>
  {/snippet}
</Pager>

<style>
  .area { flex: 1; min-height: 0; overflow: auto; text-align: center; }
  img { max-width: 100%; max-height: 100%; object-fit: contain; vertical-align: top; }
  img.width { width: 100%; max-height: none; }
</style>
