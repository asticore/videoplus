import type { WebModule } from '../../lib/modules'

export default {
  id: 'music',
  routes: [
    { path: '/music', load: () => import('./Library.svelte') },
    { path: '/music/album/:id', load: () => import('./Album.svelte') },
    { path: '/music/artist/:id', load: () => import('./Artist.svelte') },
  ],
  settings: [{ label: 'Music', load: () => import('./Settings.svelte') }],
} satisfies WebModule
