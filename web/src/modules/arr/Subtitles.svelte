<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { split, words, type SubtitleSettings } from './types'

  let s = $state<SubtitleSettings | null>(null)
  let error = $state('')
  let said = $state('')
  let busy = $state(false)
  let tested = $state<{ ok: boolean; message: string } | null>(null)

  const hearing: [string, string][] = [['any', 'Any of them'], ['prefer', 'Prefer the ones with sounds written out'], ['avoid', 'Avoid the ones with sounds written out']]

  const load = () => get<SubtitleSettings>('/api/arr/subtitles/settings').then((a) => (s = a))
  load().catch((e) => (error = message(e)))

  async function save(e: SubmitEvent) {
    e.preventDefault()
    busy = true
    error = said = ''
    try {
      await api('PUT', '/api/arr/subtitles/settings', s)
      await load()
      said = 'Saved.'
    } catch (err) {
      error = message(err)
    }
    busy = false
  }

  // Test checks the saved account, so save first.
  async function test() {
    busy = true
    error = ''
    tested = null
    try {
      tested = await api<{ ok: boolean; message: string }>('POST', '/api/arr/subtitles/test')
    } catch (err) {
      error = message(err)
    }
    busy = false
  }
</script>

{#if s}
  <form class="stack" onsubmit={save} oninput={() => { said = ''; tested = null }}>
    <section class="panel stack">
      <h2>Subtitles</h2>
      <p class="muted">Video Plus can find subtitles for your files on OpenSubtitles.com. That needs a free account and a free API key from the site.</p>
      <label class="check"><input type="checkbox" bind:checked={s.enabled} />Look for subtitles for new files</label>
      <div class="pair">
        <label>User name, on OpenSubtitles.com<input autocomplete="off" bind:value={s.username} /></label>
        <label>Password<input type="password" autocomplete="off" bind:value={s.password} /></label>
        <label>API key<input type="password" autocomplete="off" bind:value={s.apiKey} /></label>
      </div>
      <p class="muted">Secrets you already saved stay as they are when you leave them alone.</p>
    </section>

    <section class="panel stack">
      <h2>What to look for</h2>
      <label>Languages, separated by commas<input value={words(s.languages)} onchange={(e) => (s!.languages = split(e.currentTarget.value))} placeholder="en, de" /></label>
      <label class="check"><input type="checkbox" bind:checked={s.skipAudio} />Skip videos that are spoken in the language</label>
      <label class="check"><input type="checkbox" bind:checked={s.inside} />Subtitles that are inside the video count</label>
      <div class="pair">
        <label>Subtitles with sounds written out
          <select bind:value={s.hearing}>{#each hearing as [id, label] (id)}<option value={id}>{label}</option>{/each}</select>
        </label>
        <label>Lowest match score, 0 to 100<input type="number" min="0" max="100" bind:value={s.minScore} /></label>
        <label>Keep looking for a better match for so many days, 0 never<input type="number" min="0" bind:value={s.upgradeDays} /></label>
      </div>
      <label class="check"><input type="checkbox" bind:checked={s.sync} />Fit the times to the sound</label>
    </section>

    {#if tested}<p class={tested.ok ? 'muted' : 'error'} role="status">{tested.message || (tested.ok ? 'It works.' : 'It does not work.')}</p>{/if}
    {#if error}<p class="error" role="alert">{error}</p>{/if}
    <div class="row">
      <button class="primary" disabled={busy}>Save</button>
      <button type="button" disabled={busy} onclick={test}>{busy ? 'One moment...' : 'Test'}</button>
      {#if said}<span role="status">{said}</span>{/if}
    </div>
    <p class="muted">Test checks the account you saved, so save your changes first.</p>
  </form>
{:else if error}<p class="error" role="alert">{error}</p>{/if}

<style>
  .pair { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 240px), 1fr)); gap: 16px; align-items: end; }
</style>
