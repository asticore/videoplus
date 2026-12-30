<script lang="ts">
  import { api, get, message } from '../../lib/api'
  import { countryName, day, time, type Filters, type Group, type Listing, type Rule, type RuleInput } from './api'

  let { close }: { close: () => void } = $props()
  const weekdays = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday']
  let groups = $state<Group[]>([])
  let filters = $state<Filters | null>(null)
  void get<Group[]>('/api/livetv/groups').then((g) => (groups = g), () => {})
  void get<Filters>('/api/livetv/filters').then((f) => (filters = f), () => {})

  let title = $state(''), match = $state<'exact' | 'contains'>('contains'), words = $state(''), category = $state('')
  let group = $state(0), country = $state(''), newOnly = $state(false), days = $state<number[]>([])
  let after = $state(''), before = $state(''), early = $state<number | null>(null), late = $state<number | null>(null)
  let preview = $state<{ total: number; listings: Listing[] } | null>(null)
  let error = $state('')
  let busy = $state(false)

  const minutes = (clock: string) => (clock ? Number(clock.slice(0, 2)) * 60 + Number(clock.slice(3, 5)) : 0)
  const rule = (): RuleInput => ({
    title, match, words, category, channelId: 0, groupId: group, country, newOnly,
    days: days.reduce((bits, d) => bits | (1 << d), 0), from: minutes(after), to: minutes(before),
    zone: Intl.DateTimeFormat().resolvedOptions().timeZone, padBefore: early ?? null, padAfter: late ?? null,
  })

  async function run(save: boolean) {
    error = ''
    busy = true
    try {
      if (save) {
        await api<Rule>('POST', '/api/livetv/rules', rule())
        close()
      } else preview = await api<{ total: number; listings: Listing[] }>('POST', '/api/livetv/rules/preview', rule())
    } catch (e) { error = message(e) }
    busy = false
  }
</script>

<form class="panel stack" onsubmit={(e) => { e.preventDefault(); void run(true) }} oninput={() => (preview = null)}>
  <h2>Record from the TV guide</h2>
  <p class="muted">Every programme that matches is recorded, as soon as the guide lists it. Fill in at least a title, words or a category.</p>
  <div class="two">
    <label>Title<input bind:value={title} /></label>
    <label>The title<select bind:value={match}><option value="contains">contains this</option><option value="exact">is exactly this</option></select></label>
    <label>Words in the title or description<input bind:value={words} placeholder="For example: tennis, golf" /></label>
    <label>Category in the guide<input bind:value={category} placeholder="For example: Movie" /></label>
    <label>Channel group<select bind:value={group}><option value={0}>Any</option>{#each groups as g (g.id)}<option value={g.id}>{g.name}</option>{/each}</select></label>
    <label>Country of the channel<select bind:value={country}><option value="">Any</option>{#each filters?.countries ?? [] as c (c.code)}<option value={c.code}>{countryName(c.code)}</option>{/each}</select></label>
    <label>Starting after<input type="time" bind:value={after} /></label>
    <label>Starting before<input type="time" bind:value={before} /></label>
    <label>Start early, in minutes<input type="number" min="0" max="180" bind:value={early} placeholder="As usual" /></label>
    <label>Stop late, in minutes<input type="number" min="0" max="180" bind:value={late} placeholder="As usual" /></label>
  </div>
  <fieldset class="row">
    <legend>Days (none chosen means every day)</legend>
    {#each weekdays as d, i (d)}<label class="check"><input type="checkbox" value={i} bind:group={days} /> {d.slice(0, 3)}</label>{/each}
  </fieldset>
  <label class="check"><input type="checkbox" bind:checked={newOnly} /> New ones only, not programmes the guide calls repeats</label>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  <div class="row">
    <button class="primary" disabled={busy}>Record these</button>
    <button type="button" disabled={busy} onclick={() => run(false)}>Show what matches</button>
    <button type="button" class="quiet" onclick={close}>Cancel</button>
  </div>
  {#if preview}
    <p role="status">{preview.total ? `${preview.total >= 500 ? 'At least 500' : preview.total} programmes match now.${preview.total > 50 ? ' Only the next 50 are planned at a time.' : ''}` : 'Nothing in the guide matches yet.'}</p>
    <ul class="list">
      {#each preview.listings as p (`${p.channelId}-${p.id}`)}
        <li><span class="break"><strong>{p.title}</strong><br /><span class="muted">{p.channel} · {day(p.start)} {time(p.start)}</span></span></li>
      {/each}
    </ul>
  {/if}
</form>

<style>
  .two { display: grid; grid-template-columns: repeat(auto-fit, minmax(220px, 1fr)); gap: 12px; }
  fieldset { border: 0; margin: 0; padding: 0; }
  legend { padding: 0; }
</style>
