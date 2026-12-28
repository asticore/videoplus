<script lang="ts">
  import * as pdfjs from 'pdfjs-dist'
  import worker from 'pdfjs-dist/build/pdf.worker.min.mjs?url'
  import { fileURL, keeper, type Detail } from './api'
  import Pager from './Pager.svelte'

  pdfjs.GlobalWorkerOptions.workerSrc = worker

  let { book, failed }: { book: Detail; failed: (e: unknown) => void } = $props()
  // svelte-ignore state_referenced_locally
  const keep = keeper(book.id, failed)
  // svelte-ignore state_referenced_locally
  let page = $state(book.position?.part ?? 0)
  let doc = $state.raw<pdfjs.PDFDocumentProxy | null>(null)
  let canvas = $state<HTMLCanvasElement>()
  let zoom = $state(1)
  let width = $state(0)

  $effect(() => {
    const task = pdfjs.getDocument({ url: fileURL(book.id, book.fileId) })
    task.promise.then((d) => (doc = d), failed)
    return () => { keep.flush(); void task.destroy() }
  })

  $effect(() => {
    if (!doc || !canvas || !width) return
    const n = Math.min(page, doc.numPages - 1), target = canvas, scale = zoom, space = width
    let cancelled = false
    let render: pdfjs.RenderTask | undefined
    doc.getPage(n + 1).then((p) => {
      if (cancelled) return
      const fit = Math.min(space - 24, 1000) / p.getViewport({ scale: 1 }).width
      const view = p.getViewport({ scale: fit * scale * window.devicePixelRatio })
      target.width = view.width
      target.height = view.height
      target.style.width = `${view.width / window.devicePixelRatio}px`
      render = p.render({ canvas: target, viewport: view })
      render.promise.catch((e) => { if (!cancelled) failed(e) })
    }, failed)
    return () => { cancelled = true; render?.cancel() }
  })

  function show(n: number) {
    if (!doc) return
    page = Math.max(0, Math.min(n || 0, doc.numPages - 1))
    keep.save({ part: page, offset: 0, percent: (page + 1) / doc.numPages })
  }
</script>

<div class="area" bind:clientWidth={width}><canvas bind:this={canvas}></canvas></div>
<Pager {page} pages={doc?.numPages ?? 0} rtl={false} go={show}>
  {#snippet extra()}
    <button aria-label="Zoom out" onclick={() => (zoom = Math.max(0.5, zoom - 0.25))}>−</button>
    <button aria-label="Zoom in" onclick={() => (zoom = Math.min(4, zoom + 0.25))}>+</button>
  {/snippet}
</Pager>

<style>
  .area { flex: 1; min-height: 0; overflow: auto; padding: 12px; }
  canvas { display: block; margin: 0 auto; background: white; }
</style>
