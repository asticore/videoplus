import type { WebModule } from '../../lib/modules'

export default {
  id: 'arr',
  group: 'Downloading',
  nav: [{ label: 'Find', href: '/arr' }, { label: 'Requests', href: '/arr/requests' }],
  routes: [
    { path: '/arr', load: () => import('./Titles.svelte') },
    { path: '/arr/library', load: () => import('./Library.svelte') },
    { path: '/arr/collections', load: () => import('./Collections.svelte') },
    { path: '/arr/add', load: () => import('./Add.svelte') },
    { path: '/arr/title/:id', load: () => import('./Title.svelte') },
    { path: '/arr/search', load: () => import('./Search.svelte') },
    { path: '/arr/queue', load: () => import('./Queue.svelte') },
    { path: '/arr/calendar', load: () => import('./Calendar.svelte') },
    { path: '/arr/wanted', load: () => import('./Wanted.svelte') },
    { path: '/arr/history', load: () => import('./History.svelte') },
    { path: '/arr/requests', load: () => import('./Requests.svelte') },
    { path: '/arr/sort', load: () => import('./Sort.svelte') },
  ],
  // fixAt in types.ts depends on this order.
  settings: [
    { label: 'Sources', load: () => import('./Sources.svelte') },
    { label: 'Download programs', load: () => import('./Programs.svelte') },
    { label: 'Quality', load: () => import('./Quality.svelte') },
    { label: 'Downloads and imports', load: () => import('./Imports.svelte') },
    { label: 'Download notices', load: () => import('./Notices.svelte') },
    { label: 'Import lists', load: () => import('./Lists.svelte') },
    { label: 'Cleanup rules', load: () => import('./Cleanup.svelte') },
    { label: 'Subtitles', load: () => import('./Subtitles.svelte') },
    { label: 'Move from another app', load: () => import('./Move.svelte') },
    { label: 'Tags', load: () => import('./Tags.svelte') },
  ],
} satisfies WebModule
