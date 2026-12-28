<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { go } from '../../lib/router.svelte'
  import RuleForm from './RuleForm.svelte'
  import Tabs from './Tabs.svelte'
  import { plural, thumb, type Album, type Filter } from './api'

  let albums = $state<Album[] | null>(null)
  let error = $state('')
  let making = $state<'' | 'hand' | 'rule'>('')
  let name = $state('')
  let rule = $state<Filter>({})
  get<Album[]>('/api/photos/albums').then((a) => (albums = a)).catch((e) => (error = message(e)))

  async function create(e: SubmitEvent) {
    e.preventDefault()
    error = ''
    try { go(`/photos/albums/${(await api<Album>('POST', '/api/photos/albums', { name, rule: making === 'rule' ? rule : null })).id}`) } catch (e) { error = message(e) }
  }
</script>

<Tabs />
<div class="stack">
  <div class="row spread"><h1>Albums</h1>
    <div class="row"><button aria-pressed={making === 'hand'} onclick={() => (making = making === 'hand' ? '' : 'hand')}>New album</button><button aria-pressed={making === 'rule'} onclick={() => (making = making === 'rule' ? '' : 'rule')}>New automatic album</button></div>
  </div>
  {#if making}
    <form class="panel stack" onsubmit={create}>
      <label>Name<input bind:value={name} required maxlength="200" /></label>
      {#if making === 'rule'}<p class="muted">Photos that match everything below show up by themselves, also new ones.</p><RuleForm bind:rule />{:else}<p class="muted">Add photos to it from the timeline with “Choose photos”.</p>{/if}
      <div><button class="primary">Create</button></div>
    </form>
  {/if}
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if albums}
    <ul class="albums">
      {#each albums as a (a.id)}
        <li><a href="/photos/albums/{a.id}">
          <span class="cover" style:background-color={a.cover?.color}>{#if a.cover}<img src={thumb(a.cover)} alt="" loading="lazy" />{/if}</span>
          <strong class="break">{a.name}</strong><span class="muted">{plural(a.count, 'photo')}{a.rule ? ' · Automatic' : ''}{a.mine ? '' : ` · From ${a.owner}`}</span>
        </a></li>
      {:else}<li class="muted">No albums yet.</li>{/each}
    </ul>
  {/if}
</div>

<style>
  .albums { list-style: none; margin: 0; padding: 0; display: grid; grid-template-columns: repeat(auto-fill, minmax(180px, 1fr)); gap: 24px 16px; }
  a { display: grid; gap: 4px; }
  .cover { aspect-ratio: 1; overflow: hidden; border-radius: 14px; background: var(--raised); }
  img { width: 100%; height: 100%; object-fit: cover; }
</style>
