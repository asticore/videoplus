<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import Limits from './Limits.svelte'
  import type { EngineOptions } from './types'

  // Settings of the built-in downloader.
  let o = $state<EngineOptions | null>(null)
  let error = $state('')
  let saved = $state(false)
  let busy = $state(false)
  get<EngineOptions>('/api/arr/engine').then((x) => (o = x), (e) => (error = message(e)))
  const time = (n: number) => `${String(Math.floor(n / 60)).padStart(2, '0')}:${String(n % 60).padStart(2, '0')}`
  const minutes = (s: string) => { const [h, m] = s.split(':').map(Number); return h * 60 + m }
  const days = [1, 2, 3, 4, 5, 6, 0].map((d) => ({ d, name: new Date(Date.UTC(2023, 0, 1 + d, 12)).toLocaleDateString(undefined, { weekday: 'short', timeZone: 'UTC' }) }))

  async function save(e: SubmitEvent) {
    e.preventDefault()
    busy = true
    error = ''
    try { o = await api<EngineOptions>('PUT', '/api/arr/engine', o); saved = true } catch (e) { error = message(e) }
    busy = false
  }
</script>

{#if o}
  <form class="stack" onsubmit={save} oninput={() => (saved = false)} onchange={() => (saved = false)}>
    <div class="pair">
      <Limits bind:value={o.limit} />
      <label>Downloads at the same time, 0 for any number<input type="number" min="0" bind:value={o.active} /></label>
      <label>Share until this ratio<input type="number" min="0" step="0.1" bind:value={o.ratio} /></label>
      <label>Or share for this many hours<input type="number" min="0" bind:value={o.hours} /></label>
    </div>
    <p class="muted">A source can ask for more sharing than this. With 0 for both, it shares until you stop it.</p>
    <label class="check"><input type="checkbox" bind:checked={o.scheduled} />Use other limits at some times, such as when you need the connection</label>
    {#if o.scheduled}
      <div class="pair">
        <label>From<input type="time" required value={time(o.from)} onchange={(e) => (o!.from = minutes(e.currentTarget.value))} /></label>
        <label>Until<input type="time" required value={time(o.to)} onchange={(e) => (o!.to = minutes(e.currentTarget.value))} /></label>
        <Limits bind:value={o.other} down="Then at most" up="And for uploads" />
      </div>
      <div class="row" role="group" aria-label="Days">{#each days as x (x.d)}<label class="check"><input type="checkbox" checked={!o.days.length || o.days.includes(x.d)} onchange={(e) => { const l = (o!.days.length ? o!.days : days.map((y) => y.d)).filter((y) => y !== x.d); if (e.currentTarget.checked) l.push(x.d); o!.days = l.length === 7 ? [] : l }} />{x.name}</label>{/each}</div>
    {/if}
    <label class="check"><input type="checkbox" bind:checked={o.endsFirst} />Get the start and end of each file first, for a preview</label>
    <details>
      <summary>Connections</summary>
      <div class="stack">
        <p class="muted">Changing these starts all connections again.</p>
        <div class="pair">
          <label>Port<input type="number" min="1024" max="65535" bind:value={o.port} /></label>
          <label>Most connections for a download<input type="number" min="1" max="1000" bind:value={o.connections} /></label>
          <label>Encryption<select bind:value={o.encryption}><option value="allow">Allow</option><option value="prefer">Prefer</option><option value="require">Require</option></select></label>
        </div>
        <label class="check"><input type="checkbox" bind:checked={o.forward} />Ask the router to open the port</label>
        <label class="check"><input type="checkbox" bind:checked={o.dht} />Find people without a tracker (DHT)</label>
        <label class="check"><input type="checkbox" bind:checked={o.pex} />Let people tell each other about others (PEX)</label>
      </div>
    </details>
    {#if error}<p class="error" role="alert">{error}</p>{/if}
    <div class="row"><button class="primary" disabled={busy}>Save</button>{#if saved}<span class="muted" role="status">Saved</span>{/if}</div>
  </form>
{:else if error}<p class="error" role="alert">{error}</p>{/if}

<style>
  .pair { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 240px), 1fr)); gap: 16px; align-items: end; }
  summary { cursor: pointer; padding: 10px 0; }
</style>
