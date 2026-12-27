<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { onUpdate } from '../../lib/app.svelte'
  import { when } from '../../lib/format'

  type Computer = {
    id: number; name: string; main: boolean; online: boolean; paused: boolean; storage: boolean; worker: boolean; changes: boolean
    platform: string; version: string; lastSeenAt: number | null; folders: { library: string; path: string }[]
  }
  type JoinLink = { link: string; expiresAt: number; localOnly: boolean }

  let list = $state<Computer[]>([])
  let link = $state<JoinLink | null>(null)
  let before: number[] = [] // the computers there were when the link was made
  let joined = $state('')
  let copied = $state('')
  let renaming = $state<{ id: number; name: string } | null>(null)
  let removing = $state<number | null>(null)
  let error = $state('')

  async function load() {
    try {
      list = await get<Computer[]>('/api/computers')
      const added = link && list.find((c) => !before.includes(c.id))
      if (added) { joined = added.name; link = null }
    } catch (e) { error = message(e) }
  }
  void load()
  $effect(() => onUpdate(({ type }) => { if (type === 'computers.changed' || type.startsWith('library.')) void load() }))

  async function run(fn: () => Promise<unknown>) {
    error = ''
    try { await fn(); await load() } catch (e) { error = message(e) }
  }
  const add = () => run(async () => {
    before = list.map((c) => c.id)
    joined = copied = ''
    link = await api<JoinLink>('POST', '/api/computers/links')
  })
  const change = (c: Computer, name: string, paused: boolean) => run(async () => {
    await api('PUT', `/api/computers/${c.id}`, { name, paused })
    renaming = null
  })
  const remove = (c: Computer) => run(async () => { await api('DELETE', `/api/computers/${c.id}`); removing = null })
  async function copy(text: string) {
    // Browsers only allow copying on https or localhost.
    try { await navigator.clipboard.writeText(text); copied = text } catch { error = 'Your browser did not allow copying. Select the text and copy it.' }
  }

  const status = (c: Computer) => c.paused ? 'Paused' : c.online ? 'Online' : c.lastSeenAt ? `Offline since ${when(c.lastSeenAt)}` : 'Offline'
  const system = (p: string) => {
    const [os, cpu] = p.split('/')
    return p ? `${{ windows: 'Windows', darwin: 'macOS', linux: 'Linux' }[os] ?? os} (${cpu})` : ''
  }
  const does = (c: Computer) => [
    c.storage && (c.changes || c.main ? 'Shares files, new files can be saved' : 'Shares files, read only'), c.worker && 'Converts files',
  ].filter(Boolean).join(' · ')
</script>

{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if joined}<p role="status">{joined} is connected. If it shares files, add its folders to a library under <a class="link" href="/settings/libraries">Libraries</a>.</p>{/if}

{#each list as c (c.id)}
  <section class="panel stack">
    {#if renaming?.id === c.id}
      <form class="row" onsubmit={(e) => { e.preventDefault(); void change(c, renaming!.name, c.paused) }}>
        <input class="grow" aria-label="Name" maxlength="64" required bind:value={renaming.name} />
        <button class="primary">Save</button><button type="button" class="quiet" onclick={() => (renaming = null)}>Cancel</button>
      </form>
    {:else}
      <div>
        <h2 class="break">{c.name}</h2>
        <p class={c.online && !c.paused ? 'good' : 'muted'}>{status(c)}</p>
        <p class="muted">{[does(c), system(c.platform), c.version && `version ${c.version}`].filter(Boolean).join(' · ')}</p>
        {#each c.folders as f (f.library + f.path)}<p class="muted break">{f.library}: {f.path}</p>{/each}
      </div>
    {/if}
    {#if removing === c.id}
      <p>Remove {c.name}? It is disconnected at once and its titles leave your libraries. The files on it are not touched.</p>
      <div class="row"><button class="danger" onclick={() => remove(c)}>Remove computer</button><button class="quiet" onclick={() => (removing = null)}>Keep it</button></div>
    {:else if renaming?.id !== c.id}
      <div class="row">
        <button onclick={() => (renaming = { id: c.id, name: c.name })}>Rename</button>
        {#if !c.main}
          <button onclick={() => change(c, c.name, !c.paused)}>{c.paused ? 'Resume' : 'Pause'}</button>
          <button class="quiet danger" onclick={() => (removing = c.id)}>Remove</button>
        {/if}
      </div>
    {/if}
  </section>
{/each}

{#if link}
  <section class="panel stack">
    <h2>Add a computer</h2>
    <ol>
      <li>Install Video Plus on the other computer.</li>
      <li>Run this there. It opens a page to choose folders to share, or to let that computer convert files.
        <div class="copy"><code>videoplus join</code></div></li>
      <li>Paste this join link on that page.
        <div class="copy"><code class="break">{link.link}</code><button onclick={() => copy(link!.link)}>{copied === link.link ? 'Copied' : 'Copy link'}</button></div></li>
    </ol>
    <p class="muted">The link works for one computer, until {when(link.expiresAt)}. Only send it to someone you trust. That computer connects out to this server, so no ports have to be opened there.</p>
    {#if link.localOnly}<p>This link only works in your own network. To add a computer somewhere else, first set up <a class="link" href="/settings/computers-1">Domain and access</a>.</p>{/if}
    <details>
      <summary>No screen on that computer?</summary>
      <p class="muted">Run it with everything it needs. Leave out what you don't want.</p>
      <div class="copy"><code class="break">videoplus join {link.link} --folder /path/to/movies --convert</code></div>
    </details>
    <p role="status" class="muted">Waiting for it to connect…</p>
    <div><button class="quiet" onclick={() => (link = null)}>Close</button></div>
  </section>
{:else}
  <div><button class="primary" onclick={add}>Add a computer</button></div>
{/if}

<style>
  .grow { flex: 1; width: auto; min-width: 0; }
  .good { color: var(--good); }
  .link { text-decoration: underline; }
  ol { margin: 0; padding-left: 20px; display: grid; gap: 14px; }
  .copy { display: flex; gap: 12px; align-items: center; flex-wrap: wrap; margin-top: 8px; padding: 10px 14px; border: 1px solid var(--line); border-radius: var(--radius); background: var(--bg); }
  .copy code { flex: 1 1 240px; }
  summary { cursor: pointer; padding: 10px 0; }
</style>
