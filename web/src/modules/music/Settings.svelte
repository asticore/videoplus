<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { kindName, kinds, type Settings } from './api'

  let settings = $state<Settings | null>(null)
  let error = $state('')
  let saved = $state(false)
  get<Settings>('/api/music/settings').then((s) => (settings = s), (e) => (error = message(e)))

  async function save(e: Event) {
    e.preventDefault()
    error = ''
    saved = false
    try { settings = await api<Settings>('PUT', '/api/music/settings', settings); saved = true } catch (e) { error = message(e) }
  }
</script>

{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if settings}
  <form class="panel stack" onsubmit={save} oninput={() => (saved = false)}>
    <label class="check"><input type="checkbox" bind:checked={settings.online} /> Look up albums on MusicBrainz and covers in the Cover Art Archive</label>
    <label class="check"><input type="checkbox" bind:checked={settings.lyrics} /> Look up lyrics on LRCLIB when the files have none</label>
    <p class="muted">These free services get the names of artists, albums and songs, and nothing about you.</p>
    <h2>Artists you follow</h2>
    <p class="muted">Which of their records to list and look for. Changes show up when an artist is refreshed, at the latest within a week.</p>
    <div class="types">
      {#each kinds as k (k)}<label class="check"><input type="checkbox" value={k} bind:group={settings.types} /> {kindName(k)}</label>{/each}
    </div>
    <div class="row"><button class="primary">Save</button>{#if saved}<span role="status">Saved</span>{/if}</div>
  </form>
{/if}

<style>
  .types { display: grid; grid-template-columns: repeat(auto-fill, minmax(150px, 1fr)); }
</style>
