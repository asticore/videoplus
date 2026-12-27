// Types mirror internal/arr. The full reference is at /api/openapi.json.

export type Quality = { name: string; source: string; resolution: number; minMb: number; maxMb: number }
export type Kind = { id: string; name: string; one: string; unit: string; single: boolean; qualities: Quality[] }
export type Target = { id: number; name: string; kind: string; roots: string[] }
export type ClientKind = { id: string; name: string; protocol: 'torrent' | 'usenet'; url: string; auth: 'user' | 'password' | 'key' }
export type Overview = {
  kinds: Kind[]; targets: Target[]; clients: ClientKind[]; events: string[]; tags: string[]
  health: { text: string; link: string }[]; ready: boolean; queue: number
}

export type Info = {
  title: string; original: string; year: number; by: string; ids: Record<string, string>; overview: string; status: string
  poster: string; genres: string[]; rating: string; score: number; network: string; runtime: number; series: string
}
export type Lookup = Info & { titleId: number }
export type Title = Info & {
  id: number; kind: string; libraryId: number; root: string; path: string; monitored: boolean; monitorNew: boolean
  profileId: number; tags: string[]; addedAt: number; units: number; have: number; total: number; size: number; itemId: number
}
export type File = { id: number; rel: string; size: number; quality: string; group: string; languages: string[]; formats: string[]; score: number; parts: { rel: string; size: number }[] }
export type Unit = {
  id: number; titleId: number; season: number; number: number; title: string; released: string; overview: string
  monitored: boolean; file: File | null
}
export type TitleDetail = Title & { unitList: Unit[]; folder: string }
export type UnitRow = Unit & { kind: string; titleName: string; label: string; poster: string; what: string; quality: string; queued: boolean }

export type Shown = {
  key: string; title: string; indexer: string; protocol: string; infoUrl: string; size: number; published: number
  seeders: number | null; label: string; formats: string[]; score: number; accepted: boolean
  rejections: { text: string; temporary: boolean }[]; release: { quality: Quality; languages: string[] }
}
export type ShownResults = { releases: Shown[]; problems: { indexer: string; error: string }[] }

export type Pick = { name: string; indexer: string; protocol: string; quality: string; size: number }
export type Grab = {
  id: number; titleId: number; release: Pick; state: string; message: string; size: number; remaining: number; eta: number
  label: string; kind: string; client: string
}
export type QueueView = { downloads: Grab[]; waiting: { id: number; titleId: number; label: string; release: Pick; until: number }[] }
export type Found = { path: string; name: string; size: number; units: number[]; quality: string; problem: string }
export type ImportView = { files: Found[]; error: string; units: Unit[] }

export type HistoryEntry = { id: number; at: number; event: string; titleId: number | null; title: string; name: string; data: Record<string, unknown> }
export type Blocked = { id: number; titleId: number | null; title: string; name: string; indexer: string; reason: string; at: number }
export type Recycled = { id: number; rel: string; size: number; title: string; reason: string; at: number; removedAt: number }

export type Indexer = {
  id: number; name: string; protocol: 'torrent' | 'usenet'; url: string; apiKey: string; categories: number[]; priority: number; enabled: boolean
  rss: boolean; search: boolean; proxy: string; queryLimit: number; grabLimit: number; minSeeders: number; seedRatio: number; seedHours: number; tags: string[]
}
export type Stats = {
  indexerId: number; name: string; searches: number; grabs: number; errors: number; millis: number; until: number; error: string; imported: number; failed: number
}
export type Client = {
  id: number; name: string; kind: string; protocol: string; url: string; username: string; password: string; apiKey: string; category: string
  priority: number; enabled: boolean; removeDone: boolean; removeBad: boolean; paths: { from: string; to: string }[]; tags: string[]
}
export type Step = { name: string; qualities: string[]; allowed: boolean }
export type Profile = {
  id: number; name: string; kind: string; steps: Step[]; upgrades: boolean; cutoff: string; scores: Record<string, number>
  minScore: number; cutoffScore: number; minStep: number; language: string; guide: string
}
export type Condition = { name: string; type: string; value: string; negate: boolean; required: boolean }
export type Format = { id: number; name: string; conditions: Condition[]; inNames: boolean; guide: string }
export type Delay = { id: number; prefer: string; usenet: number; torrent: number; noTop: boolean; tags: string[] }
export type Rule = { id: number; name: string; enabled: boolean; required: string[]; ignored: string[]; indexer: number; tags: string[] }
export type Notifier = {
  id: number; name: string; kind: string; enabled: boolean; events: string[]; url: string; token: string; target: string
  host: string; from: string; username: string; password: string
}
export type Naming = { folder: string; season: string; file: string; daily: string; anime: string }
export type NamingPreview = Naming & { error: string }
export type Settings = {
  rssMinutes: number; hardlinks: boolean; recycleDays: number; fileMode: string; folderMode: string; nfo: boolean; extras: string; minFreeGb: number
  rename: boolean; unmonitor: boolean; propers: boolean; hardcoded: boolean; beforeOut: boolean; retry: boolean; maxAgeDays: number; maxSizeGb: number
  stalledHours: number; naming: Record<string, Naming>; sizes: Record<string, { min: number; max: number }>; tmdb: string; region: string
}

/** Where a problem from the overview is fixed. */
export const fixAt: Record<string, string> = {
  sources: '/settings/arr', downloads: '/settings/arr-1', imports: '/settings/arr-3', libraries: '/settings/libraries',
}

export const words = (l: string[]) => l.join(', ')
export const split = (s: string) => s.split(',').map((x) => x.trim()).filter(Boolean)
export const day = (iso: string) => (iso ? new Date(iso + 'T12:00:00').toLocaleDateString(undefined, { dateStyle: 'medium' }) : 'No date yet')
export const code = (u: { season: number; number: number }) => `S${String(u.season).padStart(2, '0')}E${String(u.number).padStart(2, '0')}`
export function ago(ms: number): string {
  const h = (Date.now() - ms) / 3_600_000
  if (h < 1) return 'less than an hour old'
  if (h < 48) return `${Math.round(h)} hours old`
  return `${Math.round(h / 24)} days old`
}
