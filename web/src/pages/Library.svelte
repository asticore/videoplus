<script lang="ts">
  import ItemGrid from '../components/ItemGrid.svelte'
  import { app } from '../lib/app.svelte'
  import type { Params } from '../lib/router.svelte'

  let { params }: { params: Params } = $props()
  let sort = $state('title')
  const lib = $derived(app.libraries.find((l) => l.id === Number(params.id)))
</script>

<div class="stack">
  <div class="row spread">
    <h1>{lib?.name ?? 'Library'}</h1>
    <select aria-label="Sort by" bind:value={sort}>
      <option value="title">By title</option><option value="added">Newest first</option><option value="year">By year</option>
    </select>
  </div>
  <ItemGrid query="library={params.id}&sort={sort}" empty="Nothing here yet." />
</div>

<style>select { width: auto; }</style>
