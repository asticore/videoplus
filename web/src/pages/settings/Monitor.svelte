<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { isOn } from '../../lib/app.svelte'
  import { bytes } from '../../lib/format'

  type Monitor = { cpu: number; cpus: number; memTotal: number; memUsed: number; folders: { library: string; path: string; free: number; total: number }[]; log: string[] }
  type Stream = { id: string; user: string; itemId: number; title: string }
  type Play = { user: string; itemId: number; title: string; position: number; length: number }
  type Job = { id: number; kind: string; status: string; progress: number; message: string }

  let server = $state<Monitor | null>(null)
  let streams = $state<Stream[]>([])
  let playing = $state<Play[]>([])
  let jobs = $state<Job[]>([])
  let error = $state('')
  let asking = $state('')

  async function load() {
    try {
      const [m, s, p, j] = await Promise.all([
        get<Monitor>('/api/monitor'),
        get<Stream[]>('/api/streams'),
        isOn('watching') ? get<{ now: Play[] }>('/api/watching/stats?days=1').then((x) => x.now) : [],
        get<Job[]>('/api/jobs'),
      ])
      server = m
      streams = s
      playing = p
      jobs = j.filter((x) => x.status === 'running' || x.status === 'queued')
      error = ''
    } catch (e) { error = message(e) }
  }
  void load()
  $effect(() => { const t = setInterval(load, 5000); return () => clearInterval(t) })

  // Converted streams can be stopped. A file that plays as it is has none.
  const rows = $derived.by(() => {
    const left = [...streams]
    const out = playing.map((p) => {
      const i = left.findIndex((s) => s.itemId === p.itemId && s.user === p.user)
      const stream = i < 0 ? '' : left.splice(i, 1)[0].id
      return { user: p.user, title: p.title, stream, done: p.length ? Math.round((p.position / p.length) * 100) : 0 }
    })
    return [...out, ...left.map((s) => ({ user: s.user, title: s.title || 'Something private', stream: s.id, done: 0 }))]
  })

  async function stop(id: string) {
    asking = ''
    try { await api('DELETE', `/api/streams/${id}`); await load() } catch (e) { error = message(e) }
  }
  const share = (n: number) => `${Math.round(n * 100)}%`
</script>

{#if error}<p class="error" role="alert">{error}</p>{/if}
<section class="panel">
  <h2>Now playing</h2>
  <ul class="list">
    {#each rows as r, i (r.stream || i)}
      <li>
        <span class="break">{r.title}<br /><small class="muted">{r.user}{r.done ? ` · ${r.done}%` : ''}{r.stream ? ' · being converted' : ' · playing as it is'}</small></span>
        {#if r.stream && asking === r.stream}
          <span class="row"><button class="danger" onclick={() => stop(r.stream)}>Stop it</button><button class="quiet" onclick={() => (asking = '')}>Cancel</button></span>
        {:else if r.stream}
          <button onclick={() => (asking = r.stream)}>Stop stream</button>
        {/if}
      </li>
    {:else}<li class="muted">Nobody is watching.</li>{/each}
  </ul>
</section>
{#if server}
  <section class="panel stack">
    <h2>Server</h2>
    {#if server.cpu >= 0}
      <label>Processor: {share(server.cpu)} of {server.cpus} cores<progress max="1" value={server.cpu}></progress></label>
    {/if}
    {#if server.memTotal}
      <label>Memory: {bytes(server.memUsed)} of {bytes(server.memTotal)}<progress max={server.memTotal} value={server.memUsed}></progress></label>
    {/if}
    {#each server.folders as f (f.library + f.path)}
      {#if f.total}
        <label class="break">{f.library}: {bytes(f.free)} free of {bytes(f.total)}<small class="muted">{f.path}</small><progress max={f.total} value={f.total - f.free}></progress></label>
      {:else}<p class="error break">{f.library}: {f.path} cannot be read.</p>{/if}
    {/each}
  </section>
  <section class="panel">
    <h2>Running tasks</h2>
    <ul class="list">
      {#each jobs as j (j.id)}
        <li><span class="break">{j.message || j.kind}</span><span class="muted">{j.status === 'running' ? share(j.progress) : 'waiting'}</span></li>
      {:else}<li class="muted">Nothing is running.</li>{/each}
    </ul>
  </section>
  <section class="panel stack">
    <h2>Log</h2>
    <p class="muted">The latest {server.log.length} lines, newest first. Passwords and keys are hidden.</p>
    <pre>{[...server.log].reverse().join('\n')}</pre>
  </section>
{/if}

<style>
  progress { width: 100%; height: 8px; accent-color: var(--accent); }
  pre { margin: 0; max-height: 420px; overflow: auto; font-size: 0.8rem; white-space: pre-wrap; overflow-wrap: anywhere; }
</style>
