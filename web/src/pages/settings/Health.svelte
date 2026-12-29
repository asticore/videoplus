<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { onUpdate } from '../../lib/app.svelte'
  import { when } from '../../lib/format'

  type Problem = { title: string; explain: string; button?: string; link?: string; method?: 'POST'; route?: string; detail?: string }
  type Health = { version: string; ffmpeg: string; converts: string; dataDir: string; problems: Problem[] }
  type Job = { id: number; kind: string; status: string; progress: number; message: string; error: string; createdAt: number }
  let health = $state<Health | null>(null)
  let jobs = $state<Job[]>([])
  let error = $state('')
  let busy = $state('')

  async function load() {
    try { [health, jobs] = await Promise.all([get<Health>('/api/health'), get<Job[]>('/api/jobs')]) } catch (e) { error = message(e) }
  }
  async function fix(p: Problem) {
    if (!p.route || !p.method) return
    busy = p.route
    error = ''
    try { await api(p.method, p.route) } catch (e) { error = message(e) }
    busy = ''
    await load()
  }
  void load()
  $effect(() => onUpdate(({ type, data }) => {
    if (type !== 'job.updated') return
    const i = jobs.findIndex((j) => j.id === data.id)
    if (i >= 0) jobs[i] = data
    if (i < 0 || data.status !== 'running') void load()
  }))
  const label = (kind: string) => ({ 'library.scan': 'Library scan', 'core.backup': 'Backup', 'core.webhook': 'Webhook' })[kind] ?? kind
</script>

{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if health}
  <section class="panel stack">
    {#each health.problems as p (p.title)}
      <div class="problem stack">
        <h2 class="break">{p.title}</h2>
        <p class="break">{p.explain}</p>
        {#if p.detail}<p class="muted break detail">What went wrong: {p.detail}</p>{/if}
        {#if p.link}<div><a class="button" href={p.link}>Fix this</a></div>{/if}
        {#if p.button && p.route}
          <div><button onclick={() => fix(p)} disabled={busy === p.route}>{busy === p.route ? 'Working…' : p.button}</button></div>
        {/if}
      </div>
    {:else}<p>Everything is working.</p>{/each}
    <p class="muted break">Version {health.version} · FFmpeg {health.ffmpeg || 'missing'} · Video converted by: {health.converts} · Data in {health.dataDir}</p>
  </section>
  <section class="panel">
    <h2>Recent activity</h2>
    <ul class="list">
      {#each jobs as j (j.id)}
        <li>
          <span>{label(j.kind)}<br /><small class="muted break">{when(j.createdAt)}{j.message ? ` · ${j.message}` : ''}</small>{#if j.error}<br /><small class="error break">{j.error}</small>{/if}</span>
          <span class="muted">{j.status === 'running' ? `${Math.round(j.progress * 100)}%` : j.status}</span>
        </li>
      {:else}<li class="muted">Nothing yet</li>{/each}
    </ul>
  </section>
{/if}

<style>
  .problem { border-bottom: 1px solid var(--line, #ddd); padding-bottom: 0.75rem; }
  .detail { white-space: pre-line; }
  button { max-width: 100%; min-height: 44px; }
</style>
