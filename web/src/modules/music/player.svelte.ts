import { mount } from 'svelte'
import { api, ApiError, get, message } from '../../lib/api'
import type { Parts, Song } from './api'
import Bar from './Bar.svelte'

/** One place in the queue. The same song can be in it twice. */
export type Entry = { song: Song }

/** A song on the timeline of the sound that is being played. */
type Placed = { entry: Entry; start: number; end: number; counted: boolean }

const ahead = 45 // seconds to have ready
const behind = 20 // seconds to keep

declare global {
  interface Window { ManagedMediaSource?: typeof MediaSource }
}
const Source = window.ManagedMediaSource ?? window.MediaSource
const joins = !!Source?.isTypeSupported('audio/mp4; codecs="flac"')

/**
 * Plays a queue without gaps. All songs go into one stream, each right where the
 * one before it ends, so the browser never has to stop and start. Browsers
 * that can't do this get one file at a time.
 */
class Player {
  queue = $state.raw<Entry[]>([])
  index = $state(-1)
  playing = $state(false)
  waiting = $state(false)
  position = $state(0) // seconds in the song
  repeat = $state<'off' | 'all' | 'one'>('off')
  shuffled = $state(false)
  volume = $state(1)
  error = $state('')

  readonly entry = $derived(this.queue[this.index] as Entry | undefined)
  readonly song = $derived(this.entry?.song)
  readonly duration = $derived((this.song?.durationMs ?? 0) / 1000)

  private audio = new Audio()
  private inOrder: Entry[] = []
  private placed: Placed[] = []
  private run = 0 // a new number stops the work of the one before
  private wake = () => {}
  private failures = 0
  private url = ''

  constructor() {
    const a = this.audio
    a.preload = 'auto'
    a.disableRemotePlayback = true // needed for ManagedMediaSource
    a.addEventListener('timeupdate', () => this.tick())
    a.addEventListener('playing', () => { this.playing = true; this.waiting = false; if (!joins) this.failures = 0 })
    a.addEventListener('waiting', () => { this.waiting = true; this.wake() })
    a.addEventListener('pause', () => { if (!a.ended) this.playing = false })
    a.addEventListener('ended', () => this.ended())
    a.addEventListener('error', () => { if (a.src && a.error) void this.failed(this.entry, 'This song could not be played.') })
    // Only one thing plays at a time.
    document.addEventListener('play', (e) => { if (e.target !== a) this.pause() }, true)
    this.volume = Number(localStorage.getItem('music.volume') ?? 1)
    a.volume = this.volume
    this.keys()
  }

  play(songs: Song[], at = 0, shuffle = false) {
    if (!songs.length) return
    this.inOrder = songs.map((song) => ({ song }))
    this.shuffled = shuffle
    this.failures = 0
    if (shuffle) {
      this.queue = mix(this.inOrder)
      this.start(0)
    } else {
      this.queue = this.inOrder
      this.start(at)
    }
  }

  add(songs: Song[], next: boolean) {
    if (!this.queue.length) return this.play(songs)
    const more = songs.map((song) => ({ song }))
    const at = next ? this.index + 1 : this.queue.length
    this.queue = insert(this.queue, at, more)
    const after = next && this.entry ? this.inOrder.indexOf(this.entry) + 1 : this.inOrder.length
    this.inOrder = insert(this.inOrder, after, more)
    this.changed()
  }

  remove(entry: Entry) {
    if (entry === this.entry) return
    const now = this.entry
    this.queue = this.queue.filter((e) => e !== entry)
    this.inOrder = this.inOrder.filter((e) => e !== entry)
    this.index = this.queue.indexOf(now!)
    this.changed()
  }

  toggle() { if (this.playing) this.pause(); else this.resume() }
  pause() { this.audio.pause(); this.playing = false }
  resume() {
    if (!this.entry) return
    if (!this.placed.length || this.audio.ended) return this.start(this.index)
    void this.audio.play().catch(() => (this.playing = false))
  }

  next() {
    const n = this.after(this.index, true)
    if (n < 0) return
    // The next song may be on the timeline already.
    const p = this.placed[this.placed.findIndex((x) => x.entry === this.entry) + 1]
    if (p && p.entry === this.queue[n] && this.has(p.start + 0.01)) {
      this.audio.currentTime = p.start
      this.tick()
      if (!this.playing) this.resume()
    } else this.start(n)
  }
  previous() {
    if (this.position > 4 || this.index === 0 && this.repeat !== 'all') return this.seek(0)
    this.start((this.index - 1 + this.queue.length) % this.queue.length)
  }
  jump(entry: Entry) { this.start(this.queue.indexOf(entry)) }

  seek(sec: number) {
    const p = this.current()
    sec = Math.max(0, Math.min(sec, this.duration - 0.2))
    if (p && this.has(p.start + sec)) {
      this.audio.currentTime = p.start + sec
      this.position = sec
      this.wake()
    } else this.start(this.index, sec, this.playing)
  }

  shuffle() {
    const now = this.entry
    this.shuffled = !this.shuffled
    if (this.shuffled) {
      this.queue = [...(now ? [now] : []), ...mix(this.inOrder.filter((e) => e !== now))]
    } else this.queue = this.inOrder
    this.index = now ? this.queue.indexOf(now) : -1
    this.changed()
  }
  cycle() {
    this.repeat = this.repeat === 'off' ? 'all' : this.repeat === 'all' ? 'one' : 'off'
    this.changed()
  }
  setVolume(v: number) {
    this.volume = this.audio.volume = v
    localStorage.setItem('music.volume', String(v))
  }

  stop() {
    this.run++
    this.wake()
    this.audio.pause()
    this.audio.removeAttribute('src')
    this.audio.load()
    this.placed = []
    this.queue = this.inOrder = []
    this.index = -1
    this.playing = this.waiting = false
    this.position = 0
    this.error = ''
  }

  /** The index that follows, or -1 at the end. */
  private after(i: number, asked = false): number {
    if (this.repeat === 'one' && !asked) return i
    if (i + 1 < this.queue.length) return i + 1
    return this.repeat !== 'off' && this.queue.length ? 0 : -1
  }
  private current() { return this.placed.find((p) => p.entry === this.entry && this.audio.currentTime < p.end + 0.05) ?? this.placed.find((p) => p.entry === this.entry) }
  private has(t: number) {
    const b = this.audio.buffered
    for (let i = 0; i < b.length; i++) if (t >= b.start(i) && t < b.end(i)) return true
    return false
  }

  private start(index: number, from = 0, go = true) {
    const run = ++this.run
    this.wake()
    this.index = index
    this.position = from
    this.placed = []
    this.error = ''
    this.waiting = go
    const entry = this.entry
    if (!entry) return
    if (this.url) URL.revokeObjectURL(this.url)
    this.url = ''
    this.describe()
    if (joins) {
      const media = new Source!()
      this.audio.src = this.url = URL.createObjectURL(media)
      media.addEventListener('sourceopen', () => void this.feed(run, media, entry, from), { once: true })
    } else {
      this.placed = [{ entry, start: 0, end: Infinity, counted: false }]
      this.audio.src = `/api/music/files/${entry.song.fileId}/audio`
      if (from) this.audio.currentTime = from
    }
    if (go) void this.audio.play().catch((e) => { if (run === this.run && e.name === 'NotAllowedError') this.playing = this.waiting = false })
  }

  /** Fills the stream, a little ahead of what is heard. */
  private async feed(run: number, media: MediaSource, entry: Entry, from: number) {
    const buffer = media.addSourceBuffer('audio/mp4; codecs="flac"')
    const idle = () => new Promise<void>((done, fail) => {
      if (!buffer.updating) return done()
      buffer.addEventListener('updateend', () => done(), { once: true })
      buffer.addEventListener('error', () => fail(new Error('This song could not be played.')), { once: true })
    })
    const active = () => run === this.run && media.readyState !== 'closed'
    const end = () => (buffer.buffered.length ? buffer.buffered.end(buffer.buffered.length - 1) : 0)
    const tidy = async (until: number) => {
      if (buffer.buffered.length && buffer.buffered.start(0) < until - 1) { buffer.remove(0, until); await idle() }
    }
    const append = async (data: ArrayBuffer) => {
      for (;;) {
        await idle()
        if (!active()) return
        try { buffer.appendBuffer(data); return await idle() } catch (e) {
          if (!(e instanceof DOMException) || e.name !== 'QuotaExceededError') throw e
          await tidy(this.audio.currentTime - 2)
          await this.rest(1000)
        }
      }
    }

    let next: Entry | undefined = entry
    while (next && active()) {
      const now: Entry = next
      // What went wrong before is kept off the timeline.
      const placed: Placed = { entry: now, start: end(), end: Infinity, counted: false }
      try {
        const info = await get<Parts>(`/api/music/files/${now.song.fileId}/parts`)
        if (!active()) return
        let i = from ? Math.max(0, lastWhere(info.parts, (p) => p.at <= from)) : 0
        const head = await bytes(info.url, 0, info.init - 1)
        await append(head)
        if (!active()) return
        buffer.timestampOffset = placed.start
        this.placed = [...this.placed, placed]
        while (i < info.parts.length) {
          if (!active()) return
          if (this.stale(now)) break
          if (end() - this.audio.currentTime > ahead && buffer.buffered.length) { await this.rest(2000); await idle(); await tidy(this.audio.currentTime - behind); continue }
          const last = Math.min(i + 2, info.parts.length - 1)
          await append(await bytes(info.url, info.parts[i].from, info.parts[last].to))
          if (!active()) return
          if (from) { this.audio.currentTime = from; from = 0 }
          i = last + 1
        }
        placed.end = end()
        this.failures = 0
      } catch (e) {
        if (!active()) return
        from = 0
        const heard = now === this.entry
        const begun = this.placed.includes(placed)
        if (heard && begun || ++this.failures >= Math.min(4, this.queue.length)) {
          this.error = `${now.song.title}: ${message(e)}`
          if (heard || begun) { this.pause(); this.waiting = false; this.placed = []; return }
        }
        if (begun) {
          this.placed = this.placed.filter((p) => p !== placed)
          await idle()
          buffer.remove(placed.start, Infinity)
          await idle()
        }
        if (heard) {
          const n = this.after(this.index, true)
          if (n < 0 || this.failures >= Math.min(4, this.queue.length)) { this.pause(); this.waiting = false; return }
          this.index = n
          this.describe()
          next = this.entry
        }
        this.remove(now)
        this.error = `${now.song.title} was skipped. ${message(e)}`
        if (heard) continue
      }

      // What comes next is only chosen when it is needed, since the queue can change.
      for (;;) {
        if (!active()) return
        await idle()
        const kept = this.placed.findIndex((p) => this.stale(p.entry))
        if (kept > 0) { // cut off what was planned before the queue changed
          this.placed = this.placed.slice(0, kept)
          buffer.remove(this.placed[kept - 1].end, Infinity)
          await idle()
        }
        const tail: Entry | undefined = this.placed.at(-1)?.entry ?? now
        const n = this.after(this.queue.indexOf(tail))
        next = this.queue[n]
        const left = end() - this.audio.currentTime
        if (next && left < ahead) break
        if (!next && media.readyState === 'open') media.endOfStream()
        await this.rest(2000)
        if (active()) await tidy(this.audio.currentTime - behind)
      }
    }
  }

  /** Whether a song on the timeline is no longer the one that should follow. */
  private stale(entry: Entry): boolean {
    let i = this.placed.findIndex((p) => p === this.current())
    if (i < 0) return false
    let at = this.index
    for (; i < this.placed.length; i++) {
      if (this.placed[i].entry !== this.queue[at]) return this.placed.slice(i).some((p) => p.entry === entry)
      at = this.after(at)
    }
    return false
  }
  private changed() { this.wake() }
  private rest(ms: number) { return new Promise<void>((done) => { const t = setTimeout(done, ms); this.wake = () => { clearTimeout(t); done() } }) }

  private tick() {
    const t = this.audio.currentTime
    const p = this.placed[lastWhere(this.placed, (x) => t >= x.start - 0.001)] ?? this.placed[0]
    if (!p) return
    if (p.entry !== this.entry) {
      const i = this.queue.indexOf(p.entry)
      if (i >= 0) { this.index = i; this.describe() }
    }
    this.position = Math.max(0, t - p.start)
    if (!p.counted && this.position > Math.min(240, this.duration / 2)) {
      p.counted = true
      void api('POST', `/api/music/songs/${p.entry.song.id}/played`).catch(() => {}) // only a counter
    }
    if ('mediaSession' in navigator && this.duration) navigator.mediaSession.setPositionState({ duration: this.duration, position: Math.min(this.position, this.duration) })
  }

  private ended() {
    if (!joins) {
      const n = this.after(this.index)
      if (n >= 0) return this.start(n)
    }
    this.playing = this.waiting = false
    this.position = 0
    this.placed = []
    this.run++
    this.wake()
  }

  private failed(entry: Entry | undefined, why: string) {
    if (!entry) return
    const n = this.after(this.index, true)
    if (n < 0 || ++this.failures >= Math.min(4, this.queue.length)) { this.waiting = this.playing = false; this.error = why; return }
    this.start(n)
    this.error = `${entry.song.title}: ${why}`
  }

  private describe() {
    const s = this.song
    if (!s || !('mediaSession' in navigator)) return
    navigator.mediaSession.metadata = new MediaMetadata({ title: s.title, artist: s.artist, album: s.album, artwork: s.image ? [{ src: `/api/items/${s.albumId}/image/poster` }] : [] })
  }
  private keys() {
    if (!('mediaSession' in navigator)) return
    const on = navigator.mediaSession.setActionHandler.bind(navigator.mediaSession)
    on('play', () => this.resume())
    on('pause', () => this.pause())
    on('nexttrack', () => this.next())
    on('previoustrack', () => this.previous())
    on('seekto', (d) => this.seek(d.seekTime ?? 0))
  }
}

/** Reads a part of a file. A short loss of the network goes unnoticed. */
async function bytes(url: string, from: number, to: number): Promise<ArrayBuffer> {
  for (let tries = 1; ; tries++) {
    try {
      const res = await fetch(url, { headers: { Range: `bytes=${from}-${to}` } })
      if (res.status === 206) return await res.arrayBuffer()
      if (res.status < 500 || tries > 3) throw new ApiError(`The server answered ${res.status}.`, res.status)
    } catch (e) {
      if (e instanceof ApiError) throw e
      if (tries > 3) throw new ApiError('Could not reach the server.', 0)
    }
    await new Promise((done) => setTimeout(done, tries * 1500))
  }
}

const insert = <T>(list: T[], at: number, more: T[]) => [...list.slice(0, at), ...more, ...list.slice(at)]

/** The index of the last one that fits, or -1. */
export function lastWhere<T>(list: T[], fits: (x: T) => boolean): number {
  let i = list.length - 1
  while (i >= 0 && !fits(list[i])) i--
  return i
}

function mix<T>(list: T[]): T[] {
  const out = [...list]
  for (let i = out.length - 1; i > 0; i--) {
    const j = Math.floor(Math.random() * (i + 1));
    [out[i], out[j]] = [out[j], out[i]]
  }
  return out
}

export const player = new Player()
mount(Bar, { target: document.body })
