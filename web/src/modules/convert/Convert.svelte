<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { onUpdate } from '../../lib/app.svelte'
  import { bytes, duration, when } from '../../lib/format'
  import RuleForm from './RuleForm.svelte'
  import { files, type Library, type Overview, type Preset, type Task, type Tdarr } from './types'

  let noFFmpeg = $state(false)
  get<{ ffmpeg: string }>('/api/health').then((h) => (noFFmpeg = !h.ffmpeg), () => {})
  let o = $state<Overview | null>(null)
  let libraries = $state<Library[] | null>(null)
  let presets = $state<Preset[]>([])
  let tdarr = $state<Tdarr | null>(null)
  let list = $state<Task[]>([])
  let total = $state(0)
  let view = $state<'history' | 'queue'>('history')
  let left = $state<Record<number, number>>({})
  let editing = $state<number | null>(null)
  let asking = $state<'originals' | 'queue' | null>(null)
  let busy = $state(0)
  let note = $state('')
  let error = $state('')

  async function load() {
    try {
      const size = Math.max(20, list.length)
      const [a, b, c] = await Promise.all([
        get<Overview>('/api/convert/overview'), get<Library[]>('/api/convert/libraries'), get<{ tasks: Task[]; total: number }>(`/api/convert/tasks?view=${view}&limit=${Math.min(size, 200)}`),
      ])
      o = a; libraries = b; list = c.tasks; total = c.total
    } catch (e) { error = message(e) }
  }
  void load()
  get<Preset[]>('/api/convert/presets').then((p) => (presets = p), (e) => (error = message(e)))
  get<Tdarr>('/api/convert/tdarr').then((t) => (tdarr = t), () => {}) // only offers Tdarr when it answers

  // Many files can finish at once, so reload at most once a second.
  let soon: ReturnType<typeof setTimeout> | undefined
  $effect(() => {
    const stop = onUpdate(({ type, data }) => {
      if (type === 'convert.progress') {
        const t = o?.running.find((x) => x.id === data.id)
        if (t) { t.progress = data.progress; left[data.id] = data.leftMs }
      } else if (type === 'convert.changed' || type === 'library.scanned') soon ??= setTimeout(() => { soon = undefined; void load() }, 1000)
    })
    return () => { stop(); clearTimeout(soon); soon = undefined }
  })

  async function run(id: number, fn: () => Promise<unknown>) {
    error = note = ''
    busy = id
    try { await fn() } catch (e) { error = message(e) }
    busy = 0
    await load()
  }
  const act = (t: Task, what: string) => run(t.id, () => api('POST', `/api/convert/tasks/${t.id}/${what}`))
  const cancel = (t: Task) => run(t.id, () => api('DELETE', `/api/convert/tasks/${t.id}`))
  const pause = () => run(-1, () => api('PUT', '/api/convert/settings', { ...o!.settings, paused: !o!.settings.paused }))
  const clear = () => run(-1, async () => { await api('DELETE', '/api/convert/tasks'); asking = null })
  const free = () => run(-1, async () => {
    const { added } = await api<{ added: number }>('DELETE', '/api/convert/originals')
    asking = null
    note = `Deleted ${added} ${added === 1 ? 'original' : 'originals'}.`
  })
  async function more() {
    try {
      const page = await get<{ tasks: Task[]; total: number }>(`/api/convert/tasks?view=${view}&offset=${list.length}&limit=50`)
      list = [...list, ...page.tasks.filter((t) => !list.some((x) => x.id === t.id))]
    } catch (e) { error = message(e) }
  }
  function show(v: typeof view) { view = v; list = []; void load() }

  const waiting = $derived.by(() => {
    if (!o || !o.queued) return ''
    const able = o.workers.filter((w) => w.online && w.limit > 0)
    if (!able.length) return 'No computer is available to convert files. Check "Converting options".'
    return able.every((w) => w.waiting) ? able[0].waiting : ''
  })
  const summary = (l: Library) => {
    if (!l.saved) return 'Not set up'
    const what = l.rule.tdarrLibrary ? 'Sent to Tdarr' : (presets.find((p) => p.id === l.rule.preset)?.name ?? 'Your own settings')
    return `${what} · ${l.rule.auto ? 'new files too' : 'only when you start it'}`
  }
  const change = (t: Task) => {
    if (!t.sizeAfter) return bytes(t.sizeBefore)
    const p = Math.round((1 - t.sizeAfter / t.sizeBefore) * 100)
    return `${bytes(t.sizeBefore)} to ${bytes(t.sizeAfter)} (${p >= 0 ? `${p}% smaller` : `${-p}% bigger`})`
  }
  const ended: Record<string, string> = { done: 'Converted', kept: 'Original kept', failed: 'Failed', undone: 'Original put back', queued: 'Waiting' }
</script>

{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if note}<p role="status">{note}</p>{/if}

{#if o && libraries}
  <section class="panel stack">
    {#if o.converted}
      <div><p class="big">{o.saved >= 0 ? bytes(o.saved) : bytes(-o.saved)}</p><p class="muted">{o.saved >= 0 ? 'saved' : 'more space used'} by converting {files(o.converted)}</p></div>
      {#if o.libraries.length > 1}
        <ul class="list">
          {#each o.libraries as l (l.id)}<li><span>{l.name}<br /><small class="muted">{files(l.converted)}, {bytes(l.before)} to {bytes(l.after)}</small></span><span>{l.before >= l.after ? bytes(l.before - l.after) : `+${bytes(l.after - l.before)}`}</span></li>{/each}
        </ul>
      {/if}
      {#if o.heldFiles}
        {#if asking === 'originals'}
          <p>Delete {o.heldFiles === 1 ? 'the original' : `all ${o.heldFiles} originals`} now? This frees {bytes(o.held)}. You can't put them back after this.</p>
          <div class="row"><button class="danger" disabled={!!busy} onclick={free}>Delete originals</button><button class="quiet" onclick={() => (asking = null)}>Keep them</button></div>
        {:else}
          <p class="muted">Originals are kept until you delete them, so you can undo. Right now they use {bytes(o.held)}, which is freed when you delete them.</p>
          <div><button onclick={() => (asking = 'originals')}>Delete originals now</button></div>
        {/if}
      {/if}
    {:else}
      <p>Make your videos smaller, or make them play on every device. Choose a library below to see what would change. Nothing is touched until you start it, and every original is kept until you delete it.</p>
    {/if}
  </section>

  {#if o.running.length || o.queued || o.checks || o.settings.paused}
    <section class="panel stack">
      <div class="row spread">
        <h2>{o.settings.paused ? 'Paused' : o.running.length ? 'Working on' : 'Waiting'}</h2>
        <button disabled={!!busy} onclick={pause}>{o.settings.paused ? 'Resume' : 'Pause'}</button>
      </div>
      {#if waiting && !o.settings.paused}<p class="muted">{waiting}.</p>{/if}
      {#if o.running.length}
        <ul class="list">
          {#each o.running as t (t.id)}
            <li>
              <div class="grow">
                <span class="break">{t.name}</span>
                {#if t.status === 'running' && t.kind === 'convert'}<progress value={t.progress} aria-label="Converting {t.name}"></progress>{/if}
                <small class="muted">{[
                  t.kind === 'check' ? 'Checking for damage' : t.status === 'ready' ? `${bytes(t.sizeBefore)} now, ${bytes(t.sizeAfter)} new. ${t.note || 'Putting the new file in place'}` : t.status === 'undoing' ? t.note || 'Putting the original back' : t.progress >= 0.985 ? 'Comparing with the original' : `${Math.round(t.progress * 100)}%`,
                  t.kind === 'convert' && t.status === 'running' && left[t.id] > 60000 && `about ${duration(left[t.id])} left`, o.workers.length > 1 && t.worker,
                ].filter(Boolean).join(' · ')}</small>
              </div>
              {#if t.status === 'ready' && t.note.startsWith('Waiting for you')}
                <button class="primary" disabled={busy === t.id} onclick={() => act(t, 'replace')}>Replace original</button>
                <button class="quiet" disabled={busy === t.id} onclick={() => cancel(t)}>Discard new file</button>
              {/if}
              {#if t.status === 'running'}<button class="quiet" disabled={busy === t.id} onclick={() => cancel(t)}>Cancel</button>{/if}
            </li>
          {/each}
        </ul>
      {/if}
      {#if o.queued || o.checks}
        <p class="muted">{[o.queued && `${files(o.queued)} waiting to be converted`, o.checks && `${files(o.checks)} waiting for a damage check`].filter(Boolean).join(' · ')}</p>
        {#if asking === 'queue'}
          <p>Empty the queue? Files that are being converted now will finish. Libraries that convert new files add theirs again within an hour.</p>
          <div class="row"><button class="danger" disabled={!!busy} onclick={clear}>Empty the queue</button><button class="quiet" onclick={() => (asking = null)}>Keep it</button></div>
        {:else}<div><button class="quiet" onclick={() => (asking = 'queue')}>Empty the queue</button></div>{/if}
      {/if}
    </section>
  {/if}

  {#each libraries as l (l.id)}
    <section class="panel stack">
      <div class="row spread">
        <div><h2>{l.name}</h2><p class="muted">{files(l.files)}, {bytes(l.size)} · {summary(l)}</p></div>
        {#if editing !== l.id}<button class={{ primary: !l.saved && libraries.length === 1 }} onclick={() => (editing = l.id)}>{l.saved ? 'Change' : 'Set up'}</button>{/if}
      </div>
      {#if editing === l.id && presets.length}
        <RuleForm library={l} {presets} tdarr={tdarr?.connected ? tdarr.libraries : []} close={(said) => { editing = null; note = said ?? ''; void load() }} />
      {/if}
    </section>
  {:else}
    <section class="panel">
      {#if noFFmpeg}<p>FFmpeg is not installed on the server, so your video files could not be read. Install it, then choose "Read all details again" under <a class="link" href="/settings/libraries">Libraries</a>.</p>
      {:else}<p>There are no libraries with videos yet. Add one under <a class="link" href="/settings/libraries">Libraries</a>.</p>{/if}
    </section>
  {/each}

  {#if total || view === 'queue' || o.queued}
    <section class="panel stack">
      <div class="row" role="group" aria-label="Show">
        <button class={{ quiet: view !== 'history' }} aria-pressed={view === 'history'} onclick={() => show('history')}>Finished</button>
        <button class={{ quiet: view !== 'queue' }} aria-pressed={view === 'queue'} onclick={() => show('queue')}>Queue</button>
      </div>
      <ul class="list">
        {#each list as t (t.id)}
          <li>
            <div class="grow">
              <span class="break">{t.name}</span><br />
              <small class="muted">{[ended[t.status], t.status === 'done' ? change(t) : t.status === 'queued' && bytes(t.sizeBefore), t.status === 'done' && t.score !== null && `${Math.round(t.score * 100)}% alike`, t.finishedAt && when(t.finishedAt)].filter(Boolean).join(' · ')}</small>
              {#if t.note}<br /><small class={t.status === 'failed' ? 'error break' : 'muted break'}>{t.note}</small>{/if}
            </div>
            {#if t.status === 'queued'}<button class="quiet" disabled={busy === t.id} onclick={() => cancel(t)}>Cancel</button>
            {:else if t.canUndo}<button disabled={busy === t.id} onclick={() => confirm(t.keepBoth ? 'Delete the converted copy?' : 'Put the original back? The converted file is deleted.') && act(t, 'undo')}>{t.keepBoth ? 'Delete the copy' : 'Undo'}</button>
            {:else if t.status !== 'done'}<button class="quiet" disabled={busy === t.id} onclick={() => act(t, 'retry')}>Try again</button>{/if}
          </li>
        {:else}<li class="muted">Nothing here</li>{/each}
      </ul>
      {#if list.length < total}<div><button onclick={more}>Show more</button></div>{/if}
    </section>
  {/if}
{:else if !error}<p class="muted">Loading…</p>{/if}

<style>
  .big { font-size: 2.25rem; font-weight: 700; line-height: 1.1; letter-spacing: -0.02em; }
  .grow { flex: 1; min-width: 0; }
  .link { text-decoration: underline; }
  progress { display: block; width: 100%; height: 6px; margin: 8px 0 4px; accent-color: var(--accent); }
</style>
