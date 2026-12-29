<script lang="ts">
  import ItemGrid from '../components/ItemGrid.svelte'
  import { location } from '../lib/router.svelte'

  const params = $derived(new URLSearchParams(location.search))
  const q = $derived(params.get('q') ?? '')
  const tag = $derived(params.get('tag') ?? '')
  const series = $derived(params.get('collection') ?? '')
  const genre = $derived(params.get('genre') ?? '')
</script>

<div class="stack">
  <h1>{genre || series || (tag ? `Tagged “${tag}”` : `Results for “${q}”`)}</h1>
  <ItemGrid query={genre ? `genre=${encodeURIComponent(genre)}&sort=added` : series ? `collection=${encodeURIComponent(series)}` : tag ? `tag=${encodeURIComponent(tag)}` : `search=${encodeURIComponent(q)}`} empty="No titles match." />
</div>
