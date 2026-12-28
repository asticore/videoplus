<script lang="ts">
  import type { Album } from './api'
  import Cover from './Cover.svelte'

  /** by shows the artist under each title, and otherwise the year. */
  let { albums, by = true }: { albums: Album[]; by?: boolean } = $props()
</script>

<div class="grid">
  {#each albums as a (a.id)}
    <a href="/music/album/{a.id}">
      <Cover id={a.id} title={a.title} has={a.image} />
      <strong>{a.title}</strong>
      <span class="muted">{by ? a.artist : a.year || ''}</span>
    </a>
  {/each}
</div>

<style>
  a { display: grid; gap: 2px; min-width: 0; align-content: start; }
  strong { margin-top: 6px; }
  strong, a > span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  a > span { font-size: 0.875rem; min-height: 1.5em; }
</style>
