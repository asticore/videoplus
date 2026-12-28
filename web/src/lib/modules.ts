import type { Component } from 'svelte'
import type { Route } from './router.svelte'

/**
 * What a feature area adds to the web app. Put it in
 * src/modules/<id>/index.ts as the default export, with the same id as the Go
 * module. It is found automatically and hidden while the module is off.
 */
export type WebModule = {
  id: string
  nav?: { label: string; href: string }[]
  /** Paths start with /<id>. */
  routes?: Route[]
  /** Sections in Settings, for admins. */
  settings?: { label: string; load: () => Promise<{ default: Component }> }[]
}

const found = import.meta.glob<{ default: WebModule }>('../modules/*/index.ts', { eager: true })
export const webModules: WebModule[] = Object.values(found).map((m) => m.default)
