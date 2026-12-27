import type { WebModule } from '../../lib/modules'

export default {
  id: 'computers',
  settings: [
    { label: 'Computers', load: () => import('./Computers.svelte') },
    { label: 'Domain and access', load: () => import('./Address.svelte') },
  ],
} satisfies WebModule
