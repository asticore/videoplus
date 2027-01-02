import { api, type Probe } from './api'

export type Playback = {
  mode: 'direct' | 'hls'; url: string; sessionId: string; startMs: number; durationMs: number
  fileId: number; audioIndex: number | null; height: number; audio: Probe['audio']
  subtitles: { url: string; language: string; title: string; default: boolean; forced: boolean }[]
  chapters: { startMs: number; title: string }[]; reason: string; versions: { fileId: number; name: string }[]
}

const video = document.createElement('video')
const plays = (type: string) => video.canPlayType(type) !== ''

/** What this browser can play, for the server to decide how to send a file. */
export const client = {
  containers: [plays('video/mp4') && 'mp4', plays('video/webm') && 'webm'].filter(Boolean),
  video: [
    plays('video/mp4; codecs="avc1.640028"') && 'h264',
    plays('video/mp4; codecs="hvc1.2.4.L120.B0"') && 'hevc',
    plays('video/webm; codecs="vp9"') && 'vp9',
    plays('video/webm; codecs="vp8"') && 'vp8',
    plays('video/mp4; codecs="av01.0.08M.08"') && 'av1',
  ].filter(Boolean),
  audio: [
    plays('audio/mp4; codecs="mp4a.40.2"') && 'aac',
    plays('audio/mpeg') && 'mp3',
    plays('audio/mp4; codecs="ac-3"') && 'ac3',
    plays('audio/mp4; codecs="ec-3"') && 'eac3',
    plays('audio/webm; codecs="opus"') && 'opus',
    plays('audio/webm; codecs="vorbis"') && 'vorbis',
    plays('audio/mp4; codecs="flac"') && 'flac',
  ].filter(Boolean),
}

export type Choice = { fileId?: number; audioIndex?: number | null; maxHeight?: number; audioDelayMs?: number; small?: boolean }

export function requestPlayback(itemId: string, startMs: number, choice: Choice, replaces: string) {
  return api<Playback>('POST', `/api/items/${itemId}/playback`, { client, startMs: Math.round(startMs), replaces, ...choice })
}

/** Attaches a stream to the element. Returns a function that lets go of it. */
export async function attach(el: HTMLVideoElement, p: Playback, failed: (why: string) => void): Promise<() => void> {
  // Safari plays HLS itself. Others say "maybe" and then fail, so ask for MSE first.
  const { default: Hls } = p.mode === 'hls' ? await import('hls.js/light') : { default: null }
  if (Hls?.isSupported()) {
    const hls = new Hls({ startPosition: 0, maxBufferLength: 40, backBufferLength: 60, manifestLoadingTimeOut: 35000 })
    let recovered = false
    hls.on(Hls.Events.ERROR, (_, e) => {
      if (!e.fatal) return
      if (e.type === Hls.ErrorTypes.MEDIA_ERROR && !recovered) { recovered = true; hls.recoverMediaError(); return }
      void explain(p.url).then(failed)
    })
    // Copied video can start a moment after zero. Nothing plays until the
    // position is inside what has arrived.
    hls.on(Hls.Events.FRAG_BUFFERED, () => {
      if (el.buffered.length && el.currentTime < el.buffered.start(0)) el.currentTime = el.buffered.start(0) + 0.01
    })
    hls.loadSource(p.url)
    hls.attachMedia(el)
    return () => hls.destroy()
  }
  el.src = p.url
  return () => { el.removeAttribute('src'); el.load() }
}

/** The server knows why a stream failed. The browser only says that it did. */
export async function explain(url: string): Promise<string> {
  try {
    const res = await fetch(url, { headers: { Range: 'bytes=0-0' } })
    if (!res.ok) return (await res.json()).error
  } catch { return 'Could not reach the server.' }
  return 'This browser could not play the file.'
}
