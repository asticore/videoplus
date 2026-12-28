import type { Song } from './api'

// Loaded with the first music page, so that a click can start sound at once.
const loaded = import('./player.svelte')

export const play = async (songs: Song[], at = 0, shuffle = false) => (await loaded).player.play(songs, at, shuffle)
export const addNext = async (songs: Song[]) => (await loaded).player.add(songs, true)
export const addLast = async (songs: Song[]) => (await loaded).player.add(songs, false)
