<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { app, loadUser } from '../../lib/app.svelte'
  import { when } from '../../lib/format'
  import Appearance from './Appearance.svelte'
  import TwoStep from './TwoStep.svelte'

  type Session = { id: number; device: string; lastSeenAt: number; current: boolean }
  type Key = { id: number; name: string; createdAt: number; key?: string }
  let sessions = $state<Session[]>([])
  let keys = $state<Key[]>([])
  let email = $state(app.user?.email ?? '')
  let emailPassword = $state('')
  const changeEmail = (e: Event) => {
    e.preventDefault()
    void run(async () => { await api('PUT', '/api/me/email', { email, password: emailPassword }); emailPassword = ''; await loadUser() }, 'Email saved. If a confirmation message arrives, open its link.')
  }
  let current = $state('')
  let next = $state('')
  let keyName = $state('')
  let newKey = $state('')
  let note = $state('')
  let error = $state('')

  const load = async () => { [sessions, keys] = await Promise.all([get<Session[]>('/api/me/sessions'), get<Key[]>('/api/me/keys')]) }
  async function run(fn: () => Promise<unknown>, done = '') {
    error = note = ''
    try { await fn(); await load(); note = done } catch (e) { error = message(e) }
  }
  void run(async () => {})

  const change = (e: Event) => {
    e.preventDefault()
    void run(async () => { await api('PUT', '/api/me/password', { current, new: next }); current = next = '' }, 'Password changed. Your other devices were signed out.')
  }
  const addKey = (e: Event) => {
    e.preventDefault()
    void run(async () => { newKey = (await api<Key>('POST', '/api/me/keys', { name: keyName })).key!; keyName = '' })
  }
</script>

<p class="muted">Signed in as {app.user?.email || app.user?.name}</p>
{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if note}<p role="status">{note}</p>{/if}

<form class="panel stack" onsubmit={changeEmail}>
  <h2>Email</h2>
  {#if !app.user?.email}<p>Add your email address. It becomes what you sign in with.</p>
  {:else if !app.user.emailVerified}<p class="muted">Not confirmed yet. <button type="button" class="quiet" onclick={() => run(() => api('POST', '/api/me/email/send'), 'Email sent.')}>Send the link again</button></p>{/if}
  <label>Email address<input type="email" autocomplete="email" bind:value={email} required /></label>
  <label>Your password<input type="password" autocomplete="current-password" bind:value={emailPassword} required /></label>
  <div><button>Save email</button></div>
</form>

<form class="panel stack" onsubmit={change}>
  <h2>Change password</h2>
  <label>Current password<input type="password" autocomplete="current-password" bind:value={current} required /></label>
  <label>New password<input type="password" autocomplete="new-password" minlength="8" bind:value={next} required /></label>
  <div><button>Change password</button></div>
</form>

<Appearance />

<TwoStep />

<section class="panel">
  <div class="row spread"><h2>Signed-in devices</h2>{#if sessions.length > 1}<button class="quiet danger" onclick={() => run(() => api('DELETE', '/api/me/sessions'))}>Sign out all others</button>{/if}</div>
  <ul class="list">
    {#each sessions as s (s.id)}
      <li>
        <div><span class="break">{s.device}</span><br /><small class="muted">{s.current ? 'This device' : `Last used ${when(s.lastSeenAt)}`}</small></div>
        {#if !s.current}<button class="quiet danger" onclick={() => run(() => api('DELETE', `/api/me/sessions/${s.id}`))}>Sign out</button>{/if}
      </li>
    {/each}
  </ul>
</section>

<section class="panel stack">
  <h2>API keys</h2>
  <p class="muted">A key lets another app use Video Plus as you. Treat it like a password.</p>
  {#if newKey}<p>Copy this key now. It will not be shown again.<br /><code class="break">{newKey}</code></p>{/if}
  {#if keys.length}
    <ul class="list">
      {#each keys as k (k.id)}<li><span>{k.name}<br /><small class="muted">Added {when(k.createdAt)}</small></span><button class="quiet danger" onclick={() => run(() => api('DELETE', `/api/me/keys/${k.id}`))}>Delete</button></li>{/each}
    </ul>
  {/if}
  <form class="row" onsubmit={addKey}><input class="grow" aria-label="Key name" placeholder="What is it for?" bind:value={keyName} required /><button>Create key</button></form>
</section>

<style>.grow { flex: 1; width: auto; min-width: 0; }</style>
