import type { WebModule } from '../../lib/modules'

export default {
  id: 'music',
  nav: [{ label: 'Music apps', href: '/music/apps', group: 'Your account', kinds: ['music'] }],
  routes: [
    { path: '/music/apps', load: () => import('./Apps.svelte'), settings: true },
    { path: '/music', load: () => import('./Library.svelte') },
    { path: '/music/album/:id', load: () => import('./Album.svelte') },
    { path: '/music/artist/:id', load: () => import('./Artist.svelte') },
  ],
  settings: [{ label: 'Music', load: () => import('./Settings.svelte') }],
} satisfies WebModule
