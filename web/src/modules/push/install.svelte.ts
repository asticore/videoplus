// This runs when the app starts, because the browser offers installing only once.

type InstallPrompt = Event & { prompt(): Promise<unknown> }

export const install = $state({ prompt: null as InstallPrompt | null })

window.addEventListener('beforeinstallprompt', (e) => {
  e.preventDefault()
  install.prompt = e as InstallPrompt
})
window.addEventListener('appinstalled', () => { install.prompt = null })

// Only secure pages (HTTPS or localhost) have service workers.
if ('serviceWorker' in navigator) void navigator.serviceWorker.register('/sw.js').catch(() => {})
