<script lang="ts">
  import { onUpdate } from '../../lib/app.svelte'
  import { go, location } from '../../lib/router.svelte'
  import { progress } from './api'

  const tabs = [
    ['/photos', 'Timeline'], ['/photos/map', 'Map'], ['/photos/albums', 'Albums'], ['/photos/people', 'People'], ['/photos/places', 'Places'],
    ['/photos/backup', 'Backup and sharing'], ['/photos/similar', 'Similar'], ['/photos/bin', 'Bin'],
  ]
  let term = $state(new URLSearchParams(location.search).get('q') ?? '')
  let busy = $state('')
  $effect(() => onUpdate(({ type, data }) => { if (type === 'photos.progress') busy = progress(data) }))

  // On a phone the current tab can be out of sight.
  function showCurrent(nav: HTMLElement) {
    const tab = nav.querySelector<HTMLElement>('[aria-current]')
    if (tab) nav.scrollLeft = tab.offsetLeft - nav.offsetLeft - 40
  }

  function search(e: SubmitEvent) {
    e.preventDefault()
    if (term.trim()) go('/photos/search?q=' + encodeURIComponent(term.trim()))
  }
</script>

<div class="tabs">
  <nav aria-label="Photos" {@attach showCurrent}>
    {#each tabs as [href, name] (href)}<a {href} aria-current={location.path === href || (href === '/photos/albums' && location.path.startsWith(href)) ? 'page' : undefined}>{name}</a>{/each}
  </nav>
  <form role="search" onsubmit={search}>
    <input type="search" aria-label="Search photos" placeholder="Try “dog on a beach”" bind:value={term} />
  </form>
</div>
{#if busy}<p class="muted busy" role="status">{busy}</p>{/if}

<style>
  .tabs { display: flex; flex-wrap: wrap; gap: 8px 16px; align-items: center; margin-bottom: 16px; }
  nav { display: flex; gap: 4px; overflow-x: auto; flex: 1 1 320px; min-width: 0; }
  a { display: flex; align-items: center; min-height: 44px; padding: 0 14px; border-radius: 999px; color: var(--muted); white-space: nowrap; }
  a:hover { color: var(--text); }
  a[aria-current] { background: var(--raised); color: var(--text); font-weight: 600; }
  form { flex: 0 1 280px; }
  .busy { margin-bottom: 12px; font-size: 0.9rem; }
  @media (max-width: 720px) { form { flex: 1 1 100%; } }
</style>
