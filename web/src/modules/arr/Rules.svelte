<script lang="ts">
  import { ways, type Field } from './filters'
  import type { FilterRule } from './types'

  /** Rules about a title. values suggests what to fill in. */
  let { rules, fields, values = () => [] }: { rules: FilterRule[]; fields: Field[]; values?: (f: Field) => string[] } = $props()
  const id = $props.id()
  const field = (r: FilterRule) => fields.find((f) => f.id === r.field) ?? fields[0]
  function change(r: FilterRule, to: string) {
    r.field = to
    const f = field(r)
    r.is = ways(f.type)[0][0]
    r.value = f.type === 'yes' ? 'yes' : ''
  }
</script>

{#each rules as r, i (i)}
  {const f = $derived(field(r))}
  <div class="rule">
    <select aria-label="What to look at" value={r.field} onchange={(e) => change(r, e.currentTarget.value)}>{#each fields as x (x.id)}<option value={x.id}>{x.name}</option>{/each}</select>
    <select aria-label="How to compare" bind:value={r.is}>{#each ways(f.type) as [way, name] (way)}<option value={way}>{name}</option>{/each}</select>
    {#if f.type === 'yes'}<select aria-label="Value" bind:value={r.value}><option value="yes">yes</option><option value="no">no</option></select>
    {:else}
      <input aria-label="Value" type={f.type} step={f.type === 'number' ? 'any' : undefined} list="{id}-{i}" value={r.value} required oninput={(e) => (r.value = e.currentTarget.value)} />
      <datalist id="{id}-{i}">{#each values(f) as v (v)}<option value={v}></option>{/each}</datalist>
    {/if}
    <button type="button" class="quiet" aria-label="Remove rule {i + 1}" onclick={() => rules.splice(i, 1)}>Remove</button>
  </div>
{/each}
<div><button type="button" onclick={() => rules.push({ field: fields[0].id, is: ways(fields[0].type)[0][0], value: '' })}>Add a rule</button></div>

<style>
  .rule { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)) auto; gap: 8px; align-items: center; }
  @media (max-width: 640px) { .rule { grid-template-columns: minmax(0, 1fr); } }
</style>
