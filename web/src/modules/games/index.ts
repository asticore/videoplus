import type { WebModule } from '../../lib/modules'

export default {
  id: 'games',
  nav: [{ label: 'Game stores', href: '/games/stores' }],
  routes: [
    { path: '/games', load: () => import('./Games.svelte') },
    { path: '/games/stores', load: () => import('./Stores.svelte') },
    { path: '/games/:id', load: () => import('./Game.svelte') },
  ],
  settings: [{ label: 'Game details', load: () => import('./Settings.svelte') }],
} satisfies WebModule
