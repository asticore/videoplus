import { api } from '../../lib/api'

export type Format = 'epub' | 'pdf' | 'comic' | 'audio'
export type Book = { id: number; title: string; author: string; series: string; number: number; format: Format; percent: number }
export type List = { books: Book[]; total: number; continue: Book[] }
export type Track = { fileId: number; name: string; seconds: number; chapters: { start: number; title: string }[] }
export type Position = { part: number; offset: number; percent: number }
export type Detail = Book & {
  overview: string; year: number; fileId: number; fileName: string; rtl: boolean; position: Position | null; tracks: Track[]
}
export type Contents = { chapters: { path: string; size: number }[]; pages: number }
export type Devices = { email: string; from: string; koreader: boolean; password: string }

export const fileURL = (book: number, file: number) => `/api/books/item/${book}/file/${file}`

/** Sends the newest position at most every few seconds. Call flush when leaving. */
export function keeper(book: number, failed: (e: unknown) => void) {
  let waiting: Position | null = null
  let timer: ReturnType<typeof setTimeout> | undefined
  function flush() {
    clearTimeout(timer)
    timer = undefined
    if (!waiting) return
    const position = { ...waiting, percent: Math.min(1, Math.max(0, waiting.percent)) }
    waiting = null
    api('PUT', `/api/books/item/${book}/progress`, position).catch(failed)
  }
  return {
    save(position: Position) {
      waiting = position
      timer ??= setTimeout(flush, 4000)
    },
    flush,
  }
}
