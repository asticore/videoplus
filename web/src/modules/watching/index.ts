import type { WebModule } from '../../lib/modules'

export default {
  id: 'watching',
  nav: [{ label: 'Lists', href: '/watching/lists' }, { label: 'Offline', href: '/watching/offline' }],
  routes: [
    { path: '/watching/lists', load: () => import('./Lists.svelte') },
    { path: '/watching/lists/:id', load: () => import('./ListPage.svelte') },
    { path: '/watching/offline', load: () => import('./Offline.svelte') },
    { path: '/watching/history', load: () => import('./History.svelte') },
    { path: '/watching/together/:code', load: () => import('./Join.svelte') },
  ],
  settings: [{ label: 'Statistics and skipping', load: () => import('./Stats.svelte') }],
} satisfies WebModule
