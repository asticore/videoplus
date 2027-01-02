import type { WebModule } from '../../lib/modules'
import { listen } from './listen'

listen()

export default {
  id: 'voice',
  nav: [{ label: 'Voice control', href: '/voice', group: 'Your account' }],
  routes: [{ path: '/voice', load: () => import('./Page.svelte'), settings: true }],
} satisfies WebModule
