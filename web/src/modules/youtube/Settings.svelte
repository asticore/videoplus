<script lang="ts">
  import { api, get, message, type Folder } from '../../lib/api'
  import FolderPicker from '../../components/FolderPicker.svelte'
  import type { Settings } from './api'

  let settings = $state<Settings | null>(null)
  let folder = $state('')
  let picking = $state(false)
  let accept = $state(false)
  let busy = $state(false)
  let error = $state('')

  async function run(fn: () => Promise<Settings>) {
    error = ''
    busy = true
    try {
      settings = await fn()
      folder = settings.folder
      accept = settings.enabled
    } catch (e) { error = message(e) }
    busy = false
  }
  const load = () => run(() => get<Settings>('/api/youtube/settings'))
  const save = (enabled: boolean) => run(() => api<Settings>('PUT', '/api/youtube/settings', { enabled, folder, accept }))
  void load()

  function choose(f: Folder) {
    folder = f.path
    picking = false
  }
</script>

{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if settings}
  <section class="panel stack">
    <p>Downloads are <strong>{settings.enabled ? 'on' : 'off'}</strong>.</p>
    <p class="muted">The terms of YouTube and most other sites do not allow downloading unless the site offers it for that video, and many videos are protected by copyright. Download only what you have the right to keep. You are responsible for how you use this.</p>
    <p class="muted">Turning this on downloads two tools from GitHub, yt-dlp and Deno, and keeps them up to date.</p>
    <p class="break">Folder: {folder || 'not chosen'}</p>
    {#if picking}
      <FolderPicker {choose} cancel={() => (picking = false)} />
    {:else}
      <button onclick={() => (picking = true)}>Choose folder</button>
    {/if}
    <label class="check"><input type="checkbox" bind:checked={accept} /> I have read the notice and accept it</label>
    <div class="row">
      <button class="primary" disabled={busy || !accept || !folder} onclick={() => save(true)}>{settings.enabled ? 'Save' : 'Turn downloads on'}</button>
      {#if settings.enabled}<button disabled={busy} onclick={() => save(false)}>Turn downloads off</button>{/if}
    </div>
  </section>
  {#if settings.enabled}
    <section class="panel stack">
      <h2>Tools</h2>
      <p>yt-dlp {settings.ytdlp || 'is being installed'}</p>
      <p>Deno {settings.deno || 'is being installed'}</p>
      {#if settings.problem}<p class="error break">{settings.problem}</p>{/if}
      <button disabled={busy} onclick={load}>Refresh</button>
    </section>
  {/if}
{/if}
