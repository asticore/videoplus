<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { onUpdate } from '../../lib/app.svelte'
  import { when } from '../../lib/format'
  import { comeBack, upload } from '../../lib/restart'

  type Backup = { name: string; size: number; createdAt: number; version: string; automatic: boolean }
  type Page = { settings: { days: number; keep: number; folder: string }; folder: string; files: Backup[]; canUndo: boolean }
  let page = $state<Page | null>(null)
  let busy = $state('')
  let note = $state('')
  let error = $state('')
  let ask = $state('') // the backup, or "undo", that waits for a yes
  let picked = $state<FileList>()

  const load = async () => { page = await get<Page>('/api/backups') }
  load().catch((e) => { error = message(e) })
  $effect(() => onUpdate(({ type, data }) => {
    if (type !== 'job.updated' || data.kind !== 'core.backup') return
    busy = data.status === 'running' ? `Making a backup: ${Math.round(data.progress * 100)}%` : ''
    if (data.status === 'failed') error = data.error
    if (data.status === 'done') { note = 'The backup is ready.'; void load() }
  }))
  async function run(doing: string, fn: () => Promise<unknown>, done = '') {
    error = note = ''
    busy = doing
    try { await fn(); note = done } catch (e) { error = message(e) }
    busy = ''
  }
  const make = () => run('Starting…', () => api('POST', '/api/backups'), 'Making a backup.')
  const save = (e: Event) => { e.preventDefault(); void run('Saving…', async () => { page = await api<Page>('PUT', '/api/backups/settings', page!.settings) }, 'Saved.') }
  const add = (e: Event) => { e.preventDefault(); const f = picked?.[0]; if (f) void run('Sending the file…', async () => { await upload('/api/backups/upload', f); await load() }, 'Added. You can restore it below.') }
  const remove = (b: Backup) => run('Deleting…', async () => { await api('DELETE', `/api/backups/${b.name}`); ask = ''; await load() })
  const restore = (what: string) => run('Restoring. Video Plus starts again…', async () => { await api('POST', what === 'undo' ? '/api/backups/undo' : `/api/backups/${what}/restore`); await comeBack() })
  const size = (n: number) => (n > 1e9 ? `${(n / 1e9).toFixed(1)} GB` : `${Math.max(1, Math.round(n / 1e6))} MB`)
</script>

<p class="muted">A backup holds accounts, libraries, watch history, settings and pictures. Your media files are not in it. It also holds passwords and keys, so keep it somewhere private.</p>
{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if busy || note}<p role="status">{busy || note}</p>{/if}
{#if page}
  <section class="panel stack">
    <div><button class="primary" disabled={!!busy} onclick={make}>Back up now</button></div>
    <ul class="list">
      {#each page.files as b (b.name)}
        <li class="file">
          <span>{when(b.createdAt)}<br /><small class="muted">{b.automatic ? 'Automatic' : b.name.includes('-upload-') ? 'Added by you' : 'Made by you'} · {size(b.size)} · version {b.version}</small></span>
          {#if ask === b.name}
            <span class="row"><span>Go back to this moment? Everything after it is replaced.</span><button class="danger" disabled={!!busy} onclick={() => restore(b.name)}>Restore</button><button class="quiet" disabled={!!busy} onclick={() => (ask = '')}>Cancel</button></span>
          {:else if ask === `delete ${b.name}`}
            <span class="row"><span>Delete this backup for good?</span><button class="danger" disabled={!!busy} onclick={() => remove(b)}>Delete</button><button class="quiet" disabled={!!busy} onclick={() => (ask = '')}>Cancel</button></span>
          {:else}
            <span class="row"><a class="button" href="/api/backups/{b.name}" download>Download</a><button disabled={!!busy} onclick={() => (ask = b.name)}>Restore</button><button class="quiet danger" disabled={!!busy} onclick={() => (ask = `delete ${b.name}`)}>Delete</button></span>
          {/if}
        </li>
      {:else}<li class="muted">There are no backups yet.</li>{/each}
    </ul>
    <p class="muted break">They are in {page.folder}</p>
  </section>

  {#if page.canUndo}
    <section class="panel stack">
      <h2>Undo the last restore</h2>
      <p class="muted">This brings back what was here before you restored a backup.</p>
      {#if ask === 'undo'}<div class="row"><button class="danger" disabled={!!busy} onclick={() => restore('undo')}>Undo the restore</button><button class="quiet" onclick={() => (ask = '')}>Cancel</button></div>
      {:else}<div><button disabled={!!busy} onclick={() => (ask = 'undo')}>Undo…</button></div>{/if}
    </section>
  {/if}

  <form class="panel stack" onsubmit={save}>
    <h2>Automatic backups</h2>
    <label>How often<select bind:value={page.settings.days}><option value={0}>Never</option><option value={1}>Every day</option><option value={7}>Every week</option><option value={30}>Every month</option></select></label>
    <label>How many to keep<input type="number" min="1" max="100" bind:value={page.settings.keep} required /></label>
    <label>Folder<input bind:value={page.settings.folder} placeholder="The Video Plus data folder" /><small class="muted">A folder on another disk also helps when a disk breaks.</small></label>
    <div><button disabled={!!busy}>Save</button></div>
  </form>

  <form class="panel stack" onsubmit={add}>
    <h2>Add a backup from another computer</h2>
    <label>Backup file<input type="file" accept=".zip" bind:files={picked} required /></label>
    <div><button disabled={!!busy}>Add</button></div>
  </form>
{/if}

<style>.file { flex-wrap: wrap; } .row { flex-wrap: wrap; }</style>
