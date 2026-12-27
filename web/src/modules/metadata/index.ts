import type { WebModule } from '../../lib/modules'

export default {
  id: 'metadata',
  settings: [{ label: 'Movie and show details', load: () => import('./Metadata.svelte') }],
} satisfies WebModule
