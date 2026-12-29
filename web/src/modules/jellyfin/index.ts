import type { WebModule } from '../../lib/modules'

export default {
  id: 'jellyfin',
  nav: [{ label: 'Phone and TV apps', href: '/jellyfin', group: 'Your account' }],
  routes: [{ path: '/jellyfin', load: () => import('./Apps.svelte'), settings: true }],
} satisfies WebModule
