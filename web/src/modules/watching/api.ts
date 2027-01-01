import type { Item } from '../../lib/api'
import type { Query } from '../../lib/filters'

export type List = { id: number; name: string; kind: 'collection' | 'playlist'; count: number; first: number; rules: Query | null }
export type ListDetail = List & { editable: boolean; items: Item[] }
export type Mine = { watchlist: boolean; rating: number; lists: number[] }
export type Shelves = { watchlist: Item[]; recommended: Item[] }
export type Extras = { videos: { name: string; kind: 'trailer' | 'extra'; url: string }[]; theme: string }
export type Marker = { kind: 'intro' | 'credits'; startMs: number; endMs: number }
export type Copy = { id: number; itemId: number; title: string; height: number; status: 'queued' | 'working' | 'ready' | 'failed'; progress: number; size: number; error: string }
export type Room = { code: string; itemId: number; playing: boolean; position: number; revision: number; people: string[] }
export type Play = { user: string; itemId: number; title: string; startedAt: number; updatedAt: number; position: number; length: number; watchedMs: number; completed: boolean; bytes: number }
export type Total = { name: string; plays: number; watchedMs: number; bytes: number }
export type Stats = { now: Play[]; recent: Play[]; people: Total[]; titles: Total[]; days: Total[] }
