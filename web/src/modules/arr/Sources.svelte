<script lang="ts">
  import { get } from '../../lib/api'
  import { when } from '../../lib/format'
  import Docs from './Docs.svelte'
  import { split, words, type Indexer, type Stats } from './types'

  let stats = $state<Stats[]>([])
  const load = () => void get<Stats[]>('/api/arr/indexers/stats').then((s) => (stats = s), () => {})
  const blank = (): Indexer => ({ id: 0, name: '', protocol: 'torrent', url: '', apiKey: '', categories: [], priority: 25, enabled: true, rss: true, search: true, proxy: '', queryLimit: 0, grabLimit: 0, minSeeders: 1, seedRatio: 0, seedHours: 0, tags: [] })
  const status = (x: Indexer) => {
    const s = stats.find((s) => s.indexerId === x.id)
    if (!x.enabled) return 'Switched off'
    if (s?.until && s.until > Date.now()) return `Left alone until ${when(s.until)}: ${s.error}`
    return [x.protocol === 'usenet' ? 'Newznab, for Usenet' : 'Torznab, for torrents', s && s.searches ? `${s.searches} searches, ${s.grabs} downloads, ${s.errors} errors in 30 days` : ''].filter(Boolean).join(' · ')
  }
</script>

<section class="panel stack">
  <p class="muted">A source is a search site you have an account with, or your own Prowlarr or Jackett. Set it up once here, and every part of Video Plus uses it. Only add sources that offer what you have the right to download.</p>
  <Docs path="indexers" one="a source" empty="No sources yet." name={(x: Indexer) => x.name} detail={status} {blank} tests changed={load}>
    {#snippet form(x)}
      <label>Name<input bind:value={x.name} required /></label>
      <label>Type<select bind:value={x.protocol}><option value="torrent">Torznab, for torrents</option><option value="usenet">Newznab, for Usenet</option></select></label>
      <label>Address<input type="url" bind:value={x.url} placeholder="https://example.org/api" required /></label>
      <label>API key<input type="password" autocomplete="off" bind:value={x.apiKey} /></label>
      <label class="check"><input type="checkbox" bind:checked={x.enabled} />Use this source</label>
      <details>
        <summary>More</summary>
        <div class="stack">
          <label class="check"><input type="checkbox" bind:checked={x.search} />Use it for searches</label>
          <label class="check"><input type="checkbox" bind:checked={x.rss} />Check it for new releases</label>
          <div class="pair">
            <label>Order, 1 is asked first<input type="number" min="1" max="50" bind:value={x.priority} /></label>
            <label>Searches a day, 0 for no limit<input type="number" min="0" bind:value={x.queryLimit} /></label>
            <label>Downloads a day, 0 for no limit<input type="number" min="0" bind:value={x.grabLimit} /></label>
            {#if x.protocol === 'torrent'}
              <label>Fewest seeders<input type="number" min="0" bind:value={x.minSeeders} /></label>
              <label>Share until this ratio, 0 leaves it to the program<input type="number" min="0" step="0.1" bind:value={x.seedRatio} /></label>
              <label>Share for this many hours, 0 leaves it to the program<input type="number" min="0" bind:value={x.seedHours} /></label>
            {/if}
          </div>
          <label>Categories, separated by commas. Empty uses the usual ones<input value={x.categories.join(', ')} onchange={(e) => (x.categories = split(e.currentTarget.value).map(Number).filter(Boolean))} /></label>
          <label>Proxy<input bind:value={x.proxy} placeholder="http://, https:// or socks5://" autocomplete="off" /></label>
          <label>Only for titles with one of these tags<input value={words(x.tags)} onchange={(e) => (x.tags = split(e.currentTarget.value))} /></label>
        </div>
      </details>
    {/snippet}
  </Docs>
</section>

<style>
  summary { cursor: pointer; padding: 10px 0; }
  .pair { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 220px), 1fr)); gap: 16px; align-items: end; }
</style>
