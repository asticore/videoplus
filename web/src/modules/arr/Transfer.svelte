<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { bytes, when } from '../../lib/format'
  import Limits from './Limits.svelte'
  import { speed, type Program, type Transfer, type TransferDetail, type TransferOptions } from './types'

  // Everything about one download: files, limits, trackers and peers.
  let { t, program }: { t: Transfer; program: Program } = $props()
  let d = $state<TransferDetail | null>(null)
  let options = $state<TransferOptions | null>(null)
  let error = $state('')
  let busy = $state(false)
  let saved = $state('')
  let tracker = $state('')
  const can = (what: string) => program.can.includes(what)
  const url = $derived(`/api/arr/downloads/${t.clientId}/${encodeURIComponent(t.id)}`)

  const load = () => get<TransferDetail>(url).then((x) => { d = x; options ??= { ...x.options }; error = '' }, (e) => (error = message(e)))
  $effect(() => { void load(); const i = setInterval(() => { if (!document.hidden && !busy) void load() }, 5000); return () => clearInterval(i) })

  async function change(body: object, note: string) {
    busy = true
    saved = ''
    try { await api('PUT', url, body); saved = note; await load() } catch (e) { error = message(e) }
    busy = false
  }
  const percent = (n: number) => `${Math.floor(n * 100)}%`
  const facts = $derived([
    ['Size', bytes(t.size)], ['Shared so far', t.ratio ? `${t.ratio.toFixed(2)} times its size` : ''], ['People with all of it', t.seeds || ''], ['People with a part', t.peers || ''],
    ['Added', t.addedAt ? when(t.addedAt) : ''], ['Source', t.grab?.release.indexer], ['Quality', t.grab?.release.quality], ['Release', t.name], ['Saved in', t.path],
  ].filter((f) => f[1]))
</script>

<div class="stack box">
  <dl>{#each facts as [k, v] (k)}<dt>{k}</dt><dd class="break">{v}</dd>{/each}</dl>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if d}
    {#if can('files')}
      <h3>Files</h3>
      <ul class="list">
        {#each d.files as f (f.index)}
          <li>
            <div class="grow"><span class="break">{f.name}</span><small class="muted">{bytes(f.size)} · {percent(f.done)}</small></div>
            <select class="fit" aria-label="Priority of {f.name}" disabled={busy} value={f.priority} onchange={(e) => change({ files: { [f.index]: Number(e.currentTarget.value) } }, 'Saved.')}>
              <option value={2}>First</option><option value={1}>Normal</option><option value={0}>Don't download</option>
            </select>
          </li>
        {:else}<li class="muted">The list of files has not arrived yet.</li>{/each}
      </ul>
    {/if}
    {#if can('limit') && options}
      <h3>Limits for this download</h3>
      <form class="stack" onsubmit={(e) => { e.preventDefault(); void change({ options: options! }, 'Saved.') }}>
        <div class="pair">
          <Limits bind:value={options} />
          {#if can('seed')}
            <label>Share until this ratio, 0 for the usual<input type="number" min="0" step="0.1" bind:value={options.ratio} /></label>
            {#if program.kind !== 'deluge'}<label>Share for this many hours, 0 for the usual<input type="number" min="0" bind:value={options.hours} /></label>{/if}
          {/if}
        </div>
        {#if can('sequential')}<label class="check"><input type="checkbox" bind:checked={options.sequential} />Download it in order, to watch it before it is finished</label>{/if}
        <div><button disabled={busy}>Save limits</button></div>
      </form>
    {/if}
    {#if can('trackers') || d.trackers.length}
      <h3>Trackers</h3>
      <ul class="list">{#each d.trackers as x, i (i)}<li><span>{x.host}</span><small class="muted">{x.message}</small></li>{:else}<li class="muted">None. People are found through other people.</li>{/each}</ul>
      {#if can('trackers')}
        <form class="row" onsubmit={(e) => { e.preventDefault(); void change({ trackers: [tracker] }, 'Tracker added.').then(() => { if (!error) tracker = '' }) }}>
          <input class="grow" aria-label="Address of another tracker" placeholder="udp://tracker.example.org:1337/announce" bind:value={tracker} autocapitalize="off" spellcheck="false" /><button disabled={busy || !tracker.trim()}>Add tracker</button>
        </form>
      {/if}
    {/if}
    {#if can('peers')}
      <h3>Connected to {d.peers.length === 1 ? 'one person' : `${d.peers.length} people`}</h3>
      {#if d.peers.length}
        <div class="scroll"><table>
          <thead><tr><th>Address</th><th>Program</th><th>Has</th><th>From them</th><th>To them</th></tr></thead>
          <tbody>{#each d.peers.slice(0, 100) as p (p.address)}<tr><td>{p.address}</td><td>{p.client}</td><td>{percent(p.done)}</td><td>{p.down ? speed(p.down) : ''}</td><td>{p.up ? speed(p.up) : ''}</td></tr>{/each}</tbody>
        </table></div>
      {/if}
    {/if}
    {#if saved}<p role="status">{saved}</p>{/if}
  {:else if !error}<p class="muted">Loading…</p>{/if}
</div>

<style>
  .box { border-top: 1px solid var(--line); padding-top: 16px; }
  dl { display: grid; grid-template-columns: max-content 1fr; gap: 4px 20px; margin: 0; }
  dt { color: var(--muted); }
  dd { margin: 0; min-width: 0; }
  h3 { font-size: 1rem; }
  .grow { flex: 1 1 240px; min-width: 0; display: grid; gap: 2px; }
  .fit { width: auto; }
  .pair { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 240px), 1fr)); gap: 16px; align-items: end; }
  .scroll { overflow-x: auto; }
  table { border-collapse: collapse; width: 100%; font-size: 0.9rem; font-variant-numeric: tabular-nums; }
  th, td { text-align: left; padding: 6px 16px 6px 0; white-space: nowrap; }
  th { color: var(--muted); font-weight: 500; }
</style>
