<script lang="ts">
  import ItemGrid from '../components/ItemGrid.svelte'
  import { location } from '../lib/router.svelte'

  const q = $derived(new URLSearchParams(location.search).get('q') ?? '')
</script>

<div class="stack">
  <h1>Results for “{q}”</h1>
  <ItemGrid query="search={encodeURIComponent(q)}" empty="No titles match." />
</div>
