import type { Component } from 'svelte'

export type Params = Record<string, string>
/**
 * path uses :name for a value, such as /photos/:id. The page gets { params }.
 * settings shows the page inside Settings.
 */
export type Route = { path: string; load: () => Promise<{ default: Component<any> }>; bare?: boolean; public?: boolean; settings?: boolean }

export const location = $state({ path: window.location.pathname, search: window.location.search })

function sync() {
  location.path = window.location.pathname
  location.search = window.location.search
}
window.addEventListener('popstate', sync)

export function go(to: string, replace = false) {
  history[replace ? 'replaceState' : 'pushState'](null, '', to)
  sync()
  window.scrollTo(0, 0)
}

/** Lets plain <a href="/..."> links change page without a reload. */
export function links(node: HTMLElement) {
  const click = (e: MouseEvent) => {
    const a = (e.target as Element).closest('a')
    if (!a || e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return
    if (a.target || a.hasAttribute('download') || a.origin !== window.location.origin || a.pathname.startsWith('/api/')) return
    e.preventDefault()
    go(a.pathname + a.search)
  }
  node.addEventListener('click', click)
  return () => node.removeEventListener('click', click)
}

export function match(routes: Route[], path: string): { route: Route; params: Params } | null {
  const have = path.split('/').filter(Boolean)
  for (const route of routes) {
    const want = route.path.split('/').filter(Boolean)
    if (want.length !== have.length) continue
    const params: Params = {}
    if (want.every((w, i) => (w.startsWith(':') ? ((params[w.slice(1)] = decodeURIComponent(have[i])), true) : w === have[i]))) return { route, params }
  }
  return null
}
