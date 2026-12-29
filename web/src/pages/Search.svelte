<script lang="ts">
  import ItemGrid from '../components/ItemGrid.svelte'
  import { location } from '../lib/router.svelte'

  const params = $derived(new URLSearchParams(location.search))
  const q = $derived(params.get('q') ?? '')
  const tag = $derived(params.get('tag') ?? '')
  const series = $derived(params.get('collection') ?? '')
</script>

<div class="stack">
  <h1>{series || (tag ? `Tagged “${tag}”` : `Results for “${q}”`)}</h1>
  <ItemGrid query={series ? `collection=${encodeURIComponent(series)}` : tag ? `tag=${encodeURIComponent(tag)}` : `search=${encodeURIComponent(q)}`} empty="No titles match." />
</div>
