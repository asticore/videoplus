import type { WebModule } from '../../lib/modules'

export default {
  id: 'links',
  nav: [{ label: 'Links', href: '/links' }],
  routes: [{ path: '/links', load: () => import('./Page.svelte') }],
  settings: [{ label: 'Links to other platforms', load: () => import('./Settings.svelte') }],
} satisfies WebModule
