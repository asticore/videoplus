<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { loadAdult } from './state.svelte'

  type Account = { id: number; name: string; allowed: boolean }
  let accounts = $state<Account[]>([])
  let pins = $state<Record<number, string>>({})
  let service = $state<{ endpoint: string; apiKey: string } | null>(null)
  let error = $state('')
  let saved = $state(false)

  async function run(fn: () => Promise<unknown>) {
    error = ''
    try { await fn() } catch (e) { error = message(e) }
  }
  const load = async () => (accounts = await get<Account[]>('/api/adult/accounts'))
  run(load)
  run(async () => (service = await get('/api/adult/settings')))

  const access = (a: Account, allowed: boolean) => run(async () => {
    await api('PUT', '/api/adult/accounts', { id: a.id, allowed, pin: pins[a.id] ?? '' })
    pins[a.id] = ''
    await load()
    await loadAdult()
  })
  function save(e: Event) {
    e.preventDefault()
    saved = false
    run(async () => { service = await api('PUT', '/api/adult/settings', service); saved = true })
  }
</script>

{#if error}<p class="error" role="alert">{error}</p>{/if}
<section class="panel stack">
  <h2>Who may open it</h2>
  <p class="muted">Each account gets its own PIN. Child accounts and accounts with an age limit cannot be allowed. Saving locks that account.</p>
  {#each accounts as a (a.id)}
    <div class="row">
      <strong>{a.name}</strong>
      <input type="password" inputmode="numeric" autocomplete="off" aria-label={`PIN for ${a.name}`} placeholder={a.allowed ? 'New PIN' : 'PIN, 4 to 12 digits'} bind:value={pins[a.id]} />
      <button onclick={() => access(a, true)}>{a.allowed ? 'Set PIN' : 'Allow'}</button>
      {#if a.allowed}<button onclick={() => access(a, false)}>Stop</button>{/if}
    </div>
  {/each}
</section>
{#if service}
  <form class="panel stack" onsubmit={save} oninput={() => (saved = false)}>
    <h2>Scene details</h2>
    <p class="muted">StashDB, or another service that works the same way. It is sent studio names and dates.</p>
    <label>Address <input type="url" bind:value={service.endpoint} /></label>
    <label>API key <input type="password" autocomplete="off" bind:value={service.apiKey} /></label>
    <div class="row"><button class="primary">Save</button>{#if saved}<span role="status">Saved</span>{/if}</div>
  </form>
{/if}
