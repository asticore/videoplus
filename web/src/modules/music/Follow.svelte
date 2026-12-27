<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { onUpdate } from '../../lib/app.svelte'
  import { bytes } from '../../lib/format'
  import { go } from '../../lib/router.svelte'
  import { kindName, type FollowDetail, type Profile, type Queue, type Release, type Unit } from './api'

  let { params }: { params: { id: string } } = $props()
  let artist = $state<FollowDetail | null>(null)
  let queue = $state<Queue['downloads']>([])
  let profiles = $state<Profile[]>([])
  let choosing = $state<Unit | null>(null)
  let releases = $state<Release[] | null>(null)
  let problems = $state<string[]>([])
  let removing = $state(false)
  let busy = $state(false)
  let error = $state('')
  let note = $state('')
  const base = $derived(`/api/arr/titles/${params.id}`)
  const units = $derived([...(artist?.unitList ?? [])].sort((a, b) => b.released.localeCompare(a.released)))
  const today = new Date().toISOString().slice(0, 10)

  async function load() {
    const [a, q] = await Promise.all([get<FollowDetail>(base), get<Queue>('/api/arr/queue')])
    artist = a
    queue = q.downloads.filter((d) => d.titleId === a.id && d.state !== 'imported' && d.state !== 'failed')
  }
  async function run(fn: () => Promise<unknown>, done = '') {
    busy = true
    error = note = ''
    try { await fn(); note = done } catch (e) { error = message(e) }
    busy = false
  }
  $effect(() => { void run(load) })
  void get<Profile[]>('/api/arr/profiles').then((p) => (profiles = p.filter((x) => x.kind === 'music')), (e) => (error = message(e)))
  $effect(() => onUpdate((u) => { if (u.type === 'arr.titles' || u.type === 'arr.queue') void load().catch(() => {}) }))

  const edit = (change: object) => run(async () => { await api('PUT', '/api/arr/titles', { ids: [artist!.id], ...change }); await load() })
  const monitor = (u: Unit, on: boolean) => run(async () => { await api('PUT', '/api/arr/units', { ids: [u.id], monitored: on }); await load() })
  const search = (ids: number[]) => run(() => api('POST', base + '/search', { units: ids }), 'Searching. The best release is downloaded when one is found.')
  function choose(u: Unit) {
    choosing = u
    releases = null
    problems = []
    void run(async () => {
      const r = await get<{ releases: Release[]; problems: { indexer: string; error: string }[] }>(`${base}/releases?units=${u.id}`)
      if (choosing !== u) return
      releases = r.releases
      problems = r.problems.map((p) => `${p.indexer}: ${p.error}`)
    })
  }
  const grab = (r: Release) => run(async () => { await api('POST', base + '/grab', { key: r.key, units: r.units.length ? r.units : [choosing!.id] }); choosing = null; await load() }, 'Sent to the download program.')
  const remove = (files: boolean) => run(async () => { await api('DELETE', base + (files ? '?files=1' : '')); go('/music/find') })

  function status(u: Unit): string {
    const d = queue.find((q) => q.units.includes(u.id))
    if (d?.state === 'attention') return `Needs you: ${d.message}`
    if (d) return d.state === 'importing' ? 'Importing' : d.size ? `Downloading, ${Math.round((1 - d.remaining / d.size) * 100)}%` : 'Downloading'
    if (u.file) return `${u.file.quality} · ${bytes(u.file.size)}`
    if (!u.released || u.released > today) return 'Not out yet'
    return u.monitored ? 'Wanted' : 'Not followed'
  }
</script>

<div class="stack">
  <p><a class="up" href="/music/find">Find music</a></p>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if note}<p role="status">{note}</p>{/if}
  {#if artist}
    <div class="row spread">
      <div><h1>{artist.title}</h1><p class="muted">{[artist.overview, artist.genres.join(', ')].filter(Boolean).join(' · ')}</p></div>
      <div class="row">
        {#if artist.itemId}<a class="button" href="/music/artist/{artist.itemId}">Open in your music</a>{/if}
        <button class="primary" disabled={busy} onclick={() => search([])}>Look for wanted records</button>
      </div>
    </div>
    <div class="panel row options">
      <label class="check"><input type="checkbox" checked={artist.monitored} disabled={busy} onchange={(e) => edit({ monitored: e.currentTarget.checked })} /> Follow</label>
      <label class="check"><input type="checkbox" checked={artist.monitorNew} disabled={busy} onchange={(e) => edit({ monitorNew: e.currentTarget.checked })} /> Get new records</label>
      <label>Quality <select value={artist.profileId} disabled={busy} onchange={(e) => edit({ profileId: Number(e.currentTarget.value) })}>{#each profiles as p (p.id)}<option value={p.id}>{p.name}</option>{/each}</select></label>
      <button disabled={busy} onclick={() => run(async () => { await api('POST', base + '/refresh'); await load() }, 'Up to date.')}>Refresh</button>
      {#if removing}
        <span>Stop following {artist.title}?</span>
        <button disabled={busy} onclick={() => remove(false)}>Yes, keep the files</button>
        <button class="danger" disabled={busy} onclick={() => remove(true)}>Yes, and move the files to the recycle bin</button>
        <button class="quiet" onclick={() => (removing = false)}>Cancel</button>
      {:else}<button class="quiet danger" onclick={() => (removing = true)}>Stop following</button>{/if}
    </div>
    <ul class="list">
      {#each units as u (u.id)}
        <li>
          <label class="check unit">
            <input type="checkbox" checked={u.monitored} disabled={busy} onchange={(e) => monitor(u, e.currentTarget.checked)} aria-label="Follow {u.title}" />
            <span class="break"><strong>{u.title}</strong><br /><span class="muted">{[u.released.slice(0, 4), kindName(u.extra.kind), status(u)].filter(Boolean).join(' · ')}</span></span>
          </label>
          <span class="row">
            <button disabled={busy} onclick={() => search([u.id])} aria-label="Look for {u.title}">Look</button>
            <button disabled={busy} onclick={() => (choosing === u ? (choosing = null) : choose(u))} aria-expanded={choosing?.id === u.id} aria-label="Choose a release of {u.title}">Choose</button>
          </span>
        </li>
        {#if choosing?.id === u.id}
          <li class="releases">
            {#if !releases}<p class="muted">{busy ? 'Searching…' : 'The search did not work.'}</p>
            {:else}
              {#each problems as p (p)}<p class="error">{p}</p>{/each}
              <ul class="list">
                {#each releases as r (r.key)}
                  <li>
                    <span class="break">{r.title}<br />
                      <span class="muted">{[r.release.quality.name, r.size ? bytes(r.size) : '', r.indexer, r.seeders != null ? `${r.seeders} sharing` : ''].filter(Boolean).join(' · ')}</span>
                      {#if r.rejections.length}<br /><span class="muted">{r.rejections.map((x) => x.text).join('. ')}</span>{/if}
                    </span>
                    <button class={{ primary: r.accepted }} disabled={busy} onclick={() => grab(r)}>Download</button>
                  </li>
                {:else}<li class="muted">Nothing was found.</li>{/each}
              </ul>
            {/if}
          </li>
        {/if}
      {:else}<li class="muted">There are no records of the types you follow. You can choose more in Settings, Music.</li>{/each}
    </ul>
  {/if}
</div>

<style>
  .up { text-decoration: underline; text-underline-offset: 3px; }
  .options { align-items: center; }
  .options label:not(.check) { display: flex; align-items: center; gap: 10px; }
  .options select { width: auto; }
  .unit { flex: 1 1 260px; min-width: 0; }
  .list > li { flex-wrap: wrap; }
  .releases { display: block !important; padding-left: 24px !important; }
  .releases .list li { flex-wrap: nowrap; }
</style>
