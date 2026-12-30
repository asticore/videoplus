<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import type { Apps } from './api'

  let apps = $state<Apps | null>(null)
  let password = $state('')
  let error = $state('')
  const server = `${window.location.origin}/api/music`

  async function run(fn: () => Promise<unknown>) {
    error = ''
    try {
      await fn()
      apps = await get<Apps>('/api/music/apps')
    } catch (e) { error = message(e) }
  }
  void run(async () => {})

  const make = () => run(async () => { password = (await api<Apps>('POST', '/api/music/apps')).password })
  const remove = () => run(async () => { await api('DELETE', '/api/music/apps'); password = '' })
</script>

<div class="stack narrow">
  <h1>Music apps</h1>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if apps}
    <section class="panel stack">
      <p>The Video Plus app plays your music too. Apps made for Subsonic can also connect, if you prefer one. Enter this server address, your Video Plus name and the password made here.</p>
      <p class="break"><code>{server}</code></p>
      {#if password}<p>Password: <code>{password}</code><br /><span class="muted">It is shown only now.</span></p>{/if}
      <div class="row">
        <button class="primary" onclick={make}>{apps.set ? 'Make a new password' : 'Make a password'}</button>
        {#if apps.set}<button onclick={remove}>Sign out all music apps</button>{/if}
      </div>
    </section>
  {/if}
</div>

<style>
  .narrow { max-width: 640px; }
</style>
