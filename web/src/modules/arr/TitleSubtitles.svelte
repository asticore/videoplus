<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { onUpdate } from '../../lib/app.svelte'
  import { type FileSubtitles, type FoundSubtitle, type HadSubtitle } from './types'

  let { titleId }: { titleId: number } = $props()

  const langOK = /^[a-z]{2,3}(-[a-z0-9]{2,3})?$/
  let files = $state<FileSubtitles[]>([])
  let lang = $state<Record<number, string>>({})
  let found = $state<Record<number, FoundSubtitle[]>>({})
  let shifts = $state<Record<number, number>>({})
  let error = $state('')
  let said = $state('')
  let busy = $state(false)

  async function load() {
    try {
      files = await get<FileSubtitles[]>(`/api/arr/titles/${titleId}/subtitles`)
    } catch (e) { error = message(e) }
  }
  $effect(() => { void titleId; void load() })
  $effect(() => onUpdate((u) => { if (u.type === 'arr.titles') void load() }))

  async function run(fn: () => Promise<unknown>, text = '') {
    error = ''
    said = ''
    busy = true
    try {
      await fn()
      said = text
      await load()
    } catch (e) { error = message(e) }
    busy = false
  }

  const lookNow = () => run(() => api('POST', `/api/arr/titles/${titleId}/subtitles`), 'Looking for missing subtitles now. It runs in the background, so check back in a few minutes.')

  async function search(f: FileSubtitles, language: string) {
    const l = language.trim().toLowerCase()
    if (!langOK.test(l)) {
      error = 'Use a language code, such as en, de or pt-br.'
      return
    }
    error = ''
    said = ''
    busy = true
    try {
      found[f.fileId] = await get<FoundSubtitle[]>(`/api/arr/files/${f.fileId}/subtitles?language=${encodeURIComponent(l)}`)
      if (!found[f.fileId].length) said = `Nothing found in ${l}.`
    } catch (e) { error = message(e) }
    busy = false
  }

  async function download(f: FileSubtitles, x: FoundSubtitle) {
    delete found[f.fileId]
    await run(() => api('POST', `/api/arr/files/${f.fileId}/subtitles`, { ref: x.ref, language: x.language, name: x.name, score: x.score }), `Downloaded ${x.language} subtitles.`)
  }

  const move = (h: HadSubtitle, ms: number) => run(() => api<HadSubtitle>('POST', `/api/arr/subtitles/${h.id}/shift`, { ms, auto: false }), 'Moved the times.')
  const fit = (h: HadSubtitle) => run(() => api<HadSubtitle>('POST', `/api/arr/subtitles/${h.id}/shift`, { ms: 0, auto: true }), 'Fitted to the sound.')
  const drop = (h: HadSubtitle) => confirm('Delete these subtitles?') && run(() => api('DELETE', `/api/arr/subtitles/${h.id}`), 'Deleted.')
  const seconds = (ms: number) => `${ms > 0 ? '+' : ''}${(ms / 1000).toFixed(1)} s`
</script>

<section class="panel stack">
  <div class="row spread">
    <h2>Subtitles</h2>
    <button disabled={busy} onclick={lookNow}>Look now</button>
  </div>
  <p class="muted">Subtitles sit next to each file. Search for one, download it, or move its times. Fitting to the sound lets the speech decide the times.</p>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if said}<p role="status">{said}</p>{/if}

  {#if !files.length}
    <p class="muted">There are no files to add subtitles to yet.</p>
  {/if}

  {#each files as f (f.fileId)}
    <div class="stack file">
      <strong class="break">{f.label}</strong>

      <ul class="list">
        {#each f.have as h (h.id + h.language + h.name)}
          <li>
            <div class="grow">
              <span>{h.language}{h.inside ? ' · inside the video' : ''}</span>
              <small class="muted break">{[h.name, h.score ? `score ${h.score}` : '', h.shift ? `moved ${seconds(h.shift)}` : ''].filter(Boolean).join(' · ')}</small>
            </div>
            {#if h.id}
              <div class="row">
                <label class="grow-input">Move by ms<input type="number" step="100" value={shifts[h.id] ?? 0} disabled={busy} onchange={(e) => (shifts[h.id] = Number(e.currentTarget.value) || 0)} /></label>
                <button disabled={busy} onclick={() => move(h, shifts[h.id] ?? 0)}>Move</button>
                <button disabled={busy} onclick={() => fit(h)}>Fit to the sound</button>
                <button class="quiet danger" disabled={busy} onclick={() => drop(h)}>Delete</button>
              </div>
            {/if}
          </li>
        {:else}
          <li><p class="muted">No subtitles yet.</p></li>
        {/each}
      </ul>

      {#if f.missing.length}
        <div class="row">
          <span class="muted">Missing:</span>
          {#each f.missing as l (l)}
            <button class="quiet" disabled={busy} onclick={() => { lang[f.fileId] = l; void search(f, l) }}>Search {l}</button>
          {/each}
        </div>
      {/if}

      <form class="row" onsubmit={(e) => { e.preventDefault(); void search(f, lang[f.fileId] ?? '') }}>
        <label>Search a language<input placeholder="en" bind:value={lang[f.fileId]} /></label>
        <button disabled={busy || !(lang[f.fileId] ?? '').trim()}>Search</button>
      </form>

      {#if found[f.fileId]?.length}
        <ul class="list">
          {#each found[f.fileId] as x (x.ref)}
            <li>
              <div class="grow">
                <span class="break">{x.name || 'Subtitles'}</span>
                <small class="muted">{[x.language, `score ${x.score}`, `${x.uses} downloads`, x.hearing ? 'with sounds written out' : '', x.forced ? 'only foreign parts' : '', x.machine ? 'translated by a computer' : ''].filter(Boolean).join(' · ')}</small>
              </div>
              <button class={{ primary: x.score >= 90 }} disabled={busy} onclick={() => download(f, x)}>Download</button>
            </li>
          {/each}
        </ul>
      {/if}
    </div>
  {/each}
</section>

<style>
  .file { padding-top: 12px; border-top: 1px solid var(--line); }
  .grow { flex: 1; min-width: 0; display: grid; gap: 2px; }
  .grow-input { min-width: 140px; }
  li { flex-wrap: wrap; }
</style>
