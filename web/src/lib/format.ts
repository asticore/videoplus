import type { Item } from './api'

export function duration(ms: number): string {
  const min = Math.round(ms / 60000)
  return min < 60 ? `${min} min` : `${Math.floor(min / 60)} h ${min % 60} min`
}

export function clock(sec: number): string {
  const s = Math.max(0, Math.floor(sec))
  const two = (n: number) => String(n).padStart(2, '0')
  const h = Math.floor(s / 3600)
  return h ? `${h}:${two(Math.floor(s / 60) % 60)}:${two(s % 60)}` : `${Math.floor(s / 60)}:${two(s % 60)}`
}

export function bytes(n: number): string {
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let i = 0
  while (n >= 1000 && i < units.length - 1) { n /= 1000; i++ }
  return `${n < 10 && i ? n.toFixed(1) : Math.round(n)} ${units[i]}`
}

export const when = (ms: number) => new Date(ms).toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' })

export function subtitle(i: Item): string {
  if (i.type === 'episode') return `S${i.season} E${i.number} · ${i.title}`
  return i.year ? String(i.year) : ''
}

export function language(code: string): string {
  if (!code) return ''
  try { return new Intl.DisplayNames(undefined, { type: 'language' }).of(code) ?? code } catch { return code }
}
