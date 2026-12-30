<script lang="ts">
  import { api, get, message } from '../../lib/api'

  type Saved = { provider: string; domain: string; hasToken: boolean; keep: boolean; ip: string; problem: string }
  let { onSaved }: { onSaved: (domain: string) => void } = $props()
  let form = $state({ provider: 'cloudflare', domain: '', token: '', keep: false })
  let saved = $state<Saved | null>(null)
  let busy = $state(false)
  let error = $state('')

  function fill(r: Saved) {
    saved = r
    if (r.provider) form = { provider: r.provider, domain: r.domain, token: '', keep: r.keep }
  }
  get<Saved>('/api/computers/record').then(fill, (e) => (error = message(e)))

  async function save() {
    busy = true
    error = ''
    try {
      fill(await api<Saved>('PUT', '/api/computers/record', form))
      onSaved(saved!.domain)
    } catch (e) { error = message(e) } finally { busy = false }
  }
</script>

<div class="stack">
  <label>Where the domain is<select bind:value={form.provider}><option value="cloudflare">Cloudflare (your own domain)</option><option value="duckdns">DuckDNS (free name)</option></select></label>
  {#if form.provider === 'cloudflare'}
    <p class="muted">In Cloudflare: My Profile, API Tokens, Create Token, "Edit zone DNS" template, choose your domain. Video Plus adds a DNS-only record (grey cloud), so video goes straight to your server and not through Cloudflare. No tunnel is needed.</p>
  {:else}
    <p class="muted">Sign in at <a class="link" href="https://www.duckdns.org" target="_blank" rel="noreferrer">duckdns.org</a>, add a name, and copy the token at the top of the page.</p>
  {/if}
  <label>Name<input bind:value={form.domain} placeholder={form.provider === 'duckdns' ? 'yourname.duckdns.org' : 'media.example.com'} autocapitalize="off" spellcheck="false" /></label>
  <label>Token<input type="password" autocomplete="off" bind:value={form.token} placeholder={saved?.hasToken ? 'Leave empty to keep it' : ''} /></label>
  <label class="check"><input type="checkbox" bind:checked={form.keep} />Update it when my internet address changes (checks every 30 minutes)</label>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if saved?.problem}<p class="error" role="alert">{saved.problem}</p>{/if}
  {#if saved?.ip}<p class="good" role="status">{saved.domain} points to {saved.ip}.</p>{/if}
  <div><button type="button" disabled={busy || !form.domain} onclick={save}>{busy ? 'Saving…' : 'Point the name here'}</button></div>
</div>

<style>.link { text-decoration: underline; }</style>
