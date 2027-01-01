<script lang="ts">
  import { api, get, message, type Role } from '../../lib/api'
  import { app } from '../../lib/app.svelte'
  import Share from './Share.svelte'
  import { readPass, saveFile, type Pass } from './pass'

  type Link = { id: string; name: string; urls: string[] }
  type Person = { profile: string; name: string }
  let links = $state<Link[]>([])
  let people = $state<Record<string, Person[]>>({})
  let sharing = $state<Record<string, boolean>>({})
  let role = $state<Role>('member')
  let all = $state(true)
  let libraries = $state<number[]>([])
  let days = $state(7)
  let file = $state<HTMLInputElement>()
  let done = $state('')
  let error = $state('')

  const grant = () => ({ role, allLibraries: all, libraries: all ? [] : libraries, days })
  async function load() { links = await get<Link[]>('/api/network/links') }
  async function run(fn: () => Promise<unknown>, after = '') {
    error = done = ''
    try { await fn(); done = after } catch (e) { error = message(e) }
  }
  void run(load)

  const accessFile = (e: Event) => {
    e.preventDefault()
    void run(async () => saveFile('access.videoplus', await api<Pass>('POST', '/api/network/passes', grant())), 'Send the file to one person. It works once.')
  }
  const link = (e: Event) => {
    e.preventDefault()
    void run(async () => { await api('POST', '/api/network/links', await readPass(file!, 'link')); await load() }, 'Linked.')
  }
</script>

{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if done}<p class="good" role="status">{done}</p>{/if}

<form class="panel stack" onsubmit={accessFile}>
  <h2>Give someone access</h2>
  <p class="muted">Makes a small file with this server's address and a one-time code, and no password. With a server of their own, they add it under Your servers. Without one, they open <strong class="break">{window.location.origin}/start</strong> and choose it there.</p>
  <label>Type<select bind:value={role}><option value="member">Member</option><option value="child">Child</option><option value="guest">Guest</option></select></label>
  <div>
    <label class="check"><input type="checkbox" bind:checked={all} />Every library, including new ones</label>
    {#if !all}{#each app.libraries.filter((l) => !l.private) as l (l.id)}<label class="check"><input type="checkbox" value={l.id} bind:group={libraries} />{l.name}</label>{/each}{/if}
  </div>
  <label>Days it works<input type="number" min="1" max="90" bind:value={days} required /></label>
  <div><button class="primary">Save access file</button></div>
</form>

<section class="panel stack">
  <h2>Linked servers</h2>
  <p class="muted">Link with another owner to give their people libraries here, without making a file for each. Save a link file, and they open it here on their server. Or open theirs. Each owner also chooses what the other server may copy. <a href="/servers/copies">Copy from theirs</a></p>
  <div><button onclick={() => run(async () => saveFile('link.videoplus', await api<Pass>('POST', '/api/network/links/file')), 'Send the file to the other owner. It works once, for 2 days.')}>Save link file</button></div>
  <form class="row" onsubmit={link}>
    <input class="grow" type="file" aria-label="Link file from the other server" accept=".videoplus,application/json" bind:this={file} required />
    <button>Link</button>
  </form>
  <ul class="list">
    {#each links as l (l.id)}
      <li><div class="stack link">
        <div class="row">
          <strong class="grow">{l.name}</strong>
          <button onclick={() => run(async () => { people[l.id] = await get<Person[]>(`/api/network/links/${l.id}/people`) })}>People</button>
          <button aria-expanded={!!sharing[l.id]} onclick={() => (sharing[l.id] = !sharing[l.id])}>What it may copy</button>
          <button class="quiet danger" onclick={() => run(async () => { await api('DELETE', `/api/network/links/${l.id}`); await load() }, 'Unlinked. Accounts already made here stay.')}>Unlink</button>
        </div>
        {#if sharing[l.id]}<Share id={l.id} name={l.name} />{/if}
        {#if people[l.id]}
          {#if !people[l.id].length}<p class="muted">Nobody there has an account that can travel yet.</p>{/if}
          {#each people[l.id] as p (p.profile)}
            <div class="row">
              <span class="grow">{p.name}</span>
              <button onclick={() => run(() => api('POST', `/api/network/links/${l.id}/offers`, { profile: p.profile, ...grant() }), `Offered. ${p.name} accepts it under Your servers.`)}>Offer the access chosen above</button>
            </div>
          {/each}
        {/if}
      </div></li>
    {/each}
  </ul>
</section>

<style>
  .link { flex: 1; min-width: 0; }
</style>
