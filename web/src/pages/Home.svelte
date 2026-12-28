<script lang="ts">
  import Card from '../components/Card.svelte'
  import { get, message, type Home, type Item } from '../lib/api'
  import { app, isOn, onUpdate } from '../lib/app.svelte'
  import Shelves from '../modules/watching/Shelves.svelte'

  let home = $state<Home | null>(null)
  let error = $state('')
  const load = () => get<Home>('/api/home').then((h) => (home = h), (e) => (error = message(e)))
  void load()
  $effect(() => onUpdate((u) => { if (u.type === 'library.scanned') void load() }))
</script>

{#snippet shelf(title: string, items: Item[], wide: boolean)}
  {#if items.length}
    <section class="stack">
      <h2>{title}</h2>
      <div class={["shelf", { wide }]}>{#each items as i (i.id)}<Card item={i} {wide} />{/each}</div>
    </section>
  {/if}
{/snippet}

{#if error}
  <p class="error">{error}</p>
{:else if home}
  <h1 class="hidden">Home</h1>
  <div class="page">
    {@render shelf('Continue watching', home.continue, true)}
    {@render shelf('Next up', home.nextUp, true)}
    {@render shelf('Recently added', home.recent, false)}
    {#if isOn('watching')}<Shelves />{/if}
    {#if !home.recent.length}
      <div class="stack">
        <h2>Nothing to watch yet</h2>
        {#if app.user?.role !== 'admin'}<p class="muted">Ask the admin to share a library with you.</p>
        {:else if app.libraries.length}<p class="muted">Your folders are still being scanned, or no video files were found in them.</p><p><a class="button" href="/settings/health">See any problems</a></p>
        {:else}<p><a class="button primary" href="/settings/libraries">Add a library</a></p>{/if}
      </div>
    {/if}
  </div>
{/if}

<style>
  .page { display: grid; gap: 36px; }
  .hidden { position: absolute; clip-path: inset(50%); width: 1px; height: 1px; overflow: hidden; }
  .shelf { display: grid; grid-auto-flow: column; grid-auto-columns: 152px; gap: 16px; overflow-x: auto; padding-bottom: 10px; justify-content: start; }
  .shelf.wide { grid-auto-columns: 232px; }
</style>
