import { SvelteSet } from 'svelte/reactivity'

/** The titles chosen on a page, to change many at once. */
export class Chosen {
  on = $state(false)
  ids = new SvelteSet<number>()
  /** What the page shows now, in order, so that Shift can choose a stretch. */
  shown: () => number[] = () => []
  #last = 0

  toggle(id: number, stretch = false) {
    const list = this.shown()
    const from = list.indexOf(this.#last), to = list.indexOf(id)
    this.on = true
    if (stretch && from >= 0 && to >= 0) for (const i of list.slice(Math.min(from, to), Math.max(from, to) + 1)) this.ids.add(i)
    else if (!this.ids.delete(id)) this.ids.add(id)
    this.#last = id
  }
  stop() {
    this.ids.clear()
    this.on = false
  }
}
