<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { app, loadStatus, loadUser } from '../../lib/app.svelte'
  import { readPass, serverName, type Pass } from './pass'

  type Account = { serverId: string; shared: boolean; servers: { id: string; name: string; urls: string[] }[]; offered: Pass[] }
  let account = $state<Account | null>(null)
  let password = $state('')
  let file = $state<HTMLInputElement>()
  let name = $state(app.user?.name ?? '')
  let namePassword = $state('')
  let deletePassword = $state('')
  let sure = $state(false)
  let code = $state<{ code: string; expiresAt: number } | null>(null)
  let done = $state('')
  let error = $state('')
  let busy = $state(false)

  async function load() { account = await get<Account>('/api/network/account') }
  async function run(fn: () => Promise<unknown>, after = '') {
    error = done = ''
    busy = true
    try { await fn(); done = after } catch (e) { error = message(e) } finally { busy = false }
  }
  void run(load)

  const add = (e: Event) => {
    e.preventDefault()
    void run(async () => {
      await api('POST', '/api/network/account/add', { pass: await readPass(file!, 'access'), password })
      password = ''
      await load()
    }, 'Added. Sign in there with the same name and password.')
  }
  const accept = (pass: Pass) => run(async () => {
    await api('POST', '/api/network/account/add', { pass, password })
    password = ''
    await load()
  }, 'Added. Sign in there with the same name and password.')
  const rename = (e: Event) => {
    e.preventDefault()
    void run(async () => {
      await api('POST', '/api/network/account/name', { name, password: namePassword })
      namePassword = ''
      await loadUser()
    }, 'Your name was changed.')
  }
  const remove = (e: Event) => {
    e.preventDefault()
    void run(async () => {
      await api('POST', '/api/network/account/delete', { password: deletePassword })
      await loadStatus()
    })
  }
</script>

<div class="stack page">
  <h1>Your servers</h1>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if done}<p class="good" role="status">{done}</p>{/if}

  {#if account}
    <section class="panel stack">
      <h2>Servers on your account</h2>
      {#if !account.servers.length}<p class="muted">Only this one. Add another with its access file.</p>{/if}
      <ul class="list">
        {#each account.servers as s (s.id)}
          <li><div><strong>{s.name}</strong><br />{#each s.urls as u (u)}<a class="break" href={u} target="_blank" rel="noreferrer">{u}</a><br />{/each}</div></li>
        {/each}
      </ul>
      {#if account.servers.length}
        <p class="muted">Your place in films and episodes follows you between them, and stays with you if one removes your account. Adult viewing is never shared.</p>
        <div><button disabled={busy} onclick={() => run(async () => { await api('POST', '/api/network/sync'); await load() }, 'Up to date.')}>Fetch history now</button></div>
      {/if}
    </section>

    {#each account.offered as p (p.code)}
      <section class="panel stack">
        <h2>{serverName(p)} offers you access</h2>
        <label>Your password<input type="password" autocomplete="current-password" bind:value={password} /></label>
        <div><button class="primary" disabled={busy || !password} onclick={() => accept(p)}>Accept</button></div>
      </section>
    {/each}

    <form class="panel stack" onsubmit={add}>
      <h2>Add a server</h2>
      <p class="muted">The owner of that server gives you an access file. Your password needs at least 12 characters.</p>
      <label>Access file<input type="file" accept=".videoplus,application/json" bind:this={file} required /></label>
      <label>Your password<input type="password" autocomplete="current-password" bind:value={password} required /></label>
      <div><button class="primary" disabled={busy}>Add server</button></div>
    </form>
  {/if}

  <section class="panel stack">
    <h2>Set up a new phone or TV</h2>
    <p class="muted">On the new device, enter this server's address and then this code. It works once, for 10 minutes.</p>
    {#if code}
      <p class="code">{code.code}</p>
      <p class="muted break">Or open {window.location.origin}/restore/{code.code} on it.</p>
    {/if}
    <div><button onclick={() => run(async () => { code = await api('POST', '/api/network/restore') })}>Get a code</button></div>
  </section>

  <form class="panel stack" onsubmit={rename}>
    <h2>Your name</h2>
    <p class="muted">Changes on every server on your account. A server that is off changes when it is next reachable.</p>
    <label>Name<input bind:value={name} maxlength="64" required /></label>
    <label>Your password<input type="password" autocomplete="current-password" bind:value={namePassword} required /></label>
    <div><button disabled={busy}>Change name</button></div>
  </form>

  <form class="panel stack" onsubmit={remove}>
    <h2>Delete your account</h2>
    <p class="muted">Removes your account, history, playlists and private libraries' listings from every server on it. Files on disk stay. This cannot be undone.</p>
    <label>Your password<input type="password" autocomplete="current-password" bind:value={deletePassword} required /></label>
    <label class="check"><input type="checkbox" bind:checked={sure} />I understand this cannot be undone</label>
    <div><button class="danger" disabled={busy || !sure}>Delete my account</button></div>
  </form>
</div>

<style>
  .page { max-width: 720px; }
  .code { font-size: 2rem; font-weight: 700; letter-spacing: 0.15em; }
</style>
