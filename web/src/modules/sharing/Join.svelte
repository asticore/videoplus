<script lang="ts">
  import { api, ApiError, message } from '../../lib/api'
  import { loadStatus } from '../../lib/app.svelte'
  import { go, type Params } from '../../lib/router.svelte'

  let { params }: { params: Params } = $props()
  const path = $derived(`/api/sharing/join/${encodeURIComponent(params.token)}`)
  let name = $state('')
  let email = $state('')
  let password = $state('')
  let error = $state('')
  let ok = $state(false)
  let busy = $state(false)

  $effect(() => { api('GET', path).then(() => (ok = true), (e) => (error = message(e))) })

  async function submit(e: Event) {
    e.preventDefault()
    busy = true
    error = ''
    try {
      await api('POST', path, { name, email, password })
      await api('POST', '/api/auth/login', { name: email, password })
      go('/', true)
      await loadStatus()
    } catch (e) {
      if (e instanceof ApiError && e.code === 'email_unverified') ok = false
      error = message(e)
    } finally { busy = false }
  }
</script>

<main>
  <form class="panel stack" onsubmit={submit}>
    <h1>Join Video Plus</h1>
    {#if error}<p class="error" role="alert">{error}</p>{/if}
    {#if ok}
      <label>Email<input type="email" bind:value={email} autocomplete="username" required /></label>
      <label>Name<input bind:value={name} autocomplete="name" maxlength="64" required /></label>
      <label>Password<input type="password" bind:value={password} autocomplete="new-password" minlength="8" required /></label>
      <button class="primary" disabled={busy}>Create account</button>
    {/if}
  </form>
</main>

<style>
  main { min-height: 100dvh; display: grid; place-items: center; padding: 20px; }
  form { width: min(400px, 100%); }
</style>
