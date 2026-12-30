<script lang="ts">
  import { get } from '../../lib/api'
  import { onUpdate } from '../../lib/app.svelte'
  import { countryName, languageName, type Filters, type Group } from './api'

  let { group = $bindable(), country = $bindable(), language = $bindable(), only = $bindable() }: { group: number; country: string; language: string; only: string } = $props()
  let groups = $state<Group[]>([])
  let filters = $state<Filters | null>(null)

  async function load() {
    // The page shows its own error if the server cannot be reached.
    try {
      ;[groups, filters] = await Promise.all([get<Group[]>('/api/livetv/groups'), get<Filters>('/api/livetv/filters')])
      if (group && !groups.some((g) => g.id === group)) group = 0
    } catch { /* see above */ }
  }
  void load()
  $effect(() => onUpdate((u) => { if (u.type === 'livetv.channels' || u.type === 'livetv.guide') void load() }))
  const sorted = (list: Filters['countries'], name: (code: string) => string) => list.map((f) => ({ ...f, name: name(f.code) })).sort((a, b) => a.name.localeCompare(b.name))
</script>

<select aria-label="Group" bind:value={group}>
  <option value={0}>All groups</option>
  {#each groups as g (g.id)}<option value={g.id}>{g.name} ({g.channels})</option>{/each}
</select>
{#if filters && (filters.countries.length || country)}
  <select aria-label="Country" bind:value={country}>
    <option value="">All countries</option>
    {#each sorted(filters.countries, countryName) as c (c.code)}<option value={c.code}>{c.name} ({c.channels})</option>{/each}
  </select>
{/if}
{#if filters && (filters.languages.length || language)}
  <select aria-label="Language" bind:value={language}>
    <option value="">All languages</option>
    {#each sorted(filters.languages, languageName) as l (l.code)}<option value={l.code}>{l.name} ({l.channels})</option>{/each}
  </select>
{/if}
<select aria-label="TV guide" bind:value={only}>
  <option value="">With or without guide</option>
  <option value="guide">With a guide{filters ? ` (${filters.guide})` : ''}</option>
  <option value="noguide">No guide data{filters ? ` (${filters.noGuide})` : ''}</option>
</select>
