import { api } from '../../lib/api'

export type Photo = {
  id: number; takenAt: number; width: number; height: number; video: boolean; live: boolean; raw: boolean
  durationMs: number; color: string; favorite: boolean; state: number; version: string
}
export type PhotoPage = { items: Photo[]; total: number }
export type Month = { month: string; count: number }
export type Face = { id: number; personId: number | null; name: string; x: number; y: number; w: number; h: number }
export type Named = { id: number; name: string }
export type Detail = Photo & {
  name: string; path: string; size: number; library: string
  exif: { make?: string; model?: string; lens?: string; exposure?: string; aperture?: number; iso?: number; focal?: number }
  lat: number | null; lon: number | null; country: string; city: string; description: string; words: string
  tags: string[]; faces: Face[]; albums: Named[]; canChange: boolean; canPlay: boolean
}
export type Filter = { from?: string; to?: string; people?: number[]; country?: string; city?: string; type?: string; text?: string; favorite?: boolean; tag?: string }
export type Member = Named & { canAdd: boolean }
export type Album = {
  id: number; name: string; ownerId: number; owner: string; mine: boolean; canAdd: boolean; rule: Filter | null
  count: number; cover: Photo | null; members: Member[]; createdAt: number
}
export type Person = { id: number; name: string; hidden: boolean; count: number; face: number; canChange: boolean }
export type Place = { country: string; name: string; city: string; count: number; cover: number }
export type Space = { id: number; name: string; mine: boolean; owner: string; count: number; canChange: boolean; partners: number[] }
export type Progress = { stage: '' | 'reading' | 'checking' | 'ai'; done: number; total: number }
export type MapSource = { kind: 'builtin' | 'openfreemap' | 'custom'; url: string; credit: string }
export type Spot = { lat: number; lon: number; count: number; cover: number; version: string; south: number; west: number; north: number; east: number }

export const thumb = (p: { id: number; version?: string }, size: 'small' | 'large' = 'small') =>
  `/api/photos/items/${p.id}/thumb/${size}${p.version ? `?v=${encodeURIComponent(p.version)}` : ''}`

// Dates are the camera's clock written as UTC, so they are also read as UTC.
export const day = (ms: number) => new Date(ms).toLocaleDateString(undefined, { timeZone: 'UTC', dateStyle: 'full' })
export const time = (ms: number) => new Date(ms).toLocaleTimeString(undefined, { timeZone: 'UTC', timeStyle: 'short' })
export const monthName = (m: string) => new Date(m + '-01T00:00:00Z').toLocaleDateString(undefined, { timeZone: 'UTC', month: 'long', year: 'numeric' })
export const plural = (n: number, one: string, many = one + 's') => `${n.toLocaleString()} ${n === 1 ? one : many}`
export const country = (code: string) => {
  try { return new Intl.DisplayNames(undefined, { type: 'region' }).of(code) ?? code } catch { return code }
}
export const label = (p: Photo) => `${p.video ? 'Video' : 'Photo'} from ${day(p.takenAt)}, ${time(p.takenAt)}`

export const favorite = (ids: number[], on: boolean) => api('PUT', '/api/photos/items', { ids, favorite: on })
export const bin = (ids: number[]) => api('POST', '/api/photos/trash', { ids })
export const restore = (ids: number[]) => api('POST', '/api/photos/trash/restore', { ids })

const stages = { reading: 'Reading new photos', checking: 'Looking for copies', ai: 'AI is looking at photos' }
export const progress = (p: Progress) => (p.stage ? `${stages[p.stage]}: ${p.done.toLocaleString()} of ${p.total.toLocaleString()}` : '')
