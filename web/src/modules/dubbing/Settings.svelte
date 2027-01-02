<script lang="ts">
  import { api, get, message } from '../../lib/api'

  let key = $state(''), hasKey = $state(false), note = $state(''), error = $state('')
  get<{ hasKey: boolean }>('/api/dubbing/settings').then((s) => (hasKey = s.hasKey), (e) => (error = message(e)))
  async function save(value: string) {
    note = error = ''
    try {
      await api('PUT', '/api/dubbing/settings', { key: value })
      hasKey = value !== ''
      key = ''
      note = hasKey ? 'Saved.' : 'Removed.'
    } catch (x) { error = message(x) }
  }
</script>

<p class="muted">Connect your own ElevenLabs account to have videos dubbed into other languages. Open a movie or episode and choose Audio tracks. Only that video's sound is sent, when you ask, and ElevenLabs charges your account for it. Private and PIN-protected libraries are never sent.</p>
<form class="stack" onsubmit={(e) => { e.preventDefault(); void save(key) }}>
  <label>ElevenLabs API key<input bind:value={key} type="password" autocomplete="off" placeholder={hasKey ? 'Saved. Type to replace it.' : ''} /></label>
  <div class="row"><button class="primary" disabled={!key}>Save</button>{#if hasKey}<button type="button" onclick={() => save('')}>Remove key</button>{/if}</div>
</form>
{#if note}<p role="status">{note}</p>{/if}
{#if error}<p class="error" role="alert">{error}</p>{/if}
