<script lang="ts">
  import { app, hasKind, isOn, loadStatus, onUpdate, stopListening } from './lib/app.svelte'
  import { api, message } from './lib/api'
  import { webModules } from './lib/modules'
  import { go, links, location, match, type Route } from './lib/router.svelte'
  import GetApp from './components/GetApp.svelte'
  import Login from './pages/Login.svelte'
  import Setup from './pages/Setup.svelte'
  import Settings from './pages/settings/Settings.svelte'

  const core: Route[] = [
    { path: '/', load: () => import('./pages/Home.svelte') },
    { path: '/library/:id', load: () => import('./pages/Library.svelte') },
    { path: '/search', load: () => import('./pages/Search.svelte') },
    { path: '/item/:id', load: () => import('./pages/Item.svelte') },
    { path: '/watch/:id', load: () => import('./pages/Watch.svelte'), bare: true },
    { path: '/settings', load: async () => ({ default: Settings }) },
    { path: '/settings/:section', load: async () => ({ default: Settings }) },
  ]
  const active = $derived(webModules.filter((m) => isOn(m.id)))
  // Pages for visitors without an account. The server refuses them while the module is off.
  const open = webModules.flatMap((m) => m.routes ?? []).filter((r) => r.public)
  const visitor = $derived(match(open, location.path))
  const current = $derived(match([...core, ...active.flatMap((m) => m.routes ?? [])], location.path))

  let problem = $state('')
  let term = $state('')
  loadStatus().catch((e) => (problem = message(e)))

  // Setup stays open after the admin exists, to add the first library.
  let settingUp = $state(false)
  $effect(() => { if (app.status?.needsSetup) settingUp = true })

  let scanning = $state('')
  onUpdate(({ type, data }) => {
    if (type !== 'job.updated' || data.kind !== 'library.scan') return
    scanning = data.status === 'running' ? data.message : ''
  })

  async function signOut() {
    try { await api('POST', '/api/auth/logout') } catch (e) { problem = message(e); return }
    stopListening()
    app.user = null
    go('/')
  }
  function search(e: Event) {
    e.preventDefault()
    if (term.trim()) go('/search?q=' + encodeURIComponent(term.trim()))
  }
  // Libraries that share a page, such as photos, get one link.
  const libraryLinks = $derived.by(() => {
    const links: { href: string; name: string }[] = []
    for (const l of app.libraries) {
      const href = l.page || `/library/${l.id}`
      if (!links.some((x) => x.href === href)) links.push({ href, name: l.pageName || l.name })
    }
    return links
  })
  // The bar holds the places to watch. Other browsing pages sit in the account
  // menu, and pages with a group are listed in Settings.
  const inBar = ['/livetv', '/adult']
  const allNav = $derived(active.flatMap((m) => m.nav ?? []).filter((n) => !n.group && hasKind(n.kinds)))
  // A library that has its own page is linked already.
  const mainNav = $derived(allNav.filter((n) => inBar.includes(n.href) && !libraryLinks.some((l) => l.href === n.href)))
  const menuNav = $derived(allNav.filter((n) => !inBar.includes(n.href)))
  const here = (href: string) => (location.path === href ? 'page' : undefined)
  const inSettings = $derived(location.path.startsWith('/settings') || !!current?.route.settings)
</script>

<div {@attach links}>
  {#if problem}
    <main class="center stack"><p class="error">{problem}</p><button onclick={() => window.location.reload()}>Try again</button></main>
  {:else if visitor}
    {#await visitor.route.load() then page}{#key location.path}<page.default params={visitor.params} />{/key}{/await}
  {:else if !app.status}
    <main class="center"><p class="muted">Loading…</p></main>
  {:else if settingUp}
    <Setup done={() => { settingUp = false; go('/') }} />
  {:else if !app.user}
    <Login />
  {:else if current?.route.bare}
    {#await current.route.load() then page}{#key JSON.stringify(current.params)}<page.default params={current.params} />{/key}{/await}
  {:else}
    <header>
      <a class="brand" href="/"><img src="/icon.svg" alt="" width="28" height="28" />Video Plus</a>
      <nav aria-label="Libraries">
        <a href="/" aria-current={here('/')}>Home</a>
        {#each libraryLinks as l (l.href)}<a href={l.href} aria-current={here(l.href)}>{l.name}</a>{/each}
        {#each mainNav as n (n.href)}<a href={n.href} aria-current={here(n.href)}>{n.label}</a>{/each}
      </nav>
      <form role="search" onsubmit={search}><input type="search" placeholder="Search" aria-label="Search" bind:value={term} /></form>
      <div class="account">
        <a href="/settings" aria-current={inSettings ? 'page' : undefined}>Settings</a>
        {#key location.path}
          <details class="menu">
            <summary aria-label="Account: {app.user.name}"><span class="avatar">{app.user.name.slice(0, 1).toUpperCase()}</span></summary>
            <div class="panel">
              <p class="muted">{app.user.name}</p>
              {#each menuNav as n (n.href)}<a href={n.href} aria-current={here(n.href)}>{n.label}</a>{/each}
              <button class="quiet" onclick={signOut}>Sign out</button>
            </div>
          </details>
        {/key}
      </div>
    </header>
    <main>
      {#if scanning}<p class="muted scan" role="status">Scanning: {scanning}</p>{/if}
      {#if current}
        {#await current.route.load()}
          <p class="muted">Loading…</p>
        {:then page}
          {#key current.route.path + JSON.stringify(current.params)}
            {#if current.route.settings}<Settings params={current.params} page={page.default} />
            {:else}<page.default params={current.params} />{/if}
          {/key}
        {:catch}
          <p class="error">This page could not be loaded. Reload to try again.</p>
        {/await}
      {:else}
        <div class="stack"><h1>There is nothing here</h1><p><a class="button" href="/">Go home</a></p></div>
      {/if}
    </main>
  {/if}
  <GetApp />
</div>

<style>
  header { position: sticky; top: 0; z-index: 10; background: var(--bg); display: flex; align-items: center; gap: 8px 20px; padding: 8px var(--side); border-bottom: 1px solid var(--line); flex-wrap: wrap; }
  .brand { display: flex; align-items: center; gap: 10px; font-weight: 700; letter-spacing: -0.01em; }
  nav { display: flex; gap: 4px; overflow-x: auto; flex: 1 1 200px; min-width: 0; }
  nav a, .account a { display: flex; align-items: center; min-height: 44px; padding: 0 10px; color: var(--muted); white-space: nowrap; border-bottom: 2px solid transparent; }
  nav a:hover, .account a:hover { color: var(--text); }
  a[aria-current='page'] { color: var(--text); border-bottom-color: var(--accent); }
  form { flex: 0 1 220px; }
  .account { display: flex; align-items: center; gap: 8px; }
  .menu { position: relative; }
  .menu summary { display: flex; align-items: center; justify-content: center; width: 44px; height: 44px; cursor: pointer; list-style: none; border-radius: 50%; }
  .menu summary::-webkit-details-marker { display: none; }
  .avatar { width: 32px; height: 32px; display: grid; place-items: center; border-radius: 8px; background: var(--accent); color: var(--on-accent); font-weight: 700; }
  .menu div { position: absolute; right: 0; top: 100%; z-index: 20; display: grid; min-width: 200px; padding: 6px; box-shadow: 0 12px 32px #0008; }
  .menu div a, .menu div p, .menu div button { display: flex; align-items: center; justify-content: start; min-height: 44px; padding: 0 12px; white-space: nowrap; }
  main { padding: 28px var(--side) 64px; }
  .center { min-height: 100dvh; display: grid; place-content: center; }
  .scan { margin-bottom: 16px; }
  @media (max-width: 720px) { header { position: static; } nav { order: 3; flex: 1 1 100%; } form { order: 4; flex: 1 1 100%; } .account { margin-left: auto; } }
</style>
