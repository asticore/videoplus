import type { WebModule } from '../../lib/modules'

export default {
  id: 'network',
  group: 'Server',
  nav: [
    { label: 'Your servers', href: '/servers', group: 'Your account' },
    { label: 'Copies from linked servers', href: '/servers/copies', group: 'Library' },
  ],
  routes: [
    { path: '/servers', load: () => import('./Page.svelte'), settings: true },
    { path: '/servers/copies', load: () => import('./Copies.svelte'), settings: true },
    { path: '/start', load: () => import('./Start.svelte'), public: true },
    { path: '/restore/:code', load: () => import('./Start.svelte'), public: true },
  ],
  settings: [{ label: 'Access files and linked servers', load: () => import('./Access.svelte') }],
} satisfies WebModule
