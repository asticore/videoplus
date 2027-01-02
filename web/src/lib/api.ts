// Types mirror the Go structs. The full reference is at /api/openapi.json.

export type Role = 'admin' | 'member' | 'child' | 'guest'
export type User = { id: number; name: string; role: Role; allLibraries: boolean; libraries: number[]; email: string; emailVerified: boolean; twoFactor: boolean; limits: Limits }
export type Limits = {
  maxAge: number; hideUnrated: boolean; blockedGenres: string[] | null; blockedModules: string[] | null; noDownloads: boolean; downloadGb: number; maxHeight: number
}
export type Status = { version: string; needsSetup: boolean; signedIn: boolean; joined: boolean }
export type Folder = { nodeId: number; path: string }
export type Library = {
  id: number; name: string; kind: string; folders: Folder[]
  lastScannedAt: number | null; lastError: string; items: number; page: string; pageName: string; private: boolean
}
export type Item = {
  id: number; libraryId: number; parentId: number | null; type: string; title: string; year: number
  season: number | null; number: number | null; released: string; overview: string; rating: string
  durationMs: number; playable: boolean; extra: Record<string, unknown>; addedAt: number
  parentTitle: string; position: number; length: number; completed: boolean
}
export type Probe = {
  container: string; durationMs: number; bitrate: number
  video: { codec: string; width: number; height: number; bitDepth: number; hdr: boolean } | null
  audio: { index: number; codec: string; channels: number; language: string; title: string; default: boolean }[]
  subtitles: { index: number; codec: string; language: string; title: string; default: boolean; forced: boolean }[]
  chapters: { startMs: number; title: string }[]
}
export type MediaFile = { id: number; name: string; size: number; probe: Probe; location: { nodeId: number; root: string; rel: string } | null }
export type ItemDetail = Item & { children: Item[]; ancestors: Item[]; files: MediaFile[]; genres: string[]; tags: string[]; collections: string[]; sortTitle: string; studios: string[]; people: Person[]; originalTitle: string; tagline: string }
export type Person = { name: string; role: string; character: string }
export type Page = { items: Item[]; total: number }
export type Row = { title: string; libraryId?: number; genre?: string; items: Item[] }
export type Home = { continue: Item[]; nextUp: Item[]; recent: Item[]; libraries: Row[]; genres: Row[] }
export type Count = { value: string; count: number }
export type Filters = { genres: Count[]; years: Count[]; ratings: Count[] }
export type ModuleStatus = { id: string; name: string; description: string; enabled: boolean }

export class ApiError extends Error {
  constructor(message: string, readonly status: number, readonly code = '') { super(message) }
}

let onSignedOut = () => {}
export function whenSignedOut(fn: () => void) { onSignedOut = fn }

/** Calls the server. Failures throw an ApiError whose message can be shown to the person. */
export async function api<T = void>(method: 'GET' | 'POST' | 'PUT' | 'DELETE', path: string, body?: unknown): Promise<T> {
  let res: Response
  try {
    res = await fetch(path, {
      method,
      headers: body === undefined ? undefined : { 'Content-Type': 'application/json' },
      body: body === undefined ? undefined : JSON.stringify(body),
    })
  } catch {
    throw new ApiError('Could not reach the server.', 0)
  }
  if (res.status === 204) return undefined as T
  const data = await res.json().catch(() => null)
  if (res.ok) return data as T
  if (res.status === 401 && path !== '/api/auth/login') onSignedOut()
  throw new ApiError(data?.error ?? `The server answered ${res.status}.`, res.status, data?.code)
}

export const get = <T>(path: string) => api<T>('GET', path)

export function message(e: unknown): string {
  return e instanceof Error ? e.message : String(e)
}
