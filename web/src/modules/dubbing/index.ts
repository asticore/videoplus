import type { WebModule } from '../../lib/modules'

export default {
  id: 'dubbing',
  group: 'Library',
  settings: [{ label: 'Audio dubbing', load: () => import('./Settings.svelte') }],
} satisfies WebModule
