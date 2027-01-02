import type { WebModule } from '../../lib/modules'

export default {
  id: 'youtube',
  nav: [{ label: 'YouTube', href: '/youtube' }],
  routes: [
    { path: '/youtube', load: () => import('./Page.svelte') },
    { path: '/youtube/links', load: () => import('./Links.svelte') },
    { path: '/youtube/watch/:id', load: () => import('./Watch.svelte') },
  ],
  settings: [{ label: 'YouTube downloads', load: () => import('./Settings.svelte') }],
} satisfies WebModule
