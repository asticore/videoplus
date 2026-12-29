<script lang="ts">
  import { api, get, message } from '../lib/api'

  let { id, done }: { id: number; done: () => void } = $props()
  type File = { id: number; title: string; rel: string; local: boolean; to: string }
  type Move = { from: string; to: string }
  type Plan = Move & { id: number; sidecars: Move[]; problem: string; done: boolean }

  let files = $state<File[] | null>(null)
  let plans = $state<Plan[] | null>(null)
  let busy = $state(false)
  let error = $state('')

  const changed = () => files!.filter((f) => f.local && f.to !== f.rel).map((f) => ({ id: f.id, to: f.to }))
  const ready = $derived(!!plans && plans.every((p) => !p.problem && !p.done))

  async function load() {
    try { files = (await get<File[]>(`/api/items/${id}/files`)).map((f) => ({ ...f, to: f.rel })) } catch (e) { error = message(e) }
  }
  void load()

  async function send(apply: boolean) {
    error = ''
    busy = true
    try {
      plans = await api<Plan[]>('POST', '/api/files/rename', { files: changed(), apply })
      if (apply) await load()
    } catch (e) { error = message(e) }
    busy = false
  }
</script>

<section class="panel stack">
  <h2>Rename files</h2>
  <p class="muted">Change a name, or add folders with “/”, below the library folder. Nothing is replaced or deleted. Subtitles and other files with the same name move too.</p>
  {#if files}
    <form class="stack" onsubmit={(e) => { e.preventDefault(); void send(false) }}>
      {#each files as f (f.id)}
        <label class="break">{f.title}{f.local ? '' : ' (on another computer, so it cannot be renamed here)'}
          <input bind:value={f.to} disabled={!f.local} oninput={() => (plans = null)} />
        </label>
      {:else}
        <p>No files.</p>
      {/each}
      <div class="row"><button disabled={busy}>Preview</button><button type="button" class="quiet" onclick={done}>Close</button></div>
    </form>
  {/if}
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if plans}
    <ul class="list">
      {#each plans as p (p.id)}
        <li class="break">
          <div>
            {#each [p, ...p.sidecars] as m (m.from)}<p class="small"><span class="muted">{m.from}</span><br />→ {m.to}</p>{/each}
            {#if p.problem}<p class="error">{p.problem}</p>{/if}
          </div>
          {#if p.done}<span>Renamed</span>{/if}
        </li>
      {/each}
    </ul>
    {#if ready}<button class="primary" disabled={busy} onclick={() => send(true)}>Confirm and rename</button>{/if}
  {/if}
</section>

<style>
  .small { font-size: 0.875rem; }
</style>
