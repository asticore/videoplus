<script lang="ts">
  import type { Item } from '../lib/api'
  import Card from './Card.svelte'

  /** A titled strip of posters that scrolls sideways. It is left out when empty. */
  let { title, items, wide = false, href = '' }: { title: string; items: Item[]; wide?: boolean; href?: string } = $props()
</script>

{#if items.length}
  <section>
    <h2>{#if href}<a {href}>{title} <span aria-hidden="true">›</span></a>{:else}{title}{/if}</h2>
    <div class={{ wide }}>{#each items as i (i.id)}<Card item={i} {wide} />{/each}</div>
  </section>
{/if}

<style>
  section { display: grid; gap: 6px; min-width: 0; }
  h2 a:hover { color: var(--accent); }
  div { display: grid; grid-auto-flow: column; grid-auto-columns: clamp(120px, 34vw, 168px); gap: 18px; overflow-x: auto; justify-content: start; padding: 10px 8px 12px; margin: 0 -8px; scroll-padding: 8px; }
  div.wide { grid-auto-columns: clamp(200px, 60vw, 272px); }
</style>
