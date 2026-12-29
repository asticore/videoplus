<script lang="ts">
  import { untrack } from 'svelte'
  import { api, get, message } from '../../lib/api'
  import { bytes } from '../../lib/format'
  import { go } from '../../lib/router.svelte'
  import { bin as toBin, country, day, favorite, label, restore, thumb, time, type Detail, type Face, type Person, type Photo } from './api'

  let { index, total, at, bin = false, close, changed }:
    { index: number; total: number; at: (i: number) => Promise<Photo | undefined>; bin?: boolean; close: () => void; changed: (gone: number[]) => void } = $props()

  let i = $state(untrack(() => index))
  let photo = $state<Photo>()
  let detail = $state<Detail | null>(null)
  let info = $state(false)
  let moving = $state(false)
  let broken = $state(false)
  let note = $state('')
  let undo = $state<number | null>(null)
  let naming = $state<Face | null>(null)
  let people = $state<Person[]>([])
  let name = $state('')
  let words = $state('')

  async function load(n: number) {
    moving = broken = false
    naming = null
    detail = null
    const p = await at(n)
    if (n !== i) return
    if (!p) { close(); return }
    photo = p
    // The neighbours load early, so stepping through feels instant.
    for (const next of [n + 1, n - 1]) if (next >= 0 && next < total) void at(next).then((x) => { if (x && !x.video) new Image().src = thumb(x, 'large') })
    try {
      const d = await get<Detail>(`/api/photos/items/${p.id}`)
      if (photo?.id === p.id) { detail = d; words = d.description }
    } catch (e) { note = message(e) }
  }
  $effect(() => { const n = i; untrack(() => load(n)) })

  const step = (by: number) => { const n = i + by; if (n >= 0 && n < total) { note = ''; undo = null; i = n } }
  function key(e: KeyboardEvent) {
    if ((e.target as Element).matches('input, textarea, video')) return
    if (e.key === 'ArrowLeft') step(-1)
    else if (e.key === 'ArrowRight') step(1)
    else if (e.key === 'i') info = !info
    else if (e.key === 'f') void heart()
  }
  let start = 0
  const down = (e: PointerEvent) => { start = e.isPrimary && e.pointerType === 'touch' ? e.clientX : 0 }
  const up = (e: PointerEvent) => { if (start && Math.abs(e.clientX - start) > 60) step(e.clientX < start ? 1 : -1); start = 0 }

  async function run(fn: () => Promise<unknown>) {
    note = ''
    try { await fn() } catch (e) { note = message(e) }
  }
  const heart = () => run(async () => { await favorite([photo!.id], !photo!.favorite); photo!.favorite = !photo!.favorite })
  const remove = () => run(async () => {
    const id = photo!.id
    if (!bin && !confirm('Move this photo to the bin?')) return
    if (bin) { await restore([id]); note = 'Put back.' } else { await toBin([id]); undo = id; note = 'Moved to the bin.' }
    changed([id])
  })
  const describe = () => run(async () => { await api('PUT', '/api/photos/items', { ids: [photo!.id], description: words }); note = 'Saved.' })
  async function openName(f: Face) {
    naming = f
    name = f.name
    await run(async () => { people = (await get<Person[]>('/api/photos/people')).filter((p) => p.name) })
  }
  const setName = (e: SubmitEvent) => {
    e.preventDefault()
    void run(async () => { await api('PUT', `/api/photos/faces/${naming!.id}`, { person: 0, name }); await load(i) })
  }
  const fact = (d: Detail) => [d.exif.exposure && `${d.exif.exposure} s`, d.exif.aperture && `f/${d.exif.aperture}`, d.exif.iso && `ISO ${d.exif.iso}`, d.exif.focal && `${d.exif.focal} mm`].filter(Boolean).join(' · ')
  const show = (node: HTMLDialogElement) => { node.showModal(); document.documentElement.style.overflow = 'hidden'; return () => { document.documentElement.style.overflow = '' } }
  const leave = (to: string) => { close(); go(to) }
</script>

<dialog {@attach show} onclose={close} onkeydown={key} aria-label={photo ? label(photo) : 'Photo'}>
  <div class={['view', info && 'info']}>
    <div class="stage" onpointerdown={down} onpointerup={up} role="presentation">
      {#if photo}
        {#key photo.id + String(moving)}
          {#if photo.video && !broken}
            <!-- svelte-ignore a11y_media_has_caption, a11y_autoplay -->
            <video src="/api/photos/items/{photo.id}/original" poster={thumb(photo, 'large')} controls autoplay playsinline onerror={() => (broken = true)}></video>
          {:else if moving}
            <!-- svelte-ignore a11y_media_has_caption, a11y_autoplay -->
            <video src="/api/photos/items/{photo.id}/motion" autoplay playsinline onended={() => (moving = false)} onerror={() => { moving = false; note = 'This browser cannot play the moving part.' }}></video>
          {:else if photo.state === 2}<p>There is no preview of this file. You can download it.</p>
          {:else}<img src={thumb(photo, 'large')} alt={detail?.description || label(photo)} style:background={photo.color} draggable="false" />{/if}
        {/key}
        {#if photo.video && broken}
          <div class="center"><p>This browser cannot play this kind of video as it is.</p>{#if detail?.canPlay}<button onclick={() => leave(`/watch/${photo!.id}`)}>Convert and play</button>{/if}</div>
        {/if}
      {/if}
      <div class="top">
        <button aria-label="Close" onclick={close}>✕</button>
        <span class="grow"></span>
        {#if photo}
          {#if photo.live && !moving}<button onclick={() => (moving = true)}>Play Live</button>{/if}
          {#if !bin}<button aria-label={photo.favorite ? 'Not a favorite' : 'Favorite'} aria-pressed={photo.favorite} onclick={heart}>{photo.favorite ? '♥' : '♡'}</button>{/if}
          <a class="button" href="/api/photos/items/{photo.id}/original?download=1" download>Download</a>
          <button aria-pressed={info} onclick={() => (info = !info)}>Info</button>
          {#if detail?.canChange}<button onclick={remove}>{bin ? 'Put back' : 'Bin'}</button>{/if}
        {/if}
      </div>
      {#if i > 0}<button class="side left" aria-label="Previous" onclick={() => step(-1)}>‹</button>{/if}
      {#if i < total - 1}<button class="side right" aria-label="Next" onclick={() => step(1)}>›</button>{/if}
      <p class="note" role="status">{note}{#if undo !== null}<button onclick={() => run(async () => { await restore([undo!]); undo = null; note = 'Put back.' })}>Undo</button>{/if}</p>
    </div>

    {#if info && detail && photo}
      <aside class="stack">
        <div><h2>{day(photo.takenAt)}</h2><p class="muted">{time(photo.takenAt)}</p></div>
        {#if detail.canChange}
          <form class="stack" onsubmit={(e) => { e.preventDefault(); void describe() }}>
            <label>Description<textarea rows="2" maxlength="2000" bind:value={words}></textarea></label>
            {#if words !== detail.description}<button class="primary">Save</button>{/if}
          </form>
        {:else if detail.description}<p class="break">{detail.description}</p>{/if}
        {#if detail.country}
          <p><button class="link" onclick={() => leave(`/photos?country=${detail!.country}${detail!.city ? `&city=${encodeURIComponent(detail!.city)}` : ''}`)}>{[detail.city, country(detail.country)].filter(Boolean).join(', ')}</button></p>
        {/if}
        {#if detail.faces.length}
          <div><h3>People</h3>
            <div class="chips">{#each detail.faces as f (f.id)}<button onclick={() => (detail!.canChange ? openName(f) : f.personId && leave(`/photos?person=${f.personId}`))}>{f.name || 'Who is this?'}</button>{/each}</div>
          </div>
          {#if naming}
            <form class="row" onsubmit={setName}>
              <span class="face" style:background-image="url({thumb(photo, 'large')})"
                style:background-size="{100 / naming.w}% {100 / naming.h}%" style:background-position="{(naming.x / Math.max(0.001, 1 - naming.w)) * 100}% {(naming.y / Math.max(0.001, 1 - naming.h)) * 100}%"></span>
              <input class="grow" aria-label="Name" list="photo-people" bind:value={name} maxlength="100" placeholder="Name" />
              <datalist id="photo-people">{#each people as p (p.id)}<option value={p.name}></option>{/each}</datalist>
              <button class="primary">Save</button>
              {#if naming.personId}<button type="button" class="quiet" onclick={() => leave(`/photos?person=${naming!.personId}`)}>All photos</button>{/if}
            </form>
          {/if}
        {/if}
        {#if detail.tags.length}<div class="chips">{#each detail.tags as t (t)}<button onclick={() => leave(`/photos?tag=${encodeURIComponent(t)}`)}>{t}</button>{/each}</div>{/if}
        {#if detail.words}<div><h3>Text in the photo</h3><p class="words break">{detail.words}</p></div>{/if}
        {#if detail.albums.length}<div><h3>Albums</h3><div class="chips">{#each detail.albums as a (a.id)}<button onclick={() => leave(`/photos/albums/${a.id}`)}>{a.name}</button>{/each}</div></div>{/if}
        <div class="muted small">
          <p class="break">{detail.path || detail.name}</p>
          <p>{bytes(detail.size)}{photo.width ? ` · ${photo.width} × ${photo.height}` : ''} · {detail.library}</p>
          {#if detail.exif.model}<p>{[detail.exif.make, detail.exif.model].filter(Boolean).join(' ')}{detail.exif.lens ? ` · ${detail.exif.lens}` : ''}</p>{/if}
          {#if fact(detail)}<p>{fact(detail)}</p>{/if}
        </div>
      </aside>
    {/if}
  </div>
</dialog>

<style>
  dialog { width: 100vw; height: 100dvh; max-width: none; max-height: none; margin: 0; padding: 0; border: 0; background: #000; color: var(--text); }
  .view { display: grid; height: 100%; }
  .stage { position: relative; min-width: 0; min-height: 0; display: grid; color: #fff; touch-action: pan-y pinch-zoom; }
  .stage > :is(img, video, p:not(.note)) { width: 100%; height: 100%; min-height: 0; object-fit: contain; grid-area: 1 / 1; }
  .stage > img { background: none !important; }
  .stage > p:not(.note) { display: grid; place-content: center; }
  .center { grid-area: 1 / 1; display: grid; gap: 12px; place-content: center; justify-items: center; }
  .top { position: absolute; inset: 0 0 auto; display: flex; flex-wrap: wrap; gap: 8px; padding: 12px; background: linear-gradient(#000a, #0000); }
  .top button, .top a, .side, .note button { background: #0008; color: #fff; }
  .top [aria-pressed='true'] { background: #fff; color: #000; }
  .grow { flex: 1 1 0; min-width: 0; }
  .side { position: absolute; top: 50%; width: 48px; height: 64px; margin-top: -32px; padding: 0; font-size: 2rem; }
  .left { left: 8px; }
  .right { right: 8px; }
  .note { position: absolute; bottom: 20px; left: 50%; translate: -50%; display: flex; gap: 12px; align-items: center; padding: 6px 14px; border-radius: 999px; background: #000c; }
  .note:empty { display: none; }
  aside { padding: 20px; overflow-y: auto; background: var(--panel); }
  h3 { font-size: 0.85rem; color: var(--muted); font-weight: 600; margin-bottom: 6px; }
  textarea { width: 100%; padding: 10px 12px; border: 1px solid var(--line); border-radius: var(--radius); background: var(--bg); color: inherit; font: inherit; resize: vertical; }
  .chips { display: flex; flex-wrap: wrap; gap: 8px; }
  .link { background: none; padding: 0; text-decoration: underline; }
  .words { white-space: pre-line; max-height: 200px; overflow-y: auto; }
  .small { font-size: 0.85rem; }
  .face { width: 52px; height: 52px; flex: none; border-radius: 50%; background-repeat: no-repeat; }
  @media (min-width: 800px) { .view.info { grid-template-columns: 1fr 360px; } }
  @media (max-width: 799px) { .view.info { grid-template-rows: 45% 55%; } .top { padding: 6px; } .top button, .top a { padding: 0 12px; } }
</style>
