<script lang="ts">
  import { api, ApiError, message } from '../lib/api'
  import { app, loadUser } from '../lib/app.svelte'
  import { comeBack, upload } from '../lib/restart'
  import Features from './settings/Features.svelte'
  import FirstPlay from '../components/FirstPlay.svelte'
  import LibraryForm from '../components/LibraryForm.svelte'

  let { done }: { done: () => void } = $props()
  let name = $state('')
  let email = $state('')
  let password = $state('')
  let setupCode = $state('')
  let askCode = $state(false)
  let error = $state('')
  let busy = $state(false)

  let step = $state<'features' | 'library' | 'play'>('features')
  let joining = $state(false)
  let link = $state('')
  let restoring = $state(false)
  let file = $state<FileList>()

  async function restore(e: Event) {
    e.preventDefault()
    if (!file?.[0]) return
    busy = true
    error = ''
    try {
      await upload('/api/setup/restore', file[0], setupCode)
      await comeBack()
      return
    } catch (e) {
      error = message(e)
      if (e instanceof ApiError && e.status === 403) askCode = true
    }
    busy = false
  }

  async function join(e: Event) {
    e.preventDefault()
    busy = true
    error = ''
    try {
      const { key } = await api<{ key: string }>('POST', '/api/setup/join', { link, setupCode })
      // The program restarts as a joined computer, with its own page here.
      for (let i = 0; i < 40; i++) {
        await new Promise((r) => setTimeout(r, 500))
        const status = await fetch('/api/status').then((r) => r.json()).catch(() => null)
        if (status?.joined) {
          window.location.hash = key
          window.location.reload()
          return
        }
      }
      error = 'Video Plus did not come back. Reload this page to see what happened.'
    } catch (e) {
      error = message(e)
      if (e instanceof ApiError && e.status === 403) askCode = true
    }
    busy = false
  }

  async function create(e: Event) {
    e.preventDefault()
    busy = true
    error = ''
    try {
      await api('POST', '/api/setup', { name, email, password, setupCode })
      await loadUser()
    } catch (e) {
      error = message(e)
      if (e instanceof ApiError && e.status === 403) askCode = true
    } finally { busy = false }
  }
</script>

<main>
  <div class="panel stack">
    {#if !app.user && joining}
      <form class="stack" onsubmit={join}>
        <h1>Add this computer to someone's server</h1>
        <p class="muted">It can share folders with that server, or convert files for it. Ask the server's owner for a join link: they find it under Settings, Computers.</p>
        <label>Join link<input bind:value={link} autocomplete="off" required placeholder="https://media.example.com/join/…" /></label>
        {#if askCode}<label>Setup code<input bind:value={setupCode} autocomplete="off" required /></label>{/if}
        {#if error}<p class="error" role="alert">{error}</p>{/if}
        <button class="primary" disabled={busy}>{busy ? 'Connecting…' : 'Continue'}</button>
        <button type="button" class="quiet" disabled={busy} onclick={() => { joining = false; error = '' }}>Set up my own server instead</button>
      </form>
    {:else if !app.user && restoring}
      <form class="stack" onsubmit={restore}>
        <h1>Restore a backup</h1>
        <p class="muted">Choose a backup that you downloaded from Video Plus. Accounts, libraries and settings come back as they were. Your media has to be in the same folders, or you can change the folders afterwards.</p>
        <label>Backup file<input type="file" accept=".zip" bind:files={file} required /></label>
        {#if askCode}<label>Setup code<input bind:value={setupCode} autocomplete="off" required /></label>{/if}
        {#if error}<p class="error" role="alert">{error}</p>{/if}
        <button class="primary" disabled={busy}>{busy ? 'Restoring…' : 'Restore'}</button>
        <button type="button" class="quiet" disabled={busy} onclick={() => { restoring = false; error = '' }}>Start fresh instead</button>
      </form>
    {:else if !app.user}
      <form class="stack" onsubmit={create}>
        <p class="muted">Step 1 of 4</p>
        <h1>Create your account</h1>
        <p class="muted">You will be the admin. You can add family and friends later.</p>
        <label>Email<input type="email" bind:value={email} autocomplete="username" required /><small class="muted">You sign in with this</small></label>
        <label>Name<input bind:value={name} autocomplete="name" required maxlength="64" /></label>
        <label>Password<input type="password" bind:value={password} autocomplete="new-password" required minlength="8" /><small class="muted">At least 8 characters</small></label>
        {#if askCode}<label>Setup code<input bind:value={setupCode} autocomplete="off" required /></label>{/if}
        {#if error}<p class="error" role="alert">{error}</p>{/if}
        <button class="primary" disabled={busy}>Create account</button>
        <button type="button" class="quiet" onclick={() => { joining = true; error = '' }}>Add this computer to someone's server</button>
        <button type="button" class="quiet" onclick={() => { restoring = true; error = '' }}>Restore a backup</button>
      </form>
    {:else if step === 'features'}
      <p class="muted">Step 2 of 4</p>
      <h1>What will you use it for?</h1>
      <Features />
      <p class="muted">You can change this later in Settings.</p>
      <button class="primary" onclick={() => (step = 'library')}>Continue</button>
    {:else if step === 'library'}
      <p class="muted">Step 3 of 4</p>
      <h1>Add your first library</h1>
      <p class="muted">Pick a folder with your media. Your files are not moved or changed.</p>
      <LibraryForm saved={() => (step = 'play')} />
      <button class="quiet" onclick={done}>Skip for now</button>
    {:else}
      <p class="muted">Step 4 of 4</p>
      <FirstPlay {done} />
    {/if}
  </div>
</main>

<style>
  main { min-height: 100dvh; display: grid; place-items: center; padding: 20px; }
  .panel { width: min(560px, 100%); }
</style>
