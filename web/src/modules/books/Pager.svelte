<script lang="ts">
  import type { Snippet } from 'svelte'

  // Turns pages with taps on the sides, arrow keys and buttons.
  let { page, pages, rtl, go, extra }: { page: number; pages: number; rtl: boolean; go: (n: number) => void; extra?: Snippet } = $props()
  const forward = () => go(page + 1)
  const back = () => go(page - 1)

  function key(e: KeyboardEvent) {
    if (e.target instanceof HTMLInputElement || e.target instanceof HTMLSelectElement) return
    if (e.key === 'ArrowRight') (rtl ? back : forward)()
    else if (e.key === 'ArrowLeft') (rtl ? forward : back)()
  }
</script>

<svelte:window onkeydown={key} />

<footer class="row spread" style:flex-direction={rtl ? 'row-reverse' : 'row'}>
  <button onclick={back} disabled={page <= 0}>Previous</button>
  <div class="row">
    <input type="number" aria-label="Page" min="1" max={pages} value={page + 1} onchange={(e) => go(Number(e.currentTarget.value) - 1)} />
    <span class="muted">of {pages}</span>
    {@render extra?.()}
  </div>
  <button onclick={forward} disabled={page >= pages - 1}>Next</button>
</footer>

<style>
  footer { padding: 8px 12px; border-top: 1px solid var(--line); }
  input[type='number'] { width: 5.5rem; }
</style>
