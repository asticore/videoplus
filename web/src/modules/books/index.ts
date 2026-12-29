import type { WebModule } from '../../lib/modules'

export default {
  id: 'books',
  nav: [{ label: 'E-readers', href: '/books/devices', group: 'Your account', kinds: ['books', 'audiobooks'] }],
  routes: [
    { path: '/books', load: () => import('./Books.svelte') },
    { path: '/books/devices', load: () => import('./Devices.svelte'), settings: true },
    { path: '/books/:id', load: () => import('./Book.svelte') },
    { path: '/books/:id/read', load: () => import('./Reader.svelte'), bare: true },
  ],
  settings: [{ label: 'Sending books', load: () => import('./Settings.svelte'), kinds: ['books', 'audiobooks'] }],
} satisfies WebModule
