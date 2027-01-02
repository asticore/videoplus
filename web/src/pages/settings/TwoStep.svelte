<script lang="ts">
  import { api, message } from '../../lib/api'
  import { app, loadUser } from '../../lib/app.svelte'

  type Setup = { secret: string; uri: string; qr: string }
  let password = $state('')
  let code = $state('')
  let setup = $state<Setup | null>(null)
  let recovery = $state<string[]>([])
  let error = $state('')

  async function run(fn: () => Promise<unknown>) {
    error = ''
    try { await fn() } catch (e) { error = message(e) }
  }
  function submit(e: Event) {
    e.preventDefault()
    void run(async () => {
      if (setup) {
        recovery = (await api<{ codes: string[] }>('POST', '/api/me/totp/confirm', { code, password })).codes
        setup = null
      } else if (app.user?.twoFactor) {
        await api('POST', '/api/me/totp/off', { password })
      } else {
        setup = await api<Setup>('POST', '/api/me/totp', { password })
      }
      code = ''
      if (!setup) { password = ''; await loadUser() }
    })
  }
</script>

<form class="panel stack" onsubmit={submit}>
  <h2>Two-step sign-in</h2>
  <p class="muted">Signing in also asks for a code from an authenticator app on your phone.</p>
  {#if recovery.length}
    <p>Save these recovery codes. Each works once if you lose your phone. They will not be shown again.</p>
    <pre>{recovery.join('\n')}</pre>
  {/if}
  {#if setup}
    <p>Scan this with your authenticator app, or type in the key.</p>
    <img src={setup.qr} alt="QR code for your authenticator app" width="200" height="200" />
    <p><code class="break">{setup.secret}</code></p>
    <label>Code from the app<input bind:value={code} inputmode="numeric" autocomplete="one-time-code" required /></label>
    <div class="row"><button class="primary">Turn on</button><button type="button" class="quiet" onclick={() => (setup = null)}>Cancel</button></div>
  {:else}
    <label>Your password<input type="password" autocomplete="current-password" bind:value={password} required /></label>
    {#if app.user?.twoFactor}<p class="muted">In apps made for Jellyfin, type the code straight after your password.</p>{/if}
    <div><button>{app.user?.twoFactor ? 'Turn off' : 'Set up'}</button></div>
  {/if}
  {#if error}<p class="error" role="alert">{error}</p>{/if}
</form>

<style>img { image-rendering: pixelated; background: #fff; }</style>
