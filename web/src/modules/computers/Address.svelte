<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import DomainRecord from './Record.svelte'

  type Mode = '' | 'domain' | 'other' | 'tunnel'
  type Address = { mode: Mode; domain: string; port: number; url: string; hasToken: boolean; ready: boolean; problem: string; lanIp: string; localUrl: string }
  type Check = { ok: boolean; steps: { title: string; state: 'ok' | 'failed' | 'unsure'; detail: string }[] }

  let saved = $state<Address | null>(null)
  let form = $state({ mode: '' as Mode, domain: '', port: 8443, url: '', token: '' })
  let check = $state<Check | null>(null)
  let busy = $state(false)
  let error = $state('')

  const ways: { id: Mode; label: string; about: string }[] = [
    { id: '', label: 'Only at home', about: 'This server is used in its own network.' },
    { id: 'domain', label: 'My own domain', about: 'Best for watching away from home. You need a domain, and access to your router.' },
    { id: 'other', label: 'Tailscale or a reverse proxy', about: 'For when your internet provider blocks incoming connections, or another program already handles your domain.' },
    { id: 'tunnel', label: 'Cloudflare Tunnel', about: "Needs no router changes, but Cloudflare's rules do not allow video on its Free, Pro and Business plans." },
  ]

  function fill(a: Address) {
    saved = a
    form = { mode: a.mode, domain: a.domain, port: a.port, url: a.url, token: '' }
  }
  get<Address>('/api/computers/address').then(fill, (e) => (error = message(e)))

  async function save(e: Event) {
    e.preventDefault()
    busy = true
    error = ''
    check = null
    try {
      fill(await api<Address>('PUT', '/api/computers/address', form))
      if (form.mode) {
        // The listener or tunnel needs a moment to start.
        await new Promise((r) => setTimeout(r, form.mode === 'tunnel' ? 5000 : 1000))
        check = await api<Check>('POST', '/api/computers/address/check')
        saved = await get<Address>('/api/computers/address')
      }
    } catch (e) { error = message(e) } finally { busy = false }
  }
  const mark = { ok: '✓', failed: '✗', unsure: '?' }
  const word = { ok: 'Works', failed: 'Problem', unsure: 'Not sure' }
  const live = $derived(saved?.mode === 'domain' ? `https://${saved.domain}` : saved?.url)
</script>

{#if saved}
  {#if saved.mode && saved.ready}<p>This server is at <a class="link break" href={live}>{live}</a>. Join links and invites use this address.</p>{/if}
  {#if saved.problem}<p class="error break" role="alert">{saved.problem}</p>{/if}

  <form class="stack" onsubmit={save}>
    <fieldset class="panel">
      <legend class="hidden">How do you reach this server from outside?</legend>
      {#each ways as w (w.id)}
        <label class="way"><input type="radio" name="mode" value={w.id} bind:group={form.mode} /><span>{w.label}<br /><small class="muted">{w.about}</small></span></label>
      {/each}
    </fieldset>

    {#if form.mode === 'domain'}
      <section class="panel stack">
        <label>1. Your domain<input bind:value={form.domain} required placeholder="media.example.com" autocapitalize="off" spellcheck="false" /></label>
        <p class="muted">Use a name you own, or get a free one. It needs one record that points here. Video Plus can write it for you below, or the test tells you what to add.</p>
        <details class="muted">
          <summary>Get a free name</summary>
          <ul>
            <li><a class="link" href="https://www.duckdns.org" target="_blank" rel="noreferrer">DuckDNS</a>: free, no renewal. Video Plus can set it for you.</li>
            <li><a class="link" href="https://www.dynu.com" target="_blank" rel="noreferrer">Dynu</a>: free names. Add the record on their site.</li>
            <li><a class="link" href="https://www.noip.com" target="_blank" rel="noreferrer">No-IP</a>: free, but you confirm the name every 30 days.</li>
          </ul>
        </details>
        <details class="muted">
          <summary>Point the name here automatically</summary>
          <DomainRecord onSaved={(d) => (form.domain = d)} />
        </details>
        <details class="muted">
          <summary>Paid domain, by hand</summary>
          <ol>
            <li>Buy a domain from any registrar, such as Cloudflare, Namecheap or Porkbun.</li>
            <li>Open its DNS page and add a record: type A, name media (or what you like), value your public IP address. The test below shows that address.</li>
            <li>At Cloudflare, set the record to "DNS only" (grey cloud).</li>
            <li>Forward the port on your router as described below, then Save and test.</li>
          </ol>
        </details>
        <label>2. Port on this computer<input type="number" min="1" max="65535" bind:value={form.port} required /></label>
        <p class="muted">On your router, look for port forwarding. Forward outside port <strong>443</strong> (TCP) to <strong class="break">{saved.lanIp || 'this computer'}</strong>, port <strong>{form.port}</strong>.</p>
        <details class="muted">
          <summary>Synology router, step by step</summary>
          <ol>
            <li>Open the router in a browser (usually router.synology.com:8000) and sign in. This is Synology Router Manager.</li>
            <li>Network Center, Local Network, DHCP Reservation: reserve {saved.lanIp || 'the address of this computer'}, so it does not change.</li>
            <li>Network Center, Port Forwarding, Create: public port 443, private address {saved.lanIp || 'this computer'}, private port {form.port}, protocol TCP. Save.</li>
            <li>If your provider gave you another router in front, forward port 443 there to the Synology router first.</li>
            <li>A Synology NAS uses port 443 for its own pages, which is why the outside port goes to {form.port} here.</li>
          </ol>
          <p>On another brand, find "Port forwarding" and enter the same numbers.</p>
        </details>
        <p class="muted">3. Choose Save and test. Video Plus then gets a free security certificate and renews it by itself. This accepts the <a class="link" href="https://letsencrypt.org/repository/" target="_blank" rel="noreferrer">terms of Let's Encrypt</a>. The test asks Cloudflare what your public internet address is.</p>
      </section>
    {:else if form.mode === 'other'}
      <section class="panel stack">
        <p><strong>Tailscale:</strong> <span class="muted">install it on this computer and run one of these. Then paste the https address it shows.</span></p>
        <p class="muted">Only for your own devices: <code class="break">tailscale serve --bg {saved.localUrl}</code></p>
        <p class="muted">For anyone you give the address to: <code class="break">tailscale funnel --bg {saved.localUrl}</code></p>
        <p><strong>Reverse proxy:</strong> <span class="muted">send your domain to <code class="break">{saved.localUrl}</code>. Turn on WebSocket support, pass on the visitor's address in X-Forwarded-For, and set X-Forwarded-Proto. Synology has this in Control Panel, Login Portal, Advanced.</span></p>
        <details class="muted">
          <summary>Synology reverse proxy, step by step</summary>
          <ol>
            <li>Control Panel, Login Portal, Advanced, Reverse Proxy, Create.</li>
            <li>Source: HTTPS, your domain, port 443. Destination: HTTP, localhost, port {saved.localUrl.split(':').pop()}.</li>
            <li>On the Custom Header tab choose Create, WebSocket.</li>
            <li>Control Panel, Security, Certificate: add a Let's Encrypt certificate for the domain.</li>
            <li>On your router, forward outside port 443 to the NAS port 443.</li>
          </ol>
        </details>
        <details class="muted">
          <summary>Caddy or nginx</summary>
          <p>Caddy gets the certificate itself. This is the whole file:</p>
          <pre>media.example.com {'{'}
  reverse_proxy {saved.localUrl}
{'}'}</pre>
          <p>nginx, inside a server block that has your certificate:</p>
          <pre>location / {'{'}
  proxy_pass {saved.localUrl};
  proxy_http_version 1.1;
  proxy_set_header Host $host;
  proxy_set_header Upgrade $http_upgrade;
  proxy_set_header Connection "upgrade";
  proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
  proxy_set_header X-Forwarded-Proto https;
  client_max_body_size 0;
{'}'}</pre>
        </details>
        <label>The address<input type="url" bind:value={form.url} required placeholder="https://media.example.com" /></label>
      </section>
    {:else if form.mode === 'tunnel'}
      <section class="panel stack">
        <p>Cloudflare may redirect or block a tunnel that carries a lot of video, unless you pay for a video service. <a class="link" href="https://developers.cloudflare.com/fundamentals/reference/policies-compliances/delivering-videos-with-cloudflare/" target="_blank" rel="noreferrer">Read Cloudflare's rules</a>. Your own domain or Tailscale does not have this limit.</p>
        <p class="muted">Install cloudflared on this computer. In Cloudflare, create a tunnel, and add a public hostname that points to <code class="break">{saved.localUrl}</code>.</p>
        <label>The address<input type="url" bind:value={form.url} required placeholder="https://media.example.com" /></label>
        <label>Tunnel token<input type="password" autocomplete="off" bind:value={form.token} required={!saved.hasToken} placeholder={saved.hasToken ? 'Leave empty to keep it' : ''} /></label>
      </section>
    {/if}

    {#if error}<p class="error" role="alert">{error}</p>{/if}
    <div class="row">
      <button class="primary" disabled={busy}>{busy ? 'Testing…' : form.mode ? 'Save and test' : 'Save'}</button>
      {#if busy && form.mode === 'domain'}<span class="muted" role="status">This can take two minutes.</span>{/if}
    </div>
  </form>

  {#if check}
    <section class="panel stack" role="status">
      <h2>{check.ok ? 'Your server can be reached' : 'Not working yet'}</h2>
      {#each check.steps as s (s.title)}
        <div class="step"><span class={s.state} aria-label={word[s.state]}>{mark[s.state]}</span><div><p class="break">{s.title}</p><p class="muted break">{s.detail}</p></div></div>
      {/each}
    </section>
  {/if}
{:else if error}<p class="error" role="alert">{error}</p>{/if}

<style>
  fieldset { margin: 0; }
  .hidden { position: absolute; width: 1px; height: 1px; overflow: hidden; clip-path: inset(50%); }
  .way { display: flex; align-items: flex-start; gap: 12px; padding: 10px 0; }
  .way input { width: 20px; min-height: 20px; height: 20px; margin: 2px 0 0; padding: 0; accent-color: var(--accent); flex: none; }
  .link { text-decoration: underline; }
  pre { overflow-x: auto; }
  .step { display: flex; gap: 12px; }
  .ok { color: var(--good); } .failed { color: var(--bad); } .unsure { color: var(--muted); }
  .step > span { font-weight: 700; width: 1em; flex: none; }
</style>
