/** The Android app adds this object to the page. See android/. */
type Bridge = { postMessage(message: string): void }
const bridge = (window as { VideoPlusAndroid?: Bridge }).VideoPlusAndroid

export const inApp = !!bridge
const send = (type: 'play' | 'download', id: number) => bridge?.postMessage(JSON.stringify({ type, id }))
/** For the app's own player, which the page cannot reach. */
export const controlApp = (action: 'pause' | 'resume' | 'stop') => bridge?.postMessage(JSON.stringify({ type: action }))
export const playInApp = (itemId: number) => send('play', itemId)
export const download = (itemId: number) => send('download', itemId)

// The app has its own player, which plays more kinds of files than a web page can.
if (bridge) {
  document.addEventListener('click', (e) => {
    const a = (e.target as Element).closest('a')
    const id = a?.origin === location.origin && a.pathname.match(/^\/watch\/(\d+)$/)?.[1]
    if (!id) return
    e.preventDefault()
    send('play', Number(id))
  }, true)
}
