<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { onUpdate } from '../../lib/app.svelte'
  import type { Overview, Settings, Tdarr, Worker } from './types'

  let set = $state<Settings | null>(null)
  let workers = $state<Worker[]>([])
  let tdarr = $state<Tdarr | null>(null)
  let link = $state({ url: '', key: '', pathFrom: '', pathTo: '' })
  let said = $state('')
  let error = $state('')
  let busy = $state(false)

  async function load(all = false) {
    try {
      const o = await get<Overview>('/api/convert/overview')
      if (all) { set = o.settings; workers = o.workers; return }
      // Only the live parts, so that typing is not lost.
      workers = o.workers.map((w) => { const mine = workers.find((x) => x.id === w.id); return mine ? { ...mine, name: w.name, online: w.online, busy: w.busy, waiting: w.waiting } : w })
    } catch (e) { error = message(e) }
  }
  void load(true)
  function showTdarr(t: Tdarr) { tdarr = t; link = { url: t.url, key: '', pathFrom: t.pathFrom, pathTo: t.pathTo } }
  get<Tdarr>('/api/convert/tdarr').then(showTdarr, (e) => (error = message(e)))
  $effect(() => onUpdate(({ type }) => { if (type === 'convert.changed' || type === 'computers.changed') void load() }))

  async function run(what: string, fn: () => Promise<unknown>) {
    error = said = ''
    busy = true
    try { await fn(); said = what } catch (e) { error = message(e) }
    busy = false
  }
  const save = (e: Event) => { e.preventDefault(); void run('settings', async () => {
    const { paused } = (await get<Overview>('/api/convert/overview')).settings // changed on the other page
    set = await api<Settings>('PUT', '/api/convert/settings', { ...set, paused, keepDays: Number(set!.keepDays) })
  }) }
  const saveWorker = (w: Worker) => run(`worker-${w.id}`, () => api('PUT', `/api/convert/workers/${w.id}`, { limit: Number(w.limit), hardware: w.hardware, threads: Number(w.threads) || 0, fast: w.fast }))
  const connect = (url: string) => run('tdarr', async () => showTdarr(await api<Tdarr>('PUT', '/api/convert/tdarr', { ...link, url })))
  const chips: Record<string, string> = { nvenc: 'NVIDIA', qsv: 'Intel Quick Sync', vaapi: 'Intel or AMD on Linux', videotoolbox: 'Apple', amf: 'AMD on Windows' }
</script>

{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if set}
  <form class="panel stack" onsubmit={save}>
    <h2>When</h2>
    <label class="check"><input type="checkbox" bind:checked={set.hours} />Only work at certain hours</label>
    {#if set.hours}<div class="pair"><label>From<input type="time" required bind:value={set.from} /></label><label>Until<input type="time" required bind:value={set.to} /></label></div>{/if}
    <label>While someone is watching
      <select bind:value={set.streaming}><option value="main">The main server waits, other computers go on</option><option value="all">Every computer waits</option><option value="none">Keep converting</option></select></label>
    <label class="check"><input type="checkbox" bind:checked={set.stopNow} /><span>Stop right away when it has to wait<br /><small class="muted">The file starts from the beginning later. Without this, the current file is finished first.</small></span></label>
    <label>Keep originals for this many days<input type="number" min="1" max="365" required bind:value={set.keepDays} /></label>
    <label>Check new files for damage
      <select bind:value={set.checkNew}><option value="">No</option><option value="quick">Quick check, finds files that were cut off</option><option value="thorough">Thorough check, plays every second of the file</option></select></label>
    <div class="row"><button class="primary" disabled={busy}>Save</button>{#if said === 'settings'}<span role="status" class="muted">Saved</span>{/if}</div>
  </form>

  {#each workers as w (w.id)}
    <form class="panel stack" onsubmit={(e) => { e.preventDefault(); void saveWorker(w) }}>
      <div><h2 class="break">{w.name}</h2><p class="muted">{!w.online ? 'Offline' : w.waiting ? w.waiting : w.busy ? `Converting ${w.busy} now` : w.limit ? 'Ready' : 'Does not convert files'}</p></div>
      <div class="pair">
        <label>Files at the same time
          <select bind:value={w.limit}><option value={0}>None, use other computers</option>{#each [1, 2, 3, 4, 6, 8, 12, 16] as n (n)}<option value={n}>{n}</option>{/each}</select></label>
        <label>Convert with
          <select bind:value={w.hardware}><option value="">Processor, best quality for the size</option>{#each Object.entries(chips) as [id, l] (id)}<option value={id}>{l} graphics{w.found === id ? ' (works here)' : ', faster'}</option>{/each}</select></label>
        <label>Processor threads to use<input type="number" min="0" max="256" placeholder="All" value={w.threads || ''} oninput={(e) => (w.threads = Number(e.currentTarget.value))} /></label>
        <label class="check"><input type="checkbox" bind:checked={w.fast} />Faster, with somewhat bigger files</label>
      </div>
      <div class="row"><button disabled={busy}>Save</button>{#if said === `worker-${w.id}`}<span role="status" class="muted">Saved</span>{/if}</div>
    </form>
  {/each}
  <p class="muted">To convert on another computer, <a class="link" href="/settings/computers">add it</a> and let it convert files. Then choose "None" for the main server to keep it free.</p>
{/if}

{#if tdarr}
  <section class="panel stack">
    <div><h2>Tdarr</h2><p class="muted">Only for people who already run Tdarr. Video Plus can hand libraries to it instead of converting them itself.</p></div>
    {#if tdarr.connected}<p>Connected. {tdarr.queue.toLocaleString()} waiting, {tdarr.done.toLocaleString()} done, {tdarr.failed.toLocaleString()} failed, {tdarr.savedGB.toFixed(1)} GB saved.</p>
    {:else if tdarr.problem}<p class="error" role="alert">{tdarr.problem}</p>{/if}
    <details open={!!tdarr.url}>
      <summary>{tdarr.url ? 'Connection' : 'Connect to Tdarr'}</summary>
      <form class="stack" onsubmit={(e) => { e.preventDefault(); void connect(link.url) }}>
        <label>Address<input type="url" required placeholder="http://192.168.1.10:8265" bind:value={link.url} /></label>
        <label>API key, if Tdarr asks people to sign in<input type="password" autocomplete="off" placeholder={tdarr.hasKey ? 'Saved' : ''} bind:value={link.key} /></label>
        <p class="muted">If Tdarr sees your files at another path, such as in Docker, enter both.</p>
        <div class="pair"><label>Path here<input placeholder="/volume1/video" bind:value={link.pathFrom} /></label><label>The same path in Tdarr<input placeholder="/media" bind:value={link.pathTo} /></label></div>
        <div class="row"><button disabled={busy}>{tdarr.url ? 'Save' : 'Connect'}</button>{#if tdarr.url}<button type="button" class="quiet danger" disabled={busy} onclick={() => connect('')}>Disconnect</button>{/if}</div>
      </form>
    </details>
  </section>
{/if}

<style>
  .pair { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 220px), 1fr)); gap: 16px; align-items: end; }
  .link { text-decoration: underline; }
  summary { cursor: pointer; padding: 10px 0; }
</style>
