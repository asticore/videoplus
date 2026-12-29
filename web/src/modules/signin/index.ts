import type { WebModule } from '../../lib/modules'

export default {
  id: 'signin',
  nav: [{ label: 'Sign-in', href: '/signin', group: 'Your account' }],
  routes: [{ path: '/signin', load: () => import('./Page.svelte'), settings: true }],
} satisfies WebModule
