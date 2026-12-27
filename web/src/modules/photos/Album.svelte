<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { onUpdate } from '../../lib/app.svelte'
  import { go } from '../../lib/router.svelte'
  import Dialog from './Dialog.svelte'
  import Grid from './Grid.svelte'
  import RuleForm from './RuleForm.svelte'
  import Tabs from './Tabs.svelte'
  import { plural, type Album, type Named } from './api'

  type Link = { id: number; url: string; upload: boolean; createdAt: number; expiresAt: number | null }
  let { params }: { params: { id: string } } = $props()
  const path = $derived(`/api/photos/albums/${Number(params.id)}`)
  let album = $state<Album | null>(null)
  let error = $state('')
  let open = $state<'' | 'share' | 'edit' | 'delete'>('')
  let accounts = $state<Named[]>([])
  let links = $state<Link[]>([])
  let days = $state(30)
  let copied = $state(0)
  let name = $state('')
  let rule = $state({})

  async function load() { try { album = await get<Album>(path) } catch (e) { error = message(e) } }
  $effect(() => { void path; void load() })
  $effect(() => onUpdate(({ type }) => { if (type === 'photos.changed') void load() }))

  async function run(fn: () => Promise<unknown>) {
    error = ''
    try { await fn() } catch (e) { error = message(e) }
  }
  const share = () => run(async () => {
    open = 'share'
    ;[accounts, links] = await Promise.all([get<Named[]>('/api/photos/accounts'), get<Link[]>(path + '/links')])
  })
  const members = (id: number, value: string) => run(async () => {
    const rest = album!.members.filter((m) => m.id !== id)
    if (value) rest.push({ id, name: '', canAdd: value === 'add' })
    album = await api<Album>('PUT', path + '/members', { members: rest })
  })
  const link = (upload: boolean) => run(async () => { links = await api<Link[]>('POST', path + '/links', { upload, days }) })
  const full = (l: Link) => new URL(l.url, window.location.origin).href
  const copy = (l: Link) => run(async () => { await navigator.clipboard.writeText(full(l)); copied = l.id })
</script>

<Tabs />
<div class="stack">
  {#if error && !open}<p class="error" role="alert">{error}</p>{/if}
  {#if album}
    <div class="row spread">
      <div><h1 class="break">{album.name}</h1><p class="muted">{plural(album.count, 'photo')}{album.rule ? ' · Automatic' : ''}{album.mine ? '' : ` · From ${album.owner}`}</p></div>
      {#if album.mine}<div class="row"><button class="primary" onclick={share}>Share</button><button onclick={() => { name = album!.name; rule = { ...album!.rule }; open = 'edit' }}>Edit</button><button class="danger" onclick={() => (open = 'delete')}>Delete</button></div>{/if}
    </div>
    <Grid query="album={album.id}" {album} empty="This album is empty." />
  {/if}
</div>

{#if open === 'share' && album}
  <Dialog title="Share {album.name}" close={() => (open = '')}>
    <h3>People with an account</h3>
    {#if accounts.length}
      <ul class="list">{#each accounts as a (a.id)}
        {const m = $derived(album.members.find((x) => x.id === a.id))}
        <li><span class="break">{a.name}</span><select aria-label="What {a.name} can do" value={m ? (m.canAdd ? 'add' : 'look') : ''} onchange={(e) => members(a.id, e.currentTarget.value)}>
          <option value="">Not shared</option><option value="look">Can look</option>{#if !album.rule}<option value="add">Can look and add</option>{/if}</select></li>
      {/each}</ul>
    {:else}<p class="muted">Nobody else has an account here yet.</p>{/if}
    <h3>Links for anyone</h3>
    <p class="muted">Whoever has the link can use it without an account. Places and other details are left out of what they see.</p>
    <label>Works for<select bind:value={days}><option value={7}>7 days</option><option value={30}>30 days</option><option value={365}>A year</option><option value={0}>Until you stop it</option></select></label>
    <div class="row"><button onclick={() => link(false)}>Link to look</button>{#if !album.rule}<button onclick={() => link(true)}>Link to send photos</button>{/if}</div>
    <ul class="list">{#each links as l (l.id)}
      <li class="link"><div><strong>{l.upload ? 'Send photos' : 'Look'}</strong> <span class="muted">{l.expiresAt ? `until ${new Date(l.expiresAt).toLocaleDateString()}` : 'no end date'}</span><input readonly aria-label="Address" value={full(l)} onfocus={(e) => e.currentTarget.select()} /></div>
        <div class="row">{#if window.isSecureContext}<button onclick={() => copy(l)}>{copied === l.id ? 'Copied' : 'Copy'}</button>{/if}<button class="danger" onclick={() => run(async () => { links = await api<Link[]>('DELETE', `${path}/links/${l.id}`) })}>Stop</button></div></li>
    {/each}</ul>
    {#if error}<p class="error" role="alert">{error}</p>{/if}
  </Dialog>
{:else if open === 'edit' && album}
  <Dialog title="Edit album" close={() => (open = '')}>
    <form class="stack" onsubmit={(e) => { e.preventDefault(); void run(async () => { album = await api<Album>('PUT', path, { name, rule: album!.rule ? rule : null }); open = '' }) }}>
      <label>Name<input bind:value={name} required maxlength="200" /></label>
      {#if album.rule}<RuleForm bind:rule />{/if}
      <div><button class="primary">Save</button></div>
    </form>
    {#if error}<p class="error" role="alert">{error}</p>{/if}
  </Dialog>
{:else if open === 'delete' && album}
  <Dialog title="Delete this album?" close={() => (open = '')}>
    <p>The photos stay in the timeline. Links to the album stop working.</p>
    <div class="row"><button class="danger" onclick={() => run(async () => { await api('DELETE', path); go('/photos/albums') })}>Delete album</button><button onclick={() => (open = '')}>Keep it</button></div>
    {#if error}<p class="error" role="alert">{error}</p>{/if}
  </Dialog>
{/if}

<style>
  h3 { font-size: 1rem; }
  .list select { width: auto; }
  .link { flex-wrap: wrap; }
  .link > div:first-child { flex: 1 1 260px; }
</style>
