<script lang="ts">
  import { api, get, message } from '../lib/api'

  let { ids, kind, done }: { ids: number[]; kind: string; done: (did: boolean) => void } = $props()
  type Move = { from: string; to: string }
  type Plan = Move & { id: number; sidecars: Move[]; problem: string; done: boolean }
  type Pattern = { folder: string; season: string; file: string }

  let set = $state<Pattern>({ folder: '', season: '', file: '' }) // as in Settings
  let pattern = $state<Pattern>({ folder: '', season: '', file: '' })
  let plans = $state<Plan[] | null>(null)
  let same = $state(0)
  let more = $state(false)
  let skip = $state<Record<number, boolean>>({})
  let renamed = $state<Plan[]>([])
  let undone = $state(false)
  let busy = $state(false)
  let at = $state(0)
  let error = $state('')
  $effect(() => { get<Pattern>(`/api/files/names?kind=${kind}`).then((p) => { set = p; pattern = { ...p } }, (e) => (error = message(e))) })

  const words: Record<string, string[]> = {
    movies: ['{Movie Title}', '{Movie TitleThe}', '{Release Year}', '{Quality Full}', '{MediaInfo Simple}', '{Edition Tags}', '{Release Group}', '{TmdbId}', '{ImdbId}'],
    music: ['{Artist Name}', '{Album Title}', '{Album Year}', '{Album Type}', '{track:00}', '{Track Title}', '{Track ArtistName}', '{Quality Full}'],
    books: ['{Title}', '{Unit Title}', '{Release Year}'],
  }
  const hints = $derived(words[kind] ?? words[kind === 'audiobooks' ? 'books' : ''] ?? ['{Series Title}', '{season:00}', '{episode:00}', '{absolute:000}', '{Episode Title}', '{Air-Date}', '{Quality Full}', '{MediaInfo Simple}', '{Release Group}'])

  async function run(fn: () => Promise<void>) {
    busy = true
    error = ''
    try { await fn() } catch (e) { error = message(e) }
    busy = false
  }
  const preview = () => run(async () => {
    const n = await api<{ files: Plan[]; same: number; more: boolean }>('POST', '/api/files/names', { ids, pattern })
    plans = n.files; same = n.same; more = n.more; skip = {}; renamed = []; undone = false
  })
  const good = $derived((plans ?? []).filter((p) => !p.problem && !skip[p.id]))

  // A few hundred at a time, so that one request never takes minutes.
  async function move(files: { id: number; to: string }[]) {
    const out: Plan[] = []
    for (at = 0; at < files.length; at += 200) {
      const did = await api<Plan[]>('POST', '/api/files/rename', { files: files.slice(at, at + 200), apply: true })
      out.push(...did)
      const bad = did.find((p) => p.problem)
      if (bad) { error = `${bad.from}: ${bad.problem}`; break }
    }
    return out.filter((p) => p.done)
  }
  const apply = () => run(async () => {
    renamed = await move(good.map((p) => ({ id: p.id, to: p.to })))
    plans = null
  })
  const undo = () => run(async () => {
    const back = await move(renamed.map((p) => ({ id: p.id, to: p.from })).reverse())
    undone = back.length === renamed.length
  })
</script>

<form class="stack" onsubmit={(e) => { e.preventDefault(); void preview() }}>
  <p class="muted">Files get their names from these patterns. Words in braces are filled in. You see every new name before anything is renamed, nothing is replaced or deleted, and you can undo it afterwards.</p>
  <div class="two">
    <label>Folder<input bind:value={pattern.folder} placeholder={set.folder} oninput={() => (plans = null)} /></label>
    {#if set.season}<label>{kind === 'music' ? 'Folder for an album' : kind === 'audiobooks' ? 'Folder for a book' : 'Folder for a season'}<input bind:value={pattern.season} placeholder={set.season} oninput={() => (plans = null)} /></label>{/if}
    <label>File<input bind:value={pattern.file} placeholder={set.file} oninput={() => (plans = null)} /></label>
  </div>
  <div class="row words">{#each hints as w (w)}<button type="button" title="Add to the file name" onclick={() => { pattern.file += ` ${w}`; plans = null }}>{w}</button>{/each}</div>
  <div class="row"><button class={{ primary: !plans }} disabled={busy}>{busy && !plans && !renamed.length ? 'Working…' : 'Preview'}</button><button type="button" class="quiet" onclick={() => done(renamed.length > 0)}>Close</button></div>
</form>
{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if plans}
  <p role="status">{plans.length} {plans.length === 1 ? 'file gets' : 'files get'} a new name{same ? `, ${same} already ${same === 1 ? 'has' : 'have'} it` : ''}.{more ? ' Only the first 2,000 files are shown. Rename these, then preview again for the rest.' : ''}</p>
  <ul class="list">
    {#each plans as p (p.id)}
      <li class="break">
        <label class="check"><input type="checkbox" checked={!skip[p.id] && !p.problem} disabled={!!p.problem} onchange={(e) => (skip[p.id] = !e.currentTarget.checked)} />
          <span><span class="muted">{p.from}</span><br />{p.to}
            {#if p.sidecars.length}<small class="muted"><br />and {p.sidecars.length} {p.sidecars.length === 1 ? 'file' : 'files'} that {p.sidecars.length === 1 ? 'belongs' : 'belong'} to it</small>{/if}
            {#if p.problem}<br /><span class="error">{p.problem}</span>{/if}</span></label>
      </li>
    {/each}
  </ul>
  {#if good.length}<div><button class="primary" disabled={busy} onclick={apply}>{busy ? `Renaming, ${at} done…` : `Rename ${good.length} ${good.length === 1 ? 'file' : 'files'}`}</button></div>{/if}
{/if}
{#if renamed.length}
  <div class="row"><p role="status">{undone ? 'The old names are back.' : `${renamed.length} ${renamed.length === 1 ? 'file was' : 'files were'} renamed.`}</p>{#if !undone}<button disabled={busy} onclick={undo}>Undo</button>{/if}</div>
{/if}

<style>
  .two { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 260px), 1fr)); gap: 12px 16px; }
  .words { gap: 6px; }
  .words button { min-height: 30px; padding: 0 10px; font-size: 0.8rem; }
  .list { max-height: 45vh; overflow: auto; font-size: 0.875rem; }
  .list > li { padding: 6px 0; }
</style>
