import type { WebModule } from '../../lib/modules'

export default {
  id: 'links',
  nav: [{ label: 'Links', href: '/links', group: 'Your account' }],
  routes: [{ path: '/links', load: () => import('./Page.svelte'), settings: true }],
  settings: [{ label: 'Links to other platforms', load: () => import('./Settings.svelte') }],
} satisfies WebModule
