<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { app, onUpdate } from '../../lib/app.svelte'
  import Dialog from './Dialog.svelte'
  import Tabs from './Tabs.svelte'
  import { plural, type Person } from './api'

  let people = $state<Person[] | null>(null)
  let error = $state('')
  let hidden = $state(false)
  let editing = $state<Person | null>(null)
  let name = $state('')
  let same = $state(0)
  const shown = $derived((people ?? []).filter((p) => hidden || !p.hidden))

  async function load() { try { people = await get<Person[]>('/api/photos/people') } catch (e) { error = message(e) } }
  void load()
  $effect(() => onUpdate(({ type }) => { if (type === 'photos.changed') void load() }))

  async function save(change: object) {
    error = ''
    try { await api('PUT', `/api/photos/people/${editing!.id}`, change); editing = null; await load() } catch (e) { error = message(e) }
  }
  const twin = $derived(name.trim() && people?.find((p) => p.id !== editing?.id && p.name.toLowerCase() === name.trim().toLowerCase()))
  const picture = (p: Person) => `/api/photos/people/${p.id}/picture?face=${p.face}`
</script>

<Tabs />
<div class="stack">
  <div class="row spread"><h1>People</h1>{#if people?.some((p) => p.hidden)}<button class="quiet" onclick={() => (hidden = !hidden)}>{hidden ? 'Leave out hidden people' : 'Show hidden people'}</button>{/if}</div>
  {#if error && !editing}<p class="error" role="alert">{error}</p>{/if}
  {#if people && !people.length}
    <p class="muted">People show up here once AI has found the same face in three photos or more. AI is a choice{app.user?.role === 'admin' ? ' in Settings, Photos' : ' that an admin makes'}, and runs on your own computers.</p>
  {/if}
  <ul>
    {#each shown as p (p.id)}
      <li class={p.hidden ? 'hidden' : undefined}>
        <a href="/photos?person={p.id}" aria-label="Photos of {p.name || 'someone without a name'}"><img src={picture(p)} alt="" loading="lazy" /></a>
        {#if p.canChange}<button class="quiet" onclick={() => { editing = p; name = p.name; same = 0; error = '' }}>{p.name || 'Add a name'}</button>{:else}<span>{p.name}</span>{/if}
        <span class="muted">{plural(p.count, 'photo')}</span>
      </li>
    {/each}
  </ul>
</div>

{#if editing}
  <Dialog title={editing.name || 'Who is this?'} close={() => (editing = null)}>
    <img class="big" src={picture(editing)} alt="" />
    <form class="stack" onsubmit={(e) => { e.preventDefault(); void save(twin ? { merge: [twin.id], name: name.trim() } : { name }) }}>
      <label>Name<input bind:value={name} maxlength="100" /></label>
      {#if twin}<p class="muted">There already is a {twin.name}. Saving puts both together.</p>{/if}
      <div class="row"><button class="primary">{twin ? 'Put together' : 'Save'}</button><button type="button" onclick={() => save({ hidden: !editing!.hidden })}>{editing.hidden ? 'Show again' : 'Hide this person'}</button></div>
    </form>
    {#if (people?.length ?? 0) > 1}
      <form class="row" onsubmit={(e) => { e.preventDefault(); void save({ merge: [same] }) }}>
        <label class="grow">Is the same person as<select bind:value={same}><option value={0}>Choose someone</option>{#each people!.filter((p) => p.id !== editing!.id && p.canChange) as p (p.id)}<option value={p.id}>{p.name || `Someone in ${plural(p.count, 'photo')}`}</option>{/each}</select></label>
        <button disabled={!same}>Put together</button>
      </form>
    {/if}
    {#if error}<p class="error" role="alert">{error}</p>{/if}
  </Dialog>
{/if}

<style>
  ul { list-style: none; margin: 0; padding: 0; display: grid; grid-template-columns: repeat(auto-fill, minmax(130px, 1fr)); gap: 20px 12px; }
  li { display: grid; justify-items: center; text-align: center; }
  li img { width: 110px; height: 110px; border-radius: 50%; background: var(--raised); object-fit: cover; }
  .hidden { opacity: 0.5; }
  .big { width: 120px; height: 120px; border-radius: 50%; }
  form.row { align-items: end; }
  .grow { flex: 1 1 200px; }
</style>
