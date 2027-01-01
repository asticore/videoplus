<script lang="ts">
  import { api, message } from '../../lib/api'
  import type { Offered } from './types'

  // Takes the sources over from Prowlarr or Jackett, which know how to talk to
  // hundreds of sites.
  let { app, done, close }: { app: 'prowlarr' | 'jackett'; done: () => void; close: () => void } = $props()
  const name = $derived(app === 'prowlarr' ? 'Prowlarr' : 'Jackett')
  let url = $state('')
  let apiKey = $state('')
  let found = $state<Offered[] | null>(null)
  let picked = $state<string[]>([])
  let busy = $state(false)
  let error = $state('')

  async function ask(add: string[]) {
    busy = true
    error = ''
    try {
      found = await api<Offered[]>('POST', '/api/arr/indexers/connect', { app, url, apiKey, add })
      picked = found.filter((x) => !x.added).map((x) => x.id)
      if (add.length) done()
    } catch (e) { error = message(e) }
    busy = false
  }
</script>

<section class="stack box">
  <div class="row spread"><h2>Connect to {name}</h2><button class="quiet" onclick={close}>Close</button></div>
  <p class="muted">{name} is a free program that knows how to search hundreds of sites. Add your sites there, adult ones too, and then choose here which ones to use. It has to keep running.</p>
  <form class="stack" onsubmit={(e) => { e.preventDefault(); void ask([]) }}>
    <label>Address<input bind:value={url} placeholder={app === 'prowlarr' ? 'http://localhost:9696' : 'http://localhost:9117'} required autocapitalize="off" spellcheck="false" /></label>
    <label>API key. {app === 'prowlarr' ? 'It is in Prowlarr under Settings, General' : 'It is at the top of the Jackett page'}<input type="password" bind:value={apiKey} autocomplete="off" required /></label>
    <div><button class={{ primary: !found }} disabled={busy}>{busy && !found ? 'Asking…' : 'Show its sources'}</button></div>
  </form>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if found}
    <ul class="list">
      {#each found as x (x.id)}
        <li><label class="check"><input type="checkbox" value={x.id} bind:group={picked} disabled={x.added} /><span><strong>{x.name}</strong><small class="muted">{x.added ? 'Already here' : [x.protocol === 'usenet' ? 'Usenet' : 'Torrents', x.kinds.join(', ')].filter(Boolean).join(' · ')}</small></span></label></li>
      {:else}<li class="muted">{name} has no sources yet. Add some there first.</li>{/each}
    </ul>
    {#if found.some((x) => !x.added)}<div><button class="primary" disabled={busy || !picked.length} onclick={() => ask(picked)}>{busy ? 'Adding…' : `Add ${picked.length === 1 ? 'one source' : `${picked.length} sources`}`}</button></div>
    {:else if found.length}<p class="good" role="status">All of them are here.</p>{/if}
  {/if}
</section>

<style>
  .box { border-top: 1px solid var(--line); padding-top: 16px; }
  li span { display: grid; }
  .good { color: var(--good); }
</style>
