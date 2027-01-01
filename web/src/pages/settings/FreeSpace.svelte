<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { bytes, when } from '../../lib/format'
  import Bin, { type Removed } from './Bin.svelte'

  type File = { fileId: number; itemId: number; title: string; library: string; path: string; size: number; added: number; played: number; people: string[] }
  type List = { total: number; bytes: number; files: File[] }

  let library = $state('')
  let show = $state('all')
  let idle = $state(0)
  let sort = $state('size')
  let libraries = $state<{ id: number; name: string }[]>([])
  let list = $state<List | null>(null)
  let removed = $state<Removed[]>([])
  let chosen = $state<number[]>([])
  let busy = $state(false)
  let asking = $state(false)
  let error = $state('')

  const size = $derived(list?.files.filter((f) => chosen.includes(f.fileId)).reduce((n, f) => n + f.size, 0) ?? 0)

  async function load() {
    busy = true
    error = ''
    asking = false
    chosen = []
    try {
      const query = new URLSearchParams({ library, show, idle: String(idle), sort })
      ;[list, removed] = await Promise.all([get<List>(`/api/cleanup/files?${query}`), get<Removed[]>('/api/duplicates/removed')])
    } catch (e) { error = message(e) }
    busy = false
  }
  async function run(send: () => Promise<unknown>) {
    busy = true
    asking = false
    let failed = ''
    try { await send() } catch (e) { failed = message(e) }
    await load()
    if (failed) error = failed
  }
  get<{ id: number; name: string }[]>('/api/libraries').then((l) => (libraries = l), (e) => (error = message(e)))
  void load()
</script>

<p class="muted">Find what takes space and nobody plays. Nothing is removed until you confirm, and a removed file can be put back until you delete it for good. If the download engine still follows a title, stop following it on its page first, or it may be downloaded again.</p>
<div class="row">
  <label>Library <select bind:value={library} onchange={load}><option value="">All</option>{#each libraries as l (l.id)}<option value={l.name}>{l.name}</option>{/each}</select></label>
  <label>Show <select bind:value={show} onchange={load}><option value="all">Everything</option><option value="never">Never played</option><option value="watched">Played</option></select></label>
  <label>Not played for <select bind:value={idle} onchange={load}><option value={0}>Any time</option><option value={30}>30 days</option><option value={90}>90 days</option><option value={365}>A year</option></select></label>
  <label>Order <select bind:value={sort} onchange={load}><option value="size">Largest first</option><option value="added">Added longest ago</option><option value="played">Played longest ago</option></select></label>
</div>
{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if busy}<p class="muted" role="status">Looking…</p>{/if}

{#if list}
  <section class="panel stack">
    <p class="muted">{list.total} {list.total === 1 ? 'file' : 'files'}, {bytes(list.bytes)}{list.total > list.files.length ? `. The first ${list.files.length} are shown.` : ''}</p>
    <ul class="list">
      {#each list.files as f (f.fileId)}
        <li>
          <label class="check">
            <input type="checkbox" value={f.fileId} bind:group={chosen} disabled={busy} onchange={() => (asking = false)} />
            <span class="break"><a href="/item/{f.itemId}">{f.title}</a> · {bytes(f.size)}<br /><small class="muted">{f.library} · {f.path}<br />Added {when(f.added)} · {f.played ? `Played ${when(f.played)} by ${f.people.join(', ')}` : 'Never played'}</small></span>
          </label>
        </li>
      {:else}
        <li class="muted">No files match.</li>
      {/each}
    </ul>
    {#if asking}
      <p>Remove {chosen.length} {chosen.length === 1 ? 'file' : 'files'} ({bytes(size)}) from the library?</p>
      <div class="row"><button class="danger" disabled={busy} onclick={() => run(() => api('POST', '/api/cleanup/remove', { files: chosen }))}>Remove</button><button class="quiet" onclick={() => (asking = false)}>Cancel</button></div>
    {:else if chosen.length}
      <div class="row"><button class="danger" disabled={busy} onclick={() => (asking = true)}>Remove {chosen.length} selected ({bytes(size)})</button></div>
    {/if}
  </section>
{/if}

<Bin {removed} {busy} {run} />

<style>
  a { text-decoration: underline; text-underline-offset: 3px; }
</style>
