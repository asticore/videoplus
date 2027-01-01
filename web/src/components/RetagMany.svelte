<script lang="ts">
  import { api, message } from '../lib/api'

  let { ids, done }: { ids: number[]; done: (did: boolean) => void } = $props()
  type Change = { field: string; from: string; to: string }
  type Plan = { id: number; rel: string; changes: Change[]; problem: string; done: boolean }

  const names: Record<string, string> = { title: 'Title', artist: 'Artist', albumArtist: 'Album artist', album: 'Album', year: 'Year', track: 'Track number', disc: 'Disc number', genre: 'Genre' }
  let fields = $state(Object.keys(names).filter((f) => f !== 'genre'))
  let plans = $state<Plan[] | null>(null)
  let same = $state(0)
  let more = $state(false)
  let skip = $state<Record<number, boolean>>({})
  let written = $state<number[]>([])
  let undone = $state(false)
  let busy = $state(false)
  let at = $state(0)
  let error = $state('')

  async function run(fn: () => Promise<void>) {
    busy = true
    error = ''
    try { await fn() } catch (e) { error = message(e) }
    busy = false
  }
  const preview = () => run(async () => {
    const n = await api<{ files: Plan[]; same: number; more: boolean }>('POST', '/api/music/tags/preview', { ids, fields })
    plans = n.files; same = n.same; more = n.more; skip = {}; written = []; undone = false
  })
  const good = $derived((plans ?? []).filter((p) => !p.problem && !skip[p.id]))

  // Every file is copied, so a few at a time.
  async function send(path: string, files: number[], each: (id: number) => void) {
    const bad: Plan[] = []
    for (at = 0; at < files.length; at += 20) {
      for (const p of await api<Plan[]>('POST', path, { files: files.slice(at, at + 20), fields })) if (p.done) each(p.id); else if (p.problem) bad.push(p)
    }
    if (bad.length) error = `${bad[0].rel}: ${bad[0].problem}${bad.length > 1 ? ` The same goes for ${bad.length - 1} more.` : ''}`
  }
  const apply = () => run(async () => {
    const files = good.map((p) => p.id)
    written = []
    await send('/api/music/tags', files, (id) => written.push(id))
    plans = null
  })
  const undo = () => run(async () => {
    const left = new Set(written)
    await send('/api/music/tags/undo', [...written], (id) => left.delete(id))
    undone = !left.size
  })
</script>

<form class="stack" onsubmit={(e) => { e.preventDefault(); void preview() }}>
  <p class="muted">Writes what the library shows into the MP3 and FLAC files themselves, so that other players show it too. You see every change first. The sound, covers and all other tags stay as they are, and you can undo it.</p>
  <div class="row">{#each Object.entries(names) as [f, name] (f)}<label class="check"><input type="checkbox" value={f} bind:group={fields} onchange={() => (plans = null)} /> {name}</label>{/each}</div>
  <div class="row"><button class={{ primary: !plans }} disabled={busy || !fields.length}>{busy && !plans && !written.length ? 'Reading the files…' : 'Preview'}</button><button type="button" class="quiet" onclick={() => done(written.length > 0)}>Close</button></div>
</form>
{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if plans}
  <p role="status">{plans.length} {plans.length === 1 ? 'file' : 'files'} to change{same ? `, ${same} ${same === 1 ? 'is' : 'are'} right already` : ''}.{more ? ' Only the first 1,000 files were read. Choose fewer titles for the rest.' : ''}</p>
  <ul class="list">
    {#each plans as p (p.id)}
      <li class="break">
        <label class="check"><input type="checkbox" checked={!skip[p.id] && !p.problem} disabled={!!p.problem} onchange={(e) => (skip[p.id] = !e.currentTarget.checked)} />
          <span><span class="muted">{p.rel}</span>
            {#each p.changes as c (c.field)}<br />{names[c.field]}: <span class="muted">{c.from || 'empty'}</span> → {c.to}{/each}
            {#if p.problem}<br /><span class="error">{p.problem}</span>{/if}</span></label>
      </li>
    {/each}
  </ul>
  {#if good.length}<div><button class="primary" disabled={busy} onclick={apply}>{busy ? `Writing, ${at} done…` : `Write tags to ${good.length} ${good.length === 1 ? 'file' : 'files'}`}</button></div>{/if}
{/if}
{#if written.length}
  <div class="row"><p role="status">{undone ? 'The old tags are back.' : `${written.length} ${written.length === 1 ? 'file has' : 'files have'} new tags.`}</p>{#if !undone}<button disabled={busy} onclick={undo}>Undo</button>{/if}</div>
{/if}

<style>
  .list { max-height: 45vh; overflow: auto; font-size: 0.875rem; }
  .list > li { padding: 6px 0; }
</style>
