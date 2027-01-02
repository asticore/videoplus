<script lang="ts">
  import { api, get, message, type Limits, type Role, type User } from '../../lib/api'
  import { app } from '../../lib/app.svelte'
  import { bytes } from '../../lib/format'
  import Mail from './Mail.svelte'

  const roles: { id: Role; label: string }[] = [
    { id: 'member', label: 'Member' }, { id: 'child', label: 'Child' }, { id: 'guest', label: 'Guest' }, { id: 'admin', label: 'Admin, can change everything' },
  ]
  type Form = { id: number; name: string; email: string; password: string; role: Role; allLibraries: boolean; libraries: number[]; limits: Flat }
  type Flat = { maxAge: number; hideUnrated: boolean; genres: string; blockedModules: string[]; noDownloads: boolean; downloadGb: number; maxHeight: number }
  let people = $state<User[]>([])
  let form = $state<Form | null>(null)
  let removing = $state<number | null>(null)
  let error = $state('')

  let used = $state<Record<number, number>>({})

  const load = () => get<User[]>('/api/users').then((p) => { people = p }, (e) => { error = message(e) })
  get<{ userId: number; bytes: number }[]>('/api/users/downloads').then((l) => { used = Object.fromEntries(l.map((d) => [d.userId, d.bytes])) }, () => {})
  void load()

  const blank = (): Form => ({ id: 0, name: '', email: '', password: '', role: 'member', allLibraries: true, libraries: [], limits: flat() })
  const flat = (l?: Limits): Flat => ({ maxAge: l?.maxAge ?? 0, hideUnrated: l?.hideUnrated ?? false, genres: (l?.blockedGenres ?? []).join(', '), blockedModules: [...(l?.blockedModules ?? [])], noDownloads: l?.noDownloads ?? false, downloadGb: l?.downloadGb ?? 0, maxHeight: l?.maxHeight ?? 0 })
  async function save(e: Event) {
    e.preventDefault()
    if (!form) return
    error = ''
    const { id, limits: { genres, ...limits }, ...rest } = $state.snapshot(form)
    const body = { ...rest, limits: { ...limits, blockedGenres: genres.split(',') } }
    try { await (id ? api('PUT', `/api/users/${id}`, body) : api('POST', '/api/users', body)); form = null; await load() } catch (e) { error = message(e) }
  }
  async function remove(id: number) {
    error = ''
    try { await api('DELETE', `/api/users/${id}`); removing = null; await load() } catch (e) { error = message(e) }
  }
  let note = $state('')
  async function resend(id: number) {
    error = note = ''
    try { await api('POST', `/api/users/${id}/email/send`); note = 'Email sent.' } catch (e) { error = message(e) }
  }
  async function resetCode(id: number) {
    error = ''
    try { await api('DELETE', `/api/users/${id}/totp`); await load() } catch (e) { error = message(e) }
  }
  const sees = (u: User) => u.allLibraries ? 'Sees every library' : u.libraries.length
    ? `Sees ${u.libraries.map((id) => app.libraries.find((l) => l.id === id)?.name).filter(Boolean).join(', ')}` : 'Sees no libraries'
</script>

{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if note}<p role="status">{note}</p>{/if}
<p><a href="/settings/access">Manage who can see each library</a></p>
<section class="panel">
  <ul class="list">
    {#each people as u (u.id)}
      <li>
        <div><strong>{u.name}</strong> <small class="muted break">{u.email || 'No email yet'}{u.email && !u.emailVerified ? ', not confirmed' : ''}</small><br /><small class="muted">{u.role[0].toUpperCase() + u.role.slice(1)} · {sees(u)}{u.twoFactor ? ' · Two-step sign-in' : ''}{used[u.id] ? ` · Downloaded ${bytes(used[u.id])} in 7 days` : ''}</small></div>
        <div class="row">
          {#if removing === u.id}
            <button class="danger" onclick={() => remove(u.id)}>Delete {u.name}</button><button class="quiet" onclick={() => (removing = null)}>Keep</button>
          {:else}
            <button onclick={() => (form = { id: u.id, name: u.name, email: u.email, role: u.role, allLibraries: u.allLibraries, libraries: [...u.libraries], password: '', limits: flat(u.limits) })}>Edit</button>
            {#if u.email && !u.emailVerified}<button class="quiet" onclick={() => resend(u.id)}>Send confirmation</button>{/if}
            {#if u.twoFactor && u.id !== app.user?.id}<button class="quiet" onclick={() => resetCode(u.id)}>Reset two-step</button>{/if}
            {#if u.id !== app.user?.id}<button class="quiet danger" onclick={() => (removing = u.id)}>Delete</button>{/if}
          {/if}
        </div>
      </li>
    {/each}
  </ul>
</section>

{#if form}
  <form class="panel stack" onsubmit={save}>
    <h2>{form.id ? 'Edit account' : 'New account'}</h2>
    <label>Name<input bind:value={form.name} required maxlength="64" autocomplete="off" /></label>
    <label>Email<input type="email" bind:value={form.email} required={!form.id && form.role !== 'child'} autocomplete="off" /><small class="muted">{form.role === 'child' ? 'Optional for a child' : 'They sign in with this'}</small></label>
    <label>Password<input type="password" bind:value={form.password} minlength="8" required={!form.id} placeholder={form.id ? 'Leave empty to keep it' : ''} autocomplete="new-password" /></label>
    <label>Type<select bind:value={form.role}>{#each roles as r (r.id)}<option value={r.id}>{r.label}</option>{/each}</select></label>
    {#if form.role !== 'admin'}
      <div>
        <label class="check"><input type="checkbox" bind:checked={form.allLibraries} />Every library, including new ones</label>
        {#if !form.allLibraries}{#each app.libraries as l (l.id)}<label class="check"><input type="checkbox" value={l.id} bind:group={form.libraries} />{l.name}</label>{/each}{/if}
      </div>
    {/if}
    {#if form.role !== 'admin'}
      <label>Age limit<select bind:value={form.limits.maxAge}><option value={0}>No limit</option>{#each [6, 7, 10, 12, 13, 14, 15, 16, 17] as a (a)}<option value={a}>Up to {a}</option>{/each}</select></label>
      {#if form.limits.maxAge}<label class="check"><input type="checkbox" bind:checked={form.limits.hideUnrated} />Also hide movies and shows that have no age rating</label>{/if}
      <label>Hidden genres and tags<input bind:value={form.limits.genres} placeholder="Horror, War" /></label>
      <label>Best video quality<select bind:value={form.limits.maxHeight}><option value={0}>Original</option>{#each [1080, 720, 480] as h (h)}<option value={h}>{h}p</option>{/each}</select></label>
      <label class="check"><input type="checkbox" bind:checked={form.limits.noDownloads} />No downloads or offline copies</label>
      {#if !form.limits.noDownloads}<label>Downloads in 7 days, in GB (0 for no limit)<input type="number" min="0" max="1000000" bind:value={form.limits.downloadGb} required /></label>{/if}
      <fieldset>
        <legend>Hide these areas</legend>
        {#each app.modules.filter((m) => m.enabled) as m (m.id)}<label class="check"><input type="checkbox" value={m.id} bind:group={form.limits.blockedModules} />{m.name}</label>{/each}
      </fieldset>
    {/if}
    <div class="row"><button class="primary">Save</button><button type="button" class="quiet" onclick={() => (form = null)}>Cancel</button></div>
  </form>
{:else}
  <div><button class="primary" onclick={() => (form = blank())}>Add a person</button></div>
{/if}

<Mail />
