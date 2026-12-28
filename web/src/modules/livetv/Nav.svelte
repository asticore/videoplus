<script lang="ts">
  import { app } from '../../lib/app.svelte'
  import { location } from '../../lib/router.svelte'

  const tabs = $derived([
    ['/livetv', 'Channels'], ['/livetv/guide', 'Guide'], ['/livetv/recordings', 'Recordings'],
    ...(app.user?.role === 'admin' ? [['/livetv/edit', 'Edit channels']] : []),
  ])
</script>

<div class="row spread top">
  <h1>Live TV</h1>
  <nav aria-label="Live TV">
    {#each tabs as [href, label] (href)}<a class="button" {href} aria-current={location.path === href ? 'page' : undefined}>{label}</a>{/each}
  </nav>
</div>

<style>
  .top { min-width: 0; }
  nav { display: flex; gap: 6px; overflow-x: auto; max-width: 100%; }
  a { background: none; color: var(--muted); }
  a[aria-current] { background: var(--raised); color: var(--text); }
</style>
