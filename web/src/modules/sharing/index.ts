import type { WebModule } from '../../lib/modules'

export default {
  id: 'sharing',
  nav: [{ label: 'Sharing', href: '/sharing', group: 'Your account' }],
  routes: [
    { path: '/sharing', load: () => import('./Page.svelte'), settings: true },
    { path: '/join/:token', load: () => import('./Join.svelte'), public: true },
    { path: '/share/:token', load: () => import('./Shared.svelte'), public: true },
  ],
} satisfies WebModule
