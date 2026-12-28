import { ApiError } from './api'

/** Sends a file as the request body. */
export async function upload(path: string, file: File, setupCode = '') {
  const headers: Record<string, string> = { 'Content-Type': 'application/zip' }
  if (setupCode) headers['X-Setup-Code'] = setupCode
  const res = await fetch(path, { method: 'POST', headers, body: file }).catch(() => { throw new ApiError('The file could not be sent.', 0) })
  if (!res.ok) throw new ApiError((await res.json().catch(() => null))?.error ?? `The server answered ${res.status}.`, res.status)
}

/** Waits until the server has started again, and opens it. */
export async function comeBack() {
  await new Promise((r) => setTimeout(r, 2000))
  for (let i = 0; i < 120; i++) {
    const res = await fetch('/api/status').catch(() => null)
    if (res?.ok) { window.location.assign('/'); return }
    await new Promise((r) => setTimeout(r, 1000))
  }
  throw new ApiError('Video Plus did not come back. Reload this page to see what happened.', 0)
}
