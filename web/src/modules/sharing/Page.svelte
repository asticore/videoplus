<script lang="ts">
  import { api, get, message, type Item, type Role } from '../../lib/api'
  import { app } from '../../lib/app.svelte'
  import { when } from '../../lib/format'
  import { location } from '../../lib/router.svelte'

  type Invite = { id: number; token: string; role: Role; usesLeft: number; expiresAt: number }
  type Link = { id: number; token: string; title: string; by: string; locked: boolean; expiresAt: number }
  const admin = app.user?.role === 'admin'
  const itemId = Number(new URLSearchParams(location.search).get('item'))
  let item = $state<Item | null>(null)
  let invites = $state<Invite[]>([])
  let links = $state<Link[]>([])
  let password = $state('')
  let days = $state(7)
  let role = $state<Role>('member')
  let all = $state(true)
  let libraries = $state<number[]>([])
  let uses = $state(1)
  let copied = $state('')
  let error = $state('')

  async function load() {
    links = await get<Link[]>('/api/sharing/links')
    if (admin) invites = await get<Invite[]>('/api/sharing/invites')
  }
  async function run(fn: () => Promise<unknown>) {
    error = ''
    try { await fn(); await load() } catch (e) { error = message(e) }
  }
  void run(async () => { if (itemId) item = await get<Item>(`/api/items/${itemId}`) })

  const url = (path: string) => window.location.origin + path
  // Copying needs https or localhost, so the address is also on screen.
  async function copy(path: string) {
    try { await navigator.clipboard.writeText(url(path)); copied = path } catch { copied = '' }
  }
  const share = (e: Event) => {
    e.preventDefault()
    void run(async () => { await api('POST', '/api/sharing/links', { itemId, password, days }); password = '' })
  }
  const invite = (e: Event) => {
    e.preventDefault()
    void run(() => api('POST', '/api/sharing/invites', { role, allLibraries: all, libraries, uses, days }))
  }
</script>

<div class="stack page">
  <h1>Sharing</h1>
  {#if error}<p class="error" role="alert">{error}</p>{/if}

  {#if item}
    <form class="panel stack" onsubmit={share}>
      <h2>Share {item.title}</h2>
      <p class="muted">Anyone with the link can play or save this file, without an account.</p>
      <label>Password, if you want one<input type="password" autocomplete="new-password" bind:value={password} /></label>
      <label>Days it works<input type="number" min="1" max="365" bind:value={days} required /></label>
      <div><button class="primary">Make link</button></div>
    </form>
  {/if}

  <section class="panel">
    <h2>Shared titles</h2>
    {#if !links.length}<p class="muted">Nothing is shared. Open a movie or episode and choose Share.</p>{/if}
    <ul class="list">
      {#each links as l (l.id)}
        <li>
          <div><strong>{l.title}</strong><br /><small class="muted">{l.locked ? 'Password · ' : ''}{admin ? `${l.by} · ` : ''}Ends {when(l.expiresAt)}</small><br /><small class="break">{url(`/share/${l.token}`)}</small></div>
          <div class="row">
            <button onclick={() => copy(`/share/${l.token}`)}>{copied === `/share/${l.token}` ? 'Copied' : 'Copy'}</button>
            <button class="quiet danger" onclick={() => run(() => api('DELETE', `/api/sharing/links/${l.id}`))}>Stop sharing</button>
          </div>
        </li>
      {/each}
    </ul>
  </section>

  {#if admin}
    <form class="panel stack" onsubmit={invite}>
      <h2>Invite someone</h2>
      <p class="muted">They open the link and choose their own name and password.</p>
      <label>Type<select bind:value={role}><option value="member">Member</option><option value="child">Child</option><option value="guest">Guest</option></select></label>
      <div>
        <label class="check"><input type="checkbox" bind:checked={all} />Every library, including new ones</label>
        {#if !all}{#each app.libraries.filter((l) => !l.private) as l (l.id)}<label class="check"><input type="checkbox" value={l.id} bind:group={libraries} />{l.name}</label>{/each}{/if}
      </div>
      <label>How many people can use it<input type="number" min="1" max="100" bind:value={uses} required /></label>
      <label>Days it works<input type="number" min="1" max="365" bind:value={days} required /></label>
      <div><button class="primary">Make invite link</button></div>
      <ul class="list">
        {#each invites as i (i.id)}
          <li>
            <div><small class="break">{url(`/join/${i.token}`)}</small><br /><small class="muted">{i.role} · {i.usesLeft} left · Ends {when(i.expiresAt)}</small></div>
            <div class="row">
              <button type="button" onclick={() => copy(`/join/${i.token}`)}>{copied === `/join/${i.token}` ? 'Copied' : 'Copy'}</button>
              <button type="button" class="quiet danger" onclick={() => run(() => api('DELETE', `/api/sharing/invites/${i.id}`))}>Cancel</button>
            </div>
          </li>
        {/each}
      </ul>
    </form>
  {/if}
</div>

<style>.page { max-width: 720px; }</style>
