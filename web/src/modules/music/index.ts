import type { WebModule } from '../../lib/modules'

export default {
  id: 'music',
  routes: [
    { path: '/music', load: () => import('./Library.svelte') },
    { path: '/music/album/:id', load: () => import('./Album.svelte') },
    { path: '/music/artist/:id', load: () => import('./Artist.svelte') },
    { path: '/music/find', load: () => import('./Find.svelte') },
    { path: '/music/follow/:id', load: () => import('./Follow.svelte') },
  ],
  settings: [{ label: 'Music', load: () => import('./Settings.svelte') }],
} satisfies WebModule
