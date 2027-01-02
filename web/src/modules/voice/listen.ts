import { controlApp, inApp, playInApp } from '../../lib/native'
import { go } from '../../lib/router.svelte'

// Makes this screen do what voice commands ask, for as long as the app is open.
const saved = 'voiceScreen'
let source: EventSource | null = null
let retry = 0

/** The name this screen listens under, or empty when it does not listen. */
export const screenName = () => localStorage.getItem(saved) ?? ''

export function listen(name = screenName()) {
  if (name) localStorage.setItem(saved, name)
  else localStorage.removeItem(saved)
  clearTimeout(retry)
  source?.close()
  source = null
  if (!name) return
  source = new EventSource(`/api/voice/listen?screen=${encodeURIComponent(name)}`)
  source.onmessage = (e) => obey(JSON.parse(e.data))
  // A stream that was refused, such as before signing in, is not retried by the
  // browser.
  source.onerror = () => {
    if (source?.readyState === EventSource.CLOSED) retry = window.setTimeout(() => listen(), 15000)
  }
}

function obey({ action, itemId }: { action: string; itemId: number }) {
  const video = document.querySelector('video')
  if (action === 'play') {
    if (inApp) playInApp(itemId)
    else go(`/watch/${itemId}`)
  } else if (inApp && (action === 'pause' || action === 'resume' || action === 'stop')) controlApp(action)
  else if (action === 'pause') video?.pause()
  else if (action === 'resume') void video?.play().catch(() => {})
  else if (action === 'stop') {
    video?.pause()
    const id = window.location.pathname.match(/^\/watch\/(\d+)$/)?.[1]
    if (id) go(`/item/${id}`, true)
  }
}
