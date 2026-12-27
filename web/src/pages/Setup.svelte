<script lang="ts">
  import { api, ApiError, message } from '../lib/api'
  import { app, loadUser } from '../lib/app.svelte'
  import LibraryForm from '../components/LibraryForm.svelte'

  let { done }: { done: () => void } = $props()
  let name = $state('')
  let password = $state('')
  let setupCode = $state('')
  let askCode = $state(false)
  let error = $state('')
  let busy = $state(false)

  async function create(e: Event) {
    e.preventDefault()
    busy = true
    error = ''
    try {
      await api('POST', '/api/setup', { name, password, setupCode })
      await loadUser()
    } catch (e) {
      error = message(e)
      if (e instanceof ApiError && e.status === 403) askCode = true
    } finally { busy = false }
  }
</script>

<main>
  <div class="panel stack">
    {#if !app.user}
      <form class="stack" onsubmit={create}>
        <p class="muted">Step 1 of 2</p>
        <h1>Create your account</h1>
        <p class="muted">You will be the admin. You can add family and friends later.</p>
        <label>Name<input bind:value={name} autocomplete="username" required maxlength="64" /></label>
        <label>Password<input type="password" bind:value={password} autocomplete="new-password" required minlength="8" /><small class="muted">At least 8 characters</small></label>
        {#if askCode}<label>Setup code<input bind:value={setupCode} autocomplete="off" required /></label>{/if}
        {#if error}<p class="error" role="alert">{error}</p>{/if}
        <button class="primary" disabled={busy}>Create account</button>
      </form>
    {:else}
      <p class="muted">Step 2 of 2</p>
      <h1>Add your first library</h1>
      <p class="muted">Pick a folder that holds movies or shows. Your files are never moved or changed.</p>
      <LibraryForm saved={done} />
      <button class="quiet" onclick={done}>Skip for now</button>
    {/if}
  </div>
</main>

<style>
  main { min-height: 100dvh; display: grid; place-items: center; padding: 20px; }
  .panel { width: min(560px, 100%); }
</style>
