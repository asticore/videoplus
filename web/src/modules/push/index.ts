import type { WebModule } from '../../lib/modules'
import './install.svelte'

export default {
  id: 'push',
  nav: [{ label: 'App and alerts', href: '/push', group: 'Your account' }],
  routes: [{ path: '/push', load: () => import('./Page.svelte'), settings: true }],
} satisfies WebModule
