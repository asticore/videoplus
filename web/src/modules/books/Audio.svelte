<script lang="ts">
  import { fileURL, keeper, type Detail } from './api'

  let { book, failed }: { book: Detail; failed: (e: unknown) => void } = $props()
  // svelte-ignore state_referenced_locally
  const keep = keeper(book.id, failed)
  // svelte-ignore state_referenced_locally
  const tracks = book.tracks
  // svelte-ignore state_referenced_locally
  let part = $state(Math.min(book.position?.part ?? 0, tracks.length - 1))
  // svelte-ignore state_referenced_locally
  let resume = book.position?.offset ?? 0
  let time = $state(0)
  let duration = $state(0)
  let paused = $state(true)
  let rate = $state(Number(localStorage.getItem('books-speed')) || 1)
  let audio = $state<HTMLAudioElement>()
  let play = false

  // Sleep timer: a time of day to stop at, or the end of the current chapter.
  let sleep = $state('')
  let until = 0
  let chapterEnd = 0
  let left = $state(0)

  const chapter = $derived(tracks[part].chapters.filter((c) => c.start <= time + 0.5).at(-1))
  const total = $derived(tracks.reduce((n, t) => n + t.seconds, 0))

  function clock(s: number) {
    s = Math.max(0, Math.floor(s))
    const m = Math.floor(s / 60) % 60, h = Math.floor(s / 3600)
    return `${h ? `${h}:${String(m).padStart(2, '0')}` : m}:${String(s % 60).padStart(2, '0')}`
  }

  function report() {
    const before = tracks.slice(0, part).reduce((n, t) => n + t.seconds, 0)
    // Without FFmpeg the lengths are unknown, so count files.
    const percent = total ? (before + time) / total : (part + (duration ? time / duration : 0)) / tracks.length
    keep.save({ part, offset: time, percent })
  }

  function open(n: number, at = 0, then = !paused) {
    keep.flush()
    part = n
    resume = at
    time = at
    play = then
  }

  function seek(to: number) {
    if (audio) audio.currentTime = Math.max(0, Math.min(to, duration || to))
  }

  function ready() {
    if (!audio) return
    audio.currentTime = resume
    audio.playbackRate = rate
    if (play) audio.play().catch(() => {})
  }

  function tick() {
    if (!audio || audio.readyState === 0) return
    time = audio.currentTime
    if (!paused) report()
    if (sleep === 'chapter' && time >= chapterEnd) stop()
  }

  function ended() {
    time = duration
    report()
    if (sleep === 'chapter') { stop(); if (part + 1 < tracks.length) open(part + 1, 0, false) }
    else if (part + 1 < tracks.length) open(part + 1, 0, true)
    else keep.flush()
  }

  function stop() {
    audio?.pause()
    sleep = ''
    left = 0
  }

  function setSleep(value: string) {
    sleep = value
    left = 0
    if (value === 'chapter') chapterEnd = tracks[part].chapters.find((c) => c.start > time + 1)?.start ?? Infinity
    else if (value) { until = Date.now() + Number(value) * 60_000; left = Number(value) * 60 }
  }

  function speed(value: string) {
    rate = Number(value)
    localStorage.setItem('books-speed', value)
    if (audio) audio.playbackRate = rate
  }

  $effect(() => {
    const timer = setInterval(() => {
      if (!sleep || sleep === 'chapter') return
      left = Math.round((until - Date.now()) / 1000)
      if (left <= 0) stop()
    }, 1000)
    return () => { clearInterval(timer); keep.flush() }
  })

  $effect(() => {
    if (!('mediaSession' in navigator)) return
    navigator.mediaSession.metadata = new MediaMetadata({
      title: chapter?.title || tracks[part].name, artist: book.author, album: book.title,
      artwork: [{ src: `/api/items/${book.id}/image/poster` }],
    })
    navigator.mediaSession.setActionHandler('seekbackward', () => seek(time - 30))
    navigator.mediaSession.setActionHandler('seekforward', () => seek(time + 30))
  })
</script>

<div class="player stack">
  <audio bind:this={audio} src={fileURL(book.id, tracks[part].fileId)} preload="metadata"
    bind:paused bind:duration onloadedmetadata={ready} ontimeupdate={tick} onended={ended}
    onpause={() => { report(); keep.flush() }} onerror={() => failed(new Error('This file cannot be played in this browser.'))}></audio>
  <h2>{chapter?.title || tracks[part].name}</h2>
  <input type="range" aria-label="Position" min="0" max={duration || 0} step="1" value={time} oninput={(e) => seek(Number(e.currentTarget.value))} />
  <p class="row spread muted"><span>{clock(time)}</span><span>−{clock((duration || 0) - time)}</span></p>
  <div class="row center">
    <button onclick={() => seek(time - 30)}>−30 s</button>
    <button class="primary" onclick={() => (paused ? audio?.play() : audio?.pause())}>{paused ? 'Play' : 'Pause'}</button>
    <button onclick={() => seek(time + 30)}>+30 s</button>
  </div>
  <div class="row center">
    <label>Speed
      <select value={String(rate)} onchange={(e) => speed(e.currentTarget.value)}>
        {#each [0.75, 1, 1.25, 1.5, 1.75, 2, 2.5, 3] as r (r)}<option value={String(r)}>{r}×</option>{/each}
      </select>
    </label>
    <label>Sleep timer{left ? ` (${clock(left)})` : ''}
      <select value={sleep} onchange={(e) => setSleep(e.currentTarget.value)}>
        <option value="">Off</option>
        {#each [5, 15, 30, 45, 60] as m (m)}<option value={String(m)}>{m} minutes</option>{/each}
        <option value="chapter">End of chapter</option>
      </select>
    </label>
  </div>
  {#if tracks[part].chapters.length > 1}
    <ul class="list">
      {#each tracks[part].chapters as c, i (i)}
        <li><button class="quiet" aria-current={c === chapter} onclick={() => seek(c.start)}>{c.title || `Chapter ${i + 1}`}</button><span class="muted">{clock(c.start)}</span></li>
      {/each}
    </ul>
  {/if}
  {#if tracks.length > 1}
    <ul class="list">
      {#each tracks as t, i (t.fileId)}
        <li><button class="quiet" aria-current={i === part} onclick={() => open(i, 0, true)}>{t.name}</button><span class="muted">{t.seconds ? clock(t.seconds) : ''}</span></li>
      {/each}
    </ul>
  {/if}
</div>

<style>
  .player { flex: 1; min-height: 0; overflow: auto; padding: 24px 16px; width: 100%; max-width: 640px; margin: 0 auto; }
  h2 { text-align: center; overflow-wrap: anywhere; }
  input[type='range'] { padding: 0; }
  .center { justify-content: center; }
  [aria-current='true'] { color: var(--accent); }
  li button { white-space: normal; text-align: left; }
</style>
