<script lang="ts">
  import type { Snippet } from 'svelte'
  import type { Chosen } from '../lib/chosen.svelte'

  /** Wraps a title so that it can be chosen. Without chosen it does nothing. */
  let { chosen, id, name, children }: { chosen?: Chosen; id: number; name: string; children: Snippet } = $props()
  const picked = $derived(!!chosen?.ids.has(id))
</script>

{#if chosen}
  <div class={['pick', { on: chosen.on, picked }]}>
    {@render children()}
    <button type="button" aria-pressed={picked} aria-label="Choose {name}" onclick={(e) => chosen!.toggle(id, e.shiftKey)}><span aria-hidden="true">{picked ? '✓' : ''}</span></button>
  </div>
{:else}{@render children()}{/if}

<style>
  .pick { position: relative; min-width: 0; }
  button { position: absolute; z-index: 1; top: 0; left: 0; width: 44px; min-height: 44px; padding: 0; background: none; opacity: 0; }
  button:hover { filter: none; }
  .pick:hover button, button:focus-visible, .on button { opacity: 1; }
  span { width: 24px; height: 24px; display: grid; place-items: center; border-radius: 50%; border: 2px solid #fff; background: #0009; font-size: 14px; box-shadow: 0 1px 4px #0008; }
  /* While choosing, the whole card is the button. */
  .on button { inset: 0; width: 100%; height: 100%; justify-content: flex-start; align-items: flex-start; padding: 10px; border-radius: var(--radius); }
  .picked button { box-shadow: 0 0 0 3px var(--accent); }
  .picked span { background: var(--accent); border-color: var(--accent); color: var(--on-accent); }
  @media (hover: none) { .pick:not(.on) button { display: none; } }
</style>
