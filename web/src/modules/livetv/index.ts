import type { WebModule } from '../../lib/modules'

export default {
  id: 'livetv',
  group: 'Live TV',
  nav: [{ label: 'Live TV', href: '/livetv' }],
  routes: [
    { path: '/livetv', load: () => import('./Channels.svelte') },
    { path: '/livetv/guide', load: () => import('./Guide.svelte') },
    { path: '/livetv/recordings', load: () => import('./Recordings.svelte') },
    { path: '/livetv/edit', load: () => import('./Edit.svelte') },
    { path: '/livetv/watch/:id', load: () => import('./Watch.svelte'), bare: true },
  ],
  settings: [
    { label: 'Live TV sources', load: () => import('./Sources.svelte') },
    { label: 'Live TV sharing', load: () => import('./Links.svelte') },
    { label: 'Live TV recording', load: () => import('./Options.svelte') },
  ],
} satisfies WebModule
