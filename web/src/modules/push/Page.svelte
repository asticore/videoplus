<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { app } from '../../lib/app.svelte'
  import { install } from './install.svelte'

  const supported = 'serviceWorker' in navigator && 'PushManager' in window && 'Notification' in window
  const installed = window.matchMedia('(display-mode: standalone)').matches
  const apple = /iPhone|iPad|iPod/.test(navigator.userAgent) || (navigator.userAgent.includes('Mac') && navigator.maxTouchPoints > 1)

  let on = $state(false)
  let newTitles = $state(true)
  let problems = $state(true)
  let busy = $state(false)
  let note = $state('')
  let error = $state('')

  type Device = { subscribed: boolean; endpoint: string; newTitles: boolean; problems: boolean }

  async function run(fn: () => Promise<unknown>) {
    error = note = ''
    busy = true
    try { await fn() } catch (e) { error = message(e) }
    busy = false
  }

  const browserSubscription = async () => (await navigator.serviceWorker.ready).pushManager.getSubscription()

  if (supported) void run(async () => {
    const [device, sub] = await Promise.all([get<Device>('/api/push/device'), browserSubscription()])
    on = device.subscribed && sub?.endpoint === device.endpoint && Notification.permission === 'granted'
    if (on) ({ newTitles, problems } = device)
  })

  async function save(sub: PushSubscription) {
    const { endpoint, keys } = sub.toJSON()
    await api('PUT', '/api/push/device', { endpoint, p256dh: keys!.p256dh, auth: keys!.auth, newTitles, problems })
  }

  const enable = () => run(async () => {
    // Safari needs this to be the first thing after the tap.
    if ((await Notification.requestPermission()) !== 'granted') throw new Error('Notifications are blocked. Allow them in your browser’s settings for this site.')
    const { key } = await get<{ key: string }>('/api/push/key')
    const manager = (await navigator.serviceWorker.ready).pushManager
    const options = { userVisibleOnly: true, applicationServerKey: key }
    let sub: PushSubscription
    try {
      sub = await manager.subscribe(options)
    } catch {
      // An old subscription made for another server blocks a new one.
      await (await manager.getSubscription())?.unsubscribe()
      sub = await manager.subscribe(options)
    }
    await save(sub)
    on = true
  })

  const disable = () => run(async () => {
    await api('DELETE', '/api/push/device')
    await (await browserSubscription())?.unsubscribe()
    on = false
  })

  const change = () => run(async () => { const sub = await browserSubscription(); if (sub) await save(sub) })
  const test = () => run(async () => { await api('POST', '/api/push/test'); note = 'Sent. It should arrive in a few seconds.' })
</script>

<div class="stack page">
  <h1>App and alerts</h1>
  {#if error}<p class="error" role="alert">{error}</p>{/if}

  <section class="panel stack">
    <h2>Install Video Plus</h2>
    {#if installed}
      <p>You are using the installed app.</p>
    {:else if !window.isSecureContext}
      <p>Installing needs a secure address that starts with https. Open Video Plus through your own domain.</p>
    {:else if install.prompt}
      <p>Add Video Plus to this device so it opens like any other app.</p>
      <div><button class="primary" onclick={async () => { await install.prompt?.prompt(); install.prompt = null }}>Install</button></div>
    {:else if apple}
      <p>In Safari, tap Share, then “Add to Home Screen”.</p>
    {:else}
      <p>Open your browser’s menu and choose “Install app” or “Add to Home screen”. If neither is there, it may be installed already.</p>
    {/if}
  </section>

  <section class="panel stack">
    <h2>Notifications on this device</h2>
    {#if !window.isSecureContext}
      <p>Notifications need a secure address that starts with https.</p>
    {:else if !supported}
      <p>{apple && !installed ? 'On iPhone and iPad, install Video Plus first, then open it from the home screen.' : 'This browser cannot show notifications.'}</p>
    {:else if on}
      <label class="check"><input type="checkbox" bind:checked={newTitles} onchange={change} />New titles</label>
      {#if app.user?.role === 'admin'}<label class="check"><input type="checkbox" bind:checked={problems} onchange={change} />Failed background jobs</label>{/if}
      <div class="row">
        <button onclick={test} disabled={busy}>Send a test</button>
        <button class="quiet danger" onclick={disable} disabled={busy}>Turn off</button>
      </div>
    {:else}
      <p>Get told when new titles are added.</p>
      <div><button class="primary" onclick={enable} disabled={busy}>Turn on notifications</button></div>
    {/if}
    {#if note}<p role="status">{note}</p>{/if}
  </section>
</div>

<style>.page { max-width: 720px; }</style>
