<script lang="ts">
  import { onDestroy } from 'svelte'
  import { api, get, message } from '../../lib/api'
  import type { Account, Link } from './api'

  let accounts = $state<Account[]>([])
  let waiting = $state<(Link & { service: string; name: string }) | null>(null)
  let error = $state('')
  let timer: ReturnType<typeof setTimeout> | undefined

  const load = () => get<Account[]>('/api/links/accounts').then((a) => (accounts = a), (e) => (error = message(e)))
  void load()
  onDestroy(stop)

  function stop() {
    clearTimeout(timer)
    waiting = null
  }

  // Asks every few seconds whether the person has allowed it, for ten minutes.
  function check(left: number) {
    timer = setTimeout(async () => {
      if (!waiting) return
      try {
        const res = await api<{ connected: boolean }>('POST', '/api/links/accounts/finish', { service: waiting.service })
        if (res.connected) {
          waiting = null
          await load()
        } else if (left > 0) check(left - 1)
        else stop()
      } catch (e) {
        error = message(e)
        stop()
      }
    }, 5000)
  }

  async function connect(a: Account) {
    stop()
    error = ''
    try {
      const link = await api<Link>('POST', '/api/links/accounts', { service: a.service })
      waiting = { ...link, service: a.service, name: a.name }
      check(120)
    } catch (e) { error = message(e) }
  }

  async function disconnect(a: Account) {
    error = ''
    try {
      await api('DELETE', `/api/links/accounts/${a.service}`)
      await load()
    } catch (e) { error = message(e) }
  }
</script>

<div class="stack">
  <h1>Links</h1>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  <section class="panel stack">
    <h2>Your accounts</h2>
    <p class="muted">What you watch is added to your Trakt history, and what you listen to is scrobbled to Last.fm. Private libraries are never sent.</p>
    <ul class="list">
      {#each accounts as a (a.service)}
        <li>
          <div class="grow">
            <strong>{a.name}</strong>
            <small class="muted">{a.connected ? 'Connected' : a.ready ? 'Not connected' : 'An admin has to set this up first'}</small>
            {#if a.error}<small class="error">{a.error}</small>{/if}
          </div>
          {#if a.connected}
            <button aria-label="Disconnect {a.name}" onclick={() => disconnect(a)}>Disconnect</button>
          {:else if a.ready}
            <button aria-label="Connect {a.name}" onclick={() => connect(a)}>Connect</button>
          {/if}
        </li>
      {/each}
    </ul>
    {#if waiting}
      <div class="stack" role="status">
        <p><a href={waiting.url} target="_blank" rel="noreferrer">Open {waiting.name}</a> and allow Video Plus.{#if waiting.code}{' '}Enter the code <strong>{waiting.code}</strong>.{/if}</p>
        <p class="muted">Waiting for {waiting.name}...</p>
        <button type="button" onclick={stop}>Cancel</button>
      </div>
    {/if}
  </section>
  <section class="panel stack">
    <h2>Home Assistant</h2>
    <p class="muted">Add this to Home Assistant's configuration.yaml, with an API key from Your account. To have Video Plus tell Home Assistant when something happens, add a webhook in Settings.</p>
    <pre>{`rest:
  - resource: ${location.origin}/api/links/status
    headers:
      X-Api-Key: YOUR_KEY
    sensor:
      - name: Video Plus playing
        value_template: "{{ value_json.playing | join(', ') or 'Nothing' }}"
      - name: Video Plus movies
        value_template: "{{ value_json.movies }}"`}</pre>
  </section>
</div>

<style>
  .grow { flex: 1; min-width: 0; display: grid; gap: 2px; }
  pre { overflow-x: auto; margin: 0; }
</style>
