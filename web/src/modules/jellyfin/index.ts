import type { WebModule } from '../../lib/modules'

export default {
  id: 'jellyfin',
  nav: [{ label: 'Apps', href: '/jellyfin' }],
  routes: [{ path: '/jellyfin', load: () => import('./Apps.svelte') }],
} satisfies WebModule
