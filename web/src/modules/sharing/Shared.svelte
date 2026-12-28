<script lang="ts">
  import { api, ApiError, message } from '../../lib/api'
  import type { Params } from '../../lib/router.svelte'

  let { params }: { params: Params } = $props()
  type Shared = { title: string; overview: string; files: { name: string; url: string }[] }
  let shared = $state<Shared | null>(null)
  let password = $state('')
  let locked = $state(false)
  let error = $state('')

  async function open() {
    error = ''
    try {
      shared = await api<Shared>('POST', `/api/sharing/open/${encodeURIComponent(params.token)}`, { password })
    } catch (e) {
      if (e instanceof ApiError && e.code === 'password_required') {
        locked = true
        if (password) error = message(e)
      } else error = message(e)
    }
  }
  void open()
</script>

<main class="stack">
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if shared}
    <h1>{shared.title}</h1>
    {#if shared.files[0]}
      <!-- svelte-ignore a11y_media_has_caption -->
      <video src={shared.files[0].url} controls playsinline></video>
    {:else}<p class="muted">The file is not available right now.</p>{/if}
    <p>{shared.overview}</p>
    {#each shared.files as f (f.url)}<p><a class="button" href={f.url} download={f.name}>Save {f.name}</a></p>{/each}
    <p class="muted">If it does not play here, save it and open it in a video app.</p>
  {:else if locked}
    <form class="panel stack" onsubmit={(e) => { e.preventDefault(); void open() }}>
      <h1>This link has a password</h1>
      <label>Password<input type="password" bind:value={password} required /></label>
      <button class="primary">Open</button>
    </form>
  {/if}
</main>

<style>
  main { max-width: 900px; margin: 0 auto; padding: 24px 16px; }
  video { width: 100%; max-height: 70dvh; background: #000; }
</style>
