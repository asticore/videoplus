<script lang="ts">
  import { api, get, message, type User } from '../../lib/api'
  import { app, isOn } from '../../lib/app.svelte'
  import { loadAdult } from '../../modules/adult/state.svelte'

  let people = $state<User[]>([])
  let loaded = $state(false)
  let saving = $state(false)
  let error = $state('')

  // Private libraries are shared by their owner, so they are not listed.
  const libraries = $derived(app.libraries.filter((l) => !l.private))
  const load = () => get<User[]>('/api/users').then((p) => { people = p; loaded = true }, (e) => { error = message(e) })
  void load()

  // The adult area is one tick for all of its libraries, with a PIN of its own.
  // Accounts missing from the list may never be allowed.
  type Allowed = { id: number; allowed: boolean }
  let adults = $state<Allowed[] | null>(null)
  let asking = $state<User | null>(null)
  let pin = $state('')
  const loadAdults = () => get<Allowed[]>('/api/adult/accounts').then((a) => { adults = a }, (e) => { error = message(e) })
  const hasArea = $derived(isOn('adult'))
  const allowed = (u: User) => adults?.find((x) => x.id === u.id)
  $effect(() => { if (hasArea) void loadAdults() })

  async function setAdult(u: User, allowed: boolean) {
    error = ''
    saving = true
    try {
      await api('PUT', '/api/adult/accounts', { id: u.id, allowed, pin: allowed ? pin : '' })
      asking = null
      pin = ''
    } catch (e) { error = message(e) }
    await loadAdults()
    // Only the page's own menu link depends on this.
    await loadAdult()
    saving = false
  }
  function tickAdult(u: User, box: HTMLInputElement) {
    if (!box.checked) return void setAdult(u, false)
    // A PIN comes first, so the box stays clear until it is saved.
    box.checked = false
    pin = ''
    asking = u
  }
  function givePin(e: Event) {
    e.preventDefault()
    if (asking) void setAdult(asking, true)
  }

  const sees = (u: User, id: number) => u.role === 'admin' || u.allLibraries || u.libraries.includes(id)

  // One save at a time, so a quick second tick cannot undo the first.
  async function save(u: User, allLibraries: boolean, libs: number[]) {
    error = ''
    saving = true
    try {
      // Leaving out the password and limits keeps them as they are.
      const saved = await api<User>('PUT', `/api/users/${u.id}`, { name: u.name, role: u.role, allLibraries, libraries: libs })
      people = people.map((p) => (p.id === saved.id ? saved : p))
    } catch (e) {
      error = message(e)
      await load()
    }
    saving = false
  }

  const setAll = (u: User, on: boolean) => save(u, on, on ? u.libraries : libraries.map((l) => l.id))
  function setOne(u: User, id: number, on: boolean) {
    const now = libraries.map((l) => l.id).filter((x) => sees(u, x))
    return save(u, false, on ? [...now, id] : now.filter((x) => x !== id))
  }
</script>

{#if error}<p class="error" role="alert">{error}</p>{/if}
<p class="muted">Tick the libraries each person can see. Changes are saved straight away. Admins see all of these libraries.</p>
{#if loaded && !libraries.length && !hasArea}
  <p>No libraries yet. <a href="/settings/libraries">Add a library</a></p>
{:else if loaded}
  <section class="panel scroll">
    <table>
      <thead>
        <tr><th scope="col">Person</th><th scope="col">Everything, including new</th>{#each libraries as l (l.id)}<th scope="col">{l.name}</th>{/each}{#if hasArea && adults}<th scope="col">Adult</th>{/if}</tr>
      </thead>
      <tbody>
        {#each people as u (u.id)}
          <tr>
            <th scope="row">{u.name}<br /><small class="muted">{u.role[0].toUpperCase() + u.role.slice(1)}</small></th>
            <td><input type="checkbox" aria-label="{u.name}: every library, including new ones" checked={u.role === 'admin' || u.allLibraries} disabled={saving || u.role === 'admin'} onchange={(e) => setAll(u, e.currentTarget.checked)} /></td>
            {#each libraries as l (l.id)}
              <td><input type="checkbox" aria-label="{u.name}: {l.name}" checked={sees(u, l.id)} disabled={saving || u.role === 'admin'} onchange={(e) => setOne(u, l.id, e.currentTarget.checked)} /></td>
            {/each}
            {#if hasArea && adults}
              <td><input type="checkbox" aria-label="{u.name}: adult libraries" title={allowed(u) ? undefined : 'Child accounts, age limits and a hidden adult area rule this out'} checked={allowed(u)?.allowed ?? false} disabled={saving || !allowed(u)} onchange={(e) => tickAdult(u, e.currentTarget)} /></td>
            {/if}
          </tr>
        {/each}
      </tbody>
    </table>
  </section>
{/if}
{#if asking}
  <form class="panel stack" onsubmit={givePin}>
    <label>PIN for {asking.name}, 4 to 12 digits
      <!-- svelte-ignore a11y_autofocus -->
      <input type="password" inputmode="numeric" autocomplete="off" required pattern="[0-9]{'{'}4,12{'}'}" bind:value={pin} autofocus /></label>
    <div class="row"><button class="primary" disabled={saving}>Allow</button><button type="button" class="quiet" onclick={() => (asking = null)}>Cancel</button></div>
  </form>
{/if}
{#if hasArea && adults}<p class="muted">Adult covers every adult library. The person types their PIN to open it, and unticking locks it at once. Everything, including new, does not include it.</p>{/if}
<p class="muted">Age limits and hidden areas are set under <a href="/settings/people">People</a>. A private library is shared by its owner.</p>

<style>
  .scroll { overflow-x: auto; }
  table { border-collapse: collapse; width: 100%; }
  th, td { padding: 10px 12px; border-bottom: 1px solid var(--line); text-align: center; }
  th[scope='row'], th:first-child { text-align: left; position: sticky; left: 0; background: var(--panel); }
  tbody tr:last-child > * { border-bottom: 0; }
</style>
