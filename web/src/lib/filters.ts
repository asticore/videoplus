import { get, type Count } from './api'

// Mirrors internal/library/rules.go.
export type Field = { id: string; name: string; type: 'text' | 'tag' | 'number' | 'date' | 'yesno'; unit?: string; values?: string[] }
export type Rule = { field: string; op: string; value: string }
export type Rules = { any?: boolean; rules: Rule[] }
export type Query = Rules & { library?: number; kind?: string; type?: string; sort?: string; order?: string; limit?: number }

export const ops: Record<Field['type'], [string, string][]> = {
  text: [['contains', 'contains'], ['not_contains', 'does not contain'], ['is', 'is'], ['not_is', 'is not'], ['begins', 'begins with'], ['ends', 'ends with']],
  tag: [['is', 'is'], ['not_is', 'is not']],
  number: [['is', 'is'], ['not_is', 'is not'], ['more', 'is more than'], ['less', 'is less than']],
  date: [['last', 'is in the last days'], ['not_last', 'is not in the last days'], ['after', 'is after'], ['before', 'is before']],
  yesno: [['is', 'is']],
}

export const sorts: Record<string, string> = {
  title: 'Title', added: 'Date added', latest: 'Newest episode', year: 'Year', released: 'Release date', artist: 'Artist', album: 'Album', author: 'Author', series: 'Series',
  rating: 'Content rating', myrating: 'Your rating', duration: 'Length', played: 'Last played', plays: 'Times played', unwatched: 'Episodes left to watch',
  size: 'File size', bitrate: 'Bitrate', resolution: 'Resolution', random: 'Random',
}
/** The usual way round: A to Z for names, and newest or largest first for the rest. */
export const usual = (sort: string) => (['title', 'artist', 'album', 'author', 'series', 'rating', 'random'].includes(sort) ? 'asc' : 'desc')

export function parse(raw: string | null): Rules {
  try {
    const r = JSON.parse(raw ?? '') as Rules
    return Array.isArray(r.rules) ? r : { rules: [] }
  } catch { return { rules: [] } }
}

export function describe(r: Rule, f?: Field): string {
  if (!f) return r.field
  if (f.type === 'yesno') return r.value === 'no' ? `Not: ${f.name}` : f.name
  if (r.op === 'last') return `${f.name} in the last ${r.value} days`
  if (r.op === 'not_last') return `${f.name} not in the last ${r.value} days`
  const how = r.op === 'is' ? ':' : ` ${ops[f.type].find(([id]) => id === r.op)?.[1] ?? r.op}`
  return `${f.name}${how} ${r.value}${f.unit && f.unit !== 'of 10' ? ` ${f.unit}` : ''}`
}

const loaded = new Map<string, Promise<Field[]>>()
/** The fields a library can be filtered by. scope is library=1 or kind=music. */
export function fields(scope: string): Promise<Field[]> {
  let p = loaded.get(scope)
  if (!p) {
    p = get<Field[]>(`/api/items/fields?${scope}`)
    p.catch(() => loaded.delete(scope))
    loaded.set(scope, p)
  }
  return p
}
export const values = (scope: string, field: string, search = '', type = '') =>
  get<Count[]>(`/api/items/values?${scope}&field=${field}&type=${type}&search=${encodeURIComponent(search)}`)

// Addresses from before filters were rules, still found in bookmarks and links.
const old: Record<string, (v: string) => Rule> = {
  genre: (v) => ({ field: 'genre', op: 'is', value: v }),
  decade: (v) => ({ field: 'decade', op: 'is', value: `${v.replace(/s$/, '')}s` }),
  year: (v) => ({ field: 'year', op: 'is', value: v }),
  rating: (v) => ({ field: 'rating', op: 'is', value: v }),
  watched: (v) => ({ field: 'unwatched', op: 'is', value: v === 'no' ? 'yes' : 'no' }),
  quality: (v) => ({ field: 'resolution', op: 'is', value: ({ '4k': '4K', '1080': '1080p', '720': '720p', sd: 'SD' } as Record<string, string>)[v] ?? v }),
  codec: (v) => ({ field: 'video', op: 'is', value: v }),
  hdr: () => ({ field: 'hdr', op: 'is', value: 'yes' }),
  missing: (v) => ({ field: ({ match: 'unmatched', poster: 'noposter', overview: 'nooverview' } as Record<string, string>)[v] ?? v, op: 'is', value: 'yes' }),
}
/** Turns an old address into one with rules, or returns null when it is not one. */
export function upgrade(search: string): string | null {
  const q = new URLSearchParams(search)
  const now = parse(q.get('rules'))
  let found = false
  for (const [name, rule] of Object.entries(old)) {
    const v = q.get(name)
    if (v === null) continue
    found = true
    q.delete(name)
    if (v) now.rules.push(rule(v))
  }
  if (!found) return null
  if (now.rules.length) q.set('rules', JSON.stringify(now))
  return q.toString()
}
