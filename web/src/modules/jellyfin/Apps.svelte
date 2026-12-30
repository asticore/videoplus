<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { app } from '../../lib/app.svelte'

  type Device = { app: string; device: string }
  const releases = 'https://github.com/asticore/videoplus/releases/latest'
  const address = window.location.origin
  const local = ['localhost', '127.0.0.1', '[::1]'].includes(window.location.hostname)

  let code = $state('')
  let waiting = $state<Device | null>(null)
  let note = $state('')
  let error = $state('')
  let busy = $state(false)
  const digits = $derived(code.replace(/\s/g, ''))
  const name = (d: Device) => (d.app && d.device ? `${d.app} on ${d.device}` : d.app || d.device || 'An app')

  async function run(fn: () => Promise<void>) {
    error = note = ''
    busy = true
    try { await fn() } catch (e) { error = message(e); waiting = null } finally { busy = false }
  }
  const find = (e: Event) => {
    e.preventDefault()
    void run(async () => { waiting = await get<Device>(`/api/jellyfin/codes/${encodeURIComponent(digits)}`) })
  }
  const allow = () => run(async () => {
    const d = await api<Device>('POST', '/api/jellyfin/codes', { code: digits })
    note = `${name(d)} is signed in. You can sign it out under API keys in your account.`
    waiting = null
    code = ''
  })
</script>

<div class="stack page">
  <h1>Watch on your phone or TV</h1>
  <p class="muted">The Video Plus app is the one to use on your phone or TV. Install it, then connect it to this server.</p>

  <section class="panel stack">
    <h2>1. Install the Video Plus app</h2>
    <ul class="list">
      <li><span>Android phone, tablet or Android TV</span><a href={releases} target="_blank" rel="noopener">Get the Video Plus app</a></li>
      <li><span>iPhone or iPad</span><strong>Open this server's address in Safari, tap Share, then Add to Home Screen</strong></li>
    </ul>
    <p class="muted">Apps made for Jellyfin can also connect to this server, if you prefer one. Enter the same address, then use Quick Connect in step 3.</p>
  </section>

  <section class="panel stack">
    <h2>2. Enter this address in the app</h2>
    {#if local}
      <p>Open this page from another device first, using this computer's address on your network. The address you see there is the one to enter.</p>
    {:else}
      <p><code class="address break">{address}</code></p>
    {/if}
    <p class="muted">On your home network, some apps find the server by themselves.</p>
  </section>

  <section class="panel stack">
    <h2>3. Sign in</h2>
    <p>Use your Video Plus name and password. If typing is hard on a TV, choose Quick Connect in the app and enter its code here.</p>
    {#if waiting}
      <p><strong class="break">{name(waiting)}</strong> wants to sign in as {app.user?.name}. Only allow it if you started this.</p>
      <div class="row"><button class="primary" onclick={allow} disabled={busy}>Allow</button><button onclick={() => (waiting = null)} disabled={busy}>Cancel</button></div>
    {:else}
      <form class="row" onsubmit={find}>
        <input aria-label="Quick Connect code" placeholder="6-digit code" inputmode="numeric" autocomplete="one-time-code" bind:value={code} required />
        <button disabled={busy || digits.length !== 6}>Continue</button>
      </form>
    {/if}
    {#if note}<p role="status">{note}</p>{/if}
    {#if error}<p class="error" role="alert">{error}</p>{/if}
  </section>
</div>

<style>
  .page { max-width: 720px; }
  .list li { flex-wrap: wrap; }
  .address { font-size: 1.15rem; }
  form input { width: 180px; }
</style>
