<script lang="ts">
  import { api, get, message } from '../../lib/api'

  type Mail = { host: string; port: number; username: string; from: string; hasPassword: boolean }

  let mail = $state<Mail | null>(null)
  let password = $state('')
  let note = $state('')
  let error = $state('')

  get<Mail>('/api/books/settings').then((m) => (mail = m), (e) => (error = message(e)))

  let google = $state(false)
  let key = $state('')
  get<{ google: boolean }>('/api/books/sources').then((s) => (google = s.google), (e) => (error = message(e)))

  async function saveKey(e: SubmitEvent) {
    e.preventDefault()
    error = ''
    try {
      google = (await api<{ google: boolean }>('PUT', '/api/books/sources', { googleKey: key })).google
      key = ''
    } catch (e) { error = message(e) }
  }

  async function save(e: SubmitEvent) {
    e.preventDefault()
    if (!mail) return
    error = note = ''
    const { host, port, username, from } = mail
    try {
      mail = await api<Mail>('PUT', '/api/books/settings', { host, port, username, from, password: password || null })
      password = ''
      note = 'Saved.'
    } catch (e) { error = message(e) }
  }
</script>

{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if mail}
  <form class="stack" onsubmit={save}>
    <p class="muted">The mail server used to send books to e-readers. It must support TLS.</p>
    <label>Server<input bind:value={mail.host} placeholder="smtp.example.com" /></label>
    <label>Port<input type="number" bind:value={mail.port} min="1" max="65535" /></label>
    <label>User name<input bind:value={mail.username} autocomplete="off" /></label>
    <label>Password<input type="password" bind:value={password} autocomplete="new-password" placeholder={mail.hasPassword ? 'Unchanged' : ''} /></label>
    <label>From address<input type="email" bind:value={mail.from} /></label>
    <div class="row"><button class="primary">Save</button>{#if note}<span role="status">{note}</span>{/if}</div>
  </form>
{/if}

<form class="stack" onsubmit={saveKey}>
  <h3>Finding books</h3>
  <p class="muted">Authors come from Open Library and Google Books, series from Wikidata. Google allows very little without a free API key.</p>
  <label>Google Books API key<input type="password" bind:value={key} autocomplete="off" placeholder={google ? 'Set. Save empty to remove it' : ''} /></label>
  <div class="row"><button>Save key</button></div>
</form>
