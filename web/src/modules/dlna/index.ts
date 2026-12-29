import type { WebModule } from '../../lib/modules'

export default {
  id: 'dlna',
  group: 'Server',
  settings: [{ label: 'Televisions', load: () => import('./Settings.svelte') }],
} satisfies WebModule
