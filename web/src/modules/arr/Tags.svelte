<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import Docs from './Docs.svelte'
  import { fields as makeFields } from './filters'
  import Rules from './Rules.svelte'
  import type { AutoTag, TagUse } from './types'

  let tags = $state<TagUse[] | null>(null)
  let changing = $state('')
  let to = $state('')
  let error = $state('')
  let said = $state('')
  const load = () => get<TagUse[]>('/api/arr/tags').then((l) => (tags = l), (e) => (error = message(e)))
  void load()
  async function run(fn: () => Promise<unknown>, text: string) {
    error = said = ''
    try { await fn(); said = text; changing = ''; await load() } catch (e) { error = message(e) }
  }
  // Kinds and folders are compared by their id here, as the server sees them.
  const fields = makeFields(() => '', (id) => id).filter((f) => ['title', 'kind', 'genre', 'network', 'language', 'status', 'rating', 'year', 'score', 'root', 'set'].includes(f.id))
  const words: Record<string, string> = { is: 'is', not: 'is not', has: 'contains', hasnot: 'does not contain', more: 'is more than', less: 'is less than' }
</script>

<section class="panel stack">
  <h2>Tags</h2>
  <p class="muted">A tag ties titles to sources, delays, release rules and lists that have the same tag.</p>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if said}<p role="status">{said}</p>{/if}
  <ul class="list">
    {#each tags ?? [] as t (t.tag)}
      <li>
        {#if changing === t.tag}
          <form class="row" onsubmit={(e) => { e.preventDefault(); void run(() => api('POST', '/api/arr/tags', { tag: t.tag, to }), to.trim() ? 'Renamed.' : 'Taken away.') }}>
            <input aria-label="New name of {t.tag}" placeholder="Empty takes it away everywhere" bind:value={to} /><button>{to.trim() ? 'Rename' : 'Take away'}</button><button type="button" class="quiet" onclick={() => (changing = '')}>Cancel</button>
          </form>
        {:else}
          <div><strong>{t.tag}</strong><br /><small class="muted">{t.titles} titles{t.other ? `, ${t.other} sources or rules` : ''}</small></div>
          <button aria-label="Change {t.tag}" onclick={() => { changing = t.tag; to = t.tag }}>Change</button>
        {/if}
      </li>
    {:else}{#if tags}<li><p class="muted">No tags yet. Give a title one on its page, or several at once in the list.</p></li>{/if}{/each}
  </ul>
</section>

<section class="panel stack">
  <h2>Automatic tags</h2>
  <p class="muted">Titles that meet the rules get the tag when they are added, and when their details are read again.</p>
  <Docs path="autotags" one="an automatic tag" empty="No automatic tags." name={(a: AutoTag) => a.tag} detail={(a) => a.rules.map((r) => `${fields.find((f) => f.id === r.field)?.name ?? r.field} ${words[r.is]} ${r.value}`).join(a.any ? ', or ' : ', and ')} blank={(): AutoTag => ({ id: 0, tag: '', any: false, remove: false, rules: [{ field: 'genre', is: 'is', value: '' }] })}>
    {#snippet form(a)}
      <label>Tag<input bind:value={a.tag} required /></label>
      <label>Give it to titles that meet<select value={a.any ? 'any' : 'all'} onchange={(e) => (a.any = e.currentTarget.value === 'any')}><option value="all">all of these</option><option value="any">at least one of these</option></select></label>
      <Rules rules={a.rules} {fields} />
      <label class="check"><input type="checkbox" bind:checked={a.remove} />Take the tag away when the rules no longer hold</label>
    {/snippet}
  </Docs>
  <div><button onclick={() => run(() => api('POST', '/api/arr/autotags/run'), 'Every title has its automatic tags now.')}>Use them on every title now</button></div>
</section>
