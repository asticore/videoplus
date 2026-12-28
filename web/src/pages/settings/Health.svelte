<script lang="ts">
  import { get, message } from '../../lib/api'
  import { onUpdate } from '../../lib/app.svelte'
  import { when } from '../../lib/format'

  type Health = { version: string; ffmpeg: string; converts: string; dataDir: string; problems: { title: string; fix: string }[] }
  type Job = { id: number; kind: string; status: string; progress: number; message: string; error: string; createdAt: number }
  let health = $state<Health | null>(null)
  let jobs = $state<Job[]>([])
  let error = $state('')

  async function load() {
    try { [health, jobs] = await Promise.all([get<Health>('/api/health'), get<Job[]>('/api/jobs')]) } catch (e) { error = message(e) }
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
    {#each health.problems as p (p.title)}<div><h2>{p.title}</h2><p class="muted break fix">{p.fix}</p></div>{:else}<p>Everything is working.</p>{/each}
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

<style>.fix { white-space: pre-line; }</style>
