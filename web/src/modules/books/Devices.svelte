<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import type { Devices } from './api'

  let devices = $state<Devices | null>(null)
  let email = $state('')
  let password = $state('')
  let note = $state('')
  let error = $state('')
  const server = `${window.location.origin}/api/books/koreader`
  const catalog = `${window.location.origin}/api/books/opds`

  async function run(fn: () => Promise<Devices>, done = '') {
    error = note = ''
    try {
      devices = await fn()
      email = devices.email
      if (devices.password) password = devices.password
      note = done
    } catch (e) { error = message(e) }
  }
  void run(() => get<Devices>('/api/books/devices'))

  const save = (e: SubmitEvent) => {
    e.preventDefault()
    void run(() => api<Devices>('PUT', '/api/books/devices', { email }), 'Saved.')
  }
</script>

<div class="stack narrow">
  <h1>E-readers</h1>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if devices}
    <form class="panel stack" onsubmit={save}>
      <h2>Send books by email</h2>
      <label>Your e-reader's email address<input type="email" bind:value={email} placeholder="name@kindle.com" /></label>
      {#if devices.from}<p class="muted">Allow mail from {devices.from} on your e-reader's account.</p>
      {:else}<p class="muted">An admin still needs to set up a mail server in Settings.</p>{/if}
      <div class="row"><button class="primary">Save</button>{#if note}<span role="status">{note}</span>{/if}</div>
    </form>
    <section class="panel stack">
      <h2>Progress sync</h2>
      <p>Keep your place in step between an e-reader app and Video Plus. In an app that has a custom progress sync server setting, enter this address, then choose Login.</p>
      <p class="break"><code>{server}</code></p>
      <p class="muted">The user name is your Video Plus name. For EPUB books the chapter carries over, not the exact line.</p>
      <h2>Reading apps (OPDS)</h2>
      <p>Browse and download your books in the Video Plus app. Apps made for OPDS can also connect, if you prefer one. Add a catalog with this address, your Video Plus name and the password below.</p>
      <p class="break"><code>{catalog}</code></p>
      {#if password}<p>Password: <code>{password}</code><br /><span class="muted">It is shown only now.</span></p>{/if}
      <div class="row"><button onclick={() => run(() => api<Devices>('POST', '/api/books/devices/koreader'))}>{devices.koreader ? 'Make a new password' : 'Make a password'}</button></div>
    </section>
  {/if}
</div>

<style>
  .narrow { max-width: 640px; }
</style>
