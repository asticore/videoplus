import type { Component } from 'svelte'
import type { Route } from './router.svelte'

/** The headings in Settings, in order. */
export const groups = ['Your account', 'Library', 'Downloading', 'Live TV', 'Server'] as const
export type Group = (typeof groups)[number]

/**
 * What a feature area adds to the web app. Put it in
 * src/modules/<id>/index.ts as the default export, with the same id as the Go
 * module. It is found automatically and hidden while the module is off.
 */
export type WebModule = {
  id: string
  /**
   * Menu links. One with a group is listed in Settings under that heading,
   * instead of the top bar or account menu. kinds hides it until there is a
   * library of one of those kinds.
   */
  nav?: { label: string; href: string; group?: Group; kinds?: string[] }[]
  /** Paths start with /<id>. */
  routes?: Route[]
  /** Sections in Settings, for admins. */
  settings?: { label: string; load: () => Promise<{ default: Component }>; kinds?: string[] }[]
  /** The Settings heading for them. Library unless set. */
  group?: Group
}

const found = import.meta.glob<{ default: WebModule }>('../modules/*/index.ts', { eager: true })
export const webModules: WebModule[] = Object.values(found).map((m) => m.default)
