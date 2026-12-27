<script lang="ts">
  let { src, title }: { src: string; title: string } = $props()
  let failed = $state(false)
</script>

<div>
  {#if src && !failed}<img {src} alt="" loading="lazy" referrerpolicy="no-referrer" onerror={() => (failed = true)} />{:else}<span aria-hidden="true">{title}</span>{/if}
</div>

<style>
  div { aspect-ratio: 2 / 3; border-radius: var(--radius); overflow: hidden; background: var(--raised); display: grid; place-items: center; }
  img { width: 100%; height: 100%; object-fit: cover; }
  span { padding: 8px; text-align: center; color: var(--muted); font-size: 0.875rem; overflow-wrap: anywhere; }
</style>
