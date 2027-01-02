<script lang="ts">
  import { api, message } from '../../lib/api'
  import { app, isOn } from '../../lib/app.svelte'
  import ItemGrid from '../../components/ItemGrid.svelte'
  import { adult, loadAdult } from './state.svelte'

  let pin = $state('')
  let oldPin = $state('')
  let newPin = $state('')
  let error = $state('')
  let changed = $state(false)
  let chosen = $state<number | null>(null)
  const libraries = $derived(app.libraries.filter((l) => l.kind === 'adult'))
  const library = $derived(libraries.find((l) => l.id === chosen) ?? libraries[0])

  loadAdult().catch((e) => (error = message(e)))

  async function run(fn: () => Promise<unknown>) {
    error = ''
    try { await fn() } catch (e) { error = message(e) }
  }
  function unlock(e: Event) {
    e.preventDefault()
    run(async () => { await api('POST', '/api/adult/unlock', { pin }); pin = ''; await loadAdult() })
  }
  const lock = () => run(async () => { await api('POST', '/api/adult/lock'); await loadAdult() })
  function change(e: Event) {
    e.preventDefault()
    changed = false
    run(async () => { await api('PUT', '/api/adult/pin', { old: oldPin, new: newPin }); oldPin = newPin = ''; changed = true })
  }
</script>

{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if adult.status && !adult.status.allowed}
  <p>There is nothing here.</p>
{:else if adult.status && !adult.status.unlocked}
  <form class="panel stack" onsubmit={unlock}>
    <h1>Private</h1>
    <label>PIN <input type="password" inputmode="numeric" autocomplete="off" bind:value={pin} required /></label>
    <div class="row"><button class="primary">Unlock</button></div>
  </form>
{:else if adult.status}
  <div class="row">
    <h1>Private</h1>
    {#each libraries as l (l.id)}
      {#if libraries.length > 1}<button aria-pressed={l.id === library?.id} onclick={() => (chosen = l.id)}>{l.name}</button>{/if}
    {/each}
    {#if app.user?.role === 'admin' && isOn('youtube')}<a class="button" href="/youtube/links?private">Download from a link</a>{/if}
    <button onclick={lock}>Lock</button>
  </div>
  <p class="muted">Locks again after an hour. While unlocked, every device signed in to your account can see it.</p>
  {#if library}
    {#key library.id}
      <ItemGrid query={`library=${library.id}`} empty="Nothing has been found in its folders yet." />
    {/key}
  {:else}
    <p>There is no private library yet. An admin adds one under Settings, Libraries, with the type Adult.</p>
  {/if}
  <details>
    <summary>Change your PIN</summary>
    <form class="panel stack" onsubmit={change} oninput={() => (changed = false)}>
      <label>Current PIN <input type="password" inputmode="numeric" autocomplete="off" bind:value={oldPin} required /></label>
      <label>New PIN, 4 to 12 digits <input type="password" inputmode="numeric" autocomplete="off" pattern={'[0-9]{4,12}'} bind:value={newPin} required /></label>
      <div class="row"><button>Change PIN</button>{#if changed}<span role="status">Changed</span>{/if}</div>
    </form>
  </details>
{/if}
