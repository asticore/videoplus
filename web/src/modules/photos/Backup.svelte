<script lang="ts">
  import { ApiError, api, get, message } from '../../lib/api'
  import { app } from '../../lib/app.svelte'
  import { bytes } from '../../lib/format'
  import Tabs from './Tabs.svelte'
  import { plural, type Named, type Space } from './api'

  let spaces = $state<Space[]>([])
  let accounts = $state<Named[]>([])
  let error = $state('')
  let key = $state('')
  const mine = $derived(spaces.find((s) => s.mine))
  const guest = $derived(app.user?.role === 'guest')

  async function load() {
    try { [spaces, accounts] = await Promise.all([get<Space[]>('/api/photos/spaces'), get<Named[]>('/api/photos/accounts')]) } catch (e) { error = message(e) }
  }
  void load()
  async function run(fn: () => Promise<unknown>) {
    error = ''
    try { await fn(); await load() } catch (e) { error = message(e) }
  }
  const partner = (id: number, on: boolean) => run(async () => {
    if (!mine) await api('POST', '/api/photos/spaces/mine')
    const rest = (mine?.partners ?? []).filter((x) => x !== id)
    await api('PUT', '/api/photos/spaces/mine/partners', { users: on ? [...rest, id] : rest })
  })
  const makeKey = () => run(async () => { key = (await api<{ key: string }>('POST', '/api/me/keys', { name: 'Photo backup' })).key })

  type Row = { file: File; state: 'waiting' | 'sending' | 'safe' | 'failed'; error: string }
  let rows = $state<Row[]>([])
  let working = $state(false)
  const safe = $derived(rows.filter((r) => r.state === 'safe'))
  const failed = $derived(rows.filter((r) => r.state === 'failed'))
  const freed = $derived(safe.reduce((n, r) => n + r.file.size, 0))

  /** Without HTTPS a browser cannot work out checksums. Then every file is sent, and the server drops what it has. */
  async function sum(f: File): Promise<string | null> {
    if (!crypto.subtle || f.size > 300e6) return null
    return [...new Uint8Array(await crypto.subtle.digest('SHA-256', await f.arrayBuffer()))].map((b) => b.toString(16).padStart(2, '0')).join('')
  }
  async function send(r: Row) {
    r.state = 'sending'
    const f = r.file
    try {
      const sha256 = await sum(f)
      if (sha256) {
        const [c] = await api<{ state: string }[]>('POST', '/api/photos/uploads/check', { files: [{ sha256, size: f.size }] })
        if (c.state === 'here') { r.state = 'safe'; return }
        if (c.state === 'deleted') { r.state = 'failed'; r.error = 'You moved this photo to the bin here before, so it was not saved again.'; return }
      }
      const res = await fetch(`/api/photos/uploads?name=${encodeURIComponent(f.name)}&modified=${f.lastModified}`, { method: 'PUT', body: f })
      const data = await res.json().catch(() => null)
      if (!res.ok) throw new ApiError(data?.error ?? 'The server did not take this file.', res.status)
      if (sha256 && data.sha256 !== sha256) throw new Error('The file changed on its way. Try again.')
      r.state = 'safe'
    } catch (e) { r.state = 'failed'; r.error = message(e) }
  }
  async function start() {
    if (working) return
    working = true
    // Phones may lock the screen, which stops the page.
    const lock = await navigator.wakeLock?.request('screen').catch(() => null)
    const lane = async () => { for (let r = rows.find((x) => x.state === 'waiting'); r; r = rows.find((x) => x.state === 'waiting')) await send(r) }
    await Promise.all([lane(), lane(), lane()])
    await lock?.release()
    working = false
    void load()
  }
  function add(e: Event & { currentTarget: HTMLInputElement }) {
    rows = [...rows.filter((r) => r.state !== 'safe'), ...[...(e.currentTarget.files ?? [])].map((file) => ({ file, state: 'waiting' as const, error: '' }))]
    e.currentTarget.value = ''
    void start()
  }
</script>

<svelte:window onbeforeunload={(e) => { if (working) e.preventDefault() }} />
<Tabs />
<div class="stack">
  <h1>Backup and sharing</h1>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if guest}<p class="muted">Guest accounts cannot keep photos here.</p>{:else}
    <section class="panel stack">
      <h2>Back up photos from this device</h2>
      <p class="muted">Photos go to your personal space, which only you can see. Photos that are already there are not saved twice.</p>
      <label class="button primary pick">Choose photos<input type="file" multiple accept="image/*,video/*,.heic,.heif,.dng,.cr2,.cr3,.nef,.arw" onchange={add} /></label>
      {#if rows.length}
        <progress value={safe.length + failed.length} max={rows.length} aria-label="Backup"></progress>
        <p role="status">{#if working}{safe.length + failed.length} of {rows.length} done. Keep this page open.
          {:else if !failed.length}<strong>{rows.length === 1 ? 'The photo is' : `All ${rows.length} photos are`} safe on the server.</strong> You can delete {rows.length === 1 ? 'it' : 'them'} from this device to free up {bytes(freed)}.
          {:else}{plural(safe.length, 'photo is', 'photos are')} safe. {plural(failed.length, 'was', 'were')} not saved, so keep {failed.length === 1 ? 'it' : 'those'} on this device:{/if}</p>
        {#if failed.length}<ul class="failed">{#each failed as r (r.file)}<li class="break">{r.file.name}: <span class="error">{r.error}</span></li>{/each}</ul>{/if}
      {/if}
    </section>
    <section class="panel stack">
      <h2>Back up a phone in the background</h2>
      <p>A web page stops when you lock your phone. A backup app that supports <strong>WebDAV</strong>, such as PhotoSync or FolderSync, keeps going. Set it up with:</p>
      <dl><dt>Address</dt><dd class="break"><code>{window.location.origin}/api/photos/dav/</code></dd><dt>User</dt><dd>{app.user?.name}</dd>
        <dt>Password</dt><dd>{#if key}<code class="break">{key}</code><br /><span class="muted">Copy it now. It is not shown again. You can remove it later in Settings.</span>{:else}<button onclick={makeKey}>Create an API key</button>{/if}</dd></dl>
      <p class="muted">The app can add photos, but it can never change or delete them here. To free up space, use the app's own clean-up after a backup, or choose the photos above to check that they are safe.</p>
    </section>
    <section class="panel stack">
      <h2>Partner sharing</h2>
      <p class="muted">A partner sees all photos in your personal space and cannot change them.</p>
      {#each accounts as a (a.id)}<label class="check"><input type="checkbox" checked={mine?.partners.includes(a.id) ?? false} onchange={(e) => partner(a.id, e.currentTarget.checked)} />{a.name}</label>{:else}<p class="muted">Nobody else has an account here yet.</p>{/each}
    </section>
  {/if}
  <section class="panel stack">
    <h2>Spaces you can see</h2>
    <ul class="list">{#each spaces as s (s.id)}<li><a class="break" href="/photos?library={s.id}">{s.mine ? 'My photos' : s.owner ? `${s.owner}'s photos` : s.name}</a><span class="muted">{s.mine ? 'Personal' : s.owner ? 'Shared with you' : 'Shared'} · {plural(s.count, 'photo')}</span></li>{:else}<li class="muted">None yet.</li>{/each}</ul>
  </section>
</div>

<style>
  .pick { position: relative; justify-self: start; overflow: hidden; }
  .pick input { position: absolute; inset: 0; opacity: 0; cursor: pointer; }
  .pick:focus-within { outline: 2px solid var(--accent); outline-offset: 2px; }
  progress { width: 100%; accent-color: var(--accent); }
  .failed { margin: 0; padding-left: 20px; max-height: 240px; overflow-y: auto; }
  dl { display: grid; grid-template-columns: auto 1fr; gap: 8px 16px; margin: 0; align-items: baseline; }
  dt { color: var(--muted); }
  dd { margin: 0; }
  .list a { text-decoration: underline; }
</style>
