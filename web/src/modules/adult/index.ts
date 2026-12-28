import type { WebModule } from '../../lib/modules'
import { adult } from './state.svelte'

export default {
  id: 'adult',
  get nav() {
    return adult.status?.allowed ? [{ label: 'Private', href: '/adult' }] : []
  },
  routes: [{ path: '/adult', load: () => import('./Page.svelte') }],
  settings: [{ label: 'Private', load: () => import('./Settings.svelte') }],
} satisfies WebModule
