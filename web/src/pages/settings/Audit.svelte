<script lang="ts">
  import { get, message } from '../../lib/api'
  import { when } from '../../lib/format'

  type Entry = { id: number; at: number; name: string; action: string; detail: string; ip: string }
  let entries = $state<Entry[]>([])
  let more = $state(false)
  let error = $state('')

  async function load(before = 0) {
    try {
      const next = await get<Entry[]>(`/api/audit?before=${before}`)
      entries = [...entries, ...next]
      more = next.length === 100
    } catch (e) { error = message(e) }
  }
  void load()
</script>

{#if error}<p class="error" role="alert">{error}</p>{/if}
<section class="panel">
  <ul class="list">
    {#each entries as e (e.id)}
      <li><div><strong>{e.name}</strong> {e.action.toLowerCase()}{e.detail ? `: ${e.detail}` : ''}<br /><small class="muted">{when(e.at)} · {e.ip}</small></div></li>
    {/each}
  </ul>
</section>
{#if more}<div><button onclick={() => load(entries[entries.length - 1].id)}>Show older</button></div>{/if}
