<script lang="ts">
  // Subtitle extras in the player's Options menu: save, find online, make with AI.
  import { api, get, message } from '../../lib/api'
  import { app, isOn } from '../../lib/app.svelte'
  import { language } from '../../lib/format'

  type Track = { url: string; language: string; title: string; default: boolean; forced: boolean }
  type State = { connected: boolean; tracks: { language: string; url: string }[]; working: boolean; error: string }
  type Found = { ref: string; language: string; name: string; score: number }

  let { fileId, current, add, reload }: { fileId: number; current: Track | undefined; add: (tracks: Track[]) => void; reload: () => void } = $props()

  const admin = app.user?.role === 'admin'
  let ai = $state<State | null>(null)
  let arrFile = $state(0)
  let lang = $state(localStorage.getItem('subtitleLanguage') ?? 'en')
  let found = $state<Found[] | null>(null)
  let note = $state(''), error = $state(''), busy = $state(false)

  async function look() {
    if (!isOn('captions')) return
    ai = await get<State>(`/api/captions/files/${fileId}`)
    add(ai.tracks.map((t) => ({ url: t.url, language: t.language === 'auto' ? '' : t.language, title: 'AI', default: false, forced: false })))
  }
  $effect(() => {
    void fileId
    look().catch(() => {})
    if (admin && isOn('arr')) get<{ id: number }>(`/api/arr/playing/${fileId}`).then((f) => (arrFile = f.id), () => {})
  })
  // Asks only while subtitles are being made and this menu is open.
  $effect(() => {
    if (!ai?.working) return
    const timer = setInterval(() => look().catch(() => {}), 10000)
    return () => clearInterval(timer)
  })

  async function run(what: () => Promise<void>) {
    busy = true
    note = error = ''
    try { await what() } catch (e) { error = message(e) }
    busy = false
  }
  const make = () => run(async () => {
    await api('POST', `/api/captions/files/${fileId}`, { language: '' })
    await look()
  })
  const search = () => run(async () => {
    localStorage.setItem('subtitleLanguage', lang)
    found = await get<Found[]>(`/api/arr/files/${arrFile}/subtitles?language=${encodeURIComponent(lang)}`)
    if (!found.length) note = 'No subtitles were found.'
  })
  const take = (f: Found) => run(async () => {
    await api('POST', `/api/arr/files/${arrFile}/subtitles`, f)
    found = null
    note = 'Downloaded.'
    reload()
  })
</script>

{#if current}<a class="button" href={current.url} download="subtitles-{current.language || 'track'}.vtt">Save these subtitles to this device</a>{/if}
{#if arrFile}
  <div class="row">
    <label>Language<input bind:value={lang} size="4" maxlength="6" /></label>
    <button onclick={search} disabled={busy}>Find subtitles online</button>
  </div>
  {#each found ?? [] as f (f.ref)}<button class="found" onclick={() => take(f)} disabled={busy}>{language(f.language)}: {f.name} ({f.score}%)</button>{/each}
{/if}
{#if ai?.working}<p role="status">Making subtitles with AI. You can keep watching.</p>
{:else if ai?.connected && admin}<button onclick={make} disabled={busy}>Make subtitles with AI</button>{/if}
{#if note}<p role="status">{note}</p>{/if}
{#if error || ai?.error}<p class="error" role="alert">{error || ai?.error}</p>{/if}

<style>
  .found { text-align: left; overflow-wrap: anywhere; font-size: 0.8125rem; }
  .row { display: flex; gap: 8px; align-items: end; }
</style>
