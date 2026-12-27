<script lang="ts">
  import { get } from '../../lib/api'
  import { keeper, type Contents, type Detail } from './api'

  let { book, failed }: { book: Detail; failed: (e: unknown) => void } = $props()
  // svelte-ignore state_referenced_locally
  const keep = keeper(book.id, failed)
  // svelte-ignore state_referenced_locally
  let part = $state(book.position?.part ?? 0)
  // svelte-ignore state_referenced_locally
  let offset = book.position?.offset ?? 0
  let chapters = $state<Contents['chapters']>([])
  let size = $state(Number(localStorage.getItem('books-text-size')) || 110)
  let frame = $state<HTMLIFrameElement>()
  let loaded = false
  // svelte-ignore state_referenced_locally
  let src = $state('')

  const address = (path: string) => `/api/books/item/${book.id}/epub/${path.split('/').map(encodeURIComponent).join('/')}`

  function open(n: number, at = 0) {
    part = Math.max(0, Math.min(n, chapters.length - 1))
    offset = at
    loaded = false
    const next = address(chapters[part].path)
    if (next === src) frame?.contentWindow?.location.reload()
    else src = next
  }

  // svelte-ignore state_referenced_locally
  get<Contents>(`/api/books/item/${book.id}/contents`).then((c) => { chapters = c.chapters; open(part, offset) }, failed)

  function style() {
    const doc = frame?.contentDocument
    if (!doc?.documentElement) return
    let el = doc.getElementById('videoplus-style')
    if (!el) {
      el = doc.createElementNS('http://www.w3.org/1999/xhtml', 'style') as HTMLElement
      el.id = 'videoplus-style'
      ;(doc.querySelector('head') ?? doc.documentElement).appendChild(el)
    }
    const colours = getComputedStyle(document.documentElement)
    el.textContent = `html { font-size: ${size}% !important; background: ${colours.getPropertyValue('--bg')} !important }
      body { max-width: 40em; margin: 0 auto !important; padding: 24px 20px 64px !important; color: ${colours.getPropertyValue('--text')} !important; line-height: 1.6 }
      a { color: ${colours.getPropertyValue('--accent')} !important } img, svg { max-width: 100% !important; height: auto }`
  }

  function onload() {
    const win = frame?.contentWindow
    if (!win) return
    // A link inside the book may have opened another chapter.
    const found = chapters.findIndex((c) => new URL(address(c.path), window.location.href).pathname === win.location.pathname)
    if (found >= 0 && found !== part) { part = found; offset = 0 }
    style()
    const page = win.document.scrollingElement
    if (page) page.scrollTop = offset * (page.scrollHeight - page.clientHeight)
    loaded = true
    report()
  }

  function report() {
    const page = frame?.contentDocument?.scrollingElement
    if (!loaded || !page) return
    const room = page.scrollHeight - page.clientHeight
    offset = room > 0 ? Math.min(1, page.scrollTop / room) : 1
    const total = chapters.reduce((n, c) => n + c.size, 0) || 1
    const before = chapters.slice(0, part).reduce((n, c) => n + c.size, 0)
    keep.save({ part, offset, percent: (before + offset * chapters[part].size) / total })
  }

  // Scroll is checked on a timer: some browsers block listeners in a frame without scripts.
  $effect(() => {
    let last = -1
    const timer = setInterval(() => {
      const top = frame?.contentDocument?.scrollingElement?.scrollTop ?? -1
      if (top !== last) { last = top; report() }
    }, 1000)
    return () => { clearInterval(timer); keep.flush() }
  })

  function resize(by: number) {
    size = Math.max(70, Math.min(220, size + by))
    localStorage.setItem('books-text-size', String(size))
    style()
  }
</script>

<!-- No allow-scripts: nothing inside a book runs. -->
<iframe bind:this={frame} {src} {onload} title={book.title} sandbox="allow-same-origin"></iframe>
<footer class="row spread">
  <button onclick={() => open(part - 1)} disabled={part === 0}>Previous</button>
  <div class="row">
    <button aria-label="Smaller text" onclick={() => resize(-10)}>A−</button>
    <select aria-label="Chapter" value={part} onchange={(e) => open(Number(e.currentTarget.value))}>
      {#each chapters as _, i (i)}<option value={i}>{i + 1} of {chapters.length}</option>{/each}
    </select>
    <button aria-label="Larger text" onclick={() => resize(10)}>A+</button>
  </div>
  <button onclick={() => open(part + 1)} disabled={part >= chapters.length - 1}>Next</button>
</footer>

<style>
  iframe { flex: 1; width: 100%; border: 0; min-height: 0; }
  footer { padding: 8px 12px; border-top: 1px solid var(--line); }
  select { width: auto; }
</style>
