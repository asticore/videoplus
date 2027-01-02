<script lang="ts">
  import { api, get, message } from '../../lib/api'

  let google = $state(false)
  let error = $state('')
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
</script>

{#if error}<p class="error" role="alert">{error}</p>{/if}
<p class="muted">Sending books to e-readers uses the <a href="/settings/people">email server</a>.</p>

<form class="stack" onsubmit={saveKey}>
  <h3>Finding books</h3>
  <p class="muted">Authors come from Open Library and Google Books, series from Wikidata. Google allows very little without a free API key.</p>
  <label>Google Books API key<input type="password" bind:value={key} autocomplete="off" placeholder={google ? 'Set. Save empty to remove it' : ''} /></label>
  <div class="row"><button>Save key</button></div>
</form>
