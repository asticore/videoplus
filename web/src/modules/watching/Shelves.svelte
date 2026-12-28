<script lang="ts">
  import Card from '../../components/Card.svelte'
  import { get, type Item } from '../../lib/api'
  import type { Shelves } from './api'

  let shelves = $state<Shelves | null>(null)
  // Home still works if this part fails.
  get<Shelves>('/api/watching/home').then((s) => (shelves = s), () => {})
</script>

{#snippet shelf(title: string, items: Item[])}
  {#if items.length}
    <section class="stack">
      <h2>{title}</h2>
      <div class="shelf">{#each items as i (i.id)}<Card item={i} />{/each}</div>
    </section>
  {/if}
{/snippet}

{#if shelves}
  {@render shelf('Your watchlist', shelves.watchlist)}
  {@render shelf('You may like', shelves.recommended)}
{/if}

<style>.shelf { display: grid; grid-auto-flow: column; grid-auto-columns: 152px; gap: 16px; overflow-x: auto; padding-bottom: 10px; justify-content: start; }</style>
