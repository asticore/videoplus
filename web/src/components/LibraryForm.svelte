<script lang="ts">
  import { api, get, message, type Folder, type Library } from '../lib/api'
  import { app, isOn, loadLibraries } from '../lib/app.svelte'
  import { loadAdult, type Status } from '../modules/adult/state.svelte'
  import FolderPicker from './FolderPicker.svelte'

  let { library, type, saved, cancel }: { library?: Library; type?: string; saved: (kind: string) => void; cancel?: () => void } = $props()
  // The form keeps its own copy, so typing is not lost when a scan finishes.
  // svelte-ignore state_referenced_locally
  let name = $state(library?.name ?? '')
  // svelte-ignore state_referenced_locally
  let kind = $state(library?.kind ?? type ?? '')
  // svelte-ignore state_referenced_locally
  let folders = $state<Folder[]>([...(library?.folders ?? [])])
  let picking = $state<'computer' | number | null>(null)
  // Other computers that share folders. The main server is always 1.
  let computers = $state<{ id: number; name: string; online: boolean; paused: boolean; storage: boolean }[]>([])
  const usable = $derived(computers.filter((c) => c.id === 1 || (c.storage && c.online && !c.paused)))
  const computer = (id: number) => computers.length > 1 ? (computers.find((c) => c.id === id)?.name ?? '') : ''
  let error = $state('')
  let busy = $state(false)
  let kinds = $state<{ id: string; name: string }[]>([])

  get<{ id: string; name: string }[]>('/api/kinds').then((k) => { kinds = k; kind ||= k.find((x) => x.id === 'movies')?.id ?? k[0]?.id ?? '' }, (e) => (error = message(e)))
  if (isOn('computers')) get<typeof computers>('/api/computers').then((c) => { computers = c }, () => {}) // only this server's folders are offered then

  // A new adult library is hidden until its PIN is typed, so ask for it here.
  let access = $state<Status | null>(null)
  let pin = $state('')
  $effect(() => {
    if (!library && kind === 'adult') get<Status>('/api/adult/status').then((s) => (access = s), (e) => (error = message(e)))
  })
  const needsPin = $derived(!library && kind === 'adult' && !!access && !access.unlocked)

  function add(f: Folder) {
    picking = null
    if (!folders.some((x) => x.nodeId === f.nodeId && x.path === f.path)) folders.push(f)
  }
  async function save(e: Event) {
    e.preventDefault()
    busy = true
    error = ''
    try {
      const body = { name: name.trim() || kinds.find((k) => k.id === kind)?.name, kind, folders }
      if (needsPin) {
        if (!access!.allowed) await api('PUT', '/api/adult/accounts', { id: app.user!.id, allowed: true, pin })
        await api('POST', '/api/adult/unlock', { pin })
      }
      await (library ? api('PUT', `/api/libraries/${library.id}`, body) : api('POST', '/api/libraries', body))
      await (kind === 'adult' ? loadAdult() : loadLibraries())
      saved(kind)
    } catch (e) { error = message(e) } finally { busy = false }
  }
</script>

<form class="stack" onsubmit={save}>
  {#if !library}
    <label>What is in it?
      <select bind:value={kind}>{#each kinds as k (k.id)}<option value={k.id}>{k.name}</option>{/each}</select>
    </label>
  {/if}
  <label>Name<input bind:value={name} placeholder={kinds.find((k) => k.id === kind)?.name} /></label>
  <div class="stack">
    <span>Folders</span>
    {#if folders.length}
      <ul class="list">
        {#each folders as f, i (f.nodeId + f.path)}
          <li><span class="break">{f.path}{#if computer(f.nodeId)}<br /><small class="muted">on {computer(f.nodeId)}</small>{/if}</span><button type="button" class="quiet danger" onclick={() => folders.splice(i, 1)}>Remove</button></li>
        {/each}
      </ul>
    {/if}
    {#if picking === 'computer'}
      <span>Which computer is it on?</span>
      <div class="row">
        {#each usable as c (c.id)}<button type="button" onclick={() => (picking = c.id)}>{c.name}</button>{/each}
        <button type="button" class="quiet" onclick={() => (picking = null)}>Cancel</button>
      </div>
    {:else if picking}
      <FolderPicker nodeId={picking} choose={add} cancel={() => (picking = null)} />
    {:else}
      <button type="button" onclick={() => (picking = usable.length > 1 ? 'computer' : 1)}>Choose a folder</button>
    {/if}
  </div>
  {#if needsPin}
    <label>{access!.allowed ? 'Your private PIN' : 'Choose a PIN for your private area (4 to 12 digits)'}
      <input type="password" inputmode="numeric" autocomplete="off" pattern={'[0-9]{4,12}'} bind:value={pin} required />
    </label>
  {/if}
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  <div class="row">
    <button class="primary" disabled={busy || !folders.length}>{library ? 'Save' : 'Add library'}</button>
    {#if cancel}<button type="button" class="quiet" onclick={cancel}>Cancel</button>{/if}
  </div>
</form>
