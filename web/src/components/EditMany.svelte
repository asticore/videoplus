<script lang="ts">
  import { api, message } from '../lib/api'

  let { ids, video, done }: { ids: number[]; video: boolean; done: (did: boolean) => void } = $props()
  const names = { genres: 'Genres', tags: 'Your tags', studios: 'Studios or networks', collections: 'Collections' }
  type Tags = Record<keyof typeof names, string>
  const empty = (): Tags => ({ genres: '', tags: '', studios: '', collections: '' })
  let add = $state(empty())
  let remove = $state(empty())
  let rating = $state('')
  let year = $state<number | null>(null)
  let busy = $state(false)
  let error = $state('')
  const split = (t: Tags) => Object.fromEntries(Object.entries(t).map(([k, v]) => [k, v.split(',').map((x) => x.trim()).filter(Boolean)]))

  async function save(e: SubmitEvent) {
    e.preventDefault()
    busy = true
    try {
      await api('POST', '/api/items/edit', { ids, add: split(add), remove: split(remove), rating: rating.trim() || null, year: year || null })
      done(true)
    } catch (e) { error = message(e) }
    busy = false
  }
</script>

<form class="stack" onsubmit={save}>
  <p class="muted">Only what you fill in changes. Separate several with commas. Your changes stay when details are refreshed.</p>
  <div class="two">
    {#each Object.entries(names) as [id, name] (id)}
      {#if video || id !== 'studios'}
        <label>Add to {name.toLowerCase()}<input bind:value={add[id as keyof Tags]} /></label>
        <label>Take away from {name.toLowerCase()}<input bind:value={remove[id as keyof Tags]} /></label>
      {/if}
    {/each}
    {#if video}<label>Content rating for all<input bind:value={rating} placeholder="PG-13" /></label>{/if}
    <label>Year for all<input type="number" min="1" max="3000" bind:value={year} /></label>
  </div>
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  <div class="row"><button class="primary" disabled={busy}>Change {ids.length.toLocaleString()}</button><button type="button" class="quiet" onclick={() => done(false)}>Cancel</button></div>
</form>

<style>
  .two { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 240px), 1fr)); gap: 12px 16px; }
</style>
