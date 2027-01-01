// Types mirror internal/arr. The full reference is at /api/openapi.json.
import { bytes } from '../../lib/format'

export type Quality = { name: string; source: string; resolution: number; minMb: number; maxMb: number }
export type Kind = { id: string; name: string; one: string; unit: string; single: boolean; qualities: Quality[] }
export type Target = { id: number; name: string; kind: string; roots: string[] }
export type ClientKind = { id: string; name: string; protocol: 'torrent' | 'usenet'; url: string; auth: 'user' | 'password' | 'key' | 'folder' | 'none' }
export type Overview = {
  kinds: Kind[]; targets: Target[]; clients: ClientKind[]; events: string[]; tags: string[]
  health: { text: string; link: string }[]; ready: boolean; queue: number
}

export type Info = {
  title: string; original: string; year: number; by: string; ids: Record<string, string>; overview: string; status: string
  poster: string; genres: string[]; rating: string; score: number; network: string; runtime: number; series: string
  language: string; released: string; cinema: string; digital: string; physical: string; set: string; setId: string; extra?: Record<string, string>
}
export type Lookup = Info & { titleId: number }
export type Title = Info & {
  id: number; kind: string; libraryId: number; root: string; path: string; monitored: boolean; monitorNew: boolean
  profileId: number; tags: string[]; addedAt: number; refreshedAt: number; units: number; have: number; total: number; size: number; itemId: number
  flat: boolean; available: string
}
/** A title in the list, with what the list is sorted and filtered by. */
export type TitleRow = Title & {
  seasons: number; files: number; next: string; previous: string; below: number; copies: number; twin: boolean; qualities: string[]; groups: string[]
}
export type FilterRule = { field: string; is: string; value: string }
export type Filter = { id: number; name: string; any: boolean; rules: FilterRule[] }
export type AutoTag = { id: number; tag: string; any: boolean; remove: boolean; rules: FilterRule[] }
export type TagUse = { tag: string; titles: number; other: number }
export type Loose = {
  id: number; kind: string; libraryId: number; title: string; year: number; ids: Record<string, string>; matched: boolean
  files: number; size: number; root: string; path: string; titleId: number; addedAt: number
}
export type RootFolder = { libraryId: number; library: string; kind: string; root: string; free: number; titles: number; size: number; ok: boolean }
export type Collection = { id: string; name: string; titles: number[]; have: number; poster: string; listId: number }
export type CollectionPart = Info & { titleId: number; have: boolean }
export type Parsed = {
  release: { title: string; year: number; seasons: number[] | null; episodes: number[] | null; quality: Quality; languages: string[]; group: string; edition: string }
  kind: string; titleId: number; label: string; formats: string[]; score: number
}
export type Media = { resolution: number; video: string; bits: number; hdr: string[] | null; audio: string; channels: string; languages: string[] | null; subtitles: string[] | null; duration: number }
export type File = {
  id: number; root: string; rel: string; size: number; quality: string; revision: number; group: string; edition: string; languages: string[]; formats: string[]; score: number
  parts: { rel: string; size: number }[]; media: Media; addedAt: number
}
export type Unit = {
  id: number; titleId: number; season: number; number: number; title: string; released: string; overview: string
  monitored: boolean; file: File | null
}
export type TitleDetail = Title & { unitList: Unit[]; folder: string }
export type UnitRow = Unit & { kind: string; titleName: string; label: string; poster: string; what: string; quality: string; queued: boolean }

export type Shown = {
  key: string; title: string; indexer: string; protocol: string; infoUrl: string; size: number; published: number
  seeders: number | null; label: string; formats: string[]; score: number; accepted: boolean
  rejections: { text: string; temporary: boolean }[]; release: { quality: Quality; languages: string[]; group: string; pack: boolean }
}
export type ShownResults = { releases: Shown[]; problems: { indexer: string; error: string }[] }

export type Pick = { name: string; indexer: string; protocol: string; quality: string; size: number }
export type Grab = {
  id: number; titleId: number; release: Pick; state: string; message: string; size: number; remaining: number; eta: number
  label: string; kind: string; client: string
}
export type QueueView = { downloads: Grab[]; waiting: { id: number; titleId: number; label: string; release: Pick; until: number }[] }

// Downloads (Queue.svelte, Transfer.svelte and AddDownload.svelte)
export type Speed = { down: number; up: number }
export type Transfer = {
  id: string; name: string; state: string; size: number; left: number; speed: number; eta: number; path: string; message: string; ratio: number
  up: number; seeds: number; peers: number; place: number; addedAt: number; clientId: number; label: string; grab: Grab | null
}
export type Program = {
  id: number; name: string; kind: string; protocol: string; can: string[]; error: string
  status: { down: number; up: number; limit: Speed; free: number }
}
export type DownloadsView = { programs: Program[]; downloads: Transfer[]; waiting: QueueView['waiting'] }
export type TransferOptions = Speed & { ratio: number; hours: number; sequential: boolean }
export type TransferDetail = {
  files: { index: number; name: string; size: number; done: number; priority: number }[]
  peers: { address: string; client: string; done: number; down: number; up: number }[]
  trackers: { host: string; message: string }[]; options: TransferOptions
}
export type DownloadSettings = { watch: string; to: string; library: number; refuse: string; minAge: number }
export type EngineOptions = {
  limit: Speed; scheduled: boolean; other: Speed; from: number; to: number; days: number[]; active: number; ratio: number; hours: number
  connections: number; endsFirst: boolean; port: number; dht: boolean; pex: boolean; forward: boolean; encryption: string
}

// Searching for anything (Search.svelte) and the sources (Sources.svelte)
export type Hit = {
  key: string; title: string; indexerId: number; indexer: string; protocol: string; infoUrl: string; size: number; published: number; categories: number[]
  seeders: number | null; peers: number | null; grabs: number; freeleech: boolean
  kind: string; quality: string; titleId: number; label: string; score: number; problems: string[]
}
export type Hits = { releases: Hit[]; problems: { indexer: string; error: string }[] }
export type Coverage = { kind: string; name: string; libraries: number; sources: string[] }
export type Offered = { id: string; name: string; protocol: string; kinds: string[]; added: boolean }
export type Asked = { at: number; action: string; ok: boolean; millis: number; results: number }

export type Found = { path: string; name: string; size: number; units: number[]; quality: string; problem: string }
export type ImportView = { files: Found[]; error: string; units: Unit[] }

export type HistoryEntry = { id: number; at: number; event: string; titleId: number | null; title: string; name: string; data: Record<string, unknown> }
export type Blocked = { id: number; titleId: number | null; title: string; name: string; indexer: string; reason: string; at: number }
export type Recycled = { id: number; rel: string; size: number; title: string; reason: string; at: number }

export type Indexer = {
  id: number; name: string; protocol: 'torrent' | 'usenet'; url: string; apiKey: string; categories: number[]; priority: number; enabled: boolean
  rss: boolean; search: boolean; proxy: string; queryLimit: number; grabLimit: number; minSeeders: number; seedRatio: number; seedHours: number; tags: string[]
  kind: '' | 'feed' | 'archive'; cookie: string; extra: string; kinds: string[]; freeleech: boolean; clientId: number; packRatio: number; packHours: number
}
export type Stats = {
  indexerId: number; name: string; searches: number; grabs: number; errors: number; millis: number; until: number; error: string; imported: number; failed: number
}
export type Client = {
  id: number; name: string; kind: string; protocol: string; url: string; username: string; password: string; apiKey: string; category: string; folder: string
  priority: number; enabled: boolean; removeDone: boolean; removeBad: boolean; paths: { from: string; to: string }[]; tags: string[]; paused: boolean; watch: string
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
export type Naming = { folder: string; season: string; file: string; daily: string; anime: string; specials: string; colon: string; several: string; strip: boolean }
export type NamingPreview = { folder: string; season: string; file: string; daily: string; anime: string; several: string; error: string }
export type Settings = {
  rssMinutes: number; hardlinks: boolean; fileMode: string; folderMode: string; nfo: boolean; extras: string; minFreeGb: number
  rename: boolean; unmonitor: boolean; propers: boolean; hardcoded: boolean; beforeOut: boolean; retry: boolean; maxAgeDays: number; maxSizeGb: number
  stalledHours: number; naming: Record<string, Naming>; sizes: Record<string, { min: number; max: number }>; tmdb: string; region: string
}

// Requests (Requests.svelte and RequestLimits.svelte)
export type Discovered = Info & { released: string; kind: string; state: string; itemId: number }
export type DiscoverPage = { titles: Discovered[]; pages: number }
export type SeasonState = { number: number; units: number; have: number; coming: boolean }
export type DiscoverDetail = Discovered & { seasons: SeasonState[] }
export type RequestLimit = { allowed: boolean; auto: boolean; limits: Record<string, number> }
export type PersonLimit = { userId: number; name: string; role: string; own: boolean; limit: RequestLimit | null }
export type RequestSettings = { general: RequestLimit; people: PersonLimit[] }
export type RequestHome = { kinds: Kind[]; limit: RequestLimit; left: Record<string, number>; discover: boolean }
export type TitleRequest = {
  id: number; userId: number; user: string; kind: string; info: Info; seasons: number[]; status: string; answer: string
  titleId: number | null; createdAt: number; units: number; have: number; itemId: number
}

// Sorting (Sort.svelte)
export type SortRow = { source: string; target: string; kind: string; label: string; size: number; problem: string; sure: boolean; season: number }
export type SortPlan = { id: string; how: string; rows: SortRow[] }
export type SortBatch = { id: number; files: number; undone: boolean }

// Subtitles of a title (TitleSubtitles.svelte)
export type HadSubtitle = { id: number; language: string; name: string; score: number; shift: number; inside: boolean }
export type FileSubtitles = { fileId: number; label: string; have: HadSubtitle[]; missing: string[] }
export type FoundSubtitle = { ref: string; language: string; name: string; score: number; hearing: boolean; forced: boolean; machine: boolean; uses: number }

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

// Lists, cleanup rules, subtitles, moves and TRaSH Guides. Mirror internal/arr.
export type ImportList = {
  id: number; name: string; enabled: boolean; source: string; address: string; key: string; csv: string; kind: string
  libraryId: number; profileId: number; monitor: string; search: boolean; tags: string[]; lastRun: number; lastError: string; lastCount: number
}
export type Excluded = { kind: string; title: string; at: number }
export type CleanupIf = { field: string; value: string }
export type CleanupRule = { id: number; name: string; enabled: boolean; kind: string; conditions: CleanupIf[]; action: string; days: number }
export type Leaving = {
  titleId: number; title: string; kind: string; poster: string; size: number; why: string; ruleId: number; rule: string; action: string; at: number; keep: boolean
}
export type SubtitleSettings = {
  enabled: boolean; languages: string[]; username: string; password: string; apiKey: string; inside: boolean; skipAudio: boolean
  hearing: string; minScore: number; sync: boolean; upgradeDays: number
}
export type MoveFrom = { url: string; apiKey: string }
export type MovePart = { id: string; name: string; count: number }
export type MoveFolder = { from: string; to: string }
export type MovePlan = { id: string; app: string; version: string; parts: MovePart[]; folders: MoveFolder[]; targets: string[]; kind: string; notes: string[] }
export type MoveRun = { id: string; parts: string[]; folders: MoveFolder[]; search: boolean }
export type WatchedFrom = { server: string; url: string; token: string }
export type TheirPerson = { id: string; name: string; suggest: number }
export type WatchedPlan = { id: string; people: TheirPerson[]; videos: number; matched: number; collections: number; notes: string[] }
export type PersonMap = { from: string; to: number; name: string; password: string }
export type WatchedRun = { id: string; people: PersonMap[]; history: boolean; ratings: boolean; collections: boolean }
export type GuideProfile = { id: string; kind: string; name: string; about: string; profileId: number }

export const speed = (n: number) => `${bytes(n)}/s`
/** The downloads page lets a person choose where something goes: a library folder, or nowhere. */
export function places(targets: Target[]): { id: string; name: string; kind: string; library: number; root: string }[] {
  return [
    ...targets.flatMap((t) => t.roots.map((root) => ({ id: `${t.id} ${root}`, name: t.roots.length > 1 ? `${t.name} (${root})` : t.name, kind: t.kind, library: t.id, root }))),
    { id: 'other', name: 'No library. It stays in the download folder', kind: 'other', library: 0, root: '' },
  ]
}
