import { get, whenSignedOut, type Library, type ModuleStatus, type Status, type User } from './api'

/** State shared by every page. */
export const app = $state({
  status: null as Status | null,
  user: null as User | null,
  libraries: [] as Library[],
  modules: [] as ModuleStatus[],
})

export const isOn = (module: string) => app.modules.some((m) => m.id === module && m.enabled)

/** True unless kinds is given and no library the user sees is one of them. */
export const hasKind = (kinds?: string[]) => !kinds || app.libraries.some((l) => kinds.includes(l.kind))

whenSignedOut(() => { app.user = null })

export async function loadStatus() {
  const status = await get<Status>('/api/status')
  if (status.signedIn) await loadUser()
  app.status = status
}

export async function loadUser() {
  const [user, libraries, modules] = await Promise.all([
    get<User>('/api/me'), get<Library[]>('/api/libraries'), get<ModuleStatus[]>('/api/modules'),
  ])
  Object.assign(app, { user, libraries, modules })
  listen()
}

export async function loadLibraries() { app.libraries = await get<Library[]>('/api/libraries') }

type Update = { type: string; data: any }
const listeners = new Set<(u: Update) => void>()
let source: EventSource | null = null

/** Runs fn for every live update until the returned function is called. */
export function onUpdate(fn: (u: Update) => void) {
  listeners.add(fn)
  return () => { listeners.delete(fn) }
}

function listen() {
  source?.close()
  source = new EventSource('/api/events')
  source.onmessage = (e) => {
    const update = JSON.parse(e.data) as Update
    if (update.type.startsWith('library.')) void loadLibraries().catch(() => {})
    if (update.type === 'modules.changed') void loadUser().catch(() => {})
    for (const fn of listeners) fn(update)
  }
}

export function stopListening() { source?.close(); source = null }
