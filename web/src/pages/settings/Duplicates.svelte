<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { bytes, when } from '../../lib/format'

  type Copy = { fileId: number; itemId: number; title: string; library: string; path: string; size: number; height: number; codec: string }
  type Group = { reason: 'identical' | 'versions' | 'titles'; title: string; copies: Copy[] }
  type Removed = { fileId: number; title: string; path: string; size: number; at: number }

  const why = { identical: 'Exactly the same file', versions: 'Several files for one title', titles: 'Listed twice' }
  let groups = $state<Group[] | null>(null)
  let removed = $state<Removed[]>([])
  let identical = $state(false)
  let busy = $state(false)
  let error = $state('')
  let kept = $state<Record<string, number>>({})
  let asking = $state('')

  const key = (g: Group) => g.reason + g.copies.map((c) => c.fileId).join('-')
  // The sharpest, then the largest, is the one to keep unless chosen otherwise.
  const best = (g: Group) => kept[key(g)] ?? [...g.copies].sort((a, b) => b.height - a.height || b.size - a.size)[0].fileId
  const others = (g: Group) => [...new Set(g.copies.map((c) => c.fileId))].filter((id) => id !== best(g))
  const mergeFrom = (g: Group) => {
    const into = g.copies.find((c) => c.fileId === best(g))!.itemId
    return { into, from: [...new Set(g.copies.map((c) => c.itemId))].filter((id) => id !== into) }
  }

  async function load() {
    busy = true
    error = ''
    try {
      ;[groups, removed] = await Promise.all([get<Group[]>(`/api/duplicates${identical ? '?identical=1' : ''}`), get<Removed[]>('/api/duplicates/removed')])
    } catch (e) { error = message(e) }
    busy = false
  }
  async function run(send: () => Promise<unknown>) {
    busy = true
    asking = ''
    let failed = ''
    try { await send() } catch (e) { failed = message(e) }
    await load()
    if (failed) error = failed
  }
  void load()
</script>

<p class="muted">Nothing is removed until you confirm. A removed copy can be put back until you delete it for good.</p>
<label class="check"><input type="checkbox" bind:checked={identical} disabled={busy} onchange={load} />Also read files to find exact copies (slower)</label>
{#if error}<p class="error" role="alert">{error}</p>{/if}
{#if busy}<p class="muted" role="status">Looking…</p>{/if}

{#if groups}
  {#each groups as g (key(g))}
    <section class="panel stack">
      <div><h2>{g.title}</h2><p class="muted">{why[g.reason]}</p></div>
      <fieldset>
        <legend>Keep</legend>
        {#each g.copies as c, n (`${c.fileId}-${c.itemId}-${n}`)}
          <label class="check">
            <input type="radio" name={key(g)} checked={best(g) === c.fileId} onchange={() => (kept[key(g)] = c.fileId)} />
            <span class="break">{c.path}<br /><small class="muted">{[c.library, bytes(c.size), c.height && `${c.height}p ${c.codec}`].filter(Boolean).join(' · ')} · <a href="/item/{c.itemId}">Open to fix its match or name</a></small></span>
          </label>
        {/each}
      </fieldset>
      {#if asking === key(g)}
        <p>Remove {others(g).length === 1 ? 'the other copy' : `the other ${others(g).length} copies`} and keep the one you chose?</p>
        <div class="row"><button class="danger" disabled={busy} onclick={() => run(() => api('POST', '/api/duplicates/remove', { keep: best(g), remove: others(g) }))}>Remove</button><button class="quiet" onclick={() => (asking = '')}>Cancel</button></div>
      {:else}
        <div class="row">
          <button disabled={busy} onclick={() => (asking = key(g))}>Remove the others</button>
          {#if g.reason !== 'versions' && mergeFrom(g).from.length}
            <button class="quiet" disabled={busy} onclick={() => run(() => api('POST', '/api/duplicates/merge', mergeFrom(g)))}>Merge into one title</button>
          {/if}
        </div>
      {/if}
    </section>
  {:else}
    <p class="panel">No duplicates found.</p>
  {/each}
{/if}

{#if removed.length}
  <section class="panel stack">
    <h2>Removed copies</h2>
    <ul class="list">
      {#each removed as r (r.fileId)}
        <li>
          <span class="break">{r.path}<br /><small class="muted">{r.title} · {bytes(r.size)} · {when(r.at)}</small></span>
          {#if asking === `gone${r.fileId}`}
            <span class="row">Delete for good? This cannot be undone.
              <button class="danger" disabled={busy} onclick={() => run(() => api('DELETE', `/api/duplicates/removed/${r.fileId}`))}>Delete</button>
              <button class="quiet" onclick={() => (asking = '')}>Cancel</button></span>
          {:else}
            <span class="row">
              <button disabled={busy} onclick={() => run(() => api('POST', `/api/duplicates/removed/${r.fileId}/restore`))}>Put back</button>
              <button class="quiet danger" disabled={busy} onclick={() => (asking = `gone${r.fileId}`)}>Delete for good</button></span>
          {/if}
        </li>
      {/each}
    </ul>
  </section>
{/if}

<style>
  a { text-decoration: underline; text-underline-offset: 3px; }
</style>
