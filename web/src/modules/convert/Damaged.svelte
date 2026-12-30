<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { isOn, onUpdate } from '../../lib/app.svelte'
  import { when } from '../../lib/format'
  import { files, type Library, type Overview } from './types'

  type Bad = { fileId: number; itemId: number; itemType: string; title: string; name: string; library: string; problem: string; checkedAt: number; requestedAt: number | null }
  let health = $state<{ checked: number; total: number; damaged: Bad[] } | null>(null)
  let libraries = $state<Library[]>([])
  let waiting = $state(0)
  let which = $state(0)
  let thorough = $state(true)
  let again = $state(false)
  let busy = $state(false)
  let note = $state('')
  let error = $state('')

  async function load() {
    try {
      const [h, l, o] = await Promise.all([get<typeof health>('/api/convert/health'), get<Library[]>('/api/convert/check-libraries'), get<Overview>('/api/convert/overview')])
      health = h; libraries = l; waiting = o.checks + o.running.filter((t) => t.kind === 'check').length
      which ||= l[0]?.id ?? 0
    } catch (e) { error = message(e) }
  }
  void load()
  let soon: ReturnType<typeof setTimeout> | undefined
  $effect(() => {
    const stop = onUpdate(({ type }) => { if (type === 'convert.changed') soon ??= setTimeout(() => { soon = undefined; void load() }, 1000) })
    return () => { stop(); clearTimeout(soon); soon = undefined }
  })
  async function run(fn: () => Promise<string>) {
    error = note = ''
    busy = true
    try { note = await fn() } catch (e) { error = message(e) }
    busy = false
    await load()
  }
  const check = () => run(async () => {
    const { added } = await api<{ added: number }>('POST', `/api/convert/libraries/${which}/check`, { thorough, onlyNew: !again })
    return added ? `Checking ${files(added)}.` : 'Every file here was already checked.'
  })
  const replace = (b: Bad) => run(async () => { await api('POST', `/api/convert/health/${b.fileId}/replace`); return `Asked for another copy of ${b.title}.` })
</script>

{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if note}<p role="status">{note}</p>{/if}
{#if health}
  {#if libraries.length}
    <form class="panel stack" onsubmit={(e) => { e.preventDefault(); void check() }}>
      <p>{health.checked ? `${health.checked.toLocaleString()} of ${files(health.total)} checked.` : 'Find videos that are cut off or broken before you sit down to watch them.'}{waiting ? ` ${files(waiting)} to go.` : ''}</p>
      <label>Library<select bind:value={which}>{#each libraries as l (l.id)}<option value={l.id}>{l.name} ({files(l.files)})</option>{/each}</select></label>
      <label>How<select bind:value={thorough}><option value={true}>Thorough: plays every second, takes long</option><option value={false}>Quick: finds files that were cut off</option></select></label>
      <label class="check"><input type="checkbox" bind:checked={again} />Check files again that were already checked</label>
      <div><button class="primary" disabled={busy}>Check for damage</button></div>
    </form>
  {:else}<p class="muted">There are no libraries with videos or photos yet.</p>{/if}

  {#if health.damaged.length}
    <section class="panel stack">
      <h2>{files(health.damaged.length)} with damage</h2>
      <ul class="list">
        {#each health.damaged as b (b.fileId)}
          <li>
            <div class="grow">
              {#if b.itemId}<a class="link" href="/item/{b.itemId}">{b.title}</a>{:else}{b.title}{/if}<br />
              <small class="muted break">{b.library} · {b.name}</small><br /><small class="break">{b.problem}</small>
              {#if b.requestedAt}<br /><small class="muted">Replacement requested {when(b.requestedAt)}</small>{/if}
            </div>
            {#if isOn('arr') && (b.itemType === 'movie' || b.itemType === 'episode')}<button disabled={busy} onclick={() => replace(b)}>{b.requestedAt ? 'Ask again' : 'Find a replacement'}</button>{/if}
          </li>
        {/each}
      </ul>
      <p class="muted">Small damage may only show as a short glitch. Nothing is deleted.</p>
    </section>
  {:else if health.checked}<p>No damage found.</p>{/if}
{:else if !error}<p class="muted">Loading…</p>{/if}

<style>
  .grow { flex: 1; min-width: 0; }
  .link { text-decoration: underline; }
</style>
