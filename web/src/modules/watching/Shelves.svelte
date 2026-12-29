<script lang="ts">
  import Shelf from '../../components/Shelf.svelte'
  import { get } from '../../lib/api'
  import type { Shelves } from './api'

  let shelves = $state<Shelves | null>(null)
  // Home still works if this part fails.
  get<Shelves>('/api/watching/home').then((s) => (shelves = s), () => {})
</script>

{#if shelves}
  <Shelf title="Your watchlist" items={shelves.watchlist} />
  <Shelf title="You may like" items={shelves.recommended} />
{/if}
