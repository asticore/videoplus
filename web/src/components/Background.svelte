<script lang="ts">
  import { api, get, message } from '../lib/api'

  type Background = { auto: boolean; scanPaused: boolean }
  let bg = $state<Background | null>(null)
  let error = $state('')
  get<Background>('/api/background').then((b) => (bg = b), (e) => (error = message(e)))

  async function save(change: Partial<Background>) {
    error = ''
    try { bg = await api<Background>('PUT', '/api/background', { ...bg!, ...change }) } catch (e) { error = message(e) }
  }
</script>

{#if bg}
  <section class="panel stack">
    <h2>Background work</h2>
    <label class="row"><input type="checkbox" checked={bg.auto} onchange={(e) => save({ auto: e.currentTarget.checked })} /> Work on its own</label>
    <p class="muted">Off, the server only scans when you ask. On, it also scans every 6 hours and when folders change, finds intros and credits, and runs conversion rules. This uses more processor.</p>
    <div class="row">
      <button onclick={() => save({ scanPaused: !bg!.scanPaused })}>{bg.scanPaused ? 'Resume scanning' : 'Pause scanning'}</button>
      {#if bg.scanPaused}<span role="status">Scanning is paused. Scans wait until you resume.</span>{/if}
    </div>
  </section>
{/if}
{#if error}<p class="error" role="alert">{error}</p>{/if}
