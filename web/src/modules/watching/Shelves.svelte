<script lang="ts">
  import Shelf from '../../components/Shelf.svelte'
  import { get } from '../../lib/api'
  import type { Shelves } from './api'

  let shelves = $state<Shelves | null>(null)
  let invites = $state<{ code: string; from: string; title: string }[]>([])
  get<typeof invites>('/api/watching/invites').then((i) => (invites = i), () => {})
  // Home still works if this part fails.
  get<Shelves>('/api/watching/home').then((s) => (shelves = s), () => {})
</script>

{#each invites as i (i.code)}
  <p class="invite"><span>{i.from} asks you to watch {i.title} together.</span> <a class="button" href="/watching/together/{i.code}">Join</a></p>
{/each}
{#if shelves}
  <Shelf title="Your watchlist" items={shelves.watchlist} />
  <Shelf title="You may like" items={shelves.recommended} />
{/if}
