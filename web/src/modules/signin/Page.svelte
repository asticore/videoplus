<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { app } from '../../lib/app.svelte'
  import { when } from '../../lib/format'
  import { addPasskey, hasPasskeys } from './webauthn'

  type Linked = { provider: string; subject: string; label: string }
  type Mine = { pin: boolean; passkeys: { id: number; name: string; createdAt: number }[]; linked: Linked[] }
  type Config = { name: string; issuer: string; clientId: string; clientSecret: string; create: boolean; plex: boolean }
  const admin = app.user?.role === 'admin'
  const canPin = !admin && !app.user?.twoFactor
  let mine = $state<Mine | null>(null)
  let options = $state({ openid: '', plex: false })
  let profiles = $state<{ id: number; name: string }[]>([])
  let config = $state<Config | null>(null)
  let code = $state('')
  let password = $state('')
  let pin = $state('')
  let device = $state('')
  let chosen = $state(0)
  let chosenPin = $state('')
  let note = $state('')
  let error = $state('')

  async function load() {
    ;[mine, options, profiles] = await Promise.all([get<Mine>('/api/signin/me'), get<typeof options>('/api/signin/options'), get<typeof profiles>('/api/signin/profiles')])
  }
  async function run(fn: () => Promise<unknown>, done = '') {
    error = note = ''
    try { await fn(); await load(); note = done } catch (e) { error = message(e) }
  }
  void run(async () => { if (admin) config = await get<Config>('/api/signin/config') })

  const submit = (fn: () => Promise<unknown>, done: string) => (e: Event) => { e.preventDefault(); void run(fn, done) }
  async function link(source: string) {
    await run(async () => { window.location.href = (await api<{ url: string }>('POST', `/api/signin/${source}/link`)).url })
  }
  async function switchTo(e: Event) {
    e.preventDefault()
    error = ''
    // Everything on screen belongs to the old profile, so start again.
    try { await api('POST', '/api/signin/switch', { userId: chosen, pin: chosenPin }); window.location.assign('/') } catch (e) { error = message(e) }
  }
</script>

<div class="stack page">
  <h1>Sign-in</h1>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if note}<p role="status">{note}</p>{/if}

  <form class="panel stack" onsubmit={submit(async () => { await api('POST', '/api/signin/code/approve', { code }); code = '' }, 'The device is signed in.')}>
    <h2>Sign in a TV or another device</h2>
    <p class="muted">On the other device, choose "Get a code", then type it here. It will be signed in as you.</p>
    <label>Code<input bind:value={code} autocapitalize="characters" autocomplete="off" required /></label>
    <div><button class="primary">Sign it in</button></div>
  </form>

  {#if profiles.length}
    <form class="panel stack" onsubmit={switchTo}>
      <h2>Switch profile</h2>
      <label>Profile<select bind:value={chosen} required>{#each profiles as p (p.id)}<option value={p.id}>{p.name}</option>{/each}</select></label>
      <label>Their PIN<input type="password" inputmode="numeric" autocomplete="off" bind:value={chosenPin} required /></label>
      <div><button>Switch</button></div>
    </form>
  {/if}

  {#if canPin}
    <form class="panel stack" onsubmit={submit(async () => { await api('PUT', '/api/signin/pin', { pin, password }); pin = password = '' }, 'Saved.')}>
      <h2>Your profile PIN</h2>
      <p class="muted">{mine?.pin ? 'A PIN is set. Leave the box empty to remove it.' : 'With a PIN, a signed-in device can switch to your profile without your password.'}</p>
      <label>PIN, 4 to 8 digits<input type="password" inputmode="numeric" autocomplete="off" bind:value={pin} /></label>
      <label>Your password<input type="password" autocomplete="current-password" bind:value={password} required /></label>
      <div><button>Save</button></div>
    </form>
  {/if}

  <section class="panel stack">
    <h2>Passkeys</h2>
    <p class="muted">Sign in with your fingerprint, face or screen lock instead of a password.</p>
    <ul class="list">
      {#each mine?.passkeys ?? [] as p (p.id)}<li><span>{p.name}<br /><small class="muted">Added {when(p.createdAt)}</small></span><button class="quiet danger" onclick={() => run(() => api('DELETE', `/api/signin/passkeys/${p.id}`))}>Remove</button></li>{/each}
    </ul>
    {#if hasPasskeys()}
      <form class="row" onsubmit={submit(async () => { await addPasskey(device); device = '' }, 'Passkey added.')}><input class="grow" aria-label="Passkey name" placeholder="Name, such as My phone" bind:value={device} /><button>Add a passkey</button></form>
    {:else}<p class="muted">Passkeys need an https address.</p>{/if}
  </section>

  {#if options.openid || options.plex || mine?.linked.length}
    <section class="panel stack">
      <h2>Linked accounts</h2>
      <ul class="list">
        {#each mine?.linked ?? [] as l (l.provider + l.subject)}<li><span>{l.label}<br /><small class="muted">{l.provider === 'plex' ? 'Plex' : l.provider}</small></span><button class="quiet danger" onclick={() => run(() => api('POST', '/api/signin/unlink', l))}>Unlink</button></li>{/each}
      </ul>
      <div class="row">
        {#if options.openid}<button onclick={() => link('openid')}>Link {options.openid}</button>{/if}
        {#if options.plex}<button onclick={() => link('plex')}>Link Plex</button>{/if}
      </div>
    </section>
  {/if}

  {#if config}
    <form class="panel stack" onsubmit={submit(async () => { await api('PUT', '/api/signin/config', config); config!.clientSecret = '' }, 'Saved.')}>
      <h2>Outside sign-in (admin)</h2>
      <label class="check"><input type="checkbox" bind:checked={config.plex} />Offer "Sign in with Plex" to people who link it</label>
      <p class="muted">For OpenID Connect (Authentik, Keycloak, Google and others), register this redirect address there: <span class="break">{window.location.origin}/api/signin/openid/callback</span></p>
      <label>Button name<input bind:value={config.name} placeholder="Authentik" /></label>
      <label>Issuer address<input type="url" bind:value={config.issuer} placeholder="Leave empty to switch off" /></label>
      <label>Client ID<input bind:value={config.clientId} autocomplete="off" /></label>
      <label>Client secret<input type="password" bind:value={config.clientSecret} autocomplete="off" placeholder="Leave empty to keep it" /></label>
      <label class="check"><input type="checkbox" bind:checked={config.create} />Make an account for anyone this service lets in</label>
      <div><button class="primary">Save</button></div>
    </form>
  {/if}
</div>

<style>.page { max-width: 720px; } .grow { flex: 1; width: auto; min-width: 0; }</style>
