<script lang="ts">
  import { api, message, type ModuleStatus } from '../../lib/api'
  import { app, loadUser } from '../../lib/app.svelte'

  let error = $state('')
  async function set(m: ModuleStatus, enabled: boolean) {
    error = ''
    try { app.modules = await api<ModuleStatus[]>('PUT', `/api/modules/${m.id}`, { enabled }); await loadUser() } catch (e) { error = message(e) }
  }
</script>

<p class="muted">Switch off what you don't use. It then uses no memory and runs no jobs, and nothing is deleted.</p>
{#if error}<p class="error" role="alert">{error}</p>{/if}
<section class="panel">
  <ul class="list">
    {#each app.modules as m (m.id)}
      <li><label class="check"><input type="checkbox" checked={m.enabled} onchange={(e) => set(m, e.currentTarget.checked)} /><span>{m.name}<br /><small class="muted">{m.description}</small></span></label></li>
    {/each}
  </ul>
</section>
