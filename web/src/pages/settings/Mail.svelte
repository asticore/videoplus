<script lang="ts">
  import { api, get, message } from '../../lib/api'

  type Mail = { host: string; port: number; username: string; from: string; hasPassword: boolean }

  let mail = $state<Mail | null>(null)
  let password = $state('')
  let note = $state('')
  let error = $state('')

  get<Mail>('/api/mail').then((m) => (mail = { ...m, port: m.port || 587 }), (e) => (error = message(e)))

  async function save(e: SubmitEvent) {
    e.preventDefault()
    if (!mail) return
    error = note = ''
    const { host, port, username, from } = mail
    try {
      mail = await api<Mail>('PUT', '/api/mail', { host, port, username, from, password: password || null })
      password = ''
      note = 'Saved.'
    } catch (e) { error = message(e) }
  }
</script>

{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if mail}
  <form class="panel stack" onsubmit={save}>
    <h2>Email server</h2>
    <p class="muted">Sends confirmation and account emails, and books to e-readers. Until it is set, no address is confirmed. It must support TLS.</p>
    <label>Server<input bind:value={mail.host} placeholder="smtp.example.com" /></label>
    <label>Port<input type="number" bind:value={mail.port} min="1" max="65535" /></label>
    <label>User name<input bind:value={mail.username} autocomplete="off" /></label>
    <label>Password<input type="password" bind:value={password} autocomplete="new-password" placeholder={mail.hasPassword ? 'Unchanged' : ''} /></label>
    <label>From address<input type="email" bind:value={mail.from} /></label>
    <div class="row"><button class="primary">Save</button>{#if note}<span role="status">{note}</span>{/if}</div>
  </form>
{/if}
