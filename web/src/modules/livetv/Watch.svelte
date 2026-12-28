<script lang="ts">
  import { onDestroy, untrack } from 'svelte'
  import type Hls from 'hls.js'
  import { api, get, message } from '../../lib/api'
  import { clock } from '../../lib/format'
  import { client, explain } from '../../lib/player'
  import { go, location, type Params } from '../../lib/router.svelte'
  import { canRecord, channels, chosen, episode, record, time, type Channel, type ChannelDetail, type Play } from './api'
  import Logo from './Logo.svelte'

  let { params }: { params: Params } = $props()
  // Changing the channel only changes these and the address bar, so the player
  // stays in full screen and the server can hand over the provider's connection.
  let id = $state(untrack(() => params.id))
  let programmeId = $state(Number(new URLSearchParams(location.search).get('programme') ?? 0))

  let el = $state<HTMLVideoElement>()
  let frame = $state<HTMLElement>()
  let channel = $state<ChannelDetail | null>(null)
  let play = $state<Play | null>(null)
  let list = $state<Channel[]>([])
  let error = $state('')
  let said = $state('')
  let paused = $state(true)
  let waiting = $state(true)
  let range = $state({ start: 0, end: 0, at: 0 })
  let dragging = $state<number | null>(null)
  let volume = $state(Number(localStorage.getItem('volume') ?? 1))
  let muted = $state(false)
  let full = $state(false)
  let panel = $state<'' | 'channels' | 'options'>('')
  let idle = $state(false)
  let height = $state(0)
  let typed = $state('')

  let hls: Hls | null = null
  let run = 0
  let idleTimer = 0
  let typeTimer = 0
  const programme = $derived(play?.programme ?? channel?.now ?? null)
  const behind = $derived(Math.max(0, range.end - (dragging ?? range.at)))
  // A player stays a few seconds behind what arrives, to survive hiccups.
  const live = $derived(!!play?.live && behind < 12)

  const end = (p: Play | null) => { if (p) void fetch(`/api/livetv/play/${p.sessionId}`, { method: 'DELETE', keepalive: true }).catch(() => {}) }
  function release() {
    hls?.destroy()
    hls = null
  }

  async function open() {
    const mine = ++run
    waiting = true
    error = said = ''
    const old = play
    release()
    range = { start: 0, end: 0, at: 0 }
    try {
      const p = await api<Play>('POST', `/api/livetv/channels/${id}/play`, { video: client.video, audio: client.audio, maxHeight: height, replaces: old?.sessionId ?? '', programmeId })
      if (mine !== run) { end(p); return }
      play = p
      // The full build, because the light one cannot play HEVC in MPEG-TS.
      const { default: Hls } = await import('hls.js')
      if (mine !== run) { end(p); return }
      if (Hls.isSupported()) {
        const h = new Hls({
          startPosition: p.live ? -1 : 0, liveSyncDurationCount: 2, liveMaxLatencyDurationCount: Infinity, maxBufferLength: 30, backBufferLength: 60,
          fragLoadingMaxRetry: 4, manifestLoadingTimeOut: 35000,
        })
        hls = h
        let recovered = 0
        h.on(Hls.Events.ERROR, (_, e) => {
          if (!e.fatal || mine !== run) return
          if (e.type === Hls.ErrorTypes.MEDIA_ERROR && Date.now() - recovered > 5000) { recovered = Date.now(); h.recoverMediaError(); return }
          void explain(p.url).then((w) => { if (mine === run) { error = w; waiting = false } })
        })
        h.loadSource(p.url)
        h.attachMedia(el!)
      } else el!.src = p.url
      await el!.play().catch((e) => { if (e.name === 'NotAllowedError') paused = true })
    } catch (e) {
      if (mine !== run) return
      if (play === old) play = null // the server has ended it
      error = message(e)
      waiting = false
    }
  }

  $effect(() => {
    if (!el) return
    void [id, programmeId]
    untrack(() => {
      void open()
      void info()
    })
  })
  async function info() {
    const mine = id
    try {
      const c = await get<ChannelDetail>(`/api/livetv/channels/${id}`)
      if (id !== mine) return
      channel = c
      document.title = `${c.name} · Video Plus`
      if (!list.some((x) => x.id === c.id)) {
        list = (await channels({ group: chosen.group, limit: 200 })).channels
        if (!list.some((x) => x.id === c.id)) list = (await channels({ group: c.groupId, limit: 200 })).channels
      }
    } catch (e) { if (!error) error = message(e) }
  }

  // Zapping shows the next channel's name at once, and starts it when the
  // person stops pressing. Every start takes a connection from the provider.
  let zapTimer = 0
  let target = $state<Channel | null>(null)
  function zap(by: number) {
    if (list.length < 2) return
    const at = list.findIndex((c) => c.id === (target?.id ?? Number(id)))
    target = list[(at + by + list.length) % list.length]
    clearTimeout(zapTimer)
    zapTimer = window.setTimeout(() => { if (target) tune(target.id) }, 450)
  }
  function tune(to: number, programme = 0) {
    target = null
    panel = ''
    if (String(to) !== id) channel = null
    id = String(to)
    programmeId = programme
    history.replaceState(null, '', `/livetv/watch/${to}${programme ? `?programme=${programme}` : ''}`)
  }

  function tick() {
    if (!el || !el.seekable.length) return
    range = { start: el.seekable.start(0), end: el.seekable.end(el.seekable.length - 1), at: el.currentTime }
  }
  const timer = setInterval(() => {
    tick()
    if (channel?.now && channel.now.stop < Date.now() && play?.live) void info()
  }, 1000)
  // A finished stream asks for nothing, so say that it is still being watched.
  const ping = setInterval(() => { if (play) void fetch(play.url, { method: 'HEAD' }).catch(() => {}) }, 40000)

  function seek(to: number) {
    if (!el || !el.seekable.length) return
    el.currentTime = Math.min(Math.max(to, range.start + 1), range.end - 2)
    range.at = el.currentTime
  }
  function toLive() {
    if (!play?.live) { tune(Number(id)); return }
    if (el) { el.currentTime = hls?.liveSyncPosition ?? range.end - 4; void el.play().catch(() => {}) }
  }
  const toggle = () => { if (el) void (el.paused ? el.play().catch(() => {}) : el.pause()) }
  const leave = () => go('/livetv', true)
  function fullscreen() {
    if (document.fullscreenElement) void document.exitFullscreen()
    else if (frame?.requestFullscreen) void frame.requestFullscreen().catch(() => {})
    else (el as any)?.webkitEnterFullscreen?.() // iPhone
  }
  async function rec() {
    if (!programme) return
    try { await record(Number(id), programme.id); said = `${programme.title} is being recorded.` } catch (e) { said = message(e) }
    setTimeout(() => (said = ''), 5000)
  }

  onDestroy(() => {
    run++
    for (const t of [timer, ping]) clearInterval(t)
    for (const t of [idleTimer, typeTimer, zapTimer]) clearTimeout(t)
    release()
    end(play)
    document.title = 'Video Plus'
  })

  function awake() {
    idle = false
    clearTimeout(idleTimer)
    idleTimer = window.setTimeout(() => { idle = !paused && !panel }, 3000)
  }
  function number(digit: string) {
    typed += digit
    clearTimeout(typeTimer)
    typeTimer = window.setTimeout(async () => {
      const want = typed
      typed = ''
      let c = list.find((c) => c.number === want)
      if (!c) c = (await channels({ q: want }).catch(() => null))?.channels.find((c) => c.number === want)
      if (c) tune(c.id)
      else { said = `There is no channel ${want}.`; setTimeout(() => (said = ''), 3000) }
    }, 1200)
  }
  function keys(e: KeyboardEvent) {
    if (e.metaKey || e.ctrlKey || e.altKey) return
    awake()
    if (e.key === 'Escape') { if (panel) panel = ''; else if (!full) leave(); return }
    if (e.target instanceof HTMLSelectElement || e.target instanceof HTMLInputElement) return
    if (/^\d$/.test(e.key)) { number(e.key); return }
    const act: Record<string, () => void> = {
      k: toggle, ArrowLeft: () => seek(range.at - 10), ArrowRight: () => seek(range.at + 10), f: fullscreen, m: () => (muted = !muted), l: toLive,
      ArrowUp: () => zap(-1), ArrowDown: () => zap(1), PageUp: () => zap(-1), PageDown: () => zap(1),
    }
    if (e.key === ' ' && !(e.target instanceof HTMLButtonElement)) act[' '] = toggle
    if (act[e.key]) { e.preventDefault(); act[e.key]() }
  }
  $effect(() => localStorage.setItem('volume', String(volume)))
  const heights = $derived([1080, 720, 480].filter((h) => h < (play?.height ?? 0)))
  const shown = $derived(target ?? channel)
  const on = $derived(target ? target.now : programme)
</script>

<svelte:window onkeydown={keys} onpagehide={() => end(play)} />
<svelte:document onfullscreenchange={() => (full = !!document.fullscreenElement)} />

<!-- svelte-ignore a11y_no_static_element_interactions -->
<div class={['player', { idle }]} bind:this={frame} onpointermove={awake} onpointerdown={awake}>
  <!-- svelte-ignore a11y_media_has_caption -->
  <video
    bind:this={el} bind:volume bind:muted playsinline onclick={() => (panel ? (panel = '') : toggle())} ondblclick={fullscreen} ontimeupdate={tick}
    onplay={() => { paused = false; awake() }} onpause={() => { paused = true; idle = false }}
    onwaiting={() => (waiting = true)} onplaying={() => (waiting = false)} oncanplay={() => (waiting = false)}
    onended={() => { if (!play?.live) tune(Number(id)) }}
  ></video>

  {#if error}
    <div class="notice" role="alert"><p>{error}</p><div class="row"><button class="primary" onclick={() => open()}>Try again</button><button onclick={() => (panel = 'channels')}>Channels</button><button onclick={leave}>Go back</button></div></div>
  {:else if waiting && !target}<div class="notice" role="status">Loading…</div>{/if}
  {#if typed}<div class="typed" role="status">{typed}</div>{/if}

  <div class="top">
    <button onclick={leave} aria-label="Back">←</button>
    {#if shown}
      <Logo src={shown.logo} name={shown.name} />
      <div class="title">
        <strong>{shown.number} {shown.name}</strong>
        {#if on}<br /><span>{time(on.start)} to {time(on.stop)} · {on.title}{episode(on) ? ` · ${episode(on)}` : ''}</span>{/if}
      </div>
    {/if}
    {#if said}<p class="said" role="status">{said}</p>{/if}
  </div>

  <div class="bottom">
    <input
      type="range" min={range.start} max={range.end || 1} step="any" value={dragging ?? range.at} aria-label="Position"
      aria-valuetext={play?.live ? (live ? 'Live' : `${clock(behind)} behind live`) : clock(range.at)}
      style:--done="{(((dragging ?? range.at) - range.start) / (range.end - range.start || 1)) * 100}%"
      oninput={(e) => (dragging = Number(e.currentTarget.value))} onchange={(e) => { seek(Number(e.currentTarget.value)); dragging = null }}
    />
    <div class="controls">
      <button onclick={toggle}>{paused ? 'Play' : 'Pause'}</button>
      <button onclick={() => seek(range.at - 10)} aria-label="Back 10 seconds">−10</button>
      <button onclick={() => seek(range.at + 10)} aria-label="Forward 10 seconds">+10</button>
      <button class={['live', { on: live }]} onclick={toLive} disabled={live}>{live ? 'Live' : 'Go live'}</button>
      <span class="time">{play?.live ? (live ? '' : `−${clock(behind)}`) : clock(dragging ?? range.at)}</span>
      <span class="gap"></span>
      <button onclick={() => zap(-1)} aria-label="Previous channel" disabled={list.length < 2}>Ch −</button>
      <button onclick={() => zap(1)} aria-label="Next channel" disabled={list.length < 2}>Ch +</button>
      <button onclick={() => (panel = panel === 'channels' ? '' : 'channels')} aria-expanded={panel === 'channels'}>Channels</button>
      <label class="volume"><span class="sr">Volume</span><input type="range" min="0" max="1" step="0.05" bind:value={volume} style:--done="{volume * 100}%" /></label>
      <button onclick={() => (panel = panel === 'options' ? '' : 'options')} aria-expanded={panel === 'options'}>Options</button>
      <button onclick={fullscreen}>{full ? 'Exit full screen' : 'Full screen'}</button>
    </div>
  </div>

  {#if panel === 'options'}
    <div class="menu stack">
      {#if programme && channel?.catchupDays && play?.live}<button onclick={() => tune(Number(id), programme.id)}>Start {programme.title} from the beginning</button>{/if}
      {#if programme && canRecord() && programme.stop > Date.now()}<button onclick={rec}>Record {programme.title}</button>{/if}
      <label>Quality<select bind:value={height} onchange={() => open()}><option value={0}>Original{play?.height ? `, ${play.height}p` : ''}</option>{#each heights as h (h)}<option value={h}>{h}p</option>{/each}</select></label>
      <p>{play?.reason || 'Playing the original quality.'}</p>
      <p>Keys: ↑ and ↓ change the channel, ← and → move 10 seconds, L goes live, or type a channel number.</p>
    </div>
  {:else if panel === 'channels'}
    <div class="menu list">
      {#each list as c (c.id)}
        <button class="quiet" aria-current={c.id === Number(id) ? 'true' : undefined} onclick={() => tune(c.id)}>
          <Logo src={c.logo} name={c.name} size={44} /><span><strong>{c.number} {c.name}</strong>{#if c.now}<br />{c.now.title}{/if}</span>
        </button>
      {/each}
    </div>
  {/if}
</div>

<style>
  .player { position: fixed; inset: 0; background: #000; color: #fff; color-scheme: dark; --text: #fff; --bg: #1a181b; --raised: rgb(60 56 62 / 0.75); --line: #555; --accent: #ff7a5c; --on-accent: #1d0e09; }
  .player.idle { cursor: none; }
  video { width: 100%; height: 100%; display: block; }
  .top, .bottom { position: absolute; left: 0; right: 0; padding: 16px clamp(12px, 3vw, 32px); transition: opacity 0.2s; }
  .top { top: 0; display: flex; gap: 16px; align-items: center; background: linear-gradient(rgb(0 0 0 / 0.7), transparent); padding-bottom: 40px; }
  .title { min-width: 0; overflow-wrap: anywhere; }
  .said { margin-left: auto; padding: 8px 14px; border-radius: 10px; background: rgb(20 18 21 / 0.9); }
  .bottom { bottom: 0; background: linear-gradient(transparent, rgb(0 0 0 / 0.8)); padding-top: 48px; padding-bottom: max(16px, env(safe-area-inset-bottom)); }
  .idle .top:not(:focus-within), .idle .bottom:not(:focus-within) { opacity: 0; pointer-events: none; }
  .controls { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
  .gap { flex: 1; }
  .live.on { background: none; opacity: 1; }
  .live.on::before { content: ''; width: 9px; height: 9px; border-radius: 50%; background: var(--accent); }
  .time { font-variant-numeric: tabular-nums; padding: 0 4px; }
  .typed { position: absolute; top: 24px; right: 32px; font-size: 3rem; font-weight: 700; z-index: 1; text-shadow: 0 2px 8px #000; }
  .notice { position: absolute; inset: 0; margin: auto; width: fit-content; height: fit-content; max-width: min(90%, 460px); padding: 18px 22px; border-radius: 14px; background: rgb(20 18 21 / 0.9); display: grid; gap: 14px; z-index: 1; }
  .menu { position: absolute; right: clamp(12px, 3vw, 32px); bottom: 130px; width: min(360px, calc(100% - 24px)); max-height: calc(100dvh - 200px); overflow-y: auto; padding: 18px; border-radius: 14px; background: rgb(28 26 29 / 0.97); z-index: 2; }
  .menu p { font-size: 0.875rem; color: #b8b0b6; }
  .menu button { white-space: normal; }
  .menu.list { padding: 8px; }
  .menu.list button { width: 100%; justify-content: flex-start; text-align: left; padding: 8px; font-size: 0.9rem; line-height: 1.3; }
  .menu.list button[aria-current] { background: var(--raised); }
  input[type='range'] { appearance: none; width: 100%; min-height: 32px; padding: 0; border: 0; background: none; cursor: pointer; }
  input[type='range']::-webkit-slider-runnable-track { height: 5px; border-radius: 3px; background: linear-gradient(to right, var(--accent) var(--done), rgb(255 255 255 / 0.3) var(--done)); }
  input[type='range']::-moz-range-track { height: 5px; border-radius: 3px; background: linear-gradient(to right, var(--accent) var(--done), rgb(255 255 255 / 0.3) var(--done)); }
  input[type='range']::-webkit-slider-thumb { appearance: none; width: 16px; height: 16px; margin-top: -5.5px; border-radius: 50%; background: #fff; }
  input[type='range']::-moz-range-thumb { width: 16px; height: 16px; border: 0; border-radius: 50%; background: #fff; }
  .volume { width: 90px; }
  .sr { position: absolute; clip-path: inset(50%); width: 1px; height: 1px; overflow: hidden; }
  @media (max-width: 640px) { .volume { display: none; } .controls button { padding: 0 11px; font-size: 0.9rem; } .menu { bottom: 190px; max-height: calc(100dvh - 260px); } }
</style>
