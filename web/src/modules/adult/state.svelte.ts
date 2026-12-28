import { get } from '../../lib/api'
import { app, isOn, loadLibraries } from '../../lib/app.svelte'

export type Status = { allowed: boolean; unlocked: boolean; until: number }

/** What the signed-in account may know about the private area. */
export const adult = $state({ status: null as Status | null })

export async function loadAdult() {
  adult.status = await get<Status>('/api/adult/status')
  await loadLibraries() // unlocking and locking change which libraries show
}

// The menu link exists only for accounts an admin allowed.
$effect.root(() => {
  $effect(() => {
    if (!app.user || !isOn('adult')) { adult.status = null; return }
    get<Status>('/api/adult/status').then((s) => (adult.status = s), () => (adult.status = null))
  })
})

// Titles leave the screen when the time is up.
setInterval(() => {
  const s = adult.status
  if (s?.unlocked && Date.now() > s.until) {
    adult.status = { ...s, unlocked: false }
    location.assign('/adult')
  }
}, 5000)
