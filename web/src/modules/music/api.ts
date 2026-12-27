// Types mirror internal/music/routes.go, and the parts of internal/arr used here.

export type Artist = { id: number; name: string; albums: number; image: boolean }
export type Album = { id: number; title: string; artistId: number; artist: string; year: number; kind: string; image: boolean; matched: boolean }
export type Song = {
  id: number; title: string; artist: string; artistId: number; album: string; albumId: number; disc: number; number: number
  durationMs: number; fileId: number; codec: string; bitrate: number; plays: number; image: boolean
}
export type ArtistPage = { artists: Artist[]; total: number }
export type AlbumPage = { albums: Album[]; total: number }
export type SongPage = { songs: Song[]; total: number }
export type ArtistDetail = Artist & { list: Album[] }
export type AlbumDetail = Album & { released: string; genres: string[]; songs: Song[] }
export type Lyrics = { lines: { at: number; text: string }[]; timed: boolean; from: string }
export type Parts = { url: string; type: string; init: number; parts: { at: number; from: number; to: number }[] }
export type Candidate = { id: string; title: string; artist: string; released: string; kind: string; about: string }
export type Settings = { online: boolean; lyrics: boolean; types: string[] }

export type Followed = {
  id: number; title: string; overview: string; status: string; ids: Record<string, string>; genres: string[]
  monitored: boolean; monitorNew: boolean; profileId: number; units: number; have: number; total: number; itemId: number
}
export type Unit = {
  id: number; title: string; released: string; overview: string; extra: Record<string, string>; monitored: boolean
  file: { quality: string; size: number; parts: unknown[] | null } | null
}
export type FollowDetail = Followed & { unitList: Unit[]; folder: string }
export type Lookup = Followed & { titleId: number }
export type Profile = { id: number; name: string; kind: string }
export type Overview = { targets: { id: number; name: string; kind: string }[]; ready: boolean }
export type Release = {
  key: string; title: string; indexer: string; size: number; seeders: number | null; published: number
  release: { quality: { name: string } }; accepted: boolean; rejections: { text: string }[]; units: number[]
}
export type Queue = { downloads: { id: number; titleId: number; units: number[]; state: string; message: string; size: number; remaining: number }[] }

const names: Record<string, string> = {
  album: 'Album', ep: 'EP', single: 'Single', live: 'Live', compilation: 'Compilation', soundtrack: 'Soundtrack', remix: 'Remix', 'dj-mix': 'DJ mix',
  'mixtape/street': 'Mixtape', demo: 'Demo', spokenword: 'Spoken word', broadcast: 'Broadcast', other: 'Other',
}
export const kinds = Object.keys(names)
export const kindName = (k: string) => names[k] ?? (k ? k[0].toUpperCase() + k.slice(1) : 'Album')
