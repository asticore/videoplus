<script lang="ts">
  import type { Component } from 'svelte'
  import { app, hasKind, isOn } from '../../lib/app.svelte'
  import { groups, webModules, type Group } from '../../lib/modules'
  import { location, type Params } from '../../lib/router.svelte'

  /** page is shown in place of a section, for pages that have their own address. */
  let { params, page: Own }: { params: Params; page?: Component<any> } = $props()
  type Section = { href: string; label: string; group: Group; load?: () => Promise<{ default: Component }> }
  const section = (id: string, group: Group, label: string, load: Section['load']): Section => ({ href: `/settings/${id}`, group, label, load })
  const sections = $derived.by<Section[]>(() => {
    const on = webModules.filter((m) => isOn(m.id))
    const pages = on.flatMap((m) => m.nav ?? []).flatMap((n) => (n.group && hasKind(n.kinds) ? [{ href: n.href, label: n.label, group: n.group }] : []))
    const own = [section('account', 'Your account', 'Account and appearance', () => import('./Account.svelte')), ...pages]
    if (app.user?.role !== 'admin') return own
    return [
      ...own,
      section('libraries', 'Library', 'Libraries', () => import('./Libraries.svelte')),
      section('duplicates', 'Library', 'Duplicates', () => import('./Duplicates.svelte')),
      section('cleanup', 'Library', 'Free up space', () => import('./FreeSpace.svelte')),
      // A module's sections keep the number they have, shown or not.
      ...on.flatMap((m) => (m.settings ?? []).flatMap((s, i) => (hasKind(s.kinds) ? [section(i ? `${m.id}-${i}` : m.id, m.group ?? 'Library', s.label, s.load)] : []))),
      section('streaming', 'Server', 'Streaming', () => import('./Streaming.svelte')),
      section('people', 'Server', 'People', () => import('./People.svelte')),
      section('access', 'Server', 'Library access', () => import('./Access.svelte')),
      section('activity', 'Server', 'Sign-in log', () => import('./Audit.svelte')),
      section('features', 'Server', 'Features', () => import('./Features.svelte')),
      section('backups', 'Server', 'Backups', () => import('./Backups.svelte')),
      section('updates', 'Server', 'Updates', () => import('./Updates.svelte')),
      section('monitor', 'Server', 'Dashboard', () => import('./Monitor.svelte')),
      section('health', 'Server', 'Health and activity', () => import('./Health.svelte')),
    ]
  })
  const byGroup = $derived(groups.map((g, i) => [g, sections.filter((s) => s.group === g), i] as const))
  const current = $derived(sections.find((s) => s.href === (Own ? location.path : `/settings/${params.section}`)) ?? (Own ? undefined : sections[0]))

  // Groups the person opened or closed. Until then, only the group of the current page is open.
  const key = 'settings-groups'
  const saved = (): Partial<Record<Group, boolean>> => {
    try { return JSON.parse(localStorage.getItem(key) ?? '{}') ?? {} } catch { return {} }
  }
  let choice = $state(saved())
  const isOpen = (g: Group) => choice[g] ?? g === current?.group
  function toggle(g: Group) {
    choice = { ...choice, [g]: !isOpen(g) }
    try { localStorage.setItem(key, JSON.stringify(choice)) } catch { /* blocked: the choice lasts this visit */ }
  }
</script>

<div class="settings">
  <nav aria-label="Settings">
    {#each byGroup as [g, list, i] (g)}
      {#if list.length}
        <div class="group">
          <h2><button type="button" aria-expanded={isOpen(g)} aria-controls="settings-group-{i}" onclick={() => toggle(g)}>{g}</button></h2>
          <div id="settings-group-{i}" hidden={!isOpen(g)}>
            {#each list as s (s.href)}<a href={s.href} aria-current={s === current ? 'page' : undefined}>{s.label}</a>{/each}
          </div>
        </div>
      {/if}
    {/each}
  </nav>
  <div class="stack">
    {#if Own}<Own />
    {:else if current?.load}
      <h1>{current.label}</h1>
      {#await current.load() then page}<page.default />{:catch}<p class="error">This page could not be loaded. Reload to try again.</p>{/await}
    {/if}
  </div>
</div>

<style>
  .settings { display: grid; grid-template-columns: 220px minmax(0, 820px); gap: 40px; align-items: start; }
  nav { display: grid; align-content: start; }
  .group + .group { margin-top: 8px; }
  h2 { margin: 0; font-size: 0.75rem; text-transform: uppercase; letter-spacing: 0.08em; }
  h2 button { width: 100%; min-height: 40px; display: flex; align-items: center; justify-content: space-between; padding: 0 12px; background: none; border: 0; border-radius: var(--radius); color: var(--muted); font: inherit; letter-spacing: inherit; text-transform: inherit; text-align: left; cursor: pointer; }
  h2 button:hover { color: var(--text); }
  h2 button::after { content: '▸'; }
  h2 button[aria-expanded='true']::after { content: '▾'; }
  nav a { display: flex; align-items: center; min-height: 40px; padding: 0 12px; border-radius: var(--radius); color: var(--muted); }
  nav a:hover { color: var(--text); }
  nav a[aria-current] { background: var(--raised); color: var(--text); }
  @media (max-width: 720px) {
    .settings { grid-template-columns: minmax(0, 1fr); gap: 20px; }
    h2 button, nav a { min-height: 44px; }
  }
</style>
