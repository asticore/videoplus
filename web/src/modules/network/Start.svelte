<script lang="ts">
  import { api, message } from '../../lib/api'
  import { loadStatus } from '../../lib/app.svelte'
  import { go, type Params } from '../../lib/router.svelte'
  import { readPass } from './pass'

  let { params }: { params: Params } = $props()
  const given = () => params.code ?? ''
  let code = $state(given())
  let file = $state<HTMLInputElement>()
  let name = $state('')
  let email = $state('')
  let password = $state('')
  let error = $state('')
  let busy = $state(false)

  async function run(fn: () => Promise<unknown>) {
    busy = true
    error = ''
    try { await fn(); go('/', true); await loadStatus() } catch (e) { error = message(e) } finally { busy = false }
  }
  const restore = (e: Event) => {
    e.preventDefault()
    void run(() => api('POST', '/api/network/restore/redeem', { code, device: '' }))
  }
  const start = (e: Event) => {
    e.preventDefault()
    void run(async () => {
      const pass = await readPass(file!, 'access')
      await api('POST', '/api/network/start', { code: pass.code, name, email, password, device: '' })
    })
  }
</script>

<main>
  <div class="stack box">
    {#if error}<p class="error" role="alert">{error}</p>{/if}
    <form class="panel stack" onsubmit={restore}>
      <h1>Use a restore code</h1>
      <p class="muted">Get it from Your servers on a device that is signed in.</p>
      <label>Code<input bind:value={code} autocapitalize="characters" autocomplete="off" required /></label>
      <button class="primary" disabled={busy}>Sign in</button>
    </form>
    <form class="panel stack" onsubmit={start}>
      <h2>I have an access file</h2>
      <label>Access file<input type="file" accept=".videoplus,application/json" bind:this={file} required /></label>
      <label>Your email<input type="email" bind:value={email} autocomplete="username" required /></label>
      <label>Choose a name<input bind:value={name} autocomplete="name" maxlength="64" required /></label>
      <label>Choose a password<input type="password" bind:value={password} autocomplete="new-password" minlength="12" required /></label>
      <button class="primary" disabled={busy}>Create account</button>
    </form>
    <p><a href="/">Back to sign in</a></p>
  </div>
</main>

<style>
  main { min-height: 100dvh; display: grid; place-items: center; padding: 20px; }
  .box { width: min(400px, 100%); }
</style>
