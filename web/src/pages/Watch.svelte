<script lang="ts">
  import { onDestroy, untrack } from 'svelte'
  import { api, get, message, type ItemDetail } from '../lib/api'
  import { isOn } from '../lib/app.svelte'
  import { clock, language } from '../lib/format'
  import { attach, explain, requestPlayback, type Choice, type Playback } from '../lib/player'
  import { go, type Params } from '../lib/router.svelte'
  import CaptionsPlayer from '../modules/captions/Player.svelte'
  import WatchingPlayer from '../modules/watching/Player.svelte'

  let { params }: { params: Params } = $props()

  let el = $state<HTMLVideoElement>()
  let frame = $state<HTMLElement>()
  let item = $state<ItemDetail | null>(null)
  let next = $state<number | null>(null)
  let play = $state<Playback | null>(null)
  let error = $state('')
  let paused = $state(true)
  let waiting = $state(true)
  let at = $state(0) // seconds from the start of the video, not of the stream
  let dragging = $state<number | null>(null)
  let hover = $state<number | null>(null)
  let previewOK = $state(true)
  let volume = $state(Number(localStorage.getItem('volume') ?? 1))
  let muted = $state(false)
  let full = $state(false)
  let menu = $state(false)
  let subtitle = $state(-1)
  let subtitleDelay = $state(0) // milliseconds, later when above zero
  let audioDelay = $state(0)
  let small = $state(localStorage.getItem('smallStream') === 'true')
  let wanted = '' // a language to switch to once its subtitles are listed
  let delayTimer = 0
  // ?file= asks for one version of the title.
  let choice = $state<Choice>({ fileId: Number(new URLSearchParams(window.location.search).get('file')) || undefined })
  // -1 is Auto: the original, stepping down when the connection cannot keep up.
  let quality = $state(Number(localStorage.getItem('quality') ?? -1))
  let made = $state<Playback['subtitles']>([])
  let stalls: number[] = []
  let smooth = Date.now()
  let ceiling = Infinity
  let watching = $state<ReturnType<typeof WatchingPlayer>>()
  let idle = $state(false)

  let release = () => {}
  let run = 0
  let idleTimer = 0
  let saved = 0
  const total = $derived((play?.durationMs || 0) / 1000)
  const offset = $derived((play?.startMs ?? 0) / 1000)
  // Where playback jumps to from inside a chapter titled "Adverts".
  const advertsEnd = $derived.by(() => {
    const list = play?.chapters ?? []
    const i = list.filter((c) => c.startMs <= at * 1000).length - 1
    return list[i]?.title === 'Adverts' && list[i + 1] ? list[i + 1].startMs / 1000 : null
  })

  /** Opens the stream at a time in seconds. */
  async function open(from: number) {
    const mine = ++run
    waiting = true
    error = ''
    try {
      const maxHeight = quality < 0 ? choice.maxHeight : quality || undefined
      const p = await requestPlayback(params.id, from * 1000, { ...choice, maxHeight, small, audioDelayMs: audioDelay }, play?.sessionId ?? '')
      if (mine !== run) { end(p); return }
      release()
      play = p
      at = from
      if (wanted) {
        const i = p.subtitles.findIndex((s) => s.language === wanted)
        if (i >= 0) subtitle = i
        wanted = ''
      }
      const target = from - p.startMs / 1000
      const let_go = await attach(el!, p, (why) => { if (mine === run) error = why })
      if (mine !== run) { let_go(); return }
      release = let_go
      el!.addEventListener('loadedmetadata', () => { if (target > 0.5) el!.currentTime = target }, { once: true })
      await el!.play().catch((e) => { if (e.name === 'NotAllowedError') paused = true })
    } catch (e) { if (mine === run) { error = message(e); waiting = false } }
  }
  const end = (p: Playback | null) => { if (p?.sessionId) void fetch(`/api/streams/${p.sessionId}`, { method: 'DELETE', keepalive: true }).catch(() => {}) }

  $effect(() => {
    if (!el) return
    untrack(async () => {
      try {
        item = await get<ItemDetail>(`/api/items/${params.id}`)
        document.title = `${item.title} · Video Plus`
        audioDelay = Number(localStorage.getItem(`audioDelay:${params.id}`) ?? 0)
        await open(item.position / 1000)
        subtitle = preferred(play?.subtitles ?? [])
        if (item.type === 'episode' && item.parentId) await findNext(item)
      } catch (e) { error = message(e); waiting = false }
    })
  })

  /** The language last chosen here, or else what the file asks to be shown. */
  function preferred(list: Playback['subtitles']) {
    const lang = localStorage.getItem('subtitleShow')
    const i = lang ? list.findIndex((s) => s.language === lang && !s.forced) : -1
    return i >= 0 ? i : list.findIndex((s) => s.forced || (lang !== '' && s.default))
  }
  function choose(i: number) {
    subtitle = i
    subtitleDelay = 0
    const lang = i < 0 ? '' : tracks[i]?.language
    if (lang !== undefined) localStorage.setItem('subtitleShow', lang)
  }
  function moveAudio(ms: number) {
    audioDelay = Math.max(-10000, Math.min(10000, ms))
    if (audioDelay) localStorage.setItem(`audioDelay:${params.id}`, String(audioDelay))
    else localStorage.removeItem(`audioDelay:${params.id}`)
    // Waits for the last press, because each change starts the stream again.
    clearTimeout(delayTimer)
    delayTimer = window.setTimeout(() => void open(at), 700)
  }
  function setSmall(on: boolean) {
    small = on
    localStorage.setItem('smallStream', String(on))
    void open(at)
  }
  const seconds = (ms: number) => `${ms > 0 ? '+' : ''}${(ms / 1000).toFixed(1)} s`

  async function findNext(i: ItemDetail) {
    const season = await get<ItemDetail>(`/api/items/${i.parentId}`)
    const at = season.children.findIndex((c) => c.id === i.id)
    next = season.children[at + 1]?.id ?? null
    if (next || !season.parentId) return
    const show = await get<ItemDetail>(`/api/items/${season.parentId}`)
    const later = show.children[show.children.findIndex((s) => s.id === season.id) + 1]
    if (later) next = (await get<ItemDetail>(`/api/items/${later.id}`)).children[0]?.id ?? null
  }

  /** Auto quality: three waits in a minute go one step down. */
  function stalled() {
    waiting = true
    if (quality >= 0 || !play || !el || el.seeking || el.currentTime < 3) return
    const now = Date.now()
    stalls = [...stalls.filter((t) => now - t < 60000), now]
    smooth = now
    const lower = ladder.find((h) => h < (choice.maxHeight || play!.height))
    if (stalls.length < 3 || !lower) return
    stalls = []
    ceiling = lower
    change({ maxHeight: lower })
  }
  /** And three smooth minutes go back up, but not past what once failed. */
  function recover() {
    if (quality >= 0 || !choice.maxHeight || !play || Date.now() - smooth < 180000) return
    smooth = Date.now()
    const higher = [...ladder].reverse().find((h) => h > choice.maxHeight! && h < ceiling)
    if (higher) change({ maxHeight: higher })
  }
  function setQuality(q: number) {
    quality = q
    ceiling = Infinity
    localStorage.setItem('quality', String(q))
    change({ maxHeight: undefined })
  }

  function seek(to: number) {
    if (!play || !el) return
    to = Math.max(0, Math.min(to, total ? total - 1 : to))
    at = to
    const inside = to - offset
    if (play.mode === 'direct') { el.currentTime = to; return }
    // A converted stream only reaches as far as it has been converted.
    const ready = el.seekable.length ? el.seekable.end(el.seekable.length - 1) : 0
    if (inside >= 0 && inside < ready - 1) el.currentTime = inside
    else void open(to)
  }
  const looking = $derived(dragging ?? hover)
  // Waits a moment, so sweeping over the bar does not ask for every picture.
  let preview = $state('')
  $effect(() => {
    const [file, second] = [play?.fileId, looking]
    if (!file || second === null || !total) { preview = ''; return }
    const url = `/api/files/${file}/preview/${Math.floor(second / 10) * 10}`
    const wait = setTimeout(() => { preview = url; previewOK = true }, 120)
    return () => clearTimeout(wait)
  })
  function point(e: PointerEvent & { currentTarget: HTMLInputElement }) {
    if (e.pointerType === 'touch') return
    const box = e.currentTarget.getBoundingClientRect()
    hover = Math.max(0, Math.min(1, (e.clientX - box.left) / box.width)) * total
  }
  const toggle = () => { if (el) void (el.paused ? el.play().catch(() => {}) : el.pause()) }

  function save(leaving = false) {
    if (!item || !play || !total || at < 5) return
    saved = Date.now()
    const body = JSON.stringify({ position: Math.round(at * 1000), length: play.durationMs })
    // keepalive lets this finish after the page is gone.
    void fetch(`/api/items/${item.id}/progress`, { method: 'PUT', body, headers: { 'Content-Type': 'application/json' }, keepalive: leaving }).catch(() => {})
  }
  function tick() {
    if (!el || waiting && el.currentTime === 0) return
    at = offset + el.currentTime
    if (Date.now() - saved > 10000) save()
    recover()
  }
  const ping = setInterval(() => { if (play?.sessionId) void api('POST', `/api/streams/${play.sessionId}/ping`).catch(() => {}) }, 30000)

  onDestroy(() => {
    save(true)
    run++
    clearInterval(ping)
    clearTimeout(idleTimer)
    clearTimeout(delayTimer)
    release()
    end(play)
    document.title = 'Video Plus'
  })

  const inGroup = () => new URLSearchParams(window.location.search).get('together')
  function playNext() {
    const code = inGroup()
    go(`/watch/${next}${code ? `?together=${code}&lead=1` : ''}`, true)
  }
  async function ended() {
    at = total
    save()
    const listed = await watching?.following().catch(() => '')
    if (listed) go(listed, true)
    else if (next) playNext()
    else leave()
  }
  const leave = () => go(`/item/${params.id}`, true)

  const tracks = $derived([...(play?.subtitles ?? []), ...made])
  // Subtitle times count from the start of the video, so shift them to the stream.
  $effect(() => {
    const s = tracks[subtitle]
    if (!el || !s) return
    const track = document.createElement('track')
    track.kind = 'subtitles'
    track.label = name(s, subtitle)
    track.srclang = s.language
    track.src = s.url
    const by = offset - subtitleDelay / 1000
    track.addEventListener('load', () => {
      if (by) for (const cue of [...(track.track.cues ?? [])]) { cue.startTime -= by; cue.endTime -= by }
    })
    track.addEventListener('error', () => { if (track.isConnected) error = 'Those subtitles could not be loaded.' })
    el.append(track)
    track.track.mode = 'showing'
    return () => track.remove()
  })
  const name = (s: { language: string; title: string; forced?: boolean }, i: number) =>
    [language(s.language), s.title, s.forced ? 'forced' : ''].filter(Boolean).join(', ') || `Track ${i + 1}`

  function change(c: Choice) { choice = { ...choice, ...c }; void open(at) }

  function awake() {
    idle = false
    clearTimeout(idleTimer)
    idleTimer = window.setTimeout(() => { idle = !paused && !menu }, 3000)
  }
  function keys(e: KeyboardEvent) {
    if (e.metaKey || e.ctrlKey || e.altKey) return
    awake()
    const inField = e.target instanceof HTMLSelectElement || e.target instanceof HTMLInputElement
    if (e.key === 'Escape') { if (menu) menu = false; else if (!full) leave(); return }
    if (inField) return
    const act: Record<string, () => void> = {
      k: toggle, ArrowLeft: () => seek(at - 10), ArrowRight: () => seek(at + 10), f: fullscreen, m: () => (muted = !muted),
      ArrowUp: () => (volume = Math.min(1, volume + 0.1)), ArrowDown: () => (volume = Math.max(0, volume - 0.1)),
    }
    if (e.key === ' ' && !(e.target instanceof HTMLButtonElement)) act[' '] = toggle
    if (act[e.key]) { e.preventDefault(); act[e.key]() }
  }
  function fullscreen() {
    if (document.fullscreenElement) void document.exitFullscreen()
    else if (frame?.requestFullscreen) void frame.requestFullscreen().catch(() => {})
    else (el as any)?.webkitEnterFullscreen?.() // iPhone
  }
  $effect(() => localStorage.setItem('volume', String(volume)))
  const ladder = [1440, 1080, 720, 480, 360]
  const heights = $derived(ladder.filter((h) => h < (play?.height ?? 0)))
</script>

<svelte:window onkeydown={keys} onpagehide={() => { save(true); end(play) }} />
<svelte:document onfullscreenchange={() => (full = !!document.fullscreenElement)} />

<!-- svelte-ignore a11y_no_static_element_interactions -->
<div class={['player', { idle }]} bind:this={frame} onpointermove={awake}>
  <!-- svelte-ignore a11y_media_has_caption -->
  <video
    bind:this={el} bind:volume bind:muted playsinline
    onclick={toggle} ondblclick={fullscreen} ontimeupdate={tick} onended={ended}
    onplay={() => { paused = false; awake() }} onpause={() => { paused = true; idle = false; save() }}
    onwaiting={stalled} onplaying={() => (waiting = false)} oncanplay={() => (waiting = false)}
    onerror={() => { if (el?.error && play) void explain(play.url).then((w) => (error = w)) }}
  ></video>

  {#if error}
    <div class="notice" role="alert"><p>{error}</p><div class="row"><button class="primary" onclick={() => open(at)}>Try again</button><button onclick={leave}>Go back</button></div></div>
  {:else if waiting}<div class="notice" role="status">Loading…</div>
  {:else if paused && play}<button class="big" onclick={toggle} aria-label="Play"><svg viewBox="0 0 24 24" aria-hidden="true"><path d="M8 5v14l11-7z" /></svg></button>{/if}

  <div class="top">
    <button onclick={leave} aria-label="Back">←</button>
    {#if item}<div><strong>{item.parentTitle || item.title}</strong>{#if item.type === 'episode'}<br /><span>S{item.season} E{item.number} · {item.title}</span>{/if}</div>{/if}
  </div>

  <div class="bottom">
    {#if looking !== null && total}
      <div class="preview" style:--at={looking / total}>
        {#if preview && previewOK}<img src={preview} alt="" onerror={() => (previewOK = false)} />{/if}
        <span>{clock(looking)}</span>
      </div>
    {/if}
    <input
      onpointermove={point} onpointerleave={() => (hover = null)}
      type="range" min="0" max={total || 1} step="1" value={dragging ?? at} aria-label="Position" aria-valuetext="{clock(dragging ?? at)} of {clock(total)}"
      style:--done="{((dragging ?? at) / (total || 1)) * 100}%"
      oninput={(e) => (dragging = Number(e.currentTarget.value))} onchange={(e) => { seek(Number(e.currentTarget.value)); dragging = null }}
    />
    <div class="controls">
      <button onclick={toggle}>{paused ? 'Play' : 'Pause'}</button>
      <button onclick={() => seek(at - 10)} aria-label="Back 10 seconds">−10</button>
      <button onclick={() => seek(at + 10)} aria-label="Forward 10 seconds">+10</button>
      <span class="time">{clock(dragging ?? at)} / {clock(total)}</span>
      <span class="gap"></span>
      {#if advertsEnd !== null}<button class="primary" onclick={() => seek(advertsEnd)}>Skip adverts</button>{/if}
      {#if next}<button onclick={playNext}>Next</button>{/if}
      <label class="volume"><span class="sr">Volume</span><input type="range" min="0" max="1" step="0.05" bind:value={volume} style:--done="{volume * 100}%" /></label>
      <button onclick={() => (menu = !menu)} aria-expanded={menu}>Subtitles and settings</button>
      <button onclick={fullscreen}>{full ? 'Exit full screen' : 'Full screen'}</button>
    </div>
  </div>

  {#if isOn('watching') && el && item && play}
    <WatchingPlayer bind:this={watching} video={el} itemId={item.id} fileId={play.fileId} {at} {paused} {menu} {seek} next={next ? playNext : null} />
  {/if}

  {#if menu && play}
    <div class="menu stack">
      <label>Subtitles<select value={subtitle} onchange={(e) => choose(Number(e.currentTarget.value))}><option value={-1}>Off</option>{#each tracks as s, i (s.url)}<option value={i}>{name(s, i)}</option>{/each}</select></label>
      {#if subtitle >= 0}
        <div class="step" role="group" aria-label="Subtitle timing"><span>Subtitle timing {seconds(subtitleDelay)}</span><button onclick={() => (subtitleDelay -= 250)}>Earlier</button><button onclick={() => (subtitleDelay += 250)}>Later</button></div>
      {/if}
      <CaptionsPlayer fileId={play.fileId} current={tracks[subtitle]} add={(t) => (made = t)} reload={(lang) => { wanted = lang; localStorage.setItem('subtitleShow', lang); void open(at) }} />
      {#if play.audio.length > 1}
        <label>Audio<select value={play.audioIndex} onchange={(e) => change({ audioIndex: Number(e.currentTarget.value) })}>{#each play.audio as a, i (a.index)}<option value={a.index}>{name(a, i)}</option>{/each}</select></label>
      {/if}
      <label>Quality<select value={quality} onchange={(e) => setQuality(Number(e.currentTarget.value))}><option value={-1}>Auto{quality < 0 && choice.maxHeight ? `, now ${choice.maxHeight}p` : ''}</option><option value={0}>Original{play.height ? `, ${play.height}p` : ''}</option>{#each heights as h (h)}<option value={h}>{h}p</option>{/each}</select></label>
      <label>Compression<select value={small} onchange={(e) => setSmall(e.currentTarget.value === 'true')}><option value={false}>Normal</option><option value={true}>Smaller, uses less data</option></select></label>
      {#if play.audio.length}
        <div class="step" role="group" aria-label="Audio timing"><span>Audio timing {seconds(audioDelay)}</span><button onclick={() => moveAudio(audioDelay - 100)}>Earlier</button><button onclick={() => moveAudio(audioDelay + 100)}>Later</button>{#if audioDelay}<button onclick={() => moveAudio(0)}>Reset</button>{/if}</div>
      {/if}
      <label>Speed<select onchange={(e) => { if (el) el.defaultPlaybackRate = el.playbackRate = Number(e.currentTarget.value) }}>{#each [0.5, 0.75, 1, 1.25, 1.5, 2] as r (r)}<option value={r} selected={r === (el?.playbackRate ?? 1)}>{r}×</option>{/each}</select></label>
      {#if play.versions.length > 1}
        <label>Version<select value={play.fileId} onchange={(e) => change({ fileId: Number(e.currentTarget.value), audioIndex: null })}>{#each play.versions as v (v.fileId)}<option value={v.fileId}>{v.name}</option>{/each}</select></label>
      {/if}
      {#if play.chapters.length > 1}
        <label>Go to chapter<select value="" onchange={(e) => { seek(Number(e.currentTarget.value)); menu = false }}><option value="" disabled>Choose</option>{#each play.chapters as c, i (c.startMs)}<option value={c.startMs / 1000}>{clock(c.startMs / 1000)} {c.title || `Chapter ${i + 1}`}</option>{/each}</select></label>
      {/if}
      <p>{play.reason || 'Playing the original file.'}</p>
    </div>
  {/if}
</div>

<style>
  .player { position: fixed; inset: 0; background: #000; color: #fff; color-scheme: dark; --text: #fff; --bg: #1a181b; --raised: rgb(60 56 62 / 0.75); --line: #555; --accent: #ff7a5c; --on-accent: #1d0e09; }
  .player.idle { cursor: none; }
  video { width: 100%; height: 100%; display: block; }
  video::cue { background: rgb(0 0 0 / 0.65); }
  .top, .bottom { position: absolute; left: 0; right: 0; padding: 16px clamp(12px, 3vw, 32px); transition: opacity 0.2s; }
  .top { top: 0; display: flex; gap: 16px; align-items: center; background: linear-gradient(rgb(0 0 0 / 0.7), transparent); padding-bottom: 40px; }
  .bottom { bottom: 0; background: linear-gradient(transparent, rgb(0 0 0 / 0.8)); padding-top: 48px; padding-bottom: max(16px, env(safe-area-inset-bottom)); }
  .idle .top:not(:focus-within), .idle .bottom:not(:focus-within) { opacity: 0; pointer-events: none; }
  .preview { position: absolute; bottom: calc(100% - 44px); --half: 84px; --edge: clamp(12px, 3vw, 32px); left: clamp(var(--half) + 8px, var(--edge) + (100% - 2 * var(--edge)) * var(--at), 100% - var(--half) - 8px); translate: -50% 0; width: 168px; display: grid; justify-items: center; gap: 6px; pointer-events: none; }
  .preview img { width: 100%; border-radius: 8px; background: #222; }
  .preview span { font-variant-numeric: tabular-nums; text-shadow: 0 1px 4px #000; }
  .controls { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
  .gap { flex: 1; }
  .time { font-variant-numeric: tabular-nums; padding: 0 8px; }
  .notice { position: absolute; inset: 0; margin: auto; width: fit-content; height: fit-content; max-width: min(90%, 460px); padding: 18px 22px; border-radius: 14px; background: rgb(20 18 21 / 0.9); display: grid; gap: 14px; z-index: 1; }
  .menu { position: absolute; right: clamp(12px, 3vw, 32px); bottom: 130px; width: min(320px, calc(100% - 24px)); max-height: calc(100dvh - 200px); overflow-y: auto; padding: 18px; border-radius: 14px; background: rgb(28 26 29 / 0.97); z-index: 2; }
  .big { position: absolute; inset: 0; margin: auto; width: 88px; height: 88px; padding: 0; border-radius: 50%; border: 0; background: rgb(0 0 0 / 0.6); display: grid; place-items: center; }
  .big svg { width: 44px; height: 44px; fill: #fff; }
  .step { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
  .step span { flex: 1 0 100%; font-variant-numeric: tabular-nums; }
  .menu p { font-size: 0.875rem; color: #b8b0b6; }
  input[type='range'] { appearance: none; width: 100%; min-height: 32px; padding: 0; border: 0; background: none; cursor: pointer; }
  input[type='range']::-webkit-slider-runnable-track { height: 5px; border-radius: 3px; background: linear-gradient(to right, var(--accent) var(--done), rgb(255 255 255 / 0.3) var(--done)); }
  input[type='range']::-moz-range-track { height: 5px; border-radius: 3px; background: linear-gradient(to right, var(--accent) var(--done), rgb(255 255 255 / 0.3) var(--done)); }
  input[type='range']::-webkit-slider-thumb { appearance: none; width: 16px; height: 16px; margin-top: -5.5px; border-radius: 50%; background: #fff; }
  input[type='range']::-moz-range-thumb { width: 16px; height: 16px; border: 0; border-radius: 50%; background: #fff; }
  .volume { width: 90px; }
  .sr { position: absolute; clip-path: inset(50%); width: 1px; height: 1px; overflow: hidden; }
  @media (max-width: 640px) { .volume { display: none; } button { padding: 0 12px; } }
</style>
