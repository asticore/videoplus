<script lang="ts">
  import { api, get, message, type ItemDetail } from '../../lib/api'
  import { language } from '../../lib/format'

  let { item, done }: { item: ItemDetail; done: () => void } = $props()

  type Change = { id: number; name: string; language: string; beside: boolean; original: boolean }
  type State = { elevenlabs: boolean; changes: Change[]; working: boolean; message: string; error: string }

  const videos = $derived(item.files.filter((f) => f.probe.video))
  let file = $state(0)
  const target = $derived(videos.find((f) => f.id === file) ?? videos[0])
  const others = $derived(item.files.filter((f) => f.id !== target?.id && f.probe.audio.length))
  let source = $state<'version' | 'link' | 'elevenlabs'>('link')
  let fromFile = $state(0), track = $state(0), link = $state(''), lang = $state(''), offset = $state(0)
  let beside = $state(false), anyway = $state(false)
  const from = $derived(others.find((f) => f.id === fromFile) ?? others[0])
  let now = $state<State | null>(null)
  let error = $state('')

  async function load(id = target?.id) {
    if (!id) return
    try { now = await get<State>(`/api/dubbing/files/${id}`) } catch (e) { error = message(e) }
  }
  $effect(() => { now = null; error = ''; void load(target?.id) })
  $effect(() => {
    if (!now?.working) return
    const timer = setInterval(() => void load(), 3000)
    return () => clearInterval(timer)
  })

  async function add(e: SubmitEvent) {
    e.preventDefault()
    error = ''
    if (!beside && !confirm(`Make a new copy of ${target.name} with this track in it? The original is kept until you delete it, so you can undo.`)) return
    if (source === 'elevenlabs' && !confirm('Send this video’s sound to ElevenLabs? Your account is charged for the dub.')) return
    try {
      await api('POST', `/api/dubbing/files/${target.id}`, { source, fromFile: from?.id ?? 0, track, link, language: lang.trim().toLowerCase(), beside, offsetMs: Math.round(offset * 1000), anyway })
      await load()
    } catch (x) { error = message(x) }
  }
  async function change(method: 'POST' | 'DELETE', path: string, question: string) {
    if (!confirm(question)) return
    error = ''
    try { await api(method, path); await load() } catch (x) { error = message(x) }
  }
</script>

<section class="panel stack">
  <div class="row"><h2>Audio tracks</h2><button onclick={done}>Close</button></div>
  {#if videos.length > 1}
    <label>Add to<select value={target.id} onchange={(e) => (file = Number(e.currentTarget.value))}>{#each videos as f (f.id)}<option value={f.id}>{f.name}</option>{/each}</select></label>
  {/if}
  <form class="stack" onsubmit={add}>
    <label>Get the audio from<select bind:value={source}>
      <option value="link">A link</option>
      {#if others.length}<option value="version">Another version of this title</option>{/if}
      {#if now?.elevenlabs}<option value="elevenlabs">ElevenLabs dubbing</option>{/if}
    </select></label>
    {#if source === 'link'}
      <label>Link to an audio or video file, or a video page<input bind:value={link} type="url" required /></label>
      <p class="muted">Only download what you have the right to use.</p>
    {:else if source === 'version' && from}
      <label>Version<select value={from.id} onchange={(e) => { fromFile = Number(e.currentTarget.value); track = 0 }}>{#each others as f (f.id)}<option value={f.id}>{f.name}</option>{/each}</select></label>
      <label>Track<select bind:value={track}>{#each from.probe.audio as a, i (a.index)}<option value={i}>{language(a.language) || `Track ${i + 1}`}{a.title ? `, ${a.title}` : ''}</option>{/each}</select></label>
    {/if}
    <label>Language code of the new track, such as fr or es<input bind:value={lang} required pattern={'[A-Za-z]{2,3}'} size="4" /></label>
    <label>Save it<select value={beside ? 'beside' : 'inside'} onchange={(e) => (beside = e.currentTarget.value === 'beside')}>
      <option value="inside">Inside the video file</option>
      <option value="beside">As a separate file beside the video</option>
    </select></label>
    <label>Start the sound later by this many seconds (below 0 for earlier)<input bind:value={offset} type="number" step="0.1" /></label>
    {#if source !== 'elevenlabs'}<label class="row"><input type="checkbox" bind:checked={anyway} />Add anyway if the lengths differ</label>{/if}
    <div class="row"><button class="primary" disabled={now?.working}>Add track</button></div>
  </form>
  {#if now?.working}<p role="status">{now.message || 'Waiting to start'}…</p>{/if}
  {#if error || now?.error}<p class="error" role="alert">{error || now?.error}</p>{/if}
  {#each now?.changes ?? [] as c (c.id)}
    <div class="row">
      <span class="break">{language(c.language)}: {c.name}</span>
      {#if c.beside || c.original}<button onclick={() => change('POST', `/api/dubbing/changes/${c.id}/undo`, c.beside ? `Delete ${c.name}?` : 'Put the original video back?')}>Undo</button>{/if}
      {#if c.original}<button onclick={() => change('DELETE', `/api/dubbing/changes/${c.id}/original`, 'Delete the original video for good? This cannot be undone.')}>Delete original</button>{/if}
    </div>
  {/each}
</section>
