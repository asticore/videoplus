<script lang="ts">
  import Filters from '../components/Filters.svelte'
  import ItemGrid from '../components/ItemGrid.svelte'
  import Manage from '../components/Manage.svelte'
  import { get, type Count } from '../lib/api'
  import { app, onUpdate } from '../lib/app.svelte'
  import { Chosen } from '../lib/chosen.svelte'
  import { parse, upgrade, values } from '../lib/filters'
  import { go, location, type Params } from '../lib/router.svelte'

  let { params }: { params: Params } = $props()
  const lib = $derived(app.libraries.find((l) => l.id === Number(params.id)))
  const kind = $derived(lib?.kind ?? 'movies')
  let total = $state(-1)
  let again = $state(0)
  const chosen = new Chosen()
  $effect(() => { void [params.id, location.search]; return () => chosen.stop() })

  // Links from before filters were rules still work.
  $effect(() => { const to = upgrade(location.search); if (to !== null) go(location.path + (to ? `?${to}` : ''), true) })
  const query = $derived(new URLSearchParams(location.search))
  const rules = $derived(parse(query.get('rules')))
  const at = $derived(`library=${params.id}&${query}`)

  const series = $derived(kind === 'tv' || kind === 'anime')
  const types = $derived<[string, string][] | undefined>(series ? [['', 'Shows'], ['season', 'Seasons'], ['episode', 'Episodes']] : kind === 'adult' ? [['', 'Studios'], ['scene', 'Scenes']] : undefined)
  const orders = $derived(['title', 'added', ...(series ? ['latest', 'unwatched'] : []), 'year', 'released', 'rating', 'myrating', 'duration', 'played', 'plays', 'size', 'bitrate', 'resolution', 'random'])

  let look = $state(localStorage.getItem('library-look') ?? 'grid')
  $effect(() => localStorage.setItem('library-look', look))

  // Jump to a letter.
  let letters = $state<Count[]>([])
  const load = () => values(`library=${params.id}`, 'letter').then((l) => (letters = l.sort((a, b) => a.value.localeCompare(b.value))), () => (letters = []))
  $effect(() => { void load() })
  $effect(() => onUpdate((u) => { if (u.type === 'library.scanned') void load() }))
  const letter = $derived(rules.rules.find((r) => r.field === 'letter')?.value)
  function jump(l: string) {
    const next = new URLSearchParams(location.search)
    const rest = rules.rules.filter((r) => r.field !== 'letter')
    if (l !== letter) rest.push({ field: 'letter', op: 'is', value: l })
    rest.length ? next.set('rules', JSON.stringify({ ...rules, rules: rest })) : next.delete('rules')
    go(location.path + (next.size ? `?${next}` : ''), true)
  }
  const all = async () => (await get<{ ids: number[] }>(`/api/items?${at}&only=ids`)).ids
</script>

<div class="stack">
  <div class="row">
    <h1>{lib?.name ?? 'Library'}</h1>
    {#if total >= 0}<span class="muted" role="status">{total.toLocaleString()} {total === 1 ? 'title' : 'titles'}</span>{/if}
  </div>
  {#key params.id}
    <Filters library={Number(params.id)} search="title" hint="Search this library" {types} order={orders} quick={['unwatched', 'started', 'unmatched', 'duplicate']}>
      <select aria-label="How titles look" bind:value={look}>
        <option value="small">Small posters</option><option value="grid">Posters</option><option value="large">Large posters</option><option value="list">List</option>
      </select>
      <button aria-pressed={chosen.on} onclick={() => (chosen.on ? chosen.stop() : (chosen.on = true))}>Choose titles</button>
    </Filters>
  {/key}
  {#if letters.length > 5 && !query.get('type')}
    <div class="letters" role="group" aria-label="First letter">{#each letters as l (l.value)}<button class="quiet" aria-pressed={letter === l.value} title="{l.count} {l.count === 1 ? 'title' : 'titles'}" onclick={() => jump(l.value)}>{l.value}</button>{/each}</div>
  {/if}
  <Manage {chosen} {kind} {all} changed={() => again++} />
  <ItemGrid query={at} {look} {chosen} {again} empty={rules.rules.length || query.get('title') ? 'No titles match these filters.' : 'Nothing here yet.'} bind:total />
</div>

<style>
  select { width: auto; }
  @media (max-width: 640px) { select { flex: 1 1 140px; } }
  .letters { display: flex; flex-wrap: wrap; }
  .letters button { min-height: 32px; min-width: 30px; padding: 0 6px; color: var(--muted); }
  .letters [aria-pressed='true'] { color: var(--on-accent); background: var(--accent); }
</style>
