<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { bytes, language } from '../../lib/format'
  import Steps from './Steps.svelte'
  import { files, type Library, type Options, type Preset, type Preview, type Rule } from './types'

  let { library, presets, tdarr, close }: { library: Library; presets: Preset[]; tdarr: { id: string; name: string }[]; close: (said?: string) => void } = $props()

  // The form keeps its own copy, so changes are not lost when the page reloads.
  // svelte-ignore state_referenced_locally
  let rule = $state<Rule>(structuredClone($state.snapshot(library.rule)))
  // svelte-ignore state_referenced_locally
  let engine = $state<'here' | 'tdarr'>(library.rule.tdarrLibrary ? 'tdarr' : 'here')
  // svelte-ignore state_referenced_locally
  let details = $state(!presets.some((p) => p.id === library.rule.preset))
  let spoken = $state<string[]>([])
  let written = $state<string[]>([])
  let preview = $state<Preview | null>(null)
  let busy = $state(false)
  let error = $state('')

  // svelte-ignore state_referenced_locally
  get<Library>(`/api/convert/libraries/${library.id}`).then((l) => { spoken = l.audioLanguages; written = l.subtitleLanguages }, (e) => (error = message(e)))

  // A preview only counts for the settings it was made with.
  const wanted = $derived(JSON.stringify([rule, engine]))
  let shownFor = $state('')
  const current = $derived(preview && shownFor === wanted ? preview : null)

  function choose(p: Preset) {
    Object.assign(rule, structuredClone($state.snapshot(p.options)), { preset: p.id, audioLanguages: rule.audioLanguages, subtitleLanguages: rule.subtitleLanguages })
  }
  const custom = () => { rule.preset = '' }
  function toggle(list: 'audioLanguages' | 'subtitleLanguages', all: string[], code: string, on: boolean) {
    // An empty list means every language.
    const now = rule[list].length ? rule[list] : all
    const next = on ? [...now, code] : now.filter((c) => c !== code)
    rule[list] = next.length >= all.length ? [] : next
  }
  const body = () => ({
    ...$state.snapshot(rule), tdarrLibrary: engine === 'tdarr' ? rule.tdarrLibrary : '',
    maxHeight: Number(rule.maxHeight) || 0, maxGBPerHour: Number(rule.maxGBPerHour) || 0, minSaving: Number(rule.minSaving) || 0, maxChannels: Number(rule.maxChannels) || 0,
    steps: $state.snapshot(rule.steps).map((s) => ({ ...s, value: String(s.value ?? ''), when: s.when.map((c) => ({ ...c, value: String(c.value ?? '') })) })),
  })
  async function look() {
    busy = true
    error = ''
    const asked = wanted
    try { preview = await api<Preview>('POST', `/api/convert/libraries/${library.id}/preview`, body()); shownFor = asked } catch (e) { error = message(e) }
    busy = false
  }
  async function save(begin: boolean) {
    busy = true
    error = ''
    try {
      await api('PUT', `/api/convert/libraries/${library.id}`, body())
      if (!begin) return close('Saved.')
      const { added } = await api<{ added: number }>('POST', `/api/convert/libraries/${library.id}/start`)
      close(engine === 'tdarr' ? `Sent ${files(added)} to Tdarr.` : `Added ${files(added)} to the queue.`)
    } catch (e) { error = message(e) } finally { busy = false }
  }
  const count = $derived(current ? (engine === 'tdarr' ? current.tdarr : current.convert) : 0)
  const set = <K extends keyof Options>(key: K, value: Options[K]) => { Object.assign(rule, { [key]: value }); custom() }
</script>

{#snippet languages(label: string, list: 'audioLanguages' | 'subtitleLanguages', all: string[])}
  {#if all.length > 1}
    <fieldset>
      <legend>{label}</legend>
      <div class="row">
        {#each all as code (code)}
          <label class="check"><input type="checkbox" checked={!rule[list].length || rule[list].includes(code)} onchange={(e) => toggle(list, all, code, e.currentTarget.checked)} />{language(code)}</label>
        {/each}
      </div>
    </fieldset>
  {/if}
{/snippet}

<div class="stack">
  {#if tdarr.length}
    <label>Who converts this library?
      <select bind:value={engine}><option value="here">Video Plus</option><option value="tdarr">My Tdarr server</option></select>
    </label>
  {/if}
  {#if engine === 'tdarr'}
    <label>Tdarr library
      <select bind:value={rule.tdarrLibrary}><option value="" disabled>Choose one</option>{#each tdarr as t (t.id)}<option value={t.id}>{t.name}</option>{/each}</select>
    </label>
    <p class="muted">Video Plus tells Tdarr about the files. What happens to them, and whether originals are kept, is up to your Tdarr library.</p>
  {:else}
    <fieldset>
      <legend>What do you want?</legend>
      <div class="stack">
        {#each presets as p (p.id)}
          <label class="choice"><input type="radio" name="preset-{library.id}" checked={rule.preset === p.id} onchange={() => choose(p)} /><span><strong>{p.name}</strong><br /><span class="muted">{p.description}</span></span></label>
        {/each}
        {#if !rule.preset}<label class="choice"><input type="radio" name="preset-{library.id}" checked /><span><strong>Your own settings</strong></span></label>{/if}
      </div>
    </fieldset>
    {@render languages('Sound to keep', 'audioLanguages', spoken)}
    {#if rule.subtitles === 'keep'}{@render languages('Subtitles to keep', 'subtitleLanguages', written)}{/if}

    <details bind:open={details}>
      <summary>More settings</summary>
      <div class="stack inside">
        <div class="pair">
          <label>Video format
            <select value={rule.codec} onchange={(e) => set('codec', e.currentTarget.value)}>
              <option value="hevc">HEVC (H.265), small and widely supported</option><option value="av1">AV1, smallest, for newer devices</option><option value="h264">H.264, plays everywhere</option><option value="copy">Leave the picture alone</option>
            </select></label>
          <label>Quality
            <select value={rule.quality} onchange={(e) => set('quality', e.currentTarget.value)}><option value="high">High, bigger files</option><option value="balanced">Balanced</option><option value="small">Lower, smaller files</option></select></label>
          <label>Largest picture
            <select value={rule.maxHeight} onchange={(e) => set('maxHeight', Number(e.currentTarget.value))}><option value={0}>Keep the size</option><option value={2160}>4K</option><option value={1440}>1440p</option><option value={1080}>1080p</option><option value={720}>720p</option><option value={480}>480p</option></select></label>
          <label>Size limit, in GB per hour
            <input type="number" min="0" max="100" step="0.1" placeholder="No limit" value={rule.maxGBPerHour || ''} oninput={(e) => set('maxGBPerHour', Number(e.currentTarget.value))} /></label>
          <label>HDR videos
            <select value={rule.hdr} onchange={(e) => set('hdr', e.currentTarget.value)}><option value="skip">Leave them alone</option><option value="keep">Convert and keep HDR</option><option value="sdr">Turn into normal colour</option></select></label>
          <label>File type
            <select value={rule.container} onchange={(e) => set('container', e.currentTarget.value)}><option value="any">Keep MKV and MP4 as they are</option><option value="mkv">MKV</option><option value="mp4">MP4</option></select></label>
          <label>Sound
            <select value={rule.audio} onchange={(e) => set('audio', e.currentTarget.value)}><option value="keep">Keep as it is</option><option value="aac">AAC, plays everywhere</option><option value="opus">Opus, smallest</option></select></label>
          <label>Most sound channels
            <select value={rule.maxChannels} onchange={(e) => set('maxChannels', Number(e.currentTarget.value))}><option value={0}>Keep all</option><option value={6}>5.1 surround</option><option value={2}>Stereo</option></select></label>
          <label>Subtitles
            <select value={rule.subtitles} onchange={(e) => set('subtitles', e.currentTarget.value)}><option value="keep">Keep</option><option value="none">Remove all</option></select></label>
          <label>Use the new file if it is smaller by
            <select value={rule.anySize ? -1 : rule.minSaving} onchange={(e) => { const n = Number(e.currentTarget.value); set('anySize', n < 0); set('minSaving', Math.max(0, n)) }}>
              <option value={-1}>Any size, even bigger</option>
              {#each [...new Set([0, 5, 10, 15, 20, 30, 50, rule.minSaving])].sort((a, b) => a - b) as n (n)}<option value={n}>{n ? `${n}% or more` : 'Anything'}</option>{/each}
            </select></label>
        </div>
        <label class="check"><input type="checkbox" bind:checked={rule.keepBoth} />Keep the original for good, and add the new file as a second version</label>
        {#if !rule.keepBoth}<label class="check"><input type="checkbox" bind:checked={rule.autoReplace} />Replace originals without asking me</label>{/if}
        <Steps bind:steps={rule.steps} />
      </div>
    </details>
  {/if}

  <label class="check"><input type="checkbox" bind:checked={rule.auto} />Also do this with files that arrive later</label>
  {#if error}<p class="error" role="alert">{error}</p>{/if}

  {#if current}
    <div class="result stack" role="status">
      {#if engine === 'tdarr'}
        <h3>{files(current.tdarr)} will be sent to Tdarr</h3>
      {:else if current.convert}
        <div><h3>{files(current.convert)} will be converted</h3>
          <p>{bytes(current.sizeNow)} now, roughly {bytes(current.estimate)} afterwards.</p></div>
        <details>
          <summary>Show the files{current.convert > current.files.length ? ` with the biggest difference` : ''}</summary>
          <ul class="list">
            {#each current.files as f (f.name)}
              <li><div class="grow"><span class="break">{f.name}</span><br /><small class="muted">{f.what.join(', ')} · {bytes(f.size)} to about {bytes(f.estimate)}</small>{#each f.warnings as w (w)}<br /><small class="warn">{w}</small>{/each}</div></li>
            {/each}
          </ul>
        </details>
        {#if current.files.some((f) => f.warnings.length)}<p class="warn">Some files would lose something. Open the list to see what.</p>{/if}
      {:else}<h3>Nothing to convert</h3>{/if}
      {#if current.skipped.length}
        <div><p class="muted">Left alone:</p><ul class="plain muted">{#each current.skipped as s (s.reason)}<li>{files(s.count)}: {s.reason}</li>{/each}</ul></div>
      {/if}
      {#if current.convert && engine === 'here' && !rule.keepBoth}<p class="muted">Each new file is compared with the original. Unless you turned asking off, you then see both sizes and choose before anything is replaced. Until the originals are deleted, you need space for both.</p>{/if}
    </div>
  {/if}
  <div class="row">
    {#if current && count}<button class="primary" disabled={busy} onclick={() => save(true)}>{engine === 'tdarr' ? `Send ${files(count)}` : `Convert ${files(count)}`}</button>
    {:else if !current}<button class="primary" disabled={busy || (engine === 'tdarr' && !rule.tdarrLibrary)} onclick={look}>{busy ? 'Looking…' : 'See what changes'}</button>{/if}
    <!-- With automatic converting on, saving starts it, so the preview comes first. -->
    {#if !rule.auto || (current && !count)}<button disabled={busy} onclick={() => save(false)}>Save{count ? ', start later' : ''}</button>{/if}
    <button class="quiet" onclick={() => close()}>Cancel</button>
  </div>
</div>

<style>
  fieldset { border: 0; margin: 0; padding: 0; min-width: 0; }
  legend { padding: 0; margin-bottom: 8px; }
  h3 { font-size: 1rem; }
  .choice { display: flex; gap: 12px; align-items: flex-start; cursor: pointer; }
  .choice input { width: 20px; height: 20px; min-height: 0; margin: 3px 0 0; padding: 0; flex: none; accent-color: var(--accent); }
  .pair { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 240px), 1fr)); gap: 16px; align-items: end; }
  .inside { padding-top: 8px; }
  summary { cursor: pointer; padding: 10px 0; }
  .result { border-top: 1px solid var(--line); padding-top: 16px; }
  .grow { flex: 1; min-width: 0; }
  .plain { margin: 4px 0 0; padding-left: 20px; }
  .warn { color: var(--accent); }
</style>
