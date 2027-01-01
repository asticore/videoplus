<script lang="ts">
  import Pick from '../../components/Pick.svelte'
  import type { Chosen } from '../../lib/chosen.svelte'
  import type { Album } from './api'
  import Cover from './Cover.svelte'

  /** by shows the artist under each title, and otherwise the year. */
  let { albums, by = true, chosen }: { albums: Album[]; by?: boolean; chosen?: Chosen } = $props()
</script>

<div class="grid">
  {#each albums as a (a.id)}
    <Pick {chosen} id={a.id} name={a.title}><a href="/music/album/{a.id}">
      <Cover id={a.id} title={a.title} has={a.image} />
      <strong>{a.title}</strong>
      <span class="muted">{by ? a.artist : a.year || ''}</span>
    </a></Pick>
  {/each}
</div>

<style>
  a { display: grid; gap: 2px; min-width: 0; align-content: start; }
  strong { margin-top: 6px; }
  strong, a > span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  a > span { font-size: 0.875rem; min-height: 1.5em; }
</style>
