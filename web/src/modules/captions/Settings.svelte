<script lang="ts">
  import { api, get, message } from '../../lib/api'

  let url = $state(''), model = $state('whisper-1'), key = $state(''), hasKey = $state(false)
  let note = $state(''), error = $state('')
  get<{ url: string; model: string; hasKey: boolean }>('/api/captions/settings').then((s) => ({ url, model, hasKey } = s), (e) => (error = message(e)))
  async function save(e: SubmitEvent) {
    e.preventDefault()
    note = error = ''
    try {
      await api('PUT', '/api/captions/settings', { url, model, key })
      if (key) hasKey = true
      key = ''
      note = 'Saved.'
    } catch (x) { error = message(x) }
  }
</script>

<p class="muted">Connect a service that offers OpenAI's transcription API, on your own computer or online. While a video plays, choose Options, then Make subtitles with AI. Nothing is made until you ask. An online service receives the video's sound and may charge for it. Private libraries are never sent.</p>
<form class="stack" onsubmit={save}>
  <label>Address, up to /v1<input bind:value={url} type="url" placeholder="http://192.168.1.20:8000/v1" /></label>
  <label>Model<input bind:value={model} /></label>
  <label>API key, if it needs one<input bind:value={key} type="password" autocomplete="off" placeholder={hasKey ? 'Saved. Type to replace it.' : ''} /></label>
  <div class="row"><button class="primary">Save</button></div>
</form>
{#if note}<p role="status">{note}</p>{/if}
{#if error}<p class="error" role="alert">{error}</p>{/if}
