import type { WebModule } from '../../lib/modules'

// The server gives photo libraries one menu link, to /photos.
export default {
  id: 'photos',
  routes: [
    { path: '/photos', load: () => import('./Timeline.svelte') },
    { path: '/photos/search', load: () => import('./Search.svelte') },
    { path: '/photos/map', load: () => import('./Map.svelte') },
    { path: '/photos/albums', load: () => import('./Albums.svelte') },
    { path: '/photos/albums/:id', load: () => import('./Album.svelte') },
    { path: '/photos/people', load: () => import('./People.svelte') },
    { path: '/photos/places', load: () => import('./Places.svelte') },
    { path: '/photos/backup', load: () => import('./Backup.svelte') },
    { path: '/photos/similar', load: () => import('./Similar.svelte') },
    { path: '/photos/bin', load: () => import('./Bin.svelte') },
  ],
  settings: [{ label: 'Photos', load: () => import('./Settings.svelte') }],
} satisfies WebModule
