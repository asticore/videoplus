<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { app } from '../../lib/app.svelte'
  import { bytes, when } from '../../lib/format'

  let { id, name }: { id: string; name: string } = $props()
  type Share = { libraries: number[]; weekGb: number; mbps: number; week: number; recent: { name: string; bytes: number; at: number }[] }
  let share = $state<Share | null>(null)
  let done = $state('')
  let error = $state('')

  // Photos and adult libraries never leave this server.
  const offered = $derived(app.libraries.filter((l) => !l.private && l.kind !== 'photos' && l.kind !== 'adult'))
  const load = async () => { share = await get<Share>(`/api/network/links/${id}/share`) }
  load().catch((e) => (error = message(e)))

  async function save(e: Event) {
    e.preventDefault()
    error = done = ''
    try {
      const { libraries, weekGb, mbps } = share!
      await api('PUT', `/api/network/links/${id}/share`, { libraries, weekGb, mbps })
      done = libraries.length ? 'Saved.' : `Saved. ${name} can copy nothing.`
    } catch (e) { error = message(e) }
  }
</script>

{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if done}<p class="good" role="status">{done}</p>{/if}
{#if share}
  <form class="stack" onsubmit={save}>
    <p class="muted">{name} can copy the files of the libraries you choose, for its own people. Nothing is chosen until you do it. A copy stays there when you stop sharing.</p>
    <div>{#each offered as l (l.id)}<label class="check"><input type="checkbox" value={l.id} bind:group={share.libraries} />{l.name}</label>{/each}</div>
    <label>Most in 7 days, in GB (0 for no limit)<input type="number" min="0" max="1000000" bind:value={share.weekGb} required /></label>
    <label>Top speed, in Mbit/s (0 for no limit)<input type="number" min="0" max="100000" bind:value={share.mbps} required /></label>
    <div><button class="primary">Save</button></div>
    <p class="muted">Copied in the last 7 days: {bytes(share.week)}</p>
    {#if share.recent.length}
      <details><summary>Latest files</summary>
        <ul class="list">{#each share.recent as f, i (i)}<li><span class="break">{f.name}</span><small class="muted">{bytes(f.bytes)}, {when(f.at)}</small></li>{/each}</ul>
      </details>
    {/if}
  </form>
{/if}
