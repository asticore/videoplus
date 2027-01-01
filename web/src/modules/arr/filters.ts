import { bytes, when } from '../../lib/format'
import { day, type Filter, type FilterRule, type TitleRow } from './types'

/** What the list of titles can show, sort and filter by. */
export type Field = {
  id: string; name: string; type: 'text' | 'number' | 'date' | 'yes'
  /** One value, or several for lists such as genres. */
  get: (t: TitleRow) => string | number | boolean | string[]
  show?: (t: TitleRow) => string
  /** Largest or newest first when it is chosen. */
  down?: boolean
  /** Shown in the table to start with. */
  first?: boolean
  kinds?: 'single' | 'many'
}

const gb = (n: number) => n / 2 ** 30
const date = (ms: number) => new Date(ms).toISOString().slice(0, 10)
const some = (iso: string) => (iso ? day(iso) : '')

/** profile gives the name of a quality profile. */
export const fields = (profile: (id: number) => string, kind: (id: string) => string): Field[] => [
  { id: 'title', name: 'Name', type: 'text', get: (t) => t.title },
  { id: 'kind', name: 'Kind', type: 'text', get: (t) => kind(t.kind) },
  { id: 'year', name: 'Year', type: 'number', get: (t) => t.year, show: (t) => (t.year ? String(t.year) : ''), first: true },
  { id: 'monitored', name: 'Followed', type: 'yes', get: (t) => t.monitored },
  { id: 'missing', name: 'Missing', type: 'number', get: (t) => (t.monitored ? t.units - t.have : 0), down: true },
  { id: 'progress', name: 'On disk (%)', type: 'number', get: (t) => (t.units ? Math.round((t.have / t.units) * 100) : 0), show: (t) => (t.units ? `${t.have} of ${t.units}` : ''), first: true },
  { id: 'quality', name: 'Quality of the files', type: 'text', get: (t) => t.qualities, first: true },
  { id: 'profile', name: 'Quality profile', type: 'text', get: (t) => profile(t.profileId), first: true },
  { id: 'below', name: 'Could be better', type: 'number', get: (t) => t.below, down: true },
  { id: 'size', name: 'Size (GB)', type: 'number', get: (t) => gb(t.size), show: (t) => (t.size ? bytes(t.size) : ''), down: true, first: true },
  { id: 'files', name: 'Number of files', type: 'number', get: (t) => t.files, down: true },
  { id: 'copies', name: 'Extra copies', type: 'number', get: (t) => t.copies, down: true },
  { id: 'status', name: 'Status', type: 'text', get: (t) => t.status, first: true },
  { id: 'network', name: 'Studio or network', type: 'text', get: (t) => t.network },
  { id: 'next', name: 'Next comes out', type: 'date', get: (t) => t.next, show: (t) => some(t.next), first: true },
  { id: 'previous', name: 'Last came out', type: 'date', get: (t) => t.previous, show: (t) => some(t.previous), down: true },
  { id: 'cinema', name: 'In cinemas', type: 'date', get: (t) => t.cinema, show: (t) => some(t.cinema), down: true, kinds: 'single' },
  { id: 'digital', name: 'Online', type: 'date', get: (t) => t.digital, show: (t) => some(t.digital), down: true, kinds: 'single' },
  { id: 'physical', name: 'On disc', type: 'date', get: (t) => t.physical, show: (t) => some(t.physical), down: true, kinds: 'single' },
  { id: 'seasons', name: 'Seasons', type: 'number', get: (t) => t.seasons, down: true, kinds: 'many' },
  { id: 'total', name: 'Episodes', type: 'number', get: (t) => t.total, down: true, kinds: 'many' },
  { id: 'added', name: 'Added', type: 'date', get: (t) => date(t.addedAt), show: (t) => when(t.addedAt), down: true, first: true },
  { id: 'score', name: 'Rating', type: 'number', get: (t) => t.score, show: (t) => (t.score ? t.score.toFixed(1) : ''), down: true },
  { id: 'rating', name: 'Age rating', type: 'text', get: (t) => t.rating },
  { id: 'genre', name: 'Genre', type: 'text', get: (t) => t.genres ?? [] },
  { id: 'language', name: 'Original language', type: 'text', get: (t) => t.language },
  { id: 'runtime', name: 'Minutes', type: 'number', get: (t) => t.runtime, down: true },
  { id: 'set', name: 'Collection', type: 'text', get: (t) => t.set, kinds: 'single' },
  { id: 'group', name: 'Release group', type: 'text', get: (t) => t.groups },
  { id: 'tag', name: 'Tag', type: 'text', get: (t) => t.tags },
  { id: 'root', name: 'Library folder', type: 'text', get: (t) => t.root },
  { id: 'path', name: 'Own folder', type: 'text', get: (t) => t.path },
  { id: 'original', name: 'Original name', type: 'text', get: (t) => t.original },
]

export const shown = (f: Field, t: TitleRow): string => {
  if (f.show) return f.show(t)
  const v = f.get(t)
  return Array.isArray(v) ? v.join(', ') : v === true ? 'Yes' : v === false ? 'No' : v === 0 ? '' : String(v)
}

/** Names of the ways to compare, for a type of field. */
export const ways = (type: Field['type']): [string, string][] => ({
  text: [['is', 'is'], ['not', 'is not'], ['has', 'contains'], ['hasnot', 'does not contain']] as [string, string][],
  number: [['more', 'is more than'], ['less', 'is less than'], ['is', 'is'], ['not', 'is not']] as [string, string][],
  date: [['more', 'is after'], ['less', 'is before'], ['is', 'is'], ['not', 'is not']] as [string, string][],
  yes: [['is', 'is'], ['not', 'is not']] as [string, string][],
}[type])

export function holds(r: FilterRule, t: TitleRow, all: Field[]): boolean {
  const f = all.find((x) => x.id === r.field)
  if (!f) return true
  const v = f.get(t)
  const want = r.value.trim().toLowerCase()
  const have = (Array.isArray(v) ? v : [v === true ? 'yes' : v === false ? 'no' : v]).map((x) => (typeof x === 'number' ? x : x.toLowerCase()))
  const same = have.some((x) => (typeof x === 'number' ? x === Number(want) : x === want))
  const part = have.some((x) => String(x).includes(want))
  switch (r.is) {
    case 'is': return same
    case 'not': return !same
    case 'has': return part
    case 'hasnot': return !part
  }
  if (f.type === 'date') return !!have[0] && (r.is === 'more' ? have[0] > want : have[0] < want)
  return r.is === 'more' ? Number(have[0]) > Number(want) : Number(have[0]) < Number(want)
}
export const meets = (f: Pick<Filter, 'any' | 'rules'>, t: TitleRow, all: Field[]) => (f.any ? f.rules.some((r) => holds(r, t, all)) : f.rules.every((r) => holds(r, t, all)))

/** Filters that are always there. */
export const presets: [string, string, (t: TitleRow) => boolean][] = [
  ['all', 'Everything', () => true],
  ['missing', 'Something is missing', (t) => t.monitored && t.have < t.units],
  ['below', 'Could be better quality', (t) => t.below > 0],
  ['complete', 'Complete', (t) => t.units > 0 && t.have >= t.units],
  ['followed', 'Followed', (t) => t.monitored],
  ['paused', 'Not followed', (t) => !t.monitored],
  ['copies', 'Duplicates', (t) => t.copies > 0 || t.twin],
  ['running', 'Still coming out', (t) => ['continuing', 'announced', 'cinema'].includes(t.status)],
  ['ended', 'Ended or released', (t) => ['ended', 'released'].includes(t.status)],
  ['soon', 'Something has a date', (t) => !!t.next],
  ['empty', 'Nothing on disk', (t) => t.files === 0],
  ['untagged', 'Without a tag', (t) => !t.tags.length],
]

const names = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' })
const plain = (s: string) => s.replace(/^(the|an|a)\s+/i, '')
export function order(l: TitleRow[], f: Field | undefined, down: boolean): TitleRow[] {
  if (!f) return l
  const key = (t: TitleRow) => { const v = f.get(t); return Array.isArray(v) ? v.join(', ') : v }
  return [...l].sort((a, b) => {
    const [x, y] = [key(a), key(b)]
    // What has no value goes last, whichever way it is sorted.
    if (x === '' || y === '') return x === y ? names.compare(plain(a.title), plain(b.title)) : x === '' ? 1 : -1
    const n = typeof x === 'string' && typeof y === 'string' ? names.compare(plain(x), plain(y)) : Number(x) - Number(y)
    return n ? (down ? -n : n) : names.compare(plain(a.title), plain(b.title)) || a.year - b.year
  })
}
