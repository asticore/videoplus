<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { app } from '../../lib/app.svelte'

  let chosen = $state<number[] | null>(null)
  let note = $state('')
  let error = $state('')
  get<{ libraries: number[] }>('/api/dlna/settings').then((s) => (chosen = s.libraries), (e) => (error = message(e)))

  async function save() {
    note = error = ''
    try {
      await api('PUT', '/api/dlna/settings', { libraries: chosen })
      note = 'Saved.'
    } catch (e) { error = message(e) }
  }
</script>

<p class="muted">Televisions and consoles on your network can play these libraries without signing in. Anyone on that network can see them, so choose with that in mind. Private libraries are never offered.</p>
{#if chosen}
  {#each app.libraries.filter((l) => !l.private) as l (l.id)}
    <label class="check"><input type="checkbox" value={l.id} bind:group={chosen} onchange={save} /> {l.name}</label>
  {/each}
{/if}
{#if note}<p class="muted" role="status">{note}</p>{/if}
{#if error}<p class="error" role="alert">{error}</p>{/if}
