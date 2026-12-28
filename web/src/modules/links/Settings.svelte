<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import type { Saved, Settings } from './api'

  let settings = $state<Saved | null>(null)
  let error = $state('')
  let done = $state('')
  let busy = $state(false)

  get<Saved>('/api/links/settings').then((s) => (settings = s), (e) => (error = message(e)))

  async function run(said: string, fn: () => Promise<unknown>) {
    error = done = ''
    busy = true
    try {
      await fn()
      done = said
    } catch (e) { error = message(e) }
    busy = false
  }
  function save(e: SubmitEvent) {
    e.preventDefault()
    const { traktId, traktSecret, lastfmKey, lastfmSecret, discord, servers } = settings!
    const body: Settings = { traktId, traktSecret, lastfmKey, lastfmSecret, discord, servers }
    run('Saved.', async () => (settings = await api<Saved>('PUT', '/api/links/settings', body)))
  }
  const rescan = () => run('Asked.', () => api('POST', '/api/links/refresh'))
  const kept = (has: boolean) => (has ? 'Saved. Leave empty to keep it.' : '')
</script>

{#if settings}
  <form class="stack" onsubmit={save}>
    <section class="panel stack">
      <h2>Trakt</h2>
      <p class="muted">Make an app at trakt.tv/oauth/applications with the redirect address urn:ietf:wg:oauth:2.0:oob, then copy its two values here. Each person then connects their own account under Links.</p>
      <label>Client ID<input bind:value={settings.traktId} autocomplete="off" /></label>
      <label>Client secret<input type="password" bind:value={settings.traktSecret} placeholder={kept(settings.hasTraktSecret)} autocomplete="off" /></label>
    </section>
    <section class="panel stack">
      <h2>Last.fm</h2>
      <p class="muted">Make an API account at last.fm/api/account/create and copy its two values here.</p>
      <label>API key<input bind:value={settings.lastfmKey} autocomplete="off" /></label>
      <label>Shared secret<input type="password" bind:value={settings.lastfmSecret} placeholder={kept(settings.hasLastfmSecret)} autocomplete="off" /></label>
    </section>
    <section class="panel stack">
      <h2>Discord</h2>
      <p class="muted">New movies, shows and albums are posted to a channel. In Discord, open the channel's settings, then Integrations, then Webhooks. Enter a single dash to stop posting.</p>
      <label>Webhook address<input bind:value={settings.discord} placeholder={kept(settings.hasDiscord)} autocomplete="off" /></label>
    </section>
    <section class="panel stack">
      <h2>Plex, Jellyfin and Emby</h2>
      <p class="muted">These servers are asked to rescan after a library here changes.</p>
      {#each settings.servers as server, i (i)}
        <div class="row">
          <label>Kind
            <select bind:value={server.kind}>
              <option value="plex">Plex</option>
              <option value="jellyfin">Jellyfin</option>
              <option value="emby">Emby</option>
            </select>
          </label>
          <label class="grow">Address<input type="url" bind:value={server.url} required /></label>
          <label class="grow">Token or API key<input type="password" bind:value={server.token} placeholder="Leave empty to keep it" autocomplete="off" /></label>
          <button type="button" class="quiet" aria-label="Remove server {server.url}" onclick={() => settings?.servers.splice(i, 1)}>Remove</button>
        </div>
      {/each}
      <div class="row">
        <button type="button" onclick={() => settings?.servers.push({ kind: 'plex', url: '', token: '' })}>Add a server</button>
        {#if settings.servers.length}<button type="button" disabled={busy} onclick={rescan}>Rescan now</button>{/if}
      </div>
      <p class="muted">Rescan uses the servers as last saved.</p>
    </section>
    <div class="row">
      <button type="submit" class="primary" disabled={busy}>Save</button>
      <span role="status">{done}</span>
    </div>
  </form>
{/if}
{#if error}<p class="error" role="alert">{error}</p>{/if}

<style>
  .grow { flex: 1; min-width: 200px; }
</style>
