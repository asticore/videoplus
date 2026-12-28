<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { query, type Channel, type Group, type Link } from './api'

  const empty = { id: 0, name: '', mode: 'relay' as Link['mode'], logins: false, everything: true, groups: [] as number[], channels: [] as number[], maxStreams: 0 }
  let data = $state<{ publicUrl: string; links: Link[] } | null>(null)
  let groups = $state<Group[]>([])
  let form = $state<typeof empty | null>(null)
  let picked = $state<Channel[]>([])
  let found = $state<Channel[]>([])
  let q = $state('')
  let error = $state('')
  let copied = $state('')

  async function load() { try { data = await get('/api/livetv/links') } catch (e) { error = message(e) } }
  void load()
  void get<Group[]>('/api/livetv/groups').then((g) => (groups = g), (e) => (error = message(e)))

  $effect(() => {
    const text = q.trim()
    if (!text) { found = []; return }
    const wait = setTimeout(() => { void get<{ channels: Channel[] }>(`/api/livetv/channels?${query({ q: text, limit: 20 })}`).then((p) => (found = p.channels), () => {}) }, 250)
    return () => clearTimeout(wait)
  })
  async function edit(l: Link | null) {
    error = ''
    q = ''
    picked = []
    form = l ? { id: l.id, name: l.name, mode: l.mode, logins: l.logins, everything: l.everything, groups: [...l.groups], channels: [...l.channels], maxStreams: l.maxStreams } : { ...empty, groups: [], channels: [] }
    if (l?.channels.length) picked = (await Promise.all(l.channels.map((id) => get<Channel>(`/api/livetv/channels/${id}`).catch(() => null)))).filter((c) => c !== null)
  }
  async function save(e: SubmitEvent) {
    e.preventDefault()
    if (!form) return
    error = ''
    const { id, ...body } = form
    try {
      await api(id ? 'PUT' : 'POST', `/api/livetv/links${id ? `/${id}` : ''}`, { ...body, channels: picked.map((c) => c.id) })
      form = null
      await load()
    } catch (e) { error = message(e) }
  }
  async function remove(l: Link) {
    if (!confirm(`Stop sharing ${l.name}? Its address stops working for everyone who has it.`)) return
    try { await api('DELETE', `/api/livetv/links/${l.id}`) } catch (e) { error = message(e) }
    await load()
  }
  const base = $derived((data?.publicUrl || window.location.origin).replace(/\/$/, ''))
  const parts = (l: Link) => [
    { name: 'Playlist', url: `${base}/api/livetv/out/${l.token}/playlist.m3u`, help: 'For Video Plus, VLC, TiviMate, Kodi and other IPTV apps.' },
    { name: 'TV guide', url: `${base}/api/livetv/out/${l.token}/guide.xml`, help: 'XMLTV. Most apps find it through the playlist.' },
    ...(l.mode === 'relay' ? [{ name: 'Tuner for Plex, Jellyfin and Emby', url: `${base}/api/livetv/out/${l.token}`, help: 'Add it as an HDHomeRun by entering this address. Use the TV guide address above as its guide.' }] : []),
  ]
  async function copy(text: string) {
    try { await navigator.clipboard.writeText(text); copied = text } catch { prompt('Copy this address', text) }
  }
</script>

<p class="muted">Give a list of channels to another app or person. Whoever has the address can use it until you remove it. Only share channels that you are allowed to share.</p>
{#if error}<p class="error" role="alert">{error}</p>{/if}

{#if form}
  <form class="panel stack" onsubmit={save}>
    <h2>{form.id ? 'Change the list' : 'Share a list'}</h2>
    <label>Name<input bind:value={form.name} required maxlength="100" placeholder="Living room TV" /></label>
    <fieldset class="stack">
      <legend>How is the video sent?</legend>
      <label class="check"><input type="radio" bind:group={form.mode} value="relay" /><span>Through this server<br /><span class="muted">Works with every source. Your logins stay private and your connection limit is respected.</span></span></label>
      <label class="check"><input type="radio" bind:group={form.mode} value="addresses" /><span>As a list of addresses<br /><span class="muted">The other person connects to the provider. Your logins are taken out, so they enter their own.</span></span></label>
    </fieldset>
    {#if form.mode === 'addresses'}
      <label class="check"><input type="checkbox" bind:checked={form.logins} /> Include my logins and keys</label>
      {#if form.logins}<p class="error">Anyone with this list can then see your user name and password, and use your subscription.</p>{/if}
    {:else}
      <label>Channels at the same time<input type="number" min="0" max="1000" bind:value={form.maxStreams} /><span class="muted">0 allows as many as your sources do. This is also the number of tuners that Plex sees.</span></label>
    {/if}
    <label class="check"><input type="checkbox" bind:checked={form.everything} /> All channels that are not hidden</label>
    {#if !form.everything}
      <fieldset>
        <legend>Groups</legend>
        <div class="groups">{#each groups as g (g.id)}<label class="check"><input type="checkbox" bind:group={form.groups} value={g.id} /> {g.name} ({g.channels})</label>{/each}</div>
      </fieldset>
      <label>Add single channels<input type="search" bind:value={q} placeholder="Search channels" /></label>
      {#each found.filter((c) => !picked.some((p) => p.id === c.id)) as c (c.id)}<button type="button" class="pick" onclick={() => (picked = [...picked, c])}>+ {c.name}</button>{/each}
      {#if picked.length}<div class="row">{#each picked as c (c.id)}<button type="button" onclick={() => (picked = picked.filter((p) => p.id !== c.id))} aria-label="Leave out {c.name}">{c.name} ×</button>{/each}</div>{/if}
    {/if}
    <div class="row"><button class="primary">{form.id ? 'Save' : 'Make the list'}</button><button type="button" class="quiet" onclick={() => (form = null)}>Cancel</button></div>
  </form>
{:else}<div><button class="primary" onclick={() => edit(null)}>Share a list</button></div>{/if}

{#if data?.links.length && !data.publicUrl}<p class="muted">These addresses work on your own network. To use them elsewhere, set up your own address in Settings first.</p>{/if}
{#each data?.links ?? [] as l (l.id)}
  <section class="panel stack">
    <div>
      <h2>{l.name}</h2>
      <p class="muted">{l.count} channels · {l.mode === 'relay' ? `through this server · ${l.inUse} playing` : l.logins ? 'addresses with your logins' : 'addresses without your logins'}</p>
    </div>
    {#if l.private}<p>{l.private} channels are left out, because their address contains a secret key.</p>{/if}
    {#if l.local}<p>{l.local} channels are left out, because they only work on your own network. Share them through this server instead.</p>{/if}
    {#if l.needsLogin}<p>People need their own login for this provider. Video Plus asks for it when they add the list.</p>{/if}
    {#each parts(l) as p (p.name)}
      <div>
        <div class="row spread"><strong>{p.name}</strong><button onclick={() => copy(p.url)}>{copied === p.url ? 'Copied' : 'Copy'}</button></div>
        <code class="break">{p.url}</code>
        <p class="muted">{p.help}</p>
      </div>
    {/each}
    <div class="row"><button onclick={() => edit(l)}>Change</button><button class="quiet danger" onclick={() => remove(l)}>Stop sharing</button></div>
  </section>
{/each}

<style>
  fieldset { border: 1px solid var(--line); border-radius: var(--radius); padding: 12px 16px; margin: 0; min-width: 0; }
  input[type='radio'] { width: 20px; min-height: 20px; flex: none; accent-color: var(--accent); }
  .groups { max-height: 260px; overflow-y: auto; }
  .pick { justify-content: flex-start; }
  code { font-size: 0.875rem; }
</style>
