<script lang="ts">
  import { api, get, message } from '../../lib/api'

  type Settings = { igdb: boolean; clientId: string; thumbnails: boolean }

  let settings = $state<Settings | null>(null)
  let clientId = $state('')
  let secret = $state('')
  let thumbnails = $state(true)
  let busy = $state(false)
  let note = $state('')
  let error = $state('')

  async function run(fn: () => Promise<Settings>, done = '') {
    error = note = ''
    busy = true
    try {
      settings = await fn()
      clientId = settings.clientId
      thumbnails = settings.thumbnails
      secret = ''
      note = done
    } catch (e) { error = message(e) }
    busy = false
  }
  void run(() => get<Settings>('/api/games/settings'))

  function save(e: SubmitEvent) {
    e.preventDefault()
    const body: Record<string, unknown> = { clientId, thumbnails }
    if (secret) body.clientSecret = secret
    void run(() => api<Settings>('PUT', '/api/games/settings', body), 'Saved. Games are being looked up.')
  }
</script>

{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if note}<p role="status">{note}</p>{/if}
{#if settings}
  <form class="panel stack" onsubmit={save}>
    <h2>Artwork and details</h2>
    <p class="muted">IGDB needs your own free Twitch application. Make one at <a href="https://dev.twitch.tv/console/apps" target="_blank" rel="noreferrer">dev.twitch.tv</a>. Leave the client ID empty to stop using IGDB.</p>
    <label>Twitch client ID<input autocomplete="off" bind:value={clientId} /></label>
    <label>Client secret<input type="password" autocomplete="off" bind:value={secret} placeholder={settings.igdb ? 'Saved. Type to replace' : ''} /></label>
    <label class="row"><input type="checkbox" bind:checked={thumbnails} /> Get box art from the libretro thumbnail server, which is sent your game file names</label>
    <div><button class="primary" disabled={busy}>Save</button></div>
  </form>
  <section class="panel stack muted">
    <h2>Credits</h2>
    <p>Details from <a href="https://www.igdb.com" target="_blank" rel="noreferrer">IGDB.com</a>. Box art from <a href="https://thumbnails.libretro.com" target="_blank" rel="noreferrer">libretro thumbnails</a>. Games play with <a href="https://emulatorjs.org" target="_blank" rel="noreferrer">EmulatorJS</a> (GPL-3.0), downloaded on first use with its cores, some of which allow only non-commercial use.</p>
    <p>Put BIOS files in <code>bios/&lt;platform&gt;/</code> inside a games library folder, such as <code>bios/psx/</code>.</p>
  </section>
{/if}

<style>
  a { text-decoration: underline; text-underline-offset: 3px; }
  input[type='checkbox'] { width: auto; }
</style>
