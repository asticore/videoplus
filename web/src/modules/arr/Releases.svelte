<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { bytes, language } from '../../lib/format'
  import { ago, type Shown, type ShownResults } from './types'

  let { title, units, name, close }: { title: number; units: number[]; name: string; close: () => void } = $props()
  let results = $state<ShownResults | null>(null)
  let error = $state('')
  let sort = $state<'best' | 'size' | 'age' | 'seeders'>('best')
  let hide = $state(false)
  let sent = $state<Record<string, string>>({})

  // The parent makes a new one of these for every search.
  // svelte-ignore state_referenced_locally
  get<ShownResults>(`/api/arr/titles/${title}/releases${units.length ? `?units=${units.join(',')}` : ''}`).then((r) => (results = r), (e) => (error = message(e)))

  const shown = $derived.by(() => {
    const l = (results?.releases ?? []).filter((r) => !hide || r.accepted)
    if (sort === 'size') return l.sort((a, b) => b.size - a.size)
    if (sort === 'age') return l.sort((a, b) => b.published - a.published)
    if (sort === 'seeders') return l.sort((a, b) => (b.seeders ?? -1) - (a.seeders ?? -1))
    return l
  })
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
  <div class="row spread"><h2>Releases for {name}</h2><button class="quiet" onclick={close}>Close</button></div>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if results}
    {#each results.problems as p (p.indexer)}<p class="error">{p.indexer}: {p.error}</p>{/each}
    {#if results.releases.length}
      <div class="row">
        <select class="fit" aria-label="Order" bind:value={sort}><option value="best">Best first</option><option value="size">Largest first</option><option value="age">Newest first</option><option value="seeders">Most seeders first</option></select>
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
      {:else}<li><p class="muted">{results.releases.length ? 'All of them would be refused.' : 'Your sources have nothing for this now. If you follow it, new releases are picked up as they appear.'}</p></li>{/each}
    </ul>
  {:else if !error}<p class="muted" role="status">Asking your sources…</p>{/if}
</section>

<style>
  .grow { flex: 1; min-width: 0; display: grid; gap: 2px; }
  .good { color: var(--good); }
  .warn { color: var(--accent); }
  .fit { width: auto; }
  .link { text-decoration: underline; text-underline-offset: 3px; }
  @media (max-width: 640px) { li { flex-wrap: wrap; } .grow { flex-basis: 100%; } }
</style>
