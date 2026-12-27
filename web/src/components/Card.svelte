<script lang="ts">
  import type { Item } from '../lib/api'
  import { subtitle } from '../lib/format'

  let { item, wide: wantWide = false }: { item: Item; wide?: boolean } = $props()
  let failed = $state(false)
  const wide = $derived(wantWide || item.type === 'episode')
</script>

<a href="/item/{item.id}">
  <div class={["art", { wide }]}>
    {#if failed}<span aria-hidden="true">{item.title}</span>
    {:else}<img src="/api/items/{item.id}/image/poster" alt="" loading="lazy" onerror={() => (failed = true)} />{/if}
    {#if item.completed}<b title="Watched">✓</b>{/if}
    {#if item.position && item.length}<i style:width="{(item.position / item.length) * 100}%"></i>{/if}
  </div>
  <strong>{item.parentTitle || item.title}</strong>
  <span class="muted">{subtitle(item)}</span>
</a>

<style>
  a { display: grid; gap: 2px; min-width: 0; align-content: start; }
  .art { position: relative; aspect-ratio: 2 / 3; border-radius: var(--radius); overflow: hidden; background: var(--raised); display: grid; place-items: center; margin-bottom: 6px; }
  .art.wide { aspect-ratio: 16 / 9; }
  .art span { padding: 12px; text-align: center; color: var(--muted); overflow-wrap: anywhere; }
  img { width: 100%; height: 100%; object-fit: cover; }
  strong, a > span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  strong { font-weight: 600; }
  a > span { font-size: 0.875rem; }
  b { position: absolute; top: 8px; right: 8px; width: 24px; height: 24px; display: grid; place-items: center; border-radius: 50%; background: var(--accent); color: var(--on-accent); font-size: 14px; }
  i { position: absolute; left: 0; bottom: 0; height: 4px; background: var(--accent); }
</style>
