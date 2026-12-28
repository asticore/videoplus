<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import type { Kind, PersonLimit, RequestLimit, RequestSettings } from './types'

  let { kinds }: { kinds: Kind[] } = $props()

  const copy = (l: RequestLimit): RequestLimit => JSON.parse(JSON.stringify(l))
  const empty = (): RequestLimit => ({ allowed: true, auto: false, limits: {} })

  let people = $state<PersonLimit[]>([])
  let general = $state<RequestLimit>(empty())
  let own = $state<RequestLimit>(empty())
  let editing = $state<number | null>(null)
  let error = $state('')
  let said = $state('')
  let busy = $state(false)

  async function load() {
    try {
      const r = await get<RequestSettings>('/api/arr/request-limits')
      general = copy(r.general)
      people = r.people
    } catch (e) { error = message(e) }
  }
  void load()

  function setLimit(l: RequestLimit, id: string, e: Event) {
    const n = Math.floor(Number((e.currentTarget as HTMLInputElement).value))
    l.limits[id] = Number.isFinite(n) && n > 0 ? n : 0
  }

  async function run(fn: () => Promise<unknown>, text: string) {
    busy = true
    error = ''
    said = ''
    try {
      await fn()
      said = text
      editing = null
      await load()
    } catch (e) { error = message(e) }
    busy = false
  }

  const saveGeneral = () => run(() => api('PUT', '/api/arr/request-limits/0', general), 'Saved the general limit.')
  const saveOwn = (p: PersonLimit) => run(() => api('PUT', `/api/arr/request-limits/${p.userId}`, own), `Saved the limit for ${p.name}.`)
  const useGeneral = (p: PersonLimit) => run(() => api('DELETE', `/api/arr/request-limits/${p.userId}`), `${p.name} now has the general limit.`)
  function edit(p: PersonLimit) {
    editing = p.userId
    own = copy(p.limit ?? general)
  }
</script>

<section class="panel stack">
  <h2>Request limits</h2>
  <p class="muted">Choose what people may ask for. A limit counts the titles of a kind asked for in the last 7 days. 0 means no limit.</p>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if said}<p role="status">{said}</p>{/if}

  <div class="stack">
    <h3>Everybody</h3>
    <label class="check"><input type="checkbox" bind:checked={general.allowed} />People may ask for titles</label>
    <label class="check"><input type="checkbox" bind:checked={general.auto} />Requests are approved right away, without an admin</label>
    {#each kinds as k (k.id)}
      <label>{k.name}<input type="number" min="0" value={general.limits[k.id] ?? 0} onchange={(e) => setLimit(general, k.id, e)} /></label>
    {:else}
      <p class="muted">There are no libraries yet.</p>
    {/each}
    <div class="row"><button class="primary" disabled={busy} onclick={saveGeneral}>Save for everybody</button></div>
  </div>

  <div class="stack">
    <h3>People</h3>
    {#if !people.length}<p class="muted">There are no other people yet.</p>{/if}
    <ul class="list">
      {#each people as p (p.userId)}
        <li class="stack">
          <div class="row spread">
            <div>
              <strong>{p.name}</strong>
              <small class="muted"> · {p.role[0].toUpperCase() + p.role.slice(1)} · {p.own ? 'Own limit' : 'General limit'}</small>
            </div>
            {#if editing !== p.userId}
              <div class="row">
                <button class="quiet" disabled={busy} onclick={() => edit(p)}>{p.own ? 'Change' : 'Give own limit'}</button>
                {#if p.own}<button class="quiet" disabled={busy} onclick={() => useGeneral(p)}>Use the general limit</button>{/if}
              </div>
            {/if}
          </div>
          {#if editing === p.userId}
            <div class="stack">
              <label class="check"><input type="checkbox" bind:checked={own.allowed} />Can ask for titles</label>
              <label class="check"><input type="checkbox" bind:checked={own.auto} />Requests are approved right away</label>
              {#each kinds as k (k.id)}
                <label>{k.name}<input type="number" min="0" value={own.limits[k.id] ?? 0} onchange={(e) => setLimit(own, k.id, e)} /></label>
              {/each}
              <div class="row">
                <button class="primary" disabled={busy} onclick={() => saveOwn(p)}>Save</button>
                <button class="quiet" disabled={busy} onclick={() => (editing = null)}>Cancel</button>
              </div>
            </div>
          {/if}
        </li>
      {/each}
    </ul>
  </div>
</section>
