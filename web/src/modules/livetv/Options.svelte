<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import FolderPicker from '../../components/FolderPicker.svelte'
  import type { Settings } from './api'

  let set = $state<Settings | null>(null)
  let picking = $state(false)
  let error = $state('')
  let saved = $state(false)
  void get<Settings>('/api/livetv/settings').then((s) => (set = s), (e) => (error = message(e)))

  async function save(e: SubmitEvent) {
    e.preventDefault()
    error = ''
    saved = false
    try { set = await api<Settings>('PUT', '/api/livetv/settings', set); saved = true } catch (e) { error = message(e) }
  }
</script>

{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if set}
  <form class="stack" onsubmit={save} oninput={() => (saved = false)}>
    <section class="panel stack">
      <h2>Recording</h2>
      <p class="break">Folder: {set.folder || 'not chosen'}</p>
      {#if picking}<FolderPicker choose={(f) => { set!.folder = f.path; picking = saved = false }} cancel={() => (picking = false)} />
      {:else}<div><button type="button" onclick={() => (picking = true)}>Choose folder</button></div>{/if}
      <p class="muted">Recordings appear as a library called TV recordings. Changing the folder makes a new library and leaves the old one as it is.</p>
      <div class="two">
        <label>Start early, in minutes<input type="number" min="0" max="60" bind:value={set.padBefore} /></label>
        <label>Stop late, in minutes<input type="number" min="0" max="180" bind:value={set.padAfter} /></label>
      </div>
      <label class="check"><input type="checkbox" bind:checked={set.markAds} /> Look for adverts and mark them as chapters</label>
      <p class="muted">Nothing is cut out. It looks for short black and silent moments, so it can miss adverts or mark the wrong part.</p>
    </section>
    <section class="panel stack">
      <h2>Watching</h2>
      <label>Rewind live TV up to, in minutes<input type="number" min="1" max="240" bind:value={set.rewindMinutes} /></label>
      <p class="muted">Kept on disk while someone watches. An hour of HD is about 3 to 4 GB.</p>
      <label class="check"><input type="checkbox" bind:checked={set.autoUpdate} /> Keep channel lists and TV guides up to date by themselves</label>
      <p class="muted">Downloads them again twice a day. While a recording rule exists, this happens anyway, so the rule has a guide to follow.</p>
      <label class="check"><input type="checkbox" bind:checked={set.nightlyCheck} /> Look for channels that do not work every night at 4:00</label>
    </section>
    <div class="row"><button class="primary">Save</button>{#if saved}<span role="status">Saved.</span>{/if}</div>
  </form>
{/if}

<style>.two { display: grid; grid-template-columns: repeat(auto-fit, minmax(180px, 1fr)); gap: 12px; }</style>
