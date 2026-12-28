import type { WebModule } from '../../lib/modules'

export default {
  id: 'signin',
  nav: [{ label: 'Sign-in', href: '/signin' }],
  routes: [{ path: '/signin', load: () => import('./Page.svelte') }],
} satisfies WebModule
