import type { WebModule } from '../../lib/modules'

export default {
  id: 'captions',
  group: 'Library',
  settings: [{ label: 'AI subtitles', load: () => import('./Settings.svelte') }],
} satisfies WebModule
