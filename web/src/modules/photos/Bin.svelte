<script lang="ts">
  import Grid from './Grid.svelte'
  import Tabs from './Tabs.svelte'
</script>

<Tabs />
<div class="stack">
  <h1>Bin</h1>
  <p class="muted">Photos stay here until you put them back or delete them for good. Nothing is deleted by itself.</p>
  <Grid query="trash=1" bin empty="The bin is empty." />
</div>
