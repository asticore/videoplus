<script lang="ts">
  import type { Component } from 'svelte'
  import { app, isOn } from '../../lib/app.svelte'
  import { webModules } from '../../lib/modules'
  import type { Params } from '../../lib/router.svelte'

  let { params }: { params: Params } = $props()
  type Section = { id: string; label: string; load: () => Promise<{ default: Component }> }
  const sections = $derived<Section[]>([
    { id: 'account', label: 'Your account', load: () => import('./Account.svelte') },
    ...(app.user?.role === 'admin'
      ? [
          { id: 'libraries', label: 'Libraries', load: () => import('./Libraries.svelte') },
          { id: 'people', label: 'People', load: () => import('./People.svelte') },
          { id: 'activity', label: 'Sign-in log', load: () => import('./Audit.svelte') },
          { id: 'features', label: 'Features', load: () => import('./Features.svelte') },
          { id: 'backups', label: 'Backups', load: () => import('./Backups.svelte') },
          { id: 'updates', label: 'Updates', load: () => import('./Updates.svelte') },
          { id: 'monitor', label: 'Dashboard', load: () => import('./Monitor.svelte') },
          { id: 'health', label: 'Health and activity', load: () => import('./Health.svelte') },
          ...webModules.filter((m) => isOn(m.id)).flatMap((m) => (m.settings ?? []).map((s, i) => ({ id: i ? `${m.id}-${i}` : m.id, ...s }))),
        ]
      : []),
  ])
  const current = $derived(sections.find((s) => s.id === params.section) ?? sections[0])
</script>

<div class="settings">
  <nav aria-label="Settings">
    {#each sections as s (s.id)}<a href="/settings/{s.id}" aria-current={s.id === current.id ? 'page' : undefined}>{s.label}</a>{/each}
  </nav>
  <div class="stack">
    <h1>{current.label}</h1>
    {#await current.load() then page}<page.default />{:catch}<p class="error">This page could not be loaded. Reload to try again.</p>{/await}
  </div>
</div>

<style>
  .settings { display: grid; grid-template-columns: 200px minmax(0, 720px); gap: 40px; }
  nav { display: grid; align-content: start; }
  nav a { display: flex; align-items: center; min-height: 44px; padding: 0 12px; border-radius: var(--radius); color: var(--muted); }
  nav a:hover { color: var(--text); }
  nav a[aria-current] { background: var(--raised); color: var(--text); }
  @media (max-width: 720px) { .settings { grid-template-columns: minmax(0, 1fr); gap: 20px; } nav { grid-auto-flow: column; overflow-x: auto; justify-content: start; } nav a { white-space: nowrap; } }
</style>
