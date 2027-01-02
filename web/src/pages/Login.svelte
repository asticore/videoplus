<script lang="ts">
  import { api, ApiError, message } from '../lib/api'
  import { loadUser } from '../lib/app.svelte'
  import Options from '../modules/signin/Options.svelte'

  let name = $state('')
  let password = $state('')
  let code = $state('')
  let needCode = $state(false)
  let error = $state('')
  let busy = $state(false)

  async function submit(e: Event) {
    e.preventDefault()
    busy = true
    error = ''
    try {
      await api('POST', '/api/auth/login', { name, password, code })
      await loadUser()
    } catch (e) {
      if (e instanceof ApiError && e.code === 'code_required') needCode = true
      else error = message(e)
    } finally { busy = false }
  }
</script>

<main>
  <form class="panel stack" onsubmit={submit}>
    <h1>Sign in to Video Plus</h1>
    <label>Email<input bind:value={name} autocomplete="username" required /><small class="muted">An account without an email yet can use its name</small></label>
    <label>Password<input type="password" bind:value={password} autocomplete="current-password" required /></label>
    {#if needCode}<label>Code from your authenticator app, or a recovery code<input bind:value={code} autocomplete="one-time-code" required /></label>{/if}
    {#if error}<p class="error" role="alert">{error}</p>{/if}
    <button class="primary" disabled={busy}>Sign in</button>
    <Options />
    <a href="/start">I have an access file or a restore code</a>
  </form>
</main>

<style>
  main { min-height: 100dvh; display: grid; place-items: center; padding: 20px; }
  form { width: min(400px, 100%); }
</style>
