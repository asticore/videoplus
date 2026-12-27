<script lang="ts">
  import type { Book } from './api'

  let { books }: { books: Book[] } = $props()
  let missing = $state<Record<number, boolean>>({})
</script>

<div class="grid">
  {#each books as b (b.id)}
    <a href="/books/{b.id}">
      <div class={['art', { square: b.format === 'audio' }]}>
        {#if missing[b.id]}<span aria-hidden="true">{b.title}</span>
        {:else}<img src="/api/items/{b.id}/image/poster" alt="" loading="lazy" onerror={() => (missing[b.id] = true)} />{/if}
        {#if b.percent}<i style:width="{b.percent * 100}%"></i>{/if}
      </div>
      <strong>{b.title}</strong>
      <span class="muted">{b.author || (b.series ? `${b.series}${b.number ? ` ${b.number}` : ''}` : '')}</span>
    </a>
  {/each}
</div>

<style>
  a { display: grid; gap: 2px; min-width: 0; align-content: start; }
  .art { position: relative; aspect-ratio: 2 / 3; border-radius: var(--radius); overflow: hidden; background: var(--raised); display: grid; place-items: center; margin-bottom: 6px; }
  .art.square { aspect-ratio: 1; }
  .art span { padding: 12px; text-align: center; color: var(--muted); overflow-wrap: anywhere; }
  img { width: 100%; height: 100%; object-fit: cover; }
  i { position: absolute; left: 0; bottom: 0; height: 4px; background: var(--accent); }
  strong, a > span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  a > span { font-size: 0.875rem; }
</style>
