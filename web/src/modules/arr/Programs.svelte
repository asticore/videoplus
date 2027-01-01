<script lang="ts">
  import { get } from '../../lib/api'
  import Docs from './Docs.svelte'
  import DownloadRules from './DownloadRules.svelte'
  import Engine from './Engine.svelte'
  import { split, words, type Client, type ClientKind, type Overview } from './types'

  let kinds = $state<ClientKind[]>([])
  get<Overview>('/api/arr/overview').then((o) => (kinds = o.clients), () => {})
  const kindOf = (id: string) => kinds.find((k) => k.id === id)
  const blank = (k?: ClientKind): Client => ({ id: 0, name: k?.name ?? '', kind: k?.id ?? '', protocol: k?.protocol ?? '', url: k?.url ?? '', username: '', password: '', apiKey: '', category: 'videoplus', folder: '', priority: 1, enabled: true, removeDone: true, removeBad: true, paths: [], tags: [], paused: false, watch: '' })
  let list = $state<Client[]>([])
</script>

<section class="panel stack">
  <p class="muted">Video Plus downloads torrents itself. For Usenet, or to use a torrent program you already have, add it here.</p>
  <Docs path="clients" one="a program" empty="No download program yet." name={(x: Client) => x.name} detail={(x) => [kindOf(x.kind)?.name, x.url, x.enabled ? '' : 'switched off'].filter(Boolean).join(' · ')} blank={() => blank()} tests changed={(l) => (list = l)}>
    {#snippet start(open)}
      <h2>Add a program</h2>
      <div class="row">{#each kinds as k (k.id)}<button onclick={() => open(blank(k))}>{k.name}</button>{/each}</div>
    {/snippet}
    {#snippet form(x)}
      {const k = $derived(kindOf(x.kind))}
      <h2>{k?.name}</h2>
      <label>Name<input bind:value={x.name} required /></label>
      {#if k?.auth === 'none'}
        <label>Download folder. Leave empty to use the Video Plus data folder.<input bind:value={x.folder} /></label>
      {:else if k?.auth === 'folder'}
        <p class="muted">For a program that Video Plus can't talk to. It gets the {x.protocol === 'usenet' ? 'NZB' : 'torrent'} files through a folder that it watches, and Video Plus takes what is finished from another.</p>
        <label>Folder that the program watches<input bind:value={x.folder} required /></label>
        <label>Folder where it puts finished downloads<input bind:value={x.watch} required /></label>
      {:else}
        <label>Address<input type="url" bind:value={x.url} placeholder={k?.url} required /></label>
      {/if}
      {#if k?.auth === 'user'}<label>User name<input bind:value={x.username} autocomplete="off" /></label>{/if}
      {#if k?.auth === 'user' || k?.auth === 'password'}<label>Password<input type="password" bind:value={x.password} autocomplete="off" /></label>{:else if k?.auth === 'key'}<label>API key<input type="password" bind:value={x.apiKey} autocomplete="off" /></label>{/if}
      <label class="check"><input type="checkbox" bind:checked={x.enabled} />Use this program</label>
      <details open={x.paths.length > 0}>
        <summary>More</summary>
        <div class="stack">
          {#if k?.auth !== 'none' && k?.auth !== 'folder'}<label>Category, to tell these downloads apart from your own<input bind:value={x.category} /></label>{/if}
          <label>Order, 1 is used first<input type="number" min="1" max="50" bind:value={x.priority} /></label>
          {#if k?.auth !== 'folder'}<label class="check"><input type="checkbox" bind:checked={x.paused} />Add downloads paused, and wait until you start them</label>{/if}
          <label class="check"><input type="checkbox" bind:checked={x.removeDone} />Remove downloads that are in the library{k?.protocol === 'torrent' ? ' and have been shared enough' : ''} from the program. The downloaded files are kept</label>
          <label class="check"><input type="checkbox" bind:checked={x.removeBad} />Remove downloads that failed</label>
          {#if k?.auth !== 'none' && k?.auth !== 'folder'}
          <fieldset class="stack">
            <legend>Folder translation</legend>
            <p class="muted">Needed when the program runs in a container or on another computer, and calls the download folder something else than this computer does.</p>
            {#each x.paths as p, i (i)}
              <div class="paths">
                <label>{k?.name} says<input bind:value={p.from} placeholder="/downloads" /></label>
                <label>Here it is<input bind:value={p.to} placeholder="/volume1/downloads" /></label>
                <button type="button" class="quiet" onclick={() => x.paths.splice(i, 1)}>Remove</button>
              </div>
            {/each}
            <div><button type="button" onclick={() => x.paths.push({ from: '', to: '' })}>Add a folder</button></div>
          </fieldset>
          {/if}
          <label>Only for titles with one of these tags<input value={words(x.tags)} onchange={(e) => (x.tags = split(e.currentTarget.value))} /></label>
        </div>
      </details>
    {/snippet}
  </Docs>
</section>

{#if list.some((x) => x.kind === 'builtin')}
  <section class="panel stack"><h2>Built-in downloader</h2><Engine /></section>
{/if}
<section class="panel stack"><h2>All downloads</h2><DownloadRules /></section>

<style>
  summary { cursor: pointer; padding: 10px 0; }
  fieldset { border: 0; margin: 0; padding: 0; min-width: 0; }
  legend { padding: 0; margin-bottom: 8px; font-weight: 600; }
  .paths { display: grid; grid-template-columns: 1fr 1fr auto; gap: 12px; align-items: end; }
  @media (max-width: 560px) { .paths { grid-template-columns: minmax(0, 1fr); } }
</style>
