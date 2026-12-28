import type { WebModule } from '../../lib/modules'

export default {
  id: 'dlna',
  settings: [{ label: 'Televisions', load: () => import('./Settings.svelte') }],
} satisfies WebModule
