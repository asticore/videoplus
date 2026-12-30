import { api, get } from '../../lib/api'
import { app } from '../../lib/app.svelte'

export type Group = { id: number; name: string; channels: number; hidden: boolean; kids: boolean }
export type Programme = {
  id: number; start: number; stop: number; title: string; subtitle: string; description: string
  category: string; season: number; episode: number; repeat: boolean
}
export type Channel = {
  id: number; name: string; number: string; groupId: number; group: string; logo: string; catchupDays: number
  working: boolean; country: string; languages: string[]; now: Programme | null; next: Programme | null; hidden: boolean; guide: string; guideManual: boolean; streams: number
}
export type Address = { id: number; name: string; source: string; sourceId: number; missing: boolean; fails: number; error: string; triedAt: number }
export type ChannelDetail = Channel & { addresses: Address[] }
export type Listing = Programme & { channelId: number; channel: string }
export type Source = {
  id: number; name: string; kind: Kind; server: string; username: string; userAgent: string; guideUrl: boolean
  maxStreams: number; foundMax: number; inUse: number; expiresAt: number; channels: number; dead: number; skipped: number; pickGroups: boolean
  checkedAt: number; error: string; guideAt: number; guideError: string; checking: { done: number; total: number } | null
}
export type Kind = 'm3u' | 'file' | 'xtream' | 'hdhomerun' | 'xmltv'
export type Play = { sessionId: string; url: string; live: boolean; height: number; reason: string; programme: Programme | null }
export type Recording = Omit<Programme, 'category' | 'repeat'> & {
  ruleId: number; channelId: number; channel: string; padBefore: number; padAfter: number; error: string; itemId: number; conflict: boolean
  status: 'scheduled' | 'recording' | 'saving' | 'done' | 'failed' | 'cancelled' | 'trashed'
}
export type RuleInput = {
  title: string; match: 'exact' | 'contains'; words: string; category: string; channelId: number; groupId: number; country: string; newOnly: boolean
  days: number; from: number; to: number; zone: string; padBefore: number | null; padAfter: number | null
}
export type Rule = RuleInput & { id: number; channel: string }
export type Facet = { code: string; channels: number }
export type Filters = { countries: Facet[]; languages: Facet[]; guide: number; noGuide: number }
export type Recordings = { ready: boolean; recordings: Recording[]; rules: Rule[] }
export type Settings = { rewindMinutes: number; folder: string; padBefore: number; padAfter: number; markAds: boolean; nightlyCheck: boolean; autoUpdate: boolean; libraryId: number }
export type Link = {
  id: number; name: string; token: string; mode: 'relay' | 'addresses'; logins: boolean; everything: boolean
  groups: number[]; channels: number[]; maxStreams: number; count: number; inUse: number; private: number; local: number; needsLogin: boolean
}

export const time = (ms: number) => new Date(ms).toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' })
export const day = (ms: number) => {
  const d = new Date(ms), days = Math.round((d.setHours(0, 0, 0, 0) - new Date().setHours(0, 0, 0, 0)) / 86400_000)
  return days === 0 ? 'Today' : days === 1 ? 'Tomorrow' : days === -1 ? 'Yesterday' : new Date(ms).toLocaleDateString(undefined, { weekday: 'long', day: 'numeric', month: 'short' })
}
export const episode = (p: { season: number; episode: number; subtitle: string }) =>
  [p.episode ? (p.season ? `S${p.season} E${p.episode}` : `Episode ${p.episode}`) : '', p.subtitle].filter(Boolean).join(' · ')

/** The channel list that a page of the guide or the player goes through. */
export const query = (o: Record<string, string | number | undefined>) =>
  new URLSearchParams(Object.entries(o).filter(([, v]) => v).map(([k, v]) => [k, String(v)])).toString()

export const channels = (o: Record<string, string | number | undefined>) => get<{ channels: Channel[]; total: number }>(`/api/livetv/channels?${query(o)}`)

/** Children and guests can watch what an admin allows, but not record. */
export const canRecord = () => app.user?.role === 'admin' || app.user?.role === 'member'

export const record = (channelId: number, programmeId: number) => api<Recording>('POST', '/api/livetv/recordings', { channelId, programmeId })
export const recordSeries = (channelId: number, title: string, newOnly: boolean) => api<Rule>('POST', '/api/livetv/rules', { channelId, title, newOnly })

/** What the channels were last filtered by, shared by the list, the guide and the player. */
export const chosen = {
  get group() { return Number(sessionStorage.getItem('livetv.group') ?? 0) },
  set group(id: number) { sessionStorage.setItem('livetv.group', String(id)) },
  get country() { return sessionStorage.getItem('livetv.country') ?? '' },
  set country(code: string) { sessionStorage.setItem('livetv.country', code) },
  get language() { return sessionStorage.getItem('livetv.language') ?? '' },
  set language(code: string) { sessionStorage.setItem('livetv.language', code) },
  get only() { return sessionStorage.getItem('livetv.only') ?? '' },
  set only(only: string) { sessionStorage.setItem('livetv.only', only) },
}

const named = (type: 'region' | 'language') => {
  const names = new Intl.DisplayNames(undefined, { type })
  return (code: string) => { try { return names.of(code) ?? code } catch { return code } }
}
export const countryName = named('region')
export const languageName = named('language')
