<script lang="ts">
  import type { Item } from '../lib/api'
  import { subtitle } from '../lib/format'

  let { item, wide: wantWide = false, remove }: { item: Item; wide?: boolean; remove?: (i: Item) => void } = $props()
  let failed = $state(false)
  const wide = $derived(wantWide || item.type === 'episode')
</script>

<div class="card">
<a href="/item/{item.id}">
  <div class={["art", { wide }]}>
    {#if failed}<span aria-hidden="true">{item.title}</span>
    {:else}<img src="/api/items/{item.id}/image/poster" alt="" loading="lazy" onerror={() => (failed = true)} />{/if}
    {#if item.completed}<b title="Watched">✓</b>{/if}
    {#if item.position && item.length}<i><u style:width="{(item.position / item.length) * 100}%"></u></i>{/if}
  </div>
  <strong>{item.parentTitle || item.title}</strong>
  <span class="muted">{subtitle(item)}</span>
</a>
{#if remove}<button class="quiet" aria-label="Remove {item.parentTitle || item.title} from Continue watching" onclick={() => remove(item)}>Remove</button>{/if}
</div>

<style>
  .card { display: grid; align-content: start; min-width: 0; }
  button { justify-self: start; min-height: 32px; font-size: 0.8rem; color: var(--muted); }
  a { display: grid; gap: 2px; min-width: 0; align-content: start; border-radius: var(--radius); }
  .art { position: relative; aspect-ratio: 2 / 3; border-radius: var(--radius); overflow: hidden; background: linear-gradient(160deg, var(--raised), var(--panel)); display: grid; place-items: center; margin-bottom: 6px; box-shadow: 0 0 0 0 var(--accent); }
  .art.wide { aspect-ratio: 16 / 9; }
  a:hover .art, a:focus-visible .art { box-shadow: 0 0 0 3px var(--accent); }
  a:hover img, a:focus-visible img { filter: brightness(1.15); }
  .art span { padding: 12px; text-align: center; color: var(--muted); font-weight: 600; overflow-wrap: anywhere; }
  img { width: 100%; height: 100%; object-fit: cover; }
  strong, a > span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  strong { font-weight: 600; font-size: 0.95rem; }
  a > span { font-size: 0.85rem; min-height: 1.3em; }
  b { position: absolute; top: 8px; right: 8px; width: 24px; height: 24px; display: grid; place-items: center; border-radius: 50%; background: var(--accent); color: var(--on-accent); font-size: 14px; }
  i { position: absolute; left: 0; right: 0; bottom: 0; height: 5px; background: #0009; }
  u { display: block; height: 100%; background: var(--accent); }
  @media (prefers-reduced-motion: no-preference) {
    .art { transition: box-shadow 0.12s, transform 0.12s; }
    a:hover .art, a:focus-visible .art { transform: scale(1.04); }
  }
</style>
