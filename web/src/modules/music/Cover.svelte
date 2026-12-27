<script lang="ts">
  let { id, title, has, round = false }: { id: number; title: string; has: boolean; round?: boolean } = $props()
  let failed = $state(0)
</script>

<div class={{ round }}>
  {#if has && failed !== id}<img src="/api/items/{id}/image/poster" alt="" loading="lazy" onerror={() => (failed = id)} />
  {:else}<span aria-hidden="true">{title}</span>{/if}
</div>

<style>
  div { aspect-ratio: 1; border-radius: var(--radius); overflow: hidden; background: var(--raised); display: grid; place-items: center; container-type: inline-size; }
  .round { border-radius: 50%; }
  img { width: 100%; height: 100%; object-fit: cover; }
  span { padding: 8%; text-align: center; color: var(--muted); overflow: hidden; overflow-wrap: anywhere; max-height: 100%; font-size: clamp(0px, calc((100cqw - 70px) * 1000), 1rem); }
</style>
