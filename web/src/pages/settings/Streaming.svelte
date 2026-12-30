<script lang="ts">
  import { api, get, message } from '../../lib/api'

  let speed = $state('balanced'), data = $state('normal')
  let note = $state(''), error = $state('')
  get<{ speed: string; data: string }>('/api/playback/settings').then((s) => ({ speed, data } = s), (e) => (error = message(e)))
  async function save() {
    note = error = ''
    try { await api('PUT', '/api/playback/settings', { speed, data }); note = 'Saved. It applies from the next video.' } catch (e) { error = message(e) }
  }
</script>

<p class="muted">Video that your device can play is sent as it is, which is fastest and uses no processor. These choices apply only when it has to be converted. Films are already compressed, so zip tools such as zstd cannot make them smaller. Pages and lists are gzip-compressed automatically.</p>
<label>Compression effort<select bind:value={speed} onchange={save}>
  <option value="light">Light: least processor and heat</option>
  <option value="balanced">Balanced</option>
  <option value="small">Small: better picture for the data, much more processor</option>
</select></label>
<label>Data per stream<select bind:value={data} onchange={save}>
  <option value="low">Low: half, for slow connections</option>
  <option value="normal">Normal: up to 8 Mbit/s at 1080p</option>
  <option value="high">High: half as much again</option>
</select></label>
<p class="muted">Effort applies when the processor converts. Graphics hardware has its own.</p>
{#if note}<p role="status">{note}</p>{/if}
{#if error}<p class="error" role="alert">{error}</p>{/if}
