<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { bytes, language } from '../../lib/format'
  import { ago, type Shown, type ShownResults } from './types'

  let { title, units, name, close }: { title: number; units: number[]; name: string; close: () => void } = $props()
  let results = $state<ShownResults | null>(null)
  let error = $state('')
  let sort = $state<'best' | 'size' | 'age' | 'seeders'>('best')
  let hide = $state(false)
  let term = $state('')
  let quality = $state('')
  let source = $state('')
  let type = $state('')
  let sent = $state<Record<string, string>>({})

  // The parent makes a new one of these for every search.
  // svelte-ignore state_referenced_locally
  get<ShownResults>(`/api/arr/titles/${title}/releases${units.length ? `?units=${units.join(',')}` : ''}`).then((r) => (results = r), (e) => (error = message(e)))

  const shown = $derived.by(() => {
    const l = (results?.releases ?? []).filter((r) => (!hide || r.accepted) && (!quality || r.release.quality.name === quality) && (!source || r.indexer === source)
      && (type === '' || (type === 'pack' ? r.release.pack : type === 'single' ? !r.release.pack : r.protocol === type)) && term.toLowerCase().split(/\s+/).every((w) => r.title.toLowerCase().includes(w)))
    if (sort === 'size') return l.sort((a, b) => b.size - a.size)
    if (sort === 'age') return l.sort((a, b) => b.published - a.published)
    if (sort === 'seeders') return l.sort((a, b) => (b.seeders ?? -1) - (a.seeders ?? -1))
    return l
  })
  const qualities = $derived([...new Set(results?.releases.map((r) => r.release.quality.name))])
  const sources = $derived([...new Set(results?.releases.map((r) => r.indexer))].sort())
  const packs = $derived(results?.releases.some((r) => r.release.pack) ?? false)
  async function take(r: Shown) {
    sent[r.key] = 'Sending…'
    error = ''
    try {
      await api('POST', `/api/arr/titles/${title}/grab`, { key: r.key, units: r.label ? [] : units })
      sent[r.key] = 'In the queue'
    } catch (e) { delete sent[r.key]; error = message(e) }
  }
</script>

<section class="panel stack">
  <div class="row spread"><h2>Releases for {name}{results ? ` (${shown.length === results.releases.length ? shown.length : `${shown.length} of ${results.releases.length}`})` : ''}</h2><button class="quiet" onclick={close}>Close</button></div>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if results}
    {#each results.problems as p (p.indexer)}<p class="error">{p.indexer}: {p.error}</p>{/each}
    {#if results.releases.length}
      <div class="row">
        <select class="fit" aria-label="Order" bind:value={sort}><option value="best">Best first</option><option value="size">Largest first</option><option value="age">Newest first</option><option value="seeders">Most seeders first</option></select>
        {#if qualities.length > 1}<select class="fit" aria-label="Quality" bind:value={quality}><option value="">All qualities</option>{#each qualities as q (q)}<option>{q}</option>{/each}</select>{/if}
        {#if sources.length > 1}<select class="fit" aria-label="Source" bind:value={source}><option value="">All sources</option>{#each sources as x (x)}<option>{x}</option>{/each}</select>{/if}
        <select class="fit" aria-label="Type" bind:value={type}><option value="">Torrents and Usenet</option><option value="torrent">Torrents</option><option value="usenet">Usenet</option>{#if packs}<option value="pack">Whole seasons</option><option value="single">Single episodes</option>{/if}</select>
        <input class="term" type="search" placeholder="Words in the name" aria-label="Words in the name" bind:value={term} />
        <label class="check"><input type="checkbox" bind:checked={hide} />Hide what would be refused</label>
      </div>
    {/if}
    <ul class="list">
      {#each shown as r (r.key)}
        <li>
          <div class="grow">
            <span class="break">{#if r.infoUrl}<a class="link" href={r.infoUrl} target="_blank" rel="noreferrer noopener">{r.title}</a>{:else}{r.title}{/if}</span>
            <small class="muted">{[r.release.quality.name, bytes(r.size), r.published ? ago(r.published) : '', r.indexer, r.protocol === 'usenet' ? 'Usenet' : r.seeders === null ? 'Torrent' : `${r.seeders} seeders`, r.release.languages.map(language).join(', '), r.formats.length ? `${r.formats.join(', ')} (${r.score > 0 ? '+' : ''}${r.score})` : ''].filter(Boolean).join(' · ')}</small>
            {#if r.accepted}<small class="good">Meets your quality profile</small>{/if}
            {#each r.rejections as x (x.text)}<small class="warn">{x.text}</small>{/each}
          </div>
          {#if sent[r.key]}<span class="muted" role="status">{sent[r.key]}</span>
          {:else}<button class={{ primary: r.accepted }} onclick={() => take(r)}>{r.accepted ? 'Download' : 'Download anyway'}</button>{/if}
        </li>
      {:else}<li><p class="muted">{results.releases.length ? hide && !results.releases.some((x) => x.accepted) ? 'All of them would be refused.' : 'None of them match your filters.' : 'Your sources have nothing for this now. If you follow it, new releases are picked up as they appear.'}</p></li>{/each}
    </ul>
  {:else if !error}<p class="muted" role="status">Asking your sources…</p>{/if}
</section>

<style>
  .grow { flex: 1; min-width: 0; display: grid; gap: 2px; }
  .good { color: var(--good); }
  .warn { color: var(--accent); }
  .fit { width: auto; }
  .term { flex: 1; min-width: 160px; }
  .link { text-decoration: underline; text-underline-offset: 3px; }
  @media (max-width: 640px) { li { flex-wrap: wrap; } .grow { flex-basis: 100%; } }
</style>
