import type { WebModule } from '../../lib/modules'

export default {
  id: 'convert',
  settings: [
    { label: 'Convert and compress', load: () => import('./Convert.svelte') },
    { label: 'Converting options', load: () => import('./Options.svelte') },
    { label: 'Damaged files', load: () => import('./Damaged.svelte') },
  ],
} satisfies WebModule
