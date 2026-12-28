// Types mirror internal/music/routes.go.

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

const names: Record<string, string> = {
  album: 'Album', ep: 'EP', single: 'Single', live: 'Live', compilation: 'Compilation', soundtrack: 'Soundtrack', remix: 'Remix', 'dj-mix': 'DJ mix',
  'mixtape/street': 'Mixtape', demo: 'Demo', spokenword: 'Spoken word', broadcast: 'Broadcast', other: 'Other',
}
export const kinds = Object.keys(names)
export const kindName = (k: string) => names[k] ?? (k ? k[0].toUpperCase() + k.slice(1) : 'Album')
export type Apps = { set: boolean; password: string }
