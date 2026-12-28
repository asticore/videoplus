<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { loadUser } from '../../lib/app.svelte'
  import { hasPasskeys, signInWithPasskey } from './webauthn'

  let options = $state<{ openid: string; plex: boolean } | null>(null)
  let code = $state('')
  let error = $state(new URLSearchParams(window.location.search).get('signin') ?? '')
  let timer: ReturnType<typeof setTimeout> | undefined

  // A 404 means the module is off, so nothing extra is shown.
  get<{ openid: string; plex: boolean }>('/api/signin/options').then((o) => (options = o), () => {})
  $effect(() => () => clearTimeout(timer))

  async function passkey() {
    error = ''
    try { await signInWithPasskey(); await loadUser() } catch (e) { error = message(e) }
  }
  async function useCode() {
    error = ''
    try {
      const start = await api<{ code: string; secret: string }>('POST', '/api/signin/code')
      code = start.code
      const poll = async () => {
        try {
          if (await api<unknown>('POST', '/api/signin/code/poll', { secret: start.secret })) await loadUser()
          else timer = setTimeout(poll, 3000)
        } catch (e) { code = ''; error = message(e) }
      }
      timer = setTimeout(poll, 3000)
    } catch (e) { error = message(e) }
  }
</script>

{#if options}
  <div class="stack">
    {#if error}<p class="error" role="alert">{error}</p>{/if}
    {#if hasPasskeys()}<button type="button" onclick={passkey}>Sign in with a passkey</button>{/if}
    {#if options.openid}<a class="button" href="/api/signin/openid/start">Sign in with {options.openid}</a>{/if}
    {#if options.plex}<a class="button" href="/api/signin/plex/start">Sign in with Plex</a>{/if}
    {#if code}
      <p>On a phone or computer that is signed in, open Sign-in and enter this code:</p>
      <p class="code">{code}</p>
    {:else}
      <button type="button" class="quiet" onclick={useCode}>Get a code instead of typing a password</button>
    {/if}
  </div>
{/if}

<style>.code { font-size: 2.5rem; font-weight: 700; letter-spacing: 0.2em; text-align: center; }</style>
