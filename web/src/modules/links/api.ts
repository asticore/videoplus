export type Server = { kind: 'plex' | 'jellyfin' | 'emby'; url: string; token: string }
export type Settings = {
  traktId: string
  traktSecret: string
  lastfmKey: string
  lastfmSecret: string
  discord: string
  servers: Server[]
}
export type Saved = Settings & { hasTraktSecret: boolean; hasLastfmSecret: boolean; hasDiscord: boolean }
export type Account = { service: string; name: string; ready: boolean; connected: boolean; error: string }
export type Link = { url: string; code: string }
