<script lang="ts">
  import { get } from '../../lib/api'
  import { app, onUpdate } from '../../lib/app.svelte'
  import { location } from '../../lib/router.svelte'
  import type { QueueView } from './types'

  // Only admins see these tabs. Everyone else uses the requests page alone.
  const admin = $derived(app.user?.role === 'admin')
  let queue = $state(0)
  const count = () => get<QueueView>('/api/arr/queue').then((q) => (queue = q.downloads.filter((d) => d.state !== 'imported').length), () => {})
  $effect(() => { if (admin) void count() })
  $effect(() => onUpdate((u) => { if (admin && u.type === 'arr.queue') void count() }))

  const tabs = [
    ['/arr', 'Following'], ['/arr/add', 'Add'], ['/arr/library', 'In your libraries'], ['/arr/collections', 'Collections'], ['/arr/requests', 'Requests'], ['/arr/search', 'Search'], ['/arr/queue', 'Downloads'], ['/arr/calendar', 'Calendar'],
    ['/arr/wanted', 'Wanted'], ['/arr/history', 'History'], ['/arr/sort', 'Sort'],
  ]
</script>

{#if admin}
  <nav aria-label="Find and download">
    {#each tabs as [href, label] (href)}
      <a {href} aria-current={location.path === href ? 'page' : undefined}>{label}{#if href === '/arr/queue' && queue}<b aria-label="{queue} downloads">{queue}</b>{/if}</a>
    {/each}
  </nav>
{/if}

<style>
  nav { display: flex; gap: 6px; overflow-x: auto; margin-bottom: 24px; }
  a { display: inline-flex; align-items: center; gap: 8px; min-height: 44px; padding: 0 14px; border-radius: 22px; color: var(--muted); white-space: nowrap; }
  a:hover { color: var(--text); }
  a[aria-current] { background: var(--raised); color: var(--text); font-weight: 600; }
  b { min-width: 22px; padding: 0 6px; border-radius: 11px; background: var(--accent); color: var(--on-accent); font-size: 0.8rem; text-align: center; }
</style>
