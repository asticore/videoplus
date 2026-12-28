<script lang="ts">
  import { get } from '../../lib/api'
  import { country, type Filter, type Person, type Place } from './api'

  let { rule = $bindable() }: { rule: Filter } = $props()
  let people = $state<Person[]>([])
  let places = $state<Place[]>([])
  let tags = $state<{ tag: string }[]>([])
  // Without these lists the other choices still work.
  get<Person[]>('/api/photos/people').then((p) => (people = p.filter((x) => x.name))).catch(() => {})
  get<Place[]>('/api/photos/places').then((p) => (places = p)).catch(() => {})
  get<{ tag: string }[]>('/api/photos/tags').then((t) => (tags = t)).catch(() => {})
  const lands = $derived([...new Set(places.map((p) => p.country))])
  const towns = $derived(places.filter((p) => p.country === rule.country && p.city).map((p) => p.city))
</script>

<div class="fields">
  <label>From<input type="date" bind:value={rule.from} /></label>
  <label>To<input type="date" bind:value={rule.to} /></label>
  {#if lands.length}<label>Country<select bind:value={rule.country} onchange={() => (rule.city = '')}><option value="">Any</option>{#each lands as l (l)}<option value={l}>{country(l)}</option>{/each}</select></label>{/if}
  {#if towns.length}<label>Town<select bind:value={rule.city}><option value="">Any</option>{#each towns as t (t)}<option>{t}</option>{/each}</select></label>{/if}
  {#if tags.length}<label>Shows<select bind:value={rule.tag}><option value="">Anything</option>{#each tags as t (t.tag)}<option>{t.tag}</option>{/each}</select></label>{/if}
  <label>Kind<select bind:value={rule.type}><option value="">Photos and videos</option><option value="photo">Photos</option><option value="video">Videos</option><option value="live">Live Photos</option><option value="raw">RAW</option></select></label>
  <label>With the words<input bind:value={rule.text} maxlength="200" /></label>
</div>
{#if people.length}
  <fieldset><legend>With all of these people</legend>
    {#each people as p (p.id)}<label class="check"><input type="checkbox" checked={rule.people?.includes(p.id)} onchange={(e) => (rule.people = e.currentTarget.checked ? [...(rule.people ?? []), p.id] : rule.people?.filter((x) => x !== p.id))} />{p.name}</label>{/each}
  </fieldset>
{/if}
<label class="check"><input type="checkbox" bind:checked={rule.favorite} />Only favorites</label>

<style>
  .fields { display: grid; grid-template-columns: repeat(auto-fill, minmax(180px, 1fr)); gap: 12px; }
  fieldset { display: flex; flex-wrap: wrap; gap: 0 20px; margin: 0; padding: 8px 14px; border: 1px solid var(--line); border-radius: var(--radius); }
</style>
